# P1 记录：ZIP 安全导入与源码快照（M1 第二切片，MVP-02/03）

- 时间：2026-11-07 22:20–22:35 +08:00
- 决策：导入目录协议选方案 A（行先行 + staging + 原子 rename），按 AI 推荐先行，
  保留学习者审查否决权。
- 交付：`internal/workspace/`（路径规则、受限解压、清单与摘要）、`internal/store/tasks.go`
  （Task 生命周期与状态守卫）、`task create` 命令。

## 端到端验收（真实命令，真实 PostgreSQL）

| 输入（data/tmp-imports/） | 预期 | 实际 | 退出码 |
|---|---|---|---:|
| ok.zip（app.py/db/db.py/requirements.txt） | ready | Task 1 ready，3 文件，摘要 5bd6f32e… | 0 |
| evil-traversal.zip（`../evil.txt`） | failed | Task 2 failed：escapes or dots around | 1 |
| dup-case.zip（`A/x.py`+`a/x.py`） | failed | Task 3 failed：duplicate after case folding | 1 |
| symlink2.zip（Unix 符号链接条目） | failed | Task 7 failed：not a regular file (Lrwxrwxrwx) | 1 |
| oversize.zip（单文件 1MiB+4096B） | failed | Task 5 failed：declares … exceeds limit 1048576 | 1 |
| many.zip（201 条目） | failed | Task 6 failed：more than 200 file entries | 1 |

数据库终态（psql）：id 1、4 为 ready，其余 failed 且 import_error 记录具体原因；
目录终态：仅 data/tasks/1 与 4 存在，全部 failed 任务目录已清理。

## 过程中的两个真实教训（保留记录）

1. **Task 4 是无效测试输入产生的 ready 行**：首次构造 symlink.zip 时未设置
   `create_system=3`，Windows 上 python 默认写 DOS 属性，Go 侧读到的是普通文件，
   程序正确地接受了它。该行保留在库中作为记录。真 Unix 符号链接条目（symlink2.zip）
   被正确拒绝；Go 单测 `TestImportZipRejectsBadEntries/symlink_entry` 用
   `SetMode(fs.ModeSymlink)` 写入的条目同样被拒绝——机制本身有效，是证据输入的问题。
2. **管道掩盖退出码**：`go run … | head` 后 `$?` 取的是 head 的退出码，首轮证据的
   exit=0 无效。重跑时不接管道取证。

## 测试与门禁

- `make check` 全绿（含 gofmt/vet/doccheck）。
- workspace 单测：路径拒绝全集（越界/绝对/反斜杠/精确重复/大小写重复/符号链接）、
  四类限制（实际字节数/声明预检/条目数/zip 本体）、清单确定性与摘要可复算。
- store 集成测试（真实 PG，schema 隔离）：importing → ready/failed 单向流转、
  重复提交被状态守卫拒绝、missing 查询报错。
- 修过的两个缺陷：① `CreateTask` 依赖不存在的列默认值（集成测试在真实 PG 上抓到，
  改为显式写 `'importing'`，不改已应用的 001 迁移）；② 迁移校验遍历 map 顺序随机
  导致报错内容不可复现（改为按版本升序，8 次复跑稳定）。

## code-quality 复核与修复（2026-11-07 22:40）

按新协作规则（见 COLLABORATION.md"编码规范与质量门禁"），提交前由 code-quality
子智能体审查本批未提交代码。结论：无 P0；P1 一项、P2 五项。处置：

| 发现 | 级别 | 处置 |
|---|---|---|
| DefaultLimits 值与 MVP §7.1 及自身注释矛盾（100/400/50 vs 5/20/1） | P1 | 系学习者有意放宽；规格同步：MVP.md 升修订 2、代码注释注明放宽记录 |
| 限制测试覆盖声明不实（两个子测试实际同路径）；总量预检无覆盖 | P2 | 重构 TestImportZipLimits：子测试改名、补 declared total 用例、注释声明写入期计数为纵深防御且正常不可达 |
| SafeRelPath 未拒绝 Windows 保留设备名与结尾点/空格段 | P2 | 新增 windowsReserved 表与两项检查 + 3 个测试用例（NUL.txt / a.txt. / "b "） |
| import_error 按字节截断可切断 UTF-8，PostgreSQL 拒绝写入致登记失败 | P2 | 改为 rune 截断 + 集成测试（2500 rune 多字节消息 → 存 2000 rune） |
| fail() 在 MarkTaskReady 响应丢失时删目录可制造假 ready | P2 | fail 内 GetTask 复核：行已 ready 则保留目录并提示人工核对 |
| relSource 与 taskDir 两处独立构造路径 | P2 | relSource 改由 taskDir 派生（filepath.ToSlash） |

放宽限制后的行为复验（真实命令）：

```
$ go run ./cmd/minisca task create --zip data/tmp-imports/oversize.zip …   # 1 MiB
Task 已创建: id=9 状态=ready 文件数=1 …        exit=0
$ go run ./cmd/minisca task create --zip data/tmp-imports/huge.zip …       # 51 MiB 单文件
task 10 导入失败: zip entry "big.bin" declares 53477376 bytes, exceeds limit 52428800
exit=1
```

上表"oversize.zip（单文件 1MiB+4096B）→ failed"为放宽前的历史行为，两行为均保留。
修复后 `make check` 全绿，store/workspace 集成测试通过。

## 结果

- MVP-02（合法导入：清单与哈希一致）、MVP-03（非法导入：failed 且不可启动）通过。
- code-quality 复核完成，P1–P2 全部处置；待学习者审查后提交。
