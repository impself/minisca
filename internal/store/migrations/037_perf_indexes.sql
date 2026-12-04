-- 性能优化索引：覆盖会话列表倒序分页、每任务最新运行、用量异常告警与 ScanFlow 租约过期扫描。
CREATE INDEX IF NOT EXISTS tasks_created_desc_idx
    ON tasks (created_at DESC, id DESC);

CREATE INDEX IF NOT EXISTS review_runs_task_started_desc_idx
    ON review_runs (task_id, started_at DESC, id DESC);

CREATE INDEX IF NOT EXISTS model_calls_anomaly_created_idx
    ON model_calls (created_at DESC, call_id DESC)
    WHERE status IN ('unknown', 'failed', 'denied');

CREATE INDEX IF NOT EXISTS work_items_running_lease_idx
    ON work_items (lease_until)
    WHERE status = 'running';

CREATE INDEX IF NOT EXISTS work_items_scan_idx
    ON work_items (scan_id);
