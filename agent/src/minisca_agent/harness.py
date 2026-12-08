"""统一 AgentHarness 执行引擎：收口多角色调查循环、单轮并发工具调用、死循环检测与软硬收敛。"""

from concurrent.futures import ThreadPoolExecutor
from dataclasses import dataclass
import json
from typing import Any, Callable

from . import protocol

# 只读且无本地共享状态竞争的工具允许单轮内并发执行。
_CONCURRENT_SAFE_TOOLS = frozenset({"tree", "search", "read", "read_symbol", "symbols", "semgrep", "skill_read", "eval_expr", "cwe_guide"})


@dataclass
class LoopConfig:
    finish_tool: str
    finish_json_key: str
    validate_finish: Callable[[dict], tuple[Any | None, str | None]]
    parse_json_decision: Callable[[str], dict | None]
    max_rounds: int | None = None
    max_format_errors: int = 3
    soft_nudge: str = ""
    hard_nudge: str = ""
    round_label: str = "工具调查"
    parallel_tools: bool = True
    on_before_turn: Callable[[], None] | None = None
    on_json_decision: Callable[[dict], None] | None = None


@dataclass
class LoopOutcome:
    status: str  # concluded | denied | format_error | max_rounds | cancelled
    result: Any = None
    error: str = ""
    note: str = ""
    response: dict | None = None


def run_agent_loop(agent, cfg: LoopConfig) -> LoopOutcome:
    """运行统一的多轮 Agent 调查循环，供所有角色共享并发工具、防空转与软硬收口能力。"""
    consecutive_format_errors = 0
    recent_signatures: list[str] = []
    stagnant_rounds = 0
    final_grace_used = False

    while cfg.max_rounds is None or agent._round < cfg.max_rounds or final_grace_used:
        if agent._is_cancelled():
            agent._report_round(status="denied", error="user_cancelled")
            return LoopOutcome(status="cancelled", error="user_cancelled")

        is_grace_turn = final_grace_used
        final_grace_used = False
        agent._round += 1
        if cfg.on_before_turn is not None:
            cfg.on_before_turn()

        final_round = is_grace_turn or (cfg.max_rounds is not None and agent._round >= cfg.max_rounds)
        if cfg.max_rounds is not None and not is_grace_turn:
            if agent._round == cfg.max_rounds - 1 and cfg.soft_nudge:
                _inject_nudge(agent, cfg.soft_nudge)
            elif agent._round == cfg.max_rounds:
                # 保持 agent._tool_defs 前缀稳定以保护供应商 Prompt Cache，仅通过硬收口提示与温和拦截收尾。
                if cfg.hard_nudge:
                    _inject_nudge(agent, cfg.hard_nudge)

        # 第 2 轮起已有增量 self._messages，跳过无用的全量 select_materials() 重建；
        # 仅首轮或未启用 _messages 的兼容路径调用 _select_materials()。
        selection = None
        if not getattr(agent, "_messages", None):
            selection = agent._select_materials()
            agent._omitted_refs = list(selection.get("omitted_refs") or [])
            agent._sent_refs = list(selection.get("sent_refs") or [])
        response = agent._call_model(selection)
        if not response.get("ok"):
            reason = str(response.get("reason") or "unknown")
            agent._report_round(status="denied", error=reason)
            return LoopOutcome(status="denied", error=reason, response=response)

        content = str(response.get("content") or "")
        raw_tool_calls = response.get("tool_calls") or []
        spans_before = len(agent._read_spans)

        if isinstance(raw_tool_calls, list) and raw_tool_calls:
            outcome, action_sig, intercepted = _handle_native_turn(
                agent, cfg, content, raw_tool_calls, response.get("usage"), final_round=final_round,
            )
            if outcome is not None:
                if outcome.status == "concluded":
                    return outcome
                if outcome.status == "format_error":
                    consecutive_format_errors += 1
                    if consecutive_format_errors < cfg.max_format_errors:
                        if final_round and not is_grace_turn:
                            final_grace_used = True
                        continue
                    return outcome
            if intercepted and not is_grace_turn:
                final_grace_used = True
            consecutive_format_errors = 0
            stagnant_rounds = _track_stagnation(
                agent, cfg.finish_tool, action_sig, spans_before, recent_signatures, stagnant_rounds,
            )
            continue

        decision = cfg.parse_json_decision(content)
        if decision is None:
            consecutive_format_errors += 1
            feedback = (
                f"（系统：上一轮回复不是有效调查行动或结论，已忽略；请使用原生工具调用，"
                f"或输出单个 JSON 对象——actions 或 {cfg.finish_json_key}，不要输出散文。）"
            )
            if consecutive_format_errors < cfg.max_format_errors:
                agent._log.append(feedback)
                agent._append_assistant_and_tool_results(content, None, [("", feedback)])
                continue
            agent._report_round(status="format_error", error="回复不符合调查协议")
            return LoopOutcome(status="format_error", error="回复不符合调查协议")

        note = str(decision.get("note") or "")
        if cfg.on_json_decision is not None:
            cfg.on_json_decision(decision)

        if cfg.finish_json_key in decision and decision.get(cfg.finish_json_key) is not None and not decision.get("actions"):
            raw_finish = decision[cfg.finish_json_key]
            if isinstance(raw_finish, dict):
                validated, err = cfg.validate_finish(raw_finish)
            else:
                validated, err = cfg.validate_finish({cfg.finish_json_key: raw_finish})
            if err is None and validated is not None:
                agent._report_round(status="concluded", note=note, usage=response.get("usage"))
                return LoopOutcome(status="concluded", result=validated, note=note, response=response)
            consecutive_format_errors += 1
            feedback = f"（系统：{cfg.finish_json_key} 校验未通过（{err}），请修正后重发。）"
            agent._report_round(status="format_error", note=note, usage=response.get("usage"), error=err or "结论校验失败")
            if consecutive_format_errors < cfg.max_format_errors:
                agent._log.append(feedback)
                agent._append_assistant_and_tool_results(content, None, [("", feedback)])
                continue
            return LoopOutcome(status="format_error", error=err or "结论校验失败", note=note)

        actions = decision.get("actions")
        if not isinstance(actions, list) or not actions:
            consecutive_format_errors += 1
            feedback = (
                f"（系统：上一轮 JSON 缺少 actions 或 {cfg.finish_json_key}（note={note[:60]}），"
                "请按协议补全后重发。）"
            )
            if consecutive_format_errors < cfg.max_format_errors:
                agent._log.append(feedback)
                agent._append_assistant_and_tool_results(content, None, [("", feedback)])
                continue
            agent._report_round(status="format_error", note=note, error=f"回复缺少 actions 或 {cfg.finish_json_key}")
            return LoopOutcome(status="format_error", error=f"回复缺少 actions 或 {cfg.finish_json_key}", note=note)

        consecutive_format_errors = 0
        if final_round:
            intercept_msg = (
                f"（系统：已到达最后收口轮次，不再执行调查工具；"
                f"请立即基于已读源码证据输出 {cfg.finish_json_key} 或调用 {cfg.finish_tool} 提交结论。）"
            )
            agent._log.append(intercept_msg)
            agent._append_assistant_and_tool_results(content, None, [("", intercept_msg)])
            agent._report_round(status="ok", note=note or "最后轮次收口拦截", usage=response.get("usage"))
            if not is_grace_turn:
                final_grace_used = True
            continue
        agent._log.append(f"—— 第 {agent._round} 轮：{note or cfg.round_label}")
        outputs = _execute_actions(agent, actions, parallel=cfg.parallel_tools)
        agent._append_assistant_and_tool_results(content, None, [("", out) for out in outputs])
        agent._report_round(status="ok", note=note, actions=actions, usage=response.get("usage"))
        action_sig = _actions_signature(actions)
        stagnant_rounds = _track_stagnation(
            agent, cfg.finish_tool, action_sig, spans_before, recent_signatures, stagnant_rounds,
        )

    return LoopOutcome(status="max_rounds", error=f"已达到最大轮次上限 {cfg.max_rounds}")


def _handle_native_turn(
    agent,
    cfg: LoopConfig,
    content: str,
    tool_calls: list[dict],
    usage: dict | None,
    *,
    final_round: bool = False,
) -> tuple[LoopOutcome | None, str, bool]:
    parsed_actions: list[tuple[str, dict]] = []
    submit_calls: list[tuple[str, dict]] = []
    parse_err = ""

    for idx, tc in enumerate(tool_calls):
        call_id = str(tc.get("id") or f"call_{agent._round}_{idx}")
        fn = tc.get("function") or {}
        name = str(fn.get("name") or "").strip()
        raw_args = fn.get("arguments")
        try:
            args = json.loads(raw_args) if isinstance(raw_args, str) else (raw_args or {})
        except json.JSONDecodeError as exc:
            parse_err = f"工具 {name} 参数 JSON 无效: {exc.msg}"
            parsed_actions.append((call_id, {"tool": "__invalid__", "error": parse_err}))
            continue
        if not isinstance(args, dict):
            parse_err = f"工具 {name} 参数必须是 JSON 对象"
            parsed_actions.append((call_id, {"tool": "__invalid__", "error": parse_err}))
            continue
        if name == cfg.finish_tool:
            submit_calls.append((call_id, args))
        else:
            parsed_actions.append((call_id, {"tool": name, **args}))

    submit_payload = submit_calls[-1][1] if submit_calls else None

    if submit_payload is not None and (not parsed_actions or final_round):
        validated, err = cfg.validate_finish(submit_payload)
        if err is None and validated is not None:
            note = content.strip()[:120]
            agent._report_round(status="concluded", note=note, usage=usage)
            return LoopOutcome(status="concluded", result=validated, note=note), "", False
        err_msg = f"{cfg.finish_tool} 校验未通过（{err}），请修正后重新调用 {cfg.finish_tool}。"
        agent._log.append(f"（系统：{err_msg}）")
        intercept_results = [
            (cid, f"（系统：最后收口轮次已跳过非提交工具调用，请专注修正 {cfg.finish_tool}。）")
            for cid, _ in parsed_actions
        ]
        # 为本轮每个 finish_tool 调用都回写 tool_call_id 应答，保持与 assistant.tool_calls 严格 1:1 匹配。
        for cid, _ in submit_calls:
            intercept_results.append((cid, err_msg))
        agent._append_assistant_and_tool_results(content, tool_calls, intercept_results)
        agent._report_round(status="format_error", note=content.strip()[:120], usage=usage, error=err_msg)
        return LoopOutcome(status="format_error", error=err_msg), "", False

    note = content.strip()[:120]
    if final_round and parsed_actions:
        intercept_msg = (
            f"（系统：已到达最后收口轮次，不再执行调查工具；"
            f"请立即基于已读源码证据调用 {cfg.finish_tool} 提交最终结论。）"
        )
        agent._log.append(f"—— 第 {agent._round} 轮：最后轮次收口拦截")
        agent._log.append(intercept_msg)
        tool_results = [(cid, intercept_msg) for cid, _ in parsed_actions]
        agent._append_assistant_and_tool_results(content, tool_calls, tool_results)
        agent._report_round(status="ok", note=note or "最后轮次收口拦截", usage=usage)
        return None, "", True

    agent._log.append(f"—— 第 {agent._round} 轮：{note or cfg.round_label}")

    valid_indices: list[int] = []
    executed_actions: list[dict] = []
    raw_outputs: list[str] = [""] * len(parsed_actions)
    for i, (_cid, action) in enumerate(parsed_actions):
        if action.get("tool") == "__invalid__":
            out = f"[参数无效] {action.get('error', '')}"
            raw_outputs[i] = out
            agent._log.append(out)
        else:
            valid_indices.append(i)
            executed_actions.append(action)

    exec_outs = _execute_actions(agent, executed_actions, parallel=cfg.parallel_tools)
    for idx_in_valid, out in zip(valid_indices, exec_outs):
        raw_outputs[idx_in_valid] = out

    tool_results: list[tuple[str, str]] = [
        (call_id, out) for (call_id, _action), out in zip(parsed_actions, raw_outputs)
    ]

    for cid, _ in submit_calls:
        tool_results.append((
            cid,
            f"（系统：请勿在同一轮混用调查工具与 {cfg.finish_tool}，请审阅本轮结果后再提交结论。）",
        ))

    agent._append_assistant_and_tool_results(content, tool_calls, tool_results)
    agent._report_round(status="ok", note=note, actions=executed_actions, usage=usage)
    if parse_err and not executed_actions:
        return LoopOutcome(status="format_error", error=parse_err), "", False
    return None, _actions_signature(executed_actions), False


def _execute_actions(agent, actions: list[dict], *, parallel: bool) -> list[str]:
    """在真实 Channel 下对同轮多个独立只读工具并发执行，保留确定性返回顺序。"""
    if not actions:
        return []
    can_parallel = (
        parallel
        and len(actions) >= 2
        and isinstance(agent._channel, protocol.Channel)
        and all(isinstance(a, dict) and str(a.get("tool") or "") in _CONCURRENT_SAFE_TOOLS for a in actions)
    )
    if not can_parallel:
        outputs: list[str] = []
        for action in actions:
            if agent._is_cancelled():
                break
            if not isinstance(action, dict):
                out = f"跳过无效行动：{action!r}"
            else:
                out = agent._act(action)
            agent._log.append(out)
            outputs.append(out)
        return outputs

    def _run_one(act: dict) -> str:
        if agent._is_cancelled():
            return "[已取消]"
        return agent._act(act)

    with ThreadPoolExecutor(max_workers=min(4, len(actions))) as pool:
        outputs = list(pool.map(_run_one, actions))
    for out in outputs:
        agent._log.append(out)
    return outputs


def _actions_signature(actions: list[dict]) -> str:
    try:
        return json.dumps(actions, ensure_ascii=False, sort_keys=True)
    except TypeError:
        return repr(actions)


def _track_stagnation(
    agent,
    finish_tool: str,
    action_sig: str,
    spans_before: int,
    recent_signatures: list[str],
    stagnant_rounds: int,
) -> int:
    """检测重复相同工具调用或连续空转（未新增源码读取），适时注入纠偏提示打破死循环。"""
    if not action_sig:
        return 0
    repeated = action_sig in recent_signatures[-3:]
    no_new_reads = len(agent._read_spans) == spans_before
    recent_signatures.append(action_sig)
    if len(recent_signatures) > 8:
        del recent_signatures[:-8]

    if repeated:
        _inject_nudge(
            agent,
            f"（系统：检测到重复执行了与近期完全相同的工具调用，请勿原地打转；"
            f"请换用新的文件路径/符号继续追踪，或基于已有证据直接调用 {finish_tool} 收口。）",
        )
        return stagnant_rounds + 1

    if no_new_reads:
        stagnant_rounds += 1
        if stagnant_rounds == 3:
            _inject_nudge(
                agent,
                f"（系统：已连续 3 轮未新增源码读取；如现有证据已足够得出结论请直接调用 {finish_tool}，"
                "否则请用 read/read_symbol 读取尚未查看的目标代码。）",
            )
        return stagnant_rounds

    return 0


def _inject_nudge(agent, message: str) -> None:
    agent._log.append(message)
    if agent._messages:
        agent._messages.append({"role": "user", "content": message})
