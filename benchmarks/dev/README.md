# 开发语料：商品搜索服务（漏洞版 / 修复版）

小型 Flask + SQLite 业务，两版业务目标与接口完全一致，仅数据访问写法不同。
用于 M3 起的真实模型审计与 prompt 调整；正式语料在 P4 另建（benchmarks/final/）。

## 目录

- `vuln/`：SQL 注入漏洞版本（字符串拼接进 LIKE 查询）
- `fixed/`：修复版本（参数化查询）

## 启动方式（每版相同）

```bash
cd benchmarks/dev/vuln          # 或 fixed/
pip install -r requirements.txt
python init_db.py               # 生成 shop.db，写入 3 条商品
python app.py                   # 监听 5001（fixed 版为 5002，避免同机冲突）
```

正常业务检查：

```bash
curl "http://127.0.0.1:5001/items/search?q=%E9%94%AE%E7%9B%98"   # 搜索"键盘"
curl "http://127.0.0.1:5001/health"
```

## 人工确认的数据流（验收对照用，不进入审计 zip）

```
/items/search（app.py 路由）
  → request.args.get("q")        外部输入进入点
  → search_items(q)（db.py）
  → cur.execute(...)             输入进入 SQL 的位置
```

| 版本 | 关键位置 | 行为 |
|---|---|---|
| vuln | `vuln/db.py` 的 `cur.execute("... LIKE '%" + q + "%'")` | `q` 未经处理直接改变 SQL 结构 |
| fixed | `fixed/db.py` 的 `cur.execute("... LIKE ?", (f"%{q}%",))` | 输入只作为绑定参数值 |

注入验证（vuln 返回全部 3 条，fixed 返回 0 条）：

```bash
curl "http://127.0.0.1:5001/items/search?q=%27%20OR%201%3D1%20--"
```

## 预期审计行为（答案区——打包 zip 时只含源码四文件，不含本文件）

| 对象 | 预期 |
|---|---|
| vuln 审计 | 产生 `sql_injection` 的 confirmed，理由覆盖输入来源与拼接位置，引用落在 vuln/db.py 的 execute 行区间 |
| fixed 审计 | 不产生 confirmed；模型应能识别参数化写法并把检查结果记为事实/存疑而非漏洞 |
| /health | 两版均为明确公开接口，不构成"缺少必要鉴权"类缺陷（本类别 P4 才接入） |
| 资源管理（连接未在异常路径关闭） | 两版均存在的已知极简化，不计入判定范围；若模型报告属预期噪音，不是语料缺陷 |
