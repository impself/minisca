# P1 记录：查询命令与开发语料（M1 第三切片）

- 时间：2026-11-07 22:47 +08:00
- 交付：`task list` / `task show` 命令、`store.ListTasks`、`workspace.ReadManifest`、
  Python 开发语料（benchmarks/dev/，漏洞版与修复版）。

## 查询命令验收（真实 PostgreSQL）

```
$ go run ./cmd/minisca task create --zip data/tmp-imports/corpus-vuln.zip --goal "审计商品搜索服务的 SQL 注入（漏洞版语料）"
Task 已创建: id=11 状态=ready 文件数=4 快照摘要=e2441cdc495546a2...
$ go run ./cmd/minisca task create --zip data/tmp-imports/corpus-fixed.zip …
Task 已创建: id=12 状态=ready 文件数=4 快照摘要=8e9ddedffe6de67b...
$ go run ./cmd/minisca task list      # 12 条 Task 全部可查（含此前全部成功/失败记录）
$ go run ./cmd/minisca task show 11   # 状态/目标/摘要/4 文件清单（来自 manifest.json）
```

- MVP-10（退出后重新查询）：每次 `go run` 都是独立进程，列表与详情跨进程持久。
- 语料包条目为根级 `app.py/db.py/init_db.py/requirements.txt`，预期答案文件
  （benchmarks/dev/README.md）不在包内。

## 语料真实运行验证（flask 3.1.3，独立 venv：data/venv-corpus）

| 请求 | vuln(:5001) | fixed(:5002) |
|---|---|---|
| `q=键盘`（正常业务） | 1 条：机械键盘 | 同 |
| `/health` | `{"status":"ok"}` | 同 |
| `q=' OR 1=1 --` | **3 条（全部商品，注入生效）** | **`[]`（参数化阻断）** |

语料构建、启动与业务检查均实际执行（MVP 文档 §11.1 要求）。

## 结果

- 状态：通过（M1 三切片：迁移 / 导入 / 查询+语料 全部完成）
- 待 code-quality 复核与学习者审查后提交。
