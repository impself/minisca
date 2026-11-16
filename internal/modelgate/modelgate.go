// Package modelgate 统一模型调用登记：请求幂等映射与用量结算。
// 不做预算限制；全部调用（含重试）如实记账，供用量统计使用。
package modelgate

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var ErrDuplicateRequest = errors.New("duplicate model request")

// purposes 是允许的请求目的，与 Python LLMClient 白名单一致。
var purposes = map[string]bool{"investigate": true, "summarize": true, "format": true}

// Service 在指定连接池上执行登记。
type Service struct {
	pool *pgxpool.Pool
}

func New(pool *pgxpool.Pool) *Service { return &Service{pool: pool} }

// Decision 是一次登记的结果。
type Decision struct {
	CallID string
}

// Authorize 登记一次模型请求并返回唯一 call_id。同一 (scan, request_id)
// 幂等返回原 call_id；唯一索引兜底并发插入。
func (s *Service) Authorize(ctx context.Context, scanID, requestID, purpose string) (Decision, error) {
	if !purposes[purpose] {
		return Decision{}, fmt.Errorf("unknown purpose %q", purpose)
	}
	var prevID string
	err := s.pool.QueryRow(ctx,
		`SELECT call_id::text FROM model_calls
		 WHERE scan_id = $1::uuid AND request_id = $2`, scanID, requestID,
	).Scan(&prevID)
	if err == nil {
		return Decision{CallID: prevID}, fmt.Errorf("%w: %s", ErrDuplicateRequest, prevID)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return Decision{}, err
	}
	var callID string
	if err := s.pool.QueryRow(ctx,
		`INSERT INTO model_calls (scan_id, request_id, purpose, status)
		 VALUES ($1::uuid, $2, $3, 'authorized') RETURNING call_id::text`,
		scanID, requestID, purpose).Scan(&callID); err != nil {
		// 并发同编号由唯一索引兜底：插入冲突即回查已有记录，映射同一编号。
		var prevID string
		if qerr := s.pool.QueryRow(ctx,
			`SELECT call_id::text FROM model_calls
			 WHERE scan_id = $1::uuid AND request_id = $2`, scanID, requestID,
		).Scan(&prevID); qerr == nil {
			return Decision{CallID: prevID}, fmt.Errorf("%w: %s", ErrDuplicateRequest, prevID)
		}
		return Decision{}, err
	}
	return Decision{CallID: callID}, nil
}

// Complete 结算一次已发送请求的用量；usage 为 nil 表示未知。
func (s *Service) Complete(ctx context.Context, callID string, promptTokens, completionTokens *int) error {
	tag, err := s.pool.Exec(ctx,
		`UPDATE model_calls SET status='completed',
		 prompt_tokens = COALESCE($2, prompt_tokens),
		 completion_tokens = COALESCE($3, completion_tokens)
		 WHERE call_id = $1::uuid AND status IN ('authorized','sent')`,
		callID, promptTokens, completionTokens)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("model call %s not in completable state", callID)
	}
	return nil
}

// MarkUnknownAfterAuthorize 把没有真实发送资格的已登记请求标记为未知
// （诊断模式或未配置模型；编号保留，账目如实）。
func (s *Service) MarkUnknownAfterAuthorize(ctx context.Context, callID string) error {
	tag, err := s.pool.Exec(ctx,
		`UPDATE model_calls SET status='unknown' WHERE call_id = $1::uuid AND status = 'authorized'`, callID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("model call %s not in authorized state", callID)
	}
	return nil
}

// MarkUnknown 保留结果未知请求的原编号（不自动重发）。
func (s *Service) MarkUnknown(ctx context.Context, callID string) error {
	tag, err := s.pool.Exec(ctx,
		`UPDATE model_calls SET status='unknown' WHERE call_id = $1::uuid AND status = 'sent'`, callID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("model call %s not in sent state", callID)
	}
	return nil
}
