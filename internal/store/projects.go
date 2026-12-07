package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Project 是一条项目管理记录。
type Project struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// ProjectInput 是创建与更新项目时允许修改的字段。
type ProjectInput struct {
	Name        string
	Description string
}

var ErrProjectNotFound = errors.New("project not found")

// CreateProject 新建项目并返回完整记录。
func (s *Store) CreateProject(ctx context.Context, in ProjectInput) (Project, error) {
	var p Project
	err := s.pool.QueryRow(ctx,
		`INSERT INTO projects (name, description) VALUES ($1, $2)
		 RETURNING id::text, name, description, created_at, updated_at`,
		in.Name, in.Description,
	).Scan(&p.ID, &p.Name, &p.Description, &p.CreatedAt, &p.UpdatedAt)
	if err != nil {
		return Project{}, fmt.Errorf("create project: %w", err)
	}
	return p, nil
}

// GetProject 按编号读取项目；不存在返回 ErrProjectNotFound。
func (s *Store) GetProject(ctx context.Context, id string) (Project, error) {
	var p Project
	err := s.pool.QueryRow(ctx,
		`SELECT id::text, name, description, created_at, updated_at FROM projects WHERE id=$1::uuid`, id,
	).Scan(&p.ID, &p.Name, &p.Description, &p.CreatedAt, &p.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Project{}, fmt.Errorf("%w: %s", ErrProjectNotFound, id)
	}
	if err != nil {
		return Project{}, fmt.Errorf("get project %s: %w", id, err)
	}
	return p, nil
}

// likePattern 把搜索词转成 ILIKE 字面匹配模式：转义反斜杠与 %、_ 通配符。
func likePattern(query string) string {
	escaped := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(query)
	return "%" + escaped + "%"
}

// likeFilter 展开 ILIKE 过滤条件：无搜索词时 filter 为 "TRUE" 原样返回，
// 否则把参数编号代入 filter 中的每个 $%d 占位（多列匹配每列一个占位，
// 重复传同一编号）。
func likeFilter(filter string, index ...any) string {
	if filter == "TRUE" {
		return filter
	}
	return fmt.Sprintf(filter, index...)
}

// ListProjects 按名称/描述字面匹配并分页返回项目与总数。
func (s *Store) ListProjects(ctx context.Context, limit, offset int, query string) ([]Project, int, error) {
	args := []any{limit, offset}
	filter := "TRUE"
	if query != "" {
		args = append(args, likePattern(query))
		filter = `(name ILIKE $%d::text ESCAPE '\' OR description ILIKE $%d::text ESCAPE '\')`
	}
	var total int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM projects WHERE `+likeFilter(filter, 1, 1), args[2:]...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count projects: %w", err)
	}
	if offset >= total {
		return []Project{}, total, nil
	}
	rows, err := s.pool.Query(ctx,
		`SELECT id::text, name, description, created_at, updated_at FROM projects WHERE `+likeFilter(filter, 3, 3)+
			` ORDER BY created_at DESC, id DESC LIMIT $1 OFFSET $2`, args...,
	)
	if err != nil {
		return nil, 0, fmt.Errorf("list projects: %w", err)
	}
	defer rows.Close()
	projects := []Project{}
	for rows.Next() {
		var p Project
		if err := rows.Scan(&p.ID, &p.Name, &p.Description, &p.CreatedAt, &p.UpdatedAt); err != nil {
			return nil, 0, fmt.Errorf("scan project: %w", err)
		}
		projects = append(projects, p)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("list projects: %w", err)
	}
	return projects, total, nil
}

// UpdateProject 修改项目字段；不存在返回 ErrProjectNotFound。
func (s *Store) UpdateProject(ctx context.Context, id string, in ProjectInput) (Project, error) {
	var p Project
	err := s.pool.QueryRow(ctx,
		`UPDATE projects SET name=$2, description=$3, updated_at=now()
		 WHERE id=$1::uuid
		 RETURNING id::text, name, description, created_at, updated_at`,
		id, in.Name, in.Description,
	).Scan(&p.ID, &p.Name, &p.Description, &p.CreatedAt, &p.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Project{}, fmt.Errorf("%w: %s", ErrProjectNotFound, id)
	}
	if err != nil {
		return Project{}, fmt.Errorf("update project %s: %w", id, err)
	}
	return p, nil
}

// DeleteProject 删除项目；关联的任务与会话字段由外键置空。
func (s *Store) DeleteProject(ctx context.Context, id string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM projects WHERE id=$1::uuid`, id)
	if err != nil {
		return fmt.Errorf("delete project %s: %w", id, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: %s", ErrProjectNotFound, id)
	}
	return nil
}

// SetTaskProject 把审查任务关联到项目；projectID 为 nil 表示清空关联。
func (s *Store) SetTaskProject(ctx context.Context, taskID string, projectID *string) error {
	tag, err := s.pool.Exec(ctx,
		`UPDATE tasks SET project_id=$2::uuid WHERE id=$1::uuid`, taskID, projectID,
	)
	return associationError("set task project", taskID, tag, err, ErrTaskNotFound, ErrProjectNotFound)
}

// SetAgentSessionProject 把通用会话关联到项目；projectID 为 nil 表示清空关联。
func (s *Store) SetAgentSessionProject(ctx context.Context, sessionID string, projectID *string) error {
	tag, err := s.pool.Exec(ctx,
		`UPDATE agent_sessions SET project_id=$2::uuid, updated_at=now() WHERE id=$1::uuid`, sessionID, projectID,
	)
	return associationError("set agent session project", sessionID, tag, err, ErrAgentSessionNotFound, ErrProjectNotFound)
}

// associationError 把更新关联时的两种可预期失败（主体不存在、外键目标不存在）
// 映射为具名错误，其他数据库错误原样包装。
func associationError(op, id string, tag pgconn.CommandTag, err error, notFound, refNotFound error) error {
	if err != nil {
		if isForeignKeyViolation(err) {
			return fmt.Errorf("%w: %s", refNotFound, id)
		}
		return fmt.Errorf("%s %s: %w", op, id, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: %s", notFound, id)
	}
	return nil
}

func isForeignKeyViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23503"
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}
