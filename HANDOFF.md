# HANDOFF：开发交接说明

更新日期：2026-11-14。本文面向接手 MiniSCA 开发或 review 的 agent/工程师，说明已完成的编码任务、代码地图、环境事实与踩坑记录。进度状态以 [docs/PROGRESS.md](docs/PROGRESS.md) 为准，本文不重复维护状态。

## 0. 先读这些

1. [AGENTS.md](AGENTS.md) —— 全部开发约定，**逐条强制**。特别注意第 5 条（预算与答案隔离）、第 16 条（步骤验收）、第 17 条（`data/samples-notes/` 禁读，仅限用户本人）。
2. [docs/specs/V1-单Agent源码审查.md](docs/specs/V1-单Agent源码审查.md) —— S01–S36 步骤定义、通过条件、当前状态（见文档开头）。
3. [docs/PROGRESS.md](docs/PROGRESS.md) —— 进展与验收记录索引。

**工作模式（用户指示）**：完成用户指派的任务后即停止，不自行开始下一步骤；每完成一个小任务自动 commit + push（显式路径 `git add`，**禁止 `git add -A`**，原因见踩坑记录）。

**模型预算红线**：本轮 V1 真实供应商调用合计最多 10 次。S01–S24 必须为 0；S25 首次发送前必须与用户核对实际剩余额度（历史调用数未知，记为 unknown）。未经用户指示不得执行 `llm test`。

## 1. 已完成的编码任务（S01–S06 全部通过）

| 步骤 | 交付物 | 代码/材料位置 | 验收记录（git 忽略，本地） |
| --- | --- | --- | --- |
| S01 | 基线验收（无平台编码） | — | `data/doc-updates/V1/S01-20261114/` |
| S02 | 四语言自研样例 + 打包导入 | `samples/`（dropnote:Go、notify-lite:TS、logdigest:Python、tokenvault:Java；均 MIT、含测试与跨文件链）；ZIP 在 `data/v1-public-check/` | `data/doc-updates/V1/S02-20261114/` |
| S03 | `serve` 入口 + 会话查询 | `cmd/minisca/serve.go`、`internal/httpapi/scans.go`、`internal/store/tasks.go`（ListTasksPage）、`internal/store/reviews.go`（Run/TaskRuns）；gin v1.12.0 | `data/doc-updates/V1/S03-20261114/` |
| S04 | `POST /api/scans` 上传导入 | `internal/httpapi/upload.go`、`internal/app/tasks.go`、`internal/workspace/workspace.go`（ErrInvalidArchive） | `data/doc-updates/V1/S04-20261114/` |
| S05 | 幂等提交 | 迁移 `003_idempotency.sql`、store 的 CreateTask 扩展 / GetTaskByIdempotencyKey / ErrDuplicateTaskKey、app 的 Idempotency / ErrIdempotencyConflict | `data/doc-updates/V1/S05-20261114/` |
| S06 | React 桌面入口 | `web/`（Vite+React 19+TS+antd 5.29+X 1.6，锁文件入库）、`internal/httpapi/scans.go` 的 serveStatic | `data/doc-updates/V1/S06-20261114/` |

## 2. 代码地图

```
cmd/minisca/          CLI：help/serve/review/llm/db/task（main.go 的 run() 统一 errUsage 退出码）
internal/app/         应用层：Service{Store, DataDir}，ImportTask / TaskDetails / 幂等
internal/httpapi/     Gin 路由：scans.go（列表/详情/静态页）、upload.go（上传/幂等头）
internal/store/       pgx 访问：tasks.go / reviews.go / migrations 001–003 / migrate.go（单事务+checksum）
internal/workspace/   ZIP 导入与快照清单（SafeRelPath 路径白名单）
internal/llm/         OpenAI 兼容客户端（Chat/Review，Usage 可为 nil=unknown）
internal/review/      旧版 Go 内审查循环（S21 起被 Python Agent 替代，暂保留）
web/                  前端：src/api.ts（入口校验）、theme.ts（DESIGN token 集中）、components/
samples/              四个自研审查样例（独立项目，dropnote 有自己的 go.mod）
```

HTTP 错误结构统一为 `{"error":{"code","message"}}`；JSON 序列化统一 `encoding/json/v2`（`respondJSON`）；可选字段用 `omitzero`。

## 3. 环境事实

- **数据库**：`docker compose up -d postgres`（postgres:18，localhost:5432，库 minisca/minisca，密码在 `.env`）；测试库 `minisca_test`（已建，一次性 `CREATE DATABASE`），schema 随机隔离自动清理。
- **测试**：`MINISCA_TEST_PG_DSN="host=localhost port=5432 user=minisca password=*** dbname=minisca_test sslmode=disable" make check`；未设 DSN 时集成测试自动 skip。
- **serve 端口**：默认 `127.0.0.1:8080`。端口被占用时通过 `--addr` 指定可用地址，不停止其他程序。
- **前端**：在 `web/` 执行 `npm ci` 和 `npm run build`（含 tsc）；开发 `npm run dev`，`/api` 默认代理到 8080，使用其他端口时设置 `MINISCA_DEV_API`；生产 dist 由 serve 同源提供。完整命令见 README。
- **样例打包**：临时脚本 `C:\Users\77480\AppData\Local\Temp\minisca-pack.go`（固定 mtime，重打包逐字节一致；排除 node_modules/dist/.venv/__pycache__/*.pyc）。源码改动后需重新打包并更新 S02 记录里的 SHA-256。

## 4. 踩坑记录（接手前必读）

1. **`.gitignore` 追加陷阱**：曾用 `echo >> .gitignore` 追加规则，原文件末行无换行导致 `audit/` 规则被拼坏，评测材料被误推送到远端（已 force-with-lease 清除）。改 .gitignore 必须先 `cat -A` 检查末行；`git add` 一律显式路径。
2. **`crypto/rand.Text()` 返回大写 base32**：未加引号的 `search_path` 值被 PostgreSQL 折叠为小写，schema 找不到报 SQLSTATE 3F000。测试 schema 名必须 `strings.ToLower()`（app/httpapi 两处测试均如此）。
3. **Git Bash 的 curl 以 GBK 发送命令行中文**：`-F "prompt=中文"` 会变成非法 UTF-8。验收上传中文时用文件读取方式：`-F "prompt=<file"`；服务端已按 `utf8.ValidString` 在入口拒绝非 UTF-8（400 invalid_prompt）。
4. **Content-Length 预检必须在 `c.FormFile` 之前**，否则超限请求先触发 multipart 解析返回 400 而非 413；body 实际超限用 `errors.AsType[*http.MaxBytesError]` 判别。
5. **`go mod tidy` 会扫 `data/` 里的参考仓库**：`data/go.mod`（`module local/minisca-data`）已隔离；`samples/dropnote` 自带独立 go.mod，原理相同。
6. **Windows 下 `node --test test/` 报模块找不到**：要传文件路径 `test/notify.test.ts`。
7. **antd Segmented 的原生 radio input 是隐藏元素**：自动化点击要点分段文字标签；键盘可达性已通过包裹 `role="button" tabIndex={0}` 修复 Conversations 条目（见 HistorySidebar.tsx）。
8. **前端包 1.1MB 警告**是 antd+X 单包所致，个人项目接受，不做代码分割。

## 5. 数据事实（验收对照用）

- dev 库现有 12 个任务：早期临时样例 3 个、S04 验收 3 个、S05 幂等 2 个、四语言样例 4 个（快照摘要见 `data/doc-updates/V1/S02-20261114/S02-验收记录.md`）。
- 人工标签目录：`D:\desktop\jobs\minisca-labels\v1\`（仓库外，结构已建，**内容待用户独立填写**，S35 前密封）。
- `data/samples-notes/`：见 AGENTS.md 第 17 条，**任何 agent 不得读取**。

## 6. 下一步（等待用户指示，不得自行开始）

按规格顺序为 S07（页面 ZIP 选择/拖入/替换/移除与可选需求发送，S06 后主聊天工作台已成型）。S08（导入事件 + SSE）随后。Python 环境（S14 起）与前端深化按各自前置执行。

**已规划未实施的增强步骤**（2026-11-15 用户裁决全部采纳，见规格 5.3）：E03 标题体系（迁移 004 + 自动命名 + 重命名）、E04 审查预设（侧栏模板管理，本地保存）、E05 状态过滤（API status 参数 + 侧栏过滤）、E06 会话置顶（本地 UI 偏好）。到时按用户指示逐项实施，各自 0 模型请求。

## 7. Git 状态约定

- main 分支直推；提交信息格式 `feat:/docs:/refactor: 中文描述`。
- 验收材料只存 `data/doc-updates/`（不入库）；PROGRESS.md 与规格文档开头维护步骤状态。
- 若发现本地提交未推送（TLS 间歇失败），稍后重试 `git push origin main` 即可，不要 rebase 或改写已推送历史。
