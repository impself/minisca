# MiniSCA 学习笔记库（原理、背景与面试复盘）

本目录用于沉淀开发过程中涉及的**技术背景、架构取舍、底层原理、踩坑记录与面试问答**。开发期按版本随开发同步补充，供项目封版后（8 周求职冲刺计划第 6–8 周）集中精读、白板复述与双线面试冲刺。

> **配套交互式源码导览**：同目录下的 [index.html](index.html)（由 [build.py](build.py) 生成）提供左侧真实源码 + 右侧流程图节点的交互对照视图，建议结合本目录 `notes/` 中的文字原理笔记一起学习。

---

## 学习路线与文档索引

| 笔记 | 对应阶段 | 适用求职方向 | 核心知识点 | 对应源码文件 |
| --- | --- | --- | --- | --- |
| [01 · 架构分工与 Go-Python 跨进程通信](notes/01-架构分工与Go-Python跨进程通信.md) | V1 | **Go 后端 / Agent 双线** | 控制面与智能体平面解耦、双向 JSONL 并发关联、环境白名单沙箱、PostgreSQL 驱动与 SSE 断线续传 | `internal/workerhost/workerhost.go`、`internal/app/agent.go`、`agent/src/minisca_agent/protocol.py`、`internal/httpapi/events.go` |
| [02 · PostgreSQL 事务幂等与 ModelGate 计费账本](notes/02-PostgreSQL事务幂等与ModelGate计费账本.md) | V1–V2.5 | **Go 后端** | PostgreSQL 单一事实源、HTTP `Idempotency-Key` 内容冲突校验、部分唯一索引、三步模型准入（预留/发送/结算与 `unknown` 对账）、用法查询并发连接坑 | `internal/store/runs.go`、`internal/store/reviews.go`、`internal/modelgate/modelgate.go`、`internal/store/usage.go` |
| [03 · Agent 调查循环、上下文裁剪与物理盲复核](notes/03-Agent调查循环上下文裁剪与物理盲复核.md) | V1–V2 | **Agent / AI 工程** | 自研循环 vs 编排框架、AutoChecker 初判修订、Token 窗口分级裁剪与区间合并、ScenSCT 物理盲复核防确认偏误、Go/Python 双端强制证据回读 | `agent/src/minisca_agent/base_agent.py`、`context_selector.py`、`roles.py`、`internal/app/agent.go` |
| [04 · 静态分析工具与独立离线评测体系](notes/04-静态分析工具与独立离线评测体系.md) | V2–V2.5 | **Agent / 后端安全** | SAST + AST + LLM 混合范式、CGO 接入 Tree-sitter 生命周期、Semgrep 受控离线扫测与 11 条基线规则定位、防泄漏独立评测 `eval/` 与三组对比口径 | `internal/tools/symbols.go`、`internal/tools/semgrep.go`、`rules/semgrep/*.yaml`、`eval/src/minisca_eval/scorer.py` |
| [05 · V2.5 超预算暂停与检查点断点恢复](notes/05-V2.5超预算暂停与检查点断点恢复.md) | V2.5 | **Go 后端 / Agent 双线** | 无阻塞进程释放、`paused` 独立状态与防误杀恢复、`worker`/`verifier` 阶段断点、覆盖率恢复与 `request_id` / `round` 边界处理 | `internal/store/migrations/025_run_pause_budget.sql`、`internal/store/runs.go`、`internal/app/tasks.go`、`agent/src/minisca_agent/pipeline.py` |
| [06 · V3–V4 开发随记大纲](notes/06-V3-V4开发随记大纲.md) | V3–V4（待补充） | **Go 后端 / 分布式系统** | 固定 3 级 DAG、Outbox + Asynq、租约与 `fencing_token`、`effect_id` 幂等、Docker 沙箱、Redis Lua 滑窗限流、Prometheus、高噪开源仓评测 | 随第 1–4 周开发逐步填入 |

---

## 笔记编写约定（开发期间同步维护）

1. **只记真实实现与实测坑**：涉及文件名、常量、SQL 约束或测试数据时必须与仓库真实代码对齐，不写未实现或假设的细节。
2. **每篇包含四块结构**：① 背景与为什么这么选（Trade-off）；② 核心源码锚点；③ 运行机制与关键坑点；④ 面试官高频追问与闭卷答法。
3. **V3–V4 边做边记**：每完成一个阶段（如 `V3-S01`–`V3-S03` 完成 `Claim`/`Renew`/`CommitEffect`），立即把对应设计细节与实测故障现象补充进 `06-V3-V4开发随记大纲.md`（或拆分为 `06` / `07` 独立专题），不在最后集中补回忆。
