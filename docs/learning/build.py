# -*- coding: utf-8 -*-
"""生成 MiniSCA 交互式代码学习页（docs/learning/index.html）。

用法（在仓库根目录执行其一）：
    python docs/learning/build.py
    py docs/learning/build.py

说明：
- 左侧嵌入真实源码（非测试文件），右侧是人工编写的流程图与详解；
- 流程节点用「文件 + 符号名」锚定，构建时解析成真实行号区间——
  代码改了之后重新运行本脚本即可同步，锚点解析失败会直接报错。
- 仅用标准库，不新增任何依赖。
"""

import json
import re
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
OUT = ROOT / "docs" / "learning" / "index.html"

# --------------------------------------------------------------------------
# 1. 文件收集：分组 + 语言
# --------------------------------------------------------------------------

GROUPS = [
    ("Go · 后端平台", ["cmd/**/*.go", "internal/**/*.go"], "go", lambda p: not p.name.endswith("_test.go")),
    ("Python · 在线 Agent", ["agent/src/**/*.py"], "py", lambda p: "__pycache__" not in p.parts),
    ("Python · 独立评测", ["eval/src/**/*.py"], "py", lambda p: "__pycache__" not in p.parts),
    ("Web · 前端", ["web/src/**/*.ts", "web/src/**/*.tsx", "web/src/*.css"], "ts", None),
    ("Semgrep · 本地规则", ["rules/semgrep/*.yaml"], "yaml", None),
]


def collect_files():
    out = []
    seen = set()
    for group, patterns, lang, keep in GROUPS:
        for pattern in patterns:
            for path in sorted(ROOT.glob(pattern)):
                rel = path.relative_to(ROOT).as_posix()
                if rel in seen or not path.is_file():
                    continue
                if keep and not keep(path):
                    continue
                seen.add(rel)
                out.append({"path": rel, "group": group, "lang": lang})
    return out


# --------------------------------------------------------------------------
# 2. 符号解析：把「文件 + 符号名」解析成行号区间
# --------------------------------------------------------------------------

PY_METHOD = re.compile(r"^    (def|async def) (\w+)")


def _go_symbols(lines):
    decls = []
    for i, line in enumerate(lines):
        m = re.match(r"^func \(([^)]*)\) (\w+)\(", line)
        if m:
            recv_parts = m.group(1).strip().split()
            recv_type = recv_parts[-1].lstrip("*") if recv_parts else ""
            method = m.group(2)
            names = [f"{recv_type}.{method}", method] if recv_type else [method]
            decls.append((names, i))
            continue
        m = re.match(r"^func (\w+)\(", line)
        if m:
            decls.append(([m.group(1)], i))
            continue
        m = re.match(r"^type (\w+)", line)
        if m:
            decls.append(([m.group(1)], i))
            continue
        m = re.match(r"^(?:const|var) (\w+)", line)
        if m:
            decls.append(([m.group(1)], i))
    out = {}
    total = len(lines)
    for idx, (names, start) in enumerate(decls):
        end = decls[idx + 1][1] - 1 if idx + 1 < len(decls) else total - 1
        rng = (start + 1, end + 1)
        for name in names:
            out.setdefault(name, rng)
    return out


def _ts_symbols(lines):
    decls = []
    for i, line in enumerate(lines):
        m = re.match(r"^export (?:default )?(?:async )?function (\w+)", line)
        if m:
            decls.append((m.group(1), i))
            continue
        m = re.match(r"^(?:export )?function (\w+)", line)
        if m:
            decls.append((m.group(1), i))
            continue
        m = re.match(r"^export (?:const|class) (\w+)", line)
        if m:
            decls.append((m.group(1), i))
            continue
        m = re.match(r"^const (\w+) =", line)
        if m:
            decls.append((m.group(1), i))
    return _ranges(decls, len(lines))


def _yaml_symbols(lines):
    decls = []
    for i, line in enumerate(lines):
        m = re.match(r"^\s*-\s*id:\s*(\S+)", line)
        if m:
            decls.append((m.group(1), i))
    return _ranges(decls, len(lines))


def _ranges(decls, total):
    out = {}
    for idx, (name, start) in enumerate(decls):
        end = decls[idx + 1][1] - 1 if idx + 1 < len(decls) else total - 1
        out.setdefault(name, (start + 1, end + 1))  # 1-based, 闭区间
    return out


# Python 符号表：顶层 def/class 直呼其名，类内方法按 Class.method 登记
def _py_symbols_full(lines):
    syms = {}
    entries = []
    current_class = None
    for i, line in enumerate(lines):
        m = re.match(r"^class (\w+)", line)
        if m:
            current_class = m.group(1)
            entries.append((m.group(1), 0, i, None))
            continue
        m = re.match(r"^(?:async )?def (\w+)", line)
        if m:
            entries.append((m.group(1), 0, i, None))
            continue
        m = PY_METHOD.match(line)
        if m:
            entries.append((m.group(2), 4, i, current_class))
    total = len(lines)
    for idx, (name, indent, start, cls) in enumerate(entries):
        end = total - 1
        for j in range(idx + 1, len(entries)):
            if entries[j][1] <= indent:
                end = entries[j][2] - 1
                break
        rng = (start + 1, end + 1)
        if indent == 0 and name not in syms:
            syms[name] = rng
        if indent == 4 and cls:
            syms.setdefault(f"{cls}.{name}", rng)
    return syms


def resolve(path, sym, files_data, symbol_cache):
    entry = files_data.get(path)
    if entry is None:
        raise SystemExit(f"锚点文件不存在: {path} (符号 {sym})")
    if path not in symbol_cache:
        lines = entry["lines"]
        if entry["lang"] == "go":
            symbol_cache[path] = _go_symbols(lines)
        elif entry["lang"] == "py":
            symbol_cache[path] = _py_symbols_full(lines)
        elif entry["lang"] == "yaml":
            symbol_cache[path] = _yaml_symbols(lines)
        else:
            symbol_cache[path] = _ts_symbols(lines)
    table = symbol_cache[path]
    if sym not in table:
        raise SystemExit(f"锚点符号解析失败: {path} 中找不到 {sym}；可用: {sorted(table)[:40]}")
    return table[sym]


# --------------------------------------------------------------------------
# 3. 流程定义（人工编写的学习内容）
#    节点字段: label, kind(start/step/decision/db/io/end), file, sym,
#              detail(支持 - 列表 / `代码` / **加粗**), link(可选关联锚点列表)
# --------------------------------------------------------------------------

FLOWS = [
    {
        "id": "arch",
        "title": "总体架构",
        "intro": (
            "一次源码审查从用户提交 ZIP 到报告展示的完整链路。"
            "Go 是平台主控：导入快照、管理 Python 进程、执行工具、调用模型、落库；"
            "Python 只做调查逻辑，工具与模型请求一律转交 Go，不碰数据库、不持有密钥。"
        ),
        "nodes": [
            {
                "label": "用户提交 ZIP 与需求",
                "kind": "start",
                "file": "web/src/api.ts",
                "sym": "createScan",
                "detail": (
                    "前端把 ZIP、需求原文、可选的分析范围（`analyze_paths` / `deny_read_paths`）、"
                    "技能与项目归属打包成 multipart 表单，`POST /api/scans`。\n\n"
                    "- `Idempotency-Key` 由前端按提交内容生成：网络重试复用同一键，服务端不会重复导入\n"
                    "- 上传本身不触发任何模型调用"
                ),
            },
            {
                "label": "HTTP 入口校验",
                "kind": "step",
                "file": "internal/httpapi/upload.go",
                "sym": "createScan",
                "detail": (
                    "入口只做**能立即判定**的检查：Content-Length 预检、必须恰好一个 ZIP、"
                    "prompt 是 UTF-8 且 ≤4000 字、路径条目合法。\n\n"
                    "- 解压安全（路径穿越、解压总量）交给导入流程判定\n"
                    "- 非法输入在入口拒绝——直接写库会被 PostgreSQL 以编码错误拒绝，表现成 500"
                ),
            },
            {
                "label": "幂等键命中？",
                "kind": "decision",
                "file": "internal/app/tasks.go",
                "sym": "ImportTask",
                "detail": (
                    "带 `Idempotency-Key` 的提交先算内容摘要（ZIP + 输入参数）。\n\n"
                    "- **同键同摘要**：直接返回原任务，不重复导入、不新增执行\n"
                    "- **同键不同摘要**：返回 `ErrIdempotencyConflict`，HTTP 层转 409\n"
                    "- 幂等命中不产生第二次模型调用——这是「刷新/重复提交不得新增调用」的第一道闸"
                ),
            },
            {
                "label": "发布固定快照",
                "kind": "step",
                "file": "internal/app/tasks.go",
                "sym": "publishSnapshot",
                "detail": (
                    "先解压到 `source.staging`，全部校验通过后**原子 rename** 为 `source`，"
                    "并写 `manifest.json`（每个文件的路径 + SHA256）。\n\n"
                    "- 快照不可变：之后所有读取都对照 manifest 里的摘要，内容被改动即拒绝\n"
                    "- 关联：`workspace.ImportZip` 负责解压限制与逐文件摘要",
                ),
                "link": ["internal/workspace/workspace.go:ImportZip"],
            },
            {
                "label": "创建运行并异步执行",
                "kind": "step",
                "file": "internal/app/tasks.go",
                "sym": "executeRun",
                "detail": (
                    "`StartReview` 在 `review_runs` 落一行 `status='running'`，"
                    "然后 goroutine 用**独立超时上下文**执行——不随 HTTP 请求取消，页面关闭不影响后台。\n\n"
                    "- 配置了模型：会话预算 20 分钟、单请求 300 秒（模型可能很慢）\n"
                    "- 未配置模型照样跑：模型请求按「无发送资格」登记，报告如实记录"
                ),
            },
            {
                "label": "WorkerHost 握手",
                "kind": "step",
                "file": "internal/workerhost/workerhost.go",
                "sym": "Start",
                "detail": (
                    "Go 启动 uv 预备环境的固定解释器，环境变量走白名单（数据库凭据、供应商密钥不进子进程）。\n\n"
                    "- 握手两步：`hello` → `hello.ack`，`start`（身份四元组 + goal + mode）→ `start.accepted`\n"
                    "- stdout 只走 JSONL 协议，日志走 stderr"
                ),
            },
            {
                "label": "Agent 调查循环",
                "kind": "step",
                "file": "agent/src/minisca_agent/base_agent.py",
                "sym": "BaseAgent.run",
                "detail": (
                    "每轮：组装材料 → `model.request` 转交 Go → 解析模型回复的 JSON 决策 →\n"
                    "要么执行工具行动（tree/search/read），要么产出最终报告。最多 **4 轮**。\n\n"
                    "- 模型回复不是 JSON：写纠偏日志消耗一轮重试，不立即放弃\n"
                    "- 每轮摘要经 `round.report` 落成 `run.round` 事件，前端实时可见"
                ),
            },
            {
                "label": "工具经 Go 执行",
                "kind": "step",
                "file": "internal/app/agent.go",
                "sym": "handleToolRequest",
                "detail": (
                    "Python 发 `tool.request`，Go 的 `tools.Service` 在快照内执行：\n\n"
                    "- `tree` 分页目录、`search` 大小写敏感逐行检索、`read` 分段原文（≤80 行/12KB）\n"
                    "- V2 新增：`symbols`（go-tree-sitter 四语言 AST 结构导航）与 `semgrep`（固定本地规则扫描）\n"
                    "- 只有 `read` 成功才落 evidence（路径 + 区间 + SHA256），其余工具只作定位线索\n"
                    "- Python 自己没有任何文件系统访问"
                ),
            },
            {
                "label": "模型请求经网关",
                "kind": "step",
                "file": "internal/app/agent.go",
                "sym": "handleModelRequest",
                "detail": (
                    "材料超 150KB 直接拒；否则 `Authorize` 登记唯一 `call_id`，再真实调用供应商。\n\n"
                    "- 成功：`Complete` 结算 token 用量\n"
                    "- 明确无资格（未配模型/诊断模式）：`denied`\n"
                    "- 发送失败结果未知：`unknown`，**V1 不自动重发**，编号保留"
                ),
            },
            {
                "label": "报告提交校验",
                "kind": "step",
                "file": "internal/app/agent.go",
                "sym": "handleRunFinish",
                "detail": (
                    "`report.submit` 不是 Python 说了算：\n\n"
                    "- 候选位置必须在分析对象内（primary）且**被已存证据区间覆盖**\n"
                    "- 排除项必须带可核对的已读引用\n"
                    "- `stop_reason != model_concluded`（轮次用尽、模型不可用）按 **failed** 归档，"
                    "报告与原因原样保留——中止不得标成功"
                ),
            },
            {
                "label": "终态事务落库",
                "kind": "db",
                "file": "internal/store/runs.go",
                "sym": "FinishRunReport",
                "detail": (
                    "同一事务：`status='running'` 守卫的 UPDATE + 唯一 `run.finished` 事件。\n\n"
                    "- 守卫保证正常完成的终态不被异常路径改写\n"
                    "- 重复完成（RowsAffected=0）返回既有记录，不追加矛盾事件\n"
                    "- SSE 只推已提交事件——页面连接与否不影响执行"
                ),
            },
            {
                "label": "SSE 推送与展示",
                "kind": "end",
                "file": "internal/httpapi/events.go",
                "sym": "scanEvents",
                "detail": (
                    "SSE 轮询数据库已提交事件（1s 间隔、15s 心跳），断线由浏览器自动重连带 "
                    "`Last-Event-ID` 续传。\n\n"
                    "- `run.round` 事件推给前端渲染调查时间线\n"
                    "- 终态后前端拉 `getReport` 展示候选/排除/未决与证据"
                ),
            },
        ],
    },
    {
        "id": "gorun",
        "title": "Go 运行生命周期",
        "intro": (
            "一次 review run 在 Go 侧从 HTTP/CLI 进入到终态落库的全部状态流转。"
            "核心思想：执行由已保存的任务状态驱动，任何失败路径都补写 failed 终态，不留悬挂的 running。"
        ),
        "nodes": [
            {
                "label": "HTTP/CLI 进入",
                "kind": "start",
                "file": "internal/httpapi/upload.go",
                "sym": "createScan",
                "detail": (
                    "两条入口共用同一应用层：HTTP `POST /api/scans` 与 CLI `task create`。"
                    "入口层只做校验和落盘临时文件，业务全部在 `app.Service`。"
                ),
            },
            {
                "label": "导入任务",
                "kind": "step",
                "file": "internal/app/tasks.go",
                "sym": "ImportTask",
                "detail": (
                    "组合技能指令 → `CreateTask`（importing）→ 发布快照 → 范围校验 → `MarkTaskReady`。\n\n"
                    "- `autoRun` 开启时，ready 后直接 `go autoExecute(...)` 启动审查"
                ),
            },
            {
                "label": "导入失败？",
                "kind": "decision",
                "file": "internal/app/tasks.go",
                "sym": "failImport",
                "detail": (
                    "任何一步失败走 `failImport`：\n\n"
                    "- `MarkTaskFailed` 落失败状态（状态提交不明时**保留源码目录**供核对）\n"
                    "- 状态已提交才清理磁盘目录\n"
                    "- 返回的 error 聚合了原因链，HTTP 层转成稳定错误码"
                ),
            },
            {
                "label": "创建运行行",
                "kind": "db",
                "file": "internal/store/reviews.go",
                "sym": "StartReview",
                "detail": (
                    "`INSERT review_runs`（status=running），幂等键绑定内容摘要：\n"
                    "续审摘要包含重点原文、技能序列、快照摘要、运行预算及是否带入上一轮发现。\n\n"
                    "- 同键同摘要重试（含运行中与双击）复用原运行\n"
                    "- 已有运行进行中 → `ErrRunAlreadyRunning`，HTTP 409"
                ),
            },
            {
                "label": "异步执行",
                "kind": "step",
                "file": "internal/app/tasks.go",
                "sym": "StartFollowUpRun",
                "detail": (
                    "续审入口：任务原文 + 「本次重点：…」+ 技能指令组合成完整执行目标，"
                    "关联最近一次运行为父运行，然后 `go executeRun(...)`。\n\n"
                    "- 并发窗口里同键插入冲突：重查取回既有运行，不报错"
                ),
            },
            {
                "label": "审查执行与终态保存",
                "kind": "step",
                "file": "internal/app/agent.go",
                "sym": "RunAgentRunWithOptions",
                "detail": (
                    "执行出错且本次执行还未保存暂停或终态时，`defer` 使用独立超时上下文保存 `failed`。\n\n"
                    "保存失败时使用 `errors.Join` 一并返回执行错误和保存错误。"
                ),
            },
            {
                "label": "runWorker 准备",
                "kind": "step",
                "file": "internal/app/agent.go",
                "sym": "runWorker",
                "detail": (
                    "生效范围 `effScope`：任务记录的分析对象优先 + 禁止读取合并；"
                    "`SourceTools` 打开快照根目录的 `os.Root`。\n\n"
                    "- mode 判定：无任务=handshake，有任务=check，有 runID=run\n"
                    "- handshake 模式握手完成即返回，不产生事件"
                ),
            },
            {
                "label": "mode 分派",
                "kind": "decision",
                "file": "internal/app/agent.go",
                "sym": "waitWorker",
                "detail": (
                    "**run 模式**：等 `host.Done()`。Python 正常路径是终态事务后自然退出；"
                    "异常退出（协议/崩溃）在此补写 failed，补写结果由数据库提交决定——"
                    "守卫拒绝=终态已正常保存（成功返回），写库失败=如实上抛。\n\n"
                    "**check 模式**：等 `check.result` 事件，90 秒超时。"
                ),
            },
            {
                "label": "终态事务",
                "kind": "db",
                "file": "internal/store/runs.go",
                "sym": "FinishRunReport",
                "detail": (
                    "报告 + 终态 + 唯一 `run.finished` 事件同一事务提交。"
                    "重复完成返回既有记录（幂等）。"
                ),
            },
            {
                "label": "登记实例中断",
                "kind": "end",
                "file": "internal/store/runs.go",
                "sym": "RecoverInterruptedRuns",
                "detail": (
                    "新执行实例拿到实例锁后调用：把遗留的 running 运行标记为中断失败，"
                    "写唯一 `run.failed` 事件，未结算的在途模型调用转为 `unknown`。"
                    "运行处于 `paused` 时由用户请求检查点恢复。"
                ),
            },
        ],
    },
    {
        "id": "agent",
        "title": "Python 调查循环",
        "intro": (
            "自研 Agent 的内部结构：入口线程模型 → ScanPipeline 阶段组织 → BaseAgent 调查循环 → "
            "报告组装。Python 全程只通过 JSONL 与 Go 说话，调查、摘要、格式修订的每次模型发送都要经过 Go 准入。"
        ),
        "nodes": [
            {
                "label": "进程入口",
                "kind": "start",
                "file": "agent/src/minisca_agent/__main__.py",
                "sym": "main",
                "detail": (
                    "`Channel.serve` 在后台线程读 stdin；`start` 授权后，check/run 的执行体"
                    "在独立线程执行；`Channel.serve` 可以继续把工具和模型应答交给等待方。"
                ),
            },
            {
                "label": "消息分派",
                "kind": "step",
                "file": "agent/src/minisca_agent/protocol.py",
                "sym": "Channel.serve",
                "detail": (
                    "每行 stdin JSON：是已登记请求的应答（同 `request_id`）就交付等待方；"
                    "否则交给 `on_message` 回调。\n\n"
                    "- 协议违规（含超 1MiB）回写错误后**终止进程**——不能带降级状态继续调查"
                ),
            },
            {
                "label": "start 授权与模式",
                "kind": "decision",
                "file": "agent/src/minisca_agent/pipeline.py",
                "sym": "ScanPipeline.handle_message",
                "detail": (
                    "`start` 必须带全 `executor_id/scan_id/snapshot_id`，缺一即协议错误。\n\n"
                    "- `mode=check`：执行工具和环境探针。\n"
                    "- `mode=run`：执行 `ScanPipeline.run`。恢复时由 Go 在 `start` 中附带 `resume_checkpoint`。"
                ),
            },
            {
                "label": "阶段组织",
                "kind": "step",
                "file": "agent/src/minisca_agent/pipeline.py",
                "sym": "ScanPipeline.run",
                "detail": (
                    "单 Agent 模式由 `BaseAgent` 调查；复核模式按规划、调查、独立复核执行。"
                    "恢复时读取 `resume_checkpoint.stage` 及已保存材料，从对应阶段继续。\n\n"
                    "Python 通过 `checkpoint.save` 保存版本化状态，使用 `report.submit` 交付报告，"
                    "最后用 `run.finish` 请求 Go 保存运行终态。"
                ),
            },
            {
                "label": "调查循环",
                "kind": "step",
                "file": "agent/src/minisca_agent/base_agent.py",
                "sym": "BaseAgent.run",
                "detail": (
                    "while 轮次 < 4：`llm.call(\"investigate\")` → 解析决策 → 行动或出报告。\n\n"
                    "- 请求被拒（denied）→ 停止并出 `model_unavailable` 报告\n"
                    "- 回复非 JSON / 缺 actions：纠偏日志 + continue，最后一轮才认 format_error\n"
                    "- 轮次用尽 → `rounds_exhausted`，空候选 + 说明"
                ),
            },
            {
                "label": "材料组装",
                "kind": "step",
                "file": "agent/src/minisca_agent/base_agent.py",
                "sym": "BaseAgent._select_materials",
                "detail": (
                    "材料 = 审查目标 + 剩余轮次 + **合并后的已读区间清单** + 分组筛选的调查记录。\n\n"
                    "- V2 由 `context_selector.select_materials` 按模型 Token 上限分组裁剪，超限省略范围进 `omitted_refs`\n"
                    "- 字节上限仍保底 150KB；「已读取区间」明示给模型：候选引用只能用这些行——"
                    "这是引用纪律的一半，另一半在 Go 的 `handleRunFinish` 校验"
                ),
                "link": ["agent/src/minisca_agent/context_selector.py:select_materials"],
            },
            {
                "label": "模型转交",
                "kind": "io",
                "file": "agent/src/minisca_agent/llm_client.py",
                "sym": "LLMClient.call",
                "detail": (
                    "purpose 白名单（`plan`/`investigate`/`verify`/`summarize`/`format`）之外直接抛协议错。\n"
                    "等待 360s 略宽于 Go 的 300s 上行等待——让 Go 的超时先发生，避免请求悬空。"
                ),
            },
            {
                "label": "决策解析",
                "kind": "decision",
                "file": "agent/src/minisca_agent/base_agent.py",
                "sym": "parse_decision",
                "detail": (
                    "容错提取：剥 markdown 代码块围栏，取首个 `{` 到末个 `}` 之间的 JSON。\n\n"
                    "- 带 report 的对象要做结构校验（`_report_entries_ok`）：必填字段、行号成序，"
                    "空列表合法——缺字段的报告走纠偏轮次重发，不组装成空白条目标完成"
                ),
            },
            {
                "label": "行动执行",
                "kind": "step",
                "file": "agent/src/minisca_agent/base_agent.py",
                "sym": "BaseAgent._act_read",
                "detail": (
                    "read 结果记录为 `read_span`（含实际授权区间、role、`evidence_id`），"
                    "行号化文本进调查记录。\n\n"
                    "- 截断时提示续读行号\n"
                    "- 工具失败/参数错写成 `[tool 失败]` 记录，调查继续"
                ),
            },
            {
                "label": "报告组装",
                "kind": "step",
                "file": "agent/src/minisca_agent/base_agent.py",
                "sym": "BaseAgent._final_report",
                "detail": (
                    "候选双校验：引用区间必须落在已读 span 内，且该文件至少有一次 primary 读取；"
                    "不满足的**降级为 open_items**（`reference_out_of_read`），不静默丢弃。\n\n"
                    "- 排除项缺可核对引用 → `missing_evidence` 未决\n"
                    "- verification 一律写「未运行验证」——报告区分源码依据与运行验证"
                ),
            },
            {
                "label": "进程退出",
                "kind": "end",
                "file": "agent/src/minisca_agent/__main__.py",
                "sym": "main",
                "detail": (
                    "主循环 0.5s 轮询：serve 线程死掉（stdin 关闭）或 pipeline `done()` 即退出，"
                    "退出码 0。异常终态由 Go 侧 waitWorker 补写。"
                ),
            },
        ],
    },
    {
        "id": "proto",
        "title": "WorkerHost 双向协议",
        "intro": (
            "Go 与 Python 之间的 JSONL 协议：谁发起、怎么关联、怎么超时、怎么死。"
            "Go 是协议主控方；两端各自实现了一套对称的 request_id 关联。"
        ),
        "nodes": [
            {
                "label": "启动进程",
                "kind": "start",
                "file": "internal/workerhost/workerhost.go",
                "sym": "Start",
                "detail": (
                    "固定解释器 + `-m minisca_agent`；WorkDir 与受审源码分开。\n"
                    "超时参数必须为正——构造期就拒绝错误配置。"
                ),
            },
            {
                "label": "环境变量白名单",
                "kind": "step",
                "file": "internal/workerhost/workerhost.go",
                "sym": "whitelistedEnv",
                "detail": (
                    "只给 PATH/SystemRoot/TEMP 等 Windows 运行必需项。\n\n"
                    "- `PYTHONUTF8=1`：不加它 Windows 按 GBK 编码 stdout，协议里的中文全变乱码\n"
                    "- 数据库连接串、供应商密钥**物理上不进入**子进程环境——这是真实权限边界，"
                    "Python 侧还有 `env_probe` 自检兜底"
                ),
            },
            {
                "label": "hello / start 握手",
                "kind": "step",
                "file": "internal/workerhost/workerhost.go",
                "sym": "startOf",
                "detail": (
                    "`start` 携带 executor_id / scan_id / snapshot_id / mode / goal，"
                    "绑定 run 后加 run_id。Python 侧 `bind_identity` 记住身份，"
                    "之后**主动请求都带完整身份**，Go 据此核对。"
                ),
            },
            {
                "label": "读分发循环",
                "kind": "step",
                "file": "internal/workerhost/workerhost.go",
                "sym": "dispatch",
                "detail": (
                    "stdout 每行 JSON，按 `request_id` 三分：\n\n"
                    "- 在等待表 → 交付应答方\n"
                    "- 上行请求 → 核协议版本 + run 身份后交 `upHandler`，应答异步写回\n"
                    "- 事件（import.* / run.finished / check.result）→ Events 通道\n"
                    "- 无法关联的输出**不伪造应答**，直接丢弃——协议错误由超时或退出暴露\n"
                    "- 单条消息 1MiB 上限，超限终止分发"
                ),
            },
            {
                "label": "上行处理路由",
                "kind": "decision",
                "file": "internal/app/agent.go",
                "sym": "checkHandler",
                "detail": (
                    "Go 侧的 upHandler 按 type 路由：`model.request` / `checkpoint.save` / "
                    "`round.report` / `report.submit`+`run.finish` / 其余按工具请求。"
                    "每次运行一个闭包实例，捕获 `runCov`（单运行覆盖）。"
                ),
            },
            {
                "label": "请求等待三路 select",
                "kind": "step",
                "file": "internal/workerhost/workerhost.go",
                "sym": "roundTrip",
                "detail": (
                    "应答 / 超时 / 进程退出三路等待。\n\n"
                    "- `register` 必须先于写线——否则早到的应答会被当无法关联丢弃\n"
                    "- `failDone` 关闭时立即返回首个失败（scanner 错误触发的协议失败）"
                ),
            },
            {
                "label": "Python 对称实现",
                "kind": "step",
                "file": "agent/src/minisca_agent/protocol.py",
                "sym": "Channel.call",
                "detail": (
                    "同样的 request_id 关联：`QueueSlot`（Event）跨线程交接应答。"
                    "默认 60s 超时，模型请求放宽到 360s。"
                ),
            },
            {
                "label": "消息入站校验",
                "kind": "decision",
                "file": "agent/src/minisca_agent/protocol.py",
                "sym": "read_message",
                "detail": (
                    "字节上限检查**先于 strip**——前导空白会让超长 JSON 绕过限制。"
                    "版本不符、缺 type 都是协议违规。"
                ),
            },
            {
                "label": "失败传播",
                "kind": "step",
                "file": "internal/workerhost/workerhost.go",
                "sym": "fail",
                "detail": (
                    "`sync.Once` 记录首个失败 → 关 `failDone` 唤醒所有等待方 → "
                    "关 stdin 触发 Python 退出 → 向 `exited` 投递错误。"
                ),
            },
            {
                "label": "退出与清理",
                "kind": "end",
                "file": "internal/workerhost/workerhost.go",
                "sym": "Close",
                "detail": (
                    "`Close`：关 stdin 通知退出 + Kill 兜底。\n\n"
                    "- Windows 坑：`cmd.Wait` 会因 Scanner 占用管道永久阻塞，"
                    "所以用 `Process.Wait` + 先关管道 Closer\n"
                    "- `exitAsError` 保留非零退出码为错误——崩溃不能被当正常退出吞掉"
                ),
            },
        ],
    },
    {
        "id": "tools",
        "title": "快照工具与证据链",
        "intro": (
            "工具层的核心承诺：读到的每一行都可回查。读取有范围、有摘要核对、有 evidence 落库；"
            "报告引用必须落在证据区间内——从 read 到 report 形成闭环。"
        ),
        "nodes": [
            {
                "label": "工具请求入口",
                "kind": "start",
                "file": "internal/app/agent.go",
                "sym": "handleToolRequest",
                "detail": (
                    "switch tool：tree / search / read，其余 `unsupported tool`。\n"
                    "`svc == nil`（无快照的诊断场景）直接明确报错。"
                ),
            },
            {
                "label": "范围判定",
                "kind": "decision",
                "file": "internal/tools/scope.go",
                "sym": "Scope.ReadAccess",
                "detail": (
                    "三角色：**primary**（分析对象内）/ **auxiliary**（对象外，可作辅助证据）/ "
                    "**denied**（用户禁止读取，优先级最高）。\n\n"
                    "- analyze 为空 = 整个快照都是分析对象\n"
                    "- `Scope.Validate` 拒绝不存在的路径与 `./`、绝对路径等非规范写法——"
                    "静默忽略会让用户以为限制了实际没生效"
                ),
            },
            {
                "label": "read 校验链",
                "kind": "step",
                "file": "internal/tools/tools.go",
                "sym": "Read",
                "detail": (
                    "顺序：快照内（目录/快照外均拒）→ 范围允许 → 行区间合法 → 内容一致。\n\n"
                    "- end 超末行**钳制**而非拒绝——实测显式拒绝会浪费模型一整轮\n"
                    "- ≤80 行 / 12KB 截断，返回 `continue_line` 续读位置"
                ),
            },
            {
                "label": "摘要核对",
                "kind": "step",
                "file": "internal/tools/tools.go",
                "sym": "readLines",
                "detail": (
                    "每次读文件先算 SHA256 对照 manifest：不一致 = `ErrContentChanged` 拒绝。"
                    "含 NUL 或非 UTF-8 也拒绝（`ErrNotText`）。"
                ),
            },
            {
                "label": "证据落库",
                "kind": "db",
                "file": "internal/store/evidence.go",
                "sym": "RecordEvidence",
                "detail": (
                    "成功 read → `(run_id, path, start, end, sha256)` 落库，返回 `evidence_id` "
                    "随工具结果还给 Python。\n\n"
                    "- 报告条目的 refs 带 evidence_id，前端可回查取证原文\n"
                    "- 证据是本次运行的读取记录，跨运行不共享"
                ),
            },
            {
                "label": "单运行覆盖",
                "kind": "step",
                "file": "internal/app/agent.go",
                "sym": "checkHandler",
                "detail": (
                    "`FreshCoverage` 从空开始只记本次运行的读取——任务级 coverage.json 跨运行累积，"
                    "不能充当单次运行的覆盖依据。\n\n"
                    "- search 命中**不**写覆盖：检索只用于定位，原文必须 read 取得"
                ),
            },
            {
                "label": "报告引用校验",
                "kind": "decision",
                "file": "internal/app/agent.go",
                "sym": "handleRunFinish",
                "detail": (
                    "每个 ref：evidence 存在、路径一致、区间落在证据区间内；"
                    "候选还要求 location 被某个引用的证据**整体覆盖**。\n\n"
                    "- 校验不过 → 整份报告拒绝，Python 收到 error 可修正重发\n"
                    "- open_items 只要求是对象列表，字段由 Python 侧入口校验"
                ),
            },
            {
                "label": "引用可用性判定",
                "kind": "step",
                "file": "internal/tools/tools.go",
                "sym": "VerifyRef",
                "detail": (
                    "区间合法 + 当前仍在读取范围 + 整体在覆盖记录内。"
                    "被禁止读取或未读过的文件，历史读取不构成有效引用。"
                ),
            },
            {
                "label": "覆盖注入报告",
                "kind": "end",
                "file": "internal/app/agent.go",
                "sym": "injectRunCoverage",
                "detail": (
                    "终态保存前把单运行覆盖清单写进报告 `coverage` 字段："
                    "逐文件角色、已读区间、未读原因（用户禁止/未读取）；"
                    "报告的 `files_read` 依据 Go 保存的逐文件清单。"
                ),
            },
        ],
    },
    {
        "id": "gate",
        "title": "模型网关与记账",
        "intro": (
            "审查模型调用先登记后发送。账本区分拒绝、完成与结果未知。"
            "配置运行预算时，准入同时核对已经结算的用量和仍未结算的预留。"
        ),
        "nodes": [
            {
                "label": "请求入口",
                "kind": "start",
                "file": "internal/app/agent.go",
                "sym": "handleModelRequest",
                "detail": (
                    "purpose/instruction/materials 在消息顶层。\n"
                    "materials 超 150KB（UTF-8 字节）直接 `materials_too_large`——"
                    "**不登记不发送**，这种请求连账都不该进。"
                ),
            },
            {
                "label": "登记 call_id",
                "kind": "db",
                "file": "internal/modelgate/modelgate.go",
                "sym": "Authorize",
                "detail": (
                    "核对 `purpose` 与运行预算；`INSERT model_calls (status='authorized')` 返回唯一 `call_id`。\n\n"
                    "- 账本保存本次调用使用的模型名称、配置编号及预留 Token\n"
                    "- 同 `(scan_id, request_id)` 幂等：回查返回原 call_id 并报 duplicate\n"
                    "- 并发同编号由唯一索引兜底：插入冲突即回查\n"
                    "- call_id 是这次发送在账本里的身份，后续所有状态迁移都指着它"
                ),
            },
            {
                "label": "有发送资格？",
                "kind": "decision",
                "file": "internal/modelgate/modelgate.go",
                "sym": "MarkDenied",
                "detail": (
                    "runID 为空（诊断模式）或平台未配置模型 → `denied`。\n"
                    "明确「没资格」与「发了但结果未知」是两种账——混了用量统计就不可信。"
                ),
            },
            {
                "label": "真实调用",
                "kind": "io",
                "file": "internal/llm/client.go",
                "sym": "Review",
                "detail": (
                    "Go 按当前生效的模型配置创建客户端并访问供应商 API。"
                    "密钥由后端管理，不进入在线 Python Agent。"
                ),
            },
            {
                "label": "发送结果？",
                "kind": "decision",
                "file": "internal/modelgate/modelgate.go",
                "sym": "Complete",
                "detail": (
                    "**成功** → `Complete`：记录 `completed` 与供应商返回的 Token 用量；缺少用量时保留预留。\n"
                    "**结果未知** → `MarkUnknownAfterAuthorize`：记录 `unknown` 并保留调用编号。"
                ),
            },
            {
                "label": "状态机",
                "kind": "db",
                "file": "internal/modelgate/modelgate.go",
                "sym": "MarkUnknownAfterAuthorize",
                "detail": (
                    "authorized → completed / denied / unknown，单向迁移，"
                    "RowsAffected=0 报状态错误。\n"
                    "实例中断时 `RecoverInterruptedRuns` 把遗留的 authorized/sent 批量转 unknown。"
                ),
            },
            {
                "label": "账本用途",
                "kind": "end",
                "file": "internal/app/agent.go",
                "sym": "handleModelRequest",
                "detail": (
                    "全部调用（含失败）留在 model_calls，供用量统计与审计。"
                    "「真实模型调用不设次数上限，全部调用进入账本」——限流是后续版本的事。"
                ),
            },
        ],
    },
    {
        "id": "web",
        "title": "Web 前端数据流",
        "intro": (
            "React + Ant Design 桌面聊天式界面。执行状态完全由服务端已保存的事件驱动，"
            "页面连接与否不影响执行；刷新、重复提交不新增模型调用。"
        ),
        "nodes": [
            {
                "label": "输入区分流",
                "kind": "start",
                "file": "web/src/components/Composer.tsx",
                "sym": "Composer",
                "detail": (
                    "统一输入区按附件二分：带 ZIP → 审查会话（createScan）；"
                    "纯文本 → 通用 Agent 会话（createAgentSession）。"
                    "范围草稿（分析对象/禁止读取）存在时禁用公开样例快捷入口。"
                ),
            },
            {
                "label": "提交审查",
                "kind": "io",
                "file": "web/src/api.ts",
                "sym": "createScan",
                "detail": (
                    "multipart POST /api/scans，按提交内容生成 Idempotency-Key；"
                    "成功拿 scan_id 后跳工作台。"
                ),
            },
            {
                "label": "SSE 订阅",
                "kind": "step",
                "file": "web/src/events.ts",
                "sym": "subscribeScanEvents",
                "detail": (
                    "`EventSource` 订阅 `/api/scans/:id/events?cursor=0`，"
                    "只监听已知事件类型（import.* / run.round / run.finished / run.failed…）。\n\n"
                    "- 断线浏览器自动重连带 `Last-Event-ID`，服务端与 cursor 取大续传\n"
                    "- 入口完成字段校验，组件只消费确定类型"
                ),
            },
            {
                "label": "过程时间线",
                "kind": "step",
                "file": "web/src/components/ExecutionTimeline.tsx",
                "sym": "ExecutionTimeline",
                "detail": (
                    "把 `run.round` 事件渲染成调查时间线：每轮的目的、行动、用量。"
                    "展示增强，不影响执行。"
                ),
            },
            {
                "label": "续审提交",
                "kind": "step",
                "file": "web/src/api.ts",
                "sym": "startRun",
                "detail": (
                    "POST /api/scans/:id/runs：focus + skill_ids，"
                    "必带 Idempotency-Key。前端按**内容签名**管理键、成功后换新键——"
                    "同内容双击复用运行，换技能/失败重发都是新键新提交。"
                ),
            },
            {
                "label": "终态后取报告",
                "kind": "decision",
                "file": "web/src/api.ts",
                "sym": "getReport",
                "detail": (
                    "收到 `run.finished` 才拉报告。查询接口只读数据，"
                    "不触发工具或模型——刷新页面不会新增调用。"
                ),
            },
            {
                "label": "报告与标注",
                "kind": "step",
                "file": "web/src/components/ReportView.tsx",
                "sym": "ReportView",
                "detail": (
                    "候选/排除/未决三列表 + 覆盖图；`AnnotateControls` 写人工判定"
                    "（确认/误报），标注是人工记录，不进 Agent 上下文。\n"
                    "`InlineCodeInspector` 可以切换取证片段和完整快照文件；"
                    "取证片段按 `evidence_id` 查询。"
                ),
                "link": ["web/src/components/ReportView.tsx:InlineCodeInspector"],
            },
            {
                "label": "通用会话流式对话",
                "kind": "end",
                "file": "web/src/agentApi.ts",
                "sym": "sendAgentMessageStream",
                "detail": (
                    "fetch + ReadableStream 解析 SSE：`delta`（思考/正文增量）→ `done`（持久落库的完整消息）。"
                    "非流式回退（Content-Type 是 JSON）时直接解析。"
                ),
            },
        ],
    },
    {
        "id": "v2_tools",
        "title": "V2 · 静态工具链",
        "intro": (
            "V2 接入两类确定性静态线索工具：Go 官方 `go-tree-sitter` 四语言结构导航（`symbols`）"
            "与受控本地 Semgrep 规则扫描（`semgrep`）。两类工具都受 Scope 权限约束，"
            "且**只产生定位线索、不写覆盖记录**——Agent 必须通过 `read` 回读源码才能提交证据。"
        ),
        "nodes": [
            {
                "label": "探针自检入口",
                "kind": "start",
                "file": "agent/src/minisca_agent/pipeline.py",
                "sym": "ScanPipeline.run_check_probes",
                "detail": (
                    "`agent check` 时依次跑通 6 项探针：`tree`、`search`、`read`、"
                    "`symbols`、`semgrep` 与 `env_probe`。\n\n"
                    "- 启动阶段就核验 `tree-sitter` 版本、`semgrep` 可执行性与规则摘要"
                ),
            },
            {
                "label": "Tree-sitter 入口",
                "kind": "step",
                "file": "internal/tools/symbols.go",
                "sym": "Service.Symbols",
                "detail": (
                    "支持 Go / Python / Java / TypeScript / TSX 四种语言。\n\n"
                    "- mode 可选 `all`、`definitions`（函数/类/方法定义）或 `references`（调用点）\n"
                    "- 遇到禁止读取的路径：精确指定文件时返回 `ErrReadDenied`，全仓扫描时跳过并计入 `skipped_denied`\n"
                    "- 若同名定义出现 ≥2 次，置 `ambiguous = true` 保留所有候选，不做猜测裁剪"
                ),
            },
            {
                "label": "AST 符号提取",
                "kind": "step",
                "file": "internal/tools/symbols.go",
                "sym": "extractFileSymbols",
                "detail": (
                    "用 `go-tree-sitter@v0.25.0` 解析单个已校验 SHA256 的源文件，遍历 AST 节点：\n\n"
                    "- 提取 1-based 起止行号与单行代码片段 `Snippet`\n"
                    "- 结构导航**不写入** `evidence` 表与 `coverage`，避免未读上下文被误算为已取证"
                ),
                "link": ["internal/tools/symbols.go:classifyNode"],
            },
            {
                "label": "Semgrep 受控扫描",
                "kind": "step",
                "file": "internal/tools/semgrep.go",
                "sym": "Service.Semgrep",
                "detail": (
                    "只运行仓库固定本地规则集 `rules/semgrep/`（`minisca-semgrep-v2.0`），"
                    "绝不执行被审项目自带脚本或用户上传规则。\n\n"
                    "- 扫描前计算规则文件摘要 `RulesDigest`，把路径归一为快照相对路径并过一遍 `Scope.ReadAccess`\n"
                    "- 严格区分 `ok`（含零告警）、`unsupported`（无支持语言）与 `failed`（执行报错）三种状态"
                ),
                "link": ["rules/semgrep/go-security.yaml:minisca.go.cwe532-log-raw-query"],
            },
            {
                "label": "Python 工具转交",
                "kind": "io",
                "file": "agent/src/minisca_agent/dispatcher.py",
                "sym": "ToolDispatcher.symbols",
                "detail": (
                    "Python Agent 通过 `ToolDispatcher.symbols` / `ToolDispatcher.semgrep` "
                    "经 JSONL 向 Go 发 `tool.request`。\n\n"
                    "- `semgrep` 请求超时放宽到 90s，适配规则引擎扫描耗时"
                ),
                "link": ["agent/src/minisca_agent/dispatcher.py:ToolDispatcher.semgrep"],
            },
            {
                "label": "线索进调查记录",
                "kind": "decision",
                "file": "agent/src/minisca_agent/base_agent.py",
                "sym": "BaseAgent._act_symbols",
                "branches": ["ambiguous=true → 提示回读消歧", "semgrep 命中/失败 → 明示不得直接定论"],
                "detail": (
                    "`_act_symbols` 与 `_act_semgrep` 把结构符号或规则告警格式化进调查日志。\n\n"
                    "- 明确告诉模型：只是定位线索，**必须再用 `read` 回读源码**取得 `evidence_id`\n"
                    "- 规则失败或未支持时提示「不得据此判为无漏洞」，防止静态工具漏报误导结论"
                ),
                "link": ["agent/src/minisca_agent/base_agent.py:BaseAgent._act_semgrep"],
            },
            {
                "label": "回读取证闭环",
                "kind": "end",
                "file": "internal/app/agent.go",
                "sym": "handleToolRequest",
                "detail": (
                    "模型拿到 `symbols` / `semgrep` 指出的文件路径与行号后，再发 `read` 请求。\n\n"
                    "- 只有 `read` 走 `RecordEvidence` 和 `runCov.Record`，形成报告可核查的证据闭环"
                ),
            },
        ],
    },
    {
        "id": "v2_verify",
        "title": "V2 · 盲复核与预算",
        "intro": (
            "V2 从单 Agent 升级为 `Planner → Worker → Verifier` 多角色协作：\n"
            "Token 预算选择器压缩材料，物理隔离把 Worker 结论从 Verifier 会话中完全裁掉，"
            "`modelgate` 守住单次运行调用与 Token 总预算，前端展示一致性徽标，仓外 `eval/` 独立计分。"
        ),
        "nodes": [
            {
                "label": "CLI / 运行模式入口",
                "kind": "start",
                "file": "cmd/minisca/review.go",
                "sym": "reviewRun",
                "detail": (
                    "`review run` 支持 `--mode verify|single`、`--max-calls`、`--max-tokens` 与 `--max-rounds`。\n\n"
                    "- 同一套参数通过 `RunOptions` 传进 `WorkerHost` 的 `start` 消息，支持同预算对照实验"
                ),
            },
            {
                "label": "Pipeline 模式分流",
                "kind": "decision",
                "file": "agent/src/minisca_agent/pipeline.py",
                "sym": "ScanPipeline.run",
                "branches": ["single → 单 Worker 对照", "verify → Planner → Worker → Verifier"],
                "detail": (
                    "`single` 模式只跑一个 Worker 对照基线，候选全部标 `unverified`。\n\n"
                    "- `verify` 模式先跑 Planner 拆解工作项，再交 Worker 调查，最后对候选逐条启动独立盲复核\n"
                    "- 结束时保存 `version: \"2\"` 检查点（含 `handoffs`、`verifier_snapshots`、`omitted_refs`）"
                ),
            },
            {
                "label": "Planner 规划交接",
                "kind": "step",
                "file": "agent/src/minisca_agent/roles.py",
                "sym": "run_planner",
                "detail": (
                    "Planner 先看仓库布局（可选调 `tree`/`symbols`/`semgrep`），产出最多 3 个 `HandoffPacket`。\n\n"
                    "- 若第 1 次模型请求即被预算或无模型拒绝，立即返回 `early_stop_report`，不浪费后续角色调用"
                ),
            },
            {
                "label": "Token 上下文选择",
                "kind": "step",
                "file": "agent/src/minisca_agent/context_selector.py",
                "sym": "select_materials",
                "detail": (
                    "按 `max_context_tokens - system - output - verifier_reserve` 计算可用 Token 预算。\n\n"
                    "- `merge_read_spans` 把同文件重叠或间隔 ≤3 行的已读片段合并，减少重复描述\n"
                    "- 调查日志按优先级保留：轮次/系统反馈(P0) > 符号定义(P1) > read/symbols(P2) > 其他(P3)\n"
                    "- 被预算裁剪掉的区间记入 `omitted_refs`，不会悄悄丢弃"
                ),
                "link": ["agent/src/minisca_agent/context_selector.py:merge_read_spans"],
            },
            {
                "label": "物理裁剪盲输入",
                "kind": "step",
                "file": "agent/src/minisca_agent/roles.py",
                "sym": "build_blind_verifier_input",
                "detail": (
                    "盲复核隔离的**核心防线**：只把 `target_location (path, start, end)` 和用户原始目标传给 Verifier。\n\n"
                    "- 严禁透传 Worker 的 `candidate/excluded` 判定、`title`、`description`、`poc`、`trace` 或人工标注\n"
                    "- 迫使 Verifier 以中立视角重新核对调用方、保护措施与反例"
                ),
            },
            {
                "label": "Verifier 独立取证",
                "kind": "io",
                "file": "agent/src/minisca_agent/roles.py",
                "sym": "VerifierAgent.verify",
                "detail": (
                    "`VerifierAgent` 在全新会话（独立 `_read_spans`、独立 `_log`、purpose=`verify`）运行最多 3 轮。\n\n"
                    "- 输出 `support` / `exclude` / `insufficient`\n"
                    "- `_validate_verdict` 强校验其引用必须落在自己本次 `read` 到的行区间内"
                ),
                "link": ["agent/src/minisca_agent/roles.py:run_verifier_for_report"],
            },
            {
                "label": "确定性结论比对",
                "kind": "decision",
                "file": "agent/src/minisca_agent/roles.py",
                "sym": "compare_verdicts",
                "branches": ["一致 → confirmed_both", "冲突/不足 → disputed", "未完成 → unverified"],
                "detail": (
                    "纯代码确定性比对（**不调大模型**）：\n\n"
                    "- Worker=`candidate` 且 Verifier=`support` → `confirmed_both`\n"
                    "- 结论不一致或 Verifier 判 `insufficient` → `disputed`\n"
                    "- 未取到有效复核（如单 Agent 或预算耗尽）→ `unverified`"
                ),
            },
            {
                "label": "运行级预算守卫",
                "kind": "db",
                "file": "internal/modelgate/modelgate.go",
                "sym": "Service.Authorize",
                "detail": (
                    "Go `modelgate` 在每次 `INSERT model_calls` 前汇总本 `run_id` 已占用的调用次数与总 Token。\n\n"
                    "- 触发 `maxCalls` 或 `maxTokens` 上限即返回 `ErrBudgetExhausted`\n"
                    "- 保证 `single_agent` 与 `multi_agent_verify` 可以在严格相同的预算封顶下公平对照"
                ),
                "link": ["internal/modelgate/modelgate.go:budgetExceeded"],
            },
            {
                "label": "报告一致性徽标",
                "kind": "step",
                "file": "web/src/components/ReportView.tsx",
                "sym": "CandidateCard",
                "detail": (
                    "前端根据每条候选的 `verification_review.status` 渲染状态徽标：\n\n"
                    "- `confirmed_both` → 「双方独立确认」\n"
                    "- `disputed` → 「存在分歧」（悬停展示独立复核理由）\n"
                    "- `unverified` → 「未经独立复核」"
                ),
            },
            {
                "label": "独立离线评测计分",
                "kind": "end",
                "file": "eval/src/minisca_eval/scorer.py",
                "sym": "score_report",
                "detail": (
                    "独立 Python 项目 `eval/`（`minisca_eval`）通过公开 CLI/HTTP 拉取封存报告，"
                    "读取仓外人工标签目录离线算分（零模型调用）。\n\n"
                    "- 统一对照 `rules`（Semgrep）、`single_agent`、`multi_agent_verify` 三组：\n"
                    "  统计召回率、误报数、Verifier 纠偏误报数（`verifier_corrected_fp`）与 Token 成本"
                ),
            },
        ],
    },
]


# --------------------------------------------------------------------------
# 4. 模板
# --------------------------------------------------------------------------

TEMPLATE = r"""<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>MiniSCA 代码学习</title>
<style>
:root {
  --bg: #0f1117; --bg2: #151823; --bg3: #1c2030;
  --border: #2a2f42; --text: #d7dae6; --dim: #8b90a5; --faint: #5c617a;
  --accent: #7c68f0; --accent-soft: rgba(124,104,240,.16);
  --green: #4ade80; --amber: #fbbf24; --blue: #60a5fa; --cyan: #22d3ee; --pink: #f472b6;
  --code-kw: #c792ea; --code-str: #a5d6a7; --code-com: #5c6370; --code-num: #f78c6c; --code-typ: #82aaff;
  --inline-code: #c3c8dd;
  --mono: ui-monospace, "Cascadia Code", Consolas, "Courier New", monospace;
}
html.light {
  --bg: #f8fafc; --bg2: #ffffff; --bg3: #f1f5f9;
  --border: #e2e8f0; --text: #0f172a; --dim: #475569; --faint: #94a3b8;
  --accent: #6366f1; --accent-soft: rgba(99,102,241,.12);
  --green: #16a34a; --amber: #d97706; --blue: #2563eb; --cyan: #0891b2; --pink: #db2777;
  --code-kw: #7c3aed; --code-str: #15803d; --code-com: #94a3b8; --code-num: #ea580c; --code-typ: #0369a1;
  --inline-code: #334155;
}
* { box-sizing: border-box; margin: 0; padding: 0; }
html, body { height: 100%; }
body {
  background: var(--bg); color: var(--text);
  font: 14px/1.6 -apple-system, "Segoe UI", "Microsoft YaHei", sans-serif;
  display: flex; flex-direction: column; overflow: hidden;
}
header {
  display: flex; align-items: center; justify-content: space-between; gap: 16px;
  padding: 9px 18px; background: var(--bg2); border-bottom: 1px solid var(--border);
  flex: none;
}
header .h-left { display: flex; align-items: center; gap: 14px; min-width: 0; }
header .h-right { display: flex; align-items: center; gap: 8px; flex: none; }
header h1 { font-size: 16px; font-weight: 600; white-space: nowrap; }
header h1 em { color: var(--accent); font-style: normal; }
header .hint { color: var(--faint); font-size: 12px; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
header kbd {
  background: var(--bg3); border: 1px solid var(--border); border-radius: 4px;
  padding: 0 5px; font: 11px var(--mono); color: var(--dim);
}
.hbtn {
  background: var(--bg3); border: 1px solid var(--border); color: var(--dim);
  border-radius: 6px; padding: 4px 10px; font-size: 12px; cursor: pointer;
}
.hbtn:hover { color: var(--text); border-color: var(--accent); }
.hbtn.on { background: var(--accent-soft); border-color: var(--accent); color: var(--text); }
#layout { flex: 1; display: flex; min-height: 0; }

/* 左：代码区 */
#left { width: 52%; min-width: 320px; display: flex; min-height: 0; }
#splitter {
  width: 5px; flex: none; cursor: col-resize; background: var(--border);
  transition: background .15s;
}
#splitter:hover, #splitter.dragging { background: var(--accent); }
#tree {
  width: 245px; flex: none; background: var(--bg2); overflow-y: auto;
  border-right: 1px solid var(--border); padding: 8px 0 30px;
}
#tree .search {
  padding: 4px 10px 8px; position: sticky; top: 0; background: var(--bg2); z-index: 2;
  display: flex; flex-direction: column; gap: 6px; border-bottom: 1px solid var(--border);
  margin-bottom: 4px;
}
#tree .search input {
  width: 100%; background: var(--bg3); border: 1px solid var(--border); border-radius: 6px;
  color: var(--text); padding: 5px 9px; font-size: 12px; outline: none;
}
#tree .search input:focus { border-color: var(--accent); }
#tree .tree-filter {
  display: flex; align-items: center; justify-content: space-between; font-size: 11px; color: var(--dim);
}
#tree .tree-filter label { display: flex; align-items: center; gap: 5px; cursor: pointer; user-select: none; }
.tgroup > .ghead {
  padding: 6px 12px; font-size: 11px; color: var(--dim); letter-spacing: .4px;
  cursor: pointer; user-select: none; text-transform: uppercase;
}
.tgroup > .ghead::before { content: "▾ "; color: var(--faint); }
.tgroup.closed > .ghead::before { content: "▸ "; }
.tgroup.closed .tfile { display: none; }
.tfile {
  display: flex; justify-content: space-between; align-items: center; gap: 6px;
  padding: 3px 12px 3px 20px; cursor: pointer; color: var(--dim);
  font: 12px var(--mono); white-space: nowrap; overflow: hidden;
}
.tfile .fp-wrap { display: flex; align-items: center; gap: 6px; min-width: 0; overflow: hidden; }
.tfile .fp { overflow: hidden; text-overflow: ellipsis; }
.tfile .fdot {
  width: 6px; height: 6px; border-radius: 50%; flex: none;
  background: transparent;
}
.tfile.inflow .fdot { background: var(--accent); }
.tfile:hover { background: var(--bg3); color: var(--text); }
.tfile.active { background: var(--accent-soft); color: var(--text); }
.tfile .lc { color: var(--faint); font-size: 10px; flex: none; }
#code-wrap { flex: 1; display: flex; flex-direction: column; min-width: 0; }
#code-head {
  flex: none; display: flex; align-items: center; justify-content: space-between; gap: 8px;
  padding: 7px 14px; background: var(--bg2); border-bottom: 1px solid var(--border);
  font: 12px var(--mono); color: var(--dim);
}
#code-head .ch-left { display: flex; align-items: center; gap: 8px; min-width: 0; overflow: hidden; }
#code-file { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
#code-head .ch-right { display: flex; align-items: center; gap: 8px; flex: none; }
#code-head .sym { color: var(--accent); font-weight: 600; }
#code-range {
  font-size: 11px; color: var(--faint); background: var(--bg3); border: 1px solid var(--border);
  border-radius: 4px; padding: 0 6px;
}
#copy-loc {
  background: var(--bg3); border: 1px solid var(--border); color: var(--dim);
  border-radius: 4px; padding: 1px 7px; font: 11px var(--mono); cursor: pointer;
}
#copy-loc:hover { color: var(--text); border-color: var(--accent); }
#code { flex: 1; overflow: auto; padding: 10px 0 60vh; font: 12.5px/1.55 var(--mono); }
#code table { border-collapse: collapse; width: 100%; }
#code td.ln {
  width: 1%; text-align: right; padding: 0 10px 0 16px; color: var(--faint);
  user-select: none; cursor: pointer; position: relative; white-space: nowrap;
}
#code td.src { padding-right: 18px; white-space: pre-wrap; word-break: break-all; }
#code tr:hover td.ln { color: var(--dim); }
#code tr.hl td { background: var(--accent-soft); }
#code tr.hl td.ln { color: var(--accent); font-weight: 700; }
#code tr.hl td.ln::after {
  content: ""; position: absolute; left: 0; top: 0; bottom: 0; width: 3px;
  background: var(--accent);
}
#code tr.marked td.ln::before {
  content: "◆"; position: absolute; left: 4px; color: var(--accent); font-size: 9px;
}
.k { color: var(--code-kw); } .s { color: var(--code-str); } .c { color: var(--code-com); font-style: italic; }
.n { color: var(--code-num); } .t { color: var(--code-typ); }

/* 右：流程区 */
#right { flex: 1; display: flex; flex-direction: column; min-width: 300px; background: var(--bg); }
#flow-tabs {
  flex: none; display: flex; flex-wrap: wrap; gap: 6px; padding: 10px 14px;
  background: var(--bg2); border-bottom: 1px solid var(--border);
}
#flow-tabs button {
  background: var(--bg3); color: var(--dim); border: 1px solid var(--border);
  border-radius: 999px; padding: 4px 12px; font-size: 12px; cursor: pointer;
  display: inline-flex; align-items: center; gap: 5px;
}
#flow-tabs button .tcnt {
  font: 10px var(--mono); color: var(--faint); background: var(--bg2);
  border-radius: 999px; padding: 0 5px;
}
#flow-tabs button:hover { color: var(--text); }
#flow-tabs button.active { background: var(--accent-soft); border-color: var(--accent); color: var(--text); }
#flow-tabs button.active .tcnt { color: var(--accent); }
#legend {
  flex: none; display: flex; flex-wrap: wrap; align-items: center; gap: 12px;
  padding: 5px 16px; background: var(--bg); border-bottom: 1px solid var(--border);
  font-size: 11px; color: var(--faint);
}
#legend .lg { display: inline-flex; align-items: center; gap: 4px; }
#legend .dot {
  width: 14px; height: 14px; border-radius: 50%; display: inline-flex;
  align-items: center; justify-content: center; font-size: 9px; font-weight: 700; color: #0f1117;
}
#flow-scroll { flex: 1; overflow-y: auto; min-height: 0; }
#flow-body { padding: 14px 18px 36px; }
.flow-intro {
  color: var(--dim); font-size: 12.5px; margin-bottom: 14px;
  padding: 10px 12px; background: var(--bg2); border-radius: 8px;
  border-left: 3px solid var(--accent); border-top: 1px solid var(--border);
  border-right: 1px solid var(--border); border-bottom: 1px solid var(--border);
}
.node {
  display: flex; gap: 10px; cursor: pointer; padding: 9px 11px; border-radius: 9px;
  border: 1px solid var(--border); background: var(--bg2); align-items: flex-start;
  transition: border-color .15s, background .15s;
}
.node:hover { border-color: var(--faint); background: var(--bg3); }
.node.active { background: var(--accent-soft); border-color: var(--accent); }
.node .badge {
  flex: none; width: 26px; height: 26px; border-radius: 50%; display: flex;
  align-items: center; justify-content: center; font-size: 12px; font-weight: 700;
  margin-top: 2px; color: #0f1117;
}
.node .ncard { flex: 1; min-width: 0; }
.node .ntop { display: flex; align-items: center; gap: 7px; flex-wrap: wrap; }
.node .nnum { font: 11px var(--mono); color: var(--faint); }
.node .nlabel { font-weight: 600; font-size: 13.5px; }
.node .nlayer {
  font: 10.5px var(--mono); padding: 1px 6px; border-radius: 4px;
  background: var(--bg3); border: 1px solid var(--border); color: var(--dim);
}
.node .nfile { display: block; font: 11px var(--mono); color: var(--faint); margin-top: 2px; }
.node.active .nfile { color: var(--dim); }
.node .nbranches { display: flex; flex-wrap: wrap; gap: 5px; margin-top: 6px; }
.node .nbranch {
  font-size: 11px; padding: 1px 7px; border-radius: 4px;
  background: var(--bg3); border: 1px dashed var(--amber); color: var(--amber);
}
.arrow {
  display: flex; align-items: center; gap: 6px; color: var(--faint); font-size: 11px;
  padding: 2px 0 2px 21px; user-select: none;
}
.arrow::before { content: "↓"; font-size: 14px; color: var(--faint); }
.kind-start { background: var(--green); } .kind-end { background: var(--pink); }
.kind-decision { background: var(--amber); } .kind-db { background: var(--blue); }
.kind-io { background: var(--cyan); } .kind-step { background: var(--accent); }
#detail {
  flex: none; max-height: 44%; overflow-y: auto; border-top: 1px solid var(--border);
  background: var(--bg2); padding: 12px 18px 16px;
}
#detail.expanded { max-height: 68%; }
#detail .dhead { display: flex; align-items: center; justify-content: space-between; gap: 10px; }
#detail h3 { font-size: 14.5px; margin-bottom: 2px; }
#detail .where { font: 11.5px var(--mono); color: var(--accent); cursor: pointer; margin-bottom: 8px; }
#detail .where:hover { text-decoration: underline; }
#detail .body { color: var(--dim); font-size: 13px; }
#detail .body p { margin: 6px 0; }
#detail .body ul { margin: 4px 0 4px 18px; }
#detail .body li { margin: 3px 0; }
#detail .body code {
  background: var(--bg3); border: 1px solid var(--border); border-radius: 4px;
  padding: 0 4px; font: 11.5px var(--mono); color: var(--inline-code);
}
#detail .body strong { color: var(--text); }
#detail .links { margin-top: 10px; display: flex; flex-wrap: wrap; gap: 6px; }
#detail .links .lk {
  font: 11px var(--mono); color: var(--cyan); background: var(--bg3);
  border: 1px solid var(--border); border-radius: 999px; padding: 2px 10px; cursor: pointer;
}
#detail .links .lk:hover { border-color: var(--cyan); }
#detail .nav { display: flex; align-items: center; gap: 8px; margin-top: 12px; }
#detail .nav button {
  background: var(--bg3); border: 1px solid var(--border); color: var(--dim);
  border-radius: 6px; padding: 3px 12px; cursor: pointer; font-size: 12px;
}
#detail .nav button:hover { color: var(--text); border-color: var(--accent); }
#detail .pbar {
  flex: 1; height: 4px; background: var(--bg3); border-radius: 999px; overflow: hidden;
  border: 1px solid var(--border);
}
#detail .pbar > i { display: block; height: 100%; background: var(--accent); }
@media (max-width: 1100px) { #tree { width: 185px; } header .hint { display: none; } }
</style>
</head>
<body>
<header>
  <div class="h-left">
    <h1><em>MiniSCA</em> 交互式代码学习</h1>
    <span class="hint">点右侧流程节点关联左侧代码 · 点行号区 ◆ 跳回流程 · <kbd>←</kbd><kbd>→</kbd> 切换步骤</span>
  </div>
  <div class="h-right">
    <button class="hbtn" id="theme-toggle" title="切换浅色 / 深色主题">浅色主题</button>
  </div>
</header>
<div id="layout">
  <div id="left">
    <div id="tree">
      <div class="search">
        <input id="tree-search" placeholder="过滤文件（Esc 清空）…">
        <div class="tree-filter">
          <label><input type="checkbox" id="only-flow-files"> 只看当前流程文件</label>
          <span id="tree-count"></span>
        </div>
      </div>
    </div>
    <div id="code-wrap">
      <div id="code-head">
        <div class="ch-left"><span id="code-file">选择左侧文件</span><span id="code-range"></span></div>
        <div class="ch-right"><span id="code-sym" class="sym"></span><button id="copy-loc" title="复制文件路径与行号">复制</button></div>
      </div>
      <div id="code"></div>
    </div>
  </div>
  <div id="splitter" title="拖拽调节左右宽度"></div>
  <div id="right">
    <div id="flow-tabs"></div>
    <div id="legend">
      <span class="lg"><i class="dot kind-start">▶</i>入口</span>
      <span class="lg"><i class="dot kind-step">●</i>步骤</span>
      <span class="lg"><i class="dot kind-decision">?</i>判断分支</span>
      <span class="lg"><i class="dot kind-db">▤</i>数据库</span>
      <span class="lg"><i class="dot kind-io">⇄</i>跨进程/外部调用</span>
      <span class="lg"><i class="dot kind-end">■</i>结束</span>
    </div>
    <div id="flow-scroll"><div id="flow-body"></div></div>
    <div id="detail"><div class="body" style="color:var(--faint)">点击一个流程节点开始学习。</div></div>
  </div>
</div>
<script>
const FILES = __FILES__;
const FLOWS = __FLOWS__;

const state = { flow: 0, node: -1, file: null, filter: "", onlyFlow: false, activeRange: null, detailExpanded: false };

/* ---------- 语法高亮（轻量行级 tokenizer） ---------- */
const KW = {
  go: "break case chan const continue default defer else fallthrough for func go goto if import interface map package range return select struct switch type var".split(" "),
  py: "and as assert async await break class continue def del elif else except finally for from global if import in is lambda nonlocal not or pass raise return try while with yield match".split(" "),
  ts: "break case catch class const continue default delete do else export extends finally for from function if import in instanceof let new of return switch throw try type var while yield interface enum readonly".split(" "),
  yaml: "rules id pattern patterns pattern-either pattern-not pattern-inside message languages severity metadata cwe".split(" "),
};
const esc = s => s.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;");
function highlightLine(line, lang) {
  let out = "", i = 0;
  const kw = new Set(KW[lang] || []);
  const hashComment = lang === "py" || lang === "yaml";
  while (i < line.length) {
    const rest = line.slice(i);
    let m;
    if (!hashComment && (m = rest.match(/^\/\/.*/))) {
      out += '<span class="c">' + esc(m[0]) + "</span>"; i += m[0].length; continue;
    }
    if (hashComment && (m = rest.match(/^#.*/))) {
      out += '<span class="c">' + esc(m[0]) + "</span>"; i += m[0].length; continue;
    }
    if (!hashComment && (m = rest.match(/^\/\*[\s\S]*?\*\//))) {
      out += '<span class="c">' + esc(m[0]) + "</span>"; i += m[0].length; continue;
    }
    if ((m = rest.match(/^("(?:[^"\\]|\\.)*"?|'(?:[^'\\]|\\.)*'?|`(?:[^`\\])*`?)/))) {
      out += '<span class="s">' + esc(m[0]) + "</span>"; i += m[0].length; continue;
    }
    if ((m = rest.match(/^\d[\w.]*/))) {
      out += '<span class="n">' + esc(m[0]) + "</span>"; i += m[0].length; continue;
    }
    if ((m = rest.match(/^[A-Za-z_][\w-]*/))) {
      const w = m[0];
      const cls = kw.has(w) ? "k" : (/^[A-Z]/.test(w) ? "t" : null);
      out += cls ? '<span class="' + cls + '">' + esc(w) + "</span>" : esc(w);
      i += w.length; continue;
    }
    out += esc(line[i]); i += 1;
  }
  return out;
}

/* ---------- 文件树 ---------- */
function flowFileSet() {
  const s = new Set();
  FLOWS[state.flow].nodes.forEach(n => s.add(n.file));
  return s;
}
function renderTree() {
  const tree = document.getElementById("tree");
  tree.querySelectorAll(".tgroup").forEach(n => n.remove());
  const inFlow = flowFileSet();
  const groups = new Map();
  let shown = 0;
  for (const f of Object.values(FILES)) {
    if (state.onlyFlow && !inFlow.has(f.path)) continue;
    if (state.filter && !f.path.toLowerCase().includes(state.filter)) continue;
    if (!groups.has(f.group)) groups.set(f.group, []);
    groups.get(f.group).push(f);
    shown++;
  }
  document.getElementById("tree-count").textContent = shown + " 个";
  for (const [name, files] of groups) {
    const g = document.createElement("div");
    g.className = "tgroup";
    const head = document.createElement("div");
    head.className = "ghead"; head.textContent = name + " (" + files.length + ")";
    head.onclick = () => g.classList.toggle("closed");
    g.appendChild(head);
    for (const f of files) {
      const el = document.createElement("div");
      el.className = "tfile" + (state.file === f.path ? " active" : "") + (inFlow.has(f.path) ? " inflow" : "");
      el.dataset.path = f.path;
      el.innerHTML = '<span class="fp-wrap"><i class="fdot"></i><span class="fp"></span></span><span class="lc"></span>';
      el.querySelector(".fp").textContent = f.path.split("/").slice(-1)[0];
      el.title = f.path + (inFlow.has(f.path) ? "（当前流程涉及）" : "");
      el.querySelector(".lc").textContent = f.lines.length;
      el.onclick = () => openFile(f.path);
      g.appendChild(el);
    }
    tree.appendChild(g);
  }
}

/* ---------- 代码渲染 ---------- */
function flowMarks() {
  const marks = {};
  const flow = FLOWS[state.flow];
  flow.nodes.forEach((n, idx) => {
    if (!n.range) return;
    (marks[n.file] = marks[n.file] || []).push({ idx, start: n.range[0], end: n.range[1] });
  });
  return marks;
}
function updateCodeMeta(sym, range) {
  document.getElementById("code-sym").textContent = sym || "";
  document.getElementById("code-range").textContent = range ? ("L" + range[0] + "-L" + range[1]) : "";
  state.activeRange = range || null;
}
function openFile(path, focus, symLabel) {
  const f = FILES[path];
  if (!f) return;
  state.file = path;
  document.getElementById("code-file").textContent = path;
  updateCodeMeta(symLabel || "", focus || null);
  document.querySelectorAll(".tfile").forEach(el => el.classList.toggle("active", el.dataset.path === path));
  const code = document.getElementById("code");
  code.innerHTML = "";
  const table = document.createElement("table");
  const marks = flowMarks()[path] || [];
  f.lines.forEach((line, i) => {
    const no = i + 1;
    const tr = document.createElement("tr");
    tr.dataset.line = no;
    const td1 = document.createElement("td");
    td1.className = "ln"; td1.textContent = no;
    const td2 = document.createElement("td");
    td2.className = "src"; td2.innerHTML = highlightLine(line, f.lang) || "&nbsp;";
    tr.appendChild(td1); tr.appendChild(td2);
    const mk = marks.find(m => no >= m.start && no <= m.end);
    if (mk) {
      tr.classList.add("marked");
      tr.title = "点击跳回流程：" + FLOWS[state.flow].nodes[mk.idx].label;
      tr.onclick = () => selectNode(mk.idx);
    }
    table.appendChild(tr);
  });
  code.appendChild(table);
  if (focus) highlightRange(focus[0], focus[1], true);
}
function highlightRange(start, end, scroll) {
  document.querySelectorAll("#code tr.hl").forEach(tr => tr.classList.remove("hl"));
  let first = null;
  for (let n = start; n <= end; n++) {
    const tr = document.querySelector('#code tr[data-line="' + n + '"]');
    if (tr) { tr.classList.add("hl"); if (!first) first = tr; }
  }
  if (first && scroll) first.scrollIntoView({ block: "center" });
}

/* ---------- 详解渲染（markdown-lite） ---------- */
function mdLite(text) {
  const lines = text.split("\n");
  let html = "", inList = false, buf = [];
  const flushP = () => {
    if (buf.length) { html += "<p>" + inline(buf.join(" ")) + "</p>"; buf = []; }
  };
  const inline = s => esc(s)
    .replace(/`([^`]+)`/g, "<code>$1</code>")
    .replace(/\*\*([^*]+)\*\*/g, "<strong>$1</strong>");
  for (const raw of lines) {
    const line = raw.trim();
    if (!line) { flushP(); if (inList) { html += "</ul>"; inList = false; } continue; }
    if (line.startsWith("- ")) {
      flushP();
      if (!inList) { html += "<ul>"; inList = true; }
      html += "<li>" + inline(line.slice(2)) + "</li>";
      continue;
    }
    if (inList) { html += "</ul>"; inList = false; }
    buf.push(line);
  }
  flushP();
  if (inList) html += "</ul>";
  return html;
}

/* ---------- 流程渲染与节点选择 ---------- */
const KIND_ICON = { start: "▶", step: "●", decision: "?", db: "▤", io: "⇄", end: "■" };
function syncHash() {
  const f = FLOWS[state.flow];
  if (!f) return;
  const s = state.node >= 0 ? state.node + 1 : 1;
  history.replaceState(null, "", "#flow=" + encodeURIComponent(f.id) + "&step=" + s);
}
function renderTabs() {
  const tabs = document.getElementById("flow-tabs");
  tabs.innerHTML = "";
  FLOWS.forEach((f, i) => {
    const b = document.createElement("button");
    b.className = i === state.flow ? "active" : "";
    b.innerHTML = '<span></span><span class="tcnt">' + f.nodes.length + "</span>";
    b.querySelector("span").textContent = f.title;
    b.onclick = () => switchFlow(i, 0);
    tabs.appendChild(b);
  });
}
function switchFlow(flowIdx, nodeIdx) {
  state.flow = flowIdx;
  state.node = -1;
  renderTabs();
  renderTree();
  renderFlow();
  if (typeof nodeIdx === "number" && nodeIdx >= 0 && nodeIdx < FLOWS[flowIdx].nodes.length) {
    selectNode(nodeIdx);
  } else {
    openIntroFile();
  }
}
function openIntroFile() {
  const flow = FLOWS[state.flow];
  document.getElementById("detail").innerHTML =
    '<div class="body" style="color:var(--faint)">点击一个流程节点开始学习。</div>';
  openFile(flow.nodes[0].file);
}
function renderFlow() {
  const flow = FLOWS[state.flow];
  const body = document.getElementById("flow-body");
  body.innerHTML = "";
  const intro = document.createElement("div");
  intro.className = "flow-intro"; intro.textContent = flow.intro;
  body.appendChild(intro);
  flow.nodes.forEach((n, idx) => {
    if (idx > 0) {
      const a = document.createElement("div");
      a.className = "arrow";
      body.appendChild(a);
    }
    const el = document.createElement("div");
    el.className = "node" + (idx === state.node ? " active" : "");
    el.dataset.idx = idx;
    const stepNo = String(idx + 1).padStart(2, "0");
    let branchHtml = "";
    if (n.branches && n.branches.length) {
      branchHtml = '<div class="nbranches">' + n.branches.map(b =>
        '<span class="nbranch">' + esc(b) + "</span>").join("") + "</div>";
    }
    el.innerHTML =
      '<div class="badge kind-' + n.kind + '">' + KIND_ICON[n.kind] + "</div>" +
      '<div class="ncard"><div class="ntop"><span class="nnum">#' + stepNo + '</span>' +
      '<span class="nlabel"></span><span class="nlayer"></span></div>' +
      '<span class="nfile"></span>' + branchHtml + "</div>";
    el.querySelector(".nlabel").textContent = n.label;
    el.querySelector(".nlayer").textContent = n.layer || "";
    el.querySelector(".nfile").textContent = n.file + " · " + n.sym + " (L" + n.range[0] + "-L" + n.range[1] + ")";
    el.onclick = () => selectNode(idx);
    body.appendChild(el);
  });
}
function selectNode(idx) {
  const flow = FLOWS[state.flow];
  const n = flow.nodes[idx];
  state.node = idx;
  syncHash();
  document.querySelectorAll(".node").forEach(el => el.classList.toggle("active", +el.dataset.idx === idx));
  const where = n.file + " · " + n.sym + "  (L" + n.range[0] + "-L" + n.range[1] + ")";
  openFile(n.file, n.range, n.sym);
  const d = document.getElementById("detail");
  let links = "";
  if (n.link_targets && n.link_targets.length) {
    links = '<div class="links">' + n.link_targets.map((lt, li) =>
      '<span class="lk" data-li="' + li + '">↗ ' + esc(lt.file + ":" + lt.sym) +
      " (L" + lt.range[0] + "-L" + lt.range[1] + ")</span>").join("") + "</div>";
  }
  const pct = Math.round(((idx + 1) / flow.nodes.length) * 100);
  d.innerHTML =
    '<div class="dhead"><h3></h3><button class="hbtn" id="toggle-detail">' +
    (state.detailExpanded ? "收起详解" : "展开详解") + "</button></div>" +
    "<div class='where' title='点击重新定位左侧代码'>" + esc(where) + "</div>" +
    "<div class='body'>" + mdLite(n.detail) + "</div>" + links +
    '<div class="nav"><button id="prev">← 上一步</button><button id="next">下一步 →</button>' +
    '<div class="pbar"><i style="width:' + pct + '%"></i></div>' +
    "<span style='color:var(--faint);font-size:11px;font-family:var(--mono)'>" +
    (idx + 1) + " / " + flow.nodes.length + "</span></div>";
  d.querySelector("h3").textContent = "#" + String(idx + 1).padStart(2, "0") + " " + n.label;
  d.querySelector(".where").onclick = () => openFile(n.file, n.range, n.sym);
  d.querySelector("#toggle-detail").onclick = () => {
    state.detailExpanded = !state.detailExpanded;
    d.classList.toggle("expanded", state.detailExpanded);
    d.querySelector("#toggle-detail").textContent = state.detailExpanded ? "收起详解" : "展开详解";
  };
  d.querySelectorAll(".lk").forEach(lk => {
    lk.onclick = () => {
      const lt = n.link_targets[+lk.dataset.li];
      if (!lt) return;
      const hit = flow.nodes.findIndex(x => x.file === lt.file && x.sym === lt.sym);
      if (hit >= 0) selectNode(hit); else openFile(lt.file, lt.range, lt.sym);
    };
  });
  d.querySelector("#prev").onclick = () => selectNode(Math.max(0, idx - 1));
  d.querySelector("#next").onclick = () => selectNode(Math.min(flow.nodes.length - 1, idx + 1));
  const nodeEl = document.querySelector('.node[data-idx="' + idx + '"]');
  if (nodeEl) nodeEl.scrollIntoView({ block: "nearest" });
}

/* ---------- 交互控件：搜索 / 主题 / 分割条 / 复制 / Hash ---------- */
const searchInput = document.getElementById("tree-search");
searchInput.oninput = e => { state.filter = e.target.value.trim().toLowerCase(); renderTree(); };
searchInput.addEventListener("keydown", e => {
  if (e.key === "Escape") { searchInput.value = ""; state.filter = ""; renderTree(); searchInput.blur(); }
});
document.getElementById("only-flow-files").onchange = e => { state.onlyFlow = e.target.checked; renderTree(); };

const themeBtn = document.getElementById("theme-toggle");
function applyTheme(light) {
  document.documentElement.classList.toggle("light", light);
  themeBtn.textContent = light ? "深色主题" : "浅色主题";
  try { localStorage.setItem("minisca_learn_theme", light ? "light" : "dark"); } catch (_) {}
}
themeBtn.onclick = () => applyTheme(!document.documentElement.classList.contains("light"));
try { if (localStorage.getItem("minisca_learn_theme") === "light") applyTheme(true); } catch (_) {}

document.getElementById("copy-loc").onclick = () => {
  if (!state.file) return;
  const text = state.activeRange ? `${state.file}:${state.activeRange[0]}-${state.activeRange[1]}` : state.file;
  if (navigator.clipboard) navigator.clipboard.writeText(text).catch(() => {});
  const btn = document.getElementById("copy-loc");
  btn.textContent = "已复制";
  setTimeout(() => { btn.textContent = "复制"; }, 1200);
};

const splitter = document.getElementById("splitter");
const leftPane = document.getElementById("left");
let dragging = false;
splitter.addEventListener("mousedown", () => { dragging = true; splitter.classList.add("dragging"); document.body.style.userSelect = "none"; });
window.addEventListener("mousemove", e => {
  if (!dragging) return;
  const pct = Math.max(28, Math.min(72, (e.clientX / window.innerWidth) * 100));
  leftPane.style.width = pct + "%";
});
window.addEventListener("mouseup", () => {
  if (!dragging) return;
  dragging = false; splitter.classList.remove("dragging"); document.body.style.userSelect = "";
});

document.addEventListener("keydown", e => {
  if (e.target && (e.target.tagName === "INPUT" || e.target.tagName === "TEXTAREA")) return;
  if (e.key !== "ArrowLeft" && e.key !== "ArrowRight") return;
  const flow = FLOWS[state.flow];
  if (state.node < 0) return;
  e.preventDefault();
  selectNode(Math.max(0, Math.min(flow.nodes.length - 1, state.node + (e.key === "ArrowRight" ? 1 : -1))));
});

function initFromHash() {
  const m = location.hash.match(/flow=([^&]+)(?:&step=(\d+))?/);
  if (!m) { switchFlow(0, 0); return; }
  const fid = decodeURIComponent(m[1]);
  const fIdx = FLOWS.findIndex(f => f.id === fid);
  const sIdx = m[2] ? Math.max(0, parseInt(m[2], 10) - 1) : 0;
  switchFlow(fIdx >= 0 ? fIdx : 0, sIdx);
}
initFromHash();
</script>
</body>
</html>
"""

# --------------------------------------------------------------------------
# 5. 构建
# --------------------------------------------------------------------------


def _layer_for(path):
    if path.startswith("web/"):
        return "Web 前端"
    if path.startswith("cmd/"):
        return "CLI 入口"
    if path.startswith("internal/httpapi/"):
        return "Go HTTP"
    if path.startswith("internal/app/"):
        return "Go App"
    if path.startswith("internal/workerhost/"):
        return "WorkerHost"
    if path.startswith("internal/tools/"):
        return "Go 工具"
    if path.startswith("internal/modelgate/"):
        return "ModelGate"
    if path.startswith("internal/llm/"):
        return "Go LLM"
    if path.startswith("internal/store/"):
        return "PostgreSQL"
    if path.startswith("internal/workspace/"):
        return "快照导入"
    if path.startswith("agent/"):
        return "Python Agent"
    if path.startswith("eval/"):
        return "Python 评测"
    if path.startswith("rules/"):
        return "Semgrep 规则"
    return "源码"


def main():
    files_spec = collect_files()
    files_data = {}
    for spec in files_spec:
        text = (ROOT / spec["path"]).read_text(encoding="utf-8")
        files_data[spec["path"]] = {
            "path": spec["path"],
            "group": spec["group"],
            "lang": spec["lang"],
            "lines": text.splitlines(),
        }

    symbol_cache = {}
    resolved = 0
    resolved_links = 0
    for flow in FLOWS:
        for node in flow["nodes"]:
            node["layer"] = _layer_for(node["file"])
            node["range"] = list(resolve(node["file"], node["sym"], files_data, symbol_cache))
            resolved += 1
            link_targets = []
            for raw_link in node.get("link") or []:
                lpath, lsym = raw_link.split(":", 1)
                lrange = list(resolve(lpath, lsym, files_data, symbol_cache))
                link_targets.append({"file": lpath, "sym": lsym, "range": lrange})
                resolved_links += 1
            if link_targets:
                node["link_targets"] = link_targets

    files_json = json.dumps(files_data, ensure_ascii=False, separators=(",", ":")).replace("</", "<\\/")
    flows_json = json.dumps(FLOWS, ensure_ascii=False, separators=(",", ":")).replace("</", "<\\/")
    html = (
        TEMPLATE
        .replace("__FILES__", files_json)
        .replace("__FLOWS__", flows_json)
    )
    OUT.parent.mkdir(parents=True, exist_ok=True)
    OUT.write_bytes(html.encode("utf-8"))

    total_lines = sum(len(v["lines"]) for v in files_data.values())
    print(f"OK: {OUT.relative_to(ROOT)}")
    print(f"  文件 {len(files_data)} 个 / {total_lines} 行")
    print(f"  流程 {len(FLOWS)} 条 / 节点锚点 {resolved} 个 / 关联锚点 {resolved_links} 个全部解析成功")


if __name__ == "__main__":
    sys.exit(main())
