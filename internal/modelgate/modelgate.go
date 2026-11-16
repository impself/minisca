// Package modelgate 统一模型准入：全部请求登记、轮次余额控制与幂等映射。
// 供应商发送只发生在授权之后；拒绝与未知都保留账本记录。
package modelgate

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrNoQuota          = errors.New("model quota exhausted")
	ErrBudgetNotSet     = errors.New("model round budget not configured")
	ErrDuplicateRequest = errors.New("duplicate model request")
)

// purposes 是允许的请求目的，与 Python LLMClient 白名单一致。
var purposes = map[string]bool{"investigate": true, "summarize": true, "format": true}

// Service 在指定连接池上执行准入；预算存于 settings.model_round_budget。
type Service struct {
	pool *pgxpool.Pool
}

func New(pool *pgxpool.Pool) *Service { return &Service{pool: pool} }

// SetRoundBudget 写入本轮授权总额（含失败与未知在内的全部已用请求）。
func (s *Service) SetRoundBudget(ctx context.Context, total int) error {
	if total < 0 {
		return fmt.Errorf("budget must be >= 0")
	}
	_, err := s.pool.Exec(ctx,
		`INSERT INTO settings (key, value) VALUES ('model_round_budget', $1)
		 ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, fmt.Sprint(total))
	return err
}

// Decision 是一次准入的结果。
type Decision struct {
	CallID  string
	Granted bool
	Reason  string
}

// Authorize 校验余额并登记请求。同一 (scan, request_id) 幂等返回原 call_id；
// 余额不足写 denied 记录并返回 ErrNoQuota。
func (s *Service) Authorize(ctx context.Context, scanID, requestID, purpose string) (Decision, error) {
	if !purposes[purpose] {
		return Decision{}, fmt.Errorf("unknown purpose %q", purpose)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Decision{}, err
	}
	defer tx.Rollback(ctx)

	// 幂等：同 scan 同 request_id 已有记录时返回原结果，不再产生新发送。
	var prevID, prevStatus string
	err = tx.QueryRow(ctx,
		`SELECT call_id::text, status FROM model_calls
		 WHERE scan_id = $1::uuid AND request_id = $2`, scanID, requestID,
	).Scan(&prevID, &prevStatus)
	if err == nil {
		// 幂等：返回原 call_id；错误类型跟随既有状态，便于调用方区分
		// 重复授权与重复拒绝。
		if prevStatus == "denied" {
			return Decision{CallID: prevID}, fmt.Errorf("%w: previous denial %s", ErrNoQuota, prevID)
		}
		return Decision{CallID: prevID, Granted: prevStatus == "authorized" || prevStatus == "sent"},
			fmt.Errorf("%w: %s", ErrDuplicateRequest, prevID)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return Decision{}, err
	}

	// FOR UPDATE 锁定预算行：同一事务内串行化"读额度→统计→插入"，
	// 阻止跨会话与并发的超额授权（H01）。
	var budget int
	err = tx.QueryRow(ctx,
		`SELECT value::int FROM settings WHERE key = 'model_round_budget' FOR UPDATE`).Scan(&budget)
	if errors.Is(err, pgx.ErrNoRows) {
		return Decision{}, ErrBudgetNotSet
	}
	if err != nil {
		return Decision{}, err
	}
	// 轮次预算是全局额度，用量统计不按会话过滤。
	var used int
	if err := tx.QueryRow(ctx,
		`SELECT count(*) FROM model_calls
		 WHERE status IN ('authorized','sent','unknown','completed','failed')`).Scan(&used); err != nil {
		return Decision{}, err
	}

	if used >= budget {
		var callID string
		if err := tx.QueryRow(ctx,
			`INSERT INTO model_calls (scan_id, request_id, purpose, status)
			 VALUES ($1::uuid, $2, $3, 'denied') RETURNING call_id::text`,
			scanID, requestID, purpose).Scan(&callID); err != nil {
			return Decision{}, err
		}
		if err := tx.Commit(ctx); err != nil {
			return Decision{}, err
		}
		return Decision{CallID: callID},
			fmt.Errorf("%w: used %d of %d", ErrNoQuota, used, budget)
	}

	var callID string
	if err := tx.QueryRow(ctx,
		`INSERT INTO model_calls (scan_id, request_id, purpose, status)
		 VALUES ($1::uuid, $2, $3, 'authorized') RETURNING call_id::text`,
		scanID, requestID, purpose).Scan(&callID); err != nil {
		return Decision{}, err
	}
	return Decision{CallID: callID, Granted: true}, tx.Commit(ctx)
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

// MarkUnknownAfterAuthorize 把刚授权的请求标记为未知（check 诊断模式
// 不持有发送授权；编号保留，不计入供应商发送）。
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

// MarkUnknown 保留结果未知请求的原编号（V1 不自动重发）。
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
