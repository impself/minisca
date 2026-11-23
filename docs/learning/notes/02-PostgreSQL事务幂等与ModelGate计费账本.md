# 02 · PostgreSQL 事务幂等与 ModelGate 计费账本

**阶段定位**：V1 持久化基石 ＋ V2.5 台账与用量统计加固  
**核心源码**：
- [reviews.go](../../../internal/store/reviews.go)
- [runs.go](../../../internal/store/runs.go)
- [modelgate.go](../../../internal/modelgate/modelgate.go)
- [usage.go](../../../internal/store/usage.go)
- [011_one_running_run.sql](../../../internal/store/migrations/011_one_running_run.sql)

---

## 一、背景与设计原则

1. **PostgreSQL 是唯一事实来源（Single Source of Truth）**：
   - 在代码审查场景里，“钱（模型 Token 费用）”和“报告终态”绝不能只存在于内存或日志里。
   - **原子提交铁律**：每次审查的终态（`completed`/`failed`/`paused`）、最终报告 JSON 与唯一对应的通知事件（`run.finished`/`run.paused`）必须在**同一个 PostgreSQL 事务**中提交，事件 `seq` 在任务行锁保护下递增分配。
2. **全链路防重与防冲突**：
   - 前端双击、网络超时重发、用户在同一会话快速连点两次续审，都必须有数据库约束与业务层语义兜底，避免凭空跑出两份任务白烧模型费用。

---

## 二、核心机制拆解

### 1. HTTP 提交幂等与部分唯一索引（Concurrency Control）
- **两层提交幂等**：
  - 新建扫描（`ImportTask`）与发起续审（`StartFollowUpRun`）均要求校验客户端提交的 `Idempotency-Key`，并在服务端计算内容摘要（如 `followUpDigest` 包含 `focus + skillIDs + snapshotDigest`）。
  - 同一键同摘要 → 直接返回已创建记录（`reused: true`，**不新增模型调用**）；同一键不同内容 → 返回 HTTP `409 Conflict`（`ErrIdempotencyConflict`）。
  - 并发窗口下可能两个同键请求同时穿过预查询，最终由数据库唯一索引冲突（PostgreSQL 错误码 `23505`，约束名如 `review_runs_idem_key_idx`）兜底，捕错后回查已落库记录即可。
- **单任务同时只允许一个运行中 Run（迁移 `011`）**：
  - 早期做法容易写“先 `SELECT` 判断有没有 `running` 再 `INSERT`”（存在 TOCTOU 竞态）。
  - 本项目采用 PostgreSQL **部分唯一索引（Partial Unique Index）**（`WHERE status = 'running'`）：由数据库层面物理保证同一 `task_id` 下至多一条 `running` 行，并发请求撞索引冲突时返回 `ErrRunAlreadyRunning`（HTTP 409）。这是后端面试里展示数据库并发控制的经典实践。

### 2. ModelGate 三步准入与 `unknown` 未知账本（`modelgate.go`）
调用外部大模型是典型的**不可靠外部网络 IO（可能超时、断连、429，且发出后无法撤回）**。`ModelGate` 把一次模型调用拆成严谨的状态机（`model_calls` 表）：

```
authorized ──▶ sent ──▶ completed (prompt_tokens, completion_tokens)
     │           │
     │           └──▶ unknown (发送异常或供应商未返回usage → 保留 reserved_tokens!)
     └──▶ denied / budget_exhausted (明确拒绝，不调用供应商)
```

1. **先登记再发送（`Authorize`）**：
   - 先用 `(scan_id, request_id)` 查重防止同一通信重发申请重复建账（`ErrDuplicateRequest`）。
   - 若启用预算上限（`maxCalls > 0 || maxTokens > 0`），按 `run_id` 计算当前已占用量：
     - `usedCalls` 计入 `status IN ('authorized', 'sent', 'completed', 'unknown')`。
     - `usedTokens` 对 `completed` 且有精确用量者计 `prompt_tokens + completion_tokens`；对在途未结算（`authorized`/`sent`/`unknown`）以及“成功完成但供应商未返回 usage”的调用，统一按 **`reserved_tokens`** 保守计入！
   - 若扣除本次 `inputTokens` 后剩余输出空间连最小保底输出 `minOutputTokens = 64` 都放不下，直接判定 `ErrBudgetExhausted`——避免发出一个注定被截断且大概率引发纠偏重发的赔本请求。
   - **禁止事务外持有连接或长事务**：仅在核对预算和插入 `authorized` 行时持有极短 DB 事务，真正的外部 HTTP 请求在事务外发送！
2. **发送失败绝不自动退钱/自动重试（未知态处理）**：
   - 只要 HTTP 请求已经发往供应商，发生网络超时（如 300s 超时）或连接重置时，服务端**根本不知道供应商到底有没有扣费**。
   - 因此只能记为 `unknown`，**继续保留 `reserved_tokens` 占用预算，且不在底层静默自动重发**。
   - 只有在明确确定请求**尚未发出**（如准入被拒 `denied`、缺少 Key `no_grant`）时才不占用外部扣费。

### 3. `pgx` 并发/连续查询踩坑：`usage.go` 500 排雷实录
- 在实现 `/api/usage` 集中用量统计接口（`internal/store/usage.go`）时，初期曾因以下两个隐蔽问题导致接口隐患与生产异常：
  1. **在同一连接/上下文中未先 `rows.Close()` 就继续查询**，或匿名聚合子查询缺少明确表别名、`ORDER BY count` 引用了外层与列同名的输出别名（改用 `AS run_count` 与顺序拆分的 5 个独立辅助查询，每个查询遍历结束后立即显式 `rows.Close()`）。
  2. **大数汇总溢出与状态映射**：PostgreSQL 中多个整数列求和用 `::bigint` 显式转型避免溢出；V2.5 加入 `paused` 状态后，将 `status='paused'` 在终止原因分布中归类为 `'budget_exhausted'`，保持与 `model_calls` 预算统计口径一致。

---

## 三、面试高频追问

1. **面试官：为什么要用 PostgreSQL 部分唯一索引防并发重复运行，而不只在代码里加锁？**
   - **答法要点**：① 应用层互斥锁只能管单进程（一旦 V3 扩成多实例就失效），而 DB 约束跨实例、跨 CLI/HTTP 均成立；② 部分唯一索引（`WHERE status = 'running'`）只对活跃态加唯一限制，完全不影响历史已完成/失败/暂停的多次运行共存，零锁竞争开销。
2. **面试官：ModelGate 调大模型超时了，如果不知道到底扣没扣费你怎么处理？能自动重试吗？**
   - **答法要点**：不能直接退还预算也不能盲目无条件自动重试。请求发出去后超时代表状态未知（`unknown`），供应商侧可能已执行并计费。`ModelGate` 保留其 `reserved_tokens` 持续占着预算额度防超支，避免连续重试引发雪崩和账单翻倍；同时把“已知用量”与“未知预留”分开展示，核账清晰不粉饰数字。
3. **面试官：如果用 `database/sql` 或 `pgx`，在循环读取 `rows` 还没关的时候执行下一条 SQL 会怎样？**
   - **答法要点**：同一独占连接（如单连接事务或未释放的隐式游标）上协议层正在流式传输结果集时，`conn busy` 会直接报错。工程习惯是把复杂总览拆成短小的查询辅助函数，用完 `rows` 立即 `rows.Close()` + `if err := rows.Err()` 检查，再发起下一条查询。
