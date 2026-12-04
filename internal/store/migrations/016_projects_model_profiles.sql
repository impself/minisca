-- 项目归属与模型 profile：profile 只保存可选的连接参数，API 密钥始终来自基础配置。
CREATE TABLE projects (
    id          UUID PRIMARY KEY DEFAULT uuidv7(),
    name        TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

ALTER TABLE tasks ADD COLUMN project_id UUID REFERENCES projects(id) ON DELETE SET NULL;
ALTER TABLE agent_sessions ADD COLUMN project_id UUID REFERENCES projects(id) ON DELETE SET NULL;

CREATE TABLE model_profiles (
    id              UUID PRIMARY KEY DEFAULT uuidv7(),
    name            TEXT NOT NULL,
    provider        TEXT NOT NULL DEFAULT '',
    base_url        TEXT NOT NULL DEFAULT '',
    model           TEXT NOT NULL DEFAULT '',
    timeout_seconds INT NOT NULL DEFAULT 0,
    enabled         BOOLEAN NOT NULL DEFAULT true,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);

ALTER TABLE agent_sessions ADD COLUMN model_profile_id UUID;
ALTER TABLE agent_sessions ADD CONSTRAINT agent_sessions_model_profile_id_fkey
    FOREIGN KEY (model_profile_id) REFERENCES model_profiles(id) ON DELETE SET NULL;

CREATE INDEX tasks_project_idx ON tasks(project_id);
CREATE INDEX agent_sessions_project_idx ON agent_sessions(project_id);
CREATE INDEX agent_sessions_model_profile_idx ON agent_sessions(model_profile_id);
