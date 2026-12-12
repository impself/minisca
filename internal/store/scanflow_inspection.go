package store

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	ScanFlowVerifyRequestPrefix = "scanflow-verify/"
	ScanFlowWorkRequestPrefix   = "scanflow-work/"
)

type WorkEdge struct {
	UpstreamID   string `json:"upstream_id"`
	DownstreamID string `json:"downstream_id"`
}

type WorkItemEvidence struct {
	EvidenceID    string `json:"evidence_id"`
	Path          string `json:"path"`
	Start         int    `json:"start"`
	End           int    `json:"end"`
	Role          string `json:"role"`
	ContentSHA256 string `json:"content_sha256"`
}

type WorkItemCall struct {
	CallID           string    `json:"call_id"`
	Purpose          string    `json:"purpose"`
	Status           string    `json:"status"`
	ModelName        string    `json:"model_name"`
	PromptTokens     *int      `json:"prompt_tokens"`
	CompletionTokens *int      `json:"completion_tokens"`
	CreatedAt        time.Time `json:"created_at"`
}

type WorkItemInspection struct {
	WorkItem   WorkItem           `json:"work_item"`
	Evidence   []WorkItemEvidence `json:"evidence"`
	ModelCalls []WorkItemCall     `json:"model_calls"`
	Activity   WorkItemActivity   `json:"activity"`
}

type AgentAssignment struct {
	WorkID       string `json:"work_id"`
	OpenQuestion string `json:"open_question"`
}

type WorkItemLocation struct {
	Path  string `json:"path"`
	Start int    `json:"start"`
	End   int    `json:"end"`
}

type WorkItemCandidate struct {
	Title    string           `json:"title"`
	Location WorkItemLocation `json:"location"`
}

type WorkItemFindings struct {
	Candidates    []WorkItemCandidate `json:"candidates"`
	ExcludedCount int                 `json:"excluded_count"`
	OpenCount     int                 `json:"open_count"`
}

type WorkItemVerdictRef struct {
	WorkItemLocation
	EvidenceID string `json:"evidence_id"`
}

type WorkItemVerdict struct {
	Decision string               `json:"decision"`
	Reason   string               `json:"reason"`
	Refs     []WorkItemVerdictRef `json:"refs,omitempty"`
}

type WorkItemBatchVerdict struct {
	CandidateID string           `json:"candidate_id"`
	Target      WorkItemLocation `json:"target_location"`
	Verdict     *WorkItemVerdict `json:"verdict,omitempty"`
}

type WorkItemActivity struct {
	OpenQuestion  string                 `json:"open_question,omitempty"`
	Target        *WorkItemLocation      `json:"target_location,omitempty"`
	Assignments   []AgentAssignment      `json:"assignments,omitempty"`
	Findings      *WorkItemFindings      `json:"findings,omitempty"`
	Verdict       *WorkItemVerdict       `json:"verdict,omitempty"`
	BatchVerdicts []WorkItemBatchVerdict `json:"batch_verdicts,omitempty"`
}

// 已读取证据按 run_id 与 work_key 归属；允许包含内部子工作项前缀（如 finalize/A-1），
// 但排除已作为独立 work_items 存在的下游工作项（如 I1/V-C1、I1/S1），避免跨工作项重复归属。
// 模型幂等编号绑定该逻辑工作项最早的编号。恢复后仍能回查原有记录，当前代次的时间由该代次 work_items 提供。
const workItemEvidenceFrom = `FROM run_evidence re
	JOIN evidence_reads e ON e.evidence_id = re.evidence_id AND e.snapshot_digest = r.snapshot_digest
	WHERE re.run_id = w.run_id
	  AND (
		re.work_id = w.work_key
		OR (
			starts_with(re.work_id, w.work_key || '/')
			AND NOT EXISTS (
				SELECT 1 FROM work_items other
				WHERE other.run_id = w.run_id
				  AND other.generation = w.generation
				  AND other.id <> w.id
				  AND (other.work_key = re.work_id OR starts_with(re.work_id, other.work_key || '/'))
				  AND length(other.work_key) > length(w.work_key)
			)
		)
	  )`

const workItemCallsFrom = `FROM model_calls m
	WHERE m.scan_id = w.scan_id AND m.run_id = w.run_id
	  AND (
		(w.kind = 'verify' AND m.request_id = '` + ScanFlowVerifyRequestPrefix + `' || (
			SELECT original.id::text FROM work_items original
			WHERE original.run_id = w.run_id AND original.work_key = w.work_key
			ORDER BY original.generation LIMIT 1
		))
		OR m.request_id LIKE '` + ScanFlowWorkRequestPrefix + `' || (
			SELECT original.id::text FROM work_items original
			WHERE original.run_id = w.run_id AND original.work_key = w.work_key
			ORDER BY original.generation LIMIT 1
		) || '/%'
	  )`

const workItemStats = `CROSS JOIN LATERAL (
	SELECT count(*) AS evidence_count ` + workItemEvidenceFrom + `
) ev CROSS JOIN LATERAL (
	SELECT count(*) AS call_count,
		COALESCE(sum(COALESCE(m.prompt_tokens, 0)::bigint + COALESCE(m.completion_tokens, 0)::bigint), 0) AS total_tokens
	` + workItemCallsFrom + `
) calls`

const workItemDocument = `jsonb_build_object(
	'id', w.id, 'kind', w.kind, 'work_key', w.work_key, 'generation', w.generation,
	'status', w.status, 'pending_deps', w.pending_deps, 'attempt', w.attempt, 'max_attempts', w.max_attempts,
	'owner_id', w.owner_id, 'updated_at', w.updated_at, 'started_at', w.started_at, 'finished_at', w.finished_at,
	'evidence_count', ev.evidence_count, 'call_count', calls.call_count, 'total_tokens', calls.total_tokens
)`

var ErrWorkItemNotFound = errors.New("work item not found in current generation")

func (s *Store) InspectWorkItem(ctx context.Context, scanID, runID, workID string) (WorkItemInspection, error) {
	var raw, payload, result []byte
	err := s.pool.QueryRow(ctx, `SELECT jsonb_build_object(
		'work_item', `+workItemDocument+`,
		'evidence', COALESCE((SELECT jsonb_agg(jsonb_build_object(
			'evidence_id', e.evidence_id, 'path', e.path, 'start', e.start_line, 'end', e.end_line,
			'role', re.role, 'content_sha256', e.content_sha256
		) ORDER BY e.path, e.start_line, e.end_line, e.evidence_id) `+workItemEvidenceFrom+`), '[]'::jsonb),
		'model_calls', COALESCE((SELECT jsonb_agg(jsonb_build_object(
			'call_id', m.call_id, 'purpose', m.purpose, 'status', m.status, 'model_name', m.model_name,
			'prompt_tokens', m.prompt_tokens, 'completion_tokens', m.completion_tokens, 'created_at', m.created_at
		) ORDER BY m.created_at, m.call_id) `+workItemCallsFrom+`), '[]'::jsonb)
	), w.payload, w.result FROM review_runs r
	JOIN work_items w ON w.run_id = r.id AND w.scan_id = r.task_id AND w.generation = r.generation
	`+workItemStats+`
	WHERE r.task_id = $1::uuid AND r.id = $2::uuid AND w.id = $3::uuid`, scanID, runID, workID).Scan(&raw, &payload, &result)
	if errors.Is(err, pgx.ErrNoRows) {
		return WorkItemInspection{}, ErrWorkItemNotFound
	}
	if err != nil {
		return WorkItemInspection{}, fmt.Errorf("inspect work item %s: %w", workID, err)
	}
	var out WorkItemInspection
	if err := json.Unmarshal(raw, &out); err != nil {
		return WorkItemInspection{}, fmt.Errorf("decode work item %s: %w", workID, err)
	}
	out.Activity = workItemActivity(out.WorkItem.Kind, payload, result)
	return out, nil
}

// workItemActivity 取出界面展示的分工与结论。payload 与 result 的形状随运行
// 类型变化：读取诊断与源码复核保存的是读取清单，只有全流程审查保存了这些
// 字段。形状不符时对应字段保持为空，不影响工作项的其余详情。
func workItemActivity(kind string, payload, result []byte) WorkItemActivity {
	var activity WorkItemActivity
	var targetByCandidateIndex map[int]int
	switch kind {
	case "investigate":
		var input AgentAssignment
		if json.Unmarshal(payload, &input) == nil {
			activity.OpenQuestion = input.OpenQuestion
		}
	case "verify":
		var input struct {
			Target *WorkItemLocation `json:"target_location"`
			Items  []struct {
				Index       int              `json:"candidate_index"`
				CandidateID string           `json:"candidate_id"`
				Target      WorkItemLocation `json:"target_location"`
			} `json:"items"`
		}
		if json.Unmarshal(payload, &input) == nil {
			activity.Target = input.Target
			targetByCandidateIndex = make(map[int]int, len(input.Items))
			for _, item := range input.Items {
				targetByCandidateIndex[item.Index] = len(activity.BatchVerdicts)
				activity.BatchVerdicts = append(activity.BatchVerdicts, WorkItemBatchVerdict{CandidateID: item.CandidateID, Target: item.Target})
			}
		}
	}
	if len(result) == 0 {
		return activity
	}

	// 只返回界面使用的交接与结论字段。
	var saved struct {
		Handoffs   []AgentAssignment   `json:"handoffs"`
		Candidates []WorkItemCandidate `json:"candidates"`
		Excluded   []struct{}          `json:"excluded"`
		OpenItems  []struct{}          `json:"open_items"`
		Verdict    *WorkItemVerdict    `json:"verdict"`
		Items      []struct {
			Index   int              `json:"candidate_index"`
			Verdict *WorkItemVerdict `json:"verdict"`
		} `json:"items"`
	}
	if json.Unmarshal(result, &saved) != nil {
		return activity
	}
	switch kind {
	case "plan":
		activity.Assignments = saved.Handoffs
	case "investigate", "finalize":
		if saved.Candidates != nil {
			activity.Findings = &WorkItemFindings{Candidates: saved.Candidates, ExcludedCount: len(saved.Excluded), OpenCount: len(saved.OpenItems)}
		}
	case "verify":
		activity.Verdict = saved.Verdict
		for _, item := range saved.Items {
			if targetIndex, ok := targetByCandidateIndex[item.Index]; ok {
				activity.BatchVerdicts[targetIndex].Verdict = item.Verdict
			}
		}
	}
	return activity
}

// AgentPlan 读取单进程运行最新检查点里的规划分工。handoffs 由 Python 流水线保存
// 检查点时写入；并行运行的分工保存在 plan 工作项结果里，见 InspectWorkItem。
func (s *Store) AgentPlan(ctx context.Context, scanID, runID string) ([]AgentAssignment, error) {
	var raw []byte
	err := s.pool.QueryRow(ctx, `SELECT COALESCE(NULLIF((
		SELECT c.state->'handoffs' FROM checkpoints c
		WHERE c.scan_id = r.task_id AND c.run_id = r.id
		ORDER BY c.created_at DESC, c.id DESC LIMIT 1
	), 'null'::jsonb), '[]'::jsonb)
	FROM review_runs r WHERE r.task_id = $1::uuid AND r.id = $2::uuid`, scanID, runID).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrRunNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("read agent plan %s: %w", runID, err)
	}
	var assignments []AgentAssignment
	if err := json.Unmarshal(raw, &assignments); err != nil {
		return nil, fmt.Errorf("decode agent plan %s: %w", runID, err)
	}
	return assignments, nil
}

// OriginalWorkID 在调用方的事务内返回一个逻辑工作项最早代次的编号。
// 恢复会创建新的工作项编号，模型请求编号仍以最早的编号为前缀。
func OriginalWorkID(ctx context.Context, tx pgx.Tx, runID, workKey string) (string, error) {
	var id string
	err := tx.QueryRow(ctx, `SELECT id::text FROM work_items WHERE run_id = $1::uuid
		AND work_key = $2 ORDER BY generation LIMIT 1`, runID, workKey).Scan(&id)
	return id, err
}

// UpstreamResult 是一个上游工作项的结果；Data 是独立拷贝，可在查询结束后继续持有。
type UpstreamResult struct {
	Kind           string
	Key            string
	Data           []byte
	ScopeExpansion []byte
}

// UpstreamResults 返回某工作项的全部上游结果，按 kind 与 work_key 排序。
func (s *Store) UpstreamResults(ctx context.Context, workID string) ([]UpstreamResult, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT w.kind, w.work_key, w.result, w.payload->'scope_expansion'
		 FROM work_deps d JOIN work_items w ON w.id = d.upstream_id
		 WHERE d.downstream_id = $1::uuid ORDER BY w.kind, w.work_key`, workID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UpstreamResult
	for rows.Next() {
		var r UpstreamResult
		if err := rows.Scan(&r.Kind, &r.Key, &r.Data, &r.ScopeExpansion); err != nil {
			return nil, err
		}
		r.Data = append([]byte(nil), r.Data...)
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
