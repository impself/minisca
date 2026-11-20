ALTER TABLE tasks
    ADD COLUMN analyze_paths TEXT[] NOT NULL DEFAULT '{}',
    ADD COLUMN deny_read_paths TEXT[] NOT NULL DEFAULT '{}',
    ADD COLUMN start_pending BOOLEAN NOT NULL DEFAULT FALSE;
