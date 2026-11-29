# MiniSCA 进度记录

实现、联调、模型审查与文档检查分别登记；软件发布以对应版本的验收结果为准。

## 1. 当前进展

| 范围 | 已有实现与记录 | 待完成的验收 |
| --- | --- | --- |
| Go 与桌面入口 | 配置、ZIP 导入、幂等提交、历史查询与会话管理、漏洞台账 `/api/findings`、用量统计 `/api/usage`、运行暂停／恢复／停止接口及 SSE | 迁移 `001`–`022` 已有开发库记录；`023`–`029` 待本机执行 `db migrate` 并完成 V2.5 页面联调 |
| 源码工具 | 目录、检索、分段读取、范围、引用、覆盖、`go-tree-sitter v0.25.0` 四语言结构导航（`--symbols`）及 Semgrep `1.171.0` 本地规则扫描（`--semgrep --json`，`rules/semgrep/` 11/11 `--test`，支持子目录递归加载与 `InspectSemgrep` 实时探测 `/api/tools`） | 已完成 `V2-S01`–`V2-S07` 与 `V2-S20` 四语言基线、`V2-S18`/`S21`/`S22` 核对及 `InspectSemgrep` 单测；第 4 周将扩充 50–100 条社区离线规则跑高噪降误报对照 |
| Python 与 WorkerHost | uv 环境（`--locked --check` 通过）、固定入口、双向 JSONL、身份、工具转交（含 `symbols`/`semgrep`）、检查点（v1/v2）、流式思考、停止报告、跨平台任务进程树超时回收（Linux 独立进程组 / Windows Job Object）及 `pipeline_mode`/`max_calls`/`max_tokens` 透传；Docker 沙箱 Worker（`Dockerfile.worker` + `docker-compose.yml`）已具备只读快照、只读根文件系统、`noexec` 工作目录、`internal: true` + `gateway_mode_ipv4: isolated` 宿主机及外网双隔离、512 MiB 内存 / 1 CPU / 128 PIDs 与 `init: true` 进程回收 | **`S16` 隔离缺口已在 Docker 沙箱形态下完成全项硬断言 OS 级实测并关闭**（见 `V3-S10`）；宿主机直接运行非容器进程时仍按本地受信任开发模式边界使用 |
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
| **V3 精简版（8 周冲刺第 1–2 周）** | [V3 开发规格](specs/V3-可靠执行与并行复核.md)（`V3-S01`–`V3-S14`）：**已全部完成并归档发布核对**——固定 3 级 DAG、Outbox+Asynq、租约/`fencing_token`/`effect_id`、控制接口、Prometheus 执行指标、前端控制与时间线、Docker 沙箱（收口 `S16`）、三类故障注入各 3 轮（A 派发前崩溃、B 提交后确认前崩溃、C 租约过期脑裂冲突）、迁移 `032` 最小权限角色 `minisca_worker` 与受控内网网关 `model-gateway`（单次调用配置绑定）及双隔离容器真实模型（`glm-5.3`）跨文件并行 `verify` 均已实测通过 | 开发库待执行 `db migrate` 至 `032`；待人类签收 `V3-S14` 后转入 V4 / W4 |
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
| V3-S01 ScanFlow 表结构 | 迁移 `029` 在一次性 PostgreSQL 18.1 测试库通过：升级路径测试（迁移前的暂停与已完成运行保持原状，暂停运行映射为控制面暂停，每个运行代次只能有一个汇总项，删除会话时新表数据一并删除，重跑迁移无操作）；真实 `db migrate` 入口在空库应用 `001`–`029` 共 29 条，再次执行提示无待应用迁移；`make check` 第二次全绿，第一次两个包失败的原因已登记；模型请求 = 0 | [V3-S01](../data/doc-updates/20261125-v3-s01/RESULTS.md) |
| V3-S02 建图与固定阶段模板 | `internal/scanflow/` 在一次性 PostgreSQL 18.1 测试库通过：单调查、多调查、零候选与多候选四种情形的模板与载荷断言、交错用例（`2 → 4 → 1 → 1 → 0`，此前派发事件零条、此后一条）与两个事务并发完成（20 轮）；三处写入汇总项派发事件的代码各经一次故意改错被测试发现，源码已恢复并核对一致；`make check` 全绿；模型请求 = 0 | [V3-S02](../data/doc-updates/20261125-v3-s02/RESULTS.md) |
| V3-S03 领取、续租、生效与最终失败事务 | `internal/scanflow/` 在一次性 PostgreSQL 18.1 测试库通过：领取与租约、执行方失联、生效的幂等与身份校验、双复核用例（A 耗尽重试时 B 已领取未提交：A `failed`、B `cancelled`、汇总项 `skipped`、运行 `failed`，B 续租与提交被拒，重复处理后 `run.finished` 仍恰好一条），以及调查、计划最终失败与恢复到新代次后旧领取被拒；8 次故意改错都被测试发现，源码已恢复并核对一致；`make check` 全绿；模型请求 = 0 | [V3-S03](../data/doc-updates/20261125-v3-s03/RESULTS.md) |
| V3-S03 并发修正 | 修正前在一次性 PostgreSQL 18.1 测试库复现了两个问题：同一次结果同时提交时有一方被误报为租约失效，两个复核同时报告最终失败时数据库报死锁（SQLSTATE 40P01）。修正后三个让事务实际重叠的并发用例通过（重复 20 轮无失败），`scanflow` 包 13 个测试通过，6 次故意改错都被测试发现，`make check` 全绿；模型请求 = 0。该轮另登记了一个未处理的窗口（提交方已锁住工作项、尚未写入生效记录时发生最终失败，仍可能互相等待），已在下一步修正 | [V3-S03 并发修正](../data/doc-updates/20261125-v3-s03-concurrency/RESULTS.md) |
| V3-S03 加锁顺序收口 | `CommitEffect` 在锁工作项之前先对运行行加 `FOR KEY SHARE`，与最终失败的 `FOR UPDATE` 在运行行上分出先后。修正前用真实调用复现了“最终失败先取得运行行”时的死锁（SQLSTATE 40P01）；修正后两种先后的验收用例通过，五个并发用例各重复 20 轮无失败，`scanflow` 包 15 个测试通过，6 次故意改错都被测试发现，`make check` 全绿；模型请求 = 0 | [V3-S03 加锁顺序收口](../data/doc-updates/20261126-v3-s03-lock-order/RESULTS.md) |
| V3-S04 Outbox 派发与补偿 | 一次性 PostgreSQL 18.1 与 Redis 7.4 验证通过：事务提交后按序分批派发，每轮最多 100 条；消息只带三个编号；Redis 断开时未派发事件保留，恢复后补派。迁移 `030` 保证一次领取只有一条补偿事件；原始消息延迟写回、双补偿器并发各通过 20 轮。升级保留已有 Outbox 事件，`make check` 通过；模型请求 = 0 | [V3-S04](../data/doc-updates/20261126-v3-s04-followup/RESULTS.md) |
| V3-S05 消费与续租 | 两个测试内消费者连接真实 Redis 与 PostgreSQL，经 WorkerHost 启动真实 Python 并完成握手；验证并行领取、续租、资格失效后的取消、重复消息确认、无效消息归档。新增 `minisca worker retry` 用于重新投递已归档消息。生产阶段执行器和两个独立 Worker 进程未验收，模型请求 = 0 | [V3-S05](../data/doc-updates/20261126-v3-s05/RESULTS.md) |
| V3-S05 常驻 Worker 装配 | `minisca worker` 读取配置并接收退出信号；派发、补偿、消费与停机由同一运行入口管理。真实 Redis、PostgreSQL 与 Python 验证停机期间保存已完成的工作；达到停机期限时消息重新入队并取消 Python。领取返回真实快照摘要和工作项载荷；缺少阶段执行器时不连接队列。未运行两个独立进程，模型请求 = 0 | [V3-S05 常驻 Worker](../data/doc-updates/20261126-v3-worker-runtime/RESULTS.md) |
| V3-S06 固定阶段诊断 | 集成测试验证禁止读取的路径不进入复核载荷。两个独立 `minisca worker` 进程在真实 Redis、PostgreSQL 和 Python 上完成公开 `logdigest` 样例的四项源码读取复核：七个工作项成功、四条独立证据、一条终态事件、零次模型请求。 | [集成测试](../data/doc-updates/20261126-v3-s06/RESULTS.md) · [独立进程端到端](../data/doc-updates/20261126-real-e2e/RESULTS.md) |
| 现有单 Agent 真实模型端到端 | `review run --mode single` 审查同一公开样例；`glm-5.3` 完成三次请求，读取 `render.py` 与 `stats.py`，保存附行号的跨文件说明与唯一终态。账本记录输入 3,692、输出 6,511 Token。 | [真实模型端到端](../data/doc-updates/20261126-real-e2e/RESULTS.md) |
| V3 独立双进程真实模型复核 | 同一运行用两个 `minisca worker` 进程独立核对 CloudBuy 源码的四个指定区间；`glm-5.3` 完成四次 `verify`，观测到两条请求同时在途。四份结果对应各自的调用与证据，终态事件一条。输入 1,904、输出 5,462 Token。 | [V3 模型复核](../data/doc-updates/20261126-v3-model-review/RESULTS.md) |
| V3-S07 任务控制接口 | PostgreSQL 18.1、Gin 和真实 Python 验证暂停拒绝领取、恢复继承结果与代次递增、重复控制请求、恢复冲突事务撤销及取消唯一终态。账本中已结算和结果未知的请求恢复后都沿用原编号。未调用模型供应商。 | [V3-S07](../data/doc-updates/20261127-v3-controls/RESULTS.md) |
| V3-S08 执行指标 | PostgreSQL 18.1 与 Gin 验证 `GET /metrics` 的五组指标：待领取与执行中数量随状态变化，过期租约重新领取与冲突各计数一次，成功与失败分别记录耗时；所有业务标签为固定枚举。未调用模型供应商。 | [V3-S08](../data/doc-updates/20261128-v3-metrics/RESULTS.md) |
| V3-S09 前端任务控制与执行时间线 | `GET /api/scans/:id` 单语句快照返回当前代次 `work_items`；前端对齐 `running`/`paused`/`cancelled` 状态、接入 `POST /api/scans/:id/controls` 并升级 `ExecutionTimeline` 阶段分项与无报告态画布。`npm run typecheck && npm run build`、PostgreSQL 18.1 + Redis 7.4.7 `make check`（Go 11 包 / Python 31+12 / 前端 / 文档）、隔离控制闭环浏览器复验（暂停停动画 → 第 2 代恢复 → 取消 → 刷新零写请求）及真实模型 `glm-5.3` 端到端验收（`samples/dropnote` 双 Worker 并行复核 2 调用 5,887 tok + 浏览器续审 7 轮 6 结算 27,623 tok / 1 未知超时）全部通过，测试服务已全部关闭清理。 | [V3-S09](../data/doc-updates/20261128-v3-s09-frontend/RESULTS.md) |
| V3-S10 容器沙箱与 S16 隔离收口 | 新增 `.dockerignore` 与多阶段 `Dockerfile.worker`（Go 1.27.3 CGO + `python:3.12-slim` 构建期 `uv sync --locked` 预置 `/app/agent/.venv`、非 root `uid=1000`）；更新 `docker-compose.yml` 增加 `redis:7-alpine`、双隔离容器 `worker-1`/`worker-2`（`read_only: true`、`./data/tasks:/app/data/tasks:ro`、`tmpfs` `noexec` 限写 `agent-work`、`minisca_internal` `internal: true` + `com.docker.network.bridge.gateway_mode_ipv4: isolated`、`mem_limit=memswap_limit=512m`、`cpus=1.0`、`pids_limit=128`、`init: true`、`cap_drop: ALL`）；`WorkerHost` 新增按任务进程树超时回收（Linux `Setpgid` + `kill(-pgid, SIGKILL)` / Windows Win32 Job Object），诊断模式 `agent check` 将覆盖率写入可写工作目录保持快照只读。在独立隔离 Compose 栈完成全项硬断言 OS 级 `S16` 实测：只读越界写报 `Errno 30`、`agent-work` `noexec` 报 `Errno 13`、宿主机临时监听端口 `19876`（多入口）及公网 IP/DNS 全部阻断且内网 PG/Redis 连通、超 512 MiB 触发 `oom_kill=1`/`OOMKilled=true`/`ExitCode=137`、PIDs 超 128 报 `Errno 11`、持续运行 `worker-1` 内实测超时回收 Python 主进程与孙进程后 `STRAY_PYTHON=0`/`ZOMBIE=0` 且主进程存活、容器内 `agent check` 通过（`env.leaked=[]`、`go-tree-sitter@v0.25.0` 正常）、双隔离容器协作完成 `samples/dropnote` 7/7 工作项与唯一 `run.finished`（`payload->>'run_id'` 精确 `1` 条，模型调用 = 0）。测试栈与监听进程已彻底清理，学习页已确定性重建，`make check` 全绿。 | [V3-S10](../data/doc-updates/20261128-v3-s10-sandbox/RESULTS.md) |
| V3-S11 故障试验 A（派发前崩溃） | 新增独立子进程强杀集成测试 `internal/scanflow/fault_s11_test.go`（`TestFaultS11CrashBeforeDispatch`：读库后拦截在连接 Redis 前强杀，强杀前后确认 DB `ready` + `outbox(NULL)` 且真实 Redis 消息 = `0`，补派发恢复 `54ms`、整条 DAG 恢复 `15.47s`，有效报告 `1`、重复生效 `0`）；并在双隔离 Docker 容器（生产 `minisca-worker:local` + `docker-compose.yml`）上连续完成 3 轮真实 `docker kill --signal=SIGKILL`（`ExitCode=137`）故障注入：每轮强杀前确认 DB 已提交 `ready` 与未派发 `outbox` 且 Redis 队列消息 = `0`，重启补偿后双容器协作完成 `samples/dropnote` 7/7 工作项（`worker-1`/`worker-2` 均参与），3 轮 Outbox 补派发恢复 `1543/1553/1706ms`（P50 `1553ms`）、端到端完成 `15450/15710/15789ms`（P50 `15710ms`），每轮有效报告 = `1`、全部 `run.finished` 精确 `1` 条且为 `completed`、重复生效结果 = `0`、`conflicts/reclaims = 0`、模型调用 = `0`。测试栈已清理，`make check` 全绿。 | [V3-S11](../data/doc-updates/20261129-v3-s11-fault-a/RESULTS.md) |
| V3-S12 故障试验 B（提交后确认前崩溃） | 新增独立子进程强杀集成测试 `internal/scanflow/fault_s12_test.go`（`TestFaultS12CrashAfterCommitBeforeAck`：在测试 Handler 调用生产 `Worker.ProcessTask` 提交完 `finalize` 后、返回给 Asynq 发送 ACK 前通知父进程阻塞并被强杀，核对同一 `task_id` 留存 Redis `active` 后由 `recoverer` 移入 `retry`（`retried>=1`, `lease expired`）并重投给 Worker B，`Claim` 返回 `ErrNotClaimable` 正常确认，`worker_b_exec = 0`，报告与 `run.finished` 各 1 份，耗时 `2.905s`）；并在双隔离 Docker 容器（生产 `minisca-worker:local`）通过 `asynq.Inspector` + 标准 JSON 解码完成零篡改 Redis 自然重投实测：`worker-1` 执行 `I1/V-C1` 期间断开其 Redis 隔离网使 `CommitEffect` 落库后 ACK 无法到达，`Inspector` 核对 `active` 任务 `fb0ac144-...` 的 `Payload.work_id` 与最初选中的 `I1/V-C1` 一致，`SIGKILL`（`ExitCode=137`）后启动 `worker-2`，`7.236s` 完成全运行 7/7、`61.585s` 经 `GetTaskInfo` 观测到同一任务进入 `retry`（`retried=1`, `last_err="asynq: task lease expired"`）、`93.276s` 检测到目标任务已离开队列且队列归零，目标工作项维持 `succeeded|worker-1|1|1` 且 `worker-2` 未再次执行，有效报告 = `1`、全部 `run.finished` = `1 (completed)`、重复生效 = `0`、`conflicts/reclaims = 0`、模型调用 = `0`。测试栈已清理，`make check` 全绿。 | [V3-S12](../data/doc-updates/20261129-v3-s12-fault-b/RESULTS.md) |
| V3-S13 故障试验 C（租约过期脑裂冲突） | 新增脑裂事务与模型准入集成测试 `internal/scanflow/fault_s13_test.go` 与 `internal/app/fault_s13_model_test.go`（零模拟供应商响应）：验证旧 `fencing_token=1` 在新主执行中续租/提交返回 `ErrStaleLeaseToken`、在新主已提交后提交不同结果返回 `ErrEffectConflict`（`reclaims=1, conflicts=1`）、直接调用生产 `sourceReviewGateway.authorize` 确认新主获得唯一 `authorized` 记录而旧主在授权前后均返回 `ErrStaleLeaseToken` 且不新增记录；并在双隔离 Docker 容器（生产 `minisca-worker:local`）完成零篡改 DB 自然 30 秒租约过期实测：`docker pause` 冻结执行 `I1/V-C1` 的 `worker-1`（`running|worker-1|1|1`）后，`31.803s` 观测到 `Reconciler` 写 1 条补偿事件、`32.730s` 观测到 `worker-2` 以 `fencing_token=2` 提交成功（`reclaims=1`）、`36.712s` 全运行 7/7 `completed`；`docker unpause` 唤醒 `worker-1` 后未发现进程残留或僵尸进程，`work_items`/`work_effects`/`review_runs` 摘要唤醒前后未变、全部 `run.finished` = `1 (completed)`、模型调用 = `0`。测试栈已清理，`make check` 全绿。 | [V3-S13](../data/doc-updates/20261129-v3-s13-fault-c/RESULTS.md) |
| V3-S14 双容器真实模型并行复核与发布核对 | 新增迁移 `032_worker_role_grants.sql` 与 `deploy/postgres/init-worker-role.sh` 物理禁止 `minisca_worker` 读取 `model_profiles` 表（`42501 permission denied`），并在 `docker-compose.yml` 与初始化脚本强制独立 `WORKER_DB_PASSWORD`（缺失或与 `POSTGRES_PASSWORD` 相同均拒绝启动）；新增受控内网模型网关 `internal/modelproxy`（`GET /v1/active-model` 仅返回非敏感 `(model, profile_id, config_version, timeout_seconds)`，`POST /v1/chat/completions` 同时校验 `X-Minisca-Profile-Id` 与 `X-Minisca-Config-Version`，同编号更新内容后返回 `409 Conflict` 停止转发，30s TLS 握手超时）与 `minisca model-gateway` 入口；隔离 Worker 显式区分 `MINISCA_LLM_MODE=disabled`（默认拒绝模型复核）与 `gateway`（`docker-compose.llm.yml`），双网卡统一使用 `gw_priority` 并在容器内 `/proc/net/route` 实测核对。在最新同一发布构建上复验：Mode 0 缺失/相同 `WORKER_DB_PASSWORD` 均拒绝启动；Mode A 在数据库已有生效 `model_profiles` 时 `minisca_worker` 读表被拒、无模型诊断 `7/7` 通过、模型复核直接拒绝（`status=failed`, `calls=0`）；Mode B 在 `samples/logdigest` 4 区间跑通双 Worker 真实 `glm-5.3` 并行复核（`64.4s`，`max_inflight=2`，`w1:2/w2:2`，`4/4 completed` 全部绑定生效 `model_name=glm-5.3` 与 `model_profile_id=01a227e8-c981-78cb-9831-9c7e96c4a86c`，`8,502` tok，重复生效 `0`，唯一 `run.finished`），同时保留上一版耗时对照记录。补齐 S11/S12/S13 各 3 轮自然容器恢复样本与 P50/P95，归档 `web-build.log` 与 `uv-lock-check.log`；`make check` 全绿，测试容器归零。 | [V3-S14 实测](../data/doc-updates/20261129-v3-s14-release/RESULTS.md) · [V3 发布核对](../data/doc-updates/20261129-v3-s14-release/V3-RELEASE-CHECK.md) |

## 4. 后续版本与记录要求

- 版本交付和验收安排统一见[完整开发计划](outputs/CodeScan-Distributed-完整开发计划.md)第 10 节。
- V2 起及第 4 周扩充样本的规则、单 Agent、独立复核对照须固定模型、工具及总费用或 Token 上限，保留误报、遗漏、未决、用量、人工时间和原始报告。
- 每项状态关联版本、输入、命令、原始输出、退出状态及对应记录；失败、未知和未执行保持可查。后续源码变化需要对应复验。

产品要求见 [prd.md](../prd.md)，技术及操作字段见 [arch.md](../arch.md)，V1 规格见 [V1 规格](specs/V1-单Agent源码审查.md)，V2 规格见 [V2 规格](specs/V2-独立复核与静态工具.md)，V3 规格见 [V3 规格](specs/V3-可靠执行与并行复核.md)，W4 规格见 [W4 规格](specs/W4-业务安全与真假验证.md)，界面行为见 [DESIGN.md](../DESIGN.md)，开发操作遵守 [AGENTS.md](../AGENTS.md)。
