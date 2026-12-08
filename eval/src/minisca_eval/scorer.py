"""独立离线计分器：按仓库口径统计规则基线、单 Agent 与独立复核三组质量与成本。"""

from dataclasses import dataclass
import re
from pathlib import Path

DEFAULT_LINE_TOLERANCE = 4
_BASENAME_RE_CACHE: dict[str, re.Pattern[str]] = {}


def normalize_rel_path(raw: str) -> str:
    return raw.replace("\\", "/").lstrip("./")


def _extract_locations(item: dict) -> list[tuple[str, int, int]]:
    """提取报告条目的全部有效源码位置（主位置居首，合并全部 refs 且去重保序）。"""
    seen: set[tuple[str, int, int]] = set()
    out: list[tuple[str, int, int]] = []

    def add(path_raw: object, start_raw: object, end_raw: object) -> None:
        if not path_raw:
            return
        path = normalize_rel_path(str(path_raw))
        if not path:
            return
        try:
            start = int(start_raw or 0)
            end = int(end_raw or start)
        except (TypeError, ValueError):
            return
        key = (path, start, end)
        if key not in seen:
            seen.add(key)
            out.append(key)

    loc = item.get("location")
    if isinstance(loc, dict) and loc.get("path"):
        add(loc["path"], loc.get("start"), loc.get("end"))
    if item.get("path"):
        add(item["path"], item.get("start"), item.get("end"))
    for ref in item.get("refs") or []:
        if isinstance(ref, dict) and ref.get("path"):
            add(ref["path"], ref.get("start"), ref.get("end"))
    return out


def _range_distance(loc_a: tuple[str, int, int], loc_b: tuple[str, int, int]) -> int | None:
    path_a, start_a, end_a = loc_a
    path_b, start_b, end_b = loc_b
    if not _paths_match(path_a, path_b):
        return None
    if start_a <= end_b and start_b <= end_a:
        return 0
    return min(abs(start_a - end_b), abs(start_b - end_a))


def _paths_match(path_a: str, path_b: str) -> bool:
    return bool(
        path_a
        and path_b
        and (path_a == path_b or path_a.endswith("/" + path_b) or path_b.endswith("/" + path_a))
    )


def _min_label_distance(locs: list[tuple[str, int, int]], refs: list[dict]) -> int | None:
    best: int | None = None
    for loc in locs:
        for ref in refs:
            dist = _range_distance(loc, (ref["path"], ref["start"], ref["end"]))
            if dist is not None and (best is None or dist < best):
                best = dist
    return best


def _parse_refs(raw_refs: object, fallback_item: dict | None = None) -> list[dict]:
    refs: list[dict] = []
    if isinstance(raw_refs, list):
        for r in raw_refs:
            if not isinstance(r, dict) or not r.get("path"):
                continue
            start = int(r.get("start") or 0)
            end = int(r.get("end") or start)
            refs.append({
                "path": normalize_rel_path(str(r["path"])),
                "start": start,
                "end": end,
            })
    if not refs and isinstance(fallback_item, dict) and fallback_item.get("path"):
        start = int(fallback_item.get("start") or 0)
        end = int(fallback_item.get("end") or start)
        refs.append({
            "path": normalize_rel_path(str(fallback_item["path"])),
            "start": start,
            "end": end,
        })
    return refs


def load_labels(raw: dict | list) -> list[dict]:
    if isinstance(raw, list):
        items = raw
    elif "labels" in raw:
        items = raw["labels"]
    elif "must_report" in raw and "protected_must_not_flag" in raw:
        items = [
            {**item, "category": "must_report", "references": item["locations"]}
            for item in raw["must_report"]
        ] + [
            {**item, "category": "protected", "references": [item["location"]]}
            for item in raw["protected_must_not_flag"]
        ]
    else:
        raise ValueError("无法识别评测标签格式")
    out: list[dict] = []
    for idx, item in enumerate(items):
        if not isinstance(item, dict):
            continue
        references = _parse_refs(item.get("references"), item)
        anchor_refs = _parse_refs(item.get("anchor_references")) or list(references)
        first = anchor_refs[0] if anchor_refs else {"path": "", "start": 0, "end": 0}
        out.append({
            "id": str(item.get("id") or f"L{idx + 1}"),
            "path": first["path"],
            "start": first["start"],
            "end": first["end"],
            "references": references,
            "anchor_references": anchor_refs,
            "category": str(item.get("category") or "must_report"),
            "cross_file": bool(item.get("cross_file")),
            "title": str(item.get("title") or ""),
            "cwe": str(item.get("cwe") or ""),
            "note": str(item.get("note") or item.get("root_cause") or ""),
        })
    return out


def _load_annotations(report_doc: dict) -> dict[int, str]:
    """读取导出报告携带的人工判定：候选按 item_index 索引。

    只认 kind == "candidate" 的行——导出同时携带 excluded 类别的标注，
    两类 item_index 各自独立编号，混用会把排除项判定错安到候选上。
    只有 confirmed / false_positive 是判定结果；pending 或字段无效的行
    按未核对处理。
    """
    out: dict[int, str] = {}
    for a in report_doc.get("annotations") or []:
        if not isinstance(a, dict) or a.get("kind") != "candidate":
            continue
        idx = a.get("item_index")
        verdict = a.get("verdict")
        if isinstance(idx, int) and not isinstance(idx, bool) and verdict in ("confirmed", "false_positive"):
            out[idx] = str(verdict)
    return out


def _extract_report_sections(report_doc: dict) -> tuple[
    list[dict], list[dict], list[dict], list[dict], str, bool, dict[int, str] | None,
]:
    """解包审查报告或 Semgrep 结果；末位为人工判定，Semgrep 使用 None。"""
    if "findings" in report_doc and "run" not in report_doc:
        status = str(report_doc.get("status") or "ok")
        truncated = bool(report_doc.get("truncated"))
        cands = [
            {
                "title": f.get("rule_id") or "",
                "location": {"path": f.get("path", ""), "start": f.get("start", 0), "end": f.get("end", 0)},
            }
            for f in (report_doc.get("findings") or [])
            if isinstance(f, dict)
        ]
        return cands, [], [], [], status, status == "ok" and not truncated, None

    run_obj = report_doc.get("run") if isinstance(report_doc.get("run"), dict) else {}
    report = run_obj.get("report") if isinstance(run_obj.get("report"), dict) else report_doc
    calls = report_doc.get("model_calls") if isinstance(report_doc.get("model_calls"), list) else []
    stop_reason = str(report.get("stop_reason") or "")
    status = stop_reason or str(run_obj.get("status") or "unknown")
    concluded = stop_reason == "model_concluded" or (stop_reason == "" and str(run_obj.get("status")) == "completed")
    return (
        list(report.get("candidates") or []),
        list(report.get("excluded") or []),
        list(report.get("open_items") or []),
        list(calls),
        status,
        concluded,
        _load_annotations(report_doc),
    )


def _match_candidate_labels(
    locs: list[tuple[str, int, int]],
    labels: list[dict],
    tolerance: int,
) -> tuple[list[dict], bool]:
    """先用主位置 loc0，若无命中再回退全部 locs 匹配标签主锚点；同时检测跨类重叠歧义。"""
    if not locs:
        return [], False

    def probe(probe_locs: list[tuple[str, int, int]]) -> list[tuple[dict, int]]:
        hits: list[tuple[dict, int]] = []
        for lb in labels:
            dist = _min_label_distance(probe_locs, lb["anchor_references"])
            if dist is not None and dist <= tolerance:
                hits.append((lb, dist))
        return hits

    hits = probe([locs[0]])
    if not hits and len(locs) > 1:
        hits = probe(locs)
    if not hits:
        return [], False

    has_must = any(lb["category"] == "must_report" for lb, _ in hits)
    has_other = any(lb["category"] in ("protected", "insufficient") for lb, _ in hits)
    ambiguous = has_must and has_other

    matched_must = [lb for lb, dist in hits if lb["category"] == "must_report" and dist == 0]
    if matched_must:
        return matched_must, ambiguous

    nearest_dist = min(dist for _, dist in hits)
    nearest_cats = {lb["category"] for lb, dist in hits if dist == nearest_dist}
    if "must_report" in nearest_cats:
        return [
            lb for lb, dist in hits if lb["category"] == "must_report" and dist == nearest_dist
        ], ambiguous
    return [], ambiguous


def _item_covers_cross_file(
    item: dict,
    locs: list[tuple[str, int, int]],
    lb: dict,
    *,
    is_candidate: bool,
) -> bool:
    """核对跨文件条目的证据位置及链条描述是否覆盖标签中的多文件端点。"""
    ref_paths = sorted({r["path"] for r in lb.get("references") or [] if r.get("path")})
    if len(ref_paths) <= 1:
        return False

    text_fields = ("trace", "description") if is_candidate else ("reason",)
    combined = "\n".join(str(item.get(k) or "") for k in text_fields).replace("\\", "/")
    loc_paths = [p for p, _, _ in locs]

    base_counts: dict[str, int] = {}
    for rp in ref_paths:
        base = Path(rp).name
        base_counts[base] = base_counts.get(base, 0) + 1

    covered = 0
    for rp in ref_paths:
        if any(_paths_match(lp, rp) for lp in loc_paths):
            covered += 1
            continue
        if rp in combined:
            covered += 1
            continue
        base = Path(rp).name
        if base and base_counts.get(base) == 1:
            pat = _BASENAME_RE_CACHE.get(base)
            if pat is None:
                pat = re.compile(rf"(?<![\w/.-]){re.escape(base)}(?![\w.-])")
                _BASENAME_RE_CACHE[base] = pat
            if pat.search(combined):
                covered += 1
    return covered >= 2


def _has_cross_file_evidence(item: dict, label: dict, evidence: dict) -> bool:
    endpoints = label["references"]
    required = {endpoint["path"] for endpoint in endpoints}
    if len(required) < 2:
        return False
    covered = set()
    for ref in item.get("refs") or []:
        if not isinstance(ref, dict):
            continue
        record = evidence.get(ref.get("evidence_id"))
        if not record or ref.get("path") != record["path"]:
            continue
        start, end = ref.get("start"), ref.get("end")
        if not (type(start) is int and type(end) is int and record["start"] <= start <= end <= record["end"]):
            continue
        for endpoint in endpoints:
            if (endpoint["path"] == record["path"] and start <= endpoint["end"] and end >= endpoint["start"]):
                covered.add(endpoint["path"])
    return required == covered


@dataclass
class _CandidateStats:
    """候选层计分的中途统计；标签命中集合供召回分母与去重口径使用。"""
    hit_must_ids: set[str]
    hit_cross_ids: set[str]
    mentioned_cross_ids: set[str]
    confirmed_label_ids: set[str]
    matched_candidates: int
    false_positives: int
    human_false_positives: int
    unlabelled_confirmed: int
    pending_unchecked: int
    ambiguous_hits: int
    verifier_confirmed_tp: int
    verifier_corrected_fp: int
    verifier_introduced_fn: int


def _label_affinity(cand: dict, lb: dict) -> int:
    """按 CWE / 标题词元估算候选与标签的根因亲和度，用于同区间多标签 1 对 1 分配。"""
    score = 0
    cand_text = " ".join(
        str(cand.get(k) or "") for k in ("cwe", "title", "description")
    ).lower()
    cwe = str(lb.get("cwe") or "").strip().upper()
    if cwe and cwe == str(cand.get("cwe") or "").strip().upper():
        score += 4
    for field in ("category_detail", "rule_id", "title", "note"):
        val = str(lb.get(field) or "").strip().lower()
        if val and len(val) >= 3 and val in cand_text:
            score += 4
    lb_id = str(lb.get("id") or "").strip().lower()
    if lb_id and lb_id in cand_text:
        score += 2
    return score


def _select_one_label_for_candidate(
    cand: dict,
    matched_must: list[dict],
) -> list[dict]:
    """重叠标签必须有明确区分依据；前面候选的匹配结果不改变本候选的归属。"""
    if len(matched_must) <= 1:
        return matched_must
    ranked = [(_label_affinity(cand, lb), lb) for lb in matched_must]
    best = max(score for score, _ in ranked)
    winners = [lb for score, lb in ranked if score == best]
    return winners if best > 0 and len(winners) == 1 else []


def _score_candidates(
    candidates: list[dict],
    labels: list[dict],
    *,
    annotations: dict[int, str] | None,
    evidence: dict,
    tolerance: int,
) -> _CandidateStats:
    annotation_layer = annotations is not None
    fp_labels = [lb for lb in labels if lb["category"] == "false_positive"]
    stats = _CandidateStats(
        hit_must_ids=set(),
        hit_cross_ids=set(),
        mentioned_cross_ids=set(),
        confirmed_label_ids=set(),
        matched_candidates=0,
        false_positives=0,
        human_false_positives=0,
        unlabelled_confirmed=0,
        pending_unchecked=0,
        ambiguous_hits=0,
        verifier_confirmed_tp=0,
        verifier_corrected_fp=0,
        verifier_introduced_fn=0,
    )
    for idx, cand in enumerate(candidates):
        if not isinstance(cand, dict):
            continue
        locs = _extract_locations(cand)
        # 人工判定优先：候选本身已有导出标注（confirmed / false_positive）时
        # 直接采用该判定，不再按行号容差查询预设 false_positive 标签，避免邻近
        # 误报标签覆盖明确的人工确认；仅在无人工标注时回退查预设误报标签。
        verdict = annotations.get(idx, "") if annotation_layer else ""
        preset_fp = False
        if not verdict:
            preset_fp = any(
                (dist := _min_label_distance(locs, lb["anchor_references"])) is not None and dist <= tolerance
                for lb in fp_labels
            )
        human_fp = verdict == "false_positive" or preset_fp
        matched_must: list[dict] = []
        ambiguous = False
        if human_fp:
            stats.human_false_positives += 1
        else:
            raw_matched, ambiguous = _match_candidate_labels(locs, labels, tolerance)
            matched_must = _select_one_label_for_candidate(cand, raw_matched)
            ambiguous = ambiguous or (len(raw_matched) > 1 and not matched_must)
        if ambiguous:
            stats.ambiguous_hits += 1
        is_tp = bool(matched_must) or verdict == "confirmed"
        for lb in matched_must:
            stats.hit_must_ids.add(lb["id"])
            if lb["cross_file"] and _item_covers_cross_file(cand, locs, lb, is_candidate=True):
                stats.mentioned_cross_ids.add(lb["id"])
            if lb["cross_file"] and _has_cross_file_evidence(cand, lb, evidence):
                stats.hit_cross_ids.add(lb["id"])
        if matched_must:
            stats.matched_candidates += 1
        if human_fp:
            stats.false_positives += 1
        elif verdict == "confirmed":
            # 去重口径：命中预设标签的确认按不同标签合并，预设外的
            # 确认各自计一个不同问题。
            if matched_must:
                stats.confirmed_label_ids.update(lb["id"] for lb in matched_must)
            else:
                stats.unlabelled_confirmed += 1
        elif annotation_layer:
            stats.pending_unchecked += 1
        elif not matched_must:
            stats.false_positives += 1

        vr = cand.get("verification_review")
        if isinstance(vr, dict):
            vv = str(vr.get("verifier_verdict") or "")
            vstatus = str(vr.get("status") or "")
            if is_tp and vstatus == "confirmed_both":
                stats.verifier_confirmed_tp += 1
            elif human_fp and vv in ("exclude", "insufficient"):
                # 复核纠正只统计已判定的误报：未核对候选被排除时真假
                # 未定，不计为纠正功劳。
                stats.verifier_corrected_fp += 1
            elif is_tp and vv == "exclude":
                stats.verifier_introduced_fn += 1
    return stats


def _score_exclusions(
    excluded: list[dict],
    labels: list[dict],
    *,
    evidence: dict,
    tolerance: int,
) -> tuple[set[str], set[str], set[str]]:
    """排除项与 protected 标签按位置匹配，返回 (命中标签, 跨文件凭证命中, 跨文件提及)。"""
    hit_protected_ids: set[str] = set()
    hit_cross_ids: set[str] = set()
    mentioned_cross_ids: set[str] = set()
    for ex in excluded:
        if not isinstance(ex, dict):
            continue
        locs = _extract_locations(ex)
        for lb in labels:
            if lb["category"] != "protected":
                continue
            dist = _min_label_distance(locs, lb["anchor_references"])
            if dist is not None and dist <= tolerance:
                hit_protected_ids.add(lb["id"])
                if lb["cross_file"] and _item_covers_cross_file(ex, locs, lb, is_candidate=False):
                    mentioned_cross_ids.add(lb["id"])
                if lb["cross_file"] and _has_cross_file_evidence(ex, lb, evidence):
                    hit_cross_ids.add(lb["id"])
    return hit_protected_ids, hit_cross_ids, mentioned_cross_ids


def _usage_stats(model_calls: list[dict]) -> tuple[int, int, int, int]:
    """返回 (effective_calls, prompt_tokens, completion_tokens, unknown_usage_calls)。"""
    prompt_tokens = 0
    completion_tokens = 0
    unknown_usage_calls = 0
    effective_calls = 0
    for call in model_calls:
        if not isinstance(call, dict):
            continue
        if call.get("status") != "denied":
            effective_calls += 1
        pt = call.get("prompt_tokens")
        ct = call.get("completion_tokens")
        if isinstance(pt, int) and isinstance(ct, int):
            prompt_tokens += pt
            completion_tokens += ct
        elif call.get("status") != "denied":
            unknown_usage_calls += 1
    return effective_calls, prompt_tokens, completion_tokens, unknown_usage_calls


def _percent(num: int, den: int) -> str:
    return f"{num / den:.1%}" if den else "不适用"


def _ratio_text(num: int, den: int) -> str:
    return f"{num}/{den}" if den else "—"


def score_report(
    report_doc: dict,
    labels: list[dict],
    *,
    group: str = "multi_agent_verify",
    case_id: str = "",
    language: str = "",
    human_seconds: float | None = None,
    tolerance: int = DEFAULT_LINE_TOLERANCE,
) -> dict:
    """按外部人工标签对单个实验报告计分，保留完整分母与未知用量。

    人工判定优先：导出报告 annotations 中标为 false_positive 的候选计
    误报，confirmed 计人工确认，未标注的候选一律按「未核对」单独统计，
    不因位置不匹配自动判误报。源码位置匹配只用于把候选关联到预设
    must_report 标签（召回率分子与重复命中统计）。查准率只看人工判定：
    分子为去重后的确认问题数（命中同一预设标签合并，预设外确认各自
    计数），分母为已判定的报告数（确认 + 误报），无判定时不适用。
    复核纠正只统计已判定误报被排除/证据不足的情况。Semgrep 规则结果
    没有人工判定层，查准率与误报维持位置口径。未完成的运行（失败、
    未支持、中止、规则结果截断）不计漏报，召回率标为不适用。
    """
    candidates, excluded, open_items, model_calls, stop_reason, run_concluded, annotations = _extract_report_sections(report_doc)
    annotation_layer = annotations is not None
    must_labels = [lb for lb in labels if lb["category"] == "must_report"]
    protected_labels = [lb for lb in labels if lb["category"] == "protected"]
    cross_labels = [lb for lb in labels if lb["category"] in ("must_report", "protected") and lb["cross_file"]]
    evidence = report_doc.get("evidence", {})

    stats = _score_candidates(candidates, labels, annotations=annotations, evidence=evidence, tolerance=tolerance)
    hit_protected_ids, excluded_cross_ids, excluded_mentioned_ids = _score_exclusions(
        excluded, labels, evidence=evidence, tolerance=tolerance,
    )
    hit_cross_ids = stats.hit_cross_ids | excluded_cross_ids
    mentioned_cross_ids = stats.mentioned_cross_ids | excluded_mentioned_ids

    confirmed_tp = len(stats.hit_must_ids)
    duplicate_tp_hits = max(0, stats.matched_candidates - confirmed_tp)
    submitted_total = len(candidates)
    judged_confirmed = len(stats.confirmed_label_ids) + stats.unlabelled_confirmed
    must_total = len(must_labels)
    cross_total = len(cross_labels)
    if annotation_layer:
        # 查准率与确认占比只看人工判定：分子为去重后的确认问题数；未核对
        # 候选不计入人工确认，预设外的人工确认计入分子。
        judged_total = judged_confirmed + stats.false_positives
        precision = _percent(judged_confirmed, judged_total)
        precision_ratio = _ratio_text(judged_confirmed, judged_total)
        confirmed_over_submitted = _percent(judged_confirmed, submitted_total)
    else:
        # 规则组没有人工判定层：维持位置口径；precision_ratio 无分母守卫，保持 0/0 原样。
        judged_total = confirmed_tp + stats.false_positives
        precision = _percent(confirmed_tp, judged_total)
        precision_ratio = f"{confirmed_tp}/{judged_total}"
        confirmed_over_submitted = _percent(stats.matched_candidates, submitted_total)

    effective_calls, prompt_tokens, completion_tokens, unknown_usage_calls = _usage_stats(model_calls)

    if run_concluded:
        false_negatives: int | None = must_total - confirmed_tp
        recall = _percent(confirmed_tp, must_total)
        recall_ratio = _ratio_text(confirmed_tp, must_total)
    else:
        # 运行未完成（失败/未支持/中止）：单独统计，缺漏不代表漏报。
        false_negatives = None
        recall = "不适用（运行未完成）"
        recall_ratio = "—"

    return {
        "group": group,
        "case_id": case_id,
        "language": language,
        "stop_reason": stop_reason,
        "run_concluded": run_concluded,
        "submitted_total": submitted_total,
        "confirmed_tp": confirmed_tp,
        "matched_candidates": stats.matched_candidates,
        "duplicate_tp_hits": duplicate_tp_hits,
        "false_positives": stats.false_positives,
        "human_false_positives": stats.human_false_positives,
        "judged_confirmed": judged_confirmed,
        "pending_unchecked": stats.pending_unchecked,
        "false_negatives": false_negatives,
        "must_report_total": must_total,
        "correct_exclusions": len(hit_protected_ids),
        "protected_total": len(protected_labels),
        "open_items_count": len(open_items),
        "ambiguous_hits": stats.ambiguous_hits,
        "cross_file_hit": len(hit_cross_ids),
        "cross_file_mentioned": len(mentioned_cross_ids),
        "evidence_available": "evidence" in report_doc,
        "cross_file_total": cross_total,
        "precision": precision,
        "precision_ratio": precision_ratio,
        "confirmed_over_submitted": confirmed_over_submitted,
        "recall": recall,
        "recall_ratio": recall_ratio,
        "verifier_confirmed_tp": stats.verifier_confirmed_tp,
        "verifier_corrected_fp": stats.verifier_corrected_fp,
        "verifier_introduced_fn": stats.verifier_introduced_fn,
        "effective_calls": effective_calls,
        "prompt_tokens": prompt_tokens,
        "completion_tokens": completion_tokens,
        "total_tokens": prompt_tokens + completion_tokens,
        "unknown_usage_calls": unknown_usage_calls,
        "human_seconds": human_seconds,
    }


def render_comparison_markdown(scores: list[dict]) -> str:
    lines = [
        "| 实验组 | 用例/语言 | 运行 | 提交候选 | 预设位置命中 | 误报(FP) | 人工确认 | 未核对 | 遗漏(FN) | 正确排除 | 查准率 | 召回率 | 复核纠正 | 复核新增错 | 调用数 | 总 Token | 未知调用 | 人工用时(s) |",
        "| --- | --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | --- | --- | ---: | ---: | ---: | ---: | ---: | --- |",
    ]
    for s in scores:
        case_desc = "/".join(p for p in (s.get("case_id"), s.get("language")) if p) or "-"
        human = f"{s['human_seconds']:.0f}" if isinstance(s.get("human_seconds"), (int, float)) else "待计"
        run_state = "完成" if s.get("run_concluded") else "未完成"
        fn = "—" if s["false_negatives"] is None else s["false_negatives"]
        lines.append(
            f"| {s['group']} | {case_desc} | {run_state} | {s['submitted_total']} | {s['confirmed_tp']} | "
            f"{s['false_positives']} | {s.get('judged_confirmed', 0)} | {s.get('pending_unchecked', 0)} | {fn} | {s['correct_exclusions']}/{s['protected_total']} | "
            f"{s['precision']} ({s['precision_ratio']}) | {s['recall']} ({s['recall_ratio']}) | "
            f"{s['verifier_corrected_fp']} | {s['verifier_introduced_fn']} | "
            f"{s['effective_calls']} | {s['total_tokens']} | {s['unknown_usage_calls']} | {human} |"
        )
    lines.extend(["", "| 实验组 | 用例 | 跨文件提及 | 各文件均有读取凭证 |", "| --- | --- | ---: | ---: |"])
    for s in scores:
        total = s["cross_file_total"]
        supported = f"{s['cross_file_hit']}/{total}" if s["evidence_available"] else "无凭证清单"
        lines.append(f"| {s['group']} | {s['case_id']} | {s['cross_file_mentioned']}/{total} | {supported} |")
    return "\n".join(lines) + "\n"
