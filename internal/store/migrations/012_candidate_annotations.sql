-- 人工标注：用户对报告候选与排除项的独立判定。标注属于人工记录，
-- 只经 HTTP 写入；Python Agent 无数据库访问，标注不会进入调查上下文。
CREATE TABLE candidate_annotations (
    id BIGSERIAL PRIMARY KEY,
    run_id UUID NOT NULL REFERENCES review_runs(id),
    kind TEXT NOT NULL CHECK (kind IN ('candidate', 'excluded')),
    item_index INT NOT NULL,
    verdict TEXT NOT NULL CHECK (verdict IN ('confirmed', 'false_positive', 'correct', 'incorrect')),
    note TEXT NOT NULL DEFAULT '',
    annotated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (run_id, kind, item_index)
);
