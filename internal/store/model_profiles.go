package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// ModelProfile 保存一组可复用的模型连接参数。APIKey 只在服务端内部使用，
// 对外 JSON 仅暴露 HasAPIKey 与脱敏后的 APIKeyMasked；空字段表示沿用基础配置。
type ModelProfile struct {
	ID             string    `json:"id"`
	Name           string    `json:"name"`
	Provider       string    `json:"provider"`
	BaseURL        string    `json:"base_url"`
	Model          string    `json:"model"`
	APIKey         string    `json:"-"`
	HasAPIKey      bool      `json:"has_api_key"`
	APIKeyMasked   string    `json:"api_key_masked,omitempty"`
	TimeoutSeconds int       `json:"timeout_seconds"`
	Enabled        bool      `json:"enabled"`
	IsActive       bool      `json:"is_active"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// ModelProfileInput 是创建与更新 profile 时允许修改的字段。
type ModelProfileInput struct {
	Name           string
	Provider       string
	BaseURL        string
	Model          string
	APIKey         string
	KeepAPIKey     bool
	TimeoutSeconds int
	Enabled        bool
	IsActive       bool
}

var ErrModelProfileNotFound = errors.New("model profile not found")

const modelProfileColumns = `id::text, name, provider, base_url, model, api_key, timeout_seconds, enabled, is_active, created_at, updated_at`

func maskAPIKey(key string) string {
	if key == "" {
		return ""
	}
	if len(key) <= 8 {
		return "****"
	}
	return key[:4] + "****" + key[len(key)-4:]
}

func fillAPIKeyMeta(p *ModelProfile) {
	p.HasAPIKey = p.APIKey != ""
	p.APIKeyMasked = maskAPIKey(p.APIKey)
}

func scanModelProfile(rows pgx.Rows) (ModelProfile, error) {
	var p ModelProfile
	if err := rows.Scan(&p.ID, &p.Name, &p.Provider, &p.BaseURL, &p.Model,
		&p.APIKey, &p.TimeoutSeconds, &p.Enabled, &p.IsActive, &p.CreatedAt, &p.UpdatedAt); err != nil {
		return ModelProfile{}, fmt.Errorf("scan model profile: %w", err)
	}
	fillAPIKeyMeta(&p)
	return p, nil
}

func scanModelProfileRow(row pgx.Row) (ModelProfile, error) {
	var p ModelProfile
	if err := row.Scan(&p.ID, &p.Name, &p.Provider, &p.BaseURL, &p.Model,
		&p.APIKey, &p.TimeoutSeconds, &p.Enabled, &p.IsActive, &p.CreatedAt, &p.UpdatedAt); err != nil {
		return ModelProfile{}, fmt.Errorf("scan model profile: %w", err)
	}
	fillAPIKeyMeta(&p)
	return p, nil
}

// CreateModelProfile 新建 profile 并返回完整记录；若指定为生效配置，同事务清除其余生效标记。
func (s *Store) CreateModelProfile(ctx context.Context, in ModelProfileInput) (ModelProfile, error) {
	active := in.IsActive && in.Enabled
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return ModelProfile{}, fmt.Errorf("begin create model profile: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if active {
		if _, err := tx.Exec(ctx, `UPDATE model_profiles SET is_active=false, updated_at=now() WHERE is_active`); err != nil {
			return ModelProfile{}, fmt.Errorf("clear active model profile: %w", err)
		}
	}
	p, err := scanModelProfileRow(tx.QueryRow(ctx,
		`INSERT INTO model_profiles (name, provider, base_url, model, api_key, timeout_seconds, enabled, is_active)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING `+modelProfileColumns,
		in.Name, in.Provider, in.BaseURL, in.Model, in.APIKey, in.TimeoutSeconds, in.Enabled, active,
	))
	if err != nil {
		return ModelProfile{}, fmt.Errorf("create model profile: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return ModelProfile{}, fmt.Errorf("commit create model profile: %w", err)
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

// ActiveModelProfile 返回当前生效且已启用的模型配置；未设置返回 nil。
func (s *Store) ActiveModelProfile(ctx context.Context) (*ModelProfile, error) {
	p, err := scanModelProfileRow(s.pool.QueryRow(ctx,
		`SELECT `+modelProfileColumns+` FROM model_profiles WHERE is_active=true AND enabled=true LIMIT 1`,
	))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get active model profile: %w", err)
	}
	return &p, nil
}

// ListModelProfiles 按生效优先、创建时间倒序分页返回 profile 与总数。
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
		 ORDER BY is_active DESC, created_at DESC, id DESC LIMIT $1 OFFSET $2`, limit, offset,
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
	active := in.IsActive && in.Enabled
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return ModelProfile{}, fmt.Errorf("begin update model profile %s: %w", id, err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if active {
		if _, err := tx.Exec(ctx,
			`UPDATE model_profiles SET is_active=false, updated_at=now() WHERE is_active AND id<>$1::uuid`, id,
		); err != nil {
			return ModelProfile{}, fmt.Errorf("clear other active model profiles: %w", err)
		}
	}
	var p ModelProfile
	if in.KeepAPIKey {
		p, err = scanModelProfileRow(tx.QueryRow(ctx,
			`UPDATE model_profiles SET name=$2, provider=$3, base_url=$4, model=$5,
			 timeout_seconds=$6, enabled=$7, is_active=$8, updated_at=now()
			 WHERE id=$1::uuid RETURNING `+modelProfileColumns,
			id, in.Name, in.Provider, in.BaseURL, in.Model, in.TimeoutSeconds, in.Enabled, active,
		))
	} else {
		p, err = scanModelProfileRow(tx.QueryRow(ctx,
			`UPDATE model_profiles SET name=$2, provider=$3, base_url=$4, model=$5,
			 api_key=$6, timeout_seconds=$7, enabled=$8, is_active=$9, updated_at=now()
			 WHERE id=$1::uuid RETURNING `+modelProfileColumns,
			id, in.Name, in.Provider, in.BaseURL, in.Model, in.APIKey, in.TimeoutSeconds, in.Enabled, active,
		))
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return ModelProfile{}, fmt.Errorf("%w: %s", ErrModelProfileNotFound, id)
	}
	if err != nil {
		return ModelProfile{}, fmt.Errorf("update model profile %s: %w", id, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return ModelProfile{}, fmt.Errorf("commit update model profile %s: %w", id, err)
	}
	return p, nil
}

// ActivateModelProfile 将指定配置设为当前生效（同时自动启用并取消其余生效标记）。
func (s *Store) ActivateModelProfile(ctx context.Context, id string) (ModelProfile, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return ModelProfile{}, fmt.Errorf("begin activate model profile %s: %w", id, err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx,
		`UPDATE model_profiles SET is_active=false, updated_at=now() WHERE is_active AND id<>$1::uuid`, id,
	); err != nil {
		return ModelProfile{}, fmt.Errorf("clear active model profile: %w", err)
	}
	p, err := scanModelProfileRow(tx.QueryRow(ctx,
		`UPDATE model_profiles SET enabled=true, is_active=true, updated_at=now()
		 WHERE id=$1::uuid RETURNING `+modelProfileColumns, id,
	))
	if errors.Is(err, pgx.ErrNoRows) {
		return ModelProfile{}, fmt.Errorf("%w: %s", ErrModelProfileNotFound, id)
	}
	if err != nil {
		return ModelProfile{}, fmt.Errorf("activate model profile %s: %w", id, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return ModelProfile{}, fmt.Errorf("commit activate model profile %s: %w", id, err)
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
