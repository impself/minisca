# P0 验收记录：独立错误配置的真实请求

- 时间：2026-11-07 15:52 +08:00（与成功调用同批执行）
- 命令：`MINISCA_API_KEY=minisca-p0-deliberately-invalid-key go run ./cmd/minisca llm test`
- 目的：P0 验收第 2 项——使用独立错误配置执行一次请求并得到明确错误；
  同时验证 HTTP 4xx 被分类为 APIError 而非网络错误。

## 输出

```
LLM 请求失败 (HTTP 401): 令牌已过期或验证不正确
exit_code=1
```

## 结果

- 状态：通过
- 行为：服务端 401，程序读取响应体 error.message 输出明确原因，退出码 1。
- 环境变量按字段覆盖生效（仅覆盖 api_key，其余沿用 config.json）。
