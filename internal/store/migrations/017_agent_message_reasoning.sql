-- 通用会话助手消息增加模型思考过程字段（默认空串，历史记录保持兼容）。
ALTER TABLE agent_messages
    ADD COLUMN IF NOT EXISTS reasoning TEXT NOT NULL DEFAULT '';
