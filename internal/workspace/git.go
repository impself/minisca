package workspace

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

var (
	ErrInvalidGitURL  = errors.New("invalid git url")
	ErrInvalidGitRef  = errors.New("invalid git ref")
	ErrGitFetchFailed = errors.New("git fetch failed")
)

const (
	maxGitURLBytes  = 500
	maxGitRefBytes  = 200
	gitFetchTimeout = 90 * time.Second
)

// GitExportResult 是受控 Git 仓库导出纯净 ZIP 后的元数据。
type GitExportResult struct {
	NormalizedURL string
	Ref           string
	Commit        string
	ZipPath       string
}

type githubGitTokenKey struct{}

// ExportGitHubArchive 为 GitHub 仓库导入使用本次请求的短期凭据。
func ExportGitHubArchive(ctx context.Context, repository, ref, token, outZipPath string, lim Limits) (GitExportResult, error) {
	ctx = context.WithValue(ctx, githubGitTokenKey{}, token)
	return ExportGitArchive(ctx, "https://github.com/"+repository+".git", ref, outZipPath, lim)
}

// validateGitURL 在入口层校验 Git 仓库地址：只允许 http/https，拒绝凭据段、
// 片段、控制字符、云元数据/链路本地地址，以及未显式放行的私网/回环地址。
func validateGitURL(ctx context.Context, raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > maxGitURLBytes || !utf8.ValidString(raw) {
		return nil, fmt.Errorf("%w: 地址为空、非法编码或超过长度限制", ErrInvalidGitURL)
	}
	for _, r := range raw {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return nil, fmt.Errorf("%w: 地址包含空白或控制字符", ErrInvalidGitURL)
		}
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidGitURL, err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && scheme != "http" {
		return nil, fmt.Errorf("%w: 仅支持 http/https 协议，拒绝 %q", ErrInvalidGitURL, u.Scheme)
	}
	if u.User != nil {
		return nil, fmt.Errorf("%w: 禁止在 URL 中携带凭据段", ErrInvalidGitURL)
	}
	if u.Fragment != "" {
		return nil, fmt.Errorf("%w: 禁止包含 URL fragment", ErrInvalidGitURL)
	}
	host := strings.TrimSpace(u.Hostname())
	if host == "" {
		return nil, fmt.Errorf("%w: 缺少主机名", ErrInvalidGitURL)
	}
	if strings.HasPrefix(host, "-") {
		return nil, fmt.Errorf("%w: 主机名非法", ErrInvalidGitURL)
	}
	if err := checkGitHost(ctx, host); err != nil {
		return nil, err
	}
	return u, nil
}

func checkGitHost(ctx context.Context, host string) error {
	if ip := net.ParseIP(host); ip != nil {
		return checkGitIP(ip)
	}
	lookupCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ips, err := net.DefaultResolver.LookupIPAddr(lookupCtx, host)
	if err != nil {
		return fmt.Errorf("%w: 主机解析失败: %v", ErrInvalidGitURL, err)
	}
	if len(ips) == 0 {
		return fmt.Errorf("%w: 主机未解析到有效地址", ErrInvalidGitURL)
	}
	for _, addr := range ips {
		if err := checkGitIP(addr.IP); err != nil {
			return err
		}
	}
	return nil
}

func checkGitIP(ip net.IP) error {
	if ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return fmt.Errorf("%w: 禁止访问链路本地或未指定地址 %s", ErrInvalidGitURL, ip.String())
	}
	if ip.IsPrivate() || ip.IsLoopback() {
		if allowPrivateGit() {
			return nil
		}
		return fmt.Errorf("%w: 私网或回环地址 %s 默认禁止访问（需显式设置 MINISCA_ALLOW_PRIVATE_GIT=1）", ErrInvalidGitURL, ip.String())
	}
	return nil
}

func allowPrivateGit() bool {
	v := strings.TrimSpace(os.Getenv("MINISCA_ALLOW_PRIVATE_GIT"))
	return strings.EqualFold(v, "1") || strings.EqualFold(v, "true")
}

// validateGitRef 校验可选分支、Tag 或 Commit 引用，防止参数注入与非法引用名。
func validateGitRef(ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", nil
	}
	if len(ref) > maxGitRefBytes || !utf8.ValidString(ref) {
		return "", fmt.Errorf("%w: 引用长度超限或编码无效", ErrInvalidGitRef)
	}
	if strings.HasPrefix(ref, "-") || strings.HasPrefix(ref, "/") || strings.HasSuffix(ref, "/") ||
		strings.HasPrefix(ref, ".") || strings.HasSuffix(ref, ".") || strings.HasSuffix(ref, ".lock") {
		return "", fmt.Errorf("%w: 引用格式非法", ErrInvalidGitRef)
	}
	if strings.Contains(ref, "..") || strings.Contains(ref, "@{") || strings.Contains(ref, "//") {
		return "", fmt.Errorf("%w: 引用包含不允许的序列", ErrInvalidGitRef)
	}
	for _, r := range ref {
		if unicode.IsControl(r) || unicode.IsSpace(r) || strings.ContainsRune(`\~^:?*[`, r) {
			return "", fmt.Errorf("%w: 引用包含非法字符", ErrInvalidGitRef)
		}
	}
	return ref, nil
}

// ExportGitArchive 以禁钩子、禁符号链接、禁非 HTTP 协议的裸仓库方式拉取受控 Git 仓库，
// 并使用 git archive 导出纯净源码 ZIP（不含 .git/），供既有 ImportZip 统一入库。
func ExportGitArchive(ctx context.Context, rawURL, rawRef, outZipPath string, lim Limits) (GitExportResult, error) {
	u, err := validateGitURL(ctx, rawURL)
	if err != nil {
		return GitExportResult{}, err
	}
	ref, err := validateGitRef(rawRef)
	if err != nil {
		return GitExportResult{}, err
	}
	gitBin, err := exec.LookPath("git")
	if err != nil {
		return GitExportResult{}, fmt.Errorf("%w: 未找到 git 可执行文件", ErrGitFetchFailed)
	}

	tmpDir, err := os.MkdirTemp("", "minisca-git-*")
	if err != nil {
		return GitExportResult{}, fmt.Errorf("create git temp dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	bareDir := filepath.Join(tmpDir, "repo.git")
	runCtx, cancel := context.WithTimeout(ctx, gitFetchTimeout)
	defer cancel()

	commit, err := fetchBareCommit(runCtx, gitBin, bareDir, u.String(), ref)
	if err != nil {
		return GitExportResult{}, err
	}
	if _, err := runGit(runCtx, gitBin, "--git-dir", bareDir, "archive", "--format=zip", "--output", outZipPath, commit); err != nil {
		return GitExportResult{}, fmt.Errorf("%w: 导出源码归档失败: %v", ErrGitFetchFailed, err)
	}
	fi, err := os.Stat(outZipPath)
	if err != nil {
		return GitExportResult{}, fmt.Errorf("%w: 读取归档失败: %v", ErrGitFetchFailed, err)
	}
	if fi.Size() > lim.MaxZipBytes {
		_ = os.Remove(outZipPath)
		return GitExportResult{}, fmt.Errorf("%w: 仓库导出归档 %d 字节超过上限 %d", ErrInvalidArchive, fi.Size(), lim.MaxZipBytes)
	}
	return GitExportResult{
		NormalizedURL: u.String(),
		Ref:           ref,
		Commit:        commit,
		ZipPath:       outZipPath,
	}, nil
}

func fetchBareCommit(ctx context.Context, gitBin, bareDir, repoURL, ref string) (string, error) {
	if _, err := runGit(ctx, gitBin, "init", "--bare", bareDir); err != nil {
		return "", fmt.Errorf("%w: 初始化裸仓库失败: %v", ErrGitFetchFailed, err)
	}
	target := "HEAD"
	fetchTarget := "HEAD"
	if ref != "" {
		fetchTarget = ref
		target = "FETCH_HEAD"
	}

	// 优先浅拉取；遇到不支持 shallow 的 dumb HTTP 仓库自动回退普通拉取。
	_, err := runGit(ctx, gitBin, "--git-dir", bareDir, "fetch", "--no-tags", "--depth=1", "--", repoURL, fetchTarget)
	if err != nil {
		lower := strings.ToLower(err.Error())
		if strings.Contains(lower, "dumb http") || strings.Contains(lower, "shallow") {
			if ref == "" {
				// dumb HTTP 下克隆默认分支后解析 HEAD。
				if cerr := cloneBare(ctx, gitBin, bareDir, repoURL); cerr != nil {
					return "", fmt.Errorf("%w: 拉取仓库失败: %v", ErrGitFetchFailed, cerr)
				}
				target = "HEAD"
			} else {
				if _, ferr := runGit(ctx, gitBin, "--git-dir", bareDir, "fetch", "--no-tags", "--", repoURL, fetchTarget); ferr != nil {
					// 若 ref 为历史 Commit SHA，尝试整库裸克隆后检出该 Commit。
					if cerr := cloneBare(ctx, gitBin, bareDir, repoURL); cerr != nil {
						return "", fmt.Errorf("%w: 拉取引用 %q 失败: %v", ErrGitFetchFailed, ref, ferr)
					}
					target = ref
				}
			}
		} else {
			// 若 ref 是指定历史 Commit 且远端禁止直接 fetch SHA，则尝试非浅裸克隆后校验目标 Commit。
			if ref != "" && isLikelyCommitSHA(ref) {
				if cerr := cloneBare(ctx, gitBin, bareDir, repoURL); cerr != nil {
					return "", fmt.Errorf("%w: 拉取提交 %q 失败: %v", ErrGitFetchFailed, ref, err)
				}
				target = ref
			} else {
				return "", fmt.Errorf("%w: 拉取仓库失败: %v", ErrGitFetchFailed, err)
			}
		}
	} else {
		target = "FETCH_HEAD"
	}

	out, err := runGit(ctx, gitBin, "--git-dir", bareDir, "rev-parse", "--verify", target+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("%w: 无法解析目标提交 %q: %v", ErrGitFetchFailed, ref, err)
	}
	commit := strings.TrimSpace(out)
	if len(commit) != 40 {
		return "", fmt.Errorf("%w: 解析到非预期提交哈希 %q", ErrGitFetchFailed, commit)
	}
	return commit, nil
}

func isLikelyCommitSHA(ref string) bool {
	if len(ref) < 7 || len(ref) > 40 {
		return false
	}
	for _, r := range ref {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')) {
			return false
		}
	}
	return true
}

// cloneBare 删除浅拉取后残留的半初始化裸仓库，整库重新克隆。
func cloneBare(ctx context.Context, gitBin, bareDir, repoURL string) error {
	_ = os.RemoveAll(bareDir)
	_, err := runGit(ctx, gitBin, "clone", "--bare", "--", repoURL, bareDir)
	return err
}

func runGit(ctx context.Context, gitBin string, args ...string) (string, error) {
	nullPath := "/dev/null"
	if runtime.GOOS == "windows" {
		nullPath = "NUL"
	}
	hardened := []string{
		"-c", "core.hooksPath=" + nullPath,
		"-c", "core.symlinks=false",
		"-c", "core.fsmonitor=false",
		"-c", "protocol.allow=never",
		"-c", "protocol.http.allow=always",
		"-c", "protocol.https.allow=always",
	}
	fullArgs := append(hardened, args...)
	cmd := exec.CommandContext(ctx, gitBin, fullArgs...)
	cmd.Env = gitSafeEnv(nullPath)
	token, _ := ctx.Value(githubGitTokenKey{}).(string)
	if token != "" {
		cmd.Env = append(cmd.Env,
			"GIT_CONFIG_COUNT=2",
			"GIT_CONFIG_KEY_0=http.https://github.com/.extraHeader",
			"GIT_CONFIG_VALUE_0=Authorization: Basic "+base64.StdEncoding.EncodeToString([]byte("x-access-token:"+token)),
			"GIT_CONFIG_KEY_1=http.followRedirects",
			"GIT_CONFIG_VALUE_1=false",
		)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if token != "" {
			return "", fmt.Errorf("GitHub Git 命令未完成: %w", err)
		}
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		if len(msg) > 400 {
			cut := 400
			for cut > 0 && !utf8.RuneStart(msg[cut]) {
				cut--
			}
			if cut > 0 {
				if r, sz := utf8.DecodeRuneInString(msg[cut:]); r != utf8.RuneError && cut+sz <= 400 {
					cut += sz
				}
			}
			msg = msg[:cut]
		}
		return "", errors.New(msg)
	}
	return stdout.String(), nil
}

func gitSafeEnv(nullPath string) []string {
	allow := []string{"PATH", "SYSTEMROOT", "COMSPEC", "WINDIR", "TEMP", "TMP", "HOME", "USERPROFILE", "SSL_CERT_FILE", "SSL_CERT_DIR"}
	env := make([]string, 0, len(allow)+4)
	for _, k := range allow {
		if v := os.Getenv(k); v != "" {
			env = append(env, k+"="+v)
		}
	}
	env = append(env,
		"GIT_TERMINAL_PROMPT=0",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL="+nullPath,
		"LC_ALL=C",
	)
	return env
}
