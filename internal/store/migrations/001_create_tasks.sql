-- tasks：一份已导入源码及审计目标的业务记录（MVP 文档 §5.1）。
-- Task ID 采用 uuid，默认 uuidv7()（PG 18 内置）：服务端生成、时间有序
-- （索引局部性好）、零客户端依赖；字符串形态贯穿 CLI、目录与后续外键。
-- 2026-11-08：本文件在未推送期间由 BIGINT IDENTITY 版本重写（学习者裁决
-- A1/B1），本地 dev 库重置后重放；推送后本版本即为不可变历史。
-- source_path/source_digest 在导入完成进入 ready 时填写；importing 阶段允许 NULL。
CREATE TABLE tasks (
    id            UUID PRIMARY KEY DEFAULT uuidv7(),
    goal          TEXT        NOT NULL,
    import_status TEXT        NOT NULL CHECK (import_status IN ('importing', 'ready', 'failed')),
    source_path   TEXT,
    source_digest TEXT,
    import_error  TEXT,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);
