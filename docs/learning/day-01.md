# Day-01 学习记录：P0 运行条件与真实调用

日期：2026-11-07。对应单元：M0（项目开发文档 §4.1）。实际用时：待填写。

协作模式自本日起调整：学习者主导架构设计、技术方案裁决与代码质量把关，AI 负责实现与
讲解（见协作规范"角色分工"）。

## 1. 要解决的问题与设计决策

P0 收尾三件事：区分 usage 已知/未知、独立错误配置的真实请求、PostgreSQL 连接证据。

| 决策点 | 可选项 | 裁决 | 理由 |
|---|---|---|---|
| usage 表示 | A. `Reply.Usage *Usage`（nil=未知）/ B. `UsageKnown bool` / C. 推迟 P1 | A | nil 与"对象存在但为 0"语义分明；P1 落库时 usage_status 由 nil 推导；无冗余布尔字段 |
| usage 对象存在即 known | 逐字段 `*int` 探测 vs 对象级探测 | 对象级 | MVP-09 只要求区分"对象缺失"与"显式零"；逐字段探测复杂度不值 |
| DB 连接证据形式 | psql 外部命令 vs 提前写 `db check` 引入 pgx | psql 外部命令 | P0 验证运行条件即可；Go 层连接是 M1 首项任务 |

## 2. 数据怎样流动、出错时怎样结束

- 成功路径：服务端 JSON → `chatResponse.Usage *Usage`（解析层区分有无对象）→ `Reply.Usage`
  → CLI 打印 known/unknown；P1 起由同一字段推导 `usage_status` 存库。
- 网络层错误（DNS/拒绝/超时/取消）：包装为普通 error，`errors.Is` 可判
  `context.DeadlineExceeded`；不会走到 usage 分支，天然不会伪造数值。
- 服务端拒绝（HTTP 4xx/5xx）：分类为 `*llm.APIError`，`errors.As` 识别；错误消息优先取
  响应体 `error.message`，非 JSON 错误页退化为截断原文。

## 3. 实际修改的文件

| 文件 | 内容 | 关键理由 |
|---|---|---|
| `internal/llm/client.go` | 新增 `Usage` 类型；`Reply`/`chatResponse` 的 usage 改为指针 | 指针是区分 JSON"缺失/显式零"的标准解法 |
| `cmd/minisca/main.go` | `llm test` 输出区分 usage known/unknown | 验收要求"缺少 usage 时记录为未知"可见 |
| `internal/llm/client_test.go` | 新增 `TestChatUsage`、`TestChatAPIError` | 固定三态语义与错误分类，防止回归 |
| `docs/COLLABORATION.md` | 角色分工、单元流程第 4 步、提示分级适用范围 | 文档与实际协作方式一致 |
| `docs/PROJECT_DEVELOPMENT.md` | §1.1 表述、§2.1 llm 行、§4.1 Day-1 段 | 状态同步，doccheck 通过 |
| `data/acceptance/p0/` | 5 份验收记录 | P0 证据：成功调用、401、psql、单测 |

## 4. 验证命令与证据位置

- `make check`（gofmt / go vet / go test / doccheck）全绿。
- `go run ./cmd/minisca llm test`：glm-5.3-flash，2.409s，usage 18/76 known，exit 0。
- `MINISCA_API_KEY=<无效值> go run ./cmd/minisca llm test`：HTTP 401 明确错误，exit 1。
- `psql <dsn> -t -c "select version();"`：PostgreSQL 18.1，`minisca` 库。
- 证据文件：`data/acceptance/p0/`（README 为索引）。

## 5. 理解检查（待学习者填写——红线项）

1. `chatResponse.Usage` 为什么必须是指针？`Reply` 为什么跟着用指针？

nil 与"对象存在但为 0"语义分明；JSON 反序列化时“字段缺失”和“显式为 0”都会变成零值，这是 Go 处理协议的经典坑。指针是标准解法：对象在→非 nil，对象不在→nil。P1 落库时 usage_status 直接由 nil 推导，不需要额外布尔字段。

2. 401 走 `APIError`、超时走包装 error，调用方分别用什么手段识别？

出错时（网络/协议错误）根本走不到 usage 分支，天然不会伪造。

3. 为什么"未知 usage 记 0"在费用报告里不可接受？

未知 usage”和“显式零”无法区分


尚未理解的问题：待填写。

## 6. 参考源码对照与取舍

本单元无对照阅读；CodeScan-Artex 的 `server/`（Task 创建与 LLM 测试）、`db/` 对照安排在
P0–P1 完成后进行（项目开发文档 §13）。本单元取舍：未引入任何第三方依赖，usage 语义用
标准库指针解决。
