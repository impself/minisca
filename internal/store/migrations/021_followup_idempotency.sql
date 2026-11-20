-- 续审提交的幂等绑定：键与提交内容摘要随运行创建原子落库。绑定按
-- (task_id, idempotency_key) 唯一——同键同摘要的重试复用原运行；键在
-- 同任务内绑定不同内容（换重点/换技能后复用旧键）由应用层拒绝。跨任务
-- 不共享提交键：两个会话导入同一份源码也不得互取对方的运行。
ALTER TABLE review_runs
    ADD COLUMN idempotency_key TEXT,
    ADD COLUMN content_digest TEXT;
CREATE UNIQUE INDEX review_runs_idem_key_idx ON review_runs(task_id, idempotency_key) WHERE idempotency_key IS NOT NULL;
