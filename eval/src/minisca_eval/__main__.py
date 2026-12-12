import argparse
import json
import subprocess
import sys
import urllib.request
from pathlib import Path

from .business_review import prepare_blind_review
from .git_pair import write_git_pair
from .owasp import collect_report_docs, load_owasp_expected, render_owasp_markdown, score_owasp
from .scorer import load_labels, render_comparison_markdown, score_report


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(prog="minisca-eval", description="MiniSCA 独立对照评测工具")
    sub = parser.add_subparsers(dest="command", required=True)

    p_score = sub.add_parser("score", help="基于外部人工标签离线评分（零模型调用）")
    p_score.add_argument("--labels", required=True, help="外部人工标签 JSON 文件路径")
    p_score.add_argument("--report", action="append", required=True,
                         help="格式 group:path（如 single_agent:report.json），可多次指定")
    p_score.add_argument("--case-id", default="", help="用例标识（可选，默认读取标签文件）")
    p_score.add_argument("--language", default="", help="源码语言（可选，默认读取标签文件）")
    p_score.add_argument("--out-json", default="", help="输出详细 JSON 结果路径")
    p_score.add_argument("--out-md", default="", help="输出对照 Markdown 表路径")

    p_fetch = sub.add_parser("fetch", help="通过公开 HTTP 或 CLI 拉取已保存报告到本地归档")
    p_fetch.add_argument("--run-id", required=True, help="运行编号")
    p_fetch.add_argument("--scan-id", default="", help="会话编号（使用 --base-url 时必填）")
    p_fetch.add_argument("--base-url", default="", help="公开 HTTP 服务地址（留空则走公开 CLI review show）")
    p_fetch.add_argument("--repo-root", default=".", help="MiniSCA 仓库根目录（CLI 模式使用）")
    p_fetch.add_argument("--out", required=True, help="保存导出 JSON 文件路径")

    p_blind = sub.add_parser("blind-business", help="核对两组业务运行的条件，生成匿名人工评审材料")
    p_blind.add_argument("--single", required=True, type=Path, help="单 Agent 组的持久化报告")
    p_blind.add_argument("--verify", required=True, type=Path, help="独立复核组的持久化报告")
    p_blind.add_argument("--out", required=True, type=Path, help="保存评审材料和分组对照表的新目录")

    p_git = sub.add_parser("git-pair", help="核对同源码同模型的增量与全量报告，生成匿名评审材料")
    p_git.add_argument("--incremental", required=True, type=Path, help="增量审查导出的 JSON")
    p_git.add_argument("--full", required=True, type=Path, help="全量审查导出的 JSON")
    p_git.add_argument("--out", required=True, type=Path, help="匿名评审材料输出目录")

    p_owasp = sub.add_parser("owasp-score", help="按 OWASP Benchmark expectedresults CSV 离线计分（TPR/FPR/Youden）")
    p_owasp.add_argument("--expected", required=True, type=Path, help="OWASP expectedresults-*.csv 文件路径")
    p_owasp.add_argument("--report", action="append", required=True, type=Path,
                         help="MiniSCA 导出报告 JSON 文件或包含多份报告的目录（可多次指定）")
    p_owasp.add_argument("--group", default="minisca", help="实验组名称")
    p_owasp.add_argument("--no-match-cwe", action="store_true", help="关闭 CWE 匹配校验（仅按文件名命中）")
    p_owasp.add_argument("--only-confirmed-both", action="store_true", help="仅统计 Verifier 双确认（confirmed_both）候选")
    p_owasp.add_argument("--drop-verifier-excluded", action="store_true", help="过滤 Verifier 判为 exclude 的候选")
    p_owasp.add_argument("--cases-file", type=Path, default=None, help="可选抽样子集清单（每行一个 BenchmarkTest 名称）")
    p_owasp.add_argument("--out-json", default="", help="输出详细 JSON（含 FP/FN 归因清单）")
    p_owasp.add_argument("--out-md", default="", help="输出 Markdown 评分表")

    args = parser.parse_args(argv)
    if args.command == "score":
        return _cmd_score(args)
    if args.command == "fetch":
        return _cmd_fetch(args)
    if args.command == "blind-business":
        prepare_blind_review(args.single, args.verify, args.out)
        return 0
    if args.command == "git-pair":
        write_git_pair(args.incremental, args.full, args.out)
        return 0
    if args.command == "owasp-score":
        return _cmd_owasp_score(args)
    return 2


def _cmd_score(args: argparse.Namespace) -> int:
    labels_raw = json.loads(Path(args.labels).read_text(encoding="utf-8"))
    labels = load_labels(labels_raw)
    case_id = args.case_id or (labels_raw.get("case_id", "") if isinstance(labels_raw, dict) else "")
    language = args.language or (labels_raw.get("language", "") if isinstance(labels_raw, dict) else "")

    scores: list[dict] = []
    for spec in args.report:
        if ":" not in spec:
            print(f"invalid --report spec {spec!r}, expected group:path", file=sys.stderr)
            return 2
        group, path = spec.split(":", 1)
        report_doc = json.loads(Path(path).read_text(encoding="utf-8"))
        if "export" in report_doc:
            report_doc = report_doc["export"]
        scores.append(score_report(
            report_doc,
            labels,
            group=group,
            case_id=case_id,
            language=language,
        ))

    md = render_comparison_markdown(scores)
    sys.stdout.write(md)
    if args.out_json:
        out_p = Path(args.out_json)
        out_p.parent.mkdir(parents=True, exist_ok=True)
        out_p.write_text(json.dumps(scores, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    if args.out_md:
        md_p = Path(args.out_md)
        md_p.parent.mkdir(parents=True, exist_ok=True)
        md_p.write_text(md, encoding="utf-8")
    return 0


def _cmd_fetch(args: argparse.Namespace) -> int:
    out_path = Path(args.out)
    out_path.parent.mkdir(parents=True, exist_ok=True)
    if args.base_url:
        if not args.scan_id:
            print("--scan-id is required when --base-url is set", file=sys.stderr)
            return 2
        url = f"{args.base_url.rstrip('/')}/api/scans/{args.scan_id}/runs/{args.run_id}/report.json"
        with urllib.request.urlopen(url, timeout=30) as resp:
            content = resp.read().decode("utf-8")
    else:
        proc = subprocess.run(
            ["go", "run", "./cmd/minisca", "review", "show", args.run_id],
            cwd=args.repo_root,
            capture_output=True,
            text=True,
            encoding="utf-8",
            check=False,
        )
        if proc.returncode != 0:
            sys.stderr.write(proc.stderr)
            return proc.returncode
        content = proc.stdout
    json.loads(content)
    out_path.write_text(content, encoding="utf-8")
    return 0


def _cmd_owasp_score(args: argparse.Namespace) -> int:
    expected = load_owasp_expected(args.expected)
    docs = collect_report_docs(args.report)
    subset: set[str] | None = None
    if args.cases_file is not None:
        subset = {
            line.strip()
            for line in args.cases_file.read_text(encoding="utf-8").splitlines()
            if line.strip() and not line.strip().startswith("#")
        }
    result = score_owasp(
        expected,
        docs,
        group=args.group,
        match_cwe=not args.no_match_cwe,
        only_confirmed_both=args.only_confirmed_both,
        drop_verifier_excluded=args.drop_verifier_excluded,
        restrict_to_cases=subset,
    )
    md = render_owasp_markdown(result)
    sys.stdout.write(md)
    if args.out_json:
        out_p = Path(args.out_json)
        out_p.parent.mkdir(parents=True, exist_ok=True)
        out_p.write_text(json.dumps(result, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    if args.out_md:
        md_p = Path(args.out_md)
        md_p.parent.mkdir(parents=True, exist_ok=True)
        md_p.write_text(md, encoding="utf-8")
    return 0


if __name__ == "__main__":
    sys.exit(main())
