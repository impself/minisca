# HANDOFF：开发交接说明

更新日期：2026-11-16。本文面向接手 MiniSCA 开发或 review 的 agent/工程师，说明已完成的编码任务、代码地图、环境事实与踩坑记录。进度状态以 [docs/PROGRESS.md](docs/PROGRESS.md) 为准，本文不重复维护状态。

## 0. 先读这些

1. [AGENTS.md](AGENTS.md) —— 全部开发约定，**逐条强制**。特别注意第 5 条（预算与答案隔离）、第 16 条（步骤验收）、第 17 条（`data/samples-notes/` 禁读，仅限用户本人）。
2. [docs/specs/V1-单Agent源码审查.md](docs/specs/V1-单Agent源码审查.md) —— S01–S36 步骤定义、通过条件、当前状态（见文档开头）。
3. [docs/PROGRESS.md](docs/PROGRESS.md) —— 进展与验收记录索引。

**工作模式（用户指示）**：完成用户指派的任务后即停止，不自行开始下一步骤；每完成一个小任务自动 commit + push（显式路径 `git add`，**禁止 `git add -A`**，原因见踩坑记录）。每步完成后向用户详细汇报。

**模型预算红线**：本轮 V1 真实供应商调用合计最多 10 次。S01–S24 已保持为 0；**S25 首次发送前必须与用户核对实际剩余额度（历史调用数未知，记为 unknown）**。未经用户指示不得执行 `llm test`。

## 1. 已完成的编码任务（S01–S24 全部通过，历经三轮审查修复）

### 平台步骤

| 步骤 | 交付物 | 代码/材料位置 | 验收记录（git 忽略，本地） |
| --- | --- | --- | --- |
| S01 | 基线验收（无平台编码） | — | `data/doc-updates/V1/S01-20261114/` |
| S02 | 四语言自研样例 + 打包导入 | `samples/`（dropnote:Go、notify-lite:TS、logdigest:Python、tokenvault:Java；均 MIT、含测试与跨文件链）；ZIP 在 `data/v1-public-check/`，可重复打包（固定 mtime） | `data/doc-updates/V1/S02-20261114/` |
| S03 | `serve` 入口 + 会话查询 | `cmd/minisca/serve.go`、`internal/httpapi/scans.go`、`internal/store/tasks.go`；gin v1.12.0 | `data/doc-updates/V1/S03-20261114/` |
| S04 | `POST /api/scans` 上传导入 | `internal/httpapi/upload.go`、`internal/app/tasks.go`、`internal/workspace`（ErrInvalidArchive） | `data/doc-updates/V1/S04-20261114/` |
| S05 | 幂等提交 | 迁移 `003_idempotency.sql`、store/app 幂等语义 | `data/doc-updates/V1/S05-20261114/` |
| S06 | React 桌面入口 | `web/`（React 19+TS+antd 5.29+X 1.6）、serveStatic | `data/doc-updates/V1/S06-20261114/` |
| S07 | 上传交互 | Composer 主输入框（选择/拖入/替换/移除/幂等键/失败保留） | `data/doc-updates/V1/S07-20261115/` |
| S08 | 导入事件 + SSE | 迁移 004 无（事件在 004 前）——`scan_events` 在迁移 004；`GET /api/scans/{id}/events`（cursor/Last-Event-ID 续传+心跳）、页面事件时间线 | `data/doc-updates/V1/S08-20261115/` |
| S09–S13 | 源码查询与覆盖 | `internal/tools/`（Scope/Tree/Search/Read/Coverage 持久化）；`task show --tree/--search/--file/--coverage` | `data/doc-updates/V1/S09-S13-20261115/` |
| S14–S16 | Python 环境 + WorkerHost + 权限 | `agent/`（uv+3.13 锁定）、`internal/workerhost/`（JSONL 握手/上行请求/事件）、环境白名单+探针 | `data/doc-updates/V1/S14-S24-20261116/` |
| S17–S19 | 模型准入 + 检查点 | `internal/modelgate/`（迁移 006 账本/预算/幂等）、迁移 007 checkpoints | 同上 |
| S20–S21 | 无额度运行 + 统一执行 | 终态事务（报告+唯一 run.finished 事件）、实例锁（advisory）、HTTP 自动执行、`GET .../report` | 同上 |
| S22–S24 | 协议异常 + 中断 + 环境 | 协议异常终止（双端 1MiB）、RecoverInterruptedRuns、清洁环境命令 | 同上 |

### 增强与规划

- E03–E06（标题体系/审查预设/状态过滤/置顶）：2026-11-15 用户裁决采纳，**已规划未实施**（规格 5.3）。
- E01 技术续审、E02 用量展示：随 S27+/账本落地后实施。

### 审查修复轮次（全部完成）

| 轮次 | 范围 | 记录 |
| --- | --- | --- |
| 第 1 轮（前端+后端混合） | S07–S13 的 7 项发现（幂等键死锁、搜索条件丢失、复制截断、列表倒序、Modal 名称、按钮热区、DESIGN 数值） | `data/doc-updates/V1/20261115-review-fixes-p1p2/` |
| 第 2 轮（前端视觉+行为） | 开发代理回环监听、提交期模板禁用、设置窗口 Ctrl+K 穿透 | `data/doc-updates/V1/20261116-frontend-review/` |
| 第 3 轮（S08–S13 后端） | Scope 校验、VerifyRef、首行超限、覆盖持久化、检索游标 | `data/doc-updates/V1/S09-S13-20261115/`（含审查修复记录） |
| 第 4 轮（S14–S24 后端） | 预算行锁+全局用量、failed 终态、失败保存覆盖准备阶段、handshake 进程滞留、goal/run_id 下发、检查点真实提交、双端 1MiB、报告关联校验、空引用候选、writeError 管道测试、并发测试池预热 | `data/doc-updates/V1/20261116-backend-review/` |

## 2. 代码地图

```
cmd/minisca/          CLI：help/serve/agent check/review run|show/llm/db/task（task_show.go 含 --tree/--search/--file/--coverage）
internal/app/         应用层：ImportTask/TaskDetails/幂等/SourceTools/RunAgentRun+Check（含终态 defer 保存）/InstanceLock
internal/httpapi/     Gin：scans.go（列表/详情/静态页/GET report）、upload.go、events.go（SSE）
internal/store/       tasks.go/reviews.go/events.go/evidence.go/runs.go/migrations 001–007
internal/tools/       Scope（范围四情形+Validate）/Tree/Search/Read/Coverage（持久化）
internal/modelgate/   Authorize（FOR UPDATE 锁预算行+全局用量+锁后去重）/Complete/MarkUnknown
internal/workerhost/  Python 进程：JSONL 双向、握手、上行请求分发、run_id 身份核对、事件、Kill 关管道不等待
internal/llm/         OpenAI 兼容客户端（S25 起由 modelgate 授权后使用）
internal/review/      已废弃的 Go 内循环（待清理确认）
web/                  前端：聊天工作台（Composer/ChatWorkspace/HistorySidebar/SettingsPanel）、events.ts SSE、theme.ts
agent/                Python：protocol.Channel（双向）/ToolDispatcher/LLMClient/BaseAgent/ScanPipeline；uv 锁定 3.13
samples/              四个自研审查样例
```

关键约定：HTTP 错误 `{"error":{"code","message"}}`；JSON 统一 `encoding/json/v2`；workerhost 与 Python 的 `protocol_version`="1"；`json.RawMessage` 一律经 `rawString`/Unmarshal 取值（直接 string() 带引号）。

## 3. 环境事实

- **数据库**：`docker compose up -d postgres`（postgres:18，localhost:5432，minisca/minisca，密码在 `.env`）；测试库 `minisca_test` 已建。**Docker Desktop 可能停止**——测试连库失败先检查 `docker ps`，用 `Docker Desktop.exe` 启动守护进程。
- **测试**：`MINISCA_TEST_PG_DSN="host=localhost port=5432 user=minisca password=*** dbname=minisca_test sslmode=disable" make check`；未设 DSN 集成测试 skip。modelgate 测试同样读该变量。
- **serve**：默认 `127.0.0.1:8080`，被占 用 `--addr 127.0.0.1:8018`（验收惯用）。
- **前端**：`cd web && npm ci && npm run build`；开发 `npm run dev`（**仅监听 127.0.0.1**，勿改回 0.0.0.0——审查高 Severity 项）；`MINISCA_DEV_API` 覆盖代理目标。
- **Agent**：`cd agent && uv sync --locked`；解释器 `agent/.venv/Scripts/python.exe`；`PYTHONUTF8=1` 由 WorkerHost 白名单注入（Windows GBK stdout 是真坑）。
- **样例打包**：`C:\Users\77480\AppData\Local\Temp\minisca-pack.go`（固定 mtime 可重复；改样例后重打包并更新 S02 摘要）。
- **验收快照**：S09–S13 专用快照任务 `01a1df20-6eee-759c-81cd-62c2bfc9377d`（CRLF/长行/1.15MiB 大文件）。

## 4. 踩坑记录（接手前必读）

1. **`.gitignore` 追加陷阱**：曾致 `audit/` 评测材料误推远端（已 force 清除）。改 .gitignore 先 `cat -A` 查末行；`git add` 一律显式路径。
2. **`crypto/rand.Text()` 返回大写 base32**：`search_path` 被 PG 折叠小写 → SQLSTATE 3F000。测试 schema 名必须 `strings.ToLower()`。
3. **Git Bash curl 以 GBK 发命令行中文**：验收用 `-F "prompt=<file"` 文件方式；服务端按 `utf8.ValidString` 拒绝非 UTF-8。
4. **Content-Length 预检在 `c.FormFile` 之前**；超限用 `errors.AsType[*http.MaxBytesError]`。
5. **`go mod tidy` 会扫 `data/`**：`data/go.mod` 已隔离；`samples/dropnote` 独立 go.mod 同理。
6. **Windows `node --test` 要传文件路径**，不能传目录。
7. **JSONL 协议三大坑**（S14–S24 实战）：
   - 匿名结构体解析 `request_id` 必须**带 json tag**（大小写折叠不含下划线，缺失会导致应答全部丢弃）；
   - `json.RawMessage` 直接 `string()` 带引号——取值用 `rawString`/Unmarshal；
   - Host 注册 pending 必须**先于**写线（早到应答会被当无法关联丢弃）。
8. **Windows Python 子进程 stdout 默认 GBK**：WorkerHost 环境白名单必须含 `PYTHONUTF8=1`，否则协议中文入库报 22021。
9. **Windows 上 `cmd.Wait`/`Process.Wait` 会因 Scanner 占用 StdoutPipe 永久阻塞**：Kill 采用"杀进程+关管道+不等待"（fire-and-forget），进程回收交给 OS。
10. **exited 通道只消费一次**：waitExited 用 sync.Once 缓存结果，超时分支消费后 Kill 再等会死锁。
11. **探针/循环在 serve 线程内同步等应答会死锁**：必须独立线程执行（Python 侧 `handle_message(check)`）。
12. **等待失败路径的消费顺序**：先 `failChan` 后 `pending`，Scanner 协议违规经 `recordScanError` → `fail()` 终止流程（不能只记 stderr 假装实时）。
13. **`errors.AsType` 返回两值**（Go 1.27）：`v, ok := errors.AsType[T](err)`；首行超 12KB 须显式 `ErrLineTooLong`（不能靠"已有内容才 break"旁路）。
14. **rand.Text()/rand.Text 大写**、**crypto/rand 没有 NewRandom**（stdlib 用 Read+hex）。
15. **前端**：antd Segmented 原生 radio 隐藏（自动化点文字标签）；Conversations 条目需包 `role="button"` 才可键盘聚焦；vite host 必须 127.0.0.1。
16. **heredoc 拼 Go 字符串含 `\n` 会被 bash 展开**——多行字面量修改后必须 `gofmt` + 编译确认。

## 5. 数据事实

- dev 库任务 25+：S02 三次导入、四语言样例 4 个、S04/S05/S07/S20/S23 验收运行若干；最新任务含 coverage.json 与 checkpoints 记录。
- 人工标签目录：`D:\desktop\jobs\minisca-labels\v1\`（仓库外，**待用户独立填写**，S35 前密封）。
- `data/samples-notes/`：AGENTS.md 第 17 条，**任何 agent 不得读取**。
- 开发服务器与进程管理：验收后随手 `taskkill //F //IM minisca-sync.exe`（临时二进制在 /tmp）；残留 python.exe 会干扰后续测试。

## 6. 下一步（等待用户指示，不得自行开始）

- **S25–S36**（真实审查与验收）：S25 首次真实模型发送（≤4 次）——**发送前必须与用户核对历史调用与剩余额度**。
- **E03–E06**：已规划增强（标题体系/审查预设/状态过滤/置顶），按用户指示逐项实施，各 0 模型请求。
- 遗留小项：`internal/review` 旧循环待确认删除；workerhost `recordScanError` 已接 fail() 但 `TestWriteErrorFormat` 之外可补 scanner 违规端到端用例。

## 7. Git 状态约定

- main 分支直推；提交信息 `feat:/docs:/fix:/refactor: 中文描述`。
- 验收材料存 `data/doc-updates/V1/<步骤-日期>/`（不入库）；按版本分目录。
- TLS 间歇失败重试 push 即可；不 rebase 或改写已推送历史。
- 最近提交链（2026-11-16）：`7e830e6` 后端审查修复 → `73da5c5` 前端审查修复 → 后端复核修复（本轮）。
