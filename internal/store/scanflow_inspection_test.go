package store

import "testing"

func TestBatchWorkItemActivityKeepsSeparateVerdicts(t *testing.T) {
	payload := []byte(`{"batch":true,"items":[
		{"candidate_id":"C1","candidate_index":0,"target_location":{"path":"orders.go","start":3,"end":6}},
		{"candidate_id":"C3","candidate_index":2,"target_location":{"path":"orders.go","start":3,"end":6}}
	]}`)
	result := []byte(`{"batch":true,"items":[
		{"candidate_index":2,"verdict":{"decision":"exclude","refs":[{"evidence_id":"e2","path":"orders.go","start":5,"end":6}]}},
		{"verdict":{"decision":"support","refs":[{"evidence_id":"e1","path":"orders.go","start":3,"end":4}]}}
	]}`)
	pending := workItemActivity("verify", payload, nil).BatchVerdicts
	if len(pending) != 2 || pending[0].Verdict != nil || pending[1].Verdict != nil {
		t.Fatalf("pending batch has unexpected verdicts: %+v", pending)
	}
	items := workItemActivity("verify", payload, result).BatchVerdicts
	if len(items) != 2 {
		t.Fatalf("want two batch verdicts, got %+v", items)
	}
	for i, want := range []struct{ id, decision, evidence string }{{"C1", "support", "e1"}, {"C3", "exclude", "e2"}} {
		got := items[i]
		if got.CandidateID != want.id || got.Target.Path != "orders.go" || got.Verdict == nil || got.Verdict.Decision != want.decision ||
			len(got.Verdict.Refs) != 1 || got.Verdict.Refs[0].EvidenceID != want.evidence {
			t.Fatalf("unexpected batch verdict for %s: %+v", want.id, got)
		}
	}
}
