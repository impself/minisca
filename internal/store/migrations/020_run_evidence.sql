CREATE TABLE run_evidence (
    run_id UUID NOT NULL REFERENCES review_runs(id) ON DELETE CASCADE,
    evidence_id UUID NOT NULL REFERENCES evidence_reads(evidence_id),
    PRIMARY KEY (run_id, evidence_id)
);
