package app

import (
	"archive/zip"
	"encoding/json/v2"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/impself/minisca/internal/store"
	"github.com/impself/minisca/internal/tools"
	"github.com/impself/minisca/internal/workspace"
)

func TestIncrementalAffectedEntrypoints(t *testing.T) {
	var routes strings.Builder
	routes.WriteString("package example\nimport \"net/http\"\nfunc register() {\n")
	for i := range tools.MaxAttackSurfaceLimit + 1 {
		fmt.Fprintf(&routes, "http.HandleFunc(\"/page/%d\", handler)\n", i)
	}
	routes.WriteString("}\n")
	many := routes.String()
	one := "package example\nimport \"net/http\"\nfunc register() { http.HandleFunc(\"/changed\", handler) }\n"
	_, base := publishIncrementalTestSnapshot(t, map[string]string{
		"a_routes.go":    many,
		"private/old.go": one,
	})
	for _, tc := range []struct {
		name, path, source, status string
		count                      int
	}{
		{"unchanged_routes_do_not_count", "z_routes.go", one, "complete", 1},
		{"changed_routes_truncated", "z_routes.go", many, "truncated", tools.MaxAttackSurfaceLimit},
		{"denied_changed_file", "private/new.go", one, "incomplete", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, head := publishIncrementalTestSnapshot(t, map[string]string{
				"a_routes.go":    many,
				"private/old.go": one,
				tc.path:          tc.source,
			})
			diff, _, err := buildIncrementalDiff(t.Context(), store.Task{ID: "base"}, base.Files, head, dir, "", []string{"private"})
			if err != nil {
				t.Fatal(err)
			}
			if len(diff.AffectedEntrypoints) != tc.count {
				t.Fatalf("受影响入口数量为 %d，期望 %d", len(diff.AffectedEntrypoints), tc.count)
			}
			for _, entry := range diff.AffectedEntrypoints {
				if entry.Path != tc.path {
					t.Fatalf("受影响入口来自 %s，期望 %s", entry.Path, tc.path)
				}
			}
			raw, err := json.Marshal(diff)
			if err != nil {
				t.Fatal(err)
			}
			var saved struct {
				Status string `json:"affected_entrypoints_status"`
			}
			if err := json.Unmarshal(raw, &saved); err != nil {
				t.Fatal(err)
			}
			if saved.Status != tc.status {
				t.Fatalf("入口清单状态为 %q，期望 %q", saved.Status, tc.status)
			}
		})
	}
}

func publishIncrementalTestSnapshot(t *testing.T, files map[string]string) (string, *workspace.Snapshot) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "source.zip")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(file)
	for name, source := range files {
		entry, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(entry, source); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	taskDir := filepath.Join(dir, "task")
	snap, err := publishSnapshot(path, taskDir)
	if err != nil {
		t.Fatal(err)
	}
	return taskDir, snap
}
