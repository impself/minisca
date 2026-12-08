"""OWASP Benchmark 标准离线计分器：计算 TPR、FPR、Youden Index、Precision、F1 及各 CWE 分项。"""

from collections import defaultdict
import csv
import json
from pathlib import Path
import re

from .scorer import _extract_report_sections, _usage_stats

CWE_RE = re.compile(r"CWE[-_ ]?(\d+)", re.IGNORECASE)
_NON_DIGIT_RE = re.compile(r"[^0-9]")

# OWASP Benchmark 11 类标准漏洞映射（兼容 Java 1.2 与 Python 基准）。
CATEGORY_TO_CWE = {
    "cmdi": "78",
    "crypto": "327",
    "hash": "328",
    "ldapi": "90",
    "pathtraver": "22",
    "securecookie": "614",
    "sqli": "89",
    "trustbound": "501",
    "weakrand": "330",
    "xpathi": "643",
    "xss": "79",
}

# 宽松文本关键词回退：当候选未显式提供 cwe 字段时用于 CWE 归类。
CWE_KEYWORDS = {
    "78": ("command injection", "os command", "命令注入", "cwe-78", "runtime.exec", "processbuilder"),
    "327": ("weak crypto", "weak encryption", "des", "rc4", "ecb", "弱加密", "cwe-327"),
    "328": ("weak hash", "md5", "sha-1", "sha1", "弱哈希", "弱摘要", "cwe-328"),
    "90": ("ldap", "cwe-90"),
    "22": ("path traversal", "directory traversal", "路径穿越", "目录穿越", "任意文件", "cwe-22"),
    "614": ("secure cookie", "setsecure", "cookie", "cwe-614"),
    "89": ("sql injection", "sqli", "sql 注入", "sql注入", "cwe-89"),
    "501": ("trust boundary", "信任边界", "session", "cwe-501"),
    "330": ("weak random", "java.util.random", "弱随机", "不安全随机", "cwe-330"),
    "643": ("xpath", "cwe-643"),
    "79": ("xss", "cross-site scripting", "跨站脚本", "cwe-79"),
}


def load_owasp_expected(csv_path: Path) -> list[dict]:
    """解析 OWASP Benchmark expectedresults-*.csv。"""
    cases: list[dict] = []
    with csv_path.open("r", encoding="utf-8", newline="") as fp:
        reader = csv.reader(fp)
        for row in reader:
            if not row or row[0].strip().startswith("#"):
                continue
            if len(row) < 4:
                continue
            test_name = row[0].strip()
            category = row[1].strip().lower()
            expected_vuln = row[2].strip().lower() == "true"
            cwe = _NON_DIGIT_RE.sub("", row[3].strip()) or CATEGORY_TO_CWE.get(category, "")
            if not test_name:
                continue
            cases.append({
                "test_name": test_name,
                "category": category,
                "expected_vuln": expected_vuln,
                "cwe": cwe,
            })
    return cases


def _candidate_cwes(cand: dict) -> set[str]:
    found: set[str] = set()
    for field in ("cwe", "title", "description", "rule_id"):
        val = str(cand.get(field) or "")
        for m in CWE_RE.finditer(val):
            found.add(m.group(1))
    if found:
        return found
    haystack = " ".join(str(cand.get(k) or "") for k in ("title", "description", "impact")).lower()
    for cwe, keywords in CWE_KEYWORDS.items():
        if any(kw in haystack for kw in keywords):
            found.add(cwe)
    return found


def _candidate_test_names(cand: dict) -> set[str]:
    names: set[str] = set()
    loc = cand.get("location")
    if isinstance(loc, dict) and loc.get("path"):
        names.add(Path(str(loc["path"])).stem)
    if cand.get("path"):
        names.add(Path(str(cand["path"])).stem)
    return {n for n in names if n}


def _candidate_passes_filter(cand: dict, *, only_confirmed_both: bool, drop_verifier_excluded: bool) -> bool:
    vr = cand.get("verification_review")
    if not isinstance(vr, dict):
        return not only_confirmed_both
    status = vr.get("status")
    if only_confirmed_both:
        return status in ("confirmed_both", "arbitrated_confirmed")
    if drop_verifier_excluded:
        if status == "arbitrated_confirmed":
            return True
        return vr.get("verifier_verdict") != "exclude"
    return True


def collect_report_docs(report_paths: list[Path]) -> list[dict]:
    """加载单个报告文件或目录下所有 JSON 报告。"""
    docs: list[dict] = []
    for p in report_paths:
        if p.is_dir():
            for child in sorted(p.rglob("*.json")):
                docs.append(json.loads(child.read_text(encoding="utf-8")))
        else:
            docs.append(json.loads(p.read_text(encoding="utf-8")))
    return docs


def score_owasp(
    expected_cases: list[dict],
    report_docs: list[dict],
    *,
    group: str = "minisca",
    match_cwe: bool = True,
    only_confirmed_both: bool = False,
    drop_verifier_excluded: bool = False,
    restrict_to_cases: set[str] | None = None,
) -> dict:
    """按 OWASP Benchmark 标准口径计分，返回总体与分 CWE 指标及误报/漏报用例列表。"""
    reported_by_test: dict[str, list[dict]] = defaultdict(list)
    total_calls = 0
    total_prompt = 0
    total_completion = 0
    unknown_calls = 0

    for doc in report_docs:
        candidates, _, _, model_calls, _, _, _ = _extract_report_sections(doc)
        calls, pt, ct, unk = _usage_stats(model_calls)
        total_calls += calls
        total_prompt += pt
        total_completion += ct
        unknown_calls += unk
        for cand in candidates:
            if not isinstance(cand, dict):
                continue
            if not _candidate_passes_filter(
                cand,
                only_confirmed_both=only_confirmed_both,
                drop_verifier_excluded=drop_verifier_excluded,
            ):
                continue
            for stem in _candidate_test_names(cand):
                reported_by_test[stem].append(cand)

    cases = [
        c for c in expected_cases
        if restrict_to_cases is None or c["test_name"] in restrict_to_cases
    ]

    by_cat: dict[str, dict] = {}
    fp_cases: list[dict] = []
    fn_cases: list[dict] = []
    totals = {"tp": 0, "fn": 0, "fp": 0, "tn": 0}

    cwes_cache: dict[int, set[str]] = {}
    for case in cases:
        cat = case["category"]
        bucket = by_cat.setdefault(cat, {"category": cat, "cwe": case["cwe"], "tp": 0, "fn": 0, "fp": 0, "tn": 0})
        cands = reported_by_test.get(case["test_name"], [])
        if match_cwe and case["cwe"]:
            predicted = any(
                case["cwe"] in cwes_cache.setdefault(id(c), _candidate_cwes(c))
                for c in cands
            )
        else:
            predicted = bool(cands)

        if case["expected_vuln"]:
            if predicted:
                bucket["tp"] += 1
                totals["tp"] += 1
            else:
                bucket["fn"] += 1
                totals["fn"] += 1
                fn_cases.append({"test_name": case["test_name"], "category": cat, "cwe": case["cwe"]})
        else:
            if predicted:
                bucket["fp"] += 1
                totals["fp"] += 1
                fp_cases.append({
                    "test_name": case["test_name"],
                    "category": cat,
                    "cwe": case["cwe"],
                    "reported_titles": [str(c.get("title") or "") for c in cands],
                })
            else:
                bucket["tn"] += 1
                totals["tn"] += 1

    categories_out = [_finalize_metrics(by_cat[k]) for k in sorted(by_cat)]
    overall = _finalize_metrics({"category": "OVERALL", "cwe": "-", **totals})
    return {
        "group": group,
        "cases_total": len(cases),
        "match_cwe": match_cwe,
        "only_confirmed_both": only_confirmed_both,
        "drop_verifier_excluded": drop_verifier_excluded,
        "overall": overall,
        "by_category": categories_out,
        "fp_cases": fp_cases,
        "fn_cases": fn_cases,
        "effective_calls": total_calls,
        "prompt_tokens": total_prompt,
        "completion_tokens": total_completion,
        "total_tokens": total_prompt + total_completion,
        "unknown_usage_calls": unknown_calls,
    }


def _finalize_metrics(counts: dict) -> dict:
    tp, fn, fp, tn = counts["tp"], counts["fn"], counts["fp"], counts["tn"]
    tpr = tp / (tp + fn) if (tp + fn) else 0.0
    fpr = fp / (fp + tn) if (fp + tn) else 0.0
    precision = tp / (tp + fp) if (tp + fp) else 0.0
    f1 = (2 * precision * tpr / (precision + tpr)) if (precision + tpr) else 0.0
    youden = tpr - fpr
    return {
        **counts,
        "tpr": round(tpr, 4),
        "fpr": round(fpr, 4),
        "youden": round(youden, 4),
        "precision": round(precision, 4),
        "f1": round(f1, 4),
    }


def render_owasp_markdown(result: dict) -> str:
    ov = result["overall"]
    lines = [
        f"### OWASP Benchmark 评测结果（{result['group']}，共 {result['cases_total']} 题）",
        "",
        "| 类别 | CWE | TP | FN | FP | TN | TPR (Recall) | FPR | **Youden (TPR-FPR)** | Precision | F1 |",
        "| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |",
    ]
    for row in [*result["by_category"], ov]:
        lines.append(
            f"| {row['category']} | {row['cwe']} | {row['tp']} | {row['fn']} | {row['fp']} | {row['tn']} | "
            f"{row['tpr']:.1%} | {row['fpr']:.1%} | **{row['youden']:.1%}** | {row['precision']:.1%} | {row['f1']:.1%} |"
        )
    lines.append("")
    lines.append(
        f"- 调用次数：{result['effective_calls']}（未知用量 {result['unknown_usage_calls']}），"
        f"总 Token：{result['total_tokens']:,}（prompt {result['prompt_tokens']:,} / completion {result['completion_tokens']:,}）"
    )
    return "\n".join(lines) + "\n"
