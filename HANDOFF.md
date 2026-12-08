# MiniSCA 开发交接

当前实现、验收材料和待办见[进度记录](docs/PROGRESS.md)。

## 1. 接手依据

1. 阅读当前 [AGENTS.md](AGENTS.md)，检查 Git 工作状态及本次目标文件，保留用户已有修改。
2. 阅读 [prd.md](prd.md)、[arch.md](arch.md)及[完整开发计划](docs/outputs/CodeScan-Distributed-完整开发计划.md)，确认当前交付范围。
3. W4 业务规则审查、W5（攻击面核对、V3 并行 DAG 与技能沉淀，迁移 `038`/`039`）、W6（高噪 Semgrep v3.0 降误报对照与 CloudBuy 盲测、受控 Git 导入与快照级增量复审、移除人为预算与轮次上限、`stage_timings`、全量 PG/Redis 与容器收口，迁移 `040`）与 W7（Web 主审查流通过 `serve --scanflow` 全面接入 V3 ScanFlow 四阶段并行 Worker 队列及 4 Worker 真实 `glm-5.3` 全量/Git 增量与 Chrome 验收，零新迁移）均已完成；接口与验收项见 [W7 开发规格](docs/specs/W7-Web主审查流接入ScanFlow并行队列.md)、[W6 开发规格](docs/specs/W6-高噪降误报与工程深化收口.md)、[W5 开发规格](docs/specs/W5-攻击面可视化与技能沉淀.md) 与 [W4 开发规格](docs/specs/W4-业务安全与真假验证.md)。已交付能力的背景见 [V1](docs/specs/V1-单Agent源码审查.md)、[V2](docs/specs/V2-独立复核与静态工具.md)、[V3](docs/specs/V3-可靠执行与并行复核.md)。
4. 每次只执行用户指派的范围；提交、推送及启动前后端服务遵守当前开发约定。文档维护与软件实施分别交付。

## 2. 代码地图

| 位置 | 当前职责 |
| --- | --- |
| `cmd/minisca/` | help、serve（默认零 Redis 内嵌 PG Worker 池 `--workers 2`，`--external-worker` / `MINISCA_EXECUTION_MODE=scanflow-redis` 切回 Redis/Asynq）、agent check、review run／show（默认 `scanflow` 并发安全不与 `serve` 互斥，支持 `--detach` / `--workers` / `--mode`）、llm、db、worker 与 task（含 `--git-url`/`--ref`/`--base-task`/`--symbols`/`--semgrep`/`--rules-dir`/`--attack-surface`）的参数与输出；一命令一文件，连库经 `connectService`，全局帮助与各命令 `-h` 由命令登记表从同一参数集构造函数生成 |
| `internal/app/` | 导入（ZIP / 受控 Git `git_import.go` / 快照级增量差异 `incremental.go`）、快照与共享只读缓存挂载、源码与分析工具分发、WorkerHost 执行、按职责拆分的 ScanFlow 引擎（`scanflow_full_review.go` / `scanflow_stages.go` / `scanflow_verify.go` / `scanflow_arbitrate.go` / `scanflow_finalize.go`：含批量盲复核、有界并发仲裁与 `stage_synthesize` 归约）、统一模型与报告处理（含 `report_evidence.go`、`report_attack_surface.go`、`report_markdown.go`、`report_sarif.go`）、`skill_curation.go` / `skill_templates.go` / `snapshot_tags.go` 与分离式实例锁（`instance.go`） |
| `internal/httpapi/` | 上传、受控 Git 导入 `POST /api/scans/git`、增量复审、历史、漏洞台账 `/api/findings`、用量统计 `/api/usage`、暂停恢复与终止、单次运行 `stage_timings`、工作项只读详情 `/api/scans/:id/runs/:run_id/work-items/:work_id`、报告导出（`report.json` / `report.md` / `report.sarif`）、技能草稿 `/findings/:index/skill-draft`、快照技能推荐 `/recommended-skills`、SSE（`event_hub` 实时 NOTIFY 推送）、工具注册表（实时 Semgrep v4.0 探测）与生产静态页面；路由注册按资源分组放在各自资源文件（扫描、运行、技能、对话、项目、模型配置、台账、工具、指标），SSE 统一经 `streamSSE`（`sseFeed`） |
| `internal/store/` | 任务（迁移 `040`）、报告、事件与 `event_hub.go`（PG `LISTEN/NOTIFY` 单连接扇出，退出 `UNLISTEN` 防池污染）、证据、模型调用归属（迁移 `041` 增加 `cached_tokens` 结算列）、检查点、工作项计时/依赖边与只读联查（`scanflow_inspection.go`，支持 `batch_verdicts` 与前缀证据归属）、技能包；`FinishRunReportTx` 同事务保存终态并广播 `pg_notify` |
| `internal/tools/` | Scope、目录、检索、分段读取、引用、覆盖、进程级有界共享只读缓存（`shared_cache.go`：`singleflight` + `DoContext` 覆盖文件行、Tree-sitter 倒排索引、攻击面与 Semgrep）、Tree-sitter 结构导航（`symbols.go`）、四语言只读攻击面识别（`attack_surface*.go`）与 Semgrep 受控分析及规则清单探测（`semgrep.go`、`semgrep_exec.go`、`semgrep_rules.go`） |
| `internal/workspace/` | ZIP 快照导入、清单生成与受控 HTTP/HTTPS Git 导入（`git.go`，SSRF/ref 校验、无 `.git/` 导出） |
| `internal/skillpkg/` | 标准 Agent Skill 包（`SKILL.md` frontmatter 含 `tags` + 附属文件）解析、校验与 ZIP 导出 |
| `internal/modelgate/` | 准入（含 `investigate`/`summarize`/`format`/`plan`/`verify`/`arbitrate`）、请求幂等关联、拒绝、完成与未知状态（不设人为调用/Token 上限） |
| `internal/scanflow/` | V3 阶段建图（含 `ExpandInvestigateWithSubtasks` 动态子任务与批量复核）与双执行池：纯 PG 内嵌本地并发池（`local_pool.go`：`FOR UPDATE SKIP LOCKED` + `LISTEN/NOTIFY` 独立连接瞬时唤醒 + 过期耗尽僵尸 Run 回收）与多机 Redis/Asynq 派发器/补偿器；领取以 `fencing_token` 识别，加锁顺序先运行行后工作项 |
| `internal/workerhost/` | 固定 Python 入口、双向 JSONL（4 MiB 上限）、握手、请求关联、身份、执行模式/恢复检查点参数、期限和跨平台进程树回收 |
| `internal/llm/` | Go 供应商客户端、回复、用量（含 `CachedTokens` 兼容 OpenAI/GLM/DeepSeek）与 HTTP 429 退避 |
| `agent/src/minisca_agent/` | protocol、ToolDispatcher、LLMClient（`messages` 非空时消除双倍 `materials` 载荷）、`harness.py`（Prompt Cache 稳定工具前缀与并行只读工具）、`context_selector.py`、`profiler.py`（业务画像）、`roles.py`（`Planner → Worker → FileBatchVerifier → Arbiter`）、`synthesizer.py`（归约与组合攻击链）、`eval_expr.py`、`cwe_playbooks.py`、`tool_schemas.py`、`BaseAgent` 与 `ScanPipeline`（含 `stage_plan`/`stage_investigate`/`stage_verify`/`stage_arbitrate`/`stage_synthesize`） |
| `eval/` | 独立 Python 评测项目（`minisca_eval`）：公开 `fetch` 拉取与仓外标签隔离 `score` 离线三组对照计分（支持分组标签、包装 `export` 导出与去顺序依赖的 1-to-1 根因计分） |
| `rules/semgrep/` | 固定版本（`minisca-semgrep-v4.0`）Go/Python/TS/Java 本地规则集（10 文件 85 条规则，82 正反例 `--test`） |
| `web/` | Composer、ChatWorkspace（拆分 `chat/StreamEventItem` 与 `chat/FollowUpPanels`）、ReportSwitcher/ReportView（`AttackSurfacePanel`、`AttackChainsPanel`、`BusinessProfilePanel`、`SkillDraftDialog` 懒加载、SARIF/MD/JSON 导出）、GraphWorkbench/`GraphCanvas`（组合攻击链有向弧线 + 真实复核/人工态着色）、`EvidenceCode`（多段命名锚点步进高亮）、`InlineCodeInspector`（同文件缓存零重复请求）、ExecutionTimeline/`WorkItemDag`/`AgentWorkResults`（`batch_verdicts` 与全角色展示）、FindingsView、ModelManager/Usage、SkillManager、ToolsPanel、SSE 与首屏体积门禁（`npm test` + `npm run check-bundle`） |
| `samples/` | 获准开发与功能验收的公开源码样例 |

当前模型动作通过 JSON 的 actions／report 传递。Go 与 Python 使用项目已有标准 JSON 库，普通日志和协议分开。业务规则、源码读取和模型调用按同一运行编号核对。

## 3. 环境与检查入口

- Go 工具链与依赖使用 `go.mod`、`go.sum`；PostgreSQL 使用项目配置与编号迁移，配置文件和密钥保持本地。
- Windows CGO 与 Tree-sitter：`go build`/`go test` 依赖 `CGO_ENABLED=1` 与 MinGW-w64 `gcc`（当前开发机 `15.2.0`）；`go.mod` 必须显式锁定 `github.com/tree-sitter/go-tree-sitter v0.25.0` 及四门语言包根模块版本，避免裸跑 `go mod tidy` 误拉入旧版 `bindings/go` 子模块。加入新依赖时只用 `go get <模块>@<版本>`，再逐行核对 `go.mod` 的变化；Asynq 就是这样加入的，`go.mod` 中“直接依赖”的标记为手工调整。构建与检查的范围是 `./cmd/... ./internal/...`，不要用 `./...`：`rules/semgrep` 下有作为规则样例的 Go 文件，不是可编译的程序。
- Semgrep 运行约束：`D:\conda\Scripts\semgrep.exe` (`1.171.0`) 原生运行（可选 WSL2 后备）；调用固定 `--metrics=off --no-git-ignore --json --config <rules_dir>` 并设置 `SEMGREP_SEND_METRICS=off`、`PYTHONUTF8=1`、`PYTHONIOENCODING=utf-8` 及独立 `SEMGREP_SETTINGS_FILE` 避免设置文件锁冲突。规则测试执行 `semgrep scan --metrics=off --test rules/semgrep`（Windows 下须设 `PYTHONUTF8=1`）。
- 数据库集成测试使用 `MINISCA_TEST_PG_DSN` 指向专用测试库；未设置时相关测试会跳过，测试成功输出需要检查实际执行范围。连接串须用 `key=value` 形式（如 `host=127.0.0.1 port=5432 user=minisca dbname=minisca_test`）：`internal/modelgate` 的测试会在连接串后直接拼接 ` search_path=...`，URL 形式会解析失败。
- 依赖真实 Redis 的集成测试使用 `MINISCA_TEST_REDIS_ADDR`（如 `127.0.0.1:6390`）；未设置时相关测试会跳过。这个 Redis 必须专门用于测试，用例会清空自己使用的逻辑库。本机已有 `redis:7-alpine` 镜像，可用 `docker run -d --rm -p 127.0.0.1:6390:6379 redis:7-alpine` 启动，用完 `docker stop`。
- `make check` 检查自有 Go 格式、静态检查和测试、编译并单测在线 Agent（`agent-check`）与独立评测（`eval-check`）、检查前端类型及计划文件。前端构建为 `web/` 中的 `npm run build`；Python 依赖分别通过 `uv sync --project agent --locked` 与 `uv sync --project eval --locked` 准备。
- WorkerHost 使用固定解释器，Windows 为 `agent/.venv/Scripts/python.exe`，可信包入口为 `minisca_agent`。任务期间不安装依赖，环境变量按允许清单传递，中文协议使用 UTF-8。
- JSONL 的 `request_id` 与字段名称保持协议定义；主动请求携带已绑定的执行、会话、运行和快照身份。请求登记先于发送，消息大小和期限使用实际协议限制。
- 导入与源码读取保持快照摘要、原始字节和行号语义；读取后关闭目录与文件句柄。范围、分页、截断和引用通过正式工具实现核对。
- HTTP、CLI 与 Python 的运行 deadline 和请求等待共同检查，模型等待覆盖供应商配置，结束操作保存对应结果。已发送和未知请求继续记账。
- `review run --task <任务编号>`（可带 `--prompt`、`--mode scanflow|arbitrate|verify|single`、`--workers 2`、`--detach`）默认走 Go ScanFlow 纯 PG 本地并发池；`review show <运行编号>` 读取持久结果；`task show <任务编号> --semgrep [--rules-dir <目录>] --json` 可直接导出规则扫描 JSON。查询与计分不调用模型。
- 启动服务由用户手动执行；不执行导入源码与参考仓库的脚本。启动本地 PostgreSQL 后可执行 `go run ./cmd/minisca db migrate` 应用至迁移 `041`。

## 4. 执行与记录

执行注意：CLI 默认 ScanFlow 模式与常驻 `serve` 通过 PostgreSQL 事务租约安全并发协作，不再互相阻塞；Ctrl+C 默认会取消该 CLI 运行以防后台 `serve` 继续消费烧模型额度（加 `--detach` 可保留在后台由 `serve` 续跑）。双 `serve` 实例之间及 `--mode verify|single` 单进程模式各自持有独立实例锁。页面会话内补充重点走 `POST /api/scans/{id}/runs`：同重点重复提交复用原运行（含运行中），新重点关联父运行。

真实供应商请求均进入 `model_calls` 账本统计 token 与费用；真实审查不再设置人为调用次数、Token 或轮次上限。已验证的核心演示记录：
- 高噪 68 规则降误报对照（`glm-5.3`，4 公开样例 `multi_agent_verify_v3` 0 误报 / 召回 84.6%）：`data/doc-updates/20261203-w6-s02/COMPARISON.md`
- CloudBuy 盲测（task `01a23b0b-ad55-7202-b699-00e4271eb1af` / run `01a23b0b-c60f-7839-941a-341f2b1fb935`，过滤全部 5 条规则噪声并产出跨模块候选与真实 Verifier `disputed` 判定）：`data/doc-updates/20261203-w6-s02/cloudbuy-run.json`
- 双隔离 Docker 容器并行复核与权限边界实测：`data/doc-updates/20261203-w6-s05/verification.md`
- 端到端 Chrome 浏览器验收（Git 导入、空变更拒绝、增量复审、68 规则工具面板、`stage_timings` 与 DAG）：`data/doc-updates/20261203-w6-s06/verification.md`

人工标签和答案由独立身份管理，在线 Agent 无权读取；CloudBuy 用于独立评测。开发使用 `samples/` 下的源码及允许的运行记录，文件访问遵守开发约定的目录限制（严禁读取 `data/samples-notes/`）。

文件副本、原始 SHA256、差异、命令、输出和验证结果保存于 Git 忽略的 `data/doc-updates/`。实际模型成绩、联调结果和文档检查分别登记。
