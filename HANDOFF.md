# MiniSCA 开发交接

更新日期：2026-11-23。当前实现与验收状态统一见 [docs/PROGRESS.md](docs/PROGRESS.md)；本文维护接手入口、代码职责和执行约束。

## 1. 接手依据

1. 阅读当前 [AGENTS.md](AGENTS.md)，检查 Git 工作状态及本次目标文件，保留用户已有修改。
2. 阅读 [prd.md](prd.md)、[arch.md](arch.md)及[完整开发计划](docs/outputs/CodeScan-Distributed-完整开发计划.md)，确认功能、接口与当前 8 周求职冲刺排期。
3. 当前 V1 按 [V1 开发规格](docs/specs/V1-单Agent源码审查.md)（`S01`–`S36`、`E01`–`E06`）基线实施，V2 按 [V2 开发规格](docs/specs/V2-独立复核与静态工具.md)（`V2-S01`–`V2-S24`）基线实施，V3 按收敛后的 [V3 开发规格](docs/specs/V3-可靠执行与并行复核.md)（`V3-S01`–`V3-S14`）实施，任务状态由实际运行材料证明。
4. 每次只执行用户指派的范围；提交、推送及启动前后端服务遵守当前开发约定。文档维护与软件实施分别交付。

## 2. 项目能力与交付安排

- Agent 源码审查：Python 选择问题和工具，取得真实源码反馈，核对调用及保护，输出候选、排除或未决；V2 增加独立复核与相同预算对照；V2.5 增加检查点阶段恢复与 Semgrep 规则面板。
- 后端可靠执行：Go 管理任务、进程、模型及正式状态；精简版 V3（W1–2）交付固定 3 级 DAG 并行复核、Outbox、Asynq、双隔离 Docker Worker（关闭 `S16`）、租约/`fencing_token` 与 `effect_id` 幂等；精简版 V4（W3）交付 Redis Lua 滑窗限流与耗时分解。
- 系统可观测性：V1/V2 保留操作元数据及集中用量统计；V3 增加基础 Prometheus 执行指标；V4 交付阶段/工具/模型耗时分解及 5 类故障诊断。

8 周求职冲刺版聚焦 5 周收敛交付（V1–V4＋中型开源仓高噪评测与 Git 导入）＋ 第 6–8 周功能冻结与原理面试演练；完整 V5 业务审查、CodeQL（V6）、增量复审（V7）、跨机多租户调度（V8）与扩展评测（V9）留作求职后扩展。所有周次与工时假设由完整开发计划维护。

## 3. 代码地图

| 位置 | 当前职责 |
| --- | --- |
| `cmd/minisca/` | help、serve、agent check、review run／show（含 `--mode`、`--max-calls`、`--max-tokens`、`--max-rounds`）、llm、db 和 task（含 `--symbols`、`--semgrep`）的参数与输出 |
| `internal/app/` | 导入、快照、源码与分析工具分发、WorkerHost 执行、统一模型与报告处理（含 `verifier_refs` 与 `verification_review`）、Markdown 导出与实例锁 |
| `internal/httpapi/` | 上传、历史（含会话置顶/筛选）、漏洞台账 `/api/findings`、用量统计 `/api/usage`、暂停恢复与终止、SSE、工具注册表（实时 Semgrep 探测）与生产静态页面 |
| `internal/store/` | 任务、报告、事件、证据、模型账本（含预留与归因 `023`/`024`）及检查点（支持 `paused` 迁移 `025`）；结构通过新编号迁移演进 |
| `internal/tools/` | Scope、目录、检索、分段读取、引用、覆盖、Tree-sitter 结构导航（`symbols.go`）与 Semgrep 受控分析及规则清单探测（`semgrep.go` `InspectSemgrep`） |
| `internal/modelgate/` | 准入（含 `investigate`/`summarize`/`format`/`plan`/`verify`）、请求幂等关联、运行级预算守卫（`ErrBudgetExhausted`）、拒绝、完成与未知状态 |
| `internal/workerhost/` | 固定 Python 入口、双向 JSONL、握手、请求关联、身份、执行模式/上下文预算/恢复检查点参数、期限和退出 |
| `internal/llm/` | Go 供应商客户端、回复、用量与请求错误 |
| `agent/src/minisca_agent/` | protocol、ToolDispatcher（含 `symbols`/`semgrep`）、LLMClient、context_selector、roles（`Planner → Worker → Verifier` 盲复核与断点续查）、BaseAgent 与 ScanPipeline；测试含 `test_resume.py` |
| `eval/` | 独立 Python 评测项目（`minisca_eval`）：公开 `fetch` 拉取与仓外标签隔离 `score` 离线三组对照计分 |
| `rules/semgrep/` | 固定版本（`minisca-semgrep-v2.0`）Go/Python/TS/Java 本地规则集与 `# ruleid:`/`# ok:` 正反例测试（支持递归子目录加载） |
| `web/` | Composer（含单次预算控制）、ChatWorkspace（含引擎状态条、`PauseBudgetBanner`、轮次角色徽标）、FindingsView、ModelManager/Usage、ToolsPanel（含 Semgrep 规则清单）、HistorySidebar、SettingsPanel、SSE 与主题 |
| `samples/` | 获准开发与功能验收的公开源码样例 |

当前模型动作通过 JSON 的 actions／report 传递。Go 与 Python 使用项目已有标准 JSON 库，普通日志和协议分开。后续运行详情关联编号、计时与指标字段按 arch.md 第 11 节实施。

## 4. 环境与检查入口

- Go 工具链与依赖使用 `go.mod`、`go.sum`；PostgreSQL 使用项目配置与编号迁移，配置文件和密钥保持本地。
- Windows CGO 与 Tree-sitter：`go build`/`go test` 依赖 `CGO_ENABLED=1` 与 MinGW-w64 `gcc`（当前开发机 `15.2.0`）；`go.mod` 必须显式锁定 `github.com/tree-sitter/go-tree-sitter v0.25.0` 及四门语言包根模块版本，避免裸跑 `go mod tidy` 误拉入旧版 `bindings/go` 子模块。
- Semgrep 运行约束：`D:\conda\Scripts\semgrep.exe` (`1.171.0`) 原生运行（可选 WSL2 后备）；调用固定 `--metrics=off --no-git-ignore --json --config <rules_dir>` 并设置 `SEMGREP_SEND_METRICS=off`、`PYTHONUTF8=1`、`PYTHONIOENCODING=utf-8` 及独立 `SEMGREP_SETTINGS_FILE` 避免设置文件锁冲突。规则测试执行 `semgrep scan --metrics=off --test rules/semgrep`（Windows 下须设 `PYTHONUTF8=1`）。
- 数据库集成测试使用 `MINISCA_TEST_PG_DSN` 指向专用测试库；未设置时相关测试会跳过，测试成功输出需要检查实际执行范围。
- `make check` 检查自有 Go 格式、静态检查和测试、编译并单测在线 Agent（`agent-check`）与独立评测（`eval-check`）、检查前端类型及计划文件。前端构建为 `web/` 中的 `npm run build`；Python 依赖分别通过 `uv sync --project agent --locked` 与 `uv sync --project eval --locked` 准备。
- WorkerHost 使用固定解释器，Windows 为 `agent/.venv/Scripts/python.exe`，可信包入口为 `minisca_agent`。任务期间不安装依赖，环境变量按允许清单传递，中文协议使用 UTF-8。
- JSONL 的 `request_id` 与字段名称保持协议定义；主动请求携带已绑定的执行、会话、运行和快照身份。请求登记先于发送，消息大小和期限使用实际协议限制。
- 导入与源码读取保持快照摘要、原始字节和行号语义；读取后关闭目录与文件句柄。范围、分页、截断和引用通过正式工具实现核对。
- HTTP、CLI 与 Python 的运行 deadline 和请求等待共同检查，模型等待覆盖供应商配置，结束操作保存对应结果。已发送和未知请求继续记账。
- `review run --task <任务编号>`（可带 `--prompt`、`--mode verify|single`、`--max-calls`、`--max-tokens`、`--max-rounds`）经 WorkerHost 执行；`review show <运行编号>` 读取持久结果；`task show <任务编号> --semgrep --json` 可直接导出规则扫描 JSON。查询与计分不调用模型。
- 启动服务由用户手动执行；不执行导入源码与参考仓库的脚本。

## 5. 当前任务与材料

- **V1 收尾状态：** 三语言真实模型报告（`data/doc-updates/20261117-v1-final/`）、浏览器端到端验收（`BROWSER-ACCEPTANCE.md`）、S35 独立初评及 S36 发布核对（`data/doc-updates/20261121-v1-s36-release/`）均已留档；开发库迁移（`021`/`022`）已确认最新，待人类最终签认 S35。
- **V2 当前进度：**
  - 第 1–3 组（`V2-S01`–`V2-S17`，模型请求=0）已完成并归档于 `data/doc-updates/V2/`（`S01`、`S01-S07`、`S08-S14`、`S15-S17`）。
  - 第 4 组 `V2-S20`（四语言 `rules` 基线，[S20 RESULTS.md](data/doc-updates/V2/S20-20261121/RESULTS.md)）、`V2-S18`/`S21`/`S22`（`glm-5.3-flash` 同预算四语言对照 8/8 `model_concluded` + 失败留档 `01a1fe42`，[S18-S22 RESULTS.md](data/doc-updates/V2/S18-S22-20261121/RESULTS.md)）、`V2-S19` 浏览器级页面验收（[BROWSER-ACCEPTANCE.md](data/doc-updates/V2/S19-20261121/BROWSER-ACCEPTANCE.md)）、`V2-S23` 独立离线计分（[COMPARISON.md](data/doc-updates/V2/S23-20261121/COMPARISON.md)）与 `V2-S24` 自动构建及全仓检查（[V2-RELEASE-CHECK.md](data/doc-updates/V2/S24-20261121/V2-RELEASE-CHECK.md)）均已完成。
  - **V2.5 增强与 V3 启动门禁：** 已完成迁移 `023`–`025`、`/api/findings`、`/api/usage`、超预算暂停与检查点恢复、Semgrep 引擎及规则目录实时展示（单测与 `make check` 全绿）；当前需先执行 `.\main.exe db migrate` 完成 V2.5 实库页面联调，并补齐 **`V2-S23` 人工评审用时（`human_seconds`）** 与 **V1 `S35` 人类确认登记**，随后按 [V3 开发规格](docs/specs/V3-可靠执行与并行复核.md) 推进精简版 V3。

执行注意：CLI 与常驻 serve 共用实例锁且 serve 不释放锁——需要 CLI 执行时先停 serve，完成后再启动。页面会话内补充重点走 `POST /api/scans/{id}/runs`：同重点重复提交复用原运行（含运行中），新重点关联父运行。

真实供应商请求均进入 `model_calls` 账本统计 token 与费用；V2 第 4 组三组对照实验严格共享同一源码快照、同一工具集、同一模型与同一运行预算上限（`--max-calls` / `--max-tokens`）。

人工标签和答案由独立身份管理，在线 Agent 无权读取；CloudBuy 用于独立评测。开发使用 `samples/` 下的源码及允许的运行记录，文件访问遵守开发约定的目录限制（严禁读取 `data/samples-notes/`）。

文件副本、原始 SHA256、差异、命令、输出和验证结果保存于 Git 忽略的 `data/doc-updates/`。实际模型成绩、联调结果和文档检查分别登记。
