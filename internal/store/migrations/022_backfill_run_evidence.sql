-- 回填历史运行的取证关联：020 建立 run_evidence 后，此前完成的运行没有
-- 关联记录，报告中已保存的证据链接会 404。只补录有检查点记录证明的关联
-- （读取区间带 evidence_id，且证据属于该运行的快照摘要）；其余引用保持
-- 缺失，由前端按「无法确认本次运行的取证记录」降级为只读快照位置。
INSERT INTO run_evidence (run_id, evidence_id)
SELECT DISTINCT cp.run_id, e.evidence_id
FROM checkpoints cp
JOIN review_runs r ON r.id = cp.run_id
CROSS JOIN LATERAL jsonb_array_elements(
    CASE WHEN jsonb_typeof(cp.state->'investigation'->'read_spans') = 'array'
         THEN cp.state->'investigation'->'read_spans' ELSE '[]'::jsonb END) AS span
JOIN evidence_reads e
  ON e.evidence_id = (span->>'evidence_id')::uuid
 AND e.snapshot_digest = r.snapshot_digest
WHERE span->>'evidence_id' ~ '^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$'
ON CONFLICT DO NOTHING;
