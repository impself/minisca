package app

import (
	"crypto/sha256"
	"encoding/hex"
	jsonv1 "encoding/json"
	"fmt"
	"net/url"
	"strings"
)

const (
	sarifSchemaURI = "https://json.schemastore.org/sarif-2.1.0.json"
	sarifVersion   = "2.1.0"
)

type sarifLog struct {
	Schema  string     `json:"$schema"`
	Version string     `json:"version"`
	Runs    []sarifRun `json:"runs"`
}

type sarifRun struct {
	Tool       sarifTool      `json:"tool"`
	Results    []sarifResult  `json:"results"`
	Properties *sarifRunProps `json:"properties,omitempty"`
}

type sarifRunProps struct {
	RunID        string              `json:"run_id,omitempty"`
	Status       string              `json:"status,omitempty"`
	Model        string              `json:"model,omitempty"`
	StopReason   string              `json:"stop_reason,omitempty"`
	AttackChains []reportAttackChain `json:"attack_chains,omitempty"`
}

type sarifTool struct {
	Driver sarifDriver `json:"driver"`
}

type sarifDriver struct {
	Name           string          `json:"name"`
	InformationURI string          `json:"informationUri,omitempty"`
	Rules          []sarifRuleSpec `json:"rules"`
}

type sarifRuleSpec struct {
	ID                   string                `json:"id"`
	Name                 string                `json:"name,omitempty"`
	ShortDescription     *sarifMessage         `json:"shortDescription,omitempty"`
	DefaultConfiguration *sarifReportingConfig `json:"defaultConfiguration,omitempty"`
	Properties           *sarifRuleProperties  `json:"properties,omitempty"`
}

type sarifReportingConfig struct {
	Level string `json:"level"`
}

type sarifRuleProperties struct {
	Tags []string `json:"tags,omitempty"`
}

type sarifResult struct {
	RuleID              string             `json:"ruleId"`
	RuleIndex           int                `json:"ruleIndex"`
	Level               string             `json:"level"`
	Message             sarifMessage       `json:"message"`
	Locations           []sarifLocation    `json:"locations,omitempty"`
	RelatedLocations    []sarifLocation    `json:"relatedLocations,omitempty"`
	CodeFlows           []sarifCodeFlow    `json:"codeFlows,omitempty"`
	PartialFingerprints map[string]string  `json:"partialFingerprints,omitempty"`
	Suppressions        []sarifSuppression `json:"suppressions,omitempty"`
	Properties          *sarifResultProps  `json:"properties,omitempty"`
}

type sarifResultProps struct {
	CandidateIndex     int                     `json:"candidate_index"`
	CWE                string                  `json:"cwe,omitempty"`
	Confidence         string                  `json:"confidence,omitempty"`
	Verification       string                  `json:"verification,omitempty"`
	PoC                string                  `json:"poc,omitempty"`
	Impact             string                  `json:"impact,omitempty"`
	Trace              string                  `json:"trace,omitempty"`
	RuleIDs            []string                `json:"rule_ids,omitempty"`
	MergedFrom         []string                `json:"merged_from,omitempty"`
	VerificationReview *reportExportReview     `json:"verification_review,omitempty"`
	Annotation         *reportExportAnnotation `json:"annotation,omitempty"`
}

type sarifSuppression struct {
	Kind          string `json:"kind"`
	Status        string `json:"status,omitempty"`
	Justification string `json:"justification,omitempty"`
}

type sarifMessage struct {
	Text string `json:"text"`
}

type sarifLocation struct {
	ID               int                    `json:"id,omitempty"`
	PhysicalLocation *sarifPhysicalLocation `json:"physicalLocation,omitempty"`
	Message          *sarifMessage          `json:"message,omitempty"`
}

type sarifPhysicalLocation struct {
	ArtifactLocation sarifArtifactLocation `json:"artifactLocation"`
	Region           *sarifRegion          `json:"region,omitempty"`
}

type sarifArtifactLocation struct {
	URI string `json:"uri"`
}

type sarifRegion struct {
	StartLine int `json:"startLine"`
	EndLine   int `json:"endLine,omitempty"`
}

type sarifCodeFlow struct {
	Message     *sarifMessage     `json:"message,omitempty"`
	ThreadFlows []sarifThreadFlow `json:"threadFlows"`
}

type sarifThreadFlow struct {
	Locations []sarifThreadFlowLocation `json:"locations"`
}

type sarifThreadFlowLocation struct {
	Location       sarifLocation `json:"location"`
	NestingLevel   int           `json:"nestingLevel"`
	ExecutionOrder int           `json:"executionOrder"`
}

// renderReportSARIF 把运行导出渲染为符合 OASIS SARIF 2.1.0 的静态分析结果。
// 未完成运行（report 为 null）按不可下载返回 ErrEvidenceUnavailable，与 Markdown 导出口径一致。
func renderReportSARIF(export []byte) ([]byte, error) {
	var doc reportExportDoc
	if err := jsonv1.Unmarshal(export, &doc); err != nil {
		return nil, err
	}
	if doc.Run.Report.StopReason == "" && len(doc.Run.Report.Candidates) == 0 {
		return nil, fmt.Errorf("%w: run %s", ErrEvidenceUnavailable, doc.Run.ID)
	}

	annotations := make(map[int]reportExportAnnotation, len(doc.Annotations))
	for _, ann := range doc.Annotations {
		if ann.Kind == "candidate" {
			annotations[ann.ItemIndex] = ann
		}
	}

	rules := make([]sarifRuleSpec, 0, len(doc.Run.Report.Candidates))
	ruleIndexByID := make(map[string]int, len(doc.Run.Report.Candidates))
	results := make([]sarifResult, 0, len(doc.Run.Report.Candidates))

	for idx, cand := range doc.Run.Report.Candidates {
		var ann *reportExportAnnotation
		if a, ok := annotations[idx]; ok {
			annCopy := a
			ann = &annCopy
		}
		ruleID := sarifRuleIDForCandidate(cand)
		level := sarifLevelForCandidate(cand, ann)
		ruleLevel := sarifLevelForCandidate(cand, nil)

		ruleIdx, exists := ruleIndexByID[ruleID]
		if !exists {
			ruleIdx = len(rules)
			ruleIndexByID[ruleID] = ruleIdx
			rules = append(rules, buildSarifRule(ruleID, cand, ruleLevel))
		} else if sarifLevelRank(ruleLevel) > sarifLevelRank(rules[ruleIdx].DefaultConfiguration.Level) {
			rules[ruleIdx].DefaultConfiguration.Level = ruleLevel
		}

		res := sarifResult{
			RuleID:           ruleID,
			RuleIndex:        ruleIdx,
			Level:            level,
			Message:          sarifMessage{Text: buildSarifMessage(cand)},
			Locations:        buildSarifPrimaryLocation(cand.Location),
			RelatedLocations: buildSarifRelatedLocations(cand),
			CodeFlows:        buildSarifCodeFlows(cand.TraceSteps),
			PartialFingerprints: map[string]string{
				"primaryLocationLineHash": sarifFingerprint(ruleID, cand),
			},
			Properties: &sarifResultProps{
				CandidateIndex:     idx,
				CWE:                strings.TrimSpace(cand.CWE),
				Confidence:         strings.TrimSpace(cand.Confidence),
				Verification:       strings.TrimSpace(cand.Verification),
				PoC:                cand.PoC,
				Impact:             cand.Impact,
				Trace:              cand.Trace,
				RuleIDs:            cand.RuleIDs,
				MergedFrom:         cand.MergedFrom,
				VerificationReview: cand.VerificationReview,
				Annotation:         ann,
			},
		}
		if ann != nil && ann.Verdict == "false_positive" {
			res.Suppressions = []sarifSuppression{{
				Kind:          "external",
				Status:        "accepted",
				Justification: strings.TrimSpace(ann.Note),
			}}
		}
		results = append(results, res)
	}

	chains := sanitizeSarifAttackChains(doc.Run.Report.AttackChains, len(doc.Run.Report.Candidates))
	log := sarifLog{
		Schema:  sarifSchemaURI,
		Version: sarifVersion,
		Runs: []sarifRun{{
			Tool: sarifTool{
				Driver: sarifDriver{
					Name:           "MiniSCA",
					InformationURI: "https://github.com/impself/minisca",
					Rules:          rules,
				},
			},
			Results: results,
			Properties: &sarifRunProps{
				RunID:        doc.Run.ID,
				Status:       doc.Run.Status,
				Model:        doc.Run.Model,
				StopReason:   doc.Run.Report.StopReason,
				AttackChains: chains,
			},
		}},
	}
	out, err := jsonv1.MarshalIndent(log, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(out, '\n'), nil
}

func sarifRuleIDForCandidate(cand reportExportCandidate) string {
	if cwe := strings.ToUpper(strings.TrimSpace(cand.CWE)); cwe != "" {
		return cwe
	}
	for _, id := range cand.RuleIDs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			return "MINISCA-RULE-" + trimmed
		}
	}
	return "MINISCA-FINDING"
}

func sarifLevelForCandidate(cand reportExportCandidate, ann *reportExportAnnotation) string {
	if ann != nil {
		switch ann.Verdict {
		case "false_positive":
			return "note"
		case "confirmed":
			return "error"
		}
	}
	switch strings.ToLower(strings.TrimSpace(cand.Severity)) {
	case "critical", "high", "error":
		return "error"
	case "medium", "warning":
		return "warning"
	case "low", "info", "note":
		return "note"
	}
	if cand.VerificationReview != nil {
		switch cand.VerificationReview.Status {
		case "confirmed_both", "arbitrated_confirmed":
			return "error"
		case "disputed":
			return "warning"
		}
	}
	if strings.EqualFold(strings.TrimSpace(cand.Confidence), "high") {
		return "error"
	}
	return "warning"
}

func sarifLevelRank(level string) int {
	switch level {
	case "error":
		return 3
	case "warning":
		return 2
	default:
		return 1
	}
}

func buildSarifRule(ruleID string, cand reportExportCandidate, level string) sarifRuleSpec {
	tags := []string{"security"}
	if strings.HasPrefix(ruleID, "CWE-") {
		tags = append(tags, "external/cwe/"+strings.ToLower(ruleID))
	}
	desc := strings.TrimSpace(cand.Title)
	if desc == "" {
		desc = ruleID
	}
	return sarifRuleSpec{
		ID:                   ruleID,
		Name:                 ruleID,
		ShortDescription:     &sarifMessage{Text: desc},
		DefaultConfiguration: &sarifReportingConfig{Level: level},
		Properties:           &sarifRuleProperties{Tags: tags},
	}
}

func buildSarifMessage(cand reportExportCandidate) string {
	var parts []string
	if title := strings.TrimSpace(cand.Title); title != "" {
		parts = append(parts, title)
	}
	if desc := strings.TrimSpace(cand.Description); desc != "" {
		parts = append(parts, desc)
	}
	if impact := strings.TrimSpace(cand.Impact); impact != "" {
		parts = append(parts, "影响范围："+impact)
	}
	if ver := strings.TrimSpace(cand.Verification); ver != "" {
		parts = append(parts, "验证状态："+ver)
	}
	if len(parts) == 0 {
		return "MiniSCA 发现潜在安全问题"
	}
	return strings.Join(parts, "\n")
}

func sarifArtifactURI(raw string) string {
	normalized := strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/")
	normalized = strings.TrimLeft(normalized, "/")
	if normalized == "" {
		return ""
	}
	parts := strings.Split(normalized, "/")
	escaped := make([]string, 0, len(parts))
	for _, seg := range parts {
		if seg == "" || seg == "." {
			continue
		}
		escaped = append(escaped, url.PathEscape(seg))
	}
	return strings.Join(escaped, "/")
}

func buildSarifPhysicalLocation(ref reportRef) *sarifPhysicalLocation {
	uri := sarifArtifactURI(ref.Path)
	if uri == "" {
		return nil
	}
	phys := &sarifPhysicalLocation{
		ArtifactLocation: sarifArtifactLocation{URI: uri},
	}
	if ref.Start > 0 {
		end := ref.End
		if end < ref.Start {
			end = ref.Start
		}
		phys.Region = &sarifRegion{
			StartLine: ref.Start,
			EndLine:   end,
		}
	}
	return phys
}

func buildSarifPrimaryLocation(loc reportRef) []sarifLocation {
	phys := buildSarifPhysicalLocation(loc)
	if phys == nil {
		return nil
	}
	return []sarifLocation{{PhysicalLocation: phys}}
}

func buildSarifRelatedLocations(cand reportExportCandidate) []sarifLocation {
	type taggedRef struct {
		label string
		ref   reportRef
	}
	var all []taggedRef
	for _, r := range cand.Refs {
		all = append(all, taggedRef{label: "源码引用", ref: r})
	}
	if cand.VerificationReview != nil {
		for _, r := range cand.VerificationReview.VerifierRefs {
			all = append(all, taggedRef{label: "独立复核引用", ref: r})
		}
		for _, r := range cand.VerificationReview.ArbiterRefs {
			all = append(all, taggedRef{label: "争议仲裁引用", ref: r})
		}
	}
	if len(all) == 0 {
		return nil
	}

	primaryKey := refDedupKey(cand.Location)
	seen := make(map[string]struct{}, len(all))
	var out []sarifLocation
	for _, item := range all {
		phys := buildSarifPhysicalLocation(item.ref)
		if phys == nil {
			continue
		}
		key := item.label + "|" + refDedupKey(item.ref)
		if item.label == "源码引用" && refDedupKey(item.ref) == primaryKey {
			continue
		}
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		msg := item.label
		if item.ref.EvidenceID != "" {
			msg += "（证据编号：" + item.ref.EvidenceID + "）"
		}
		out = append(out, sarifLocation{
			ID:               len(out) + 1,
			PhysicalLocation: phys,
			Message:          &sarifMessage{Text: msg},
		})
	}
	return out
}

func refDedupKey(ref reportRef) string {
	end := ref.End
	if ref.Start > 0 && end < ref.Start {
		end = ref.Start
	}
	return fmt.Sprintf("%s:%d:%d", sarifArtifactURI(ref.Path), ref.Start, end)
}

func buildSarifCodeFlows(steps []reportTraceStep) []sarifCodeFlow {
	if len(steps) == 0 {
		return nil
	}
	locs := make([]sarifThreadFlowLocation, 0, len(steps))
	for _, step := range steps {
		phys := buildSarifPhysicalLocation(step.reportRef)
		if phys == nil {
			continue
		}
		desc := strings.TrimSpace(step.Description)
		if desc == "" {
			desc = fmt.Sprintf("步骤 %d", len(locs)+1)
		}
		locs = append(locs, sarifThreadFlowLocation{
			Location: sarifLocation{
				PhysicalLocation: phys,
				Message:          &sarifMessage{Text: desc},
			},
			NestingLevel:   0,
			ExecutionOrder: len(locs) + 1,
		})
	}
	if len(locs) == 0 {
		return nil
	}
	return []sarifCodeFlow{{
		Message:     &sarifMessage{Text: "漏洞证据调用链路"},
		ThreadFlows: []sarifThreadFlow{{Locations: locs}},
	}}
}

func sarifFingerprint(ruleID string, cand reportExportCandidate) string {
	raw := fmt.Sprintf("%s|%s|%d|%d|%s",
		ruleID, sarifArtifactURI(cand.Location.Path), cand.Location.Start, cand.Location.End, strings.TrimSpace(cand.Title))
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:16])
}

func sanitizeSarifAttackChains(chains []reportAttackChain, candCount int) []reportAttackChain {
	if len(chains) == 0 || candCount <= 0 {
		return nil
	}
	out := make([]reportAttackChain, 0, len(chains))
	for _, ch := range chains {
		valid := make([]int, 0, len(ch.CandidateIndices))
		for _, idx := range ch.CandidateIndices {
			if idx < 0 || idx >= candCount {
				continue
			}
			if len(valid) > 0 && valid[len(valid)-1] == idx {
				continue
			}
			valid = append(valid, idx)
		}
		if len(valid) == 0 {
			continue
		}
		ch.CandidateIndices = valid
		out = append(out, ch)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
