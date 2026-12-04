package store

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// UsageSummary 统计平台全局模型调用、Token、在途预留与运行分布。
type UsageSummary struct {
	TotalCalls       int   `json:"total_calls"`
	CompletedCalls   int   `json:"completed_calls"`
	UnknownCalls     int   `json:"unknown_calls"`
	FailedCalls      int   `json:"failed_calls"`
	DeniedCalls      int   `json:"denied_calls"`
	InFlightCalls    int   `json:"in_flight_calls"`
	PromptTokens     int64 `json:"prompt_tokens"`
	CompletionTokens int64 `json:"completion_tokens"`
	TotalTokens      int64 `json:"total_tokens"`
	ReservedTokens   int64 `json:"reserved_tokens"`
	AgentCalls       int   `json:"agent_calls"`
	AgentTotalTokens int64 `json:"agent_total_tokens"`
	TotalRuns        int   `json:"total_runs"`
	CompletedRuns    int   `json:"completed_runs"`
	FailedRuns       int   `json:"failed_runs"`
	RunningRuns      int   `json:"running_runs"`
}

type UsageModelRow struct {
	Model            string `json:"model"`
	Calls            int    `json:"calls"`
	UnknownCalls     int    `json:"unknown_calls"`
	PromptTokens     int64  `json:"prompt_tokens"`
	CompletionTokens int64  `json:"completion_tokens"`
	TotalTokens      int64  `json:"total_tokens"`
}

type UsagePurposeRow struct {
	Purpose          string `json:"purpose"`
	Calls            int    `json:"calls"`
	UnknownCalls     int    `json:"unknown_calls"`
	PromptTokens     int64  `json:"prompt_tokens"`
	CompletionTokens int64  `json:"completion_tokens"`
	TotalTokens      int64  `json:"total_tokens"`
}

type UsageProjectRow struct {
	ProjectKey   string `json:"project_key"`
	ProjectName  string `json:"project_name"`
	Calls        int    `json:"calls"`
	UnknownCalls int    `json:"unknown_calls"`
	TotalTokens  int64  `json:"total_tokens"`
}

type UsageStopReasonRow struct {
	Reason string `json:"reason"`
	Count  int    `json:"count"`
}

type UsageAnomalyRow struct {
	CallID         string    `json:"call_id"`
	ScanID         *string   `json:"scan_id,omitzero"`
	ScanGoal       string    `json:"scan_goal"`
	RunID          *string   `json:"run_id,omitzero"`
	Purpose        string    `json:"purpose"`
	Status         string    `json:"status"`
	ReservedTokens int       `json:"reserved_tokens"`
	CreatedAt      time.Time `json:"created_at"`
}

// UsageOverview 是 /api/usage 返回的集中账本统计视图。
type UsageOverview struct {
	Summary         UsageSummary         `json:"summary"`
	ByModel         []UsageModelRow      `json:"by_model"`
	ByPurpose       []UsagePurposeRow    `json:"by_purpose"`
	ByProject       []UsageProjectRow    `json:"by_project"`
	StopReasons     []UsageStopReasonRow `json:"stop_reasons"`
	RecentAnomalies []UsageAnomalyRow    `json:"recent_anomalies"`
}

// UsageOverviewStats 并行聚合 model_calls、agent_model_calls 与 review_runs 的全局用量。
func (s *Store) UsageOverviewStats(ctx context.Context) (UsageOverview, error) {
	var out UsageOverview
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var (
		wg       sync.WaitGroup
		errOnce  sync.Once
		firstErr error
	)
	recordErr := func(err error) {
		if err != nil {
			errOnce.Do(func() {
				firstErr = err
				cancel()
			})
		}
	}
	run := func(fn func() error) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			recordErr(fn())
		}()
	}

	run(func() error {
		if err := s.pool.QueryRow(ctx, `
			SELECT
				count(*)::int,
				count(*) FILTER (WHERE status = 'completed')::int,
				count(*) FILTER (WHERE status = 'unknown')::int,
				count(*) FILTER (WHERE status = 'failed')::int,
				count(*) FILTER (WHERE status = 'denied')::int,
				count(*) FILTER (WHERE status IN ('authorized', 'sent'))::int,
				COALESCE(SUM(prompt_tokens::bigint), 0)::bigint,
				COALESCE(SUM(completion_tokens::bigint), 0)::bigint,
				COALESCE(SUM(COALESCE(prompt_tokens, 0)::bigint + COALESCE(completion_tokens, 0)::bigint), 0)::bigint,
				COALESCE(SUM(reserved_tokens::bigint) FILTER (WHERE status IN ('authorized', 'sent', 'unknown')), 0)::bigint
			FROM model_calls`).Scan(
			&out.Summary.TotalCalls,
			&out.Summary.CompletedCalls,
			&out.Summary.UnknownCalls,
			&out.Summary.FailedCalls,
			&out.Summary.DeniedCalls,
			&out.Summary.InFlightCalls,
			&out.Summary.PromptTokens,
			&out.Summary.CompletionTokens,
			&out.Summary.TotalTokens,
			&out.Summary.ReservedTokens,
		); err != nil {
			return fmt.Errorf("usage call summary: %w", err)
		}
		return nil
	})
	run(func() error {
		if err := s.pool.QueryRow(ctx, `
			SELECT
				count(*)::int,
				COALESCE(SUM(COALESCE(prompt_tokens, 0)::bigint + COALESCE(completion_tokens, 0)::bigint), 0)::bigint
			FROM agent_model_calls`).Scan(
			&out.Summary.AgentCalls,
			&out.Summary.AgentTotalTokens,
		); err != nil {
			return fmt.Errorf("usage agent summary: %w", err)
		}
		return nil
	})
	run(func() error {
		if err := s.pool.QueryRow(ctx, `
			SELECT
				count(*)::int,
				count(*) FILTER (WHERE status = 'completed')::int,
				count(*) FILTER (WHERE status = 'failed')::int,
				count(*) FILTER (WHERE status = 'running')::int
			FROM review_runs`).Scan(
			&out.Summary.TotalRuns,
			&out.Summary.CompletedRuns,
			&out.Summary.FailedRuns,
			&out.Summary.RunningRuns,
		); err != nil {
			return fmt.Errorf("usage run summary: %w", err)
		}
		return nil
	})
	run(func() error {
		rows, err := s.queryUsageByModel(ctx)
		if err == nil {
			out.ByModel = rows
		}
		return err
	})
	run(func() error {
		rows, err := s.queryUsageByPurpose(ctx)
		if err == nil {
			out.ByPurpose = rows
		}
		return err
	})
	run(func() error {
		rows, err := s.queryUsageByProject(ctx)
		if err == nil {
			out.ByProject = rows
		}
		return err
	})
	run(func() error {
		rows, err := s.queryUsageStopReasons(ctx)
		if err == nil {
			out.StopReasons = rows
		}
		return err
	})
	run(func() error {
		rows, err := s.queryUsageAnomalies(ctx)
		if err == nil {
			out.RecentAnomalies = rows
		}
		return err
	})

	wg.Wait()
	if firstErr != nil {
		return UsageOverview{}, firstErr
	}
	return out, nil
}

func (s *Store) queryUsageByModel(ctx context.Context) ([]UsageModelRow, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT model_name,
			count(*)::int AS calls,
			count(*) FILTER (WHERE status = 'unknown')::int AS unknown_calls,
			COALESCE(SUM(prompt_tokens::bigint), 0)::bigint AS prompt_tokens,
			COALESCE(SUM(completion_tokens::bigint), 0)::bigint AS completion_tokens,
			COALESCE(SUM(COALESCE(prompt_tokens, 0)::bigint + COALESCE(completion_tokens, 0)::bigint), 0)::bigint AS total_tokens
		FROM (
			SELECT COALESCE(NULLIF(m.model_name, ''), NULLIF(r.model, ''), '未记录') AS model_name,
				m.status, m.prompt_tokens, m.completion_tokens
			FROM model_calls m
			LEFT JOIN review_runs r ON r.id = m.run_id
		) sub
		GROUP BY model_name
		ORDER BY total_tokens DESC, calls DESC, model_name ASC`)
	if err != nil {
		return nil, fmt.Errorf("usage by model: %w", err)
	}
	defer rows.Close()

	list := make([]UsageModelRow, 0)
	for rows.Next() {
		var row UsageModelRow
		if err := rows.Scan(&row.Model, &row.Calls, &row.UnknownCalls,
			&row.PromptTokens, &row.CompletionTokens, &row.TotalTokens); err != nil {
			return nil, fmt.Errorf("scan usage model: %w", err)
		}
		list = append(list, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate usage model: %w", err)
	}
	return list, nil
}

func (s *Store) queryUsageByPurpose(ctx context.Context) ([]UsagePurposeRow, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT p,
			count(*)::int AS calls,
			count(*) FILTER (WHERE status = 'unknown')::int AS unknown_calls,
			COALESCE(SUM(prompt_tokens::bigint), 0)::bigint AS prompt_tokens,
			COALESCE(SUM(completion_tokens::bigint), 0)::bigint AS completion_tokens,
			COALESCE(SUM(COALESCE(prompt_tokens, 0)::bigint + COALESCE(completion_tokens, 0)::bigint), 0)::bigint AS total_tokens
		FROM (
			SELECT COALESCE(NULLIF(purpose, ''), 'unknown') AS p,
				status, prompt_tokens, completion_tokens
			FROM model_calls
		) sub
		GROUP BY p
		ORDER BY total_tokens DESC, calls DESC, p ASC`)
	if err != nil {
		return nil, fmt.Errorf("usage by purpose: %w", err)
	}
	defer rows.Close()

	list := make([]UsagePurposeRow, 0)
	for rows.Next() {
		var row UsagePurposeRow
		if err := rows.Scan(&row.Purpose, &row.Calls, &row.UnknownCalls,
			&row.PromptTokens, &row.CompletionTokens, &row.TotalTokens); err != nil {
			return nil, fmt.Errorf("scan usage purpose: %w", err)
		}
		list = append(list, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate usage purpose: %w", err)
	}
	return list, nil
}

func (s *Store) queryUsageByProject(ctx context.Context) ([]UsageProjectRow, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT project_key, project_name,
			count(*)::int AS calls,
			count(*) FILTER (WHERE status = 'unknown')::int AS unknown_calls,
			COALESCE(SUM(COALESCE(prompt_tokens, 0)::bigint + COALESCE(completion_tokens, 0)::bigint), 0)::bigint AS total_tokens
		FROM (
			SELECT
				CASE
					WHEN t.id IS NULL THEN '__deleted'
					WHEN t.project_id IS NULL THEN '__personal'
					ELSE t.project_id::text
				END AS project_key,
				CASE
					WHEN t.id IS NULL THEN '已删除会话'
					WHEN t.project_id IS NULL THEN '个人会话'
					ELSE COALESCE(p.name, '已删除项目')
				END AS project_name,
				m.status, m.prompt_tokens, m.completion_tokens
			FROM model_calls m
			LEFT JOIN tasks t ON t.id = m.scan_id
			LEFT JOIN projects p ON p.id = t.project_id
		) sub
		GROUP BY project_key, project_name
		ORDER BY total_tokens DESC, calls DESC, project_name ASC`)
	if err != nil {
		return nil, fmt.Errorf("usage by project: %w", err)
	}
	defer rows.Close()

	list := make([]UsageProjectRow, 0)
	for rows.Next() {
		var row UsageProjectRow
		if err := rows.Scan(&row.ProjectKey, &row.ProjectName, &row.Calls,
			&row.UnknownCalls, &row.TotalTokens); err != nil {
			return nil, fmt.Errorf("scan usage project: %w", err)
		}
		list = append(list, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate usage project: %w", err)
	}
	return list, nil
}

func (s *Store) queryUsageStopReasons(ctx context.Context) ([]UsageStopReasonRow, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT reason, count(*)::int AS run_count
		FROM (
			SELECT COALESCE(
				NULLIF(report->>'stop_reason', ''),
				CASE
					WHEN status = 'running' THEN 'running'
					WHEN status = 'paused' THEN 'budget_exhausted'
					ELSE 'failed_no_report'
				END
			) AS reason
			FROM review_runs
		) sub
		GROUP BY reason
		ORDER BY run_count DESC, reason ASC`)
	if err != nil {
		return nil, fmt.Errorf("usage stop reasons: %w", err)
	}
	defer rows.Close()

	list := make([]UsageStopReasonRow, 0)
	for rows.Next() {
		var row UsageStopReasonRow
		if err := rows.Scan(&row.Reason, &row.Count); err != nil {
			return nil, fmt.Errorf("scan stop reason: %w", err)
		}
		list = append(list, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate stop reasons: %w", err)
	}
	return list, nil
}

func (s *Store) queryUsageAnomalies(ctx context.Context) ([]UsageAnomalyRow, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT
			m.call_id::text,
			CASE WHEN t.id IS NOT NULL THEN m.scan_id::text ELSE NULL END,
			COALESCE(t.goal, ''),
			CASE WHEN t.id IS NOT NULL THEN m.run_id::text ELSE NULL END,
			COALESCE(NULLIF(m.purpose, ''), 'unknown'),
			m.status,
			m.reserved_tokens,
			m.created_at
		FROM model_calls m
		LEFT JOIN tasks t ON t.id = m.scan_id
		WHERE m.status IN ('unknown', 'failed', 'denied')
		ORDER BY m.created_at DESC, m.call_id DESC
		LIMIT 30`)
	if err != nil {
		return nil, fmt.Errorf("usage anomalies: %w", err)
	}
	defer rows.Close()

	list := make([]UsageAnomalyRow, 0)
	for rows.Next() {
		var row UsageAnomalyRow
		if err := rows.Scan(&row.CallID, &row.ScanID, &row.ScanGoal, &row.RunID,
			&row.Purpose, &row.Status, &row.ReservedTokens, &row.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan usage anomaly: %w", err)
		}
		list = append(list, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate usage anomalies: %w", err)
	}
	return list, nil
}
