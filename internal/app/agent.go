package app

import (
	"context"
	cryptorand "crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/impself/minisca/internal/store"
	"github.com/impself/minisca/internal/tools"
	"github.com/impself/minisca/internal/workerhost"
)

// AgentCheckResult 是一次 agent check 的输出。
type AgentCheckResult struct {
	ExecutorID string
	Probes     map[string]json.RawMessage
	Stderr     []string
}

// RunAgentCheck 启动真实 Python Agent 并跑 check 模式：握手后由
// ToolDispatcher 发起 tree/search/read 三个工具探针，Go 侧经同一
// tools.Service 执行并登记 evidence。readParams 为空时不带 --task。
func (s *Service) RunAgentCheck(ctx context.Context, pythonPath, workDir string, taskID string, scope tools.Scope, startTimeout, requestTimeout time.Duration) (*AgentCheckResult, error) {
	absPython, err := filepath.Abs(pythonPath)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		return nil, err
	}

	var svc *tools.Service
	var snapshotDigest string
	if taskID != "" {
		svc, err = s.SourceTools(ctx, taskID, scope)
		if err != nil {
			return nil, err
		}
		details, err := s.TaskDetails(ctx, taskID)
		if err != nil {
			return nil, err
		}
		snapshotDigest = coalesce(details.Task.SourceDigest)
	}

	cfg := workerhost.Config{
		PythonPath:     absPython,
		WorkDir:        workDir,
		StartTimeout:   startTimeout,
		RequestTimeout: requestTimeout,
	}
	executorID := newExecutorID()
	// check 模式表示带任务绑定并执行工具探针；无任务时仅握手。
	mode := "handshake"
	if taskID != "" {
		mode = "check"
	}
	host, err := workerhost.Start(cfg, executorID, coalesceStr(taskID, "check-scan"), coalesceStr(snapshotDigest, "check-snapshot"),
		mode, s.toolHandler(ctx, svc, snapshotDigest))
	if err != nil {
		return nil, err
	}
	defer func() { _ = host.Close(5 * time.Second) }()

	select {
	case event := <-host.Events:
		result := &AgentCheckResult{ExecutorID: executorID, Stderr: host.Stderr()}
		if string(event["type"]) != `"check.result"` {
			return nil, fmt.Errorf("workerhost: unexpected event %s", event["type"])
		}
		probes := json.RawMessage(event["probes"])
		if probes == nil {
			// 失败事件带 error 字段。
			errMsg := json.RawMessage(event["error"])
			return nil, fmt.Errorf("agent check 探针失败: %s", errMsg)
		}
		result.Probes = map[string]json.RawMessage{"probes": probes}
		return result, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(90 * time.Second):
		return nil, fmt.Errorf("workerhost: check.result timeout; stderr: %q", host.Stderr())
	}
}

// toolHandler 返回 Python 上行请求的执行器：工具调用经正式 tools.Service，
// 读取成功登记 evidence；无快照的诊断场景返回明确错误。
func (s *Service) toolHandler(ctx context.Context, svc *tools.Service, snapshotDigest string) func(map[string]json.RawMessage) map[string]any {
	return func(msg map[string]json.RawMessage) map[string]any {
		var tool string
		if err := json.Unmarshal(msg["tool"], &tool); err != nil {
			return failResult("bad tool name")
		}
		switch tool {
		case "tree":
			if svc == nil {
				return failResult("no snapshot bound for tool probes")
			}
			var params struct {
				Prefix string `json:"prefix"`
				Offset int    `json:"offset"`
				Limit  int    `json:"limit"`
			}
			if err := json.Unmarshal(msg["params"], &params); err != nil {
				return failResult("bad tree params")
			}
			result, err := svc.Tree(params.Prefix, params.Offset, params.Limit)
			if err != nil {
				return failResult(err.Error())
			}
			return map[string]any{"type": "tool.result", "ok": true, "tool": "tree", "files": result.Files, "next": result.Next, "total": result.Total}
		case "search":
			if svc == nil {
				return failResult("no snapshot bound for tool probes")
			}
			var params struct {
				Needle   string `json:"needle"`
				FromPath string `json:"from_path"`
				FromLine int    `json:"from_line"`
				Limit    int    `json:"limit"`
			}
			if err := json.Unmarshal(msg["params"], &params); err != nil {
				return failResult("bad search params")
			}
			result, err := svc.Search(params.Needle, params.FromPath, params.FromLine, params.Limit)
			if err != nil {
				return failResult(err.Error())
			}
			return map[string]any{"type": "tool.result", "ok": true, "tool": "search", "hits": result.Hits, "has_more": result.HasMore, "next_path": result.NextPath, "next_line": result.NextLine}
		case "read":
			if svc == nil {
				return failResult("no snapshot bound for tool probes")
			}
			var params struct {
				Path  string `json:"path"`
				Start int    `json:"start"`
				End   int    `json:"end"`
			}
			if err := json.Unmarshal(msg["params"], &params); err != nil {
				return failResult("bad read params")
			}
			result, err := svc.Read(params.Path, params.Start, params.End)
			if err != nil {
				return failResult(err.Error())
			}
			evidenceID, err := s.Store.RecordEvidence(ctx, store.Evidence{
				SnapshotDigest: snapshotDigest,
				Path:           result.Path,
				StartLine:      result.Start,
				EndLine:        result.End,
				ContentSHA256:  result.SHA256,
			})
			if err != nil {
				return failResult(err.Error())
			}
			return map[string]any{"type": "tool.result", "ok": true, "tool": "read",
				"path": result.Path, "start": result.Start, "end": result.End,
				"total_lines": result.TotalLines, "sha256": result.SHA256,
				"lines": result.Lines, "truncated": result.Truncated,
				"continue_line": result.ContinueLine, "role": result.Role.String(),
				"evidence_id": evidenceID}
		default:
			return failResult("unsupported tool " + tool)
		}
	}
}

func failResult(message string) map[string]any {
	return map[string]any{"type": "tool.result", "ok": false, "error": message}
}

func coalesce(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}

func coalesceStr(v, fallback string) string {
	if v == "" {
		return fallback
	}
	return v
}

func newExecutorID() string {
	var b [16]byte
	if _, err := cryptorand.Read(b[:]); err != nil {
		panic(err) // 随机源不可用属不可恢复状态
	}
	return hex.EncodeToString(b[:])
}
