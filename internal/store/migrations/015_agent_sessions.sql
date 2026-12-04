-- 通用 Agent 会话与消息：独立于源码审查账本，可选择性关联快照留待后续版本。
CREATE TABLE agent_sessions (
    id         UUID PRIMARY KEY DEFAULT uuidv7(),
    title      TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- 通用会话的调用账本：request_id 在同一会话内幂等映射唯一 call_id。
CREATE TABLE agent_model_calls (
    call_id           UUID PRIMARY KEY DEFAULT uuidv7(),
    session_id        UUID NOT NULL REFERENCES agent_sessions(id) ON DELETE CASCADE,
    request_id        TEXT NOT NULL,
    purpose           TEXT NOT NULL,
    status            TEXT NOT NULL CHECK (status IN ('authorized', 'completed', 'unknown', 'failed', 'denied')),
    prompt_tokens     INT,
    completion_tokens INT,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (session_id, request_id)
);
CREATE INDEX agent_model_calls_session_idx ON agent_model_calls(session_id, created_at);

-- seq 供 SSE 从已提交消息续传；用户消息的 request_id 唯一，重复提交返回原结果。
CREATE TABLE agent_messages (
    id         UUID PRIMARY KEY DEFAULT uuidv7(),
    session_id UUID NOT NULL REFERENCES agent_sessions(id) ON DELETE CASCADE,
    seq        BIGINT GENERATED ALWAYS AS IDENTITY UNIQUE,
    role       TEXT NOT NULL CHECK (role IN ('user', 'assistant')),
    content    TEXT NOT NULL,
    status     TEXT NOT NULL CHECK (status IN ('completed', 'failed')),
    request_id TEXT NOT NULL,
    call_id    UUID REFERENCES agent_model_calls(call_id),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX agent_messages_session_seq_idx ON agent_messages(session_id, seq);
CREATE UNIQUE INDEX agent_message_user_request_uidx
    ON agent_messages(session_id, request_id) WHERE role = 'user';
