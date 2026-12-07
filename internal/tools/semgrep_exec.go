package tools

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/impself/minisca/internal/workspace"
)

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

// resolveSemgrepDriver 取驱动选择：opts 显式指定优先，否则读环境变量；
// 大小写与首尾空白不敏感。是否归一为 native 由调用方决定。
func resolveSemgrepDriver(opts SemgrepOptions) string {
	driver := strings.ToLower(strings.TrimSpace(opts.Driver))
	if driver == "" {
		driver = strings.ToLower(strings.TrimSpace(os.Getenv("MINISCA_SEMGREP_DRIVER")))
	}
	return driver
}

// semgrepScanArgs 构造 native 与 WSL 两条路径共用的 scan 参数序列：
// 固定开关、逐规则 --config 与待扫描文件列表。路径的形式差异由调用方先行转换。
func semgrepScanArgs(ruleFiles []string, scanPaths []string) []string {
	args := []string{"scan", "--metrics=off", "--no-git-ignore", "--json"}
	for _, rf := range ruleFiles {
		args = append(args, "--config", rf)
	}
	args = append(args, "--")
	args = append(args, scanPaths...)
	return args
}

func runSemgrepProcess(ctx context.Context, snapDir string, opts SemgrepOptions, ruleFiles []string, entries []workspace.FileEntry) ([]byte, []byte, error) {
	select {
	case semgrepSem <- struct{}{}:
		defer func() { <-semgrepSem }()
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}
	if resolveSemgrepDriver(opts) == "wsl" {
		return runSemgrepWSL(ctx, snapDir, opts.WSLDistro, ruleFiles, entries)
	}
	bin, err := resolveSemgrepBin(opts)
	if err != nil {
		return nil, nil, err
	}
	scanPaths := make([]string, len(entries))
	for i, e := range entries {
		scanPaths[i] = filepath.FromSlash(e.Path)
	}
	args := semgrepScanArgs(ruleFiles, scanPaths)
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
		`cd "$1" && shift && exec semgrep "$@"`, "sh", wslSnap)
	scanPaths := make([]string, len(entries))
	for i, e := range entries {
		scanPaths[i] = e.Path
	}
	args = append(args, semgrepScanArgs(wslRules, scanPaths)...)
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
