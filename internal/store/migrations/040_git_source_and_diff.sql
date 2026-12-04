ALTER TABLE tasks
    ADD COLUMN source_kind TEXT NOT NULL DEFAULT 'zip',
    ADD COLUMN git_url TEXT,
    ADD COLUMN git_ref TEXT,
    ADD COLUMN git_commit TEXT,
    ADD COLUMN base_task_id UUID REFERENCES tasks(id) ON DELETE SET NULL,
    ADD COLUMN diff_summary JSONB;

ALTER TABLE tasks
    ADD CONSTRAINT tasks_source_kind_check CHECK (source_kind IN ('zip', 'git'));

CREATE INDEX tasks_base_task_id_idx ON tasks (base_task_id) WHERE base_task_id IS NOT NULL;

DO $$
DECLARE
    target_schema TEXT := current_schema();
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'minisca_worker_role') THEN
        EXECUTE format('REVOKE INSERT, UPDATE, DELETE ON TABLE %I.tasks FROM minisca_worker_role', target_schema);
    END IF;
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'minisca_worker') THEN
        EXECUTE format('REVOKE INSERT, UPDATE, DELETE ON TABLE %I.tasks FROM minisca_worker', target_schema);
    END IF;
END $$;
