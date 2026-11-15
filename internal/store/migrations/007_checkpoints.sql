-- checkpoints：Agent 调查状态的版本化保存。Go 校验身份后保存并确认；
-- V1 保存用于中断查询，恢复能力按 V3 验收。
CREATE TABLE checkpoints (
    id         UUID PRIMARY KEY DEFAULT uuidv7(),
    scan_id    UUID REFERENCES tasks(id),
    run_id     UUID,
    version    TEXT NOT NULL,
    state      JSONB NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
