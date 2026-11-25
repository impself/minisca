# MiniSCA 学习笔记库（原理、背景与面试复盘）

本目录记录 MiniSCA 的技术背景、架构取舍、源码原理与面试问答。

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

---

## 笔记编写约定

1. 文件名、常量、SQL 约束和测试数据以当前源码及验收记录为准；开发安排见[完整开发计划](../outputs/CodeScan-Distributed-完整开发计划.md)和 [V3 开发规格](../specs/V3-可靠执行与并行复核.md)。
2. 每篇说明背景与设计取舍、源码位置、运行机制及可据此回答的面试问题。
