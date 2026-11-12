# MiniSCA

MiniSCA 是一个用 Go 开发的多语言 Agent 漏洞审查项目，目标是逐条提供带源码依据、可人工核对的漏洞报告。固定的[完整开发计划](docs/outputs/CodeScan-Distributed-完整开发计划.md)规定了 12 周正式版和 24 周扩展版的范围；[开发约定](AGENTS.md)说明自研边界与验收方法。

**已有实现：** 配置加载、模型连通性检查、PostgreSQL 迁移、ZIP 导入、任务查询，以及单 Agent 的 `review run` 与 `review show` 命令。`task show` 校验文件清单摘要；这一步不逐个验证源码文件。

**端到端验收状态：** V1 的真实模型双语言验收尚未完成。已有审查命令不代表五字段漏洞报告和分级收录已经验收。计划中的独立复核、分布式执行和业务续审以完整计划为准。

**V1 待开发：** 聊天式 Web 使用 React、TypeScript、Vite、Ant Design。用户上传一个 ZIP，填写可选需求并发送；默认分析整个快照，在页面查看真实进度、逐条漏洞、源码引用、下载和历史。HTTP、SSE 与 Web 尚未实现，当前可用命令见下文。开发任务与验收条件见 [V1 开发规格](docs/specs/V1-单Agent源码审查.md)。

**静态分析器安排：** V1 使用目录浏览、文本检索和源码阅读；V2 接入 Tree-sitter、Semgrep 与 CodeQL，保留实际覆盖、运行条件与源码核对记录。分析器由服务端管理，用户输入保持为 ZIP 和可选需求。分析器结果须经 Agent 核对，不能直接当作已确认漏洞。

## 本地运行

**语言分工：** Go 负责在线 Agent 和后端。计划从 V2 起提供独立的 Python 评测入口，通过 CLI 或 HTTP 接口比较单 Agent 与多 Agent，后续用于业务背景对照实验。Python 评测程序尚未交付，运行下面的 Go 命令无需安装评测环境。

使用 go.mod 指定的 Go 工具链和 PostgreSQL 18。推荐在仓库根目录运行。将 config.example.json 的配置填写到本地 config.json；Docker Compose 从本地 .env 读取 POSTGRES_PASSWORD，示例见 .env.example。已有配置应保留。数据库账号、密码和连接串须一致。

~~~sh
go run ./cmd/minisca help
docker compose up -d postgres
go run ./cmd/minisca db migrate
go run ./cmd/minisca task create --zip <授权源码包路径> --goal "核对错误处理"
go run ./cmd/minisca task list
go run ./cmd/minisca task show <任务编号>
~~~

配置文件可通过 MINISCA_CONFIG 指定，数据库连接可通过 MINISCA_PG_DSN 指定。模型连接读取 MINISCA_BASE_URL、MINISCA_API_KEY 和 MINISCA_MODEL。配置真实端点后，`go run ./cmd/minisca llm test` 会产生模型调用；本命令只检查连通性。

### 单 Agent 审查入口（已有实现，待端到端验收）

`go run ./cmd/minisca review run --task <任务编号> --allow-file <公开文件路径> --max-calls 4` 使用真实模型，可重复指定 `--allow-file`。通过 `go run ./cmd/minisca review show <运行编号>` 查看本次结果和读取记录。本轮 V1 仅允许公开样例，各次运行、连通性调用和重试合计最多 10 次；单次参数不能代替总预算。

## 开发与验证

- internal/config、internal/llm、internal/store、internal/workspace 分别管理配置、模型通信、持久化和快照导入。cmd/minisca 提供命令行入口。
- 在仓库根目录运行 `make check`，检查代码格式、执行 Go 静态检查和测试，并检查计划文件是否存在。Go 检查仅覆盖 `cmd` 与 `internal`，不执行导入项目或参考仓库中的测试。数据库测试使用 MINISCA_TEST_PG_DSN 指定的专用 PostgreSQL 18 测试库，未设置时跳过。
- docs/work 保存参考材料。正式架构、Agent 角色、CloudBuy 评测与简历证据均以完整计划为准；不把尚未运行的功能写作成果。
