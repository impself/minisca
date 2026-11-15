-- model_calls：全部模型请求的账本。同一 request_id 幂等映射唯一 call_id；
-- denied 记录保留拒绝痕迹，不计入已用额度。未知结果保留原编号。
CREATE TABLE model_calls (
    call_id    UUID PRIMARY KEY DEFAULT uuidv7(),
    scan_id    UUID REFERENCES tasks(id),
    request_id TEXT NOT NULL,
    purpose    TEXT NOT NULL,
    status     TEXT NOT NULL CHECK (status IN ('authorized', 'sent', 'unknown', 'completed', 'failed', 'denied')),
    prompt_tokens  INT,
    completion_tokens INT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX model_calls_scan_idx ON model_calls(scan_id, created_at);
CREATE UNIQUE INDEX model_calls_request_uidx ON model_calls(scan_id, request_id);

-- settings：平台键值配置（本轮模型预算等）。值由运维/验收显式写入。
CREATE TABLE settings (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);
