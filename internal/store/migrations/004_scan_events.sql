-- scan_events：按会话顺序编号的持久事件，SSE 只读取已提交行。
-- seq 由状态变更事务内的 emitEvent 分配：先 UPDATE tasks 取得该行排他锁，
-- 再取 max(seq)+1 插入，保证同一会话提交后的事件顺序与 SSE 游标一致。
CREATE TABLE scan_events (
    scan_id    UUID NOT NULL REFERENCES tasks(id),
    seq        BIGINT NOT NULL,
    run_id     UUID REFERENCES review_runs(id),
    type       TEXT NOT NULL,
    payload    JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (scan_id, seq)
);
