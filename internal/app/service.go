package app

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"

	"github.com/impself/minisca/internal/config"
	"github.com/impself/minisca/internal/llm"
	"github.com/impself/minisca/internal/store"
	"github.com/impself/minisca/internal/tools"
)

type Service struct {
	Store   *store.Store
	DataDir string
	// LLM 非 nil 且运行绑定 run 时，模型请求经真实供应商发送。
	LLM *llm.Client
	// ModelName 是运行记录登记的模型名（未配置时用 auto-run 占位）。
	ModelName string
	// LLMConfig 是解析后的基础配置；APIKey 只在内存中，按 profile 构造
	// 客户端时仍取自这里，不写入数据库或日志。
	LLMConfig config.LLMConfig
	// ForceGatewayLLM 为 true 时（隔离 Worker 容器模式），固定使用预设内网
	// 模型网关客户端，不查询数据库 model_profiles，避免读入真实供应商密钥或
	// 尝试直连被隔离网阻断的外部地址。
	ForceGatewayLLM bool
	// autoRun 开启时，导入成功后自动创建运行并经 WorkerHost 执行
	// Python Agent；scanFlow 同时开启时则入队到 V3 ScanFlow 交由独立 Worker 并行执行。
	autoRun  bool
	scanFlow bool
	// thinking 缓存各会话当前在途模型调用的思考文本，供 SSE 实时推送。
	thinking liveThinkingHub
	// runCancels 记录本进程内在途运行的控制项：取消函数供手动中止立即停止在途
	// 请求与子进程；pause 置位后，该运行的下一次模型请求不再发送并按暂停收尾。
	runCancels struct {
		mu sync.Mutex
		m  map[string]*runControl
	}
	// agentCancels 记录各通用会话在途模型调用的取消函数，供手动停止生成。
	agentCancels struct {
		mu sync.Mutex
		m  map[string]context.CancelFunc
	}
	// ToolsCache 可选外部注入进程级快照只读共享缓存；未设置时按需懒初始化默认有界缓存。
	ToolsCache        *tools.SharedCache
	toolsCacheOnce    sync.Once
	defaultToolsCache *tools.SharedCache
	// runWg 跟踪后台异步执行的审查任务，供服务优雅退出时等待进程回收。
	runWg sync.WaitGroup
}

func (s *Service) toolsCache() *tools.SharedCache {
	if s.ToolsCache != nil {
		return s.ToolsCache
	}
	s.toolsCacheOnce.Do(func() {
		s.defaultToolsCache = tools.NewSharedCache(tools.SharedCacheConfig{})
	})
	return s.defaultToolsCache
}

// ErrRunNotRunning 表示目标运行未处于 running 状态，不能执行手动中止。
var ErrRunNotRunning = errors.New("run is not running")

type runControl struct {
	cancel context.CancelFunc
	pause  atomic.Bool
}

func (s *Service) registerRunCancel(runID string, cancel context.CancelFunc) {
	s.runCancels.mu.Lock()
	if s.runCancels.m == nil {
		s.runCancels.m = make(map[string]*runControl)
	}
	s.runCancels.m[runID] = &runControl{cancel: cancel}
	s.runCancels.mu.Unlock()
}

func (s *Service) unregisterRunCancel(runID string) {
	s.runCancels.mu.Lock()
	delete(s.runCancels.m, runID)
	s.runCancels.mu.Unlock()
}

func (s *Service) triggerRunCancel(runID string) {
	s.runCancels.mu.Lock()
	ctrl := s.runCancels.m[runID]
	delete(s.runCancels.m, runID)
	s.runCancels.mu.Unlock()
	if ctrl != nil {
		ctrl.cancel()
	}
}

// Shutdown 取消本进程内所有在途审查与通用对话调用，并在 ctx 期限内等待后台任务回收子进程。
func (s *Service) Shutdown(ctx context.Context) {
	s.runCancels.mu.Lock()
	var runCancels []context.CancelFunc
	for id, ctrl := range s.runCancels.m {
		if ctrl != nil {
			runCancels = append(runCancels, ctrl.cancel)
		}
		delete(s.runCancels.m, id)
	}
	s.runCancels.mu.Unlock()
	for _, cancel := range runCancels {
		cancel()
	}

	s.agentCancels.mu.Lock()
	var agentCancels []context.CancelFunc
	for id, cancel := range s.agentCancels.m {
		if cancel != nil {
			agentCancels = append(agentCancels, cancel)
		}
		delete(s.agentCancels.m, id)
	}
	s.agentCancels.mu.Unlock()
	for _, cancel := range agentCancels {
		cancel()
	}

	done := make(chan struct{})
	go func() {
		s.runWg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

func (s *Service) goRun(fn func()) {
	s.runWg.Add(1)
	go func() {
		defer s.runWg.Done()
		fn()
	}()
}

func (s *Service) runControlOf(runID string) *runControl {
	s.runCancels.mu.Lock()
	defer s.runCancels.mu.Unlock()
	return s.runCancels.m[runID]
}

// PauseRun 请求暂停正在运行的审查：当前轮次跑完后不再发送模型请求，已读源码
// 与调查记录经检查点保留，之后可以不追加预算继续。暂停在下一次模型请求
// 生效并随后落库，这里只登记意图，不等待。
func (s *Service) PauseRun(ctx context.Context, taskID, runID string) error {
	if _, err := s.TaskDetails(ctx, taskID); err != nil {
		return err
	}
	run, err := s.Store.GetRun(ctx, taskID, runID)
	if err != nil {
		return err
	}
	// 运行必须是 running 且由本进程执行：重启后残留的 running 记录没有可暂停的进程。
	ctrl := s.runControlOf(runID)
	if run.Status != "running" || ctrl == nil {
		return ErrRunNotRunning
	}
	ctrl.pause.Store(true)
	return nil
}

// SetAutoRun 开启导入后自动执行。
func (s *Service) SetAutoRun(on bool) { s.autoRun = on }

// SetScanFlowMode 开启 ScanFlow 引擎模式：导入与续审原子创建运行与 plan 工作项，
// 默认由进程内 PostgreSQL Worker 池并发执行，或在 --external-worker 模式下经 Redis/Asynq 派发给独立 Worker。
func (s *Service) SetScanFlowMode(on bool) { s.scanFlow = on }

// ScanFlowMode 返回当前服务是否使用 ScanFlow 队列执行。
func (s *Service) ScanFlowMode() bool { return s.scanFlow }
