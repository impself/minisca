"""校验 MVP.md 的结构不变量。

依赖：markdown-it-py（见同目录 requirements.txt）。
运行：python scripts/doccheck/verify_mvp_doc.py
"""

import json
from pathlib import Path
from urllib.parse import urlsplit

from markdown_it import MarkdownIt


PROJECT_ROOT = Path(__file__).resolve().parents[2]
DOCUMENT_PATH = PROJECT_ROOT / "docs" / "MVP.md"

# 历史评审约定的禁用措辞：规格文档避免含糊、夸张或口头的说法。
PROHIBITED_TERMS = ["栈", "落", "死", "拆", "偏", "契约"]


def verify_document() -> None:
    content = DOCUMENT_PATH.read_text(encoding="utf-8")
    tokens = MarkdownIt("commonmark").enable("table").parse(content)
    rows = []
    current_row = []
    in_cell = False
    links = []
    headings = []
    examples = []

    for index, token in enumerate(tokens):
        if token.type == "heading_open" and token.tag == "h2":
            headings.append(tokens[index + 1].content)
        if token.type == "tr_open":
            current_row = []
        elif token.type in {"td_open", "th_open"}:
            in_cell = True
        elif token.type in {"td_close", "th_close"}:
            in_cell = False
        elif token.type == "tr_close":
            rows.append(current_row)
        elif token.type == "inline":
            if in_cell:
                current_row.append(token.content)
            for child in token.children or []:
                if child.type == "link_open":
                    links.append(child.attrGet("href"))
        elif token.type == "fence":
            assert token.info == "json", "代码示例必须使用 JSON"
            examples.append(json.loads(token.content))

    units = [row for row in rows if row and row[0].startswith(tuple(f"M{i} " for i in range(5)))]
    assert len(units) == 5
    assert [row[1] for row in units] == ["4h"] * 5
    assert len(headings) == 12
    assert len(examples) == 1
    assert examples[0]["summary"]
    assert examples[0]["findings"] == []
    checks = [row[0] for row in rows if row and row[0].startswith("MVP-")]
    assert checks == [f"MVP-{number:02d}" for number in range(1, 15)]

    for link in links:
        assert link is not None
        parsed = urlsplit(link)
        if not parsed.scheme and not link.startswith("#"):
            assert (DOCUMENT_PATH.parent / parsed.path).exists(), f"链接不存在：{link}"

    violations = [
        number
        for number, line in enumerate(content.splitlines(), start=1)
        if any(term in line for term in PROHIBITED_TERMS)
    ]
    assert not violations, f"措辞检查未通过，行号：{violations}"
    assert all(line == line.rstrip() for line in content.splitlines()), "存在行末空白"

    print(json.dumps({
        "document": str(DOCUMENT_PATH),
        "lines": len(content.splitlines()),
        "sections": len(headings),
        "learning_units": len(units),
        "hours": 20,
        "acceptance_checks": len(checks),
        "json_examples": len(examples),
        "status": "passed",
    }, ensure_ascii=False))


if __name__ == "__main__":
    verify_document()
