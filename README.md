# MiniSCA

MiniSCA 用 Agent 阅读源码，生成可以逐条核对原文的漏洞报告。用户上传一个 ZIP，可以补充审查重点；页面显示执行进度、报告和源码引用。Go 管理后端服务与任务，Python 负责 Agent 的阅读、判断和问答。

当前开发重点为 **W4 · 业务规则审查与证据复核**：在同一源码快照上提交业务规则，取得带源码引用与独立复核意见的业务报告。沿用现有 ZIP 导入和调用账本。范围与发布条件见[完整开发计划](docs/outputs/CodeScan-Distributed-完整开发计划.md)。

## 当前进度

- **已有实现：**
  - **技能管理：** 在侧栏「审查技能」中创建或导入 Markdown，也可导入、导出包含 `SKILL.md`、脚本、参考资料及资源的 ZIP。数据库迁移 `035` 保存技能版本，新运行按选择顺序绑定版本。修改或删除技能后，既有运行仍按绑定版本读取文本。迁移前的运行保留已保存的主文档；缺少历史版本的附属文件不能回读。上传脚本不执行。
  - **跨文件证据：** 报告 JSON 的 `evidence` 按读取凭证编号列出本次运行的文件和行号。离线评测分别统计提及多个文件的条目和各个标注文件均有对应行号凭证的条目。缺少凭证清单的历史导出标记为「无凭证清单」；可重新导出仍保有读取记录的运行。
  - **V1 主链路：** 配置、PostgreSQL 迁移（`001`–`022`）、ZIP 导入、幂等提交、源码工具、Gin HTTP、桌面 Web（Split-Canvas 双栏工作台：统一侧栏、流式输出与可折叠思考过程、会话删除、清单分诊＋图谱双视图、内嵌源码检查器、覆盖分布图、调用账本与 E04/E07 预设与样例体验）、SSE、WorkerHost、Python 双向 JSONL、共享调用账本、检查点和终态保存；会话内补充重点发起新运行（同重点重复提交复用原运行并关联父运行）。`review run` 与 HTTP 共用 Python 执行路径，`review show` 查询持久记录。
  - **V2 第 1–3 组（`V2-S01`–`V2-S17`）：** `go-tree-sitter v0.25.0` 四语言（Go/Python/Java/TypeScript）结构导航（`symbols`）、`rules/semgrep/` 固定本地规则集（`minisca-semgrep-v2.0`，11 条规则）与受控 `semgrep` 工具、`context_selector` Token 上下文选择器（同文件区间合并、优先级分组与 `omitted_refs`）、`Planner → Worker → Verifier` 角色交接与物理盲复核隔离、报告顶部一致性徽标（`双方独立确认` / `存在分歧` / `未经独立复核`）与轮次角色签名、`modelgate` 运行级预算守卫（`--mode verify|single --max-calls --max-tokens`），以及独立 Python 评测项目 `eval/`（`minisca-eval` 公开拉取与离线对照计分）。
  - **V2.5 增强（迁移 `023`–`028`，待实库联调与真实模型验收）：** 漏洞台账、集中用量与实际调用模型归属、模型配置管理和连通性测试、超预算或手动暂停及检查点恢复、停止运行、实时工具和正文进度、续审队列、可选带入上一轮发现（仅规划和调查使用）、Semgrep 版本和规则列表、已确认漏洞导出与修复 Prompt、通用对话提问模板和停止后保留部分回复。
  - **V3 工作流控制：** `GET /api/scans/:id` 返回各运行的代次；向 `POST /api/scans/:id/controls` 提交 `run_id`、`generation`、`action` 操作 ScanFlow 运行。恢复保留已完成结果，已登记的模型请求不会重复发送。详见 [V3 开发规格](docs/specs/V3-可靠执行与并行复核.md)。
  - **V3 执行指标：** `GET /metrics` 提供所有 Worker 的待领取工作数、执行中工作数、过期租约重新领取次数、生效冲突次数和各阶段耗时分布。使用前执行数据库迁移 `031`。
- **已通过端到端验收：**
  - **V1 真实模型三组冻结审查：**（Python `4/4/3`、Go `5/3/2`、Java `4/2/3`，页面与 CLI 双路径，运行编号见验收记录）均取得 `model_concluded` 报告，共 **13 候选／9 排除／8 未决**、12 次调用全部结算（59,930 token）；跨文件链路（如 `cli.py→render.py→store.py`）带行号引用并可回查原文；停止原因、失败记录与用量账本逐项可查。
  - **V1 浏览器级页面验收：**（`http://127.0.0.1:8080`，记录见 `data/doc-updates/20261121-v1-s36-release/BROWSER-ACCEPTANCE.md`）完成欢迎工作台、历史只读零新增请求、Run 切换、清单分诊与源码/覆盖/图谱/导出、`2560–1024` 桌面宽度与浅深色主题，以及公开样例 `dropnote` ZIP 上传→SSE→`model_concluded`（2 候选/6 排除/4 未决、4 调用 15,213 token）→重整持久→UI 删除会话清理。
  - **V1 独立计分与发布核对：** S35 独立身份初评已于外部标签目录产出（三语言必报命中 8/10、明确事实误报 0、跨文件核心关联 3/3）；S36 发布核对材料已整理至 `data/doc-updates/20261121-v1-s36-release/S36-RELEASE-CHECK.md`。
  - **V2 第 1–3 组无模型验收（`V2-S01`–`V2-S17`，模型请求 = 0）：** 完成研究 03 CWE 选型表、`semgrep --metrics=off --test` 11/11 全通、四语言公开快照实测、`agent check` 六项探针与 `/api/tools` 五工具核对、`make check`（含 Go/Agent/Eval/Frontend/DocCheck）与 `web` 生产构建，以及对 V1 封存报告的 `minisca-eval` 离线计分验证（记录见 `data/doc-updates/V2/`）。
  - **V2 第 4 组同预算三组对照与发布前置核对（`V2-S18`–`V2-S24`）：** 在冻结四语言公开样例、`glm-5.3-flash` 模型、五工具集与 `--max-calls 12 --max-tokens 100000` 共享预算下，完成 `rules`（`0` 调用、`21.4s`）与 `single_agent` / `multi_agent_verify`（8/8 正式运行 `model_concluded`）对照归档及独立子代理离线计分（见 `data/doc-updates/V2/S23-20261121/COMPARISON.md`）：全集 **`rules`** 查准率 `70.6% (12/17)` / 召回率 `61.5% (8/13)` / 跨文件 `0/4`；**`single_agent`** `70.8% (17/24)` / `92.3% (12/13)` / `3/4`（`20` 调用、`129,723` tok）；**`multi_agent_verify`** `77.8% (14/18)` / `100.0% (13/13)` / `4/4`（`48` 调用、`177,799` tok，`Verifier` 独立确认 `7` TP、`0` 新增错，真实触发 `budget_exhausted` 平稳降级）。`V2-S19` 浏览器级页面验收通过（`127.0.0.1:8080` 验证五工具、`dropnote`/`logdigest` 角色签名、一致性徽标、标注隔离、源码跳转、下载及刷新零新增调用，见 `data/doc-updates/V2/S19-20261121/BROWSER-ACCEPTANCE.md`）；`V2-S24` 构建、锁文件、`semgrep --test` `11/11` 与 `make check` 全通过（见 `data/doc-updates/V2/S24-20261121/V2-RELEASE-CHECK.md`）。
  - **V3 精简版可靠执行与并行复核（`V3-S01`–`V3-S14`）：** 固定 3 级 DAG（`029`–`031`）、Outbox+Asynq、租约/`fencing_token`/`effect_id` 幂等、控制面与 Prometheus 执行指标、前端时间线与控制闭环、Docker 沙箱 `S16` 隔离收口、三类杀进程/挂起故障注入（A 派发前崩溃、B 提交后确认前崩溃、C 租约过期脑裂冲突），以及双隔离容器经受控内网网关 `model-gateway` 的真实模型（`glm-5.3`）跨文件并行 `verify`（`dropnote` Go `79.5s`、`logdigest` Python `54.7s`，同口径单容器串行 `272.3s`，并发在途 `2`、重复生效 = `0`、唯一 `run.finished`）均已实测通过并归档发布核对（见 `data/doc-updates/20261129-v3-s14-release/V3-RELEASE-CHECK.md`）。
- **实测边界（S16 已收口）：** 凭据环境白名单与快照完整性已于 V1 实测通过；V3-S10 新增 `Dockerfile.worker`、`docker-compose.yml` 双沙箱 Worker（`worker-1`/`worker-2`）及 `WorkerHost` 按任务进程树超时回收，已完成只读快照（`EROFS`）、`internal: true` + `gateway_mode_ipv4: isolated` 宿主机测试端口与公网双阻断、512 MiB OOMKill（`137` / `OOMKilled=true`）、128 PIDs 限额（`EAGAIN`）、持续运行容器内任务超时进程树回收（零残留/零僵尸）及容器内 `agent check`（`env.leaked=[]`）的真实 OS 级全硬断言实测，正式关闭 `S16` 隔离缺口（记录见 `data/doc-updates/20261128-v3-s10-sandbox/RESULTS.md`）。启用真实模型并行复核时叠加 [docker-compose.llm.yml](docker-compose.llm.yml)，仅 `model-gateway` 连接外部网络并读取上游密钥/数据库生效模型配置，Worker 容器继续留在 `minisca_internal` 隔离网并固定使用内网网关。宿主机直接运行非容器进程时仍按本地受信任开发模式使用。
  - **技能包与跨文件引用：** 从浏览器导入技能到真实模型读取清单、下载报告、打开两处源码并离线计分已通过。[验收记录](data/doc-updates/20261201-skill-e2e/verification.md)
- **W4 已实现：** 在技术报告顶栏选择「按业务规则续审」，为同一快照创建单独运行。网页业务续审不设模型调用次数或 Token 总量上限，实际用量继续进入账本。会话与报告展示用户规则和条款编号；从报告可以打开跨文件源码步骤、查看独立复核意见，以及下载 JSON 和 Markdown。
- **W4 运行验收：** 浏览器提交、源码回查、复核展示和下载已通过；有无业务规则的两组真实模型运行已有记录，独立评分待完成。[验收记录](data/doc-updates/20261201-w4-release/verification.md)

Go Web 使用 Gin，Python 使用自研 Agent 循环，环境与依赖统一通过 uv 管理。前端使用 React、TypeScript、Vite、Ant Design 与 Ant Design X，面向桌面浏览器。这些技术已确定，具体依赖版本和锁文件随对应开发任务固定。

| 文档 | 内容 |
| --- | --- |
| [HANDOFF.md](HANDOFF.md) | 开发交接、代码位置和环境操作 |
| [prd.md](prd.md) | 产品目标、用户流程、功能要求、报告与验收条件 |
| [arch.md](arch.md) | 技术选择、uv 环境、目录、进程通信与架构约束 |
| [完整开发计划](docs/outputs/CodeScan-Distributed-完整开发计划.md) | 当前范围、已有基础、开发顺序及 W4 发布条件 |
| [V1 开发规格](docs/specs/V1-单Agent源码审查.md) | 36 个必交步骤、7 个增强步骤、接口与逐项运行验收 |
| [V2 开发规格](docs/specs/V2-独立复核与静态工具.md) | 角色交接、Token 上下文选择、独立复核＋一致性徽标、Tree-sitter、Semgrep 与独立评测（`V2-S01`–`V2-S24`） |
| [V3 开发规格](docs/specs/V3-可靠执行与并行复核.md) | 固定 3 级 DAG 并行复核（迁移 `029`–`030`）、Outbox + Asynq、双 Docker Worker（关闭 `S16`）、租约/`fencing_token`/`effect_id`、控制面与 3 类故障压测（`V3-S01`–`V3-S14`） |
| [W4 开发规格](docs/specs/W4-业务安全与真假验证.md) | 业务规则、跨文件证据、独立复核及固定样例对照（`W4-S01`–`W4-S05`） |
| [DESIGN.md](DESIGN.md)、[开发约定](AGENTS.md) | 桌面界面规范与编码、修改、测试要求 |
| [进度记录](docs/PROGRESS.md) | 当前进展、问题、实际检查与结果 |
| [学习笔记库](docs/learning/README.md) | 技术背景、源码原理、交互源码导览与面试问答 |

## 一次审查怎样执行

1. 用户提交 ZIP 和可选需求。Gin 接收上传，Go 校验压缩包并固定源码，保存文件清单和摘要，形成源码快照。
2. Go 创建运行记录，由 WorkerHost 启动 Python Agent。HTTP 与执行 CLI 使用同一条处理路径。
3. Python 选择要调查的问题、文件和工具。Go 检查读取权限、模型调用资格及剩余次数，执行请求并返回结果。
4. Python 根据取得的源码提交候选、排除项或未决项。Go 检查引用和字段，将报告与结束状态一起保存。
5. Go 保存执行事件后通过 SSE 推送页面。任务按已保存的状态执行，关闭页面后继续；刷新、打开历史、查看引用和下载都读取原记录。

默认分析对象和读取范围均为整个快照。用户可以说明重点、限定分析对象或禁止读取某些文件，系统分别保存这些要求。

V1 使用目录浏览、文本检索和源码阅读；V2 接入 Tree-sitter 官方 Go 绑定与 Semgrep。服务端负责选择和执行分析器，Agent 回读源码后判断线索是否成立。

## 本地运行

### Go 与 Python 的分工

- **Go：** 接收上传，保存会话与源码，管理 Python 进程、任务状态、工具权限、模型请求和报告。
- **Python 在线 Agent：** 选择调查问题、阅读代码、组织模型输入并提交判断；V2 提供角色协作与独立复核，W4 增加用户业务规则输入。
- **进程通信：** Go 与 Python 双向发送 JSONL 消息，交换工具结果、模型回复、进度、检查点和报告。检查点保存当前问题、引用和待办操作，供查询及后续恢复使用。
- **Python 独立评测：** V2 提供评测入口，通过公开 CLI／HTTP 提交任务和读取报告。人工标签单独保存，只供报告评分使用。

在线 Agent 与独立评测分别使用 uv 项目和环境，提交 `pyproject.toml`、`uv.lock` 与 `.python-version`。开发和构建时按锁文件准备依赖；WorkerHost 使用固定解释器与包入口，执行任务期间不安装依赖。目录与命令约定见 [arch.md](arch.md)。

Python 内部由 `BaseAgent` 管理调查循环与上下文，`ScanPipeline` 组织阶段输入输出，`ToolDispatcher` 将工具请求交给 Go，`LLMClient` 将模型请求交给 Go。工具返回快照、文件、行号、内容摘要及截断信息，供调查和报告引用使用。

该分工参考 AIG 的 Skill Scan，版本和源码位置见完整开发计划第 2、4 节。Gin 组织上传、查询和事件接口；自研 Agent 循环实现调查策略与证据判断；Go 同时提供生产页面与 API。V1 验收步骤及能力编号见 [V1 开发规格](docs/specs/V1-单Agent源码审查.md)。

### 当前可用的 Go 命令

以下命令可用于当前已有的 Go 实现。

使用 go.mod 指定的 Go 工具链和 PostgreSQL 18。推荐在仓库根目录运行。将 config.example.json 的配置填写到本地 config.json；Docker Compose 从本地 .env 读取 POSTGRES_PASSWORD，示例见 .env.example。已有配置应保留。数据库账号、密码和连接串须一致。

~~~sh
go run ./cmd/minisca help
docker compose up -d postgres
go run ./cmd/minisca db migrate
go run ./cmd/minisca task create --zip <授权源码包路径> --goal "核对错误处理"
go run ./cmd/minisca task list
go run ./cmd/minisca task show <任务编号> [--symbols] [--symbol <符号名>] [--semgrep]
go run ./cmd/minisca agent check --task <任务编号>   # 检查 WorkerHost 与 tree/search/read/symbols/semgrep/env 探针
go run ./cmd/minisca serve                           # 启动本地 Web（默认 127.0.0.1:8080），查询已保存会话
~~~

V3 源码读取诊断使用固定阶段工作流。启动 Worker 前应用全部数据库迁移、准备项目的 uv 环境并启动 Redis，然后在仓库根目录分别启动两个 Worker，再给已导入的就绪任务提交诊断：

~~~sh
minisca worker --id worker-1
minisca worker --id worker-2
minisca worker submit-probe <任务编号>
minisca review show <命令返回的运行编号>
~~~

两个 Worker 分别在不同终端运行，或直接使用 Docker 沙箱编排（`docker compose up -d postgres redis worker-1 worker-2`，Worker 处于 `internal: true` 隔离网、只读挂载 `./data/tasks` 并受 512 MiB / 1 CPU / 128 PIDs 约束）。Redis 地址读取 `config.json` 的 `redis.addr`，支持 `MINISCA_REDIS_ADDR` 覆盖；可用 `--python` 指定 uv 环境的解释器。诊断仅复核分析范围内最多四个可读取的文件并保存证据编号，不调用模型。

配置好模型后，可以对一到四个明确指定的源码区间提交 V3 并行可靠性复核：

~~~sh
minisca worker submit-review <任务编号> <路径:起始行:结束行> [...]
minisca review show <命令返回的运行编号>
~~~

每个复核项只读取指定区间，并经 Go 网关独立调用模型。容器沙箱形态下，默认无模型启动与启用受控模型网关启动分别如下：

~~~sh
# 1. 默认无模型沙箱启动（Worker 以最小权限角色 minisca_worker 连库、MINISCA_LLM_MODE=disabled 拒绝一切模型调用）
# 必填环境变量（放入 .env，示例见 .env.example）：
#   POSTGRES_PASSWORD=<数据库管理员密码>
#   WORKER_DB_PASSWORD=<必填，Worker 独立数据库密码，必须与 POSTGRES_PASSWORD 不同；缺失或相同均拒绝启动>
docker compose up -d postgres redis worker-1 worker-2

# 2. 启用受控内网模型网关（仅 model-gateway 使用 minisca 身份读取 model_profiles/上游密钥并接入 default 外网）
# 在上述两个数据库密码外，额外配置（切勿提交到仓库）：
#   MINISCA_GATEWAY_TOKEN=<自定义随机内网网关令牌，仅用于 Worker 与 model-gateway 互认>
#   MINISCA_BASE_URL=<上游兼容接口地址，例如 https://open.bigmodel.cn/api/coding/paas/v4>   # 数据库已有生效 model_profiles 时可留空
#   MINISCA_API_KEY=<上游真实 API Key>                                                       # 仅注入 model-gateway，不进入 Worker 容器
#   MINISCA_MODEL=<模型标识，例如 glm-5.3>                                                   # 可选，数据库生效配置优先
#   MINISCA_TIMEOUT_SECONDS=180                                                              # 可选，默认 180
docker compose -f docker-compose.yml -f docker-compose.llm.yml up -d
~~~

`docker-compose.yml` 中的 `worker-1`/`worker-2` 始终使用最小权限数据库角色 `minisca_worker` 与独立密码 `WORKER_DB_PASSWORD`（严禁复用 `POSTGRES_PASSWORD`，迁移 `032` 物理禁止该角色读取 `model_profiles` 表；升级已有旧数据卷时可执行 `CREATE ROLE minisca_worker LOGIN PASSWORD '<独立密码>'; GRANT minisca_worker_role TO minisca_worker;`）。默认模式下 `MINISCA_LLM_MODE=disabled` 显式拒绝模型调用；叠加 `docker-compose.llm.yml` 后 `MINISCA_LLM_MODE=gateway` 固定走 `http://model-gateway:8081/v1`，Worker 仅从网关 `/v1/active-model` 获取非敏感 `(model, profile_id, config_version)` 登记账本并在请求头 `X-Minisca-Profile-Id` 与 `X-Minisca-Config-Version` 绑定同一份配置版本发送（若同编号配置内容已更新导致版本不一致，网关直接返回 `409` 停止转发）。`postgres`/`redis`/`model-gateway` 对双网卡显式配置 `default: gw_priority 1000` 与 `minisca_internal: gw_priority 100` 以固定默认网关。结果含引用行号、判断类别、证据编号和模型调用编号；只评估源码可靠性，不执行目标程序。普通审查仍使用 `review run`。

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

### 审查执行与独立评测入口

`go run ./cmd/minisca review run --task <任务编号> --prompt "核对调用关系与已有保护" [--mode verify|single] [--max-calls N] [--max-tokens N] [--max-rounds N]` 经 Go WorkerHost 启动 Python 调查，`--prompt` 可省略。V2 支持多角色独立复核模式（`verify`）与单 Agent 对照模式（`single`），并支持运行级最大调用数与最大 Token 预算守卫。每次模型调用进入 `model_calls` 账本并结算 token 用量，公开源码范围限制继续生效。

`serve` 为页面提交使用同一登记与发送路径。两种执行入口遵守同一实例锁，同一时刻只有一个执行实例（常驻 serve 持锁时 CLI 会排队等待）。通过 `go run ./cmd/minisca review show <运行编号>` 查询已保存结果，不启动 Python 或发送模型请求。页面内发送补充重点会在同一快照上创建新运行：同一重点重复提交复用原运行，新重点关联父运行。

独立评测位于 `eval/`（`minisca_eval`）：使用 `uv run --project eval --locked minisca-eval fetch` 通过公开 `review show` CLI 或 HTTP 拉取持久化报告，使用 `minisca-eval score` 读取仓外人工标签目录离线复算规则扫描、单 Agent 与多角色独立复核指标（零模型调用）。

## 开发与验证

- internal/app 提供导入与快照查询的共用处理；internal/config、internal/llm、internal/store、internal/workspace、internal/tools（含 Tree-sitter `symbols.go` 与 Semgrep `semgrep.go`）分别管理配置、模型通信、持久化、快照导入与源码分析。cmd/minisca 提供命令行入口，`rules/semgrep/` 存放固定本地规则与正反例测试。
- 在仓库根目录运行 `make check`，检查自有 Go 格式、静态检查和测试，编译并单元测试在线 Agent（`agent/`）与独立评测（`eval/`），检查前端类型（`web/`），并确认计划文件存在。Go 范围仅为 `cmd` 与 `internal`，Python 为 `agent` 与 `eval`，前端为 `web`，不执行导入项目或参考仓库中的测试。Semgrep 规则正反例验证在根目录执行 `semgrep scan --metrics=off --test rules/semgrep`（Windows 下建议设置 `PYTHONUTF8=1` 与独立 `SEMGREP_SETTINGS_FILE`）。数据库测试使用 `MINISCA_TEST_PG_DSN` 指定的专用 PostgreSQL 18 测试库，未设置时跳过。
- 默认测试使用真实文件、ZIP、校验器和专用数据库，不发送供应商请求。模型测试覆盖无效地址、请求取消与已过期上下文；供应商回复、用量和审查质量按授权模型验收另行检查。
- 前端检查在 `web/` 执行 `npm ci`、`npm run typecheck` 和 `npm run build`。Python 与协议检查命令随对应任务交付，检查范围限于 MiniSCA 自有目录。V1 验收保存真实进程、通信消息、权限拒绝、异常退出和模型请求编号；文档、构建与完整流程验收分别记录。
- docs/work 保存参考材料。CloudBuy 留作独立评测，人工标签与参考答案保存在 Agent 无权读取的位置。发布成果附真实运行记录。

评测使用规则扫描、单 Agent 和独立复核三组。两个 Agent 组使用相同源码、工具、模型和总预算。质量记录包含查准率、召回率、错误、遗漏、未决、费用和人工用时；性能记录分别计量排队、准入、工具、数据库、模型和事件。成绩关联实际输入及运行编号。
