-- 补充运行关联父运行：会话内再次审查指向其前一次运行，供关联核对。
ALTER TABLE review_runs ADD COLUMN parent_run_id UUID REFERENCES review_runs(id);
