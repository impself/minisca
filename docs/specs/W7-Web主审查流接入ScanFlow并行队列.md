# W7 开发规格：Web 主审查流接入 ScanFlow 并行队列

状态：**已完成**（2026-12-04）  
前置规格：[V3 可靠执行与并行复核](V3-可靠执行与并行复核.md) · [W5 攻击面可视化与技能沉淀](W5-攻击面可视化与技能沉淀.md) · [W6 高噪降误报与工程深化收口](W6-高噪降误报与工程深化收口.md)

## 1. 目标与边界

V3 此前已具备固定 4 阶段 ScanFlow DAG（`plan → investigate → verify → finalize`）、Outbox + Redis/Asynq 派发、租约/`fencing_token`/`effect_id` 幂等、控制面与前端并行视图，但网页端发起的完整多角色审查仍默认由 `serve` 进程内本地单 WorkerHost 串行执行，仅 CLI `submit-probe` / `submit-review` 走 Worker 队列。

W7 将 Web 主审查流与 V3 ScanFlow 并行队列全面打通：

1. **双模式零破坏**：
   - 默认 `minisca serve` 保持零 Redis 本地单进程模式，行为 100% 不变；
   - 启用 `minisca serve --scanflow`（或环境变量 `MINISCA_EXECUTION_MODE=scanflow`）后，`serve` 启动时执行 Redis `Ping` 快速失败校验并挂载 250ms Outbox 派发循环；所有网页端审查入口（ZIP 上传 `POST /api/scans`、受控 Git/增量 `POST /api/scans/git`、样例体验 `POST /api/scans/sample`、以及技术/业务续审 `POST /api/scans/:id/runs`）均直接入队 ScanFlow DAG，由一个或多个独立 `minisca worker` 进程并行领取执行，不占用本地单执行锁，也不在 `serve` 进程内拉起 Python。
2. **零数据库结构迁移**：复用迁移 `001`–`040` 既有 `review_runs`（`composed_goal`、`prior_findings`、`business_context`、`skill_version_ids`）、`work_items`、`work_deps`、`work_effects`、`outbox_events` 与 `evidence` 表。
3. **无人工预算/轮次上限**：延续 W6 约定，不引入调用次数、Token 或轮次硬上限；全部调用继续写入 `model_calls` 账本并归属到具体 `work_id`。

## 2. 架构与核心改动

### 2.1 Python 分阶段执行模式

- `internal/workerhost/workerhost.go`：`Config` 新增 `StagePayload`，通过 `start` 握手帧透传 `stage_payload`，并将子进程上报的 `stage.result` 帧透传至事件通道。
- `agent/src/minisca_agent/__main__.py` & `pipeline.py`：在既有 `single`/`verify` 之外新增三种单阶段模式（完全复用现有 `roles.run_planner`、`BaseAgent` 与 `roles.VerifierAgent`）：
  - `stage_plan`：读取 `attack_surface`/目录并产出 `PlanOutput`（`investigations[]`），通过 `stage.result` 返回；
  - `stage_investigate`：在多 `investigate` 并行分片场景下注入聚焦范围提示，运行 `BaseAgent` 调查并上报 `candidates`/`excluded`/`open_items`/`coverage_note`；
  - `stage_verify`：仅接收物理剥离后的单条候选盲复核输入（不含 Worker 标题、描述、PoC 与推断），调用 `VerifierAgent.verify()` 独立取证并上报 `verdict`/`reason`/`verifier_refs`。
- 单元测试：`agent/tests/test_stage_modes.py`（全量 `agent-check` 42/42 通过）。

### 2.2 Go ScanFlow 全流程阶段执行器与账本归属

- `internal/app/scanflow_full_review.go`：新增 `ExecuteScanFlowWork`（保留 `source-probe`/`source-review` 到既有 `ExecuteSourceCheck` 的分发），处理完整多角色审查四阶段：
  - `plan`：调用 Python `stage_plan`，在同一事务中通过 `scanflow.ExpandPlan` 展开 1..N 个并行 `investigate` 工作项并建立 `finalize` 依赖；
  - `investigate`：调用 Python `stage_investigate`，对输出候选取物理盲复核字段并通过 `scanflow.ExpandInvestigate` 展开 0..M 个并行 `verify` 工作项；
  - `verify`：调用 Python `stage_verify` 执行盲复核并通过 `scanflow.ReleaseFinalize` 递减 `finalize` 前置计数；
  - `finalize`：Go 汇总各 `investigate` 的结果，无需调用模型。候选按位置和标题去重，排除项按第一处反证的位置和标题去重。汇总保留各工作项的 `omitted_refs`，用 `work_id` 标明来源。候选附上相应的 `verify` 判定（`confirmed_both` / `disputed` / `unverified`）。`validateReportEvidence` 核对凭证与行号，`coverage.files` 根据本次运行的 `evidence` 记录重建，`attachAttackSurface` 核对入口覆盖。`FinishRunReportTx` 在同一事务保存报告、终态与唯一 `run.finished` 事件。
- `internal/store/evidence.go`：新增 `ListRunEvidence(ctx, scanID, runID)` 供 `finalize` 跨多 Worker 聚合全部读取凭证。
- `internal/store/scanflow_inspection.go`：新增 `ScanFlowWorkRequestPrefix = "scanflow-work/"`，使 `plan`/`investigate`/`verify` 全部模型调用与凭证统一按 `work_id` 归属并可在前端 `WorkItemInspector` 检视。
- `internal/store/reviews.go`：抽取 `StartReviewTx(ctx, tx, input)`，使 `StartScanFlowReview` 可在单事务内原子创建 `review_runs`、写入 `plan` 工作项与 Outbox 事件。
- `internal/scanflow/lease.go`：将 `LockVerificationClaim` 泛化为按 `lease.Kind` 校验的 `LockWorkClaim`，覆盖所有阶段工作项的 `fencing_token`/租约/代次守卫。
- Go 在同一准入事务内核对工作项的账本。存在 `authorized`、`sent` 或 `unknown` 调用时，保留原调用编号并拒绝新发送。阶段重试更换 Python 通信编号不改变这项约束。
- `cmd/minisca/worker.go`：将常驻 Worker 执行入口切换至 `svc.ExecuteScanFlowWork`。

### 2.3 Web `serve --scanflow` 接线与续审打通

- `internal/app/tasks.go`：新增 `SetScanFlowMode(bool)` / `ScanFlowMode()`；启用后，`autoExecute` 与 `StartFollowUpRun` / `CreateFollowUpRun` 直接调用 `StartScanFlowReview` 入队，不再在 `serve` 中启动本地 Python。
- `internal/scanflow/dispatch.go`：新增 `Dispatcher.Ping(ctx)`。
- `cmd/minisca/serve.go`：新增 `--scanflow` 命令行开关（默认读取 `MINISCA_EXECUTION_MODE=scanflow`），启动时校验 Redis 连通并启动 `StartScanFlowDispatcher`。
- 前端零改动复用：既有 `ChatWorkspace.tsx` 已针对含 `work_items` 的运行每 3s 轮询刷新、将暂停/恢复/取消路由至 `POST /api/scans/:id/controls`，并在 `ExecutionTimeline` 展示 `stage_timings`、四列并行 SVG DAG 与 `WorkItemInspector`。

## 3. 启动方式

~~~sh
# 1. 启动 PostgreSQL 与 Redis，执行数据库迁移
go run ./cmd/minisca db migrate

# 2. 启动 2 个或多个独立 Worker（不同终端或 Docker Compose）
go run ./cmd/minisca worker --id worker-1
go run ./cmd/minisca worker --id worker-2

# 3. 以 ScanFlow 队列模式启动 Web 服务
go run ./cmd/minisca serve --scanflow --addr 127.0.0.1:8080
~~~

## 4. 验收记录

全部验证材料归档于 `data/doc-updates/20261204-w7-real-model/verification.md` 与 `data/doc-updates/20261204-w7-scanflow-web/`：

1. **Web→ScanFlow 集成测试（`internal/httpapi/scanflow_web_test.go`）**：真实 PostgreSQL 18.1 + Redis 7 + 真实 Python + 双并发 Worker，验证 `POST /api/scans` 全 4 阶段（6 工作项）、物理盲复核防泄漏断言、`confirmed_both` + `disputed`、`attack_surface`、数据库重建 `coverage`、4 段 `stage_timings`、`GET .../work-items/:work_id` 证据与调用归属，以及 `POST /api/scans/:id/runs` 续审与幂等复用。
2. **真实模型实验 A（`samples/dropnote`，`glm-5.3`，4 独立 Worker）**：`13/13` 工作项成功（`worker-1..4` 全部参与，`investigate` 1.84× / `verify` 1.98× 并行加速），`62/62` 模型调用（0 未知，`518,696` tok），产出 8 候选（6 `confirmed_both` / 2 `disputed`）、9 排除、7/7 攻击面入口全覆盖。
3. **真实模型实验 B（受控 Git 增量 `v1 → main`，`glm-5.3`，4 独立 Worker）+ 实时 Chrome 核验**：`11/11` 工作项成功（`worker-1..4` 全部参与，`670.7s` vs 单项总和 `1,486.1s` 约 2.22× 加速），`50/50` 模型调用（0 未知，`296,929` tok），精准检出新增 `export.go:9-17` 路径穿越与未鉴权（6/6 `confirmed_both`）及 8/8 攻击面入口全覆盖；真实 Chrome 验证 Git 差异条、`stage_timings`、节点检视器、0px 溢出、刷新零写请求及 0 新增模型调用。
4. **全量回归**：`gofmt`、`go vet`、`agent-check`（42/42）、`eval-check`、`web` 类型与生产构建、`semgrep --test`（47/47）、`go test -race`（13/13 Go 包）与真实 PG 18.1 + Redis 7 全量集成测试（13/13 Go 包）全部通过，零残留进程与容器。
