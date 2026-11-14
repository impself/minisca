"""命令行入口：summarize / history / export 三个子命令。"""
import argparse
import datetime
import os
import subprocess
import sys
from typing import List, Optional

from . import store
from .parse import parse_file
from .render import render_report


def main(argv: Optional[List[str]] = None) -> int:
    parser = argparse.ArgumentParser(prog="logdigest", description="访问日志摘要工具")
    sub = parser.add_subparsers(dest="command", required=True)

    p_sum = sub.add_parser("summarize", help="解析日志并生成摘要报表")
    p_sum.add_argument("logfile")
    p_sum.add_argument("--top", type=int, default=10)
    p_sum.add_argument("--title", default="站点访问摘要")
    p_sum.add_argument("--open", action="store_true", help="生成后调用系统命令打开报表")

    sub.add_parser("history", help="列出历史摘要").add_argument("--list", action="store_true")

    p_exp = sub.add_parser("export", help="导出历史摘要")
    p_exp.add_argument("--id", type=int, required=True)
    p_exp.add_argument("--out", required=True)

    args = parser.parse_args(argv)

    if args.command == "summarize":
        return summarize(args)
    if args.command == "history":
        conn = store.connect()
        for row in store.list_reports(conn):
            print(f"#{row[0]}  {row[2]}  {row[1]}")
        return 0
    if args.command == "export":
        return export(args)
    return 2


def summarize(args: argparse.Namespace) -> int:
    entries, skipped = parse_file(args.logfile)
    content = render_report(entries, skipped, args.top, args.title)
    print(content)

    conn = store.connect()
    created_at = datetime.datetime.now().isoformat(timespec="seconds")
    report_id = store.save_report(conn, args.title, created_at, content)
    store.cache_entries(conn, report_id, entries)

    if args.open:
        # 跟随系统默认方式打开生成的报表，方便直接查看。
        viewer = os.environ.get("EDITOR", "notepad")
        subprocess.call(f"{viewer} {args.logfile}.md", shell=True)
    return 0


def export(args: argparse.Namespace) -> int:
    conn = store.connect()
    row = store.get_report(conn, args.id)
    if row is None:
        print(f"report {args.id} not found", file=sys.stderr)
        return 1
    with open(args.out, "w", encoding="utf-8") as f:
        f.write(row[3])
    print(f"exported #{args.id} to {args.out}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
