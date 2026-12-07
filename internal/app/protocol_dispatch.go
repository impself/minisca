package app

import (
	"context"
	cryptorand "crypto/rand"
	"encoding/hex"
	jsonv1 "encoding/json"
	"sync/atomic"

	"github.com/impself/minisca/internal/modelgate"
	"github.com/impself/minisca/internal/store"
	"github.com/impself/minisca/internal/tools"
)

type runSourceState struct {
	coverage *tools.Coverage
	surface  *tools.AttackSurfaceResult
}

// 任务级 coverage.json 跨运行累积，本次报告只用工作进程确认的读取区间。
func (s *Service) protocolHandler(ctx context.Context, svc *tools.Service, snapshotDigest string, effScope tools.Scope, gate *modelgate.Service, scanID, runID, executorID string, resumeReport []byte, settled *atomic.Bool) func(map[string]jsonv1.RawMessage) map[string]any {
	var sourceState *runSourceState
	if svc != nil {
		sourceState = &runSourceState{coverage: svc.FreshCoverage()}
		restoreCoverageFromReport(sourceState.coverage, resumeReport)
	}
	return func(msg map[string]jsonv1.RawMessage) map[string]any {
		switch rawString(msg, "type") {
		case "model.request":
			return s.handleModelRequest(ctx, gate, scanID, runID, executorID, msg, gate.Authorize)
		case "checkpoint.save":
			return s.handleCheckpoint(ctx, scanID, runID, msg)
		case "round.report":
			return s.handleRoundReport(ctx, scanID, runID, msg)
		case "report.submit", "run.finish":
			return s.handleRunFinish(ctx, scanID, runID, effScope, sourceState, settled, msg)
		default:
			live := s.liveRun(scanID, runID, executorID)
			if runID != "" {
				live.startTool(liveToolOf(msg))
			}
			result := s.handleToolRequest(ctx, svc, snapshotDigest, runID, sourceState, msg)
			if runID != "" {
				live.finishTool()
			}
			return result
		}
	}
}

// liveToolOf 取出工具请求里用于实时展示的字段。参数来自模型输出，定位
// 文本按显示宽度截断，避免瞬时状态被超长字符串撑开。
func liveToolOf(msg map[string]jsonv1.RawMessage) LiveTool {
	var p struct {
		Path   string `json:"path"`
		Start  int    `json:"start"`
		End    int    `json:"end"`
		Needle string `json:"needle"`
		Prefix string `json:"prefix"`
		Symbol string `json:"symbol"`
	}
	_ = jsonv1.Unmarshal(msg["params"], &p)
	return LiveTool{
		Tool: rawString(msg, "tool"), Path: clipRunes(p.Path, 160), Start: p.Start, End: p.End,
		Needle: clipRunes(p.Needle, 80), Prefix: clipRunes(p.Prefix, 160), Symbol: clipRunes(p.Symbol, 80),
	}
}

// handleCheckpoint 保存 Python 提交的版本化检查点：记录当前
// 绑定的运行编号，供中断查询与后续恢复核对身份。
func (s *Service) handleCheckpoint(ctx context.Context, scanID, runID string, msg map[string]jsonv1.RawMessage) map[string]any {
	var params struct {
		Version string            `json:"version"`
		State   jsonv1.RawMessage `json:"state"`
	}
	if err := jsonv1.Unmarshal(msg["params"], &params); err != nil || params.Version == "" {
		return failResult("bad checkpoint params")
	}
	checkpointID, err := s.Store.SaveCheckpoint(ctx, store.Checkpoint{
		ScanID: scanID, RunID: runID, Version: params.Version, State: params.State,
	})
	if err != nil {
		return failResult(err.Error())
	}
	return map[string]any{"type": "checkpoint.saved", "checkpoint_id": checkpointID}
}

// handleRoundReport 把 Python 每轮调查的摘要落为 run.round 事件（过程
// 可见增强）：内容来自模型真实回复的解析，仅供展示与核对，不影响执行。
func (s *Service) handleRoundReport(ctx context.Context, scanID, runID string, msg map[string]jsonv1.RawMessage) map[string]any {
	if runID == "" {
		return failResult("no run bound for round.report")
	}
	var round int
	if err := jsonv1.Unmarshal(msg["round"], &round); err != nil || round < 1 || round > 99 {
		return failResult("bad round number")
	}
	if rawString(msg, "status") == "" {
		return failResult("round.report requires status")
	}
	payload := map[string]any{
		"run_id": runID,
		"round":  round,
		"status": rawString(msg, "status"),
		"note":   rawString(msg, "note"),
	}
	for _, key := range []string{"role", "work_id", "actions", "usage", "error"} {
		if msg[key] != nil {
			payload[key] = msg[key]
		}
	}
	if err := s.Store.AppendRunEvent(ctx, scanID, "run.round", payload); err != nil {
		return failResult(err.Error())
	}
	return map[string]any{"type": "round.ack"}
}

// rawString 解出 JSON 字符串字段的值；jsonv1.RawMessage 直接 string() 会
// 保留引号，导致比较与账本键错乱。
func rawString(m map[string]jsonv1.RawMessage, key string) string {
	if m == nil || m[key] == nil {
		return ""
	}
	var v string
	if jsonv1.Unmarshal(m[key], &v) != nil {
		return ""
	}
	return v
}

func failResult(message string) map[string]any {
	return map[string]any{"type": "error", "ok": false, "error": message}
}

func newExecutorID() string {
	var b [16]byte
	if _, err := cryptorand.Read(b[:]); err != nil {
		panic(err) // 随机源不可用属不可恢复状态
	}
	return hex.EncodeToString(b[:])
}
