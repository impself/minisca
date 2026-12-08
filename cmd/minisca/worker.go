package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"uuid"

	"github.com/hibiken/asynq"
	"github.com/impself/minisca/internal/app"
	"github.com/impself/minisca/internal/config"
	"github.com/impself/minisca/internal/llm"
	"github.com/impself/minisca/internal/scanflow"
	"github.com/impself/minisca/internal/workerhost"
)

type workerFlags struct {
	id     *string
	python *string
}

// newWorkerFlagSet 构造 worker 的参数集；解析与帮助输出共用。
func newWorkerFlagSet() (*flag.FlagSet, *workerFlags) {
	fs := newCommandFlagSet("worker")
	f := &workerFlags{
		id:     fs.String("id", "", "Worker 编号，默认生成唯一编号"),
		python: fs.String("python", app.DefaultPythonPath(), "uv 环境的固定 Python 解释器"),
	}
	return fs, f
}

func workerCommand(args []string) error {
	fs, fl := newWorkerFlagSet()
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return printCommandHelp("worker")
		}
		return fmt.Errorf("%w: %w", errUsage, err)
	}
	if fs.NArg() != 0 {
		return errUsage
	}

	cfg, err := config.Load()
	if err != nil {
		return err
	}
	addr, err := cfg.ResolveRedisAddr()
	if err != nil {
		return err
	}
	hostCfg, err := resolveWorkerHostConfig(*fl.python)
	if err != nil {
		return err
	}
	interpreter := hostCfg.PythonPath
	workDir := hostCfg.WorkDir

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	connectCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	st, svc, err := connectService(connectCtx, cfg)
	if err != nil {
		return err
	}
	defer st.Close()
	cancel()
	ownerID := strings.TrimSpace(*fl.id)
	if ownerID == "" {
		ownerID = uuid.NewV7().String()
	}
	if err := configureWorkerLLM(svc, cfg); err != nil {
		return err
	}
	hostConfig := workerhost.Config{
		PythonPath: interpreter, WorkDir: workDir,
		StartTimeout: 30 * time.Second, RequestTimeout: 60 * time.Second,
	}
	return scanflow.RunWorker(ctx, st.Pool(), asynq.RedisClientOpt{Addr: addr}, ownerID,
		func(ctx context.Context, lease scanflow.Lease) (scanflow.Execution, error) {
			return svc.ExecuteScanFlowWork(ctx, lease, hostConfig)
		})
}

func configureWorkerLLM(svc *app.Service, cfg config.Config) error {
	mode := strings.ToLower(strings.TrimSpace(os.Getenv("MINISCA_LLM_MODE")))
	gatewayURL := strings.TrimSpace(os.Getenv("MINISCA_MODEL_GATEWAY_URL"))
	if mode == "" && gatewayURL != "" {
		mode = "gateway"
	}
	switch mode {
	case "disabled":
		// 默认容器隔离模式：严禁读取数据库 model_profiles，显式拒绝一切模型调用。
		svc.ForceGatewayLLM = true
		svc.LLM = nil
		svc.ModelName = ""
		return nil
	case "gateway":
		if gatewayURL == "" {
			return errors.New("MINISCA_LLM_MODE=gateway 时必须设置 MINISCA_MODEL_GATEWAY_URL")
		}
		token := strings.TrimSpace(os.Getenv("MINISCA_GATEWAY_TOKEN"))
		if token == "" {
			return errors.New("设置 MINISCA_MODEL_GATEWAY_URL 时必须同时提供 MINISCA_GATEWAY_TOKEN")
		}
		timeout := 0
		if raw := strings.TrimSpace(os.Getenv("MINISCA_TIMEOUT_SECONDS")); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 0 {
				return fmt.Errorf("MINISCA_TIMEOUT_SECONDS 必须为非负整数，收到 %q", raw)
			}
			timeout = n
		}
		gwCfg := config.LLMConfig{
			BaseURL: gatewayURL,
			APIKey:  token,
			Model:   "gateway",
			Timeout: timeout,
		}
		svc.LLMConfig = gwCfg
		svc.LLM = llm.New(gwCfg)
		svc.ModelName = ""
		svc.ForceGatewayLLM = true
		return nil
	case "":
		if llmCfg, err := cfg.ResolveLLM(); err == nil {
			svc.LLMConfig, svc.LLM, svc.ModelName = llmCfg, llm.New(llmCfg), llmCfg.Model
		}
		return nil
	default:
		return fmt.Errorf("不支持的 MINISCA_LLM_MODE=%q（仅支持 disabled 或 gateway）", mode)
	}
}

func parseReviewTargets(args []string) ([]app.SourceReviewTarget, error) {
	targets := make([]app.SourceReviewTarget, 0, len(args))
	for _, arg := range args {
		prefix, endText, hasEnd := strings.CutLast(arg, ":")
		path, startText, hasStart := strings.CutLast(prefix, ":")
		start, startErr := strconv.Atoi(startText)
		end, endErr := strconv.Atoi(endText)
		if !hasStart || !hasEnd || path == "" || startErr != nil || endErr != nil {
			return nil, fmt.Errorf("%w: 源码区间应为 路径:起始行:结束行", errUsage)
		}
		targets = append(targets, app.SourceReviewTarget{Path: path, Start: start, End: end})
	}
	return targets, nil
}

func runWorkerSubmit(taskID string, targets []app.SourceReviewTarget) error {
	id, err := uuid.Parse(taskID)
	if err != nil {
		return errUsage
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st, svc, err := connectService(ctx, cfg)
	if err != nil {
		return err
	}
	defer st.Close()
	var runID string
	if targets == nil {
		runID, err = svc.StartSourceProbe(ctx, id.String())
	} else {
		runID, err = svc.StartSourceReview(ctx, id.String(), targets)
	}
	if err != nil {
		return err
	}
	fmt.Println(runID)
	return nil
}

// resolveWorkerHostConfig 将相对 Python 解释器路径转为绝对路径、核对文件存在并确保工作目录就绪，
// 避免设置 cmd.Dir 后 Windows/Go 相对工作目录查找解释器失败。
func resolveWorkerHostConfig(pythonPath string) (workerhost.Config, error) {
	interpreter, err := filepath.Abs(pythonPath)
	if err != nil {
		return workerhost.Config{}, err
	}
	if info, err := os.Stat(interpreter); err != nil {
		return workerhost.Config{}, fmt.Errorf("检查 Python 解释器: %w", err)
	} else if !info.Mode().IsRegular() {
		return workerhost.Config{}, fmt.Errorf("Python 解释器路径必须指向文件: %s", interpreter)
	}
	workDir, err := filepath.Abs(filepath.Join("data", "agent-work"))
	if err != nil {
		return workerhost.Config{}, err
	}
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		return workerhost.Config{}, err
	}
	return workerhost.Config{
		PythonPath:   interpreter,
		WorkDir:      workDir,
		StartTimeout: 30 * time.Second,
	}, nil
}
