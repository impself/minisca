"""OpenAI 兼容原生工具 Schema：供 Planner / Worker / Verifier 在多轮对话中直接调用。"""


def _fn(name: str, description: str, properties: dict, required: list[str] | None = None) -> dict:
    schema: dict = {"type": "object", "properties": properties}
    if required:
        schema["required"] = required
    return {"type": "function", "function": {"name": name, "description": description, "parameters": schema}}


READ_ONLY_TOOLS = [
    _fn(
        "tree",
        "列出快照中的文件路径（分页）。",
        {
            "prefix": {"type": "string", "description": "可选目录前缀"},
            "offset": {"type": "integer", "description": "起始偏移，默认 0"},
            "limit": {"type": "integer", "description": "返回条数，默认 100"},
        },
    ),
    _fn(
        "search",
        "在快照内检索代码，支持字面子串或正则表达式、忽略大小写、目录过滤与上下文行预览。",
        {
            "needle": {"type": "string", "description": "检索串或正则表达式"},
            "path": {"type": "string", "description": "可选目录或文件前缀过滤"},
            "regex": {"type": "boolean", "description": "是否按正则匹配，默认 false"},
            "case_insensitive": {"type": "boolean", "description": "是否忽略大小写，默认 false"},
            "context_lines": {"type": "integer", "description": "返回命中前后上下文行数（0-5）"},
            "from_path": {"type": "string", "description": "分页续查路径"},
            "from_line": {"type": "integer", "description": "分页续查起始行"},
            "limit": {"type": "integer", "description": "最大返回条数，默认 50"},
        },
        required=["needle"],
    ),
    _fn(
        "read",
        "按行区间读取源码原文并生成合法 evidence_id（单次最多 1000 行）。所有报告与复核引用必须来自已读区间。",
        {
            "path": {"type": "string", "description": "快照内相对路径"},
            "start": {"type": "integer", "description": "起始行号（1-based）"},
            "end": {"type": "integer", "description": "结束行号（含）"},
        },
        required=["path", "start", "end"],
    ),
    _fn(
        "read_symbol",
        "按函数/方法/类名直接定位定义区间并整段读取源码，同时附带直接调用方(callers)与被调用方(callees)跨文件导航线索，一步完成跨文件读链。",
        {
            "symbol": {"type": "string", "description": "函数、方法或类名称"},
            "path": {"type": "string", "description": "可选文件或目录前缀以消歧"},
            "include_relations": {"type": "boolean", "description": "是否同时附带 callers/callees 导航线索，默认 true"},
        },
        required=["symbol"],
    ),
    _fn(
        "symbols",
        "基于 Tree-sitter 做结构导航：查定义、引用、调用方(callers)、被调用方(callees)或接口实现类(implementations)。",
        {
            "path": {"type": "string", "description": "可选文件或目录前缀"},
            "symbol": {"type": "string", "description": "目标符号名（callers/callees/implementations 必填）"},
            "mode": {
                "type": "string",
                "enum": ["all", "definitions", "references", "callers", "callees", "implementations"],
                "description": "查询模式",
            },
            "limit": {"type": "integer", "description": "最大返回条数，默认 50"},
        },
    ),
    _fn(
        "semgrep",
        "运行本地静态规则扫描获取高危线索（结果须经 read 核对上下文，不可替代源码证据）。",
        {
            "path": {"type": "string", "description": "可选文件或目录前缀"},
            "limit": {"type": "integer", "description": "最大返回条数，默认 50"},
        },
    ),
    _fn(
        "skill_read",
        "只读查阅本次运行已加载技能包内的参考文档。",
        {
            "skill_id": {"type": "string"},
            "path": {"type": "string"},
            "start": {"type": "integer"},
            "end": {"type": "integer"},
        },
        required=["skill_id", "path"],
    ),
    _fn(
        "eval_expr",
        "对纯常量算术、布尔、字符串切片、Base64/URL 编解码表达式做确定性求值，用于核对分支可达性与变量变换（禁止心算猜测）。",
        {
            "expression": {
                "type": "string",
                "description": "纯常量表达式，如 '(7*42) - 106 > 200' 或 \"b64decode('YWJj')\"",
            },
        },
        required=["expression"],
    ),
    _fn(
        "cwe_guide",
        "查阅指定 CWE 漏洞类型（如 CWE-89/CWE-79/CWE-78/CWE-22/CWE-90/CWE-643/CWE-501/CWE-327/CWE-328/CWE-330/CWE-614/CWE-918/CWE-611/CWE-502/CWE-862）的精确成立条件、有效防护与常见伪净化陷阱。",
        {
            "cwe": {
                "type": "string",
                "description": "CWE 编号或类别名，如 'CWE-89'、'sqli'、'securecookie'",
            },
        },
        required=["cwe"],
    ),
]


def worker_tool_schemas() -> list[dict]:
    ref_item = {
        "type": "object",
        "properties": {
            "path": {"type": "string"},
            "start": {"type": "integer"},
            "end": {"type": "integer"},
        },
        "required": ["path", "start", "end"],
    }
    submit_report = _fn(
        "submit_report",
        "完成全部核查后提交最终结构化审查报告。",
        {
            "candidates": {
                "type": "array",
                "items": {
                    "type": "object",
                    "properties": {
                        "title": {"type": "string"},
                        "cwe": {"type": "string", "description": "可选 CWE 编号，如 CWE-89"},
                        "confidence": {"type": "string", "enum": ["high", "medium"]},
                        "path": {"type": "string", "description": "相对文件路径，如 models/user_model.py"},
                        "start": {"type": "integer", "description": "起始行号（1-based，必须 >= 1 且覆盖本锚点）"},
                        "end": {"type": "integer", "description": "结束行号（1-based，必须 >= start）"},
                        "description": {"type": "string"},
                        "poc": {"type": "string"},
                        "impact": {"type": "string"},
                        "trace": {"type": "string"},
                        "refs": {"type": "array", "items": ref_item},
                        "rule_ids": {"type": "array", "items": {"type": "string"}},
                        "trace_steps": {"type": "array", "items": {"type": "object"}},
                    },
                    "required": ["title", "path", "start", "end", "description", "impact"],
                },
            },
            "excluded": {
                "type": "array",
                "items": {
                    "type": "object",
                    "properties": {
                        "title": {"type": "string"},
                        "path": {"type": "string", "description": "相对文件路径，如 models/user_model.py"},
                        "start": {"type": "integer", "description": "起始行号（1-based，必须 >= 1 且覆盖本锚点）"},
                        "end": {"type": "integer", "description": "结束行号（1-based，必须 >= start）"},
                        "reason": {"type": "string"},
                        "refs": {"type": "array", "items": ref_item},
                        "rule_ids": {"type": "array", "items": {"type": "string"}},
                        "trace_steps": {"type": "array", "items": {"type": "object"}},
                    },
                    "required": ["title", "path", "start", "end", "reason"],
                },
            },
            "open_items": {
                "type": "array",
                "items": {
                    "type": "object",
                    "properties": {
                        "kind": {"type": "string"},
                        "detail": {"type": "string"},
                        "rule_ids": {"type": "array", "items": {"type": "string"}},
                    },
                    "required": ["detail"],
                },
            },
            "coverage_note": {"type": "string"},
        },
        required=["candidates", "excluded", "open_items", "coverage_note"],
    )
    track_hypothesis = _fn(
        "track_hypothesis",
        "维护显式假设驱动调查账本（Source → Guard → Sink），记录待验证、已证实或已证伪的安全假设，防止长程跨文件追踪遗漏未闭环线索。",
        {
            "id": {"type": "string", "description": "假设编号，如 H1、H2"},
            "title": {"type": "string", "description": "假设简述"},
            "status": {"type": "string", "enum": ["open", "confirmed", "refuted"]},
            "source": {"type": "string", "description": "输入源位置或描述"},
            "guard": {"type": "string", "description": "已观察到或待排查的鉴权/净化防线"},
            "sink": {"type": "string", "description": "汇聚点或敏感操作"},
            "next_step": {"type": "string", "description": "open 状态下的下一步待查动作"},
        },
        required=["id", "title", "status"],
    )
    share_fact = _fn(
        "share_fact",
        "向并行调查的其他 Worker 发布 1 条简短全局事实（如全局鉴权中间件、全局密钥配置、路由分发规则），避免兄弟 Worker 重复探索。",
        {
            "fact": {"type": "string", "description": "一句话全局事实（200 字内）"},
            "ref": {"type": "string", "description": "可选源码位置，如 config.py:13"},
        },
        required=["fact"],
    )
    spawn_subtask = _fn(
        "spawn_subtask",
        "发现不属于自己主责归属文件的高危跨模块线索时，向动态工作队列派生独立子任务（受总任务上限与深度限制，自动去重）。",
        {
            "title": {"type": "string", "description": "子任务标题"},
            "target_paths": {"type": "array", "items": {"type": "string"}, "description": "子任务聚焦的目标文件路径列表"},
            "open_question": {"type": "string", "description": "需要子任务核查的具体安全问题与已知上下文线索"},
            "basis_refs": {"type": "array", "description": "GitHub 增量调查须引用本任务已读的改动文件和拟扩大的文件，说明两者为何相关", "items": {
                "type": "object", "properties": {"path": {"type": "string"}, "start": {"type": "integer"}, "end": {"type": "integer"}},
                "required": ["path", "start", "end"],
            }},
        },
        required=["title", "target_paths", "open_question"],
    )
    return [*READ_ONLY_TOOLS, track_hypothesis, share_fact, spawn_subtask, submit_report]


def planner_tool_schemas() -> list[dict]:
    plan_tools = [t for t in READ_ONLY_TOOLS if t["function"]["name"] in ("tree", "search", "symbols", "semgrep")]
    submit_plan = _fn(
        "submit_plan",
        "提交拆分后的并行调查工作项列表（最多 12 个工作项）。",
        {
            "work_items": {
                "type": "array",
                "items": {
                    "type": "object",
                    "properties": {
                        "work_id": {"type": "string"},
                        "open_question": {"type": "string"},
                        "target_paths": {"type": "array", "items": {"type": "string"}},
                    },
                    "required": ["work_id", "open_question"],
                },
            },
        },
        required=["work_items"],
    )
    return [*plan_tools, submit_plan]


def verifier_tool_schemas() -> list[dict]:
    verify_tools = [
        t for t in READ_ONLY_TOOLS
        if t["function"]["name"] in ("read", "read_symbol", "symbols", "search", "eval_expr", "cwe_guide")
    ]
    submit_verdict = _fn(
        "submit_verdict",
        "完成独立证伪取证后提交复核结论。",
        {
            "decision": {"type": "string", "enum": ["support", "exclude", "insufficient"]},
            "path": {"type": "string"},
            "start": {"type": "integer"},
            "end": {"type": "integer"},
            "reason": {"type": "string"},
        },
        required=["decision", "path", "start", "end", "reason"],
    )
    return [*verify_tools, submit_verdict]


def batch_verifier_tool_schemas() -> list[dict]:
    verify_tools = [
        t for t in READ_ONLY_TOOLS
        if t["function"]["name"] in ("read", "read_symbol", "symbols", "search", "eval_expr", "cwe_guide")
    ]
    submit_batch = _fn(
        "submit_batch_verdicts",
        "对同文件内的多个独立锚点一次性提交逐条盲审复核结论（每个 candidate_id 必须独立给出判定、reason 与已读 refs 区间列表）。",
        {
            "verdicts": {
                "type": "array",
                "items": {
                    "type": "object",
                    "properties": {
                        "candidate_id": {"type": "string", "description": "锚点编号，如 C1"},
                        "decision": {"type": "string", "enum": ["support", "exclude", "insufficient"]},
                        "reason": {"type": "string", "description": "独立取证依据与四要素/保护措施判断说明"},
                        "refs": {
                            "type": "array",
                            "description": "支持该条目判定的已读源码区间列表（必填非空；support 结论须直接覆盖本锚点目标位置）",
                            "items": {
                                "type": "object",
                                "properties": {
                                    "path": {"type": "string", "description": "相对文件路径"},
                                    "start": {"type": "integer", "description": "起始行号（>=1）"},
                                    "end": {"type": "integer", "description": "结束行号（>=start）"},
                                },
                                "required": ["path", "start", "end"],
                            },
                        },
                    },
                    "required": ["candidate_id", "decision", "refs", "reason"],
                },
            },
        },
        required=["verdicts"],
    )
    return [*verify_tools, submit_batch]


def arbiter_tool_schemas() -> list[dict]:
    arbiter_tools = [
        t for t in READ_ONLY_TOOLS
        if t["function"]["name"] in ("read", "read_symbol", "symbols", "search", "eval_expr", "cwe_guide")
    ]
    submit_arbitration = _fn(
        "submit_arbitration",
        "完成争议点聚焦取证后提交最终仲裁裁决。",
        {
            "decision": {
                "type": "string",
                "enum": ["uphold", "reject", "uncertain"],
                "description": "uphold=确认漏洞成立，reject=确认误报/已防护/不可达，uncertain=缺少外部材料无法定论",
            },
            "path": {"type": "string"},
            "start": {"type": "integer"},
            "end": {"type": "integer"},
            "reason": {"type": "string"},
        },
        required=["decision", "path", "start", "end", "reason"],
    )
    return [*arbiter_tools, submit_arbitration]


def profiler_tool_schemas() -> list[dict]:
    prof_tools = [
        t for t in READ_ONLY_TOOLS
        if t["function"]["name"] in ("tree", "search", "read", "read_symbol", "symbols")
    ]
    ref_item = {
        "type": "object",
        "properties": {
            "path": {"type": "string"},
            "start": {"type": "integer"},
            "end": {"type": "integer"},
        },
        "required": ["path", "start", "end"],
    }
    submit_profile = _fn(
        "submit_business_profile",
        "提交结构化项目业务背景画像（严格区分源码依据 source、推断 inferred 与未知 unknown）。",
        {
            "summary": {"type": "string", "description": "项目定位与核心业务概述（中文，2-4 句）"},
            "domain": {"type": "string", "description": "业务域与技术栈"},
            "roles": {
                "type": "array",
                "items": {
                    "type": "object",
                    "properties": {
                        "name": {"type": "string"},
                        "permissions": {"type": "string"},
                        "basis": {"type": "string", "enum": ["source", "inferred"]},
                        "refs": {"type": "array", "items": ref_item},
                    },
                    "required": ["name", "permissions"],
                },
            },
            "core_flows": {
                "type": "array",
                "items": {
                    "type": "object",
                    "properties": {
                        "name": {"type": "string"},
                        "assets": {"type": "string"},
                        "entrypoints": {"type": "array", "items": {"type": "string"}},
                        "basis": {"type": "string", "enum": ["source", "inferred"]},
                        "refs": {"type": "array", "items": ref_item},
                    },
                    "required": ["name", "assets"],
                },
            },
            "trust_boundaries": {
                "type": "array",
                "items": {
                    "type": "object",
                    "properties": {
                        "boundary": {"type": "string"},
                        "detail": {"type": "string"},
                        "basis": {"type": "string", "enum": ["source", "inferred"]},
                    },
                    "required": ["boundary", "detail"],
                },
            },
            "security_assumptions": {
                "type": "array",
                "items": {
                    "type": "object",
                    "properties": {
                        "kind": {"type": "string", "enum": ["source", "inferred", "unknown"]},
                        "detail": {"type": "string"},
                        "refs": {"type": "array", "items": ref_item},
                    },
                    "required": ["kind", "detail"],
                },
            },
            "audit_priorities": {"type": "array", "items": {"type": "string"}},
        },
        required=["summary", "domain"],
    )
    return [*prof_tools, submit_profile]


def synthesizer_tool_schemas() -> list[dict]:
    submit_synthesis = _fn(
        "submit_synthesis",
        "提交跨文件根因去重分组与组合攻击链研判结果。",
        {
            "duplicate_groups": {
                "type": "array",
                "description": "指向同一代码根因的重复候选分组（无重复时为空数组）",
                "items": {
                    "type": "object",
                    "properties": {
                        "keep": {"type": "string", "description": "保留的主候选编号，如 C1"},
                        "merge": {"type": "array", "items": {"type": "string"}, "description": "合并到 keep 的重复候选编号列表"},
                        "reason": {"type": "string", "description": "判定为同一根因的理由"},
                    },
                    "required": ["keep", "merge", "reason"],
                },
            },
            "attack_chains": {
                "type": "array",
                "description": "可组合串联放大的端到端攻击链（每条至少关联 2 个候选）",
                "items": {
                    "type": "object",
                    "properties": {
                        "title": {"type": "string"},
                        "severity": {"type": "string", "enum": ["critical", "high", "medium"]},
                        "candidate_ids": {"type": "array", "items": {"type": "string"}},
                        "steps": {"type": "array", "items": {"type": "string"}},
                        "business_impact": {"type": "string"},
                    },
                    "required": ["title", "severity", "candidate_ids", "steps", "business_impact"],
                },
            },
        },
        required=["duplicate_groups", "attack_chains"],
    )
    return [submit_synthesis]
