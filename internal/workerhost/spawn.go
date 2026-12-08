package workerhost

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// spawnPython 构造命令、建立三条管道并启动进程；进程树挂接失败时终止已启动的进程并清理管道。
func spawnPython(cfg Config) (cmd *exec.Cmd, stdin io.WriteCloser, stdout, stderr io.ReadCloser, procTree *processTree, err error) {
	args := cfg.Args
	if args == nil {
		args = []string{"-m", "minisca_agent"}
	}
	pythonPath := cfg.PythonPath
	// 含路径分隔符的相对解释器路径在设置 cmd.Dir 后会被 Go/Windows 相对 WorkDir 解析导致找不到文件，
	// 这里统一相对当前工作目录转为绝对路径。
	if strings.ContainsAny(pythonPath, `/\`) && !filepath.IsAbs(pythonPath) {
		absPython, err := filepath.Abs(pythonPath)
		if err != nil {
			return nil, nil, nil, nil, nil, fmt.Errorf("workerhost: resolve python path: %w", err)
		}
		pythonPath = absPython
	}
	workDir := cfg.WorkDir
	if workDir != "" {
		if absDir, err := filepath.Abs(workDir); err == nil {
			workDir = absDir
		}
		if err := os.MkdirAll(workDir, 0o755); err != nil {
			return nil, nil, nil, nil, nil, fmt.Errorf("workerhost: prepare work dir: %w", err)
		}
	}
	cmd = exec.Command(pythonPath, args...)
	cmd.Dir = workDir
	prepareCommand(cmd)
	// 环境变量白名单：Python 只取得运行必需项，数据库凭据与供应商密钥
	// 不进入子进程环境（的真实权限机制之一）。
	cmd.Env = whitelistedEnv()
	stdin, err = cmd.StdinPipe()
	if err != nil {
		return nil, nil, nil, nil, nil, fmt.Errorf("workerhost: stdin pipe: %w", err)
	}
	stdout, err = cmd.StdoutPipe()
	if err != nil {
		return nil, nil, nil, nil, nil, fmt.Errorf("workerhost: stdout pipe: %w", err)
	}
	stderr, err = cmd.StderrPipe()
	if err != nil {
		return nil, nil, nil, nil, nil, fmt.Errorf("workerhost: stderr pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return nil, nil, nil, nil, nil, fmt.Errorf("workerhost: start python: %w", err)
	}
	procTree, err = attachProcessTree(cmd)
	if err != nil {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
		_ = stdout.Close()
		_ = stderr.Close()
		_ = stdin.Close()
		return nil, nil, nil, nil, nil, fmt.Errorf("workerhost: attach process tree: %w", err)
	}
	return cmd, stdin, stdout, stderr, procTree, nil
}

// whitelistedEnv 返回 Python 子进程允许的环境变量；Windows 运行必需
// 的系统项之外全部剔除。
func whitelistedEnv() []string {
	// PYTHONUTF8=1 强制子进程标准流使用 UTF-8：Windows 默认按系统代码页
	// 编码 stdout，协议消息里的中文会变成 GBK 字节。
	env := []string{"PYTHONUTF8=1"}
	for _, key := range []string{"PATH", "SystemRoot", "windir", "TEMP", "TMP", "APPDATA", "LOCALAPPDATA", "COMSPEC"} {
		if v, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+v)
		}
	}
	return env
}
