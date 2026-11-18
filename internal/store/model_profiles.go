package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// ModelProfile 保存一组可复用的模型连接参数。API 密钥不在本表，
// 发送时只从基础配置读取；空的连接字段表示沿用基础配置。
type ModelProfile struct {
	ID             string    `json:"id"`
	Name           string    `json:"name"`
	Provider       string    `json:"provider"`
	BaseURL        string    `json:"base_url"`
	Model          string    `json:"model"`
	TimeoutSeconds int       `json:"timeout_seconds"`
	Enabled        bool      `json:"enabled"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// ModelProfileInput 是创建与更新 profile 时允许修改的字段。
type ModelProfileInput struct {
	Name           string
	Provider       string
	BaseURL        string
	Model          string
	TimeoutSeconds int
	Enabled        bool
}

var ErrModelProfileNotFound = errors.New("model profile not found")

const modelProfileColumns = `id::text, name, provider, base_url, model, timeout_seconds, enabled, created_at, updated_at`

func scanModelProfile(rows pgx.Rows) (ModelProfile, error) {
	var p ModelProfile
	if err := rows.Scan(&p.ID, &p.Name, &p.Provider, &p.BaseURL, &p.Model,
		&p.TimeoutSeconds, &p.Enabled, &p.CreatedAt, &p.UpdatedAt); err != nil {
		return ModelProfile{}, fmt.Errorf("scan model profile: %w", err)
	}
	return p, nil
}

func scanModelProfileRow(row pgx.Row) (ModelProfile, error) {
	var p ModelProfile
	if err := row.Scan(&p.ID, &p.Name, &p.Provider, &p.BaseURL, &p.Model,
		&p.TimeoutSeconds, &p.Enabled, &p.CreatedAt, &p.UpdatedAt); err != nil {
		return ModelProfile{}, fmt.Errorf("scan model profile: %w", err)
	}
	return p, nil
}

// CreateModelProfile 新建 profile 并返回完整记录。
func (s *Store) CreateModelProfile(ctx context.Context, in ModelProfileInput) (ModelProfile, error) {
	p, err := scanModelProfileRow(s.pool.QueryRow(ctx,
		`INSERT INTO model_profiles (name, provider, base_url, model, timeout_seconds, enabled)
		 VALUES ($1, $2, $3, $4, $5, $6) RETURNING `+modelProfileColumns,
		in.Name, in.Provider, in.BaseURL, in.Model, in.TimeoutSeconds, in.Enabled,
	))
	if err != nil {
		return ModelProfile{}, fmt.Errorf("create model profile: %w", err)
	}
	return p, nil
}

// GetModelProfile 按编号读取 profile；不存在返回 ErrModelProfileNotFound。
func (s *Store) GetModelProfile(ctx context.Context, id string) (ModelProfile, error) {
	p, err := scanModelProfileRow(s.pool.QueryRow(ctx,
		`SELECT `+modelProfileColumns+` FROM model_profiles WHERE id=$1::uuid`, id,
	))
	if errors.Is(err, pgx.ErrNoRows) {
		return ModelProfile{}, fmt.Errorf("%w: %s", ErrModelProfileNotFound, id)
	}
	if err != nil {
		return ModelProfile{}, fmt.Errorf("get model profile %s: %w", id, err)
	}
	return p, nil
}

// ListModelProfiles 按创建时间倒序分页返回 profile 与总数。
func (s *Store) ListModelProfiles(ctx context.Context, limit, offset int) ([]ModelProfile, int, error) {
	var total int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM model_profiles`).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count model profiles: %w", err)
	}
	if offset >= total {
		return []ModelProfile{}, total, nil
	}
	rows, err := s.pool.Query(ctx,
		`SELECT `+modelProfileColumns+` FROM model_profiles
		 ORDER BY created_at DESC, id DESC LIMIT $1 OFFSET $2`, limit, offset,
	)
	if err != nil {
		return nil, 0, fmt.Errorf("list model profiles: %w", err)
	}
	defer rows.Close()
	profiles := []ModelProfile{}
	for rows.Next() {
		p, err := scanModelProfile(rows)
		if err != nil {
			return nil, 0, err
		}
		profiles = append(profiles, p)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("list model profiles: %w", err)
	}
	return profiles, total, nil
}

// UpdateModelProfile 修改 profile 字段；不存在返回 ErrModelProfileNotFound。
func (s *Store) UpdateModelProfile(ctx context.Context, id string, in ModelProfileInput) (ModelProfile, error) {
	p, err := scanModelProfileRow(s.pool.QueryRow(ctx,
		`UPDATE model_profiles SET name=$2, provider=$3, base_url=$4, model=$5,
		 timeout_seconds=$6, enabled=$7, updated_at=now()
		 WHERE id=$1::uuid RETURNING `+modelProfileColumns,
		id, in.Name, in.Provider, in.BaseURL, in.Model, in.TimeoutSeconds, in.Enabled,
	))
	if errors.Is(err, pgx.ErrNoRows) {
		return ModelProfile{}, fmt.Errorf("%w: %s", ErrModelProfileNotFound, id)
	}
	if err != nil {
		return ModelProfile{}, fmt.Errorf("update model profile %s: %w", id, err)
	}
	return p, nil
}

// DeleteModelProfile 删除 profile；会话上的引用由外键置空。
func (s *Store) DeleteModelProfile(ctx context.Context, id string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM model_profiles WHERE id=$1::uuid`, id)
	if err != nil {
		return fmt.Errorf("delete model profile %s: %w", id, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: %s", ErrModelProfileNotFound, id)
	}
	return nil
}

// SetAgentSessionModel 为会话选择 profile；profileID 为 nil 表示清空并回退默认配置。
func (s *Store) SetAgentSessionModel(ctx context.Context, sessionID string, profileID *string) error {
	tag, err := s.pool.Exec(ctx,
		`UPDATE agent_sessions SET model_profile_id=$2::uuid, updated_at=now() WHERE id=$1::uuid`, sessionID, profileID,
	)
	return associationError("set agent session model", sessionID, tag, err, ErrAgentSessionNotFound, ErrModelProfileNotFound)
}
