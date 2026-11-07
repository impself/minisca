# P0 验收记录索引

阶段：P0 运行条件与真实调用（项目开发文档 §4.1）。记录时间：2026-11-07，+08:00。

## 验收项与证据对照

| 验收要求 | 证据文件 | 状态 |
|---|---|---|
| 一次真实模型调用返回内容、耗时和 usage | [llm-success.md](llm-success.md) | 通过 |
| 使用独立错误配置执行一次请求并得到明确错误 | [llm-error-config.md](llm-error-config.md) | 通过 |
| 真实 PostgreSQL 能执行连接检查 | [db-connection.md](db-connection.md) | 通过 |
| 缺少 usage 时记录为未知 | [llm-unit-tests.md](llm-unit-tests.md)（单测覆盖）+ 成功调用对照 | 通过 |
| 验证 context 超时能传递到请求 | [llm-unit-tests.md](llm-unit-tests.md) | 通过 |

## 说明

- 成功调用与错误请求均指向真实服务（open.bigmodel.cn），非模拟服务。
- PostgreSQL 连接检查按决策采用 psql 外部命令留证；Go 层（pgx）连接属于 M1 首项任务，
  届时以程序级证据补充。
- `internal/llm/client.go` 的 `Reply.Usage` 为指针：nil 表示服务端未返回 usage 对象
  （未知），与"对象存在但数值为 0"区分；该语义由单测 `TestChatUsage` 固定。
- 本目录提交版本已去除 API key 与数据库密码；命令中的凭据以 `<...>` 占位。
