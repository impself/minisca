package main

import (
	"context"
	jsonv1 "encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/impself/minisca/internal/app"
	"github.com/impself/minisca/internal/config"
	"github.com/impself/minisca/internal/store"
	"github.com/impself/minisca/internal/tools"
)

// --symbols、--semgrep 和 --attack-surface 可搭配 --file 限定查询路径。
func runTaskShow(args []string) error {
	if len(args) < 1 || !isUUIDText(args[0]) {
		return fmt.Errorf("%w: 需要 task show <任务编号> [查询参数]", errUsage)
	}
	id := args[0]
	fs := flag.NewFlagSet("task show", flag.ContinueOnError)
	var (
		tree       = fs.Bool("tree", false, "列出分页目录")
		prefix     = fs.String("prefix", "", "tree 的目录前缀过滤")
		limit      = fs.Int("limit", 20, "单页条数")
		offset     = fs.Int("offset", 0, "tree 起始位置")
		search     = fs.String("search", "", "文本检索")
		fromPath   = fs.String("from-path", "", "检索继续的文件")
		fromLine   = fs.Int("from-line", 0, "检索继续的行")
		file       = fs.String("file", "", "读取或筛选的快照内路径")
		startLine  = fs.Int("start-line", 1, "起始行")
		endLine    = fs.Int("end-line", 0, "结束行；0 表示读到单次上限")
		coverage   = fs.Bool("coverage", false, "输出覆盖报告")
		symbols    = fs.Bool("symbols", false, "Tree-sitter 结构导航")
		symbol     = fs.String("symbol", "", "按精确符号名过滤")
		symbolMode = fs.String("symbol-mode", "all", "导航角色：all|definitions|references")
		semgrep    = fs.Bool("semgrep", false, "Semgrep 固定本地规则扫描")
		rulesDir   = fs.String("rules-dir", "", "Semgrep 自定义本地规则目录（仅配合 --semgrep）")
		surface    = fs.Bool("attack-surface", false, "以 JSON 输出 HTTP 与命令行入口清单")
		asJSON     = fs.Bool("json", false, "以 JSON 输出 --semgrep 规则扫描结果")
		focus      = fs.String("focus", "", "审查重点（不改变读取范围）")
		analyze    []string
		denyRead   []string
	)
	fs.Func("analyze", "限定分析对象（目录或文件，可重复）", func(p string) error { analyze = append(analyze, p); return nil })
	fs.Func("deny-read", "明确禁止读取的目录或文件（可重复）", func(p string) error { denyRead = append(denyRead, p); return nil })
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	readMode := *file != "" && !*symbols && !*semgrep && !*surface
	actions := countTrue(*tree, *search != "", readMode, *coverage, *symbols, *semgrep, *surface)
	if actions > 1 {
		return fmt.Errorf("%w: 一次只能执行一种源码查询", errUsage)
	}
	if *asJSON && !*semgrep {
		return fmt.Errorf("%w: --json 仅支持配合 --semgrep 使用", errUsage)
	}
	if *rulesDir != "" && !*semgrep {
		return fmt.Errorf("%w: --rules-dir 仅支持配合 --semgrep 使用", errUsage)
	}
	if *surface && (*limit < 1 || *limit > tools.MaxAttackSurfaceLimit) {
		return fmt.Errorf("%w: --attack-surface 的 limit 必须在 1–%d 之间", errUsage, tools.MaxAttackSurfaceLimit)
	}

	cfg, err := config.Load()
	if err != nil {
		return err
	}
	ctx := context.Background()
	st, err := store.Connect(ctx, cfg.ResolveDSN())
	if err != nil {
		return err
	}
	defer st.Close()
	service := app.Service{Store: st, DataDir: "data"}

	// 详情视图不依赖快照读取，保持原有输出。
	if actions == 0 {
		return printTaskDetails(ctx, &service, id)
	}

	svc, err := service.SourceTools(ctx, id, tools.Scope{Focus: *focus, Analyze: analyze, DenyRead: denyRead})
	if err != nil {
		return err
	}
	defer svc.Close()
	switch {
	case *tree:
		return printTree(svc, *prefix, *offset, *limit)
	case *search != "":
		return printSearch(svc, *search, *fromPath, *fromLine, *limit)
	case *symbols:
		return printSymbols(svc, tools.SymbolsQuery{Path: *file, Symbol: *symbol, Mode: *symbolMode, Limit: *limit})
	case *semgrep:
		return printSemgrep(ctx, svc, tools.SemgrepOptions{Path: *file, Limit: *limit, RulesDir: *rulesDir}, *asJSON)
	case *surface:
		result, err := svc.AttackSurface(ctx, tools.AttackSurfaceQuery{Path: *file, Limit: *limit})
		if err != nil {
			return err
		}
		enc := jsonv1.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(result)
	case *file != "":
		end := *endLine
		if end == 0 {
			// 默认读到单次上限与实际末行的较小者；提示的续读命令
			// 因此始终可用。显式 end 越行仍由 Read 拒绝。
			total, err := svc.LineCount(*file)
			if err != nil {
				return err
			}
			end = min(*startLine+tools.MaxReadLines-1, total)
		}
		return printRead(svc, *file, *startLine, end)
	default:
		return printCoverage(svc)
	}
}

func countTrue(values ...bool) int {
	n := 0
	for _, v := range values {
		if v {
			n++
		}
	}
	return n
}

func printTaskDetails(ctx context.Context, service *app.Service, id string) error {
	details, err := service.TaskDetails(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrTaskNotFound) {
			return fmt.Errorf("任务 %s 不存在", id)
		}
		return err
	}
	task := details.Task
	fmt.Printf("Task %s\n", task.ID)
	fmt.Printf("状态:     %s\n", task.ImportStatus)
	fmt.Printf("目标:     %s\n", task.Goal)
	fmt.Printf("创建时间: %s\n", task.CreatedAt.Local().Format("2006-01-02 15:04:05"))
	if task.SourcePath != nil {
		fmt.Printf("源码目录: %s\n", *task.SourcePath)
	}
	if task.SourceDigest != nil {
		fmt.Printf("快照摘要: %s\n", *task.SourceDigest)
	}
	if task.ImportError != nil {
		fmt.Printf("失败原因: %s\n", *task.ImportError)
	}
	if task.ImportStatus != "ready" {
		return nil
	}
	fmt.Printf("文件清单: %d 个文件\n", len(details.Files))
	const maxShow = 50
	for i, entry := range details.Files {
		if i >= maxShow {
			fmt.Printf("  ... 其余 %d 个文件省略\n", len(details.Files)-maxShow)
			return nil
		}
		fmt.Printf("  %-48s %8d B\n", entry.Path, entry.Bytes)
	}
	return nil
}

func printTree(svc *tools.Service, prefix string, offset, limit int) error {
	if limit < 1 || limit > 500 || offset < 0 {
		return fmt.Errorf("%w: limit 1–500，offset ≥ 0", errUsage)
	}
	result, err := svc.Tree(prefix, offset, limit)
	if err != nil {
		return err
	}
	fmt.Printf("目录（前缀 %q，共 %d 个，本页 %d 个）\n", prefix, result.Total, len(result.Files))
	for _, f := range result.Files {
		fmt.Printf("  %-52s %8d B  %s…\n", f.Path, f.Bytes, f.SHA256[:12])
	}
	if result.Next > 0 {
		fmt.Printf("继续查询: --offset %d\n", result.Next)
	}
	return nil
}

func printSearch(svc *tools.Service, needle, fromPath string, fromLine, limit int) error {
	if limit < 1 || limit > 100 {
		return fmt.Errorf("%w: limit 1–100", errUsage)
	}
	result, err := svc.Search(needle, fromPath, fromLine, limit)
	if err != nil {
		return err
	}
	fmt.Printf("检索 %q（本页 %d 处命中）\n", needle, len(result.Hits))
	for _, hit := range result.Hits {
		mark := ""
		if hit.Truncated {
			mark = " …(长行已截断)"
		}
		fmt.Printf("  %s:%d: %s%s\n", hit.Path, hit.Line, hit.Snippet, mark)
	}
	if result.HasMore {
		fmt.Printf("继续查询: --from-path %s --from-line %d\n", result.NextPath, result.NextLine)
	}
	var skipped []string
	if result.SkippedNonUTF > 0 {
		skipped = append(skipped, fmt.Sprintf("非文本文件 %d 个", result.SkippedNonUTF))
	}
	if result.SkippedDenied > 0 {
		skipped = append(skipped, fmt.Sprintf("范围拒绝文件 %d 个（内容不进入结果）", result.SkippedDenied))
	}
	if len(skipped) > 0 {
		fmt.Printf("跳过: %s\n", strings.Join(skipped, "；"))
	}
	return nil
}

func printRead(svc *tools.Service, path string, start, end int) error {
	result, err := svc.Read(path, start, end)
	if err != nil {
		return err
	}
	trunc := ""
	if result.Truncated {
		trunc = fmt.Sprintf("（达单次上限，继续读取: --start-line %d）", result.ContinueLine)
	}
	fmt.Printf("%s 行 %d-%d / 共 %d 行，角色 %s%s\n", result.Path, result.Start, result.End, result.TotalLines, result.Role, trunc)
	fmt.Printf("文件摘要: %s\n", result.SHA256)
	for _, line := range result.Lines {
		fmt.Println(line)
	}
	return nil
}

func printCoverage(svc *tools.Service) error {
	reports := svc.Coverage().Report()
	fmt.Printf("覆盖报告（%d 个文件）\n", len(reports))
	for _, r := range reports {
		status := "未读取"
		if r.ReadLines > 0 {
			parts := make([]string, len(r.Ranges))
			for i, rg := range r.Ranges {
				parts[i] = fmt.Sprintf("%d-%d", rg[0], rg[1])
			}
			total := "总行数未知"
			if r.TotalLines > 0 {
				total = fmt.Sprintf("/%d 行", r.TotalLines)
			}
			status = fmt.Sprintf("已读 %s（%d 行%s）", strings.Join(parts, ","), r.ReadLines, total)
			if r.Partial {
				status += "，部分读取"
			}
		}
		fmt.Printf("  %-52s %-9s %s\n", r.Path, r.Role, status)
	}
	return nil
}

func printSymbols(svc *tools.Service, q tools.SymbolsQuery) error {
	if q.Limit < 1 || q.Limit > tools.MaxSymbolsLimit {
		return fmt.Errorf("%w: limit 1–%d", errUsage, tools.MaxSymbolsLimit)
	}
	res, err := svc.Symbols(q)
	if err != nil {
		return err
	}
	fmt.Printf("结构导航（%s，返回 %d 条，歧义=%v，截断=%v）\n",
		res.ToolVersion, len(res.Items), res.Ambiguous, res.Truncated)
	for _, it := range res.Items {
		fmt.Printf("  %-44s %d-%d  %-10s %-10s %s  | %s\n",
			it.Path, it.Start, it.End, it.Language, it.Role, it.Symbol, it.Snippet)
	}
	if res.SkippedDenied > 0 || res.UnsupportedFiles > 0 {
		fmt.Printf("跳过: 禁止读取 %d 个；未支持文件 %d 个\n", res.SkippedDenied, res.UnsupportedFiles)
	}
	return nil
}

func printSemgrep(ctx context.Context, svc *tools.Service, opts tools.SemgrepOptions, asJSON bool) error {
	if opts.Limit < 1 || opts.Limit > tools.MaxSemgrepLimit {
		return fmt.Errorf("%w: limit 1–%d", errUsage, tools.MaxSemgrepLimit)
	}
	res, err := svc.Semgrep(ctx, opts)
	if err != nil {
		return err
	}
	if asJSON {
		encoded, merr := jsonv1.MarshalIndent(res, "", "  ")
		if merr != nil {
			return merr
		}
		fmt.Println(string(encoded))
		if res.Status == "failed" {
			return fmt.Errorf("semgrep 扫描失败: %s", res.Error)
		}
		return nil
	}
	digestShort := res.RulesDigest
	if len(digestShort) > 12 {
		digestShort = digestShort[:12]
	}
	fmt.Printf("Semgrep 规则扫描（状态=%s 工具=%s 规则=%s#%s 已扫=%d 命中=%d 截断=%v）\n",
		res.Status, res.ToolVersion, res.RulesVersion, digestShort, res.ScannedFiles, len(res.Findings), res.Truncated)
	if res.Error != "" {
		fmt.Printf("状态说明: %s\n", res.Error)
	}
	for _, f := range res.Findings {
		fmt.Printf("  [%s] %s (%s) %s:%d-%d: %s\n    %s\n",
			f.Severity, f.RuleID, f.CWE, f.Path, f.Start, f.End, f.Message, f.Snippet)
	}
	if res.SkippedDenied > 0 || res.UnsupportedFiles > 0 {
		fmt.Printf("跳过: 禁止读取 %d 个；未支持文件 %d 个\n", res.SkippedDenied, res.UnsupportedFiles)
	}
	if res.Status == "failed" {
		return fmt.Errorf("semgrep 扫描失败: %s", res.Error)
	}
	return nil
}
