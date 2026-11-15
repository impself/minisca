package store

import (
	"context"
	"errors"
	"fmt"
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
	if err != nil {
		return Evidence{}, fmt.Errorf("get evidence %s: %w", evidenceID, ErrEvidenceNotFound)
	}
	return e, nil
}

// ErrEvidenceNotFound 表示 evidence_id 不存在。
var ErrEvidenceNotFound = errors.New("evidence not found")
