-- 技能包升级：支持标准 Agent Skill 格式（SKILL.md + scripts/references/assets 等附属文件）。
-- 保留现有 skills 表字段并平滑回填 slug 与 skill_md，不重置用户已有数据。
ALTER TABLE skills ADD COLUMN IF NOT EXISTS slug TEXT NOT NULL DEFAULT '';
ALTER TABLE skills ADD COLUMN IF NOT EXISTS skill_md TEXT NOT NULL DEFAULT '';

-- 为内置与历史技能回填默认 slug 与标准 SKILL.md（含 YAML frontmatter）。
UPDATE skills
SET slug = CASE icon_key
        WHEN 'audit' THEN 'full-audit'
        WHEN 'auth' THEN 'auth-audit'
        WHEN 'inject' THEN 'injection-audit'
        WHEN 'secret' THEN 'secret-audit'
        ELSE 'skill-' || left(replace(id::text, '-', ''), 8)
    END
WHERE slug = '';

UPDATE skills
SET skill_md = '---' || E'\n'
    || 'name: ' || slug || E'\n'
    || 'title: ' || title || E'\n'
    || 'description: ' || replace(description, E'\n', ' ') || E'\n'
    || '---' || E'\n\n'
    || '# ' || title || E'\n\n'
    || instructions
WHERE skill_md = '';

CREATE TABLE IF NOT EXISTS skill_files (
    id UUID PRIMARY KEY DEFAULT uuidv7(),
    skill_id UUID NOT NULL REFERENCES skills(id) ON DELETE CASCADE,
    path TEXT NOT NULL,
    content TEXT NOT NULL DEFAULT '',
    size_bytes INTEGER NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (skill_id, path)
);

CREATE INDEX IF NOT EXISTS idx_skill_files_skill_id ON skill_files(skill_id);

DO $$
DECLARE
    target_schema text := current_schema();
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'minisca_worker_role') THEN
        EXECUTE format('GRANT SELECT ON TABLE %I.skill_files TO minisca_worker_role', target_schema);
    END IF;
END
$$;
