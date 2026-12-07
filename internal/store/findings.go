package store

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
)

// FindingsFilter 控制跨会话漏洞台账查询条件。
type FindingsFilter struct {
	Scope        string // "latest"（默认，每审查最新有报告运行）或 "all"
	ProjectID    string // "" 全部，"__personal" 个人会话，或项目 UUID
	Verdict      string // "" | "pending" | "confirmed" | "false_positive"
	ReviewStatus string // "" | "confirmed_both" | "disputed" | "unverified"
	Query        string
	Limit        int // >0 时分页截断返回条数，0 表示保持兼容返回全部
	Offset       int
}

// FindingsSummary 统计当前作用域与项目下全部候选的分布（不受判定/复核筛选二次缩小）。
type FindingsSummary struct {
	Total         int `json:"total"`
	Pending       int `json:"pending"`
	Confirmed     int `json:"confirmed"`
	FalsePositive int `json:"false_positive"`
	ConfirmedBoth int `json:"confirmed_both"`
	Disputed      int `json:"disputed"`
	Unverified    int `json:"unverified"`
}

// FindingItem 是一条可在台账页直接分诊与跳转源码核对的候选问题。
type FindingItem struct {
	ScanID       string    `json:"scan_id"`
	ScanGoal     string    `json:"scan_goal"`
	ProjectID    *string   `json:"project_id,omitzero"`
	ProjectName  string    `json:"project_name"`
	RunID        string    `json:"run_id"`
	RunStartedAt time.Time `json:"run_started_at"`
	RunStatus    string    `json:"run_status"`
	ItemIndex    int       `json:"item_index"`
	Title        string    `json:"title"`
	Location     string    `json:"location"`
	Path         string    `json:"path"`
	StartLine    int       `json:"start_line"`
	EndLine      int       `json:"end_line"`
	Description  string    `json:"description"`
	PoC          string    `json:"poc"`
	Verification string    `json:"verification"`
	Impact       string    `json:"impact"`
	HasEvidence  bool      `json:"has_evidence"`
	ReviewStatus string    `json:"review_status"`
	ReviewReason string    `json:"review_reason,omitzero"`
	Verdict      string    `json:"verdict"`
	Note         string    `json:"note"`
}

// FindingsResult 是 /api/findings 的返回结构。
type FindingsResult struct {
	Findings []FindingItem   `json:"findings"`
	Summary  FindingsSummary `json:"summary"`
}

type findingRunRow struct {
	ScanID       string
	ScanGoal     string
	ProjectID    *string
	ProjectName  string
	RunID        string
	RunStartedAt time.Time
	RunStatus    string
	ReportJSON   []byte
}

type annotationKey struct {
	RunID     string
	ItemIndex int
}

type annotationVal struct {
	Verdict string
	Note    string
}

type rawCandidateDoc struct {
	Candidates []rawCandidate `json:"candidates"`
}

type rawCandidate struct {
	Title    string `json:"title"`
	Location struct {
		Path  string `json:"path"`
		Start int    `json:"start"`
		End   int    `json:"end"`
	} `json:"location"`
	Start        int    `json:"start"`
	End          int    `json:"end"`
	Description  string `json:"description"`
	PoC          string `json:"poc"`
	Verification string `json:"verification"`
	Impact       string `json:"impact"`
	Refs         []struct {
		EvidenceID string `json:"evidence_id"`
	} `json:"refs"`
	VerificationReview *struct {
		Status string `json:"status"`
		Reason string `json:"reason"`
	} `json:"verification_review"`
}

// ListFindings 聚合各审查会话的持久化候选与人工判定。
func (s *Store) ListFindings(ctx context.Context, filter FindingsFilter) (FindingsResult, error) {
	where := []string{"r.report IS NOT NULL"}
	var args []any
	switch filter.ProjectID {
	case "":
	case "__personal":
		where = append(where, "t.project_id IS NULL")
	default:
		args = append(args, filter.ProjectID)
		where = append(where, fmt.Sprintf("t.project_id = $%d::uuid", len(args)))
	}
	whereSQL := strings.Join(where, " AND ")

	var sqlStr string
	if filter.Scope == "all" {
		// 仅提取 candidates 数组片段且跳过零候选运行，避免将完整 report（含 excluded/coverage/omitted_refs）全量拉入内存。
		sqlStr = `SELECT t.id::text, t.goal, t.project_id::text, COALESCE(p.name, ''),
				r.id::text, r.started_at, r.status, r.report->'candidates'
			FROM review_runs r
			JOIN tasks t ON t.id = r.task_id
			LEFT JOIN projects p ON p.id = t.project_id
			WHERE ` + whereSQL + `
			  AND jsonb_typeof(r.report->'candidates') = 'array'
			  AND jsonb_array_length(r.report->'candidates') > 0
			ORDER BY r.started_at DESC, r.id DESC`
	} else {
		sqlStr = `SELECT scan_id, goal, project_id, project_name, run_id, started_at, run_status, candidates
			FROM (
				SELECT DISTINCT ON (t.id)
					t.id::text AS scan_id,
					t.goal AS goal,
					t.project_id::text AS project_id,
					COALESCE(p.name, '') AS project_name,
					r.id::text AS run_id,
					r.started_at AS started_at,
					r.status AS run_status,
					r.report->'candidates' AS candidates
				FROM tasks t
				LEFT JOIN projects p ON p.id = t.project_id
				JOIN review_runs r ON r.task_id = t.id
				WHERE ` + whereSQL + `
				ORDER BY t.id, r.started_at DESC, r.id DESC
			) latest
			WHERE jsonb_typeof(candidates) = 'array'
			  AND jsonb_array_length(candidates) > 0
			ORDER BY started_at DESC, run_id DESC`
	}

	rows, err := s.pool.Query(ctx, sqlStr, args...)
	if err != nil {
		return FindingsResult{}, fmt.Errorf("query findings runs: %w", err)
	}
	defer rows.Close()

	runs := make([]findingRunRow, 0)
	runIDs := make([]string, 0)
	for rows.Next() {
		var r findingRunRow
		if err := rows.Scan(&r.ScanID, &r.ScanGoal, &r.ProjectID, &r.ProjectName,
			&r.RunID, &r.RunStartedAt, &r.RunStatus, &r.ReportJSON); err != nil {
			return FindingsResult{}, fmt.Errorf("scan finding run: %w", err)
		}
		runs = append(runs, r)
		runIDs = append(runIDs, r.RunID)
	}
	if err := rows.Err(); err != nil {
		return FindingsResult{}, fmt.Errorf("iterate finding runs: %w", err)
	}

	annotations := make(map[annotationKey]annotationVal)
	if len(runIDs) > 0 {
		annRows, err := s.pool.Query(ctx,
			`SELECT run_id::text, item_index, verdict, note
			 FROM candidate_annotations
			 WHERE kind = 'candidate' AND run_id = ANY($1::uuid[])`, runIDs)
		if err != nil {
			return FindingsResult{}, fmt.Errorf("query finding annotations: %w", err)
		}
		defer annRows.Close()
		for annRows.Next() {
			var k annotationKey
			var v annotationVal
			if err := annRows.Scan(&k.RunID, &k.ItemIndex, &v.Verdict, &v.Note); err != nil {
				return FindingsResult{}, fmt.Errorf("scan finding annotation: %w", err)
			}
			annotations[k] = v
		}
		if err := annRows.Err(); err != nil {
			return FindingsResult{}, fmt.Errorf("iterate finding annotations: %w", err)
		}
	}

	return assembleFindings(runs, annotations, filter), nil
}

func assembleFindings(runs []findingRunRow, annotations map[annotationKey]annotationVal, filter FindingsFilter) FindingsResult {
	out := FindingsResult{
		Findings: make([]FindingItem, 0),
	}

	for _, run := range runs {
		if len(run.ReportJSON) == 0 {
			continue
		}
		var candidates []rawCandidate
		if err := json.Unmarshal(run.ReportJSON, &candidates); err != nil {
			// 兼容直接传入完整 report JSON 的单元测试或调用方。
			var doc rawCandidateDoc
			if err2 := json.Unmarshal(run.ReportJSON, &doc); err2 != nil {
				continue
			}
			candidates = doc.Candidates
		}

		for idx, c := range candidates {
			if item, ok := candidateItem(run, idx, c, annotations, filter, &out.Summary); ok {
				out.Findings = append(out.Findings, item)
			}
		}
	}

	if filter.Offset > 0 {
		if filter.Offset >= len(out.Findings) {
			out.Findings = []FindingItem{}
		} else {
			out.Findings = out.Findings[filter.Offset:]
		}
	}
	if filter.Limit > 0 && len(out.Findings) > filter.Limit {
		out.Findings = out.Findings[:filter.Limit]
	}
	return out
}

// candidateItem 把单个候选转成台账条目，并按 Total → verdict → reviewStatus
// 的顺序累计汇总计数。返回 false 表示候选被筛选条件排除；计数不受筛选影响。
func candidateItem(run findingRunRow, idx int, c rawCandidate, annotations map[annotationKey]annotationVal,
	filter FindingsFilter, summary *FindingsSummary) (FindingItem, bool) {
	projectName := run.ProjectName
	if projectName == "" {
		if run.ProjectID == nil {
			projectName = "个人会话"
		} else {
			projectName = "已删除项目"
		}
	}

	startLine := c.Location.Start
	if startLine == 0 && c.Start > 0 {
		startLine = c.Start
	}
	endLine := c.Location.End
	if endLine == 0 && c.End > 0 {
		endLine = c.End
	}
	locPath := c.Location.Path
	locText := locPath
	if locPath != "" && (startLine > 0 || endLine > 0) {
		locText = fmt.Sprintf("%s:%d-%d", locPath, startLine, endLine)
	}

	reviewStatus := "unverified"
	reviewReason := ""
	if c.VerificationReview != nil {
		switch c.VerificationReview.Status {
		case "confirmed_both", "disputed", "unverified":
			reviewStatus = c.VerificationReview.Status
		}
		reviewReason = c.VerificationReview.Reason
	}

	verdict := "pending"
	note := ""
	if ann, ok := annotations[annotationKey{RunID: run.RunID, ItemIndex: idx}]; ok {
		if ann.Verdict == "confirmed" || ann.Verdict == "false_positive" {
			verdict = ann.Verdict
		}
		note = ann.Note
	}

	hasEvidence := slices.ContainsFunc(c.Refs, func(ref struct {
		EvidenceID string `json:"evidence_id"`
	}) bool {
		return strings.TrimSpace(ref.EvidenceID) != ""
	})

	summary.Total++
	switch verdict {
	case "confirmed":
		summary.Confirmed++
	case "false_positive":
		summary.FalsePositive++
	default:
		summary.Pending++
	}
	switch reviewStatus {
	case "confirmed_both":
		summary.ConfirmedBoth++
	case "disputed":
		summary.Disputed++
	default:
		summary.Unverified++
	}

	if filter.Verdict != "" && verdict != filter.Verdict {
		return FindingItem{}, false
	}
	if filter.ReviewStatus != "" && reviewStatus != filter.ReviewStatus {
		return FindingItem{}, false
	}
	if q := strings.ToLower(strings.TrimSpace(filter.Query)); q != "" {
		if !strings.Contains(strings.ToLower(c.Title), q) &&
			!strings.Contains(strings.ToLower(locText), q) &&
			!strings.Contains(strings.ToLower(c.Description), q) &&
			!strings.Contains(strings.ToLower(run.ScanGoal), q) {
			return FindingItem{}, false
		}
	}

	return FindingItem{
		ScanID:       run.ScanID,
		ScanGoal:     run.ScanGoal,
		ProjectID:    run.ProjectID,
		ProjectName:  projectName,
		RunID:        run.RunID,
		RunStartedAt: run.RunStartedAt,
		RunStatus:    run.RunStatus,
		ItemIndex:    idx,
		Title:        c.Title,
		Location:     locText,
		Path:         locPath,
		StartLine:    startLine,
		EndLine:      endLine,
		Description:  c.Description,
		PoC:          c.PoC,
		Verification: c.Verification,
		Impact:       c.Impact,
		HasEvidence:  hasEvidence,
		ReviewStatus: reviewStatus,
		ReviewReason: reviewReason,
		Verdict:      verdict,
		Note:         note,
	}, true
}
