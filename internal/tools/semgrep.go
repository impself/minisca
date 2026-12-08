package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/impself/minisca/internal/workspace"
)

const (
	SemgrepRulesVersion    = "minisca-semgrep-v4.0"
	DefaultSemgrepRulesDir = "rules/semgrep"
	DefaultSemgrepLimit    = 50
	MaxSemgrepLimit        = 200
	DefaultSemgrepTimeout  = 60 * time.Second
)

var semgrepSupportedExts = map[string]bool{
	".go":   true,
	".py":   true,
	".java": true,
	".ts":   true,
	".tsx":  true,
	".js":   true,
	".jsx":  true,
}

// SemgrepOptions 控制一次 Semgrep 本地规则扫描。零值走默认规则目录与原生驱动。
type SemgrepOptions struct {
	Path      string
	Limit     int
	RulesDir  string
	BinPath   string
	Driver    string // ""/"native" 或 "wsl"
	WSLDistro string
	Timeout   time.Duration
}

// SemgrepFinding 是经过快照相对路径归一与 Scope 权限核对的单条规则线索。
type SemgrepFinding struct {
	RuleID   string `json:"rule_id"`
	CWE      string `json:"cwe,omitempty"`
	Severity string `json:"severity"`
	Message  string `json:"message"`
	Path     string `json:"path"`
	Start    int    `json:"start"`
	End      int    `json:"end"`
	Snippet  string `json:"snippet"`
}

// SemgrepResult 严格区分 ok（含零告警）、partial（部分文件或规则解析失败，
// 命中与错误并存）、unsupported 与 failed 四种状态。命中线索不写入覆盖
// 记录，Agent 必须经 Read 回读源码后才可形成候选。
type SemgrepResult struct {
	Status           string           `json:"status"` // ok | partial | unsupported | failed
	Error            string           `json:"error,omitempty"`
	ToolVersion      string           `json:"tool_version"`
	RulesVersion     string           `json:"rules_version"`
	RulesDigest      string           `json:"rules_digest"`
	ScannedFiles     int              `json:"scanned_files"`
	SkippedDenied    int              `json:"skipped_denied"`
	UnsupportedFiles int              `json:"unsupported_files"`
	Truncated        bool             `json:"truncated"`
	Findings         []SemgrepFinding `json:"findings"`
}

// SemgrepRuleMeta 描述一条本地 Semgrep YAML 规则的公开元信息。
type SemgrepRuleMeta struct {
	ID        string   `json:"id"`
	File      string   `json:"file"`
	Languages []string `json:"languages"`
	Severity  string   `json:"severity"`
	CWE       string   `json:"cwe,omitempty"`
	Message   string   `json:"message"`
}

// SemgrepInventory 反映当前运行的 Semgrep 引擎就绪状态与本地规则清单。
type SemgrepInventory struct {
	Available      bool              `json:"available"`
	Status         string            `json:"status"`
	Error          string            `json:"error,omitempty"`
	EngineVersion  string            `json:"engine_version,omitempty"`
	Driver         string            `json:"driver"`
	RulesDir       string            `json:"rules_dir"`
	RulesVersion   string            `json:"rules_version"`
	RulesDigest    string            `json:"rules_digest,omitempty"`
	RuleFilesCount int               `json:"rule_files_count"`
	RuleCount      int               `json:"rule_count"`
	Languages      []string          `json:"languages"`
	Rules          []SemgrepRuleMeta `json:"rules"`
}

// Semgrep 在受控子进程中运行固定本地规则，绝不执行被审项目脚本或上传规则。
func (s *Service) Semgrep(ctx context.Context, opts SemgrepOptions) (SemgrepResult, error) {
	limit := opts.Limit
	if limit == 0 {
		limit = DefaultSemgrepLimit
	}
	if limit < 1 || limit > MaxSemgrepLimit {
		return SemgrepResult{}, fmt.Errorf("semgrep: limit=%d out of [1,%d]", limit, MaxSemgrepLimit)
	}
	targets, err := s.resolveTargetFiles(opts.Path)
	if err != nil {
		return SemgrepResult{}, err
	}

	rulesDir, err := resolveSemgrepRulesDir(opts.RulesDir)
	if err != nil {
		return failedSemgrepResult(err)
	}
	ruleFiles, rulesDigest, err := collectSemgrepRuleFiles(rulesDir)
	if err != nil {
		return failedSemgrepResult(err)
	}

	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = DefaultSemgrepTimeout
	}

	runScan := func(runCtx context.Context, applyLimit int) (SemgrepResult, error) {
		res := SemgrepResult{
			RulesVersion: SemgrepRulesVersion,
			RulesDigest:  rulesDigest,
			Findings:     []SemgrepFinding{},
		}
		var scanEntries []workspace.FileEntry
		fileLines := make(map[string][]string)
		for _, entry := range targets {
			allowed, _ := s.compiledScope.readAccess(entry.Path)
			if !allowed {
				res.SkippedDenied++
				continue
			}
			if !semgrepSupportedExts[strings.ToLower(filepath.Ext(entry.Path))] {
				res.UnsupportedFiles++
				continue
			}
			// 预检文件为有效 UTF-8 源码（不写入 SharedCache，避免扫前把整仓塞满 64MiB LRU）。
			okText, err := s.isVerifiedUTF8Head(entry)
			if err != nil {
				return SemgrepResult{}, err
			}
			if !okText {
				res.UnsupportedFiles++
				continue
			}
			fileLines[entry.Path] = nil
			scanEntries = append(scanEntries, entry)
		}
		res.ScannedFiles = len(scanEntries)
		if len(scanEntries) == 0 {
			res.Status = "unsupported"
			res.Error = "没有可扫描的支持语言文件"
			return res, nil
		}

		procCtx, cancel := context.WithTimeout(runCtx, timeout)
		defer cancel()
		stdout, stderr, runErr := runSemgrepProcess(procCtx, s.root.Name(), opts, ruleFiles, scanEntries)
		if runErr != nil {
			res.Status = "failed"
			res.Error = formatSemgrepFailure(runErr, stderr)
			return res, nil
		}
		s.applySemgrepJSON(&res, stdout, fileLines, applyLimit)
		return res, nil
	}

	if s.sharedCache != nil && s.snapshotDigest != "" {
		driverKey := resolveSemgrepDriver(opts)
		if driverKey != "wsl" {
			driverKey = "native"
		}
		cacheKey := strings.Join([]string{
			s.snapshotDigest,
			strings.TrimSuffix(opts.Path, "/"),
			denyScopeKey(s.scope.DenyRead),
			rulesDigest,
			driverKey,
			opts.WSLDistro,
			opts.BinPath,
		}, "\x00")
		if cached, ok := s.sharedCache.semgrep.Get(cacheKey); ok {
			return s.filterSemgrepResult(cached, limit), nil
		}
		// singleflight 共享子进程与调用方个人取消信号解耦，避免某 Worker 取消连坐杀死其他并发等待者的扫描；
		// 当前调用方取消时 DoContext 立即返回，不阻塞等待子进程。
		cached, err := s.sharedCache.getOrLoadSemgrep(ctx, cacheKey, func() (SemgrepResult, error) {
			return runScan(context.WithoutCancel(ctx), 0)
		})
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				res := SemgrepResult{
					Status:       "failed",
					RulesVersion: SemgrepRulesVersion,
					RulesDigest:  rulesDigest,
					Findings:     []SemgrepFinding{},
					Error:        formatSemgrepFailure(err, nil),
				}
				return res, nil
			}
			return SemgrepResult{}, err
		}
		return s.filterSemgrepResult(cached, limit), nil
	}

	return runScan(ctx, limit)
}

// filterSemgrepResult 对共享缓存的 Semgrep 结果执行二次 Scope 权限过滤并按 limit 裁剪返回副本。
func (s *Service) filterSemgrepResult(src SemgrepResult, limit int) SemgrepResult {
	out := src
	out.Findings = make([]SemgrepFinding, 0, min(len(src.Findings), limit))
	out.Truncated = src.Truncated
	for _, f := range src.Findings {
		if allowed, _ := s.compiledScope.readAccess(f.Path); !allowed {
			continue
		}
		if len(out.Findings) >= limit {
			out.Truncated = true
			break
		}
		out.Findings = append(out.Findings, f)
	}
	return out
}

func (s *Service) isVerifiedUTF8Head(entry workspace.FileEntry) (bool, error) {
	if s.sharedCache != nil && s.snapshotDigest != "" && entry.SHA256 != "" {
		if cf, ok := s.sharedCache.files.Get(s.snapshotDigest + "\x00" + entry.Path + "\x00" + entry.SHA256); ok {
			return len(cf.raw) >= 0, nil
		}
	}
	raw, err := s.readVerifiedBytesUncached(entry)
	if err != nil {
		if errors.Is(err, ErrNotText) {
			return false, nil
		}
		return false, err
	}
	return bytes.IndexByte(raw, 0) < 0 && utf8.Valid(raw), nil
}

// applySemgrepJSON 解析 semgrep 的 JSON 输出并填充结果。scanned_files 以
// 实际返回的扫描路径为准（执行前填的是待扫描数，部分文件解析失败时两者
// 会不一致；输出未包含 paths.scanned 字段时保留待扫描数，显式空列表则
// 实际扫描数为零）。退出码 0 且错误与命中/扫描并存时记 partial：不能把
// 未完成的部分伪装成零告警。
func (s *Service) applySemgrepJSON(res *SemgrepResult, stdout []byte, fileLines map[string][]string, limit int) {
	var raw semgrepJSONOutput
	if err := json.Unmarshal(stdout, &raw); err != nil {
		res.Status = "failed"
		res.Error = fmt.Sprintf("semgrep JSON 解析失败: %v", err)
		return
	}
	if raw.Version != "" {
		res.ToolVersion = "semgrep@" + raw.Version
	}
	if len(raw.Errors) > 0 && len(raw.Results) == 0 && len(raw.Paths.Scanned) == 0 {
		res.Status = "failed"
		res.Error = raw.Errors[0].Message
		return
	}
	// nil = 输出未包含 paths.scanned 字段（保留待扫描数）；
	// 非 nil 空列表 = semgrep 明确报告实际扫描为零。
	if raw.Paths.Scanned != nil {
		res.ScannedFiles = len(raw.Paths.Scanned)
	}

	snapDir := s.root.Name()
	if absSnap, err := filepath.Abs(snapDir); err == nil {
		snapDir = absSnap
	}
	for _, item := range raw.Results {
		rel := normalizeSemgrepPath(snapDir, item.Path)
		allowed, _ := s.compiledScope.readAccess(rel)
		if !allowed {
			continue
		}
		lines, ok := fileLines[rel]
		if !ok {
			continue
		}
		if limit > 0 && len(res.Findings) >= limit {
			res.Truncated = true
			continue
		}
		if lines == nil {
			if entry, exists := s.byPath[rel]; exists {
				if loaded, err := s.readLines(entry); err == nil {
					lines = loaded
					fileLines[rel] = loaded
				}
			}
		}
		snippet := ""
		if item.Start.Line >= 1 && item.Start.Line <= len(lines) {
			snippet, _ = clipLine(lines[item.Start.Line-1], "")
		}
		res.Findings = append(res.Findings, SemgrepFinding{
			RuleID:   normalizeRuleID(item.CheckID),
			CWE:      item.Extra.Metadata.CWE,
			Severity: item.Extra.Severity,
			Message:  item.Extra.Message,
			Path:     rel,
			Start:    item.Start.Line,
			End:      max(item.End.Line, item.Start.Line),
			Snippet:  snippet,
		})
	}
	if len(raw.Errors) > 0 {
		res.Status = "partial"
		res.Error = raw.Errors[0].Message
		return
	}
	res.Status = "ok"
}

type semgrepJSONOutput struct {
	Version string `json:"version"`
	Results []struct {
		CheckID string `json:"check_id"`
		Path    string `json:"path"`
		Start   struct {
			Line int `json:"line"`
		} `json:"start"`
		End struct {
			Line int `json:"line"`
		} `json:"end"`
		Extra struct {
			Message  string `json:"message"`
			Severity string `json:"severity"`
			Metadata struct {
				CWE string `json:"cwe"`
			} `json:"metadata"`
		} `json:"extra"`
	} `json:"results"`
	Errors []struct {
		Message string `json:"message"`
	} `json:"errors"`
	Paths struct {
		Scanned []string `json:"scanned"`
	} `json:"paths"`
}

func normalizeSemgrepPath(snapDir, rawPath string) string {
	clean := filepath.Clean(rawPath)
	if filepath.IsAbs(clean) && snapDir != "" {
		baseDir := snapDir
		if !filepath.IsAbs(baseDir) {
			if abs, err := filepath.Abs(baseDir); err == nil {
				baseDir = abs
			}
		}
		if rel, err := filepath.Rel(baseDir, clean); err == nil {
			clean = rel
		}
	}
	slashed := filepath.ToSlash(clean)
	return strings.TrimPrefix(slashed, "./")
}

func normalizeRuleID(id string) string {
	if idx := strings.LastIndex(id, "minisca."); idx >= 0 {
		return id[idx:]
	}
	return id
}

// failedSemgrepResult 组装规则不可用时的 failed 结果（含空命中列表）。
func failedSemgrepResult(err error) (SemgrepResult, error) {
	return SemgrepResult{
		Status:       "failed",
		Error:        err.Error(),
		RulesVersion: SemgrepRulesVersion,
		Findings:     []SemgrepFinding{},
	}, nil
}

func formatSemgrepFailure(err error, stderr []byte) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "semgrep 执行超时"
	}
	msg := strings.TrimSpace(string(stderr))
	if msg == "" {
		return err.Error()
	}
	lines := strings.Split(msg, "\n")
	tail := TruncateUTF8Bytes(strings.TrimSpace(lines[len(lines)-1]), 240)
	return fmt.Sprintf("%v: %s", err, tail)
}
