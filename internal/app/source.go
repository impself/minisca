package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/impself/minisca/internal/store"
	"github.com/impself/minisca/internal/tools"
)

// SourceTools 打开任务快照并返回正式源码查询服务。范围由调用方给定：
// CLI 从参数构造，HTTP 与 WorkerHost 随运行状态构造。
func (s *Service) SourceTools(ctx context.Context, taskID string, scope tools.Scope) (*tools.Service, error) {
	details, err := s.TaskDetails(ctx, taskID)
	if err != nil {
		return nil, err
	}
	coveragePath := TaskCoveragePath(s.DataDir, taskID)
	return s.openSourceTools(details, scope, coveragePath)
}

// TaskCoveragePath 返回任务级覆盖产物的路径；源码工具与 CLI 导出报告共用同一布局。
func TaskCoveragePath(dataDir, taskID string) string {
	return filepath.Join(dataDir, "tasks", taskID, "coverage.json")
}

// effectiveScope 返回实际生效的读取范围：任务记录的分析对象优先，禁读为任务禁读
// 与调用方追加禁读的合并。源码工具与报告保存入口核对候选位置共用这一条规则。
func effectiveScope(task store.Task, scope tools.Scope) tools.Scope {
	if len(task.AnalyzePaths) > 0 {
		scope.Analyze = task.AnalyzePaths
	}
	scope.DenyRead = slices.Concat(task.DenyReadPaths, scope.DenyRead)
	return scope
}

func (s *Service) openSourceTools(details TaskDetails, scope tools.Scope, coveragePath string) (*tools.Service, error) {
	if details.Task.ImportStatus != "ready" || details.Task.SourcePath == nil {
		return nil, fmt.Errorf("任务 %s 的源码尚未就绪", details.Task.ID)
	}
	scope = effectiveScope(details.Task, scope)
	root, err := os.OpenRoot(filepath.FromSlash(*details.Task.SourcePath))
	if err != nil {
		return nil, err
	}
	service, err := tools.NewService(root, details.Files, scope, coveragePath)
	if err != nil {
		_ = root.Close()
		return nil, err
	}
	if details.Task.SourceDigest != nil && *details.Task.SourceDigest != "" {
		service.WithSharedCache(s.toolsCache(), *details.Task.SourceDigest)
	}
	return service, nil
}
