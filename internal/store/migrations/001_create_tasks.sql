-- tasks：一份已导入源码及审计目标的业务记录（MVP 文档 §5.1）。
-- Task ID 采用 BIGINT IDENTITY：单机单写者、CLI 友好；排序使用 created_at。
-- source_path/source_digest 在导入完成进入 ready 时填写；importing 阶段允许 NULL。
CREATE TABLE tasks (
    id            BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    goal          TEXT        NOT NULL,
    import_status TEXT        NOT NULL CHECK (import_status IN ('importing', 'ready', 'failed')),
    source_path   TEXT,
    source_digest TEXT,
    import_error  TEXT,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);
