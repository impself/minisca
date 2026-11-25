# 03 · Agent 调查循环、上下文裁剪与物理盲复核

**阶段定位**：V1 单 Agent 闭环 ＋ V2 角色协作、Token 选择与盲复核  
**核心源码**：
- [base_agent.py](../../../agent/src/minisca_agent/base_agent.py)
- [context_selector.py](../../../agent/src/minisca_agent/context_selector.py)
- [roles.py](../../../agent/src/minisca_agent/roles.py)
- [agent.go](../../../internal/app/agent.go)

---

## 一、背景与设计思想（为什么这样设计 Agent？）

1. **为什么自研轻量 `BaseAgent` + `ScanPipeline`，而不用 LangChain / LangGraph？**
   - 代码审计对**可解释性、Token 预算精确控制、状态序列化（检查点）、权限物理隔离与确定性边界测试**要求极高。
   - 重型框架层层抽象后，底层提示词拼接、重试行为、Tool Call 状态往往变成黑盒，很难证明“Verifier 的输入绝对没泄露 Worker 结论”，也难以把每一次 `model.request` 精确映射到 Go 的账本 `call_id` 与预算配额。
   - 自研核心循环不到几百行代码，每轮输入输出、停止原因（`model_concluded` / `budget_exhausted` / `rounds_exhausted` / `format_error`）和检查点结构完全透明可控。
2. **两篇经典方法论如何在工程中落地？**
   - **Anthropic *Building Effective Agents***（Orchestrator-Worker + Evaluator-Optimizer 思想）：`Planner` 拆解调查子问题与范围、`Worker` 收集证据并给出初判、`Verifier` 独立评估。
   - **AutoChecker 反馈修订**：每轮要求模型可选输出结构化自检字段：`tentative_verdict`（初判）、`missing_evidence_kind`（还缺什么证据）、`next_question`（下一步读取要回答什么问题），防止大模型无目的瞎读文件。
   - **ScenSCT 正负向核对**：既要看漏洞触发路径（正向成立条件），更要追踪调用方、校验函数和配置中**是否已有可靠的防护措施**（负向排除依据）。

---

## 二、核心机制拆解

### 1. 调查循环与双端强制证据校验（防大模型幻觉）
大模型做审计最常见的致命问题：**未读源码直接凭函数名脑补漏洞或瞎编行号**。MiniSCA 在 **Python 侧 + Go 侧做了双重铁门校验**：
- **Python `BaseAgent` 侧**：
  - 所有读文件请求经过 `ToolDispatcher` → Go 返回真实行号片段与 `evidence_id`，记入 `self._read_spans`。
  - 提交报告 `_final_report` 时校验每个候选位置的 `path` 必须在 `self._read_spans` 且 `role == "primary"` 的真实已读区间内；未覆盖到的候选会自动降级，不能混入正式候选。
  - 若模型输出非协议 JSON 或缺失 `actions`/`report`，在未达 `max_rounds` 时追加系统纠偏提示继续下一轮，达上限则如实以 `format_error` / `rounds_exhausted` 归档（绝不伪造“零漏洞”）。
- **Go `handleRunFinish` 侧（最后一道信任门）**：
  - Python 进程即便被模型输出诱导构造出假报告，提交给 Go `report.submit` 时仍会被重新校验：
    1. 候选 `location` 必须落在 `effScope` 允许的 `RolePrimary` 范围内；
    2. 每一条引用的 `evidence_id` 必须真实存在于本次 `run_id` 下，且行范围覆盖所声明位置；
    3. 对于标记为 **`confirmed_both`（双方独立确认）** 的条目，Go 还会额外查 `EvidenceReadByWork(ctx, runID, evidenceID, "verifier", vr.WorkID)`——**就算引用本身是真的，但如果是 Worker 读的而不是 Verifier 自己用独立 `work_id`（如 `V-C1`）亲自回读的，Go 照样拒绝接收！**

### 2. Token 上下文选择器（`context_selector.py`）
随着调查轮次增加，`read` 片段、搜索结果、round notes 会迅速撑爆模型上下文或 `150_000` 字节硬上限。`context_selector.py` 用确定性离线算法组织每次请求的 `materials`：
1. **保守离线估算（`estimate_tokens`）**：不联网依赖外部 tokenizer API，ASCII 按 `4 chars/token`、中文等非 ASCII 按 `1 token/char` 向上取整估算。
2. **可用预算切分**：从模型窗口 `max_context_tokens`（默认 `16,000`）扣除系统指令、输出预留（`2,000`）和独立复核预留（`2,000`），避免填满窗口导致输出截断。
3. **跨轮区间合并与重复行裁剪**：
   - `merge_read_spans` 将同一文件内重叠或间距 $\le 3$ 行（`ADJACENT_LINE_GAP = 3`）的已读区间合并；
   - `_clip_read_entry` 检查同文件后续读过哪些行：完全被后续读取覆盖的旧读取直接丢弃（快照不可变，不丢信息），部分重叠则仅裁掉旧片段的重叠行并注明省略行数。
4. **分优先级保核心、记省略清单（`omitted_refs`）**：
   - `_classify_entry` 按四级优先级装填：`0` 轮次摘要与系统反馈（保留最近思路） → `1` 符号定义（`symbols` definition） → `2` 核心源码读取与调用引用 → `3` 其他材料。
   - 装不下的低优先片段不静默丢弃，而是记录为结构化 `omitted_refs`（含路径、行区间、省略原因）附在报告与检查点中；若头部条目本身超限，则通过二分查找 `_truncate_to_budget` 按字节和 Token 上限精确截断。

### 3. 物理盲复核（Physical Blind Isolation，`roles.py`）
如果让同一个 Agent 会话自己检查自己的结论，或者把 Worker 的“漏洞标题、PoC、危害分析”塞给 Verifier，大模型极易产生**确认偏误（Confirmation Bias）**——顺着上文把误报说成真漏洞。
- **`build_blind_verifier_input` 物理裁剪**：
  - 严格只传：`work_id`（如 `V-C1`）、`snapshot_id`、用户原始 `goal`、`scope`、`target_location`（`path:start-end`），并把具体待核对问题改写为中立提问（`open_question`）。
  - **禁止传入** Worker 的分类结论（`candidate`/`excluded`）、`title`、`description`、`poc`、`impact`、`trace`、`reason` 及任何人工标签（`test_v2_pipeline.py` 用 `assertNotIn("WORKER_SECRET_TITLE", ...)` 做自动化回归守护）。
- **独立取证与确定性比对（`VerifierAgent` & `compare_verdicts`）**：
  - `VerifierAgent` 只能提交 `support` / `exclude` / `insufficient`；若模型提交 `support`/`exclude` 但未亲自调用 `read` 覆盖 `target_location`，`_validate_verdict` 会当场将其强行降级为 `insufficient`。
  - 结论拿回后，**不调大模型做二次裁判**，直接用纯确定性代码 `compare_verdicts` 产出三种机器可核对状态：`confirmed_both`（双方独立确认）、`disputed`（存在分歧，记录双方各自理由供人审判断）或 `unverified`（未复核/预算中止）。
  - **关键隔离**：机器自动 `verification_review` 只存报告 JSON 内，**绝不写入人工判定表 `candidate_annotations`**，保证机器复核与人工审计正交不污染。

---

## 三、面试高频追问

1. **面试官：做多 Agent 源码审计，怎么解决“多 Agent 互相吹捧/确认偏误”和“行号编造幻觉”？**
   - **答法要点**：① 防幻觉用**双端硬校验**——Python 侧校验引用必须命中真实 `read` 区间；Go 网关层复验 `evidence_id` 归属当前 `run_id`、范围权限、以及 `Verifier` 独立 `work_id` 的读取记录；② 防确认偏误用**物理输入裁剪（`build_blind_verifier_input`）**，从代码层面剥离 Worker 标题/理由/PoC，仅给中立锚点让 `VerifierAgent` 独立取证，最后用确定性规则产出 `confirmed_both`/`disputed` 徽标交由人审裁决。
2. **面试官：Agent 读了 10 个大文件上下文爆了怎么办？简单截取最后几千字有什么问题？**
   - **答法要点**：简单按尾截断会丢掉最初的定义位置和早期跨文件追踪线，甚至因重复读同一段代码浪费大量 Token。我们在 `context_selector` 中先按“跨轮行区间去重与邻近合并”（`_clip_read_entry`）压缩重复源码，再按“轮次笔记 → 函数定义 → 调用与源码证据 → 其他”分优先级装载，被剔除的片段记入 `omitted_refs` 让模型和人类都能明确知道“还有哪一段没看”。

---

## 四、行业五种技术路线对照与“反组件中心主义”

在业界代码安全审计 Agent 的常见实践中，大致存在五种取向，最终都收敛到同一条工程约束链——**受控执行环境 → 结构化项目画像 → 确定性候选 + 语义判断分离 → 发现与复核分离 → 全程可回溯与评测**：

| 行业常见路线 | 核心做法 | MiniSCA 如何吸纳 / 为何取舍 |
| --- | --- | --- |
| **1. 路线盘点综述型** | 并置 Prompt、RAG、Agent、CPG、CodeQL、MCP、Skills、PoC | 正视其指出的 Agent 核心风险（路径不完整、成本长尾、误调工具、仓库 Prompt 注入、第三方 Skill 投毒）并逐一加工程约束 |
| **2. 项目画像派（先读懂，再审计）** | 由规则与索引先生成「项目卡」和函数/类型符号大纲，反对整文件盲读 | **W4 补齐重点**：在进入 `Planner` 前确定性生成含依赖/框架/入口/缺口标记的 `ProjectProfile`，对 $>200$ 行大文件先用 `Tree-sitter` 看大纲再按函数行号 `read` |
| **3. 三层分工派** | 确定性扫描（AST/调用图/规则）+ LLM 语义探索 + Agent 分阶段编排 | MiniSCA 已全面落地：`symbols` + `Semgrep` 产出线索、`BaseAgent` 做语义探索与反证、Go/Python 强制区别“代码事实”与“推理推测” |
| **4. 多 Agent 平台派（如 CodeScan-Artex）** | 拆分为可并行意图，装配层剥离 MCP/外网/自定义命令，保留受控本地文件工具并配独立复核角色 | MiniSCA 已落地只读白名单工具集与 `Planner → Worker → Verifier` 隔离，V3 进一步在 Worker 节点以只读挂载 + 断网容器沙箱固化 |
| **5. 方法论反思派** | 反对“技术组件中心主义”（盲目堆 SAST/CPG/RAG/MCP），主张把被审仓库当恶意输入并建设持续评测 | MiniSCA **拒绝盲目堆 RAG、外部 MCP 与动态 PoC 沙箱**，转而把重心放在独立 `eval/` 三组对照评测与 **三层防线（容器隔离 + 工具白名单 + 防 Prompt 注入定界）** |

- **面试金句（讲架构取舍）**：
  - *“做代码审计 Agent 最怕‘组件中心主义’——盲目接向量库 RAG、开放外部 MCP 或自动跑 PoC。代码审计讲究精确符号与行号证据，Tree-sitter + Grep + 受控本地 Semgrep 再配确定性项目卡比向量切块准得多；而且被审仓库本身是潜在恶意输入，必须构建‘Docker OS 沙箱（V3）＋ Go 网关能力白名单 ＋ 不可信源码定界防 Prompt 注入（W4）’的三层纵深防御。”*

---

## 五、可证伪声明、正交证据阶梯与分阶段投影（W4 设计原则）

1. **可证伪声明与正交证据阶梯（`E0–E5`）**：
   - 漏洞候选不能只是自然语言描述，应显式说明**成立前提（`precondition`）**与**已核查的防护/反证（`counter_evidence`）**，不得靠模型猜测补齐缺失事实。
   - **证据强度（`E0–E5`）与业务严重度正交解耦**，且必须由 Go 后端根据真实持久化记录确定性推导，绝不让大模型自评：
     - `E0`：仅规则命中或模型直觉（未回读上下文）；
     - `E1`：单文件源码 `read` 确认危险点；
     - `E2`：跨文件多段 `refs` 覆盖调用链；
     - `E3`：`Verifier` 独立盲复核双向确认（`confirmed_both`）；
     - `E4`：人工审计员确认（`candidate_annotations`）；
     - `E5`：代表性环境动态复现（MiniSCA 诚实标为“未运行验证”，不伪造运行证明）。
2. **项目画像与动态证据物理分离＋分阶段最小投影**：
   - 快照级稳定工程事实（`ProjectProfile`：语言/框架/目录角色/入口/依赖/大文件符号大纲）按 `snapshot_digest` 计算一次、跨运行复用，不与漏洞级动态 `evidence_reads` 混存。
   - 严禁把整张项目卡塞给每个 Agent，而是按阶段投影最小视图：`Planner` 仅看目录/框架/入口与缺口标记；`Worker` 仅看子问题相关大文件符号大纲；`Verifier` **仅看目标锚点与必要语言/框架事实，不看全局危险点清单**以维护盲态独立性。
3. **确定性增强盲复核、三语言调用骨架与业务不变量验证（W4 核心）**：
   - 在坚守不透传 Worker 主观结论（`title`/`description`/`trace`）的物理防偏见底线下，由 Go 工具层为 Python/Go/Java 候选确定性计算 `(path, line)` 所属外层函数与受限向上调用骨架（`call_chain`），连同风险分类模板（`business_invariant` / `authz` / `dataflow` / `secret_config`）及用户确认的业务上下文契约（`BusinessContext`）注入 `Verifier` 初始材料，将单候选复核从 ~3 轮压至 `≤ 2` 轮以覆盖 `C3+` 误报区；
   - 前置对非生产路径、无 Shell 参数数组、低熵占位符打 `FactTags`，后置由 Python 拦截明显物理矛盾并由 Go `handleRunFinish` 强校验 `format_version="2"` 可选 `trace_steps` 每跳均落在已读 `evidence` 区间内；
   - 公共审查方法与证据红线沉淀在 `SYSTEM_INSTRUCTION` 底座，技能库（`skills`，单次最多选 3 个）仅编写大类漏洞/框架差异检查点（控制在 200–400 字），避免超长 Prompt 导致的指令漂移与知识冗余。
