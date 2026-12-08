"""归约收口 Agent（Synthesizer）：对多路并行产出的已复核候选做跨文件根因去重与组合攻击链合成。"""

import json
import threading

from . import harness, profiler, tool_schemas
from .base_agent import MAX_CONSECUTIVE_FORMAT_ERRORS, BaseAgent, parse_decision

SYNTHESIZER_INSTRUCTION = """你是安全审查归约收口专家（Synthesizer）。
上游多路并行 Worker 已完成取证，且 Verifier/Arbiter 已完成独立复核。你的任务是对已通过复核的候选列表（C1..Cn）做最终语义归约：
1. **跨文件根因去重（duplicate_groups）**：只有多个候选实质指向同一代码根因、且对应同一处修复动作时才允许合并；两个需要不同修复方案的问题（即使代码行区间相交）严禁合并！指定描述与证据最完整的一条作为 keep，其余重复项列入 merge。
2. **组合攻击链合成（attack_chains）**：仅当源码依据能够明确证明前置漏洞的输出/凭据/状态直接作为后置漏洞的输入或权限前提时才输出攻击链，每跳须说明源码依据；若不存在充分的源码关联依据，直接返回空数组 `[]` 即为正确结果，禁止牵强拼凑。

原则：
- 只做归约、去重与组合研判，禁止编造清单外的新漏洞或篡改原始证据位置。
- 直接调用 submit_synthesis 提交结构化结果（或输出 {"synthesis": {...}} JSON），1 轮完成。
- 代码标识符与路由保持英文原文，说明用中文。
"""


def run_synthesizer(
    channel,
    tools,
    llm,
    report: dict,
    *,
    goal: str = "",
    cancel_event: threading.Event | None = None,
) -> tuple[dict, dict | None]:
    """对报告候选执行语义根因去重与攻击链合成，严格保留原证据与 verification_review。"""
    candidates = list(report.get("candidates") or [])
    if len(candidates) < 2:
        return report, None

    agent = BaseAgent(
        channel,
        tools,
        llm,
        goal or "对已复核漏洞候选执行跨文件根因去重与组合攻击链合成",
        role="synthesizer",
        purpose="summarize",
        work_id="SYN1",
        instruction=SYNTHESIZER_INSTRUCTION,
        cancel_event=cancel_event,
        tool_defs=tool_schemas.synthesizer_tool_schemas(),
    )

    brief = profiler.format_profile_brief(report.get("business_profile"))
    if brief:
        agent._log.append(brief)

    summary_items = []
    for idx, c in enumerate(candidates, start=1):
        loc = c.get("location") if isinstance(c.get("location"), dict) else {}
        vr = c.get("verification_review") if isinstance(c.get("verification_review"), dict) else {}
        summary_items.append({
            "id": f"C{idx}",
            "title": str(c.get("title") or ""),
            "cwe": str(c.get("cwe") or ""),
            "location": f"{loc.get('path', '')}:{loc.get('start', 0)}-{loc.get('end', 0)}",
            "verification_status": str(vr.get("status") or ""),
            "description": str(c.get("description") or "")[:360],
            "impact": str(c.get("impact") or "")[:200],
        })
    agent._log.append("待归约候选清单：\n" + json.dumps(summary_items, ensure_ascii=False, indent=2))

    def _validate(raw: dict) -> tuple[dict | None, str | None]:
        dup = raw.get("duplicate_groups", [])
        chains = raw.get("attack_chains", [])
        if dup is None:
            dup = []
        if chains is None:
            chains = []
        if not isinstance(dup, list) or not isinstance(chains, list):
            return None, "duplicate_groups 与 attack_chains 必须为数组"
        return {"duplicate_groups": dup, "attack_chains": chains}, None

    outcome = harness.run_agent_loop(
        agent,
        harness.LoopConfig(
            finish_tool="submit_synthesis",
            finish_json_key="synthesis",
            validate_finish=_validate,
            parse_json_decision=parse_decision,
            max_rounds=2,
            max_format_errors=MAX_CONSECUTIVE_FORMAT_ERRORS,
            round_label="归约研判",
            parallel_tools=False,
            hard_nudge="（系统：请直接调用 submit_synthesis 提交去重分组与组合攻击链。）",
        ),
    )
    if outcome.status != "concluded" or not isinstance(outcome.result, dict):
        return report, agent.snapshot()

    updated = _apply_synthesis(report, outcome.result)
    return updated, agent.snapshot()


def _parse_cid(raw: object, total: int) -> int | None:
    text = str(raw or "").strip().upper()
    if text.startswith("C"):
        text = text[1:]
    try:
        idx = int(text) - 1
    except ValueError:
        return None
    return idx if 0 <= idx < total else None


def merge_candidate_evidence(
    keep: dict,
    extra: dict,
    *,
    require_multiple_sources: bool = False,
    source_order: tuple[dict, dict] | None = None,
) -> dict:
    """将重复候选的 refs / rule_ids / trace_steps / merged_from 无损合并到主保留条目。"""
    merged = dict(keep)
    refs = list(keep.get("refs") or [])
    for r in extra.get("refs") or []:
        if isinstance(r, dict) and r not in refs:
            refs.append(r)
    if refs:
        merged["refs"] = refs
    rule_ids = list(keep.get("rule_ids") or [])
    for rid in extra.get("rule_ids") or []:
        if isinstance(rid, str) and rid and rid not in rule_ids:
            rule_ids.append(rid)
    if rule_ids:
        merged["rule_ids"] = rule_ids
    steps = list(keep.get("trace_steps") or [])
    for st in extra.get("trace_steps") or []:
        if isinstance(st, dict) and st not in steps:
            steps.append(st)
    if steps:
        merged["trace_steps"] = steps
    first, second = source_order if source_order is not None else (keep, extra)
    first_merged = first.get("merged_from") if isinstance(first.get("merged_from"), list) else []
    second_merged = second.get("merged_from") if isinstance(second.get("merged_from"), list) else []
    sources: list[str] = []
    for sid in (first.get("source_id"), *first_merged, second.get("source_id"), *second_merged):
        if isinstance(sid, str) and sid and sid not in sources:
            sources.append(sid)
    if len(sources) > (1 if require_multiple_sources else 0):
        merged["merged_from"] = sources
    elif not isinstance(merged.get("merged_from"), list):
        merged.pop("merged_from", None)
    return merged


def _merge_candidate_evidence(keep: dict, extra: dict) -> dict:
    return merge_candidate_evidence(keep, extra)


def _apply_synthesis(report: dict, synthesis: dict) -> dict:
    candidates = [dict(c) for c in (report.get("candidates") or [])]
    for c in candidates:
        if "merged_from" in c and not isinstance(c.get("merged_from"), list):
            c.pop("merged_from", None)
    total = len(candidates)
    # old_idx -> canonical keep_idx
    redirect: dict[int, int] = {}
    redirect_targets: set[int] = set()
    for group in synthesis.get("duplicate_groups") or []:
        if not isinstance(group, dict):
            continue
        keep_idx = _parse_cid(group.get("keep"), total)
        if keep_idx is None:
            continue
        while keep_idx in redirect:
            keep_idx = redirect[keep_idx]
        for m_raw in group.get("merge") or []:
            m_idx = _parse_cid(m_raw, total)
            if m_idx is None or m_idx == keep_idx or m_idx in redirect:
                continue
            # 防止链式环或把别人已指向的 keep 覆盖掉。
            if m_idx in redirect_targets:
                continue
            candidates[keep_idx] = _merge_candidate_evidence(candidates[keep_idx], candidates[m_idx])
            redirect[m_idx] = keep_idx
            redirect_targets.add(keep_idx)

    new_candidates: list[dict] = []
    old_to_new: dict[int, int] = {}
    for old_idx, cand in enumerate(candidates):
        if old_idx in redirect:
            continue
        old_to_new[old_idx] = len(new_candidates)
        new_candidates.append(cand)
    for old_idx, keep_idx in redirect.items():
        if keep_idx in old_to_new:
            old_to_new[old_idx] = old_to_new[keep_idx]

    chains: list[dict] = []
    for ch in synthesis.get("attack_chains") or []:
        if not isinstance(ch, dict):
            continue
        title = str(ch.get("title") or "").strip()
        if not title:
            continue
        sev = str(ch.get("severity") or "high").strip().lower()
        if sev not in ("critical", "high", "medium"):
            sev = "high"
        mapped_indices: list[int] = []
        for raw_cid in ch.get("candidate_ids") or []:
            old_idx = _parse_cid(raw_cid, total)
            if old_idx is not None and old_idx in old_to_new:
                new_idx = old_to_new[old_idx]
                if new_idx not in mapped_indices:
                    mapped_indices.append(new_idx)
        if len(mapped_indices) < 2:
            continue
        steps = [str(s).strip() for s in (ch.get("steps") or []) if isinstance(s, str) and s.strip()]
        chains.append({
            "title": title,
            "severity": sev,
            "candidate_indices": mapped_indices,
            "steps": steps,
            "business_impact": str(ch.get("business_impact") or "").strip(),
        })

    updated = dict(report)
    updated["candidates"] = new_candidates
    updated["attack_chains"] = chains
    return updated
