package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// ErrTaskNotFound 表示查询的 Task 不存在。CLI 层用它给出面向用户的提示，
// 避免把 pgx 的驱动错误类型暴露到上层。
var ErrTaskNotFound = errors.New("task not found")

// Task 对应 tasks 表（MVP 文档 §5.1）。SourcePath/SourceDigest/ImportError
// 用指针表达 NULL：importing 阶段三者均为 nil。
type Task struct {
	ID           int64
	Goal         string
	ImportStatus string
	SourcePath   *string
	SourceDigest *string
	ImportError  *string
	CreatedAt    time.Time
}

// CreateTask 插入一条 importing 状态的 Task 并返回完整行。
// 初始状态由插入方显式给出，不依赖数据库默认值（001 迁移未设 DEFAULT，
// 这一点由真实 PG 集成测试验证过）。目录布局由调用方决定：先用本方法
// 取得 ID，再创建 data/tasks/<id>/ 目录。
func (s *Store) CreateTask(ctx context.Context, goal string) (Task, error) {
	row := s.pool.QueryRow(ctx,
		`INSERT INTO tasks (goal, import_status) VALUES ($1, 'importing')
		 RETURNING id, goal, import_status, source_path, source_digest, import_error, created_at`,
		goal,
	)
	return scanTask(row)
}

// MarkTaskReady 在导入全部完成（源码已发布 + 清单已生成）后调用。
// 仅允许 importing → ready；影响行数为 0 说明任务不处于 importing（重复提交
// 或已失败），立即报错，防止覆盖 failed 的失败原因。
func (s *Store) MarkTaskReady(ctx context.Context, id int64, sourcePath, digest string) error {
	tag, err := s.pool.Exec(ctx,
		`UPDATE tasks
		 SET import_status = 'ready', source_path = $2, source_digest = $3
		 WHERE id = $1 AND import_status = 'importing'`,
		id, sourcePath, digest,
	)
	if err != nil {
		return fmt.Errorf("mark task %d ready: %w", id, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("mark task %d ready: task is not in importing state", id)
	}
	return nil
}

// MarkTaskFailed 记录导入失败原因并结束任务。import_error 截断到 2000 个
// rune（不是字节——按字节截会切断 UTF-8 序列，PostgreSQL 会拒绝该 UPDATE，
// 失败登记反而失败），防止异常路径产生超大行。
func (s *Store) MarkTaskFailed(ctx context.Context, id int64, importErr string) error {
	if r := []rune(importErr); len(r) > 2000 {
		importErr = string(r[:2000])
	}
	tag, err := s.pool.Exec(ctx,
		`UPDATE tasks
		 SET import_status = 'failed', import_error = $2
		 WHERE id = $1 AND import_status = 'importing'`,
		id, importErr,
	)
	if err != nil {
		return fmt.Errorf("mark task %d failed: %w", id, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("mark task %d failed: task is not in importing state", id)
	}
	return nil
}

// GetTask 按 ID 查询 Task；不存在时返回包装了 ErrTaskNotFound 的错误。
func (s *Store) GetTask(ctx context.Context, id int64) (Task, error) {
	row := s.pool.QueryRow(ctx,
		`SELECT id, goal, import_status, source_path, source_digest, import_error, created_at
		 FROM tasks WHERE id = $1`, id,
	)
	t, err := scanTask(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return Task{}, fmt.Errorf("get task %d: %w", id, ErrTaskNotFound)
	}
	return t, err
}

// ListTasks 按创建顺序返回全部 Task。M2 起 run 存在后，task list 在 CLI 层
// 关联最近一次 run；本方法保持单一职责，只查 tasks。
func (s *Store) ListTasks(ctx context.Context) ([]Task, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT id, goal, import_status, source_path, source_digest, import_error, created_at
		 FROM tasks ORDER BY id ASC`,
	)
	if err != nil {
		return nil, fmt.Errorf("list tasks: %w", err)
	}
	defer rows.Close()

	var tasks []Task
	for rows.Next() {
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

// rowScanner 是 pgx.Row（QueryRow 单行）与 pgx.Rows（查询迭代）共有的
// 扫描接口；scanTask 只依赖它，两种行类型走同一份列序映射。
type rowScanner interface {
	Scan(dest ...any) error
}

// scanTask 把一行 tasks 记录填入 Task。列序与本文件各 SELECT 的列序
// 一一对应（id, goal, import_status, source_path, source_digest,
// import_error, created_at），任一侧改动必须同步另一侧。
func scanTask(row rowScanner) (Task, error) {
	var t Task
	err := row.Scan(&t.ID, &t.Goal, &t.ImportStatus,
		&t.SourcePath, &t.SourceDigest, &t.ImportError, &t.CreatedAt)
	if err != nil {
		return Task{}, fmt.Errorf("scan task: %w", err)
	}
	return t, nil
}
