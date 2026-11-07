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

## 结果

- 状态：通过
- 待学习者审查后提交；后续 ZIP 导入（M1 下一片）直接复用 tasks 表与迁移器。
