-- 模型调用归属到具体运行：同一会话多次运行后，单次运行导出与用量
-- 核对按 run_id 过滤。历史行无法可靠归属，run_id 保持 NULL。
ALTER TABLE model_calls ADD COLUMN run_id UUID REFERENCES review_runs(id);
CREATE INDEX model_calls_run_idx ON model_calls(run_id, created_at);
