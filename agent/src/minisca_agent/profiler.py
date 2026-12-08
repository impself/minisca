"""自动业务背景分析 Agent（BusinessProfiler）：只读提炼项目业务画像，区分源码依据、推断与未知。"""

import json
import threading

from . import harness, protocol, tool_schemas
from .base_agent import MAX_CONSECUTIVE_FORMAT_ERRORS, BaseAgent, parse_decision

PROFILER_INSTRUCTION = """你是软件业务架构与威胁建模分析师（BusinessProfiler）。
在深入漏洞审查前，你的职责是在 2-4 轮内通过只读工具（tree / search / symbols / read / read_symbol）快速摸清该项目的真实业务背景，产出结构化《业务背景画像》，帮助下游安全审计员结合实际业务发现越权、逻辑缺陷与高危漏洞。

你可以使用原生工具调用（submit_business_profile 及只读探索工具），也可以每轮回复一个 JSON 对象：
一、读取 README、目录、路由、数据模型或鉴权中间件：
{"actions": [
  {"tool": "read", "path": "相对路径", "start": 1, "end": 300},
  {"tool": "search", "needle": "关键字或正则", "regex": false, "context_lines": 2, "limit": 30},
  {"tool": "symbols", "path": "可选路径", "mode": "definitions", "limit": 50}
], "note": "业务摸底目的"}

二、提交业务背景画像：
{"business_profile": {
  "summary": "2-4 句概括项目定位、服务对象与核心业务功能（中文）",
  "domain": "业务域与技术栈（如：多租户订单与支付系统 / Python Flask + SQLite）",
  "roles": [
    {"name": "角色名（如匿名访客/普通用户/管理员）", "permissions": "该角色可执行的操作与边界", "basis": "source|inferred", "refs": [{"path": "相对路径", "start": 1, "end": 20}]}
  ],
  "core_flows": [
    {"name": "核心业务流程（如注册登录/下单支付/文件导出）", "assets": "涉及的关键数据或资金资产", "entrypoints": ["/api/orders"], "basis": "source|inferred", "refs": [{"path": "相对路径", "start": 1, "end": 20}]}
  ],
  "trust_boundaries": [
    {"boundary": "信任边界名称（如 外部HTTP请求->业务控制器->数据库）", "detail": "边界两侧的输入、鉴权或隔离说明", "basis": "source|inferred"}
  ],
  "security_assumptions": [
    {"kind": "source|inferred|unknown", "detail": "源码可见防线、合理推断前提或源码未体现的未知假设", "refs": [{"path": "相对路径", "start": 1, "end": 10}]}
  ],
  "audit_priorities": [
    "结合上述业务最值得优先排查的 3-6 个业务与技术高危审计重点"
  ]
}}

原则：
- 严格区分源码依据（source，必须附带你在本会话亲自 read 过的 refs 行区间）、推断（inferred）与未知（unknown），禁止编造源码里不存在的业务规则或未读行号。
- 保持精炼、速战速决（优先读 README/入口路由/核心模型/鉴权文件），不要在业务摸底阶段逐行深挖漏洞细节。
- 路径、路由与代码标识符保持英文原文，说明用中文。
"""


def run_business_profiler(
    channel,
    tools,
    llm,
    *,
    goal: str,
    surface: dict | None = None,
    cancel_event: threading.Event | None = None,
) -> tuple[dict | None, dict]:
    """执行只读业务背景画像分析，返回 (validated_profile_or_none, profiler_snapshot)。"""
    profiler = BaseAgent(
        channel,
        tools,
        llm,
        goal or "梳理项目业务定位、角色权限、核心业务流程与信任边界",
        role="profiler",
        purpose="plan",
        work_id="BP1",
        instruction=PROFILER_INSTRUCTION,
        cancel_event=cancel_event,
        tool_defs=tool_schemas.profiler_tool_schemas(),
    )
    file_count = 0
    if tools is not None:
        try:
            tree = tools.tree(limit=200)
            if tools.ok(tree):
                files = [str(f.get("path", "")) for f in (tree.get("files") or [])]
                file_count = int(tree.get("total") or len(files))
                profiler._log.append("快照文件清单：\n" + "\n".join(files))
        except protocol.ProtocolError:
            pass
    if surface is not None:
        entries = [
            {k: entry[k] for k in ("id", "kind", "method", "route", "handler_symbol", "path", "start", "end")}
            for entry in (surface.get("entrypoints") or [])[:60]
            if isinstance(entry, dict)
        ]
        if entries:
            profiler._log.append("静态识别入口摘要：\n" + json.dumps(entries, ensure_ascii=False))

    max_rounds = _profiler_max_rounds(file_count)

    def _validate(raw: dict) -> tuple[dict | None, str | None]:
        if isinstance(raw.get("summary"), str) and raw["summary"].strip():
            return _validate_profile(profiler, raw), None
        return None, "submit_business_profile 缺少非空 summary 字段"

    outcome = harness.run_agent_loop(
        profiler,
        harness.LoopConfig(
            finish_tool="submit_business_profile",
            finish_json_key="business_profile",
            validate_finish=_validate,
            parse_json_decision=parse_decision,
            max_rounds=max_rounds,
            max_format_errors=MAX_CONSECUTIVE_FORMAT_ERRORS,
            round_label="业务摸底",
            soft_nudge="（系统：业务摸底即将进入最后一轮，如核心角色、流程与信任边界已明确请直接调用 submit_business_profile 提交，或仅补充最关键的 1-2 份源码。）",
            hard_nudge="（系统：已到达业务摸底最后一轮，请立即基于已读源码调用 submit_business_profile 提交结构化业务背景画像，禁止继续读文件。）",
        ),
    )
    if outcome.status == "concluded":
        return outcome.result, profiler.snapshot()
    return None, profiler.snapshot()


def _profiler_max_rounds(file_count: int) -> int:
    """按快照文件规模自适应决定业务摸底上限：小仓 8 轮、中仓 12 轮、大仓 15 轮。"""
    if file_count > 150:
        return 15
    if file_count > 30:
        return 12
    return 8


def _validated_refs(profiler: BaseAgent, raw_refs) -> list[dict]:
    out: list[dict] = []
    for loc in raw_refs or []:
        if not isinstance(loc, dict) or not loc.get("path"):
            continue
        try:
            start = int(loc.get("start") or 0)
            end = int(loc.get("end") or start)
        except (TypeError, ValueError):
            continue
        if start < 1 or end < start or not profiler._in_read_span(str(loc["path"]), start, end):
            continue
        ref = profiler._refs_for(str(loc["path"]), start, end)
        if ref.get("evidence_id") and ref not in out:
            out.append(ref)
    return out


def _norm_basis(raw: object, has_refs: bool, allow_unknown: bool = False) -> str:
    val = str(raw or "").strip().lower()
    if allow_unknown and val == "unknown":
        return "unknown"
    if val == "source" and has_refs:
        return "source"
    if val == "source" and not has_refs:
        return "inferred"
    return "inferred"


def _validate_profile(profiler: BaseAgent, raw: dict) -> dict:
    """校验并规范化业务背景画像：仅保留已读凭证引用，无源码依据者不得标为 source。"""
    roles = []
    for item in raw.get("roles") or []:
        if not isinstance(item, dict) or not str(item.get("name") or "").strip():
            continue
        refs = _validated_refs(profiler, item.get("refs"))
        roles.append({
            "name": str(item.get("name") or "").strip(),
            "permissions": str(item.get("permissions") or "").strip(),
            "basis": _norm_basis(item.get("basis"), bool(refs)),
            "refs": refs,
        })

    core_flows = []
    for item in raw.get("core_flows") or []:
        if not isinstance(item, dict) or not str(item.get("name") or "").strip():
            continue
        refs = _validated_refs(profiler, item.get("refs"))
        eps = [str(e).strip() for e in (item.get("entrypoints") or []) if isinstance(e, str) and e.strip()]
        core_flows.append({
            "name": str(item.get("name") or "").strip(),
            "assets": str(item.get("assets") or "").strip(),
            "entrypoints": eps,
            "basis": _norm_basis(item.get("basis"), bool(refs)),
            "refs": refs,
        })

    trust_boundaries = []
    for item in raw.get("trust_boundaries") or []:
        if not isinstance(item, dict) or not str(item.get("boundary") or "").strip():
            continue
        trust_boundaries.append({
            "boundary": str(item.get("boundary") or "").strip(),
            "detail": str(item.get("detail") or "").strip(),
            "basis": "source" if str(item.get("basis") or "").lower() == "source" and bool(profiler._read_spans) else "inferred",
        })

    assumptions = []
    for item in raw.get("security_assumptions") or []:
        if not isinstance(item, dict) or not str(item.get("detail") or "").strip():
            continue
        refs = _validated_refs(profiler, item.get("refs"))
        assumptions.append({
            "kind": _norm_basis(item.get("kind"), bool(refs), allow_unknown=True),
            "detail": str(item.get("detail") or "").strip(),
            "refs": refs,
        })

    priorities = [
        str(p).strip() for p in (raw.get("audit_priorities") or [])
        if isinstance(p, str) and p.strip()
    ][:8]

    return {
        "summary": str(raw.get("summary") or "").strip(),
        "domain": str(raw.get("domain") or "").strip(),
        "roles": roles,
        "core_flows": core_flows,
        "trust_boundaries": trust_boundaries,
        "security_assumptions": assumptions,
        "audit_priorities": priorities,
        "files_analyzed": sorted({s["path"] for s in profiler._read_spans}),
    }


def format_profile_brief(profile: dict | None) -> str:
    """将业务画像压缩为高密度背景简报，供 Planner / Worker 结合真实业务找洞。"""
    if not isinstance(profile, dict) or not profile.get("summary"):
        return ""
    lines = ["[自动业务背景画像（只读参考，结论仍须以源码取证为准）]"]
    if profile.get("domain"):
        lines.append(f"业务域与技术栈：{profile['domain']}")
    lines.append(f"业务概述：{profile['summary']}")
    if profile.get("roles"):
        role_txt = "；".join(
            f"{r['name']}（{r['permissions']}）[{r.get('basis', 'inferred')}]"
            for r in profile["roles"][:6]
        )
        lines.append(f"角色与权限：{role_txt}")
    if profile.get("core_flows"):
        flow_txt = "；".join(
            f"{f['name']}（资产：{f.get('assets') or '未注明'}）"
            for f in profile["core_flows"][:6]
        )
        lines.append(f"核心业务流程：{flow_txt}")
    if profile.get("trust_boundaries"):
        tb_txt = "；".join(f"{t['boundary']}（{t['detail']}）" for t in profile["trust_boundaries"][:4])
        lines.append(f"信任边界：{tb_txt}")
    if profile.get("audit_priorities"):
        lines.append("结合业务的优先审计方向：" + "；".join(profile["audit_priorities"][:6]))
    return "\n".join(lines)
