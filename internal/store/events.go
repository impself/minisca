package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// 事件类型：导入阶段三类。运行与报告事件随后续步骤加入同一张表。
const (
	EventImportStarted   = "import.started"
	EventImportCompleted = "import.completed"
	EventImportFailed    = "import.failed"
)

// Event 是 scan_events 的一行；Payload 保持原始 JSON，语义由展示层解释。
type Event struct {
	Seq       int64
	ScanID    string
	RunID     *string
	Type      string
	Payload   json.RawMessage
	CreatedAt time.Time
}

// emitEvent 在状态变更事务内追加一条事件。调用方必须已在同一事务中
// UPDATE 过 tasks 行（排他锁在手），保证并发下的 seq 单调无空洞。
func emitEvent(ctx context.Context, tx pgx.Tx, scanID string, typ string, payload any) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal event %s payload: %w", typ, err)
	}
	var seq int64
	if err := tx.QueryRow(ctx,
		`SELECT coalesce(max(seq), 0) + 1 FROM scan_events WHERE scan_id = $1::uuid`,
		scanID,
	).Scan(&seq); err != nil {
		return fmt.Errorf("alloc event seq for %s: %w", scanID, err)
	}
	_, err = tx.Exec(ctx,
		`INSERT INTO scan_events (scan_id, seq, type, payload) VALUES ($1::uuid, $2, $3, $4)`,
		scanID, seq, typ, data,
	)
	if err != nil {
		return fmt.Errorf("insert event %s: %w", typ, err)
	}
	return nil
}

// AppendRunEvent 在独立小事务里追加一条运行过程事件（如 run.round；
// run_id 由调用方放进 payload，与 run.finished 一致）。先占 tasks 行
// 排他锁再取 seq，保证并发下 seq 单调无空洞（与 emitEvent 约定一致）。
func (s *Store) AppendRunEvent(ctx context.Context, scanID, typ string, payload any) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `UPDATE tasks SET id = id WHERE id = $1::uuid`, scanID); err != nil {
		return err
	}
	if err := emitEvent(ctx, tx, scanID, typ, payload); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// ListScanEvents 返回 seq 大于 afterSeq 的事件（升序），只读已提交行。
func (s *Store) ListScanEvents(ctx context.Context, scanID string, afterSeq int64, limit int) ([]Event, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT seq, scan_id::text, run_id::text, type, payload, created_at
		 FROM scan_events
		 WHERE scan_id = $1::uuid AND seq > $2
		 ORDER BY seq ASC LIMIT $3`, scanID, afterSeq, limit)
	if err != nil {
		return nil, fmt.Errorf("list events of %s: %w", scanID, err)
	}
	defer rows.Close()

	var events []Event
	for rows.Next() {
		var e Event
		if err := rows.Scan(&e.Seq, &e.ScanID, &e.RunID, &e.Type, &e.Payload, &e.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan event: %w", err)
		}
		events = append(events, e)
	}
	return events, rows.Err()
}
