-- 提交幂等：Idempotency-Key 相同的重复提交只产生一个有效任务。
-- content_digest 记录该键首次提交的内容摘要（ZIP 字节与 prompt），
-- 相同键不同内容按冲突拒绝；未携带键的提交不受约束。
ALTER TABLE tasks ADD COLUMN idempotency_key TEXT;
ALTER TABLE tasks ADD COLUMN content_digest TEXT;
CREATE UNIQUE INDEX tasks_idempotency_key_uidx ON tasks(idempotency_key) WHERE idempotency_key IS NOT NULL;
