package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/impself/minisca/internal/tools"
)

type reportRef struct {
	EvidenceID string `json:"evidence_id"`
	Path       string `json:"path"`
	Start      int    `json:"start"`
	End        int    `json:"end"`
}

type reportTraceStep struct {
	reportRef
	Description string `json:"description"`
}

type reportVerification struct {
	Status       string      `json:"status"`
	WorkID       string      `json:"work_id"`
	VerifierRefs []reportRef `json:"verifier_refs"`
}

type reportFinding struct {
	Location           reportRef           `json:"location"`
	Refs               []reportRef         `json:"refs"`
	RuleIDs            []string            `json:"rule_ids"`
	TraceSteps         []reportTraceStep   `json:"trace_steps"`
	VerificationReview *reportVerification `json:"verification_review"`
}

func (s *Service) validateReportEvidence(ctx context.Context, scanID, runID string, scope tools.Scope, candidates, excluded []reportFinding) error {
	run, err := s.Store.GetRun(ctx, scanID, runID)
	if err != nil {
		return err
	}
	business := run.BusinessContext != nil
	rules := make(map[string]bool)
	if business {
		for _, rule := range run.BusinessContext.Rules {
			rules[rule.ID] = true
		}
	}
	check := func(ref reportRef, workID string) error {
		if ref.EvidenceID == "" || ref.Start < 1 || ref.End < ref.Start {
			return errors.New("invalid source reference")
		}
		if allowed, _ := scope.ReadAccess(ref.Path); !allowed {
			return errors.New("reference outside read scope")
		}
		evidence, err := s.Store.GetEvidence(ctx, scanID, runID, ref.EvidenceID)
		if err != nil || evidence.Path != ref.Path || ref.Start < evidence.StartLine || ref.End > evidence.EndLine {
			return errors.New("reference outside run evidence")
		}
		if workID != "" {
			readByWork, err := s.Store.EvidenceReadByWork(ctx, runID, ref.EvidenceID, "verifier", workID)
			if err != nil {
				return err
			}
			if !readByWork {
				return errors.New("reference not read by verifier work item")
			}
		}
		return nil
	}
	for _, group := range []struct {
		name  string
		items []reportFinding
	}{{"candidate", candidates}, {"excluded", excluded}} {
		for i, item := range group.items {
			for _, id := range item.RuleIDs {
				if !rules[id] {
					return fmt.Errorf("%s %d references an unknown business rule", group.name, i)
				}
			}
			if business && len(item.RuleIDs) == 0 {
				return fmt.Errorf("%s %d requires business rule IDs", group.name, i)
			}
			if err := validateFindingEvidence(item, group.name == "candidate", business, scope, check); err != nil {
				return fmt.Errorf("%s %d: %w", group.name, i, err)
			}
		}
	}
	return nil
}

func validateFindingEvidence(item reportFinding, candidate, business bool, scope tools.Scope, check func(reportRef, string) error) error {
	if len(item.Refs) == 0 {
		return errors.New("requires source references")
	}
	for _, ref := range item.Refs {
		if err := check(ref, ""); err != nil {
			return err
		}
	}
	loc := item.Location
	if candidate {
		if _, role := scope.ReadAccess(loc.Path); loc.Path == "" || loc.Start < 1 || loc.End < loc.Start || role != tools.RolePrimary {
			return errors.New("location missing or outside analysis scope")
		}
		if !coversReportRef(item.Refs, loc) {
			return errors.New("location not covered by source references")
		}
	}
	for i, step := range item.TraceSteps {
		if strings.TrimSpace(step.Description) == "" {
			return fmt.Errorf("trace step %d requires a description", i+1)
		}
		if err := check(step.reportRef, ""); err != nil {
			return fmt.Errorf("trace step %d: %w", i+1, err)
		}
	}
	review := item.VerificationReview
	if review == nil {
		return nil
	}
	confirmed := review.Status == "confirmed_both"
	workID := ""
	if confirmed || (business && len(review.VerifierRefs) > 0) {
		workID = review.WorkID
		if workID == "" {
			return errors.New("requires verifier work item")
		}
	}
	for _, ref := range review.VerifierRefs {
		if err := check(ref, workID); err != nil {
			return fmt.Errorf("verifier: %w", err)
		}
	}
	if !confirmed {
		return nil
	}
	if candidate && !coversReportRef(review.VerifierRefs, loc) {
		return errors.New("verifier reference does not independently cover candidate location")
	}
	if business {
		for _, ref := range item.Refs {
			if !coversReportRef(review.VerifierRefs, ref) {
				return errors.New("verifier references miss a business evidence range")
			}
		}
		for _, step := range item.TraceSteps {
			if !coversReportRef(review.VerifierRefs, step.reportRef) {
				return errors.New("verifier references miss a trace step")
			}
		}
	}
	return nil
}

func coversReportRef(refs []reportRef, target reportRef) bool {
	return slices.ContainsFunc(refs, func(ref reportRef) bool {
		return ref.Path == target.Path && ref.Start <= target.Start && ref.End >= target.End
	})
}
