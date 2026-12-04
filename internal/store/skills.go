package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// ErrSourceRunNotFound 表示创建技能时指定的来源运行不存在。
var ErrSourceRunNotFound = errors.New("source run not found")

// Skill 是一条 Agent 技能包摘要：包含标准 SKILL.md、解析出的元数据/指令、技术标签及附属文件统计。
type Skill struct {
	ID           string   `json:"id"`
	Slug         string   `json:"slug"`
	Title        string   `json:"title"`
	Description  string   `json:"description"`
	Instructions string   `json:"instructions"`
	SkillMD      string   `json:"skill_md"`
	IconKey      string   `json:"icon_key"`
	Tags         []string `json:"tags"`
	SourceRunID  *string  `json:"source_run_id,omitempty"`
	FileCount    int      `json:"file_count"`
	HasScripts   bool     `json:"has_scripts"`
}

func nonNilTags(tags []string) []string {
	if tags == nil {
		return []string{}
	}
	return tags
}

// SkillFileMeta 是技能包内单个附属文件的元信息（用于目录树列表展示）。
type SkillFileMeta struct {
	Binary    bool      `json:"binary"`
	Path      string    `json:"path"`
	SizeBytes int       `json:"size_bytes"`
	UpdatedAt time.Time `json:"updated_at"`
}

// SkillFile 是技能包内单个附属文件的完整记录（含只读/编辑正文）。
type SkillFile struct {
	Binary    bool      `json:"binary"`
	Path      string    `json:"path"`
	Content   string    `json:"content"`
	SizeBytes int       `json:"size_bytes"`
	UpdatedAt time.Time `json:"updated_at"`
}

// SkillDetail 是单个技能包的完整信息（主文档 SKILL.md + 全部附属文件清单）。
type SkillDetail struct {
	Skill
	Files []SkillFileMeta `json:"files"`
}

// ListSkills 返回全部技能（按创建时间稳定排序，附带附属文件数量与脚本标记）。
func (s *Store) ListSkills(ctx context.Context) ([]Skill, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT s.id::text, s.slug, s.title, s.description, s.instructions, s.skill_md, s.icon_key,
		       s.tags, s.source_run_id::text,
		       COUNT(f.id)::int AS file_count,
		       COALESCE(BOOL_OR(f.path LIKE 'scripts/%'), false) AS has_scripts
		FROM skills s
		LEFT JOIN skill_files f ON f.skill_id = s.id
		GROUP BY s.id
		ORDER BY s.created_at, s.id`)
	if err != nil {
		return nil, fmt.Errorf("list skills: %w", err)
	}
	defer rows.Close()
	out := make([]Skill, 0)
	for rows.Next() {
		var sk Skill
		if err := rows.Scan(
			&sk.ID, &sk.Slug, &sk.Title, &sk.Description, &sk.Instructions,
			&sk.SkillMD, &sk.IconKey, &sk.Tags, &sk.SourceRunID, &sk.FileCount, &sk.HasScripts,
		); err != nil {
			return nil, fmt.Errorf("scan skill: %w", err)
		}
		sk.Tags = nonNilTags(sk.Tags)
		out = append(out, sk)
	}
	return out, rows.Err()
}

// GetSkill 返回单个技能包的完整元数据、SKILL.md 与附属文件清单。
func (s *Store) GetSkill(ctx context.Context, id string) (SkillDetail, error) {
	var detail SkillDetail
	err := s.pool.QueryRow(ctx, `
		SELECT id::text, slug, title, description, instructions, skill_md, icon_key, tags, source_run_id::text
		FROM skills WHERE id=$1::uuid`, id).Scan(
		&detail.ID, &detail.Slug, &detail.Title, &detail.Description,
		&detail.Instructions, &detail.SkillMD, &detail.IconKey, &detail.Tags, &detail.SourceRunID,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return SkillDetail{}, fmt.Errorf("%w: skill %s", ErrEvidenceNotFound, id)
	}
	if err != nil {
		return SkillDetail{}, fmt.Errorf("get skill %s: %w", id, err)
	}
	detail.Tags = nonNilTags(detail.Tags)
	files, err := s.ListSkillFiles(ctx, id)
	if err != nil {
		return SkillDetail{}, err
	}
	detail.Files = files
	detail.FileCount = len(files)
	for _, f := range files {
		if len(f.Path) >= 8 && f.Path[:8] == "scripts/" {
			detail.HasScripts = true
			break
		}
	}
	return detail, nil
}

// ListSkillFiles 返回指定技能下的全部附属文件元信息（按路径字典序）。
func (s *Store) ListSkillFiles(ctx context.Context, skillID string) ([]SkillFileMeta, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT path, size_bytes, updated_at, is_binary
		FROM skill_files
		WHERE skill_id=$1::uuid
		ORDER BY path`, skillID)
	if err != nil {
		return nil, fmt.Errorf("list skill files %s: %w", skillID, err)
	}
	defer rows.Close()
	out := make([]SkillFileMeta, 0)
	for rows.Next() {
		var f SkillFileMeta
		if err := rows.Scan(&f.Path, &f.SizeBytes, &f.UpdatedAt, &f.Binary); err != nil {
			return nil, fmt.Errorf("scan skill file meta: %w", err)
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// ListSkillFilesWithContent 返回指定技能下全部附属文件的完整内容（用于 ZIP 导出）。
func (s *Store) ListSkillFilesWithContent(ctx context.Context, skillID string) ([]SkillFile, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT path, content, size_bytes, updated_at, is_binary
		FROM skill_files
		WHERE skill_id=$1::uuid
		ORDER BY path`, skillID)
	if err != nil {
		return nil, fmt.Errorf("list skill files content %s: %w", skillID, err)
	}
	defer rows.Close()
	out := make([]SkillFile, 0)
	for rows.Next() {
		var f SkillFile
		if err := rows.Scan(&f.Path, &f.Content, &f.SizeBytes, &f.UpdatedAt, &f.Binary); err != nil {
			return nil, fmt.Errorf("scan skill file: %w", err)
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// GetSkillFile 读取单个技能附属文件正文。
func (s *Store) GetSkillFile(ctx context.Context, skillID, filePath string) (SkillFile, error) {
	var f SkillFile
	err := s.pool.QueryRow(ctx, `
		SELECT path, content, size_bytes, updated_at, is_binary
		FROM skill_files
		WHERE skill_id=$1::uuid AND path=$2`, skillID, filePath).Scan(
		&f.Path, &f.Content, &f.SizeBytes, &f.UpdatedAt, &f.Binary,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return SkillFile{}, fmt.Errorf("%w: skill file %s/%s", ErrEvidenceNotFound, skillID, filePath)
	}
	if err != nil {
		return SkillFile{}, fmt.Errorf("get skill file %s/%s: %w", skillID, filePath, err)
	}
	return f, nil
}

func (s *Store) ReadRunSkillFile(ctx context.Context, runID, skillID, filePath string) (string, error) {
	var content string
	err := s.pool.QueryRow(ctx, `
		SELECT f.content FROM review_runs r JOIN skill_versions v ON v.version_id = ANY(r.skill_version_ids)
		JOIN skill_version_files f USING (version_id)
		WHERE r.id=$1 AND v.skill_id=$2 AND f.path=$3 AND NOT f.is_binary`,
		runID, skillID, filePath).Scan(&content)
	return content, err
}

// UpsertSkillFile 新建或覆盖技能包内指定附属文件，并刷新技能 updated_at。
func (s *Store) UpsertSkillFile(ctx context.Context, skillID string, f SkillFile) (SkillFile, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return SkillFile{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	tag, err := tx.Exec(ctx, `UPDATE skills SET updated_at=now() WHERE id=$1::uuid`, skillID)
	if err != nil {
		return SkillFile{}, fmt.Errorf("touch skill %s: %w", skillID, err)
	}
	if tag.RowsAffected() == 0 {
		return SkillFile{}, fmt.Errorf("%w: skill %s", ErrEvidenceNotFound, skillID)
	}

	if err := tx.QueryRow(ctx, `
		INSERT INTO skill_files (skill_id, path, content, size_bytes, is_binary)
		VALUES ($1::uuid, $2, $3, $4, $5)
		ON CONFLICT (skill_id, path) DO UPDATE
		SET content=EXCLUDED.content, size_bytes=EXCLUDED.size_bytes, is_binary=EXCLUDED.is_binary, updated_at=now()
		RETURNING updated_at`,
		skillID, f.Path, f.Content, f.SizeBytes, f.Binary).Scan(&f.UpdatedAt); err != nil {
		return SkillFile{}, fmt.Errorf("upsert skill file %s/%s: %w", skillID, f.Path, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return SkillFile{}, err
	}
	return f, nil
}

// DeleteSkillFile 删除技能包内的单个附属文件。
func (s *Store) DeleteSkillFile(ctx context.Context, skillID, filePath string) error {
	tag, err := s.pool.Exec(ctx, `WITH removed AS (
		DELETE FROM skill_files WHERE skill_id=$1::uuid AND path=$2 RETURNING skill_id
	) UPDATE skills SET updated_at=now() FROM removed WHERE skills.id=removed.skill_id`, skillID, filePath)
	if err != nil {
		return fmt.Errorf("delete skill file %s/%s: %w", skillID, filePath, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: skill file %s/%s", ErrEvidenceNotFound, skillID, filePath)
	}
	return nil
}

// CreateSkill 新建技能并返回编号。
func (s *Store) CreateSkill(ctx context.Context, sk Skill) (string, error) {
	var id string
	err := s.pool.QueryRow(ctx,
		`INSERT INTO skills (slug, title, description, instructions, skill_md, icon_key, tags, source_run_id)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8::uuid) RETURNING id::text`,
		sk.Slug, sk.Title, sk.Description, sk.Instructions, sk.SkillMD, sk.IconKey,
		nonNilTags(sk.Tags), sk.SourceRunID).Scan(&id)
	if err != nil {
		if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok && pgErr.Code == "23503" {
			return "", ErrSourceRunNotFound
		}
		return "", fmt.Errorf("create skill: %w", err)
	}
	return id, nil
}

// CreateSkillPackage 在同一事务内创建技能及全部附属文件（供 ZIP/.md 导入使用）。
func (s *Store) CreateSkillPackage(ctx context.Context, sk Skill, files []SkillFile) (string, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var id string
	if err := tx.QueryRow(ctx,
		`INSERT INTO skills (slug, title, description, instructions, skill_md, icon_key, tags, source_run_id)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8::uuid) RETURNING id::text`,
		sk.Slug, sk.Title, sk.Description, sk.Instructions, sk.SkillMD, sk.IconKey,
		nonNilTags(sk.Tags), sk.SourceRunID).Scan(&id); err != nil {
		if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok && pgErr.Code == "23503" {
			return "", ErrSourceRunNotFound
		}
		return "", fmt.Errorf("create skill package: %w", err)
	}
	for _, f := range files {
		if _, err := tx.Exec(ctx,
			`INSERT INTO skill_files (skill_id, path, content, size_bytes, is_binary) VALUES ($1::uuid, $2, $3, $4, $5)`,
			id, f.Path, f.Content, f.SizeBytes, f.Binary); err != nil {
			return "", fmt.Errorf("insert skill file %s: %w", f.Path, err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	return id, nil
}

// ReplaceSkillPackage 在同一事务内覆盖更新已有技能及其全部附属文件。
func (s *Store) ReplaceSkillPackage(ctx context.Context, id string, sk Skill, files []SkillFile) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	tag, err := tx.Exec(ctx,
		`UPDATE skills SET slug=$2, title=$3, description=$4, instructions=$5, skill_md=$6, icon_key=$7, tags=$8, updated_at=now()
		 WHERE id=$1::uuid`,
		id, sk.Slug, sk.Title, sk.Description, sk.Instructions, sk.SkillMD, sk.IconKey, nonNilTags(sk.Tags))
	if err != nil {
		return fmt.Errorf("replace skill %s: %w", id, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: skill %s", ErrEvidenceNotFound, id)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM skill_files WHERE skill_id=$1::uuid`, id); err != nil {
		return fmt.Errorf("clear skill files %s: %w", id, err)
	}
	for _, f := range files {
		if _, err := tx.Exec(ctx,
			`INSERT INTO skill_files (skill_id, path, content, size_bytes, is_binary) VALUES ($1::uuid, $2, $3, $4, $5)`,
			id, f.Path, f.Content, f.SizeBytes, f.Binary); err != nil {
			return fmt.Errorf("insert skill file %s: %w", f.Path, err)
		}
	}
	return tx.Commit(ctx)
}

// UpdateSkill 覆盖更新技能主文档与元数据；保留已有附属文件与来源运行；不存在返回 ErrEvidenceNotFound。
func (s *Store) UpdateSkill(ctx context.Context, id string, sk Skill) error {
	tag, err := s.pool.Exec(ctx,
		`UPDATE skills SET slug=$2, title=$3, description=$4, instructions=$5, skill_md=$6, icon_key=$7, tags=$8, updated_at=now()
		 WHERE id=$1::uuid`,
		id, sk.Slug, sk.Title, sk.Description, sk.Instructions, sk.SkillMD, sk.IconKey, nonNilTags(sk.Tags))
	if err != nil {
		return fmt.Errorf("update skill %s: %w", id, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: skill %s", ErrEvidenceNotFound, id)
	}
	return nil
}

// DeleteSkill 删除技能（级联删除 skill_files）。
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

type ReviewSkill struct {
	ID        string
	VersionID int64
	Title     string
	SkillMD   string
	Files     []SkillFileMeta
}

func (s *Store) ReviewSkills(ctx context.Context, ids []string) ([]ReviewSkill, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := s.pool.Query(ctx, `
		SELECT s.id::text, v.version_id, v.title, v.skill_md,
		       (SELECT COALESCE(jsonb_agg(jsonb_build_object('path',path,'size_bytes',size_bytes) ORDER BY path),'[]')
		        FROM skill_version_files WHERE version_id=v.version_id AND NOT is_binary)
		FROM skills s
		JOIN LATERAL (SELECT version_id,title,skill_md FROM skill_versions WHERE skill_id=s.id
		              ORDER BY version_id DESC LIMIT 1) v ON true
		WHERE s.id = ANY($1::uuid[])
		ORDER BY array_position($1::uuid[],s.id)`, ids)
	if err != nil {
		return nil, fmt.Errorf("load skills: %w", err)
	}
	defer rows.Close()
	var out []ReviewSkill
	for rows.Next() {
		var sk ReviewSkill
		if err := rows.Scan(&sk.ID, &sk.VersionID, &sk.Title, &sk.SkillMD, &sk.Files); err != nil {
			return nil, fmt.Errorf("scan skill: %w", err)
		}
		out = append(out, sk)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) != len(ids) {
		return nil, fmt.Errorf("%w: 技能不存在或已删除", ErrEvidenceNotFound)
	}
	return out, nil
}
