# MiniSCA 进度记录

实现、联调、模型审查与文档检查分别登记；软件发布以对应版本的验收结果为准。

## 1. 当前进展

| 范围 | 已有实现与记录 | 待完成的验收 |
| --- | --- | --- |
| Go 与桌面入口 | 配置、ZIP 导入、幂等提交、历史查询与会话管理、漏洞台账 `/api/findings`、用量统计 `/api/usage`、运行暂停／恢复／停止接口及 SSE | 迁移 `001`–`022` 已有开发库记录；`023`–`028` 待本机执行 `db migrate` 并完成 V2.5 页面联调 |
| 源码工具 | 目录、检索、分段读取、范围、引用、覆盖、`go-tree-sitter v0.25.0` 四语言结构导航（`--symbols`）及 Semgrep `1.171.0` 本地规则扫描（`--semgrep --json`，`rules/semgrep/` 11/11 `--test`，支持子目录递归加载与 `InspectSemgrep` 实时探测 `/api/tools`） | 已完成 `V2-S01`–`V2-S07` 与 `V2-S20` 四语言基线、`V2-S18`/`S21`/`S22` 核对及 `InspectSemgrep` 单测；第 4 周将扩充 50–100 条社区离线规则跑高噪降误报对照 |
| Python 与 WorkerHost | uv 环境（`--locked --check` 通过）、固定入口、双向 JSONL、身份、工具转交（含 `symbols`/`semgrep`）、检查点（v1/v2）、流式思考、停止报告及 `pipeline_mode`/`max_calls`/`max_tokens` 透传 | S16 的宿主文件、网络、资源 OS 级隔离保持为已知缺口（V1/V2 可信 Agent 前提） |
| 模型准入与发送 | 共享计数、请求幂等、拒绝、流式发送、未知账本及 `plan`/`verify` 用途与运行级总预算守卫（`ErrBudgetExhausted`） | V1 结算与 V2 四语言对照（`single` 20 调用 129,723 tok、`verify` 48 调用 177,799 tok，真实触发 `budget_exhausted` 与 `unknown` 记账）均已实测通过 |
| Python 调查 | `BaseAgent`、`context_selector`（Token 估算、区间合并、分组裁剪与 `omitted_refs`）、`Planner → Worker → Verifier` 角色交接与物理盲复核隔离（`roles.py`） | V1 与 V2 四语言真实调查及独立盲复核均已通过（8/8 正式运行 `model_concluded`，每样例前 2 候选均获 `confirmed_both`）；超 16k 窗口 `omitted_refs` 裁剪由单测覆盖 |
| 报告与页面 | 双栏工作台、源码引用、覆盖、报告一致性徽标和轮次角色标记；V1 和 V2 浏览器验收见第 3 节 | V2 的真实报告未出现 `disputed`，该状态有代码与构建核对；待 S35 人工签认 |
| 系统可观测性 | 已有事件、`run.round` 角色事件、调用、证据、运行编号与关联矩阵作为基础 | V3 Prometheus；V4 运行详情、整体统计及五类诊断场景 |
| 独立评测 | `eval/` 的独立 uv 环境、仓外标签隔离、多引用与两类跨文件计分；V2 完成四语言三组对照 | V2 `S23` 待登记人工用时与语义复核签认 |

实现依据：[应用处理](../internal/app/agent.go)、[审查命令](../cmd/minisca/review.go)、[Python 调查](../agent/src/minisca_agent/base_agent.py)、[上下文与角色](../agent/src/minisca_agent/roles.py)、[模型准入](../internal/modelgate/modelgate.go)、[源码工具](../internal/tools/tools.go)、[独立评测](../eval/src/minisca_eval/scorer.py)。代码存在与模型效果分别登记。

## 2. 当前执行任务

| 阶段 / 任务组 | 当前状态与已取得结果 | 下一步与规格归属 |
| --- | --- | --- |
| V1 收尾与人工签认 | 三语言真实模型审查、浏览器端到端验收、`S35` 独立初评与 `S36` 核对材料已全部归档，开发库结构已最新 | 待人类完成 `S35` 最终签认 |
| V2 第 1–3 组（静态工具 / 上下文 / 盲复核 / 独立评测） | 全部已完成并验收（模型请求 = 0）：含 `go-tree-sitter`、Semgrep 11/11 `--test`、`context_selector`、`Planner → Worker → Verifier`、`modelgate` 预算守卫与 `eval/` | `V2-S01`–`V2-S17` 已归档至 `data/doc-updates/V2/` |
| V2 第 4 组：`S20` 规则基线与 `S18/S21/S22` 真实对照 | 已完成四语言全集对照（`rules` 4 组 `21.4s`；`single` 4 组 `20` 调用/`129,723` tok；`verify` 4 组 `48` 调用/`177,799` tok，另留档前置超时失败 run `01a1fe42`） | 已归档至 `data/doc-updates/V2/S20-20261121/` 与 `S18-S22-20261121/` |
| V2 第 4 组：`S19` 浏览器验收、`S23` 计分与 `S24` 核对 | `S19` 双语言页面验收通过（0 写请求/0 新增模型调用）；`S23` 全集 `rules` `70.6%`/`61.5%`/`0/4`、`single` `70.8%`/`92.3%`/`3/4`、`verify` `77.8%`/`100.0%`/`4/4`；`S24` 自动构建、`semgrep --test` 与 `make check` 全绿 | **待人类补齐 `V2-S23` 人工用时（`human_seconds`）与语义复核签认**；归档见 `S19-20261121/`、`S23-20261121/`、`S24-20261121/` |
| V2.5 增强 | 迁移 `023`–`028`、漏洞台账、集中用量、模型配置与切换、暂停及检查点恢复、工具和正文实时进度、续审队列、可选带入上一轮发现、通用对话停止后保留部分回复、导出已确认漏洞、Semgrep 版本与规则列表 | 用当前构建执行 `db migrate` 后核对页面、数据库和获准的模型调用；数据库集成测试使用 `MINISCA_TEST_PG_DSN` |
| **V3 精简版规划（8 周冲刺第 1–2 周）** | 已定稿 [V3 开发规格](specs/V3-可靠执行与并行复核.md)（`V3-S01`–`V3-S14`，迁移 `029_*` 起）：固定 3 级 DAG 并行复核（`verify` 载荷预留客观上下文槽位）、Outbox + Asynq + 双隔离 Docker Worker（收口 `S16`）、租约/`fencing_token`/`effect_id`、控制面与 3 类故障压测 | 待完成 V2.5 本机实库复测后按 `V3-S01` 启动 |
| **W4 业务安全与真假验证规划（第 4 周）** | 已定稿 [W4 开发规格](specs/W4-业务安全与真假验证.md)（`W4-S01`–`W4-S12`）：`BusinessContext` 业务规则契约、Python/Go/Java `call_chain` 调用骨架、四类真假验证模板与确定性增强盲复核、前后置物理事实与 `trace_steps` 校验、业务配对真假反转与社区规则高噪 `B0–B3` 双基准评测 | 承接 V3 并行 `verify` 与 V4 网关治理，按 `W4-S01` 推进 |

本轮 V2 真实模型对照严格共享冻结四语言公开样例、`glm-5.3-flash` 模型、五工具集与 `--max-calls 12 --max-tokens 100000` 预算上限。CloudBuy 仍留作独立评测，人工标签与答案保持独立身份和目录。

## 3. 已有运行记录索引

验收记录按任务和对应构建保存。发布条件见第 2 节和各版本规格。

| 范围 | 已有实际结果 | 记录位置 |
| --- | --- | --- |
| S01 基础入口 | 专用 PostgreSQL 迁移、重复迁移、任务查询及自有 Go 检查 | [S01](../data/doc-updates/V1/S01-20261114/) |
| S02 公开输入 | samples 中四种语言样例、固定 ZIP 与摘要，标签由独立身份填写 | [S02](../data/doc-updates/V1/S02-20261114/) |
| S03 查询 | 实际 HTTP 分页、详情、错误与重启后查询 | [S03](../data/doc-updates/V1/S03-20261114/) |
| S04 上传 | 实际合法、空、无效及超限 ZIP，原始需求与失败会话 | [S04](../data/doc-updates/V1/S04-20261114/) |
| S05 幂等 | 同键同内容、同键不同内容及四个并发提交，历史数据保持 | [S05](../data/doc-updates/V1/S05-20261114/) |
| S06 桌面入口 | 类型与构建、真实会话、键盘、主题、刷新及开发代理 | [S06](../data/doc-updates/V1/S06-20261114/) |
| S07 上传交互 | 实际文件选择、拖入、空需求、原文保持、重复提交和失败后输入保留 | [S07](../data/doc-updates/V1/S07-20261115/) |
| S08 导入事件 | 真实事件顺序、重连续传、连接状态及任务数量 | [S08](../data/doc-updates/V1/S08-20261115/) |
| S09–S13 源码工具 | 真实文件分页、检索、80 行及 12 KB 读取、摘要、范围、引用与覆盖 | [源码工具](../data/doc-updates/V1/S09-S13-20261115/) |
| S14–S24 联调 | 真实 Python、工具与环境变量探针、六个并发请求争取一次授权、检查点、无额度终态及中断登记；完整运行限制待验 | [进程与准入](../data/doc-updates/V1/S14-S24-20261116/) |
| 真实模型验收 | dropnote(Go) 与 logdigest(Python) 各一次真实审查（glm-5.3-flash，共 8 次调用全部结算）：CLI 重点注入生效、轮次用尽归档 failed、concluded 归档 completed、排除项带证据引用、检索片段进入调查记录、单运行覆盖清单与账本归属、报告/Markdown/SSE 复验通过 | [验收记录](../data/doc-updates/20261117-review-fixes/ACCEPTANCE.md) |
| V1 收尾批次 | E01 幂等（同重点复用先行于运行中护栏、parent_run_id 迁移 010）；三组真实运行齐备（Python/Go/Java × 页面/CLI 路径，12 候选/9 排除/8 未决、12 调用全结算约 6 万 token，跨文件链路带行号）；S31 API 层五项验证；S16 身份实测（白名单/快照完整性通过，宿主文件/网络/资源上限如实登记为缺口）；S34 关联矩阵 | [收尾记录](../data/doc-updates/20261117-v1-final/RESULTS.md) |
| 平台工作台与 Agent 技能 | 真实模型使用选定技能调查；核对用户原文、执行目标、检查点以及候选和排除的引用 | [验收记录](../data/doc-updates/20261118-agent-skills/RESULTS.md) |
| 报告与续审数据库验收 | 迁移 `021`／`022`、续审幂等、报告字段和证据范围校验、已有快照查询、CLI 退出码；真实 PostgreSQL 集成测试与 `make check` 通过 | [验证记录](../data/doc-updates/20261121-review-fixes/VERIFY.md) |
| V1 浏览器验收 | 欢迎页、只读操作无新增请求、`2560–1024` 响应式、浅深主题、`dropnote` 从上传经 SSE 到 `model_concluded`（15,213 token），以及重新加载和页面删除会话 | [浏览器验收](../data/doc-updates/20261121-v1-s36-release/BROWSER-ACCEPTANCE.md) |
| V2-S01–S07 静态工具与选型 | 研究 03 CWE 选型表、四语言 Tree-sitter 绑定与 `--symbols`、Semgrep 本地规则 11/11 正反例测试、`--semgrep`、四语言公开快照实测与 `agent check` 六项探针全通（模型请求=0） | [V2-S01–S07](../data/doc-updates/V2/S01-S07-20261121/RESULTS.md) |
| V2-S08–S14 上下文与盲复核 | Token 上下文选择、角色交接、盲复核隔离、报告一致性徽标、轮次角色签名、`modelgate` 预算守卫与前端生产构建通过（模型请求=0） | [V2-S08–S14](../data/doc-updates/V2/S08-S14-20261121/RESULTS.md) |
| V2-S15–S17 独立评测项目 | `eval/` 独立 uv 环境锁定、`minisca-eval` 公开拉取与离线对照计分（含封存报告零调用实测、`eval-check` 并入 `make check`） | [V2-S15–S17](../data/doc-updates/V2/S15-S17-20261121/RESULTS.md) |
| V2-S20 规则扫描基线组 | 新增 `task show --semgrep --json`，完成四语言公开快照基线扫描归档（2/6/3/6 共 17 命中、`21.4s`，模型请求=0） | [V2-S20](../data/doc-updates/V2/S20-20261121/RESULTS.md) |
| V2-S18/S21/S22 真实对照运行 | `glm-5.3-flash` 同预算四语言对照：`verify` 4 组 48 调用 `177,799` tok（每组前 2 候选均 `confirmed_both`），`single` 4 组 20 调用 `129,723` tok；另如实留档 `01a1fe42` 180s 超时失败记录 | [V2-S18–S22](../data/doc-updates/V2/S18-S22-20261121/RESULTS.md) |
| V2-S23 独立离线对照计分 | 升级 `scorer.py` 多引用去重与双类跨文件核验；隔离评测子代理完成四语言三组计分：`rules` 70.6%/61.5%/0/4，`single` 70.8%/92.3%/3/4，`verify` 77.8%/100.0%/4/4（SHA-256 复算一致、零泄漏、模型请求=0） | [V2-S23 对照](../data/doc-updates/V2/S23-20261121/COMPARISON.md) |
| V2-S19 浏览器级页面验收 | 真实浏览器对 `127.0.0.1:8080` 完成工具管理（`V2-S07` 五工具）、`dropnote` (`01a1fe19`/`01a1fe4e`) 与 `logdigest` (`01a1fe36`) 角色签名、一致性徽标、标注隔离、源码跳转、下载及刷新检查（0 写请求、0 新增模型调用） | [V2-S19 浏览器验收](../data/doc-updates/V2/S19-20261121/BROWSER-ACCEPTANCE.md) |
| V2-S24 发布前置核对 | `npm run build`、`uv --locked --check`、`semgrep --test` `11/11`、`git ls-files` 无敏感追踪及 `make check` 全绿；保留待 `V2-S23` 人工用时签认 | [V2-S24 核对](../data/doc-updates/V2/S24-20261121/V2-RELEASE-CHECK.md) |
| S35 独立计分与 S36 发布核对 | 三语言初评：13 候选、9 排除、8 未决；必报命中 8/10、明确误报 0、跨文件 3/3。S36 核对 `R01–R13`、`S01–S36` 与 71 个能力项；人工签认与 S16 边界见第 2 节 | [S36 核对](../data/doc-updates/20261121-v1-s36-release/S36-RELEASE-CHECK.md) |

## 4. 后续版本与记录要求

- 版本交付和验收安排统一见[完整开发计划](outputs/CodeScan-Distributed-完整开发计划.md)第 10 节。
- V2 起及第 4 周扩充样本的规则、单 Agent、独立复核对照须固定模型、工具及总费用或 Token 上限，保留误报、遗漏、未决、用量、人工时间和原始报告。
- 每项状态关联版本、输入、命令、原始输出、退出状态及对应记录；失败、未知和未执行保持可查。后续源码变化需要对应复验。

产品要求见 [prd.md](../prd.md)，技术及操作字段见 [arch.md](../arch.md)，V1 规格见 [V1 规格](specs/V1-单Agent源码审查.md)，V2 规格见 [V2 规格](specs/V2-独立复核与静态工具.md)，V3 规格见 [V3 规格](specs/V3-可靠执行与并行复核.md)，W4 规格见 [W4 规格](specs/W4-业务安全与真假验证.md)，界面行为见 [DESIGN.md](../DESIGN.md)，开发操作遵守 [AGENTS.md](../AGENTS.md)。
