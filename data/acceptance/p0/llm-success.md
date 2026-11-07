# P0 验收记录：真实模型调用（成功路径）

- 时间：2026-11-07 15:53:09 +08:00
- 命令：`go run ./cmd/minisca llm test`
- 配置：config.json（base_url=open.bigmodel.cn，api_key=<已脱敏>，model=glm-5.3-flash）
- 目的：P0 验收第 1 项——真实模型调用返回内容、耗时和 usage。

## 输出

```
模型:   glm-5.3-flash
回复:   OK
耗时:   2.409s
token:  prompt=18 completion=76 (usage: known)
exit_code=0
```

## 结果

- 状态：通过
- usage 状态：known（prompt/completion 均有数值，输出格式已区分 known/unknown）
- 与 Day-0 记录（3.153 秒，usage 18/48）为不同两次真实调用，均保留。
