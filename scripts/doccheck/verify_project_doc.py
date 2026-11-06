"""校验 PROJECT_DEVELOPMENT.md 的结构不变量。

依赖：markdown-it-py（见同目录 requirements.txt）。
运行：python scripts/doccheck/verify_project_doc.py
"""

import json
from pathlib import Path
from urllib.parse import urlsplit

from markdown_it import MarkdownIt


PROJECT_ROOT = Path(__file__).resolve().parents[2]
DOCUMENT_PATH = PROJECT_ROOT / "docs" / "PROJECT_DEVELOPMENT.md"
EXPECTED_BUDGETS = [4, 16, 20, 20, 20, 16, 16, 8]

# 历史评审约定的禁用措辞：规格文档避免含糊、夸张或口头的说法。
PROHIBITED_TERMS = ["栈", "落", "死", "拆", "偏", "契约"]


def verify_document() -> None:
    content = DOCUMENT_PATH.read_text(encoding="utf-8")
    tokens = MarkdownIt("commonmark").enable("table").parse(content)
    assert tokens, "Markdown 内容不能为空"

    headings = []
    stage_rows = []
    current_row = []
    in_row = False
    in_cell = False
    links = []

    for index, token in enumerate(tokens):
        if token.type == "heading_open":
            headings.append((token.tag, tokens[index + 1].content))
        if token.type == "tr_open":
            current_row = []
            in_row = True
        elif token.type in {"td_open", "th_open"}:
            in_cell = True
        elif token.type in {"td_close", "th_close"}:
            in_cell = False
        elif token.type == "tr_close":
            if current_row and current_row[0].startswith(tuple(f"P{i} " for i in range(8))):
                stage_rows.append(current_row)
            in_row = False
        elif token.type == "inline":
            if in_row and in_cell:
                current_row.append(token.content)
            for child in token.children or []:
                if child.type == "link_open":
                    links.append(child.attrGet("href"))

    assert len(stage_rows) == 8, f"阶段数量异常：{stage_rows}"
    budgets = [int(row[2]) for row in stage_rows]
    assert budgets == EXPECTED_BUDGETS, f"阶段预算异常：{budgets}"
    assert sum(budgets) == 120, "总预算必须为 120 小时"
    assert len([item for item in headings if item[0] == "h2"]) == 13

    for day in range(1, 31):
        assert f"| D{day} |" in content, f"缺少 D{day} 的每日任务"
    for number in range(1, 21):
        assert f"| T{number:02d} |" in content, f"缺少 T{number:02d} 验证项"

    for link in links:
        assert link is not None
        parsed = urlsplit(link)
        if parsed.scheme or link.startswith("#"):
            continue
        assert (DOCUMENT_PATH.parent / parsed.path).exists(), f"链接文件不存在：{link}"

    violations = []
    for line_number, line in enumerate(content.splitlines(), start=1):
        if any(term in line for term in PROHIBITED_TERMS):
            violations.append(line_number)
    assert not violations, f"措辞检查未通过，行号：{violations}"

    assert "| 2 | 2 | 18 | 12 | 6 | 144 |" in content
    assert "| 3 | 3 | 27 | 18 | 9 | 216 |" in content
    assert "219775b4d504ff91d5dd41d773d35f657c8787a2" in content
    assert all(token.info in {"", "mermaid"} for token in tokens if token.type == "fence")

    print(json.dumps({
        "document": str(DOCUMENT_PATH),
        "lines": len(content.splitlines()),
        "stages": len(stage_rows),
        "hours": sum(budgets),
        "learning_days": 30,
        "acceptance_checks": 20,
        "headings": len(headings),
        "links": len(links),
        "status": "passed",
    }, ensure_ascii=False))


if __name__ == "__main__":
    verify_document()
