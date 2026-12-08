package scanflow

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/impself/minisca/internal/store"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrNotClaimable 表示工作项当前不能领取：已被领取且租约未过期、尚未进入 ready，
// 运行已暂停或结束，或者工作项属于旧代次。
var ErrNotClaimable = errors.New("work is not claimable")

// ErrAttemptsExhausted 表示领取时发现租约已过期且尝试次数用尽：本次没有取得领取资格，
// 并已在同一事务内结束运行。
var ErrAttemptsExhausted = errors.New("work attempts exhausted")

// ErrStaleLeaseToken 表示领取资格已失效：租约过期、被重新领取，或者工作项与运行已不在执行。
var ErrStaleLeaseToken = errors.New("stale fencing token")

// ErrEffectConflict 表示同一 effect_id 已经属于另一个工作项，或者已经用不同的内容生效。
var ErrEffectConflict = errors.New("effect already applied for another work or with a different payload")

// ErrRunNotRunning 表示运行已不在执行，或者工作项不属于运行的当前代次。
var ErrRunNotRunning = errors.New("run is not running in this generation")

// claimMatches 匹配领取本身：工作项在执行，代次与 fencing_token 与领取时一致，租约未过期。
// 参数位置固定为 $1 工作项、$2 代次、$3 fencing_token。
const claimMatches = `status = 'running' AND generation = $2 AND fencing_token = $3 AND lease_until > now()`

// currentClaim 在 claimMatches 之上还要求运行仍在执行、工作项属于运行的当前代次，用于没有
// 先锁定运行行的语句。暂停或恢复到新代次之后，旧领取即失效。
const currentClaim = claimMatches + `
	 AND run_id IN (SELECT id FROM review_runs WHERE status = 'running' AND control_state = 'active' AND generation = $2)`

// Service 是 Worker 侧入口：领取、续租、生效与失败处理，每个方法自行管理事务。
type Service struct {
	pool *pgxpool.Pool
}

func New(pool *pgxpool.Pool) *Service {
	return &Service{pool: pool}
}

// Lease 是一次领取取得的执行资格。续租、提交结果和报告失败都要带上它。
type Lease struct {
	Run            Run
	WorkID         string
	WorkKey        string
	Kind           string
	SnapshotDigest string
	Payload        []byte
	FencingToken   int64
	Attempt        int
}

// LockWorkClaim 在模型请求登记前核对当前工作项执行资格（适用于 plan/investigate/verify）。
// 先锁运行再锁工作项；不同工作项可以同时登记。调用方提交事务后才能发送请求。
func LockWorkClaim(ctx context.Context, tx pgx.Tx, lease Lease) error {
	var present int
	err := tx.QueryRow(ctx, `SELECT 1 FROM review_runs
		WHERE id = $1::uuid AND task_id = $2::uuid AND generation = $3
		  AND status = 'running' AND control_state = 'active' FOR SHARE`,
		lease.Run.RunID, lease.Run.ScanID, lease.Run.Generation).Scan(&present)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrStaleLeaseToken
	}
	if err != nil {
		return err
	}
	err = tx.QueryRow(ctx, `WITH claimed AS MATERIALIZED (
		SELECT lease_until FROM work_items
		WHERE id = $1::uuid AND run_id = $2::uuid AND generation = $3
		  AND kind = $4 AND status = 'running' AND fencing_token = $5 FOR UPDATE
	) SELECT 1 FROM claimed WHERE lease_until > clock_timestamp()`,
		lease.WorkID, lease.Run.RunID, lease.Run.Generation, lease.Kind, lease.FencingToken).Scan(&present)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrStaleLeaseToken
	}
	return err
}

// Claim 领取工作项并返回本次领取的资格。已被领取且租约未过期、尚未进入 ready、运行已
// 暂停或结束、工作项属于旧代次时不能领取，返回 ErrNotClaimable。
// 租约已过期且尝试次数用尽时不再领取，而是在同一事务内结束运行，返回 ErrAttemptsExhausted。
// fencing_token 为零表示当前代次从未领取；旧记录重试时不会补写未知的首次领取时间。
func (s *Service) Claim(ctx context.Context, workID string, expectedGen int, ownerID string, leaseTTL time.Duration) (Lease, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Lease{}, fmt.Errorf("begin claim work %s: %w", workID, err)
	}
	defer tx.Rollback(ctx)

	var lease Lease
	var reclaimed bool
	err = tx.QueryRow(ctx,
		`UPDATE work_items w
		 SET status = 'running', owner_id = $3, fencing_token = w.fencing_token + 1,
		     attempt = w.attempt + 1, lease_until = now() + $4::bigint * interval '1 microsecond',
		     started_at = CASE WHEN w.fencing_token = 0 THEN clock_timestamp() ELSE w.started_at END,
		     updated_at = clock_timestamp()
		 FROM review_runs r
		 WHERE w.id = $1::uuid AND w.run_id = r.id
		   AND r.control_state = 'active' AND r.status = 'running'
		   AND w.generation = r.generation AND w.generation = $2
		   AND w.attempt < w.max_attempts
		   AND (w.status = 'ready' OR (w.status = 'running' AND w.lease_until < now()))
		 RETURNING w.scan_id::text, w.run_id::text, w.work_key, w.kind, r.snapshot_digest,
		           w.payload, w.fencing_token, w.attempt, old.status = 'running'`,
		workID, expectedGen, ownerID, leaseTTL.Microseconds(),
	).Scan(&lease.Run.ScanID, &lease.Run.RunID, &lease.WorkKey, &lease.Kind, &lease.SnapshotDigest,
		&lease.Payload, &lease.FencingToken, &lease.Attempt, &reclaimed)
	if err == nil {
		if reclaimed {
			if err := recordWorkCounter(ctx, tx, "lease_reclaims", lease.Kind); err != nil {
				return Lease{}, err
			}
		}
		lease.Run.Generation = expectedGen
		lease.WorkID = workID
		return lease, tx.Commit(ctx)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return Lease{}, fmt.Errorf("claim work %s: %w", workID, err)
	}

	// 没有领取到。租约过期且尝试次数用尽的工作项不能再领取，由这里结束运行。
	if err := s.endRunForExhaustedWork(ctx, tx, workID, expectedGen); err != nil {
		return Lease{}, err
	}
	return Lease{}, ErrAttemptsExhausted
}

// endRunForExhaustedWork 在租约过期且尝试次数用尽、无法再领取时，于调用方的领取事务内
// 结束运行。工作项不属于这种状态时返回 ErrNotClaimable。
// 与 Fail 相同的加锁顺序：先锁运行行，再锁工作项并重新核对。等待运行行期间，
// 运行可能已被另一个最终失败结束。
func (s *Service) endRunForExhaustedWork(ctx context.Context, tx pgx.Tx, workID string, expectedGen int) error {
	var run Run
	err := tx.QueryRow(ctx,
		`SELECT w.scan_id::text, w.run_id::text FROM work_items w
		 JOIN review_runs r ON w.run_id = r.id
		 WHERE w.id = $1::uuid
		   AND r.control_state = 'active' AND r.status = 'running'
		   AND w.generation = r.generation AND w.generation = $2
		   AND w.status = 'running' AND w.lease_until < now() AND w.attempt >= w.max_attempts`,
		workID, expectedGen).Scan(&run.ScanID, &run.RunID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotClaimable
	}
	if err != nil {
		return fmt.Errorf("inspect exhausted work %s: %w", workID, err)
	}
	run.Generation = expectedGen
	if err := lockRun(ctx, tx, run); err != nil {
		if errors.Is(err, ErrRunNotRunning) {
			return ErrNotClaimable
		}
		return err
	}
	var workKey string
	var attempt int
	err = tx.QueryRow(ctx,
		`SELECT work_key, attempt FROM work_items
		 WHERE id = $1::uuid AND status = 'running' AND lease_until < now() AND attempt >= max_attempts
		 FOR UPDATE`, workID).Scan(&workKey, &attempt)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotClaimable
	}
	if err != nil {
		return fmt.Errorf("lock exhausted work %s: %w", workID, err)
	}
	reason := fmt.Sprintf("%s: lease expired without a result after %d attempts", workKey, attempt)
	if err := failRun(ctx, tx, run, workID, workKey, reason, []byte(`{}`)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Renew 延长领取的租约。返回 ErrStaleLeaseToken 表示资格已失效，调用方必须立即停止执行。
func (s *Service) Renew(ctx context.Context, lease Lease, leaseTTL time.Duration) error {
	tag, err := s.pool.Exec(ctx,
		`UPDATE work_items SET lease_until = now() + $4::bigint * interval '1 microsecond'
		 WHERE id = $1::uuid AND `+currentClaim,
		lease.WorkID, lease.Run.Generation, lease.FencingToken, leaseTTL.Microseconds())
	if err != nil {
		return fmt.Errorf("renew work %s: %w", lease.WorkID, err)
	}
	if tag.RowsAffected() == 0 {
		return ErrStaleLeaseToken
	}
	return nil
}

// CommitEffect 保存一次领取的成功结果：写入生效记录、把工作项置为 succeeded，并在同一
// 事务内调用 next 展开后续工作。返回保存的结果，以及它是否来自已有的生效记录。
//
// 加锁顺序与最终失败一致：先锁运行行，再锁工作项。运行行只加 FOR KEY SHARE，不同工作项的
// 正常提交可以同时持有；最终失败用的是 FOR UPDATE，必须等已经开始的提交完成，而它在取得
// 运行行之前还没有持有任何工作项，所以两者只会分出先后，不会互相等待。这一步只按运行
// 编号加锁，不检查运行状态或代次：运行结束后到达的重放请求同样要先锁到这里。
//
// 锁定工作项之后才查询 effect_id：同一个结果的两个请求同时到达时，后到的请求会等先到的
// 提交，然后读到它的生效记录，不会把工作项已不是 running 误判为领取失效。生效记录按
// effect_id 幂等，摘要由 result 的原始字节计算，重发须使用相同的字节。记录属于本工作项
// 且摘要一致时返回已保存的结果（replayed 为 true）且不调用 next，否则返回 ErrEffectConflict。
// 只有首次写入才校验运行状态、代次与租约。
func (s *Service) CommitEffect(ctx context.Context, lease Lease, effectID string, result []byte, next func(ctx context.Context, tx pgx.Tx) error) (saved []byte, replayed bool, err error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, false, fmt.Errorf("begin commit effect %s: %w", effectID, err)
	}
	defer tx.Rollback(ctx)

	if _, err := tx.Exec(ctx, `SELECT 1 FROM review_runs WHERE id = $1::uuid FOR KEY SHARE`, lease.Run.RunID); err != nil {
		return nil, false, fmt.Errorf("lock run %s: %w", lease.Run.RunID, err)
	}

	var kind string
	var claimedAt time.Time
	err = tx.QueryRow(ctx, `SELECT kind, updated_at FROM work_items WHERE id = $1::uuid FOR UPDATE`,
		lease.WorkID).Scan(&kind, &claimedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, fmt.Errorf("work %s not found", lease.WorkID)
	}
	if err != nil {
		return nil, false, fmt.Errorf("lock work %s: %w", lease.WorkID, err)
	}

	sum := sha256.Sum256(result)
	digest := hex.EncodeToString(sum[:])

	var ownerID, storedDigest string
	var response []byte
	err = tx.QueryRow(ctx,
		`SELECT work_id::text, payload_digest, response FROM work_effects WHERE effect_id = $1`, effectID,
	).Scan(&ownerID, &storedDigest, &response)
	if err == nil {
		if ownerID != lease.WorkID || storedDigest != digest {
			if err := recordWorkCounter(ctx, tx, "effect_conflicts", kind); err != nil {
				return nil, false, err
			}
			if err := tx.Commit(ctx); err != nil {
				return nil, false, err
			}
			return nil, false, ErrEffectConflict
		}
		return response, true, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, false, fmt.Errorf("read effect %s: %w", effectID, err)
	}

	tag, err := tx.Exec(ctx, `SELECT 1 FROM work_items WHERE id = $1::uuid AND `+currentClaim,
		lease.WorkID, lease.Run.Generation, lease.FencingToken)
	if err != nil {
		return nil, false, fmt.Errorf("check claimed work %s: %w", lease.WorkID, err)
	}
	if tag.RowsAffected() == 0 {
		return nil, false, ErrStaleLeaseToken
	}

	if _, err := tx.Exec(ctx,
		`INSERT INTO work_effects (effect_id, work_id, run_id, fencing_token, payload_digest, response)
		 VALUES ($1, $2::uuid, $3::uuid, $4, $5, $6::jsonb)`,
		effectID, lease.WorkID, lease.Run.RunID, lease.FencingToken, digest, result); err != nil {
		return nil, false, fmt.Errorf("record effect %s: %w", effectID, err)
	}
	if _, err := tx.Exec(ctx,
		`UPDATE work_items SET status = 'succeeded', result = $2::jsonb, updated_at = now(), finished_at = clock_timestamp()
		 WHERE id = $1::uuid`,
		lease.WorkID, result); err != nil {
		return nil, false, fmt.Errorf("succeed work %s: %w", lease.WorkID, err)
	}
	if next != nil {
		if err := next(ctx, tx); err != nil {
			return nil, false, err
		}
	}
	if kind == "finalize" {
		if err := notifyWork(ctx, tx, lease.Run.RunID); err != nil {
			return nil, false, err
		}
	}
	if err := commitWorkDuration(ctx, tx, kind, "succeeded", claimedAt); err != nil {
		return nil, false, err
	}
	return result, false, nil
}

// Fail 记录一次执行失败。尝试次数未用尽时，工作项回到 ready 并写入新的派发事件，
// 何时重试由派发方决定；尝试次数用尽时在同一个事务内结束运行，report 作为运行失败时
// 保存的报告。
//
// 先锁定运行行，再锁定工作项并核对领取，与另一个最终失败按运行行串行执行。运行已不在
// 执行或工作项属于旧代次时返回 ErrRunNotRunning；领取本身失效时返回 ErrStaleLeaseToken。
func (s *Service) Fail(ctx context.Context, lease Lease, cause string, report []byte) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin fail work %s: %w", lease.WorkID, err)
	}
	defer tx.Rollback(ctx)

	if err := lockRun(ctx, tx, lease.Run); err != nil {
		return err
	}

	var attempt, maxAttempts int
	var kind string
	var claimedAt time.Time
	err = tx.QueryRow(ctx,
		`SELECT attempt, max_attempts, kind, updated_at FROM work_items WHERE id = $1::uuid AND `+claimMatches+` FOR UPDATE`,
		lease.WorkID, lease.Run.Generation, lease.FencingToken).Scan(&attempt, &maxAttempts, &kind, &claimedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrStaleLeaseToken
	}
	if err != nil {
		return fmt.Errorf("lock claimed work %s: %w", lease.WorkID, err)
	}

	if attempt >= maxAttempts {
		reason := fmt.Sprintf("%s failed after %d attempts: %s", lease.WorkKey, attempt, cause)
		if err := failRun(ctx, tx, lease.Run, lease.WorkID, lease.WorkKey, reason, report); err != nil {
			return err
		}
	} else if err := retryWork(ctx, tx, lease, cause); err != nil {
		return err
	}
	return commitWorkDuration(ctx, tx, kind, "failed", claimedAt)
}

func retryWork(ctx context.Context, tx pgx.Tx, lease Lease, cause string) error {
	failure, err := json.Marshal(workFailure{Failure: cause})
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx,
		`UPDATE work_items SET status = 'ready', result = $2::jsonb, updated_at = now() WHERE id = $1::uuid`,
		lease.WorkID, failure); err != nil {
		return fmt.Errorf("retry work %s: %w", lease.WorkID, err)
	}
	return enqueue(ctx, tx, lease.Run, lease.WorkID)
}

// workFailure 是工作项失败时保存在 result 中的内容。
type workFailure struct {
	Failure string `json:"failure"`
}

// finalizeSkipped 是汇总项因必要上游失败被跳过时保存在 result 中的内容。
type finalizeSkipped struct {
	SkippedFor string `json:"skipped_for"`
	Failure    string `json:"failure"`
}

// lockRun 锁定运行行并确认它仍在当前代次执行；运行已不在执行或工作项属于旧代次时返回
// ErrRunNotRunning。最终失败的两个入口都先调用它，再锁定工作项：两个最终失败按运行行
// 串行执行，后到的一个在锁定运行行时就会发现运行已结束。
//
// CommitEffect 对同一行加的是 FOR KEY SHARE，与这里的 FOR UPDATE 互斥，所以提交与最终失败
// 在运行行上分出先后。
func lockRun(ctx context.Context, tx pgx.Tx, run Run) error {
	tag, err := tx.Exec(ctx,
		`SELECT 1 FROM review_runs WHERE id = $1::uuid AND generation = $2 AND status = 'running' FOR UPDATE`,
		run.RunID, run.Generation)
	if err != nil {
		return fmt.Errorf("lock run %s: %w", run.RunID, err)
	}
	if tag.RowsAffected() == 0 {
		return ErrRunNotRunning
	}
	return nil
}

// failRun 在调用方的事务内结束因工作项最终失败而无法继续的运行。汇总项被跳过后不能再
// 由它写入运行终态，所以由判定最终失败的代码在这里结束运行：
//   - 失败的工作项转为 failed 并保存原因；
//   - 汇总项转为 skipped 并记录哪一项失败，不创建汇总的派发事件；
//   - 同代其余未完成的工作项转为 cancelled，已完成的工作项及其结果保留；
//   - 运行转为 failed，写入 failure 与 finished_at，以及唯一一条 run.finished。
//
// 只处理当前代次且仍在执行的运行，control_state 保持原值。调用方须已用 lockRun 锁定
// 运行行，并已锁定、核对该工作项。
func failRun(ctx context.Context, tx pgx.Tx, run Run, workID, workKey, reason string, report []byte) error {
	failure, err := json.Marshal(workFailure{Failure: reason})
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx,
		`UPDATE work_items SET status = 'failed', result = $2::jsonb, updated_at = now(), finished_at = clock_timestamp()
		 WHERE id = $1::uuid`,
		workID, failure); err != nil {
		return fmt.Errorf("fail work %s of run %s: %w", workID, run.RunID, err)
	}

	skipped, err := json.Marshal(finalizeSkipped{SkippedFor: workKey, Failure: reason})
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx,
		`UPDATE work_items SET status = 'skipped', result = $3::jsonb, updated_at = now(), finished_at = clock_timestamp()
		 WHERE run_id = $1::uuid AND generation = $2 AND work_key = $4
		   AND status IN ('waiting_deps', 'ready', 'running', 'retry_wait')`,
		run.RunID, run.Generation, skipped, finalizeKey); err != nil {
		return fmt.Errorf("skip finalize of run %s: %w", run.RunID, err)
	}

	if _, err := tx.Exec(ctx,
		`UPDATE work_items SET status = 'cancelled', updated_at = now(), finished_at = clock_timestamp()
		 WHERE run_id = $1::uuid AND generation = $2
		   AND status IN ('waiting_deps', 'ready', 'running', 'retry_wait')`,
		run.RunID, run.Generation); err != nil {
		return fmt.Errorf("cancel unfinished works of run %s: %w", run.RunID, err)
	}

	if _, err := store.FinishRunReportTx(ctx, tx, run.RunID, "failed", report, &reason); err != nil {
		return err
	}
	return notifyWork(ctx, tx, run.RunID)
}
