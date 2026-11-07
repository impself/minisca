# P0 验收记录：PostgreSQL 连接检查

- 时间：2026-11-07 15:54 +08:00
- 工具：psql 18.1（本机安装，与项目数据库同版本系列）
- 连接目标：config.json 的 database.dsn（密码已脱敏：<dsn-from-config.json>）
- 命令：
  - `psql <dsn> -t -c "select version();"`
  - `psql <dsn> -t -c "select current_database(), current_user;"`

## 输出

```
 PostgreSQL 18.1 on x86_64-windows, compiled by msvc-19.44.35221, 64-bit

 minisca          | minisca
exit_code=0
```

## 结果

- 状态：通过
- 说明：按裁决采用外部命令证据（P0 验证运行条件）；Go 层连接（pgx）为 M1 首项任务，
  完成后以程序级证据补充。当前数据库无业务表，符合 Day-0 基线描述。
