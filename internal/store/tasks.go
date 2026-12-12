package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// ErrTaskNotFound 表示查询的 Task 不存在。CLI 层用它给出面向用户的提示，
// 避免把 pgx 的驱动错误类型暴露到上层。
var ErrTaskNotFound = errors.New("task not found")

// ErrDuplicateTaskKey 表示 idempotency_key 唯一索引冲突：该提交键已被使用。
// 上层按键查回已有任务并比对内容摘要，决定幂等命中还是内容冲突。
var ErrDuplicateTaskKey = errors.New("duplicate task idempotency key")

// ErrTaskRunning 表示任务正在导入或有运行处于 running 状态，暂不允许删除。
var ErrTaskRunning = errors.New("task is importing or running")

// AffectedEntrypoint 是增量变更文件命中的攻击面入口摘要。
type AffectedEntrypoint struct {
	ID            string `json:"id"`
	Kind          string `json:"kind"`
	Method        string `json:"method,omitempty"`
	Route         string `json:"route"`
	HandlerSymbol string `json:"handler_symbol,omitempty"`
	Path          string `json:"path"`
	Start         int    `json:"start"`
	End           int    `json:"end"`
}

type ChangedLineRange struct {
	Start int `json:"start"`
	End   int `json:"end"`
}

// SnapshotDiffSummary 记录基准版本与新版之间的文件变更和受影响入口。
type SnapshotDiffSummary struct {
	BaseTaskID                string                        `json:"base_task_id"`
	BaseCommit                string                        `json:"base_commit,omitempty"`
	HeadCommit                string                        `json:"head_commit,omitempty"`
	Added                     []string                      `json:"added"`
	Modified                  []string                      `json:"modified"`
	Deleted                   []string                      `json:"deleted"`
	ChangedLines              map[string][]ChangedLineRange `json:"changed_lines,omitempty"`
	AffectedEntrypoints       []AffectedEntrypoint          `json:"affected_entrypoints,omitempty"`
	AffectedEntrypointsStatus string                        `json:"affected_entrypoints_status,omitempty"`
	ExpandedReason            string                        `json:"expanded_reason,omitempty"`
	Unchanged                 bool                          `json:"unchanged,omitempty"`
}

// Task 对应 tasks 表。ID 为 uuid 字符串（服务端 uuidv7()
// 生成、时间有序），Go 侧统一用 string 承载，SQL 里以显式 cast 往来。
// SourcePath/SourceDigest/ImportError 用指针表达 NULL：importing 阶段均为 nil。
type Task struct {
	ID                  string
	Goal                string
	ImportStatus        string
	SourceKind          string
	GitURL              *string
	GitRef              *string
	GitCommit           *string
	BaseTaskID          *string
	DiffSummary         *SnapshotDiffSummary
	SourcePath          *string
	SourceDigest        *string
	ImportError         *string
	IdempotencyKey      *string
	ContentDigest       *string
	ProjectID           *string
	CreatedAt           time.Time
	AnalyzePaths        []string
	DenyReadPaths       []string
	HasRunningRun       bool
	HasPausedRun        bool
	PendingVerdictCount int
}

type TaskInput struct {
	Goal           string
	SourceKind     string
	GitURL         *string
	GitRef         *string
	GitCommit      *string
	ProjectID      *string
	BaseTaskID     *string
	IdempotencyKey *string
	ContentDigest  *string
	AnalyzePaths   []string
	DenyReadPaths  []string
	StartPending   bool
}

const taskColumns = `id::text, goal, import_status, source_kind, git_url, git_ref, git_commit,
	base_task_id::text, diff_summary, source_path, source_digest, import_error,
	idempotency_key, content_digest, project_id::text, created_at, analyze_paths, deny_read_paths`

// CreateTask 插入一条 importing 状态的 Task 并在同一事务写入 import.started
// 事件。初始状态由插入方显式给出；ID 由 uuidv7() 默认生成，经 RETURNING
// id::text 取回。目录布局由调用方决定：先用本方法取得 ID，再创建
// data/tasks/<id>/ 目录。idemKey 与 contentDigest 为 nil 表示未携带提交键；
// 携带时由唯一索引保证一键一任务。
func (s *Store) CreateTask(ctx context.Context, input TaskInput) (Task, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Task{}, fmt.Errorf("begin create task: %w", err)
	}
	defer tx.Rollback(ctx)

	sourceKind := input.SourceKind
	if sourceKind == "" {
		sourceKind = "zip"
	}
	row := tx.QueryRow(ctx,
		`INSERT INTO tasks (goal, import_status, source_kind, git_url, git_ref, git_commit, base_task_id,
		                    idempotency_key, content_digest, analyze_paths, deny_read_paths, start_pending, project_id)
		 VALUES ($1, 'importing', $2, $3, $4, $5, $6::uuid, $7, $8, COALESCE($9::text[], '{}'), COALESCE($10::text[], '{}'), $11, $12::uuid)
		 RETURNING `+taskColumns,
		input.Goal, sourceKind, input.GitURL, input.GitRef, input.GitCommit, input.BaseTaskID,
		input.IdempotencyKey, input.ContentDigest, input.AnalyzePaths, input.DenyReadPaths, input.StartPending, input.ProjectID,
	)
	task, err := scanTask(row)
	if isUniqueViolation(err) {
		return Task{}, fmt.Errorf("%w: %s", ErrDuplicateTaskKey, *input.IdempotencyKey)
	}
	if err != nil {
		return Task{}, err
	}
	if err := emitEvent(ctx, tx, task.ID, EventImportStarted, map[string]any{"goal": input.Goal}); err != nil {
		return Task{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Task{}, fmt.Errorf("commit create task: %w", err)
	}
	return task, nil
}

// GetTaskByIdempotencyKey 按提交键查询 Task，冲突处理时用于取回已有任务。
func (s *Store) GetTaskByIdempotencyKey(ctx context.Context, key string) (Task, error) {
	row := s.pool.QueryRow(ctx,
		`SELECT `+taskColumns+`
		 FROM tasks WHERE idempotency_key = $1`, key,
	)
	t, err := scanTask(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return Task{}, fmt.Errorf("get task by key %s: %w", key, ErrTaskNotFound)
	}
	return t, err
}

// MarkTaskReady 在导入全部完成（源码已发布 + 清单已生成）后调用。
// 仅允许 importing → ready；UPDATE 与 import.completed 事件在同一事务：
// UPDATE 取得 tasks 行排他锁后分配事件序号。影响行数为 0 说明任务不处于
// importing（重复提交或已失败），立即报错，防止覆盖 failed 的失败原因。
func (s *Store) MarkTaskReady(ctx context.Context, id string, sourcePath, digest string, fileCount int) error {
	return s.MarkTaskReadyWithDiff(ctx, id, sourcePath, digest, fileCount, nil, nil)
}

// MarkTaskReadyWithDiff 在 MarkTaskReady 同一事务内可选写入增量分析路径与快照差异摘要。
func (s *Store) MarkTaskReadyWithDiff(ctx context.Context, id, sourcePath, digest string, fileCount int, analyzePaths []string, diff *SnapshotDiffSummary) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin mark ready: %w", err)
	}
	defer tx.Rollback(ctx)

	var diffJSON []byte
	if diff != nil {
		diffJSON, err = json.Marshal(diff)
		if err != nil {
			return fmt.Errorf("marshal diff summary: %w", err)
		}
	}

	tag, err := tx.Exec(ctx,
		`UPDATE tasks
		 SET import_status = 'ready',
		     source_path = $2,
		     source_digest = $3,
		     analyze_paths = COALESCE($4::text[], analyze_paths),
		     diff_summary = COALESCE($5::jsonb, diff_summary)
		 WHERE id = $1::uuid AND import_status = 'importing'`,
		id, sourcePath, digest, analyzePaths, diffJSON,
	)
	if err != nil {
		return fmt.Errorf("mark task %s ready: %w", id, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("mark task %s ready: task is not in importing state", id)
	}
	if err := emitEvent(ctx, tx, id, EventImportCompleted, map[string]any{
		"snapshot_digest": digest,
		"file_count":      fileCount,
	}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// MarkTaskFailed 记录导入失败原因并结束任务，与 import.failed 事件同事务。
// import_error 截断到 2000 个 rune（不是字节——按字节截会切断 UTF-8 序列，
// PostgreSQL 会拒绝该 UPDATE，失败登记反而失败），防止异常路径产生超大行。
func (s *Store) MarkTaskFailed(ctx context.Context, id string, importErr string) error {
	if r := []rune(importErr); len(r) > 2000 {
		importErr = string(r[:2000])
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin mark failed: %w", err)
	}
	defer tx.Rollback(ctx)

	tag, err := tx.Exec(ctx,
		`UPDATE tasks
		 SET import_status = 'failed', import_error = $2, start_pending = false
		 WHERE id = $1::uuid AND import_status = 'importing'`,
		id, importErr,
	)
	if err != nil {
		return fmt.Errorf("mark task %s failed: %w", id, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("mark task %s failed: task is not in importing state", id)
	}
	if err := emitEvent(ctx, tx, id, EventImportFailed, map[string]any{"reason": importErr}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// GetTask 按 ID 查询 Task；不存在时返回包装了 ErrTaskNotFound 的错误。
func (s *Store) GetTask(ctx context.Context, id string) (Task, error) {
	row := s.pool.QueryRow(ctx,
		`SELECT `+taskColumns+`
		 FROM tasks WHERE id = $1::uuid`, id,
	)
	t, err := scanTask(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return Task{}, fmt.Errorf("get task %s: %w", id, ErrTaskNotFound)
	}
	return t, err
}

// ListTasks 按创建顺序返回全部 Task。排序语义以 created_at 为准：
// uuidv7 仅保证单后端内单调，并发写入没有全局顺序保证，id 只作确定性
// tiebreak。run 存在后，task list 在 CLI 层关联最近一次 run。
func (s *Store) ListTasks(ctx context.Context) ([]Task, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT `+taskColumns+`
		 FROM tasks ORDER BY created_at ASC, id ASC`,
	)
	if err != nil {
		return nil, fmt.Errorf("list tasks: %w", err)
	}
	defer rows.Close()

	var tasks []Task
	for rows.Next() {
		// 复用 scanTask：SELECT 列序与 Scan 目标的映射只维护一份，
		// 加列时只改 scanTask 一处。
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		tasks = append(tasks, t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list tasks: %w", err)
	}
	return tasks, nil
}

// ListTasksPage 按创建时间倒序返回一页 Task 及总数（最新会话在第一页，
// 供侧栏首屏展示当前会话）；CLI 的 ListTasks 仍为升序。query 非空时按
// goal 模糊匹配（% 与 _ 按字面匹配）。总数与取页分两次查询，个人使用
// 数据量小，不需要窗口函数。
func (s *Store) ListTasksPage(ctx context.Context, limit, offset int, query string) ([]Task, int, error) {
	args := []any{limit, offset}
	like := "TRUE"
	if query != "" {
		// ILIKE 参数需要显式类型（42P18）；count 与取页的参数编号不同，
		// 由 likeFilter 分别代入。
		args = append(args, likePattern(query))
		like = "goal ILIKE $%d::text ESCAPE '\\'"
	}
	var total int
	if err := s.pool.QueryRow(ctx,
		`SELECT count(*) FROM tasks WHERE `+likeFilter(like, 1), args[2:]...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count tasks: %w", err)
	}
	if offset >= total {
		return []Task{}, total, nil
	}
	rows, err := s.pool.Query(ctx,
		`SELECT `+taskColumns+`,
			EXISTS(SELECT 1 FROM review_runs rr WHERE rr.task_id = t.id AND rr.status = 'running'),
			EXISTS(SELECT 1 FROM review_runs rr WHERE rr.task_id = t.id AND rr.status = 'paused'),
			COALESCE(lr.pending_verdicts, 0)
		 FROM tasks t
		 LEFT JOIN LATERAL (
			SELECT GREATEST(
				CASE WHEN jsonb_typeof(r.report->'candidates') = 'array'
					THEN jsonb_array_length(r.report->'candidates')
					ELSE 0
				END - (
					SELECT count(*) FROM candidate_annotations a
					WHERE a.run_id = r.id AND a.kind = 'candidate'
				),
				0
			)::int AS pending_verdicts
			FROM review_runs r
			WHERE r.task_id = t.id AND r.status IN ('completed', 'paused') AND r.report IS NOT NULL
			ORDER BY r.started_at DESC, r.id DESC
			LIMIT 1
		 ) lr ON TRUE
		 WHERE `+likeFilter(like, 3)+`
		 ORDER BY t.created_at DESC, t.id DESC LIMIT $1 OFFSET $2`, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("list tasks page: %w", err)
	}
	defer rows.Close()

	tasks := []Task{}
	for rows.Next() {
		var t Task
		var diffRaw []byte
		if err := rows.Scan(append(taskDest(&t, &diffRaw), &t.HasRunningRun, &t.HasPausedRun, &t.PendingVerdictCount)...); err != nil {
			return nil, 0, fmt.Errorf("scan task page: %w", err)
		}
		if err := decodeTaskDiff(&t, diffRaw); err != nil {
			return nil, 0, err
		}
		tasks = append(tasks, t)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("list tasks page: %w", err)
	}
	return tasks, total, nil
}

func taskDest(t *Task, diffRaw *[]byte) []any {
	return []any{
		&t.ID, &t.Goal, &t.ImportStatus, &t.SourceKind, &t.GitURL, &t.GitRef, &t.GitCommit,
		&t.BaseTaskID, diffRaw, &t.SourcePath, &t.SourceDigest, &t.ImportError,
		&t.IdempotencyKey, &t.ContentDigest, &t.ProjectID, &t.CreatedAt, &t.AnalyzePaths, &t.DenyReadPaths,
	}
}

func decodeTaskDiff(t *Task, raw []byte) error {
	if len(raw) == 0 {
		return nil
	}
	var diff SnapshotDiffSummary
	if err := json.Unmarshal(raw, &diff); err != nil {
		return fmt.Errorf("decode task diff_summary: %w", err)
	}
	t.DiffSummary = &diff
	return nil
}

// scanTask 把 tasks 的 SELECT 列序映射到 Task 字段。SELECT 与此处任一侧
// 改动必须同步另一侧；ListTasks/CreateTask/GetTask 共用本函数。
func scanTask(row interface {
	Scan(dest ...any) error
}) (Task, error) {
	var t Task
	var diffRaw []byte
	if err := row.Scan(taskDest(&t, &diffRaw)...); err != nil {
		return Task{}, fmt.Errorf("scan task: %w", err)
	}
	if err := decodeTaskDiff(&t, diffRaw); err != nil {
		return Task{}, err
	}
	return t, nil
}

// DeleteTask 在单事务内按外键依赖顺序删除指定审查会话及其关联记录。
// 任务不存在返回 ErrTaskNotFound；处于 importing 或存在 running 运行时返回 ErrTaskRunning。
func (s *Store) DeleteTask(ctx context.Context, id string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin delete task: %w", err)
	}
	defer tx.Rollback(ctx)

	var importStatus string
	var startPending bool
	err = tx.QueryRow(ctx,
		`SELECT import_status, start_pending FROM tasks WHERE id=$1::uuid FOR UPDATE`, id,
	).Scan(&importStatus, &startPending)
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("%w: %s", ErrTaskNotFound, id)
	}
	if err != nil {
		return fmt.Errorf("lock task %s: %w", id, err)
	}
	if importStatus == "importing" || startPending {
		return ErrTaskRunning
	}

	var hasRunning bool
	if err := tx.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM review_runs WHERE task_id=$1::uuid AND status='running')`, id,
	).Scan(&hasRunning); err != nil {
		return fmt.Errorf("check running runs for %s: %w", id, err)
	}
	if hasRunning {
		return ErrTaskRunning
	}

	steps := []string{
		`DELETE FROM candidate_annotations WHERE run_id IN (SELECT id FROM review_runs WHERE task_id=$1::uuid)`,
		`DELETE FROM scan_events WHERE scan_id=$1::uuid`,
		`DELETE FROM checkpoints WHERE scan_id=$1::uuid`,
		`UPDATE review_runs SET parent_run_id=NULL WHERE task_id=$1::uuid AND parent_run_id IS NOT NULL`,
		`DELETE FROM review_runs WHERE task_id=$1::uuid`,
		`DELETE FROM tasks WHERE id=$1::uuid`,
	}
	for _, stmt := range steps {
		if _, err := tx.Exec(ctx, stmt, id); err != nil {
			return fmt.Errorf("delete task %s dependencies: %w", id, err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit delete task %s: %w", id, err)
	}
	return nil
}
