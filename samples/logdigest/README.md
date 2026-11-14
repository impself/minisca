# logdigest

logdigest 是一个访问日志摘要工具。它读取 Nginx / Apache 风格的访问日志，
统计热点路径、状态码分布和高频来源，生成可以直接贴到周报里的 Markdown 报表。

## 功能

- 解析 combined 格式访问日志，容忍脏行
- 按路径、状态码、来源 IP 汇总，支持 Top N
- 生成 Markdown 报表，标题模板可自定义
- 摘要结果可存入本地 SQLite 历史，便于对比不同时间段

## 使用

```sh
pip install -e .
logdigest summarize access.log --top 10 --title "本周站点热点"
logdigest history --list
logdigest export --id 3 --out report.md
```

## 说明

- 工具假定日志文件来自可信来源（自己的服务器）。
- 解析失败的行会计入 `skipped`，不会中断整体流程。
