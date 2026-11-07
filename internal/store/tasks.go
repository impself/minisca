package store

import (
	"context"
	"fmt"
	"time"
)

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

// GetTask 按 ID 查询 Task；不存在返回错误。
func (s *Store) GetTask(ctx context.Context, id int64) (Task, error) {
	row := s.pool.QueryRow(ctx,
		`SELECT id, goal, import_status, source_path, source_digest, import_error, created_at
		 FROM tasks WHERE id = $1`, id,
	)
	return scanTask(row)
}

func scanTask(row interface {
	Scan(dest ...any) error
}) (Task, error) {
	var t Task
	err := row.Scan(&t.ID, &t.Goal, &t.ImportStatus, &t.SourcePath, &t.SourceDigest, &t.ImportError, &t.CreatedAt)
	if err != nil {
		return Task{}, fmt.Errorf("scan task: %w", err)
	}
	return t, nil
}
