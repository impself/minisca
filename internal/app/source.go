package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/impself/minisca/internal/tools"
)

// SourceTools 打开任务快照并返回正式源码查询服务。范围由调用方给定：
// CLI 从参数构造，HTTP 与 WorkerHost 随运行状态构造。
func (s *Service) SourceTools(ctx context.Context, taskID string, scope tools.Scope) (*tools.Service, error) {
	details, err := s.TaskDetails(ctx, taskID)
	if err != nil {
		return nil, err
	}
	if details.Task.ImportStatus != "ready" || details.Task.SourcePath == nil {
		return nil, fmt.Errorf("任务 %s 的源码尚未就绪", taskID)
	}
	if len(details.Task.AnalyzePaths) > 0 {
		scope.Analyze = details.Task.AnalyzePaths
	}
	scope.DenyRead = slices.Concat(details.Task.DenyReadPaths, scope.DenyRead)
	root, err := os.OpenRoot(filepath.FromSlash(*details.Task.SourcePath))
	if err != nil {
		return nil, err
	}
	// 读取记录随任务目录持久化：查询工具的覆盖跨进程累积。
	coveragePath := filepath.Join(s.DataDir, "tasks", taskID, "coverage.json")
	service, err := tools.NewService(root, details.Files, scope, coveragePath)
	if err != nil {
		_ = root.Close()
		return nil, err
	}
	return service, nil
}
