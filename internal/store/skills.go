package store

import (
	"context"
	"fmt"
)

// Skill 是一条服务端管理的审查技能（需求模板）。
type Skill struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Prompt      string `json:"prompt"`
	IconKey     string `json:"icon_key"`
}

// ListSkills 返回全部技能（按创建时间稳定排序）。
func (s *Store) ListSkills(ctx context.Context) ([]Skill, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT id::text, title, description, prompt, icon_key FROM skills ORDER BY created_at, id`)
	if err != nil {
		return nil, fmt.Errorf("list skills: %w", err)
	}
	defer rows.Close()
	var out []Skill
	for rows.Next() {
		var sk Skill
		if err := rows.Scan(&sk.ID, &sk.Title, &sk.Description, &sk.Prompt, &sk.IconKey); err != nil {
			return nil, fmt.Errorf("scan skill: %w", err)
		}
		out = append(out, sk)
	}
	return out, rows.Err()
}

// CreateSkill 新建技能并返回编号。
func (s *Store) CreateSkill(ctx context.Context, sk Skill) (string, error) {
	var id string
	err := s.pool.QueryRow(ctx,
		`INSERT INTO skills (title, description, prompt, icon_key) VALUES ($1, $2, $3, $4) RETURNING id::text`,
		sk.Title, sk.Description, sk.Prompt, sk.IconKey).Scan(&id)
	if err != nil {
		return "", fmt.Errorf("create skill: %w", err)
	}
	return id, nil
}

// UpdateSkill 覆盖更新技能；不存在返回 ErrEvidenceNotFound。
func (s *Store) UpdateSkill(ctx context.Context, id string, sk Skill) error {
	tag, err := s.pool.Exec(ctx,
		`UPDATE skills SET title=$2, description=$3, prompt=$4, icon_key=$5, updated_at=now()
		 WHERE id=$1::uuid`, id, sk.Title, sk.Description, sk.Prompt, sk.IconKey)
	if err != nil {
		return fmt.Errorf("update skill %s: %w", id, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: skill %s", ErrEvidenceNotFound, id)
	}
	return nil
}

// DeleteSkill 删除技能。
func (s *Store) DeleteSkill(ctx context.Context, id string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM skills WHERE id=$1::uuid`, id)
	if err != nil {
		return fmt.Errorf("delete skill %s: %w", id, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: skill %s", ErrEvidenceNotFound, id)
	}
	return nil
}
