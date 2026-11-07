# P1 记录：数据库迁移机制（M1 首个切片）

- 时间：2026-11-07 16:50 +08:00
- 决策：迁移机制选自写最小迁移器（选项 A）；pgx 原生 API（pgxpool/pgx.Tx）；Task ID 用
  `BIGINT GENERATED ALWAYS AS IDENTITY`。裁决人：学习者（A 为明示裁决，后两项按 AI 推荐
  先行、保留审查否决权）。

## 交付内容

| 文件 | 内容 |
|---|---|
| `internal/store/store.go` | pgxpool 连接 + 真实 Ping |
| `internal/store/migrate.go` | embed 迁移、单事务执行、advisory lock、checksum 比对 |
| `internal/store/migrations/001_create_tasks.sql` | tasks 表（MVP 文档 §5.1 列，含 import_status CHECK） |
| `internal/store/migrate_test.go` | 解析单测 + 真实 PG 集成测试（schema 隔离） |
| `cmd/minisca/main.go` | 新增 `db migrate` 命令 |

## 验证证据

### 1. 真实迁移（幂等，对应 T02 前半）

```
$ go run ./cmd/minisca db migrate
已应用: 001_create_tasks
exit=0
$ go run ./cmd/minisca db migrate
数据库结构已是最新（无待应用迁移）
exit=0
```

### 2. 表结构（psql \d 摘要）

- `schema_migrations(version BIGINT PK, checksum TEXT, applied_at TIMESTAMPTZ)`，
  已登记 version=1，checksum 头 81a316ecc1ac0b5d，applied_at 2026-11-07 16:50:31+08。
- `tasks`：id 为 IDENTITY 主键；`import_status` CHECK 限定 importing/ready/failed；
  source_path/source_digest/import_error 可空（importing 阶段未定）；created_at 默认 now()。

### 3. 集成测试（对应 T02 后半：内容变化失败）

```
$ MINISCA_TEST_PG_DSN=<dsn> go test ./internal/store/ -count=1 -v
--- PASS: TestLoadMigrations (0.00s)          # 排序/重复版本/非法命名
--- PASS: TestMigrateIntegration (0.26s)
    /applies_in_order,_then_is_a_no-op        # 按序应用 + 重复 no-op + 多语句迁移
    /changed_applied_migration_is_rejected    # checksum 篡改被拒绝
    /applied_version_missing_from_binary_is_rejected
```

隔离方式：minisca 角色无 CREATEDB，集成测试使用独立 schema + search_path，结束
DROP SCHEMA 清理；测试库内无残留（可复核：`select schema_name from information_schema.schemata;`）。

## 2026-11-08 修订：Task ID 改用 uuidv7（决策 A1/B1，学习者裁决）

背景：M1-S1 期间 AI 在学习者未裁决的情况下按推荐实现了 BIGINT IDENTITY（违反
选择题规则，规则已于同日增补"未裁决不得先行实现"）。学习者裁决改用 UUID：
- A1 迁移路径：重写 001 + 重置 dev 库。前提已核实：含 001 的提交（d14a5ad）未推送，
  无第二个环境消费该历史；推送后 001 即为不可变历史。
- B1 变体：`UUID PRIMARY KEY DEFAULT uuidv7()`（PG 18 内置，时间有序，零客户端依赖）；
  Go 侧以 string 承载，SQL 内显式 `::uuid`/`::text` cast；`ListTasks` 排序改
  `created_at, id`——uuidv7 仅保证单后端内单调，并发写入无全局顺序保证，
  排序语义以 created_at 为准、id 作确定性 tiebreak。

重放证据（真实命令）：

```
$ rm -rf data/tasks && psql <dsn> -c "DROP TABLE IF EXISTS tasks, schema_migrations;"
$ go run ./cmd/minisca db migrate
已应用: 001_create_tasks
$ go run ./cmd/minisca task create --zip data/tmp-imports/corpus-vuln.zip …
Task 已创建: id=01a1b6df-47a7-7516-b1de-88356d383403 状态=ready 文件数=4 快照摘要=e2441cdc495546a2...
（两个语料 Task 重导成功；快照摘要与重置前完全一致——清单确定性跨重放成立）
$ ./main.exe task show 42        # 非法 ID
exit=2                           # 用编译产物验证；go run 会把子进程非零码统一包成 1
```

本文件前述 BIGINT 时代的记录为当时真实行为，保留不改。

## 结果

- 状态：通过
- 待学习者审查后提交；后续 ZIP 导入（M1 下一片）直接复用 tasks 表与迁移器。
