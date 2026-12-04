package app

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// DefaultPythonPath 返回当前平台下 uv 虚拟环境的默认 Python 解释器路径；
// 设置 MINISCA_PYTHON 时优先使用指定路径。
func DefaultPythonPath() string {
	if p := strings.TrimSpace(os.Getenv("MINISCA_PYTHON")); p != "" {
		return p
	}
	if runtime.GOOS == "windows" {
		return filepath.Join("agent", ".venv", "Scripts", "python.exe")
	}
	return filepath.Join("agent", ".venv", "bin", "python")
}
