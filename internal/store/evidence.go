package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// Evidence 是一次原文读取的可回查记录。
type Evidence struct {
	ID             string
	SnapshotDigest string
	Path           string
	StartLine      int
	EndLine        int
	ContentSHA256  string
}

// RecordEvidence 登记一次读取，返回 evidence_id；同一快照同一区间幂等。
func (s *Store) RecordEvidence(ctx context.Context, e Evidence) (string, error) {
	row := s.pool.QueryRow(ctx,
		`INSERT INTO evidence_reads (snapshot_digest, path, start_line, end_line, content_sha256)
		 VALUES ($1, $2, $3, $4, $5)
		 ON CONFLICT (snapshot_digest, path, start_line, end_line)
		 DO UPDATE SET content_sha256 = EXCLUDED.content_sha256
		 RETURNING evidence_id::text`,
		e.SnapshotDigest, e.Path, e.StartLine, e.EndLine, e.ContentSHA256,
	)
	var id string
	if err := row.Scan(&id); err != nil {
		return "", fmt.Errorf("record evidence %s %d-%d: %w", e.Path, e.StartLine, e.EndLine, err)
	}
	return id, nil
}

// GetEvidence 按编号回查；不存在返回 ErrEvidenceNotFound。
func (s *Store) GetEvidence(ctx context.Context, evidenceID string) (Evidence, error) {
	row := s.pool.QueryRow(ctx,
		`SELECT evidence_id::text, snapshot_digest, path, start_line, end_line, content_sha256
		 FROM evidence_reads WHERE evidence_id = $1::uuid`, evidenceID,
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

// ErrCheckpointNotFound 表示会话没有检查点。
var ErrCheckpointNotFound = errors.New("checkpoint not found")

// Checkpoint 是一次版本化的调查状态保存。
type Checkpoint struct {
	ID      string
	ScanID  string
	RunID   string
	Version string
	State   json.RawMessage
}

// SaveCheckpoint 保存检查点并返回编号。
func (s *Store) SaveCheckpoint(ctx context.Context, cp Checkpoint) (string, error) {
	var id string
	err := s.pool.QueryRow(ctx,
		`INSERT INTO checkpoints (scan_id, run_id, version, state)
		 VALUES ($1::uuid, NULLIF($2, '')::uuid, $3, $4)
		 RETURNING id::text`, cp.ScanID, cp.RunID, cp.Version, string(cp.State)).Scan(&id)
	if err != nil {
		return "", fmt.Errorf("save checkpoint: %w", err)
	}
	return id, nil
}

// LatestCheckpoint 返回会话最近的检查点；无记录返回 ErrCheckpointNotFound。
func (s *Store) LatestCheckpoint(ctx context.Context, scanID string) (Checkpoint, error) {
	row := s.pool.QueryRow(ctx,
		`SELECT id::text, scan_id::text, COALESCE(run_id::text, ''), version, state FROM checkpoints
		 WHERE scan_id = $1::uuid ORDER BY created_at DESC LIMIT 1`, scanID)
	var cp Checkpoint
	err := row.Scan(&cp.ID, &cp.ScanID, &cp.RunID, &cp.Version, &cp.State)
	if err != nil {
		return Checkpoint{}, ErrCheckpointNotFound
	}
	return cp, nil
}
