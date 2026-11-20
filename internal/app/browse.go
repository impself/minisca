package app

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	"github.com/impself/minisca/internal/tools"
	"github.com/impself/minisca/internal/workspace"
)

// SnapshotFiles 返回任务快照的文件清单（浏览用，只读持久数据）。
func (s *Service) SnapshotFiles(ctx context.Context, taskID string) ([]workspace.FileEntry, error) {
	details, err := s.TaskDetails(ctx, taskID)
	if err != nil {
		return nil, err
	}
	if details.Task.ImportStatus != "ready" {
		return nil, fmt.Errorf("%w: %s", ErrTaskNotReady, taskID)
	}
	scope := tools.Scope{DenyRead: details.Task.DenyReadPaths}
	return slices.DeleteFunc(details.Files, func(file workspace.FileEntry) bool {
		allowed, _ := scope.ReadAccess(file.Path)
		return !allowed
	}), nil
}

// BrowseFile 只读浏览快照文件内容：按清单定位、整读并按行返回。
// 不经 tools.Service，因此不写入覆盖与证据记录——浏览不是调查行为。
func (s *Service) BrowseFile(ctx context.Context, taskID, path string) ([]string, error) {
	details, err := s.TaskDetails(ctx, taskID)
	if err != nil {
		return nil, err
	}
	if details.Task.ImportStatus != "ready" || details.Task.SourcePath == nil {
		return nil, fmt.Errorf("%w: %s", ErrTaskNotReady, taskID)
	}
	scope := tools.Scope{DenyRead: details.Task.DenyReadPaths}
	if allowed, _ := scope.ReadAccess(path); !allowed {
		return nil, os.ErrNotExist
	}
	known := false
	for _, f := range details.Files {
		if f.Path == path {
			known = true
			break
		}
	}
	if !known {
		return nil, os.ErrNotExist
	}
	root, err := os.OpenRoot(filepath.FromSlash(*details.Task.SourcePath))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	file, err := root.Open(filepath.FromSlash(path))
	if err != nil {
		return nil, err
	}
	defer file.Close()
	raw, err := io.ReadAll(file)
	if err != nil {
		return nil, err
	}
	return splitLines(string(raw)), nil
}

// splitLines 按 \n 拆分并去除 \r，与工具读取的行语义一致。
func splitLines(text string) []string {
	if text == "" {
		return []string{}
	}
	if last := len(text) - 1; text[last] == '\n' {
		text = text[:last]
	}
	out := []string{}
	start := 0
	for i := 0; i < len(text); i++ {
		if text[i] == '\n' {
			line := text[start:i]
			if len(line) > 0 && line[len(line)-1] == '\r' {
				line = line[:len(line)-1]
			}
			out = append(out, line)
			start = i + 1
		}
	}
	last := text[start:]
	if len(last) > 0 && last[len(last)-1] == '\r' {
		last = last[:len(last)-1]
	}
	return append(out, last)
}
