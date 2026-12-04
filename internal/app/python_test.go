package app

import (
	"path/filepath"
	"runtime"
	"testing"
)

func TestDefaultPythonPath(t *testing.T) {
	t.Setenv("MINISCA_PYTHON", "")
	got := DefaultPythonPath()
	want := filepath.Join("agent", ".venv", "bin", "python")
	if runtime.GOOS == "windows" {
		want = filepath.Join("agent", ".venv", "Scripts", "python.exe")
	}
	if got != want {
		t.Fatalf("DefaultPythonPath() = %q, want %q", got, want)
	}

	custom := filepath.Join("custom", "venv", "python")
	t.Setenv("MINISCA_PYTHON", "  "+custom+"  ")
	if got := DefaultPythonPath(); got != custom {
		t.Fatalf("DefaultPythonPath() with env = %q, want %q", got, custom)
	}
}
