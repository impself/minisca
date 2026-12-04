package tools

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/goccy/go-yaml"
	"github.com/impself/minisca/internal/workspace"
)

const (
	SemgrepRulesVersion    = "minisca-semgrep-v3.0"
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

var (
	semgrepVersionMu    sync.Mutex
	semgrepVersionCache = map[string]string{}
)

// InspectSemgrep 检查本地 Semgrep CLI 可用性，并实时解析规则目录中的全部 YAML 规则元信息。
func InspectSemgrep(ctx context.Context, opts SemgrepOptions) SemgrepInventory {
	driver := strings.ToLower(strings.TrimSpace(opts.Driver))
	if driver == "" {
		driver = strings.ToLower(strings.TrimSpace(os.Getenv("MINISCA_SEMGREP_DRIVER")))
	}
	if driver != "wsl" {
		driver = "native"
	}
	inv := SemgrepInventory{
		Status:       "unavailable",
		Driver:       driver,
		RulesDir:     DefaultSemgrepRulesDir,
		RulesVersion: SemgrepRulesVersion,
		Languages:    []string{},
		Rules:        []SemgrepRuleMeta{},
	}
	if opts.RulesDir != "" {
		inv.RulesDir = filepath.Base(filepath.Clean(opts.RulesDir))
	}

	var errs []string
	rulesDir, err := resolveSemgrepRulesDir(opts.RulesDir)
	if err != nil {
		errs = append(errs, "本地规则目录不可用")
	} else {
		ruleFiles, digest, cerr := collectSemgrepRuleFiles(rulesDir)
		if cerr != nil {
			errs = append(errs, cerr.Error())
		} else {
			inv.RulesDigest = digest
			inv.RuleFilesCount = len(ruleFiles)
			parsed, langs, perr := parseSemgrepRuleFiles(rulesDir, ruleFiles)
			if perr != nil {
				errs = append(errs, perr.Error())
			} else {
				inv.Rules = parsed
				inv.RuleCount = len(parsed)
				inv.Languages = langs
			}
		}
	}

	ver, verr := probeSemgrepVersion(ctx, opts, driver)
	if verr != nil {
		errs = append(errs, verr.Error())
	} else {
		inv.EngineVersion = ver
	}

	if len(errs) == 0 && inv.RuleCount > 0 {
		inv.Available = true
		inv.Status = "available"
	} else {
		inv.Error = strings.Join(errs, "；")
	}
	return inv
}

func parseSemgrepRuleFiles(rulesDir string, ruleFiles []string) ([]SemgrepRuleMeta, []string, error) {
	type yamlRule struct {
		ID        string         `yaml:"id"`
		Languages []string       `yaml:"languages"`
		Severity  string         `yaml:"severity"`
		Message   string         `yaml:"message"`
		Metadata  map[string]any `yaml:"metadata"`
	}
	type yamlDoc struct {
		Rules []yamlRule `yaml:"rules"`
	}

	out := make([]SemgrepRuleMeta, 0)
	langSet := map[string]struct{}{}
	for _, rf := range ruleFiles {
		data, err := os.ReadFile(rf)
		if err != nil {
			return nil, nil, err
		}
		var doc yamlDoc
		if err := yaml.Unmarshal(data, &doc); err != nil {
			return nil, nil, fmt.Errorf("解析规则 %s 失败: %w", filepath.Base(rf), err)
		}
		rel, err := filepath.Rel(rulesDir, rf)
		if err != nil {
			rel = filepath.Base(rf)
		}
		rel = filepath.ToSlash(rel)
		for _, r := range doc.Rules {
			if strings.TrimSpace(r.ID) == "" {
				continue
			}
			langs := make([]string, 0, len(r.Languages))
			for _, l := range r.Languages {
				norm := strings.ToLower(strings.TrimSpace(l))
				if norm == "" {
					continue
				}
				langs = append(langs, norm)
				langSet[norm] = struct{}{}
			}
			out = append(out, SemgrepRuleMeta{
				ID:        strings.TrimSpace(r.ID),
				File:      rel,
				Languages: langs,
				Severity:  strings.ToUpper(strings.TrimSpace(r.Severity)),
				CWE:       extractSemgrepCWE(r.Metadata),
				Message:   strings.TrimSpace(r.Message),
			})
		}
	}
	allLangs := make([]string, 0, len(langSet))
	for l := range langSet {
		allLangs = append(allLangs, l)
	}
	sort.Strings(allLangs)
	return out, allLangs, nil
}

func extractSemgrepCWE(meta map[string]any) string {
	v, ok := meta["cwe"]
	if !ok || v == nil {
		return ""
	}
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	case []any:
		parts := make([]string, 0, len(x))
		for _, item := range x {
			if s := strings.TrimSpace(fmt.Sprint(item)); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, ", ")
	default:
		return strings.TrimSpace(fmt.Sprint(x))
	}
}

func probeSemgrepVersion(ctx context.Context, opts SemgrepOptions, driver string) (string, error) {
	var cacheKey string
	var buildCmd func(context.Context) (*exec.Cmd, func(), error)

	if driver == "wsl" {
		distro := strings.TrimSpace(opts.WSLDistro)
		cacheKey = "wsl:" + distro
		buildCmd = func(tctx context.Context) (*exec.Cmd, func(), error) {
			args := []string{}
			if distro != "" {
				args = append(args, "-d", distro)
			}
			args = append(args, "--", "semgrep", "--version")
			cmd := exec.CommandContext(tctx, "wsl", args...)
			env, cleanup := semgrepChildEnv()
			cmd.Env = env
			return cmd, cleanup, nil
		}
	} else {
		bin, err := resolveSemgrepBin(opts)
		if err != nil {
			return "", err
		}
		cacheKey = "native:" + bin
		buildCmd = func(tctx context.Context) (*exec.Cmd, func(), error) {
			cmd := exec.CommandContext(tctx, bin, "--version")
			env, cleanup := semgrepChildEnv()
			cmd.Env = env
			return cmd, cleanup, nil
		}
	}

	semgrepVersionMu.Lock()
	cached := semgrepVersionCache[cacheKey]
	semgrepVersionMu.Unlock()
	if cached != "" {
		return cached, nil
	}

	// Windows 并发冷启动 Python 包装的 semgrep --version 可能超过 5s，放宽至 15s（成功后走内存缓存）。
	tctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd, cleanup, err := buildCmd(tctx)
	if err != nil {
		return "", err
	}
	defer cleanup()
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("semgrep --version 执行失败: %w", err)
	}
	ver := lastNonEmptyLine(stdout.String())
	if ver == "" {
		ver = lastNonEmptyLine(stderr.String())
	}
	if ver == "" {
		return "", errors.New("未识别到 semgrep 版本输出")
	}
	semgrepVersionMu.Lock()
	semgrepVersionCache[cacheKey] = ver
	semgrepVersionMu.Unlock()
	return ver, nil
}

func lastNonEmptyLine(s string) string {
	lines := strings.Split(s, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line != "" {
			return line
		}
	}
	return ""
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
		return SemgrepResult{
			Status:       "failed",
			Error:        err.Error(),
			RulesVersion: SemgrepRulesVersion,
			Findings:     []SemgrepFinding{},
		}, nil
	}
	ruleFiles, rulesDigest, err := collectSemgrepRuleFiles(rulesDir)
	if err != nil {
		return SemgrepResult{
			Status:       "failed",
			Error:        err.Error(),
			RulesVersion: SemgrepRulesVersion,
			Findings:     []SemgrepFinding{},
		}, nil
	}

	res := SemgrepResult{
		RulesVersion: SemgrepRulesVersion,
		RulesDigest:  rulesDigest,
		Findings:     []SemgrepFinding{},
	}

	var scanEntries []workspace.FileEntry
	fileLines := make(map[string][]string)
	for _, entry := range targets {
		allowed, _ := s.scope.ReadAccess(entry.Path)
		if !allowed {
			res.SkippedDenied++
			continue
		}
		if !semgrepSupportedExts[strings.ToLower(filepath.Ext(entry.Path))] {
			res.UnsupportedFiles++
			continue
		}
		if _, err := s.readVerifiedBytes(entry); err != nil {
			if errors.Is(err, ErrNotText) {
				res.UnsupportedFiles++
				continue
			}
			return SemgrepResult{}, err
		}
		// 仅登记允许扫描的路径占位，不在扫描前把所有文件全文驻留内存；
		// 命中 finding 时再按需懒读目标文件取单行片段。
		fileLines[entry.Path] = nil
		scanEntries = append(scanEntries, entry)
	}
	res.ScannedFiles = len(scanEntries)
	if len(scanEntries) == 0 {
		res.Status = "unsupported"
		res.Error = "没有可扫描的支持语言文件"
		return res, nil
	}

	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = DefaultSemgrepTimeout
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	stdout, stderr, runErr := runSemgrepProcess(runCtx, s.root.Name(), opts, ruleFiles, scanEntries)
	if runErr != nil {
		res.Status = "failed"
		res.Error = formatSemgrepFailure(runErr, stderr)
		return res, nil
	}
	s.applySemgrepJSON(&res, stdout, fileLines, limit)
	return res, nil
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
	for _, item := range raw.Results {
		rel := normalizeSemgrepPath(snapDir, item.Path)
		allowed, _ := s.scope.ReadAccess(rel)
		if !allowed {
			continue
		}
		lines, ok := fileLines[rel]
		if !ok {
			continue
		}
		if len(res.Findings) >= limit {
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

func resolveSemgrepRulesDir(custom string) (string, error) {
	candidates := []string{}
	if custom != "" {
		candidates = append(candidates, custom)
	} else if envDir := strings.TrimSpace(os.Getenv("MINISCA_SEMGREP_RULES")); envDir != "" {
		candidates = append(candidates, envDir)
	} else {
		candidates = append(candidates, DefaultSemgrepRulesDir, filepath.Join("..", "..", DefaultSemgrepRulesDir))
	}
	for _, cand := range candidates {
		abs, err := filepath.Abs(cand)
		if err != nil {
			continue
		}
		info, err := os.Stat(abs)
		if err == nil && info.IsDir() {
			return abs, nil
		}
	}
	return "", fmt.Errorf("semgrep 规则目录不可用: %v", candidates)
}

func collectSemgrepRuleFiles(dir string) ([]string, string, error) {
	var rels []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if path != dir && strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		ext := strings.ToLower(filepath.Ext(d.Name()))
		if ext == ".yaml" || ext == ".yml" {
			rel, err := filepath.Rel(dir, path)
			if err != nil {
				return err
			}
			rels = append(rels, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		return nil, "", fmt.Errorf("读取规则目录失败: %w", err)
	}
	sort.Strings(rels)
	if len(rels) == 0 {
		return nil, "", fmt.Errorf("规则目录 %s 中无 YAML 规则文件", dir)
	}
	paths := make([]string, 0, len(rels))
	h := sha256.New()
	for _, rel := range rels {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		data, err := os.ReadFile(full)
		if err != nil {
			return nil, "", err
		}
		h.Write([]byte(rel))
		h.Write(data)
		paths = append(paths, full)
	}
	return paths, hex.EncodeToString(h.Sum(nil)), nil
}

var semgrepSem = make(chan struct{}, max(1, runtime.GOMAXPROCS(0)/2))

const (
	maxSemgrepStdoutBytes = 32 << 20
	maxSemgrepStderrBytes = 4 << 20
)

type limitedBuffer struct {
	buf bytes.Buffer
	max int
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	remain := l.max - l.buf.Len()
	if remain > 0 {
		if len(p) > remain {
			_, _ = l.buf.Write(p[:remain])
		} else {
			_, _ = l.buf.Write(p)
		}
	}
	return len(p), nil
}

func resolveSemgrepBin(opts SemgrepOptions) (string, error) {
	if opts.BinPath != "" {
		return opts.BinPath, nil
	}
	if envBin := strings.TrimSpace(os.Getenv("MINISCA_SEMGREP_BIN")); envBin != "" {
		return envBin, nil
	}
	if p, err := exec.LookPath("semgrep"); err == nil {
		return p, nil
	}
	return "", errors.New("未找到 semgrep 可执行文件（请加入 PATH 或设置 MINISCA_SEMGREP_BIN）")
}

func runSemgrepProcess(ctx context.Context, snapDir string, opts SemgrepOptions, ruleFiles []string, entries []workspace.FileEntry) ([]byte, []byte, error) {
	select {
	case semgrepSem <- struct{}{}:
		defer func() { <-semgrepSem }()
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}
	driver := strings.ToLower(strings.TrimSpace(opts.Driver))
	if driver == "" {
		driver = strings.ToLower(strings.TrimSpace(os.Getenv("MINISCA_SEMGREP_DRIVER")))
	}
	if driver == "wsl" {
		return runSemgrepWSL(ctx, snapDir, opts.WSLDistro, ruleFiles, entries)
	}
	bin, err := resolveSemgrepBin(opts)
	if err != nil {
		return nil, nil, err
	}
	args := []string{"scan", "--metrics=off", "--no-git-ignore", "--json"}
	for _, rf := range ruleFiles {
		args = append(args, "--config", rf)
	}
	args = append(args, "--")
	for _, e := range entries {
		args = append(args, filepath.FromSlash(e.Path))
	}
	env, cleanup := semgrepChildEnv()
	defer cleanup()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = snapDir
	cmd.Env = env
	stdout := &limitedBuffer{max: maxSemgrepStdoutBytes}
	stderr := &limitedBuffer{max: maxSemgrepStderrBytes}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	err = cmd.Run()
	return stdout.buf.Bytes(), stderr.buf.Bytes(), err
}

func runSemgrepWSL(ctx context.Context, snapDir, distro string, ruleFiles []string, entries []workspace.FileEntry) ([]byte, []byte, error) {
	wslRules := make([]string, len(ruleFiles))
	for i, rf := range ruleFiles {
		wslRules[i] = windowsToWSLPath(rf)
	}
	wslSnap := windowsToWSLPath(snapDir)
	args := []string{}
	if distro != "" {
		args = append(args, "-d", distro)
	}
	args = append(args, "--", "sh", "-c",
		`cd "$1" && shift && exec semgrep "$@"`, "sh", wslSnap,
		"scan", "--metrics=off", "--no-git-ignore", "--json")
	for _, rf := range wslRules {
		args = append(args, "--config", rf)
	}
	args = append(args, "--")
	for _, e := range entries {
		args = append(args, e.Path)
	}
	env, cleanup := semgrepChildEnv()
	defer cleanup()
	cmd := exec.CommandContext(ctx, "wsl", args...)
	cmd.Env = env
	stdout := &limitedBuffer{max: maxSemgrepStdoutBytes}
	stderr := &limitedBuffer{max: maxSemgrepStderrBytes}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	err := cmd.Run()
	return stdout.buf.Bytes(), stderr.buf.Bytes(), err
}

func windowsToWSLPath(p string) string {
	abs, err := filepath.Abs(p)
	if err == nil {
		p = abs
	}
	slashed := filepath.ToSlash(p)
	if len(slashed) >= 2 && slashed[1] == ':' {
		drive := strings.ToLower(slashed[:1])
		return "/mnt/" + drive + slashed[2:]
	}
	return slashed
}

var semgrepAllowedEnvKeys = map[string]bool{
	"PATH":          true,
	"PATHEXT":       true,
	"HOME":          true,
	"USERPROFILE":   true,
	"HOMEDRIVE":     true,
	"HOMEPATH":      true,
	"SYSTEMROOT":    true,
	"SYSTEMDRIVE":   true,
	"WINDIR":        true,
	"COMSPEC":       true,
	"TEMP":          true,
	"TMP":           true,
	"TMPDIR":        true,
	"APPDATA":       true,
	"LOCALAPPDATA":  true,
	"LANG":          true,
	"LC_ALL":        true,
	"LC_CTYPE":      true,
	"SSL_CERT_FILE": true,
	"SSL_CERT_DIR":  true,
	"CONDA_PREFIX":  true,
}

// semgrepChildEnv 仅按严格白名单透传运行必需的系统环境变量，阻断所有平台密钥、
// 网关令牌与数据库凭据进入子进程，并为每次调用分配独立临时 settings 文件。
func semgrepChildEnv() ([]string, func()) {
	var env []string
	for _, kv := range os.Environ() {
		key, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if semgrepAllowedEnvKeys[strings.ToUpper(key)] {
			env = append(env, kv)
		}
	}
	tmpDir, err := os.MkdirTemp("", "minisca-semgrep-*")
	cleanup := func() {}
	settings := filepath.Join(os.TempDir(), "minisca-semgrep-settings.yml")
	if err == nil {
		settings = filepath.Join(tmpDir, "settings.yml")
		cleanup = func() { _ = os.RemoveAll(tmpDir) }
	}
	env = append(env,
		"SEMGREP_SEND_METRICS=off",
		"SEMGREP_ENABLE_VERSION_CHECK=0",
		"SEMGREP_SETTINGS_FILE="+settings,
		"PYTHONUTF8=1",
		"PYTHONIOENCODING=utf-8",
	)
	return env, cleanup
}

func normalizeSemgrepPath(snapDir, rawPath string) string {
	clean := filepath.Clean(rawPath)
	if filepath.IsAbs(clean) && snapDir != "" {
		if rel, err := filepath.Rel(snapDir, clean); err == nil {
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

func formatSemgrepFailure(err error, stderr []byte) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "semgrep 执行超时"
	}
	msg := strings.TrimSpace(string(stderr))
	if msg == "" {
		return err.Error()
	}
	lines := strings.Split(msg, "\n")
	tail := strings.TrimSpace(lines[len(lines)-1])
	if len(tail) > 240 {
		tail = tail[:240]
	}
	return fmt.Sprintf("%v: %s", err, tail)
}
