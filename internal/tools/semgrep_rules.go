package tools

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/goccy/go-yaml"
)

var (
	semgrepVersionMu    sync.Mutex
	semgrepVersionCache = map[string]string{}

	semgrepRulesMu    sync.Mutex
	semgrepRulesCache = map[string]cachedSemgrepRules{}
)

type cachedSemgrepRules struct {
	fingerprint string
	files       []string
	digest      string
	rules       []SemgrepRuleMeta
	languages   []string
}

// InspectSemgrep 检查本地 Semgrep CLI 可用性，并实时解析规则目录中的全部 YAML 规则元信息。
func InspectSemgrep(ctx context.Context, opts SemgrepOptions) SemgrepInventory {
	// 与 runSemgrepProcess 不同：这里把非 wsl 一律归一为 native，供对外展示。
	driver := resolveSemgrepDriver(opts)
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
		ruleFiles, digest, parsed, langs, rerr := loadCachedSemgrepRules(rulesDir)
		if rerr != nil {
			errs = append(errs, rerr.Error())
		} else {
			inv.RulesDigest = digest
			inv.RuleFilesCount = len(ruleFiles)
			inv.Rules = parsed
			inv.RuleCount = len(parsed)
			inv.Languages = langs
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

func loadCachedSemgrepRules(dir string) ([]string, string, []SemgrepRuleMeta, []string, error) {
	type fileEntry struct {
		rel  string
		full string
		sig  string
	}
	var entries []fileEntry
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
			info, ierr := d.Info()
			if ierr != nil {
				return ierr
			}
			entries = append(entries, fileEntry{
				rel:  filepath.ToSlash(rel),
				full: path,
				sig:  fmt.Sprintf("%d:%d", info.Size(), info.ModTime().UnixNano()),
			})
		}
		return nil
	})
	if err != nil {
		return nil, "", nil, nil, fmt.Errorf("读取规则目录失败: %w", err)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].rel < entries[j].rel })
	if len(entries) == 0 {
		return nil, "", nil, nil, fmt.Errorf("规则目录 %s 中无 YAML 规则文件", dir)
	}

	var fp strings.Builder
	for _, e := range entries {
		fp.WriteString(e.rel)
		fp.WriteByte('|')
		fp.WriteString(e.sig)
		fp.WriteByte('\n')
	}
	fingerprint := fp.String()

	semgrepRulesMu.Lock()
	cached, ok := semgrepRulesCache[dir]
	semgrepRulesMu.Unlock()
	if ok && cached.fingerprint == fingerprint {
		return cached.files, cached.digest, cached.rules, cached.languages, nil
	}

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

	paths := make([]string, 0, len(entries))
	h := sha256.New()
	out := make([]SemgrepRuleMeta, 0)
	langSet := map[string]struct{}{}
	for _, e := range entries {
		data, err := os.ReadFile(e.full)
		if err != nil {
			return nil, "", nil, nil, err
		}
		h.Write([]byte(e.rel))
		h.Write(data)
		paths = append(paths, e.full)

		var doc yamlDoc
		if err := yaml.Unmarshal(data, &doc); err != nil {
			return nil, "", nil, nil, fmt.Errorf("解析规则 %s 失败: %w", filepath.Base(e.full), err)
		}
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
				File:      e.rel,
				Languages: langs,
				Severity:  strings.ToUpper(strings.TrimSpace(r.Severity)),
				CWE:       extractSemgrepCWE(r.Metadata),
				Message:   strings.TrimSpace(r.Message),
			})
		}
	}
	digest := hex.EncodeToString(h.Sum(nil))
	allLangs := make([]string, 0, len(langSet))
	for l := range langSet {
		allLangs = append(allLangs, l)
	}
	sort.Strings(allLangs)

	semgrepRulesMu.Lock()
	semgrepRulesCache[dir] = cachedSemgrepRules{
		fingerprint: fingerprint,
		files:       paths,
		digest:      digest,
		rules:       out,
		languages:   allLangs,
	}
	semgrepRulesMu.Unlock()
	return paths, digest, out, allLangs, nil
}

func collectSemgrepRuleFiles(dir string) ([]string, string, error) {
	paths, digest, _, _, err := loadCachedSemgrepRules(dir)
	return paths, digest, err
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
