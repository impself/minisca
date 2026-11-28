// Package modelgate 统一模型调用登记：请求幂等映射与用量结算。
// 不做预算限制；全部调用（含重试）如实记账，供用量统计使用。
package modelgate

import (
	"context"
	"errors"
	"fmt"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrDuplicateRequest = errors.New("duplicate model request")
	ErrBudgetExhausted  = errors.New("run model budget exhausted")
)

// minOutputTokens 是仍愿意发送的最小输出额度：剩余预算连它都放不下时
// 直接判预算耗尽，避免发出注定截断、还会引发纠偏重发的请求。
const minOutputTokens = 64

// purposes 是允许的请求目的，与 Python LLMClient 白名单一致。
var purposes = map[string]bool{
	"plan":        true,
	"investigate": true,
	"verify":      true,
	"summarize":   true,
	"format":      true,
}

// Service 在指定连接池上执行登记；maxCalls/maxTokens 为正时约束单次运行总预算。
type Service struct {
	pool      *pgxpool.Pool
	maxCalls  int
	maxTokens int
}

func New(pool *pgxpool.Pool) *Service { return &Service{pool: pool} }

// NewWithBudget 创建带运行级总调用次数或总 Token 预算守卫的准入服务。
func NewWithBudget(pool *pgxpool.Pool, maxCalls, maxTokens int) *Service {
	return &Service{pool: pool, maxCalls: maxCalls, maxTokens: maxTokens}
}

// Decision 是一次登记的结果。AllowedOutputTokens 是按剩余预算允许的
// 本次输出上限（无 Token 预算时为 0，表示不设限），调用方据此设置
// 供应商请求的 max_tokens，保证单次调用不会击穿运行总预算。
type Decision struct {
	CallID              string
	AllowedOutputTokens int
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

// Authorize 登记一次模型请求并返回唯一 call_id。inputTokens 是本次请求
// 输入材料（指令 + 材料）的估算用量：发送前先按输入预留 + 允许输出登记
// reserved_tokens，完成结算后由真实用量取代，结果未知的调用保留预留，
// 防止在途请求按零用量绕过 --max-tokens。runID 为空表示诊断模式等无
// 运行绑定的请求（run_id 落 NULL）。modelName/modelProfileID 是本次发送
// 实际使用的模型与配置编号，随调用落库供用量按实际归属汇总。同一
// (scan, request_id) 幂等返回原 call_id；唯一索引兜底并发插入。
func (s *Service) Authorize(ctx context.Context, scanID, runID, requestID, purpose string, inputTokens int, modelName, modelProfileID string) (Decision, error) {
	return s.authorize(ctx, s.pool, scanID, runID, requestID, purpose, inputTokens, modelName, modelProfileID)
}

// AuthorizeTx 将调用登记放在已经锁定执行资格的事务内。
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
	allowedOutput := 0
	reserved := inputTokens
	if runID != "" && (s.maxCalls > 0 || s.maxTokens > 0) {
		var usedCalls, usedTokens int
		// usedTokens = 已确认用量 + 未确认调用的预留。回复完成但供应商未
		// 返回 usage（Complete(nil,nil)）的调用同样按预留继续占用，只有
		// 用量落库才释放。
		if err := db.QueryRow(ctx,
			`SELECT count(*) FILTER (WHERE status IN ('authorized','sent','completed','unknown')),
			        COALESCE(SUM(CASE
			          WHEN status IN ('authorized','sent','unknown') THEN reserved_tokens
			          WHEN status = 'completed' AND (prompt_tokens IS NULL OR completion_tokens IS NULL)
			            THEN reserved_tokens
			          ELSE COALESCE(prompt_tokens,0) + COALESCE(completion_tokens,0)
			        END), 0)
			 FROM model_calls WHERE run_id = $1::uuid`, runID,
		).Scan(&usedCalls, &usedTokens); err != nil {
			return Decision{}, err
		}
		if budgetExceeded(usedCalls, usedTokens, s.maxCalls, s.maxTokens) {
			return Decision{}, fmt.Errorf("%w: calls=%d/%d tokens=%d/%d",
				ErrBudgetExhausted, usedCalls, s.maxCalls, usedTokens, s.maxTokens)
		}
		if s.maxTokens > 0 {
			allowedOutput = s.maxTokens - usedTokens - inputTokens
			if allowedOutput < minOutputTokens {
				return Decision{}, fmt.Errorf("%w: tokens=%d/%d leaves output=%d below floor %d",
					ErrBudgetExhausted, usedTokens, s.maxTokens, allowedOutput, minOutputTokens)
			}
			reserved = inputTokens + allowedOutput
		}
	}
	var callID string
	if err := db.QueryRow(ctx,
		`INSERT INTO model_calls (scan_id, run_id, request_id, purpose, status, reserved_tokens, model_name, model_profile_id)
		 VALUES ($1::uuid, NULLIF($2, '')::uuid, $3, $4, 'authorized', $5, $6, NULLIF($7, '')::uuid) RETURNING call_id::text`,
		scanID, runID, requestID, purpose, reserved, modelName, modelProfileID).Scan(&callID); err != nil {
		// 并发同编号由唯一索引兜底：插入冲突即回查已有记录，映射同一编号。
		var prevID string
		if qerr := db.QueryRow(ctx,
			`SELECT call_id::text FROM model_calls
			 WHERE scan_id = $1::uuid AND request_id = $2`, scanID, requestID,
		).Scan(&prevID); qerr == nil {
			return Decision{CallID: prevID}, fmt.Errorf("%w: %s", ErrDuplicateRequest, prevID)
		}
		return Decision{}, err
	}
	return Decision{CallID: callID, AllowedOutputTokens: allowedOutput}, nil
}

// Complete 结算一次已发送请求的用量；usage 为 nil 表示未知——调用标记
// 完成，但预留额度继续占用，直至用量确认（或永远未知）。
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

// MarkDenied 把明确没有发送资格的已登记请求标记为 denied（未配置模型
// 或诊断模式；编号保留，与"已发送但结果未知"区分）。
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

// MarkUnknownAfterAuthorize 把发送失败、结果无法确认的已登记请求标记为
// 未知（编号保留，V1 不自动重发）。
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

func budgetExceeded(usedCalls, usedTokens, maxCalls, maxTokens int) bool {
	if maxCalls > 0 && usedCalls >= maxCalls {
		return true
	}
	if maxTokens > 0 && usedTokens >= maxTokens {
		return true
	}
	return false
}
