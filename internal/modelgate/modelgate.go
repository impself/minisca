// Package modelgate 统一模型调用登记：请求幂等映射与用量结算。
// 不做预算或次数限制；全部调用（含重试）如实记账，供用量统计使用。
package modelgate

import (
	"context"
	"errors"
	"fmt"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var ErrDuplicateRequest = errors.New("duplicate model request")

// purposes 是允许的请求目的，与 Python LLMClient 白名单一致。
var purposes = map[string]bool{
	"plan":        true,
	"investigate": true,
	"verify":      true,
	"arbitrate":   true,
	"summarize":   true,
	"format":      true,
}

// Service 在指定连接池上执行模型调用登记与结算，不设调用次数或 Token 上限。
type Service struct {
	pool *pgxpool.Pool
}

func New(pool *pgxpool.Pool) *Service { return &Service{pool: pool} }

// Decision 是一次调用登记的结果。
type Decision struct {
	CallID string
}

// EstimateTokens 与 Python context_selector.estimate_tokens 同规则的
// 确定性估算：ASCII 按 4 字符/Token 向上取整，非 ASCII 每字符 1 Token。
func EstimateTokens(s string) int {
	if s == "" {
		return 0
	}
	ascii := 0
	for _, r := range s {
		if r < 128 {
			ascii++
		}
	}
	return (ascii+3)/4 + utf8.RuneCountInString(s) - ascii
}

// Authorize 登记一次模型请求并返回唯一 call_id。runID 为空表示诊断模式等无
// 运行绑定的请求（run_id 落 NULL）。同一 (scan, request_id) 幂等返回原 call_id；
// 唯一索引兜底并发插入。
//
// 契约：重复请求时返回值同时携带非零 Decision.CallID 与 ErrDuplicateRequest，
// 调用方在出错分支也必须读取 CallID——协议要求同一请求编号始终映射同一 call_id，
// 记账与取消都依赖它。
func (s *Service) Authorize(ctx context.Context, scanID, runID, requestID, purpose string, inputTokens int, modelName, modelProfileID string) (Decision, error) {
	return s.authorize(ctx, s.pool, scanID, runID, requestID, purpose, inputTokens, modelName, modelProfileID)
}

// AuthorizeTx 将调用登记放在已经锁定执行资格的事务内。重复请求时与 Authorize
// 相同：Decision.CallID 与 ErrDuplicateRequest 同时返回，出错分支仍须读取 CallID。
func (s *Service) AuthorizeTx(ctx context.Context, tx pgx.Tx, scanID, runID, requestID, purpose string, inputTokens int, modelName, modelProfileID string) (Decision, error) {
	return s.authorize(ctx, tx, scanID, runID, requestID, purpose, inputTokens, modelName, modelProfileID)
}

type modelQuery interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func (s *Service) authorize(ctx context.Context, db modelQuery, scanID, runID, requestID, purpose string, inputTokens int, modelName, modelProfileID string) (Decision, error) {
	if !purposes[purpose] {
		return Decision{}, fmt.Errorf("unknown purpose %q", purpose)
	}
	var prevID string
	err := db.QueryRow(ctx,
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
	err = db.QueryRow(ctx,
		`INSERT INTO model_calls (scan_id, run_id, request_id, purpose, status, reserved_tokens, model_name, model_profile_id)
		 VALUES ($1::uuid, NULLIF($2, '')::uuid, $3, $4, 'authorized', $5, $6, NULLIF($7, '')::uuid)
		 ON CONFLICT (scan_id, request_id) DO NOTHING
		 RETURNING call_id::text`,
		scanID, runID, requestID, purpose, inputTokens, modelName, modelProfileID).Scan(&callID)
	if errors.Is(err, pgx.ErrNoRows) {
		var prevID string
		if qerr := db.QueryRow(ctx,
			`SELECT call_id::text FROM model_calls
			 WHERE scan_id = $1::uuid AND request_id = $2`, scanID, requestID,
		).Scan(&prevID); qerr == nil {
			return Decision{CallID: prevID}, fmt.Errorf("%w: %s", ErrDuplicateRequest, prevID)
		}
		return Decision{}, fmt.Errorf("duplicate model request %s not found after conflict", requestID)
	}
	if err != nil {
		return Decision{}, err
	}
	return Decision{CallID: callID}, nil
}

// Complete 结算一次已发送请求的用量；任一用量为 nil 表示该项未知。
func (s *Service) Complete(ctx context.Context, callID string, promptTokens, completionTokens, cachedTokens *int) error {
	tag, err := s.pool.Exec(ctx,
		`UPDATE model_calls SET status='completed',
		 prompt_tokens = COALESCE($2, prompt_tokens),
		 completion_tokens = COALESCE($3, completion_tokens),
		 cached_tokens = COALESCE($4, cached_tokens)
		 WHERE call_id = $1::uuid AND status IN ('authorized','sent')`,
		callID, promptTokens, completionTokens, cachedTokens)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("model call %s not in completable state", callID)
	}
	return nil
}

// MarkDenied 把明确没有发送资格的已登记请求标记为 denied。
func (s *Service) MarkDenied(ctx context.Context, callID string) error {
	tag, err := s.pool.Exec(ctx,
		`UPDATE model_calls SET status='denied' WHERE call_id = $1::uuid AND status = 'authorized'`, callID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("model call %s not in authorized state", callID)
	}
	return nil
}

// MarkUnknownAfterAuthorize 把发送失败、结果无法确认的已登记请求标记为未知。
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
