# P0 验收记录：internal/llm 单元测试

- 时间：2026-11-07 +08:00
- 命令：`go test ./internal/llm/ -count=1 -v -run 'TestChat'`
- 完整门禁：`make check`（gofmt / go vet / go test / doccheck）全部通过。

## 覆盖内容

| 测试 | 固定的行为 |
|---|---|
| TestChatContextTimeout | 调用方 context deadline 沿 Chat → http.NewRequestWithContext 传到真实 HTTP 请求；超时返回可判定的 context.DeadlineExceeded，且服务端请求 context 同步取消；不被误分类为 APIError |
| TestChatUsage | usage 三态：对象有值→数值原样；对象缺失→Reply.Usage=nil（未知）；对象显式为 0→known 的零 |
| TestChatAPIError | HTTP 401/502 分类为 *llm.APIError；JSON 错误体优先取 error.message；非 JSON 错误页退化为截断原文 |

## 输出摘要

```
--- PASS: TestChatContextTimeout (0.10s)
--- PASS: TestChatUsage (0.00s)
--- PASS: TestChatAPIError (0.00s)
PASS
ok  github.com/impself/minisca/internal/llm
```

## 结果

- 状态：通过
- 说明：单测使用 httptest 本地 HTTP 服务验证协议与传播行为；真实模型与真实数据库的
  端到端证据见本目录其他文件。
