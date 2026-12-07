package store

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// WorkItem 是当前代次 work_items 的只读视图，供前端任务控制与执行时间线分项展示。
type WorkItem struct {
	ID            string     `json:"id"`
	Kind          string     `json:"kind"`
	WorkKey       string     `json:"work_key"`
	Generation    int        `json:"generation"`
	Status        string     `json:"status"`
	PendingDeps   int        `json:"pending_deps"`
	Attempt       int        `json:"attempt"`
	MaxAttempts   int        `json:"max_attempts"`
	OwnerID       *string    `json:"owner_id"`
	UpdatedAt     time.Time  `json:"updated_at"`
	StartedAt     *time.Time `json:"started_at"`
	FinishedAt    *time.Time `json:"finished_at"`
	EvidenceCount int        `json:"evidence_count"`
	CallCount     int        `json:"call_count"`
	TotalTokens   int64      `json:"total_tokens"`
}

// Run 是 review_runs 的查询视图：会话详情展示运行编号、状态、补充重点、
// 预算进度与起止时间；ComposedGoal/SnapshotDigest/Model/Report 供检查点恢复使用。
type Run struct {
	ID              string
	Status          string
	Generation      int
	ControlState    string
	Focus           string
	MaxCalls        int
	MaxTokens       int
	UsedCalls       int
	UsedTokens      int
	PauseReason     string
	ComposedGoal    string
	PriorFindings   string
	BusinessContext *BusinessContext
	SnapshotDigest  string
	Model           string
	Report          []byte
	WorkItems       []WorkItem
	WorkEdges       []WorkEdge
	StartedAt       time.Time
	FinishedAt      *time.Time
}

const runUsedStatsLATERAL = `LEFT JOIN LATERAL (
	SELECT
		count(*) FILTER (WHERE status IN ('authorized','sent','completed','unknown'))::int AS used_calls,
		COALESCE(SUM(CASE
			WHEN status IN ('authorized','sent','unknown') THEN reserved_tokens::bigint
			WHEN status = 'completed' AND (prompt_tokens IS NULL OR completion_tokens IS NULL)
				THEN reserved_tokens::bigint
			ELSE COALESCE(prompt_tokens, 0)::bigint + COALESCE(completion_tokens, 0)::bigint
		END), 0)::int AS used_tokens
	FROM model_calls WHERE run_id = r.id
) mc ON TRUE`

const runWorkItemsLATERAL = `LEFT JOIN LATERAL (
	SELECT jsonb_agg(
		` + workItemDocument + ` ORDER BY
			CASE w.kind
				WHEN 'plan' THEN 1
				WHEN 'investigate' THEN 2
				WHEN 'verify' THEN 3
				WHEN 'finalize' THEN 4
				ELSE 5
			END,
			w.work_key
	) AS work_items
	FROM work_items w ` + workItemStats + `
	WHERE w.run_id = r.id AND w.generation = r.generation
) wi ON TRUE`

// TaskRuns 在同一语句快照中读取运行及其当前代次的工作项与依赖边。
func (s *Store) TaskRuns(ctx context.Context, task string) ([]Run, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT r.id::text, r.status, r.focus, r.max_calls, r.max_tokens, r.pause_reason, r.business_context,
			COALESCE(mc.used_calls, 0), COALESCE(mc.used_tokens, 0),
			r.started_at, r.finished_at, r.generation, r.control_state,
			COALESCE(wi.work_items, '[]'::jsonb),
			COALESCE((SELECT jsonb_agg(jsonb_build_object('upstream_id', d.upstream_id, 'downstream_id', d.downstream_id)
				ORDER BY d.upstream_id, d.downstream_id) FROM work_deps d
				WHERE d.run_id = r.id AND d.generation = r.generation), '[]'::jsonb)
		 FROM review_runs r
		 `+runUsedStatsLATERAL+`
		 `+runWorkItemsLATERAL+`
		 WHERE r.task_id=$1::uuid
		 ORDER BY r.started_at DESC, r.id DESC`, task)
	if err != nil {
		return nil, fmt.Errorf("list runs of task %s: %w", task, err)
	}
	defer rows.Close()

	var runs []Run
	for rows.Next() {
		var r Run
		var rawItems, rawEdges []byte
		if err := rows.Scan(&r.ID, &r.Status, &r.Focus, &r.MaxCalls, &r.MaxTokens, &r.PauseReason, &r.BusinessContext,
			&r.UsedCalls, &r.UsedTokens, &r.StartedAt, &r.FinishedAt, &r.Generation, &r.ControlState,
			&rawItems, &rawEdges); err != nil {
			return nil, fmt.Errorf("scan run: %w", err)
		}
		if err := json.Unmarshal(rawItems, &r.WorkItems); err != nil {
			return nil, fmt.Errorf("decode work items of run %s: %w", r.ID, err)
		}
		if err := json.Unmarshal(rawEdges, &r.WorkEdges); err != nil {
			return nil, fmt.Errorf("decode work edges of run %s: %w", r.ID, err)
		}
		runs = append(runs, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list runs of task %s: %w", task, err)
	}
	return runs, nil
}

// scanRunDest 返回 run 行公共列的扫描目标，顺序与 SELECT 列序一致。
// usedCalls/usedTokens 是预算进度两列，位于 report 与 started_at 之间；
// 不查询预算进度的语句传 nil。
func scanRunDest(r *Run, usedCalls, usedTokens *int) []any {
	dest := []any{&r.ID, &r.Status, &r.Focus, &r.MaxCalls, &r.MaxTokens, &r.PauseReason,
		&r.ComposedGoal, &r.PriorFindings, &r.BusinessContext, &r.SnapshotDigest, &r.Model, &r.Report}
	if usedCalls != nil {
		dest = append(dest, usedCalls, usedTokens)
	}
	return append(dest, &r.StartedAt, &r.FinishedAt, &r.Generation, &r.ControlState)
}

// GetRun 按会话与运行编号查询单条运行详情（含预算、已用量与执行目标）。
func (s *Store) GetRun(ctx context.Context, scanID, runID string) (Run, error) {
	var r Run
	err := s.pool.QueryRow(ctx,
		`SELECT r.id::text, r.status, r.focus, r.max_calls, r.max_tokens, r.pause_reason,
			r.composed_goal, r.prior_findings, r.business_context, r.snapshot_digest, r.model, COALESCE(r.report, '{}'::jsonb),
			COALESCE(mc.used_calls, 0), COALESCE(mc.used_tokens, 0),
			r.started_at, r.finished_at, r.generation, r.control_state
		 FROM review_runs r
		 `+runUsedStatsLATERAL+`
		 WHERE r.id=$1::uuid AND r.task_id=$2::uuid`,
		runID, scanID,
	).Scan(scanRunDest(&r, &r.UsedCalls, &r.UsedTokens)...)
	if errors.Is(err, pgx.ErrNoRows) {
		return Run{}, fmt.Errorf("%w: %s", ErrRunNotFound, runID)
	}
	if err != nil {
		return Run{}, fmt.Errorf("get run %s: %w", runID, err)
	}
	return r, nil
}

// ErrRunAlreadyRunning 表示任务已有进行中的运行（部分唯一索引冲突）。
var ErrRunAlreadyRunning = errors.New("run already in progress for task")

// ErrDuplicateRunKey 表示续审幂等键已绑定另一次提交（唯一索引冲突）。
var ErrDuplicateRunKey = errors.New("run idempotency key conflict")

// ErrRunNotFound 表示运行不存在。
var ErrRunNotFound = errors.New("run not found")

// RunIdempotency 是续审提交的幂等绑定：键与提交内容摘要随运行创建原子
// 落库；零值表示不绑定（自动执行与 CLI 的每次明确新运行）。
type RunIdempotency struct {
	Key           string
	ContentDigest string
}

// StartReview 创建一条无固定预算上限的 running 运行；任务已有进行中运行时返回 ErrRunAlreadyRunning。
func (s *Store) StartReview(ctx context.Context, task, digest, model, focus, parentRunID string, idem RunIdempotency) (string, error) {
	return s.StartReviewWithBudget(ctx, ReviewRunInput{TaskID: task, SnapshotDigest: digest,
		Model: model, Focus: focus, ParentRunID: parentRunID, Idempotency: idem})
}

type ReviewRunInput struct {
	TaskID, SnapshotDigest, Model                   string
	Focus, ParentRunID, ComposedGoal, PriorFindings string
	MaxCalls, MaxTokens                             int
	Idempotency                                     RunIdempotency
	SkillVersionIDs                                 []int64
	BusinessContext                                 *BusinessContext
}

type BusinessContext struct {
	Rules  []BusinessRule `json:"rules"`
	SHA256 string         `json:"sha256"`
}

type BusinessRule struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

// StartReviewWithBudget 创建一条附带完整执行目标的 running 运行。
// priorFindings 是续审带入的上一轮线索，与执行目标分开保存：独立复核只取 composedGoal，
// 线索只提供给规划与调查。
func (s *Store) StartReviewWithBudget(ctx context.Context, input ReviewRunInput) (string, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	id, err := StartReviewTx(ctx, tx, input)
	if err != nil {
		return "", err
	}
	return id, tx.Commit(ctx)
}

// StartReviewTx 在调用方事务内创建 running 运行，供 ScanFlow 原子写入初始 plan 工作项与派发事件。
func StartReviewTx(ctx context.Context, tx pgx.Tx, input ReviewRunInput) (string, error) {
	var id string
	err := tx.QueryRow(ctx, `WITH task AS (
			UPDATE tasks SET start_pending=false
			WHERE id=$1 AND source_digest=$2 AND import_status='ready' RETURNING id, source_digest
		)
		INSERT INTO review_runs(task_id,snapshot_digest,model,status,focus,parent_run_id,composed_goal,prior_findings,max_calls,max_tokens,idempotency_key,content_digest,skill_version_ids,skill_ids,business_context)
		SELECT id,source_digest,$3,'running',$4,NULLIF($5,'')::uuid,$6,$7,$8,$9,NULLIF($10,''),NULLIF($11,''),
			COALESCE($12::bigint[],'{}'),ARRAY(SELECT skill_id FROM skill_versions
			WHERE version_id=ANY($12) ORDER BY array_position($12,version_id)), $13::jsonb FROM task RETURNING id`,
		input.TaskID, input.SnapshotDigest, input.Model, input.Focus, input.ParentRunID, input.ComposedGoal,
		input.PriorFindings, max(0, input.MaxCalls), max(0, input.MaxTokens), input.Idempotency.Key,
		input.Idempotency.ContentDigest, input.SkillVersionIDs, input.BusinessContext).Scan(&id)
	if err != nil {
		// 两个唯一索引是并发提交的最终防线（23505）：任务已有 running
		// 运行、或幂等键已被另一次提交占用。
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			if pgErr.ConstraintName == "review_runs_idem_key_idx" {
				return "", ErrDuplicateRunKey
			}
			return "", ErrRunAlreadyRunning
		}
	}
	return id, err
}

// RunByKey 在任务内按续审幂等键回查运行与提交内容摘要；任务内不存在
// 返回 ErrRunNotFound。键不跨任务共享：同键属于另一会话时按未找到处理，
// 由调用方在本任务内新建运行。
func (s *Store) RunByKey(ctx context.Context, taskID, key string) (string, string, error) {
	var runID, digest string
	err := s.pool.QueryRow(ctx,
		`SELECT id::text, content_digest FROM review_runs WHERE task_id=$1::uuid AND idempotency_key=$2`,
		taskID, key,
	).Scan(&runID, &digest)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", fmt.Errorf("%w: task %s key %s", ErrRunNotFound, taskID, key)
	}
	if err != nil {
		return "", "", fmt.Errorf("lookup run by key: %w", err)
	}
	return runID, digest, nil
}

// ReviewExportJSON 导出一次运行的完整记录：run 行、本运行归属的模型调用
// 账本（按 run_id 过滤；迁移前的历史调用无归属，不出现在任何运行导出中）
// 与人工标注，供 CLI 复导出与跨记录核对。运行不存在时返回 ErrTaskNotFound
// （与 GetTask 同一口径，避免驱动错误类型泄漏到上层）。
func (s *Store) ReviewExportJSON(ctx context.Context, id string) (string, error) {
	var out string
	err := s.pool.QueryRow(ctx, `
		SELECT jsonb_pretty(jsonb_build_object(
			'run', to_jsonb(r),
			'evidence', COALESCE((SELECT jsonb_object_agg(e.evidence_id,
				jsonb_build_object('path',e.path,'start',e.start_line,'end',e.end_line))
				FROM evidence_reads e WHERE e.snapshot_digest=r.snapshot_digest AND EXISTS
				(SELECT 1 FROM run_evidence re WHERE re.run_id=r.id AND re.evidence_id=e.evidence_id)), '{}'),
			'model_calls', COALESCE(
				(SELECT jsonb_agg(m ORDER BY m.created_at, m.call_id)
				 FROM model_calls m WHERE m.run_id = r.id),
				'[]'::jsonb),
			'annotations', COALESCE(
				(SELECT jsonb_agg(jsonb_build_object(
					'kind', a.kind, 'item_index', a.item_index,
					'verdict', a.verdict, 'note', a.note) ORDER BY a.kind, a.item_index)
				 FROM candidate_annotations a WHERE a.run_id = r.id),
				'[]'::jsonb)
		)) FROM review_runs r WHERE id=$1`, id).Scan(&out)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("%w: run %s", ErrTaskNotFound, id)
	}
	return out, err
}
