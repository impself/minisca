package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Evidence 是一次原文读取的可回查记录。Role/WorkID 记录读取发生时的角色
// 与工作项：evidence_reads 按区间幂等共享 evidence_id，归属信息落在
// run_evidence 关联行上。
type Evidence struct {
	ID             string
	SnapshotDigest string
	Path           string
	StartLine      int
	EndLine        int
	ContentSHA256  string
	Role           string
	WorkID         string
}

// RecordEvidence 登记一次读取，返回 evidence_id；同一快照同一区间幂等，
// 归属行按（运行, 证据, 工作项）分别保留。
func (s *Store) RecordEvidence(ctx context.Context, runID string, e Evidence) (string, error) {
	row := s.pool.QueryRow(ctx,
		`WITH evidence AS (
			INSERT INTO evidence_reads (snapshot_digest, path, start_line, end_line, content_sha256)
			VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (snapshot_digest, path, start_line, end_line)
			DO UPDATE SET content_sha256 = EXCLUDED.content_sha256
			RETURNING evidence_id
		), associated AS (
			INSERT INTO run_evidence (run_id, evidence_id, role, work_id)
			SELECT NULLIF($6, '')::uuid, evidence_id, $7, $8 FROM evidence WHERE $6 <> ''
			ON CONFLICT (run_id, evidence_id, work_id) DO NOTHING
		)
		SELECT evidence_id::text FROM evidence`,
		e.SnapshotDigest, e.Path, e.StartLine, e.EndLine, e.ContentSHA256, runID, e.Role, e.WorkID,
	)
	var id string
	if err := row.Scan(&id); err != nil {
		return "", fmt.Errorf("record evidence %s %d-%d: %w", e.Path, e.StartLine, e.EndLine, err)
	}
	return id, nil
}

// GetEvidence 按编号回查；不存在返回 ErrEvidenceNotFound。
func (s *Store) GetEvidence(ctx context.Context, scanID, runID, evidenceID string) (Evidence, error) {
	row := s.pool.QueryRow(ctx,
		`SELECT e.evidence_id::text, e.snapshot_digest, e.path, e.start_line, e.end_line, e.content_sha256
		 FROM run_evidence re
		 JOIN review_runs r ON r.id = re.run_id
		 JOIN evidence_reads e ON e.evidence_id = re.evidence_id AND e.snapshot_digest = r.snapshot_digest
		 WHERE r.task_id = $1::uuid AND re.run_id = $2::uuid AND re.evidence_id = $3::uuid`,
		scanID, runID, evidenceID,
	)
	var e Evidence
	err := row.Scan(&e.ID, &e.SnapshotDigest, &e.Path, &e.StartLine, &e.EndLine, &e.ContentSHA256)
	if errors.Is(err, pgx.ErrNoRows) {
		return Evidence{}, fmt.Errorf("get evidence %s: %w", evidenceID, ErrEvidenceNotFound)
	}
	if err != nil {
		return Evidence{}, fmt.Errorf("get evidence %s: %w", evidenceID, err)
	}
	return e, nil
}

// ErrEvidenceNotFound 表示 evidence_id 不存在。
var ErrEvidenceNotFound = errors.New("evidence not found")

// EvidenceReadByWork 核对该证据是否由指定角色与工作项读取（如 Verifier
// 独立复核工作项），供「双方独立确认」核对取证来源。
func (s *Store) EvidenceReadByWork(ctx context.Context, runID, evidenceID, role, workID string) (bool, error) {
	var exists bool
	err := s.pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM run_evidence
		 WHERE run_id = $1::uuid AND evidence_id = $2::uuid AND role = $3 AND work_id = $4)`,
		runID, evidenceID, role, workID,
	).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("evidence attribution %s %s/%s: %w", evidenceID, role, workID, err)
	}
	return exists, nil
}

// ListRunEvidence 返回本次运行已登记的全部去重源码读取区间，供多 Worker 汇总重建覆盖率。
func (s *Store) ListRunEvidence(ctx context.Context, scanID, runID string) ([]Evidence, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT DISTINCT e.evidence_id::text, e.snapshot_digest, e.path, e.start_line, e.end_line, e.content_sha256
		 FROM run_evidence re
		 JOIN review_runs r ON r.id = re.run_id
		 JOIN evidence_reads e ON e.evidence_id = re.evidence_id AND e.snapshot_digest = r.snapshot_digest
		 WHERE r.task_id = $1::uuid AND re.run_id = $2::uuid
		 ORDER BY e.path, e.start_line, e.end_line`, scanID, runID)
	if err != nil {
		return nil, fmt.Errorf("list run evidence %s: %w", runID, err)
	}
	defer rows.Close()
	var out []Evidence
	for rows.Next() {
		var e Evidence
		if err := rows.Scan(&e.ID, &e.SnapshotDigest, &e.Path, &e.StartLine, &e.EndLine, &e.ContentSHA256); err != nil {
			return nil, fmt.Errorf("scan run evidence %s: %w", runID, err)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// Checkpoint 是一次版本化的调查状态保存。
type Checkpoint struct {
	ID      string
	ScanID  string
	RunID   string
	Version string
	State   json.RawMessage
}

// sanitizePGJSON 移除 PostgreSQL jsonb 拒绝的 NUL 字节与未转义 \u0000 序列
// （如模型在 PoC 文本中输出空字节），保留已双重转义的字面 \\u0000。
func sanitizePGJSON(raw []byte) string {
	s := strings.ReplaceAll(string(raw), "\x00", "")
	if !strings.Contains(s, `\u0000`) && !strings.Contains(s, `\U0000`) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if i+6 <= len(s) && s[i] == '\\' && (s[i+1] == 'u' || s[i+1] == 'U') && s[i+2:i+6] == "0000" {
			slashes := 0
			for j := i - 1; j >= 0 && s[j] == '\\'; j-- {
				slashes++
			}
			if slashes%2 == 0 {
				b.WriteString(`\\u0000`)
				i += 6
				continue
			}
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

// SaveCheckpoint 保存检查点并返回编号。
func (s *Store) SaveCheckpoint(ctx context.Context, cp Checkpoint) (string, error) {
	var id string
	err := s.pool.QueryRow(ctx,
		`INSERT INTO checkpoints (scan_id, run_id, version, state)
		 VALUES ($1::uuid, NULLIF($2, '')::uuid, $3, $4)
		 RETURNING id::text`, cp.ScanID, cp.RunID, cp.Version, sanitizePGJSON(cp.State)).Scan(&id)
	if err != nil {
		return "", fmt.Errorf("save checkpoint: %w", err)
	}
	return id, nil
}

// LatestCheckpoint 读取指定审查运行的最新检查点；无检查点返回 ErrEvidenceNotFound。
func (s *Store) LatestCheckpoint(ctx context.Context, scanID, runID string) (Checkpoint, error) {
	var cp Checkpoint
	err := s.pool.QueryRow(ctx,
		`SELECT id::text, scan_id::text, run_id::text, version, state
		 FROM checkpoints
		 WHERE scan_id=$1::uuid AND run_id=$2::uuid
		 ORDER BY created_at DESC, id DESC
		 LIMIT 1`,
		scanID, runID,
	).Scan(&cp.ID, &cp.ScanID, &cp.RunID, &cp.Version, &cp.State)
	if errors.Is(err, pgx.ErrNoRows) {
		return Checkpoint{}, fmt.Errorf("latest checkpoint %s/%s: %w", scanID, runID, ErrEvidenceNotFound)
	}
	if err != nil {
		return Checkpoint{}, fmt.Errorf("latest checkpoint %s/%s: %w", scanID, runID, err)
	}
	return cp, nil
}
