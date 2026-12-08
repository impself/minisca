package workerhost

import (
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// TestStartResolvesRelativePythonPathAgainstCwd 验证传入相对路径 PythonPath（如 agent/.venv/...）
// 与独立相对 WorkDir（甚至尚未创建的目录）时，Windows/Linux 均可正常解析并完成握手。
func TestStartResolvesRelativePythonPathAgainstCwd(t *testing.T) {
	t.Chdir("../..")
	relPython := filepath.Join("agent", ".venv", "bin", "python")
	if runtime.GOOS == "windows" {
		relPython = filepath.Join("agent", ".venv", "Scripts", "python.exe")
	}
	workDir := filepath.Join(t.TempDir(), "nested-agent-work")

	host, err := Start(t.Context(), Config{
		PythonPath:   relPython,
		WorkDir:      workDir,
		StartTimeout: 10 * time.Second,
	}, "exec-rel", "scan-rel", "snap-rel", "check", "", "", nil)
	if err != nil {
		t.Fatalf("Start with relative PythonPath=%q WorkDir=%q failed: %v", relPython, workDir, err)
	}
	defer host.Close()
}
