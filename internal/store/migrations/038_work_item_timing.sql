ALTER TABLE work_items
    ADD COLUMN started_at TIMESTAMPTZ,
    ADD COLUMN finished_at TIMESTAMPTZ;

CREATE INDEX work_deps_run_generation_idx ON work_deps(run_id, generation);
