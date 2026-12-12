package app

import (
	"cmp"
	"context"
	jsonv1 "encoding/json"
	"encoding/json/v2"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"time"

	"github.com/impself/minisca/internal/modelgate"
	"github.com/impself/minisca/internal/scanflow"
	"github.com/impself/minisca/internal/store"
	"github.com/impself/minisca/internal/tools"
	"github.com/impself/minisca/internal/workerhost"
	"github.com/jackc/pgx/v5"
)

// ExecuteScanFlowWork 是常驻 Worker 的统一执行入口：
// 诊断探针与区间复核走既有 executeSourceCheck；完整审查运行按
// plan → investigate → verify → finalize 四阶段并行执行并汇总报告。
func (s *Service) ExecuteScanFlowWork(ctx context.Context, lease scanflow.Lease, config workerhost.Config) (scanflow.Execution, error) {
	run, err := s.Store.GetRun(ctx, lease.Run.ScanID, lease.Run.RunID)
	if err != nil {
		return scanflow.Execution{}, err
	}
	if run.Model == probeModel || run.Model == sourceReviewModel {
		return s.executeSourceCheck(ctx, lease, config, run)
	}
	if s.ForceGatewayLLM && s.LLM == nil {
		return scanflow.Execution{Failure: errors.New("worker is running in isolated no-llm mode and rejects model review runs")}, nil
	}

	details, err := s.TaskDetails(ctx, lease.Run.ScanID)
	if err != nil {
		return scanflow.Execution{}, err
	}
	if details.Task.SourceDigest == nil || *details.Task.SourceDigest != lease.SnapshotDigest {
		return scanflow.Execution{Failure: errors.New("snapshot digest mismatch")}, nil
	}
	if len(details.Task.AnalyzePaths) > 0 && (lease.Kind == "investigate" || lease.Kind == "verify") {
		var input struct {
			ExpandedPaths []string `json:"expanded_paths"`
		}
		if err := json.Unmarshal(lease.Payload, &input); err != nil {
			return scanflow.Execution{Failure: fmt.Errorf("decode work scope: %w", err)}, nil
		}
		details.Task.AnalyzePaths = slices.Concat(details.Task.AnalyzePaths, input.ExpandedPaths)
	}
	effScope := tools.Scope{
		Focus:    run.Focus,
		Analyze:  details.Task.AnalyzePaths,
		DenyRead: details.Task.DenyReadPaths,
	}

	switch lease.Kind {
	case "plan":
		return s.executeScanFlowPlan(ctx, lease, details, run, effScope, config)
	case "investigate":
		return s.executeScanFlowInvestigate(ctx, lease, details, run, effScope, config)
	case "verify":
		return s.executeScanFlowVerify(ctx, lease, details, run, effScope, config)
	case "finalize":
		return s.finalizeScanFlowReview(ctx, lease, details, run, effScope, config)
	default:
		return scanflow.Execution{Failure: fmt.Errorf("unknown scanflow stage %s", lease.Kind)}, nil
	}
}

type scanFlowLocation struct {
	Path  string `json:"path"`
	Start int    `json:"start"`
	End   int    `json:"end"`
}

// scanFlowVerifyPayload 是 investigate 传给 verify 的物理盲复核载荷：
// 严禁包含 Worker 的 title/description/poc/impact/trace/verdict，仅允许正则校验后的中立 check_focus（如 CWE-798）。
type scanFlowVerifyPayload struct {
	InvestigateKey   string               `json:"investigate_key"`
	CandidateIndex   int                  `json:"candidate_index"`
	TargetLocation   scanFlowLocation     `json:"target_location"`
	RelatedLocations []scanFlowLocation   `json:"related_locations,omitempty"`
	CheckFocus       string               `json:"check_focus,omitempty"`
	ExpandedPaths    []string             `json:"expanded_paths,omitempty"`
	PriorFinding     *gitHubFindingReview `json:"prior_finding,omitzero"`
}

type scanFlowBatchVerifyItem struct {
	CandidateID      string             `json:"candidate_id"`
	InvestigateKey   string             `json:"investigate_key"`
	CandidateIndex   int                `json:"candidate_index"`
	TargetLocation   scanFlowLocation   `json:"target_location"`
	RelatedLocations []scanFlowLocation `json:"related_locations,omitempty"`
	CheckFocus       string             `json:"check_focus,omitempty"`
}

type scanFlowBatchVerifyPayload struct {
	Batch         bool                      `json:"batch"`
	FilePath      string                    `json:"file_path"`
	Items         []scanFlowBatchVerifyItem `json:"items"`
	ExpandedPaths []string                  `json:"expanded_paths,omitempty"`
}

type scanFlowSpawnedSubtask struct {
	Title        string         `json:"title"`
	OpenQuestion string         `json:"open_question"`
	TargetPaths  []string       `json:"target_paths,omitempty"`
	Scope        map[string]any `json:"scope,omitempty"`
	ParentWorkID string         `json:"parent_work_id,omitempty"`
	Depth        int            `json:"depth"`
	BasisRefs    []reportRef    `json:"basis_refs,omitempty"`
}

type scanFlowVerifierVerdict struct {
	Decision string      `json:"decision"`
	Reason   string      `json:"reason"`
	Refs     []reportRef `json:"refs"`
}

type scanFlowVerifyResult struct {
	Batch          bool                     `json:"batch,omitempty"`
	InvestigateKey string                   `json:"investigate_key,omitempty"`
	CandidateIndex int                      `json:"candidate_index,omitempty"`
	WorkKey        string                   `json:"work_key"`
	Verdict        *scanFlowVerifierVerdict `json:"verdict,omitempty"`
	Items          []scanFlowVerifyResult   `json:"items,omitempty"`
	StopReason     string                   `json:"stop_reason"`
	PriorFinding   *gitHubFindingReview     `json:"prior_finding,omitzero"`
}

var scanFlowCWERegex = regexp.MustCompile(`(?i)\bCWE-(\d{1,5})\b`)

func extractNeutralCheckFocus(cwe, title string) string {
	for _, raw := range []string{cwe, title} {
		if m := scanFlowCWERegex.FindStringSubmatch(raw); len(m) == 2 {
			return "CWE-" + m[1]
		}
	}
	return ""
}

type workStageGateway struct {
	service *Service
	lease   scanflow.Lease
	gate    *modelgate.Service
	subKey  string
}

func (g *workStageGateway) requestPrefix(originalWorkID string) string {
	prefix := store.ScanFlowWorkRequestPrefix + originalWorkID + "/"
	if g.subKey != "" {
		return prefix + "sub/" + g.subKey + "/"
	}
	return prefix
}

func (g *workStageGateway) authorize(ctx context.Context, scanID, runID, reqID, purpose string, inputTokens int, modelName, profileID string) (modelgate.Decision, error) {
	tx, err := g.service.Store.Pool().Begin(ctx)
	if err != nil {
		return modelgate.Decision{}, err
	}
	defer tx.Rollback(ctx)
	if err := scanflow.LockWorkClaim(ctx, tx, g.lease); err != nil {
		return modelgate.Decision{}, err
	}
	originalWorkID, err := store.OriginalWorkID(ctx, tx, runID, g.lease.WorkKey)
	if err != nil {
		return modelgate.Decision{}, err
	}
	requestPrefix := g.requestPrefix(originalWorkID)
	// 阶段重试会产生新的通信编号，仍需核对同一工作项（或子作用域）尚未确认结果的调用。
	var pendingCallID string
	err = tx.QueryRow(ctx, `SELECT call_id::text FROM model_calls
		WHERE run_id = $1::uuid AND starts_with(request_id, $2)
		  AND status IN ('authorized', 'sent', 'unknown')
		ORDER BY created_at, call_id LIMIT 1`, runID, requestPrefix).Scan(&pendingCallID)
	if err == nil {
		return modelgate.Decision{CallID: pendingCallID}, fmt.Errorf("模型调用 %s 结果未确认，禁止重发", pendingCallID)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return modelgate.Decision{}, fmt.Errorf("query unsettled model call: %w", err)
	}
	decision, err := g.gate.AuthorizeTx(ctx, tx, scanID, runID, requestPrefix+reqID, purpose, inputTokens, modelName, profileID)
	if err != nil {
		return decision, err
	}
	return decision, tx.Commit(ctx)
}

func (s *Service) runStagePython(
	ctx context.Context,
	lease scanflow.Lease,
	details TaskDetails,
	run store.Run,
	effScope tools.Scope,
	baseCfg workerhost.Config,
	mode string,
	stagePayload jsonv1.RawMessage,
) (map[string]jsonv1.RawMessage, error) {
	return s.runStagePythonSub(ctx, lease, details, run, effScope, baseCfg, mode, "", stagePayload)
}

func (s *Service) runStagePythonSub(
	ctx context.Context,
	lease scanflow.Lease,
	details TaskDetails,
	run store.Run,
	effScope tools.Scope,
	baseCfg workerhost.Config,
	mode string,
	subKey string,
	stagePayload jsonv1.RawMessage,
) (map[string]jsonv1.RawMessage, error) {
	// 各工作项独立打开只读工具且不写共享覆盖率文件，避免多 Worker 并发写竞争；
	// 进程级只读解析结果通过 s.toolsCache() 自动共享复用。
	source, err := s.openSourceTools(details, effScope, "")
	if err != nil {
		return nil, err
	}
	defer source.Close()

	cfg := baseCfg
	cfg.RequestTimeout = 0 // 真实模型多轮阶段由 ctx/租约控制，不设短超时。
	cfg.StagePayload = stagePayload
	if mode != "stage_verify" {
		cfg.PriorFindings = run.PriorFindings
	}
	if run.BusinessContext != nil {
		cfg.BusinessContext, err = json.Marshal(run.BusinessContext)
		if err != nil {
			return nil, err
		}
	}

	executorID := newExecutorID()
	gw := &workStageGateway{service: s, lease: lease, gate: modelgate.New(s.Store.Pool()), subKey: subKey}
	evidenceWorkKey := lease.WorkKey
	if mode == "stage_arbitrate" && len(stagePayload) > 0 {
		var meta struct {
			WorkID string `json:"work_id"`
		}
		if json.Unmarshal(stagePayload, &meta) == nil && meta.WorkID != "" {
			evidenceWorkKey = meta.WorkID
		}
	}
	workKeyJSON, _ := json.Marshal(evidenceWorkKey)
	verifierRoleJSON, _ := json.Marshal("verifier")
	arbiterRoleJSON, _ := json.Marshal("arbiter")

	host, err := workerhost.Start(ctx, cfg, executorID, lease.Run.ScanID, lease.SnapshotDigest, mode, run.ComposedGoal, lease.Run.RunID,
		func(msg map[string]jsonv1.RawMessage) map[string]any {
			switch rawString(msg, "type") {
			case "tool.request":
				msg["work_id"] = workKeyJSON
				if mode == "stage_verify" {
					msg["role"] = verifierRoleJSON
				} else if mode == "stage_arbitrate" {
					msg["role"] = arbiterRoleJSON
				}
				return s.handleToolRequest(ctx, source, lease.SnapshotDigest, lease.Run.RunID, nil, msg)
			case "model.request":
				return s.handleModelRequest(ctx, gw.gate, lease.Run.ScanID, lease.Run.RunID, executorID, msg, gw.authorize)
			case "round.report":
				msg["work_id"] = workKeyJSON
				return s.handleRoundReport(ctx, lease.Run.ScanID, lease.Run.RunID, msg)
			default:
				return failResult("unsupported stage request " + rawString(msg, "type"))
			}
		})
	if err != nil {
		return nil, err
	}
	defer host.Close()

	for {
		select {
		case ev := <-host.Events:
			if rawString(ev, "type") != "stage.result" {
				continue
			}
			_ = host.Close()
			if string(ev["ok"]) != "true" {
				return nil, errors.New(cmp.Or(rawString(ev, "error"), "stage execution failed"))
			}
			return ev, nil
		case err := <-host.Done():
			// 退出前再排空一次 Events，避免 stage.result 与进程退出竞态。
			select {
			case ev := <-host.Events:
				if rawString(ev, "type") == "stage.result" {
					if string(ev["ok"]) != "true" {
						return nil, errors.New(cmp.Or(rawString(ev, "error"), "stage execution failed"))
					}
					return ev, nil
				}
			default:
			}
			if err != nil {
				return nil, fmt.Errorf("stage python exited: %w; stderr: %q", err, host.Stderr())
			}
			return nil, fmt.Errorf("stage python exited without stage.result; stderr: %q", host.Stderr())
		case <-ctx.Done():
			_ = host.Kill()
			return nil, ctx.Err()
		}
	}
}

// StartScanFlowReview 在同一事务内创建运行与初始 plan 工作项，由本地 PG Worker 池或 Redis/Worker 队列异步并行执行。
func (s *Service) StartScanFlowReview(ctx context.Context, input store.ReviewRunInput) (string, error) {
	tx, err := s.Store.Pool().Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	runID, err := store.StartReviewTx(ctx, tx, input)
	if err != nil {
		return "", err
	}
	if err := scanflow.EnqueuePlan(ctx, tx, scanflow.Run{
		ScanID:     input.TaskID,
		RunID:      runID,
		Generation: 1,
	}, []byte(`{}`)); err != nil {
		return "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	return runID, nil
}

// StartScanFlowDispatcher 在 serve 启用外部 Worker（Redis/Asynq）模式时负责即时排空 Outbox 到 Redis，
// 使网页提交的新运行与恢复代次无需等待 Worker 5 秒补偿周期。
func StartScanFlowDispatcher(ctx context.Context, d *scanflow.Dispatcher) {
	go func() {
		_ = d.Run(ctx, 250*time.Millisecond)
	}()
}
