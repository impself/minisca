package store

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	ScanFlowVerifyRequestPrefix = "scanflow-verify/"
	ScanFlowWorkRequestPrefix   = "scanflow-work/"
)

type WorkEdge struct {
	UpstreamID   string `json:"upstream_id"`
	DownstreamID string `json:"downstream_id"`
}

type WorkItemEvidence struct {
	EvidenceID    string `json:"evidence_id"`
	Path          string `json:"path"`
	Start         int    `json:"start"`
	End           int    `json:"end"`
	Role          string `json:"role"`
	ContentSHA256 string `json:"content_sha256"`
}

type WorkItemCall struct {
	CallID           string    `json:"call_id"`
	Purpose          string    `json:"purpose"`
	Status           string    `json:"status"`
	ModelName        string    `json:"model_name"`
	PromptTokens     *int      `json:"prompt_tokens"`
	CompletionTokens *int      `json:"completion_tokens"`
	CreatedAt        time.Time `json:"created_at"`
}

type WorkItemInspection struct {
	WorkItem   WorkItem           `json:"work_item"`
	Evidence   []WorkItemEvidence `json:"evidence"`
	ModelCalls []WorkItemCall     `json:"model_calls"`
}

// 已读取证据按 run_id 与 work_key 归属；模型幂等编号绑定该逻辑工作项最早的编号。
// 恢复后仍能回查原有记录，当前代次的时间则由该代次的 work_items 提供。
const workItemEvidenceFrom = `FROM run_evidence re
	JOIN evidence_reads e ON e.evidence_id = re.evidence_id AND e.snapshot_digest = r.snapshot_digest
	WHERE re.run_id = w.run_id AND re.work_id = w.work_key`

const workItemCallsFrom = `FROM model_calls m
	WHERE m.scan_id = w.scan_id AND m.run_id = w.run_id
	  AND (
		(w.kind = 'verify' AND m.request_id = '` + ScanFlowVerifyRequestPrefix + `' || (
			SELECT original.id::text FROM work_items original
			WHERE original.run_id = w.run_id AND original.work_key = w.work_key
			ORDER BY original.generation LIMIT 1
		))
		OR m.request_id LIKE '` + ScanFlowWorkRequestPrefix + `' || (
			SELECT original.id::text FROM work_items original
			WHERE original.run_id = w.run_id AND original.work_key = w.work_key
			ORDER BY original.generation LIMIT 1
		) || '/%'
	  )`

const workItemStats = `CROSS JOIN LATERAL (
	SELECT count(*) AS evidence_count ` + workItemEvidenceFrom + `
) ev CROSS JOIN LATERAL (
	SELECT count(*) AS call_count,
		COALESCE(sum(COALESCE(m.prompt_tokens, 0)::bigint + COALESCE(m.completion_tokens, 0)::bigint), 0) AS total_tokens
	` + workItemCallsFrom + `
) calls`

const workItemDocument = `jsonb_build_object(
	'id', w.id, 'kind', w.kind, 'work_key', w.work_key, 'generation', w.generation,
	'status', w.status, 'pending_deps', w.pending_deps, 'attempt', w.attempt, 'max_attempts', w.max_attempts,
	'owner_id', w.owner_id, 'updated_at', w.updated_at, 'started_at', w.started_at, 'finished_at', w.finished_at,
	'evidence_count', ev.evidence_count, 'call_count', calls.call_count, 'total_tokens', calls.total_tokens
)`

var ErrWorkItemNotFound = errors.New("work item not found in current generation")

func (s *Store) InspectWorkItem(ctx context.Context, scanID, runID, workID string) (WorkItemInspection, error) {
	var raw []byte
	err := s.pool.QueryRow(ctx, `SELECT jsonb_build_object(
		'work_item', `+workItemDocument+`,
		'evidence', COALESCE((SELECT jsonb_agg(jsonb_build_object(
			'evidence_id', e.evidence_id, 'path', e.path, 'start', e.start_line, 'end', e.end_line,
			'role', re.role, 'content_sha256', e.content_sha256
		) ORDER BY e.path, e.start_line, e.end_line, e.evidence_id) `+workItemEvidenceFrom+`), '[]'::jsonb),
		'model_calls', COALESCE((SELECT jsonb_agg(jsonb_build_object(
			'call_id', m.call_id, 'purpose', m.purpose, 'status', m.status, 'model_name', m.model_name,
			'prompt_tokens', m.prompt_tokens, 'completion_tokens', m.completion_tokens, 'created_at', m.created_at
		) ORDER BY m.created_at, m.call_id) `+workItemCallsFrom+`), '[]'::jsonb)
	) FROM review_runs r JOIN work_items w ON w.run_id = r.id AND w.scan_id = r.task_id AND w.generation = r.generation
	`+workItemStats+`
	WHERE r.task_id = $1::uuid AND r.id = $2::uuid AND w.id = $3::uuid`, scanID, runID, workID).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return WorkItemInspection{}, ErrWorkItemNotFound
	}
	if err != nil {
		return WorkItemInspection{}, fmt.Errorf("inspect work item %s: %w", workID, err)
	}
	var out WorkItemInspection
	if err := json.Unmarshal(raw, &out); err != nil {
		return WorkItemInspection{}, fmt.Errorf("decode work item %s: %w", workID, err)
	}
	return out, nil
}
