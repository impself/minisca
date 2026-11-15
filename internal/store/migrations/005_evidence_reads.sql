-- evidence_reads：每次原文读取的可定位记录。evidence_id 由服务端生成，
-- 供报告引用与 S28 的证据 HTTP 接口按编号回查；三元组唯一保证幂等。
CREATE TABLE evidence_reads (
    evidence_id     UUID PRIMARY KEY DEFAULT uuidv7(),
    snapshot_digest TEXT NOT NULL,
    path            TEXT NOT NULL,
    start_line      INT  NOT NULL,
    end_line        INT  NOT NULL,
    content_sha256  TEXT NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (snapshot_digest, path, start_line, end_line)
);
