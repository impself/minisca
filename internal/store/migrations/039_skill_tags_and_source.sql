-- 全量新建库在同一事务连续应用 035 与 039 时，先刷新 035 延迟约束触发器的待执行事件，避免 ALTER TABLE 触发 55006。
SET CONSTRAINTS skill_saved IMMEDIATE;

ALTER TABLE skills
    ADD COLUMN tags TEXT[] NOT NULL DEFAULT '{}',
    ADD COLUMN source_run_id UUID REFERENCES review_runs(id) ON DELETE SET NULL;

CREATE INDEX skills_tags_gin_idx ON skills USING GIN (tags);

DO $$
DECLARE
    target_schema TEXT := current_schema();
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'minisca_worker_role') THEN
        EXECUTE format('REVOKE INSERT, UPDATE, DELETE ON TABLE %I.skills FROM minisca_worker_role', target_schema);
        EXECUTE format('REVOKE INSERT, UPDATE, DELETE ON TABLE %I.skill_files FROM minisca_worker_role', target_schema);
    END IF;
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'minisca_worker') THEN
        EXECUTE format('REVOKE INSERT, UPDATE, DELETE ON TABLE %I.skills FROM minisca_worker', target_schema);
        EXECUTE format('REVOKE INSERT, UPDATE, DELETE ON TABLE %I.skill_files FROM minisca_worker', target_schema);
    END IF;
END $$;
