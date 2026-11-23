-- run_evidence 归属扩展：记录读取发生的角色与工作项（worker / verifier 等）。
-- evidence_reads 按（快照,路径,区间）幂等，Worker 与 Verifier 读同一区间会
-- 共享同一 evidence_id；「双方独立确认」的核对依据是各自工作项的关联行。
ALTER TABLE run_evidence ADD COLUMN role TEXT NOT NULL DEFAULT '';
ALTER TABLE run_evidence ADD COLUMN work_id TEXT NOT NULL DEFAULT '';
ALTER TABLE run_evidence DROP CONSTRAINT run_evidence_pkey;
ALTER TABLE run_evidence ADD PRIMARY KEY (run_id, evidence_id, work_id);
