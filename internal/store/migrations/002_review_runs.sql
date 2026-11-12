CREATE TABLE review_runs (
    id uuid PRIMARY KEY DEFAULT uuidv7(),
    task_id uuid NOT NULL REFERENCES tasks(id),
    snapshot_digest text NOT NULL,
    model text NOT NULL,
    status text NOT NULL CHECK (status IN ('running', 'completed', 'failed')),
    report jsonb,
    failure text,
    started_at timestamptz NOT NULL DEFAULT now(),
    finished_at timestamptz,
    CHECK ((status = 'running') = (finished_at IS NULL))
);
CREATE INDEX review_runs_task_idx ON review_runs(task_id, started_at);
