package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"uuid"

	"github.com/impself/minisca/internal/app"
	"github.com/impself/minisca/internal/config"
	"github.com/impself/minisca/internal/store"
)

var errUsage = errors.New("命令参数无效")

// connectService 按已加载的配置连接数据库并建立应用服务；调用方负责 st.Close()。
// 信号注册、连接超时与模型装配因命令而异，留在各自命令里。
func connectService(ctx context.Context, cfg config.Config) (*store.Store, *app.Service, error) {
	st, err := store.Connect(ctx, cfg.ResolveDSN())
	if err != nil {
		return nil, nil, err
	}
	return st, &app.Service{Store: st, DataDir: "data"}, nil
}

// cliCommand 是帮助系统的单一事实源：解析与帮助共用同一个 FlagSet 构造函数。
// newFlags 为 nil 表示该命令没有可选参数。
type cliCommand struct {
	path     string
	summary  string
	newFlags func() *flag.FlagSet
}

// commands 列出全部命令。在函数内构建：各命令的 FlagSet 构造函数定义在别的文件里，
// 不能在 main.go 的包级变量初始化阶段引用。
func commands() []cliCommand {
	// 构造函数同时返回参数值，登记帮助时只取 FlagSet；解析与帮助调用的是同一个构造函数。
	return []cliCommand{
		{"review run", "经 WorkerHost 启动 Python Agent 审查并保存报告", flagSetOf(newReviewRunFlagSet)},
		{"review show", "导出报告、读取记录和调用用量", nil},
		{"serve", "启动本地 Web 服务", flagSetOf(newServeFlagSet)},
		{"model-gateway", "启动供隔离 Worker 使用的受控内网模型转发网关", flagSetOf(newModelGatewayFlagSet)},
		{"agent check", "验证 JSONL 握手；指定任务时验证只读工具", flagSetOf(newAgentCheckFlagSet)},
		{"worker", "启动消费 ScanFlow 队列的常驻 Worker", flagSetOf(newWorkerFlagSet)},
		{"worker submit-probe", "提交固定阶段的源码读取诊断，不调用模型", nil},
		{"worker submit-review", "对指定源码区间执行独立模型可靠性复核", nil},
		{"worker retry", "重新投递 work.ready 中已归档的消息", nil},
		{"llm test", "测试模型连通性（真实调用一次）", nil},
		{"db migrate", "执行未应用的数据库迁移", nil},
		{"task create", "导入源码 ZIP 或受控 Git 仓库并创建任务", flagSetOf(newTaskCreateFlagSet)},
		{"task list", "列出全部任务与导入状态", nil},
		{"task show", "查询任务详情与快照源码", flagSetOf(newTaskShowFlagSet)},
		{"help", "显示本帮助", nil},
	}
}

// flagSetOf 把“返回 FlagSet 和参数值”的构造函数适配成帮助登记所需的形状。
func flagSetOf[T any](newFlags func() (*flag.FlagSet, T)) func() *flag.FlagSet {
	return func() *flag.FlagSet {
		fs, _ := newFlags()
		return fs
	}
}

// writeUsage 输出紧凑的全局帮助：每个命令一行，完整参数用 <命令> -h 查看。
func writeUsage(w io.Writer) {
	fmt.Fprintln(w, "minisca - 多 Agent 代码审计内核")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "用法:")
	fmt.Fprintln(w, "  minisca <command> [args]")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "命令:")
	for _, c := range commands() {
		fmt.Fprintf(w, "  %-22s %s\n", c.path, c.summary)
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "运行 minisca <command> -h 查看完整参数。")
}

// newCommandFlagSet 建命令参数集。默认输出接到 io.Discard：flag 包遇到 -h 会自行打印一份
// 参数表，这里由 writeCommandUsage 统一输出，避免同一份参数打印两遍。
func newCommandFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return fs
}

// writeCommandUsage 输出单个命令的完整参数说明，内容直接来自解析所用的 FlagSet。
func writeCommandUsage(w io.Writer, c cliCommand) {
	fmt.Fprintf(w, "用法:\n  minisca %s [args]\n\n%s\n", c.path, c.summary)
	if c.newFlags == nil {
		fmt.Fprintln(w, "该命令没有可选参数。")
		return
	}
	fs := c.newFlags()
	fs.SetOutput(w)
	fmt.Fprintln(w, "参数:")
	fs.PrintDefaults()
}

func main() {
	err := run(os.Args[1:])
	if err == nil {
		return
	}
	fmt.Fprintln(os.Stderr, err)
	if errors.Is(err, errUsage) {
		writeUsage(os.Stderr)
		os.Exit(2)
	}
	os.Exit(1)
}

// printCommandHelp 供各命令在 fs.Parse 返回 flag.ErrHelp 时调用：只打印该命令的完整
// 参数说明并返回 nil，不再追加全局帮助。
func printCommandHelp(path string) error {
	c, ok := findCommand(path)
	if !ok {
		return fmt.Errorf("命令 %q 未登记", path)
	}
	writeCommandUsage(os.Stderr, c)
	return nil
}

// findCommand 按路径取命令定义，找不到返回 false。
func findCommand(path string) (cliCommand, bool) {
	for _, c := range commands() {
		if c.path == path {
			return c, true
		}
	}
	return cliCommand{}, false
}

func run(args []string) error {
	if len(args) == 0 {
		return errUsage
	}
	switch args[0] {
	case "review":
		return reviewCommand(args[1:])
	case "llm":
		if len(args) == 2 && args[1] == "test" {
			return runLLMTest()
		}
	case "db":
		if len(args) == 2 && args[1] == "migrate" {
			return runDBMigrate()
		}
	case "agent":
		if len(args) >= 2 && args[1] == "check" {
			return runAgentCheck(args[2:])
		}
	case "serve":
		return runServe(args[1:])
	case "model-gateway":
		return runModelGateway(args[1:])
	case "worker":
		if len(args) == 3 && args[1] == "retry" {
			return runWorkerRetry(args[2])
		}
		if len(args) == 3 && args[1] == "submit-probe" {
			return runWorkerSubmit(args[2], nil)
		}
		if len(args) >= 4 && args[1] == "submit-review" {
			targets, err := parseReviewTargets(args[3:])
			if err != nil {
				return err
			}
			return runWorkerSubmit(args[2], targets)
		}
		return workerCommand(args[1:])
	case "task":
		if len(args) >= 2 {
			switch args[1] {
			case "create":
				return runTaskCreate(args[2:])
			case "list":
				if len(args) == 2 {
					return runTaskList()
				}
			case "show":
				if len(args) >= 2 {
					return runTaskShow(args[2:])
				}
			}
		}
	case "help":
		if len(args) == 1 {
			writeUsage(os.Stdout)
			return nil
		}
	}
	return errUsage
}

func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n]) + "..."
	}
	return s
}

func isUUIDText(s string) bool {
	if len(s) != 36 {
		return false
	}
	_, err := uuid.Parse(s)
	return err == nil
}
