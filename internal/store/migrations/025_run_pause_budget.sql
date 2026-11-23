-- 支持运行期因超预算在检查点安全暂停、用户追加额度后恢复，以及就此结束：
-- 1. 扩展 review_runs 状态集合与 finished_at 约束，加入 paused；
-- 2. 保存运行级预算上限（max_calls / max_tokens）、暂停原因与完整执行目标（composed_goal）；
-- 3. 为按 run_id 回查最新检查点建立索引。
DO $$
DECLARE
    r RECORD;
BEGIN
    FOR r IN
        SELECT conname
        FROM pg_constraint
        WHERE conrelid = 'review_runs'::regclass AND contype = 'c'
    LOOP
        EXECUTE format('ALTER TABLE review_runs DROP CONSTRAINT %I', r.conname);
    END LOOP;
END $$;

ALTER TABLE review_runs
    ADD CONSTRAINT review_runs_status_check CHECK (status IN ('running', 'paused', 'completed', 'failed')),
    ADD CONSTRAINT review_runs_finished_check CHECK ((status IN ('running', 'paused')) = (finished_at IS NULL)),
    ADD COLUMN IF NOT EXISTS max_calls INT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS max_tokens INT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS pause_reason TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS composed_goal TEXT NOT NULL DEFAULT '';

CREATE INDEX IF NOT EXISTS checkpoints_run_idx ON checkpoints(run_id, created_at DESC, id DESC);
