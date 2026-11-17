-- 运行时指定的审查重点（CLI --prompt）：随运行行持久化，历史可查。
ALTER TABLE review_runs ADD COLUMN focus TEXT NOT NULL DEFAULT '';
