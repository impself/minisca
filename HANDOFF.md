# MiniSCA 开发交接

更新日期：2026-11-17。当前实现与验收状态统一见 [docs/PROGRESS.md](docs/PROGRESS.md)；本文维护接手入口、代码职责和执行约束。

## 1. 接手依据

1. 阅读当前 [AGENTS.md](AGENTS.md)，检查 Git 工作状态及本次目标文件，保留用户已有修改。
2. 阅读 [prd.md](prd.md)、[arch.md](arch.md)及[完整开发计划](docs/outputs/CodeScan-Distributed-完整开发计划.md)，确认功能、接口与版本安排。
3. 当前 V1 按 [开发规格](docs/specs/V1-单Agent源码审查.md)的 S01–S36、E01–E06 与能力编号实施，任务状态由实际运行材料证明。
4. 每次只执行用户指派的范围；提交、推送及启动前后端服务遵守当前开发约定。文档维护与软件实施分别交付。

## 2. 项目能力与交付安排

- Agent 源码审查：Python 选择问题和工具，取得真实源码反馈，核对调用及保护，输出候选、排除或未决；V2 增加独立复核与相同预算对照。
- 后端可靠执行：Go 管理任务、进程、模型及正式状态；V3 交付两个 Worker、Outbox、领取有效期、工作幂等和检查点恢复；V4 交付共享费用与发送授权。
- 系统可观测性：V1 保留操作元数据；V3 增加 Prometheus 执行指标；V4 交付运行详情、整体统计及五类故障诊断。

12 周版包括 V1–V4 和集中质量、压力及故障评测；完整业务审查、CodeQL、增量复审、跨机器多租户与扩展评测在 V5–V9 交付。所有周次与工时假设由完整开发计划维护。

## 3. 代码地图

| 位置 | 当前职责 |
| --- | --- |
| `cmd/minisca/` | help、serve、agent check、review run／show、llm、db 和 task 的参数与输出 |
| `internal/app/` | 导入、快照、源码工具、WorkerHost 执行、统一模型与报告处理、实例锁 |
| `internal/httpapi/` | 上传、历史、报告、SSE、来源检查与生产静态页面 |
| `internal/store/` | 任务、报告、事件、证据、模型账本及检查点；结构通过新编号迁移演进 |
| `internal/tools/` | Scope、目录、检索、分段读取、引用和覆盖 |
| `internal/modelgate/` | 准入、请求幂等关联、拒绝、完成与未知状态 |
| `internal/workerhost/` | 固定 Python 入口、双向 JSONL、握手、请求关联、身份、期限和退出 |
| `internal/llm/` | Go 供应商客户端、回复、用量与请求错误 |
| `agent/src/minisca_agent/` | protocol、ToolDispatcher、LLMClient、BaseAgent 与 ScanPipeline |
| `web/` | Composer、ChatWorkspace、ReportSwitcher（清单／图谱）、Graph 组件族、HistorySidebar、SettingsPanel、SSE 与主题 |
| `samples/` | 获准开发与功能验收的公开源码样例 |

当前模型动作通过 JSON 的 actions／report 传递。Go 与 Python 使用项目已有标准 JSON 库，普通日志和协议分开。后续运行详情关联编号、计时与指标字段按 arch.md 第 11 节实施。

## 4. 环境与检查入口

- Go 工具链与依赖使用 `go.mod`、`go.sum`；PostgreSQL 使用项目配置与编号迁移，配置文件和密钥保持本地。
- 数据库集成测试使用 `MINISCA_TEST_PG_DSN` 指向专用测试库；未设置时相关测试会跳过，测试成功输出需要检查实际执行范围。
- `make check` 检查自有 Go 格式、静态检查和测试，编译检查 Python，检查前端类型及计划文件。前端构建为 `web/` 中的 `npm run build`，Python 依赖通过 `uv sync --project agent --locked` 准备。
- WorkerHost 使用固定解释器，Windows 为 `agent/.venv/Scripts/python.exe`，可信包入口为 `minisca_agent`。任务期间不安装依赖，环境变量按允许清单传递，中文协议使用 UTF-8。
- JSONL 的 `request_id` 与字段名称保持协议定义；主动请求携带已绑定的执行、会话、运行和快照身份。请求登记先于发送，消息大小和期限使用实际协议限制。
- 导入与源码读取保持快照摘要、原始字节和行号语义；读取后关闭目录与文件句柄。范围、分页、截断和引用通过正式工具实现核对。
- HTTP、CLI 与 Python 的运行 deadline 和请求等待共同检查，模型等待覆盖供应商配置，结束操作保存对应结果。已发送和未知请求继续记账。
- `review run --task <任务编号>`（可带 `--prompt`）经 WorkerHost 执行；`review show <运行编号>` 读取持久结果。查询不调用模型。
- 启动服务由用户手动执行；本次文档维护不启动服务或数据库，不执行导入源码与参考仓库的脚本。

## 5. 当前任务与材料

真实模型三组运行（Python／Go／Java × 页面／CLI）已齐备并登记；S16 身份实测、S31 API 层验证与 S34 关联矩阵见 `data/doc-updates/20261117-v1-final/`。剩余：S35 人工计分（独立身份）、浏览器级页面验收与 S36 发布核对。

执行注意：CLI 与常驻 serve 共用实例锁且 serve 不释放锁——需要 CLI 执行时先停 serve，完成后再启动。页面会话内补充重点走 `POST /api/scans/{id}/runs`：同重点重复提交复用原运行（含运行中），新重点关联父运行。

本轮 V1 的真实供应商请求不设次数上限，包含历史调用、连接检查、摘要、格式修订及重试在内的全部调用进入 model_calls 账本，统计 token 与费用，不做强制限制；质量对照、重复性能及后续版本实验另行确认源码范围和预算。

人工标签和答案由独立身份管理，在线 Agent 不读取；CloudBuy 用于独立评测。开发使用 samples 下的源码及允许的运行记录，文件访问遵守开发约定的目录限制。

文件副本、原始 SHA256、差异、命令、输出和验证结果保存于 Git 忽略的 `data/doc-updates/`。当前文档维护材料位于 `data/doc-updates/20261116-project-plan/`，已有程序运行材料由进度记录提供入口。实际模型成绩、联调结果和文档检查分别登记。
