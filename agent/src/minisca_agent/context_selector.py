"""上下文选择器：按模型 Token 上限与优先级组织调查材料并生成省略清单。"""

import bisect
import json
import re
from math import ceil

from .protocol import ProtocolError

DEFAULT_MAX_CONTEXT_TOKENS = 512_000
DEFAULT_SYSTEM_TOKENS = 1_200
DEFAULT_OUTPUT_RESERVE_TOKENS = 2_000
DEFAULT_VERIFIER_RESERVE_TOKENS = 2_000
DEFAULT_BYTE_LIMIT = 2_500_000

# read 条目首行形如 "read server.go 1-10 [primary]（共 10 行，evidence e1）:"，
# 正文每行「行号\t原文」，由 _act_read 生成，格式稳定可反向解析。
READ_ENTRY_RE = re.compile(r"^read (.+?) (\d+)-(\d+) \[")
EVIDENCE_RE = re.compile(r"evidence (\S+?)）")
NUMBERED_LINE_RE = re.compile(r"^\s*(\d+)\t")


def estimate_tokens(text: str) -> int:
    """离线确定性 Token 估算：ASCII 按 4 chars/token，非 ASCII 按 1 token/char 保守计。"""
    if not text:
        return 0
    if text.isascii():
        return (len(text) + 3) >> 2
    ascii_chars = len(text.encode("ascii", "ignore"))
    non_ascii_chars = len(text) - ascii_chars
    return ((ascii_chars + 3) >> 2) + non_ascii_chars


def merge_read_spans(
    spans: list[dict],
    allowed_roles: tuple[str, ...] = ("primary", "auxiliary"),
) -> list[dict]:
    """按文件合并重叠或首尾连续的已读区间。"""
    by_path: dict[str, list[dict]] = {}
    for item in spans or []:
        if not isinstance(item, dict):
            continue
        role = str(item.get("role") or "")
        path = str(item.get("path") or "")
        if not path or role not in allowed_roles:
            continue
        try:
            start = int(item.get("start", 0))
            end = int(item.get("end", 0))
        except (TypeError, ValueError):
            continue
        if start < 1 or end < start:
            continue
        by_path.setdefault(path, []).append({
            "path": path,
            "start": start,
            "end": end,
            "role": role,
            "evidence_id": str(item.get("evidence_id") or ""),
        })

    merged: list[dict] = []
    for path in sorted(by_path):
        items = sorted(by_path[path], key=lambda x: (x["start"], x["end"]))
        for cur in items:
            ev_id = cur["evidence_id"]
            if merged and merged[-1]["path"] == path and cur["start"] <= merged[-1]["end"] + 1:
                prev = merged[-1]
                prev["end"] = max(prev["end"], cur["end"])
                if cur["role"] == "primary":
                    prev["role"] = "primary"
                if ev_id and ev_id not in prev["evidence_ids"]:
                    prev["evidence_ids"].append(ev_id)
                continue
            ev_ids = [ev_id] if ev_id else []
            merged.append({
                "path": path,
                "start": cur["start"],
                "end": cur["end"],
                "role": cur["role"],
                "evidence_id": ev_id,
                "evidence_ids": ev_ids,
            })
    return merged


def _classify_entry(entry: str) -> tuple[int, str]:
    stripped = entry.lstrip()
    if stripped.startswith("——"):
        return 0, "round_note"
    if stripped.startswith("（系统："):
        return 0, "system_feedback"
    if stripped.startswith("symbols（") and "/definition]" in stripped:
        return 1, "definition"
    if stripped.startswith("read ") or stripped.startswith("symbols（"):
        return 2, "call_or_evidence"
    return 3, "other"


def _read_entry_span(entry: str) -> dict | None:
    """从调查记录 read 条目首行解出路径、行区间与读取凭证。"""
    first = entry.splitlines()[0] if entry else ""
    m = READ_ENTRY_RE.match(first)
    if not m:
        return None
    ev = EVIDENCE_RE.search(first)
    return {
        "path": m.group(1),
        "start": int(m.group(2)),
        "end": int(m.group(3)),
        "evidence_id": ev.group(1) if ev else "",
    }


def _merge_intervals(ranges: list[tuple[int, int]]) -> list[tuple[int, int]]:
    """将若干闭区间合并为有序互不重叠区间列表。"""
    if not ranges:
        return []
    ordered = sorted(ranges)
    out = [ordered[0]]
    for s, e in ordered[1:]:
        ps, pe = out[-1]
        if s <= pe + 1:
            out[-1] = (ps, max(pe, e))
        else:
            out.append((s, e))
    return out


def _kept_segments(start: int, end: int, later_ranges: list[tuple[int, int]]) -> list[tuple[int, int]]:
    """行区间 start..end 减去后续读取已覆盖的行，返回连续保留段（O(R log R) 区间差）。"""
    if start > end:
        return []
    merged = _merge_intervals(later_ranges)
    if not merged:
        return [(start, end)]
    segments: list[tuple[int, int]] = []
    cur = start
    for s, e in merged:
        if e < cur:
            continue
        if s > end:
            break
        if cur < s:
            segments.append((cur, s - 1))
        cur = max(cur, e + 1)
        if cur > end:
            break
    if cur <= end:
        segments.append((cur, end))
    return segments


def _clip_read_entry(entry: str, later_ranges: list[tuple[int, int]]) -> str | None:
    """裁掉与后续读取交叠的重复行；全部行被覆盖时返回 None。

    快照不可变，同区间内容一致，裁剪不丢信息（后读条目仍完整呈现）。
    """
    if not later_ranges:
        return entry
    lines = entry.split("\n")
    body: list[tuple[int, str]] = []
    tail: list[str] = []
    for line in lines[1:]:
        m = NUMBERED_LINE_RE.match(line)
        if m:
            body.append((int(m.group(1)), line))
        else:
            tail.append(line)
    if not body:
        return entry
    merged = _merge_intervals(later_ranges)
    starts = [s for s, _ in merged]

    def covered(n: int) -> bool:
        idx = bisect.bisect_right(starts, n) - 1
        return idx >= 0 and n <= merged[idx][1]

    kept = [(n, text) for n, text in body if not covered(n)]
    if not kept:
        return None
    if len(kept) == len(body):
        return entry
    omitted = len(body) - len(kept)
    return "\n".join([lines[0]] + [text for _, text in kept] + tail +
                     [f"（与后续读取交叠的 {omitted} 行已省略，见后文读取）"])


def _truncate_to_budget(text: str, token_budget: int, byte_limit: int) -> str:
    """最终兜底：估算超预算时按前缀截断，保证组装结果严格不超过 byte_limit 与 token_budget。"""
    suffix = "\n（材料因预算上限硬截断，未展示部分请按需 read 回看）"
    suffix_bytes = len(suffix.encode("utf-8"))
    suffix_tokens = estimate_tokens(suffix)
    raw = text.encode("utf-8")
    if len(raw) <= byte_limit and estimate_tokens(text) <= token_budget:
        return text
    if byte_limit <= suffix_bytes or token_budget <= suffix_tokens:
        # 极小预算兜底：直接截断到严格预算内，绝不因后缀反而溢出。
        cut = raw[:max(0, byte_limit)].decode("utf-8", errors="ignore")
        while cut and estimate_tokens(cut) > max(0, token_budget):
            cut = cut[:len(cut) // 2]
        return cut
    if len(raw) > byte_limit:
        text = raw[:byte_limit - suffix_bytes].decode("utf-8", errors="ignore")
    if estimate_tokens(text) <= token_budget:
        return text
    target_tokens = max(0, token_budget - suffix_tokens)
    lo, hi = 0, len(text)  # 不变量：[:lo] 可容纳，[:hi] 超限
    while lo < hi:
        mid = (lo + hi + 1) // 2
        if estimate_tokens(text[:mid]) <= target_tokens:
            lo = mid
        else:
            hi = mid - 1
    return text[:lo] + suffix


def _build_head(
    goal: str,
    current_round: int,
    role: str,
    handoff: dict | None,
    business_rules: list[dict] | None,
    merged: list[dict],
    token_budget: int,
    byte_limit: int,
) -> tuple[list[str], str, int, int]:
    """组装头部材料，超预算时压缩可再生的区间清单与过长交接问题。

    返回 (head 行列表, rules_header, 头部占用 tokens, 头部占用 bytes)。
    """
    head = [
        f"审查目标：{goal}",
        f"当前角色：{role}｜当前第 {max(1, int(current_round))} 轮",
    ]
    rules_header = ""
    if business_rules:
        rules_header = "用户业务规则（JSON）：" + json.dumps(business_rules, ensure_ascii=False)
        head.insert(0, rules_header)
    if isinstance(handoff, dict) and handoff:
        parts = []
        if handoff.get("work_id"):
            parts.append(f"work_id={handoff['work_id']}")
        if handoff.get("context_revision"):
            parts.append(f"context_revision={handoff['context_revision']}")
        if handoff.get("open_question"):
            parts.append(f"待回答问题：{handoff['open_question']}")
        focus_files = (handoff.get("scope") or {}).get("focus_files") or []
        if focus_files:
            parts.append("优先读取文件：" + "、".join(focus_files))
        if handoff.get("missing_evidence_kind"):
            parts.append(f"缺失证据：{handoff['missing_evidence_kind']}")
        if parts:
            head.append("交接要点：" + "；".join(parts))

    if merged:
        span_text = "; ".join(f"{s['path']}:{s['start']}-{s['end']}" for s in merged)
        head.append(f"已读取区间（候选与排除引用只能落在以下合并区间内）：{span_text}")
    head.append("调查记录（按组别优先级选择，按时间序呈现）：")

    # 头部材料也受预算约束：先压缩可再生的区间清单与过长交接问题，
    # 目标与角色行不可省略。预留尾部省略汇总行约 96 tokens / 240 bytes。
    head_text = "\n".join(head)
    if estimate_tokens(head_text) + 96 > token_budget or len(head_text.encode("utf-8")) + 240 > byte_limit:
        for i, line in enumerate(head):
            if line.startswith("已读取区间"):
                head[i] = f"已读取区间（预算受限仅记总数：{len(merged)} 处合并区间；引用前请 read 回看原文）"
            elif line.startswith("交接要点：") and len(line) > 400:
                head[i] = line[:400] + "…（交接要点因预算截断）"
        head_text = "\n".join(head)
    used_tokens = estimate_tokens(head_text) + 96
    used_bytes = len(head_text.encode("utf-8")) + 240
    return head, rules_header, used_tokens, used_bytes


def _select_entries(
    log_entries: list[str],
    *,
    used_tokens: int,
    used_bytes: int,
    token_budget: int,
    byte_limit: int,
) -> tuple[
    list[tuple[int, int, str, str]],
    dict[int, dict],
    set[int],
    dict[int, str],
    list[dict],
    dict[int, list[tuple[int, int]]],
]:
    """预算主循环：按组别优先级选择记录，返回索引、span、保留与省略清单。

    返回 (indexed, entry_spans, kept_indices, entry_text, omitted_refs, later_ranges)。
    """
    indexed: list[tuple[int, int, str, str]] = []
    entry_spans: dict[int, dict] = {}
    for idx, entry in enumerate(log_entries):
        if not entry:
            continue
        prio, group = _classify_entry(entry)
        indexed.append((idx, prio, group, entry))
        span = _read_entry_span(entry)
        if span:
            entry_spans[idx] = span

    # 组别优先级越低数值越小优先保留；同组越新（idx 越大）越优先。
    # read 条目在同一组内天然按从新到旧遍历：先基于已保留的后续读取裁剪交叠行，
    # 再按裁剪后的真实增量扣减预算，避免重复行先占满预算挤掉早期有效证据；
    # 若后读本身因预算不足被淘汰，则不会进入 kept_by_path，不会误裁早读。
    ordered = sorted(indexed, key=lambda item: (item[1], -item[0]))
    kept_indices: set[int] = set()
    omitted_refs: list[dict] = []
    entry_text = {idx: entry for idx, _, _, entry in indexed}
    later_ranges: dict[int, list[tuple[int, int]]] = {}
    kept_by_path: dict[str, list[tuple[int, int]]] = {}

    def record_omitted(idx: int, prio: int, group: str, entry: str, reason: str) -> None:
        item = {
            "index": idx,
            "group": group,
            "priority": prio,
            "estimated_tokens": estimate_tokens(entry) + 1,
            "reason": reason,
            "preview": entry.splitlines()[0][:120],
        }
        span = entry_spans.get(idx)
        if span:
            item["path"] = span["path"]
            item["start"] = span["start"]
            item["end"] = span["end"]
        omitted_refs.append(item)

    for idx, prio, group, entry in ordered:
        candidate = entry
        span = entry_spans.get(idx)
        later_snapshot: list[tuple[int, int]] = []
        if span is not None:
            later_snapshot = list(kept_by_path.get(span["path"], []))
            clipped = _clip_read_entry(entry, later_snapshot)
            if clipped is None:
                record_omitted(idx, prio, group, entry, "superseded_by_later_read")
                continue
            candidate = clipped
        entry_tokens = estimate_tokens(candidate) + 1
        entry_bytes = len(candidate.encode("utf-8")) + 1
        if used_tokens + entry_tokens <= token_budget and used_bytes + entry_bytes <= byte_limit:
            kept_indices.add(idx)
            entry_text[idx] = candidate
            used_tokens += entry_tokens
            used_bytes += entry_bytes
            if span is not None:
                later_ranges[idx] = later_snapshot
                kept_by_path.setdefault(span["path"], []).append((span["start"], span["end"]))
        else:
            reason = "token_budget_exceeded" if used_tokens + entry_tokens > token_budget else "byte_limit_exceeded"
            record_omitted(idx, prio, group, entry, reason)

    return indexed, entry_spans, kept_indices, entry_text, omitted_refs, later_ranges


def _build_sent_refs(
    indexed: list[tuple[int, int, str, str]],
    entry_spans: dict[int, dict],
    kept_indices: set[int],
    later_ranges: dict[int, list[tuple[int, int]]],
) -> list[dict]:
    """按原始顺序为保留下来的 read 条目记录实际发送的行区间。"""
    sent_refs: list[dict] = []
    for idx, _, group, _ in indexed:
        if idx not in kept_indices or idx not in entry_spans:
            continue
        span = entry_spans[idx]
        # 部分交叠被裁剪后按实际发送的连续段记录。
        for seg_start, seg_end in _kept_segments(span["start"], span["end"], later_ranges.get(idx, [])):
            sent_refs.append({
                "path": span["path"],
                "start": seg_start,
                "end": seg_end,
                "evidence_id": span["evidence_id"],
                "group": group,
            })
    return sent_refs


def select_materials(
    goal: str,
    current_round: int,
    read_spans: list[dict],
    log_entries: list[str],
    *,
    role: str = "worker",
    handoff: dict | None = None,
    business_rules: list[dict] | None = None,
    max_context_tokens: int = DEFAULT_MAX_CONTEXT_TOKENS,
    system_tokens: int = DEFAULT_SYSTEM_TOKENS,
    output_reserve_tokens: int = DEFAULT_OUTPUT_RESERVE_TOKENS,
    verifier_reserve_tokens: int = DEFAULT_VERIFIER_RESERVE_TOKENS,
    byte_limit: int = DEFAULT_BYTE_LIMIT,
) -> dict:
    """在 Token 上限与单回合字节封顶内分组选择调查材料并保留省略清单。"""
    reserve_verify = 0 if role == "verifier" else verifier_reserve_tokens
    token_budget = max(
        256,
        max_context_tokens - system_tokens - output_reserve_tokens - reserve_verify,
    )

    merged = merge_read_spans(read_spans)
    head, rules_header, used_tokens, used_bytes = _build_head(
        goal, current_round, role, handoff, business_rules, merged, token_budget, byte_limit,
    )
    indexed, entry_spans, kept_indices, entry_text, omitted_refs, later_ranges = _select_entries(
        log_entries or [],
        used_tokens=used_tokens,
        used_bytes=used_bytes,
        token_budget=token_budget,
        byte_limit=byte_limit,
    )

    omitted_refs.sort(key=lambda item: item["index"])
    kept_entries = [entry_text[idx] for idx, _, _, _ in indexed if idx in kept_indices]
    lines = list(head) + kept_entries
    if omitted_refs:
        omitted_preview = "、".join(item["group"] for item in omitted_refs[:4])
        lines.append(
            f"（上下文预算上限 {token_budget} tokens：已省略 {len(omitted_refs)} 条较早或低优先级记录 [{omitted_preview}]，必要时请用 read 再次获取原文）"
        )
    # 最终兜底：任何组装路径的结果都必须落在预算内（如目标文本本身超长）。
    materials = _truncate_to_budget("\n".join(lines), token_budget, byte_limit)
    if rules_header and not materials.startswith(rules_header + "\n"):
        raise ProtocolError("业务规则超过模型上下文容量，本轮未发送请求")

    sent_refs = _build_sent_refs(indexed, entry_spans, kept_indices, later_ranges)
    return {
        "materials": materials,
        "estimated_tokens": estimate_tokens(materials),
        "token_budget": token_budget,
        "sent_refs": sent_refs,
        "omitted_refs": omitted_refs,
    }
