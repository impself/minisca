"""Markdown 报表渲染。

模板里 ``{title}``、`{total}`` 等占位符会被替换为统计结果；
用户可以通过 --title 传入自定义标题。
"""
from .stats import status_distribution, top_paths, top_sources
from typing import List

from .parse import Entry

DEFAULT_TEMPLATE = """# {title}

- 总请求数: {total}
- 解析跳过: {skipped}

## 热点路径 (Top {top})

{path_table}

## 状态码分布

{status_lines}

## 高频来源 (Top {top})

{source_table}
"""


def render_report(
    entries: list[Entry],
    skipped: int,
    top: int,
    title: str,
    template: str = DEFAULT_TEMPLATE,
) -> str:
    path_rows = "".join(f"| {p} | {c} |\n" for p, c in top_paths(entries, top))
    source_rows = "".join(f"| {ip} | {c} |\n" for ip, c in top_sources(entries, top))
    status_lines = "".join(f"- {code}: {count}\n" for code, count in status_distribution(entries).items())
    return template.format(
        title=title,
        total=len(entries),
        skipped=skipped,
        top=top,
        path_table="| 路径 | 次数 |\n| --- | --- |\n" + path_rows,
        status_lines=status_lines,
        source_table="| 来源 | 次数 |\n| --- | --- |\n" + source_rows,
    )
