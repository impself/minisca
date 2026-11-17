# MiniSCA

MiniSCA 用 Agent 阅读源码，生成可以逐条核对原文的漏洞报告。用户上传一个 ZIP，可以补充审查重点；页面显示执行进度、报告和源码引用。Go 管理后端服务与任务，Python 负责 Agent 的阅读、判断和问答。

项目围绕 Agent 源码审查、后端可靠执行和系统可观测性建设。12 周求职版交付真实调查、独立复核、两个 Worker 的可靠执行、模型费用管理和运行诊断；业务审查、CodeQL、增量复审及跨机器多租户属于第 13–24 周扩展范围。工时假设与版本安排见完整开发计划。

## 当前进度

- **已有实现：** 配置、PostgreSQL 迁移、ZIP 导入、幂等提交、源码工具、Gin HTTP、桌面 Web（清单＋图谱双视图、覆盖分布图）、SSE、WorkerHost、Python 双向 JSONL、共享调用账本、检查点和终态保存；会话内补充重点发起新运行（同重点重复提交复用原运行并关联父运行）。`review run` 与 HTTP 共用 Python 执行路径，`review show` 查询持久记录。
- **已通过端到端验收：** 真实模型三组审查（Python／Go／Java，页面与 CLI 双路径，运行编号见验收记录）均取得 model_concluded 报告，共 12 候选／9 排除／8 未决、12 次调用全部结算（约 6 万 token）；跨文件链路（如 cli.py→render.py→store.py）带行号引用并可回查原文；停止原因、失败记录与用量账本逐项可查。
- **实测边界（S16）：** 凭据环境白名单与快照完整性实测通过；宿主文件、外部网络与资源上限未做 OS 级隔离，已如实登记为已知缺口（V1 架构前提为自有可信 Agent 代码）。
- **待完成：** S35 人工计分（独立身份执行）、浏览器级页面验收与 S36 发布核对；V2 起按开发计划推进独立复核、可靠执行与可观测性。

Go Web 使用 Gin，Python 使用自研 Agent 循环，环境与依赖统一通过 uv 管理。前端使用 React、TypeScript、Vite、Ant Design 与 Ant Design X，面向桌面浏览器。这些技术已确定，具体依赖版本和锁文件随对应开发任务固定。

| 文档 | 内容 |
| --- | --- |
| [HANDOFF.md](HANDOFF.md) | 开发交接：已完成任务、代码地图、环境事实与踩坑记录 |
| [prd.md](prd.md) | 产品目标、用户流程、功能要求、报告与验收条件 |
| [arch.md](arch.md) | 技术选择、uv 环境、目录、进程通信与架构约束 |
| [完整开发计划](docs/outputs/CodeScan-Distributed-完整开发计划.md) | V1–V9 排期，12 周可演示版与 24 周扩展版 |
| [V1 开发规格](docs/specs/V1-单Agent源码审查.md) | 36 个必交步骤、6 个增强步骤（E03–E06 已规划待实施）、接口与逐项运行验收 |
| [DESIGN.md](DESIGN.md)、[开发约定](AGENTS.md) | 桌面界面规范与编码、修改、测试要求 |
| [进度记录](docs/PROGRESS.md) | 当前进展、问题、实际检查与结果 |

## 一次审查怎样执行

1. 用户提交 ZIP 和可选需求。Gin 接收上传，Go 校验压缩包并固定源码，保存文件清单和摘要，形成源码快照。
2. Go 创建运行记录，由 WorkerHost 启动 Python Agent。HTTP 与执行 CLI 使用同一条处理路径。
3. Python 选择要调查的问题、文件和工具。Go 检查读取权限、模型调用资格及剩余次数，执行请求并返回结果。
4. Python 根据取得的源码提交候选、排除项或未决项。Go 检查引用和字段，将报告与结束状态一起保存。
5. Go 保存执行事件后通过 SSE 推送页面。任务按已保存的状态执行，关闭页面后继续；刷新、打开历史、查看引用和下载都读取原记录。

默认分析对象和读取范围均为整个快照。用户可以说明重点、限定分析对象或禁止读取某些文件，系统分别保存这些要求。

V1 使用目录浏览、文本检索和源码阅读；V2 接入 Tree-sitter 官方 Go 绑定与 Semgrep；V6 接入 CodeQL。服务端负责选择和执行分析器，Agent 回读源码后判断线索是否成立。

## 本地运行

### Go 与 Python 的分工

- **Go：** 接收上传，保存会话与源码，管理 Python 进程、任务状态、工具权限、模型请求和报告。
- **Python 在线 Agent：** 从 V1 起选择调查问题、阅读代码、组织模型输入并提交判断；V2 增加角色协作与独立复核，V5 增加业务问答。
- **进程通信：** Go 与 Python 双向发送 JSONL 消息，交换工具结果、模型回复、进度、检查点和报告。检查点保存当前问题、引用和待办操作，供查询及后续恢复使用。
- **Python 独立评测：** V2 提供评测入口，通过公开 CLI／HTTP 提交任务和读取报告。人工标签单独保存，只供报告评分使用。

在线 Agent 与独立评测分别使用 uv 项目和环境，提交 `pyproject.toml`、`uv.lock` 与 `.python-version`。开发和构建时按锁文件准备依赖；WorkerHost 使用固定解释器与包入口，执行任务期间不安装依赖。目录与命令约定见 [arch.md](arch.md)。

Python 内部由 `BaseAgent` 管理调查循环与上下文，`ScanPipeline` 组织阶段输入输出，`ToolDispatcher` 将工具请求交给 Go，`LLMClient` 将模型请求交给 Go。工具返回快照、文件、行号、内容摘要及截断信息，供调查和报告引用使用。

该分工参考 AIG 的 Skill Scan，版本和源码位置见完整计划第 2、4 节。Gin 组织上传、查询和事件接口；自研 Agent 循环便于直接实现调查策略与证据判断；Go 同时提供生产页面与 API，便于个人部署。V1 按规格中的 S01–S36 逐步取得真实结果；T、W、P 编号标明源码与报告、Web、Python 进程及通信的检查范围。技术续审和集中用量展示通过 E01、E02 独立验收；标题体系、审查预设、状态过滤与会话置顶规划为 E03–E06。

### 当前可用的 Go 命令

以下命令可用于当前已有的 Go 实现。

使用 go.mod 指定的 Go 工具链和 PostgreSQL 18。推荐在仓库根目录运行。将 config.example.json 的配置填写到本地 config.json；Docker Compose 从本地 .env 读取 POSTGRES_PASSWORD，示例见 .env.example。已有配置应保留。数据库账号、密码和连接串须一致。

~~~sh
go run ./cmd/minisca help
docker compose up -d postgres
go run ./cmd/minisca db migrate
go run ./cmd/minisca task create --zip <授权源码包路径> --goal "核对错误处理"
go run ./cmd/minisca task list
go run ./cmd/minisca task show <任务编号>
go run ./cmd/minisca serve            # 启动本地 Web（默认 127.0.0.1:8080），查询已保存会话
~~~

### 启动桌面 Web

在仓库根目录打开 PowerShell。缺少 `config.json` 和 `.env` 时，分别从 `config.example.json` 和 `.env.example` 创建并填写；保留已有配置。

**开发模式，终端 A：**

~~~powershell
docker compose up -d postgres
go run ./cmd/minisca db migrate
go run ./cmd/minisca serve
~~~

**开发模式，终端 B：**

~~~powershell
cd web
npm ci
npm run dev
~~~

浏览器打开 `http://localhost:5173`，以终端实际输出的地址为准。Go 默认监听 `127.0.0.1:8080`，Vite 的 `/api` 默认转发到该地址。

8080 已被其他程序占用时，终端 A 改用 `go run ./cmd/minisca serve --addr 127.0.0.1:8018`。终端 B 在 `npm run dev` 前执行：

~~~powershell
$env:MINISCA_DEV_API = 'http://127.0.0.1:8018'
npm run dev
~~~

`MINISCA_DEV_API` 只控制 Vite 开发代理，不进入浏览器代码。改用其他 Go 端口时，两处地址使用相同端口。

**生产页面：** 在仓库根目录执行：

~~~powershell
cd web
npm ci
npm run build
cd ..
go run ./cmd/minisca serve
~~~

浏览器打开 `http://127.0.0.1:8080`。Go 同时提供 `web/dist` 页面和 API，部署时保留这份构建目录。端口被占用时给 `serve` 指定可用地址，并打开对应地址。

配置文件可通过 MINISCA_CONFIG 指定，数据库连接可通过 MINISCA_PG_DSN 指定。模型连接读取 MINISCA_BASE_URL、MINISCA_API_KEY 和 MINISCA_MODEL。`go run ./cmd/minisca llm test` 检查模型连接，会产生真实模型调用。

### 单 Agent 审查入口

`go run ./cmd/minisca review run --task <任务编号> --prompt "核对调用关系与已有保护"` 经 Go WorkerHost 启动 Python 调查，`--prompt` 可省略。每次模型调用进入 model_calls 账本并结算 token 用量，不做次数限制。公开源码范围限制继续生效。

`serve` 为页面提交使用同一登记与发送路径。两种执行入口遵守同一实例锁，同一时刻只有一个执行实例（常驻 serve 持锁时 CLI 会排队等待）。通过 `go run ./cmd/minisca review show <运行编号>` 查询已保存结果，不启动 Python 或发送模型请求。页面内发送补充重点会在同一快照上创建新运行：同一重点重复提交复用原运行，新重点关联父运行。

## 开发与验证

- internal/app 提供导入与快照查询的共用处理；internal/config、internal/llm、internal/store、internal/workspace 分别管理配置、模型通信、持久化和快照导入。cmd/minisca 提供命令行入口。
- 在仓库根目录运行 `make check`，检查自有 Go 格式、静态检查和测试，编译检查 Python，检查前端类型，并确认计划文件存在。Go 范围仅为 `cmd` 与 `internal`，Python 为 `agent/src`，前端为 `web`，不执行导入项目或参考仓库中的测试。数据库测试使用 MINISCA_TEST_PG_DSN 指定的专用 PostgreSQL 18 测试库，未设置时跳过。
- 默认测试使用真实文件、ZIP、校验器和专用数据库，不发送供应商请求。模型测试覆盖无效地址、请求取消与已过期上下文；供应商回复、用量和审查质量按授权模型验收另行检查。
- 前端检查在 `web/` 执行 `npm ci`、`npm run typecheck` 和 `npm run build`。Python 与协议检查命令随对应任务交付，检查范围限于 MiniSCA 自有目录。V1 验收保存真实进程、通信消息、权限拒绝、异常退出和模型请求编号；文档、构建与完整流程验收分别记录。
- docs/work 保存参考材料。CloudBuy 留作独立评测，人工标签与参考答案保存在 Agent 无权读取的位置。发布成果附真实运行记录。

V2 起固定规则扫描、单 Agent、独立复核三组，两个 Agent 组使用相同源码、工具、模型和总预算。质量记录包含查准率、完整预设问题清单的召回率、错误、遗漏、未决、费用与人工时间；性能记录分别计量排队、准入、工具、数据库、模型和事件。后续实验另外确认范围与预算，所有成绩关联实际输入及运行编号。
