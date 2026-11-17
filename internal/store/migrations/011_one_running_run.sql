-- 每个任务同时最多一条进行中的运行：并发重复提交在数据库层兜底，
-- 应用层的复用检查之外消除 check-then-act 窗口。
CREATE UNIQUE INDEX review_runs_one_running_idx ON review_runs(task_id) WHERE status='running';
