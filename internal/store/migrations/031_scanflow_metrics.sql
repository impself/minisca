CREATE TABLE scanflow_work_counters (
    name  TEXT NOT NULL CHECK (name IN ('lease_reclaims', 'effect_conflicts')),
    kind  TEXT NOT NULL CHECK (kind IN ('plan', 'investigate', 'verify', 'finalize')),
    total BIGINT NOT NULL CHECK (total > 0),
    PRIMARY KEY (name, kind)
);

CREATE TABLE scanflow_work_duration_buckets (
    kind                TEXT NOT NULL CHECK (kind IN ('plan', 'investigate', 'verify', 'finalize')),
    outcome             TEXT NOT NULL CHECK (outcome IN ('succeeded', 'failed')),
    -- 0 代表没有有限上界的区间；每次执行只累加一个区间。
    upper_bound_seconds DOUBLE PRECISION NOT NULL CHECK (upper_bound_seconds >= 0),
    total               BIGINT NOT NULL CHECK (total > 0),
    seconds_sum         DOUBLE PRECISION NOT NULL CHECK (seconds_sum >= 0),
    PRIMARY KEY (kind, outcome, upper_bound_seconds)
);
