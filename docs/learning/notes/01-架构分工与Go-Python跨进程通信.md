# 01 · 架构分工与 Go-Python 跨进程通信

**阶段定位**：V1 起建立的核心骨架（Go 控制面 ＋ Python Agent 平面）  
**核心源码**：
- [workerhost.go](../../../internal/workerhost/workerhost.go)
- [agent.go](../../../internal/app/agent.go)
- [protocol.py](../../../agent/src/minisca_agent/protocol.py)
- [events.go](../../../internal/httpapi/events.go)

---

## 一、背景与架构取舍：为什么用 Go + Python 双进程？

1. **纯 Python 单体 vs Go + Python 分离**：
   - Python 在大模型工具调度、Prompt 组织与快速调整调查策略上生态友好、迭代快；但平台真正需要长期稳定的是 **HTTP 网关、SSE 长连接、PostgreSQL 事务状态机、多子进程超时监管、安全边界（环境/文件权限隔离）及并发队列/限流**，这些恰恰是 Go 的优势。
2. **为什么不让 Python 直连数据库、直接拿 API Key？**
   - 审查工具面向用户上传的未知代码包（虽然禁止执行项目脚本，但 Python Agent 运行中仍面临模型输出不可信或依赖边界风险）。
   - MiniSCA 坚持 **Python 无密码、无密钥、无直写库权限**：数据库连接串、供应商 `API_KEY` 和源码读写授权全部留在 Go 进程内。Python 需要读文件、跑 Semgrep 或调大模型时，只能发请求给 Go 校验批准后再由 Go 执行。
3. **为什么进程通信选择“双向 JSONL（stdin/stdout）”而不是本地 HTTP/gRPC 端口？**
   - 不占用本机动态端口、无需端口发现与本地认证鉴权（不存在其他本地进程误连 Python 端口的暴露面）。
   - 子进程生命周期和父进程 `stdin` 天然绑定：父进程 `Host.Close()` 关闭 `stdin` 后，Python `for line in sys.stdin:` 读到 EOF 即可自然退出，极少产生孤儿僵尸进程。
   - **日志隔离约定**：stdout **严格专供 JSONL 协议消息**，普通日志统一写 stderr（在 `workerhost` 中分别采集），防止调试日志打穿 JSON 解析。

---

## 二、核心机制拆解

### 1. 双向 JSONL 异步关联与竞态防范（`workerhost.go` & `protocol.py`）
- **双向发信模型**：
  - Go → Python 下发控制指令：`hello` 握手、`start`（绑定 `executor_id`、`scan_id`、`snapshot_id`、`run_id`、`mode`、`goal`、可选 `resume_checkpoint`）。
  - Python → Go 上行请求：`tool.request`、`model.request`、`round.report`、`checkpoint.save`、`report.submit`、`run.finish`。
- **并发请求关联键**：每条主动请求携带唯一 `request_id`（Go 侧用 `uuid.NewRandom()`，Python 侧 `Channel.call()` 用 `uuid.uuid4().hex`）。
- **关键坑点：注册必须先于写线（Register before Write）**：
  - Go 的 `Host.register(requestID)`（`pendMu.Lock()`）必须在 `writeLine(raw)` 之前把 `chan json.RawMessage`（容量 1 的缓冲 channel）放进 `pending` 表。否则高并发或快速响应时，应答先于登记到达，分发协程找不到 `request_id` 会把应答直接丢弃导致永久超时。
  - Python `Channel` 同理：`with self._lock: self._pending[request_id] = slot` 先于 `self._write(message)` 执行，保证读取线程收到响应即可精准唤醒 `slot.wait(timeout)`。
- **超时边界**：Python `LLMClient.call()` 给 `model.request` 设 `timeout=360.0`s，而 Go 侧单次供应商调用超时通常为 `300s`——故意让 Go 超时先触发并返回可控结构化错误，避免 Python 先超时把请求状态悬空。

### 2. 环境白名单与字符编码坑（`whitelistedEnv()`）
- Go 启动 Python 前不继承宿主完整 `os.Environ()`，只通过 `whitelistedEnv()` 保留 Windows 运行所需的系统路径变量（`PATH`、`SystemRoot`、`windir`、`TEMP`、`TMP`、`APPDATA`、`LOCALAPPDATA`、`COMSPEC`），任何 `MINISCA_API_*`、`MINISCA_PG_*`、`OPENAI_API_KEY` 全部拦截；Python `pipeline.py` 的 `env_probe()` 也会在 `agent check` 时反向核查常见敏感前缀是否泄漏。
- **Windows 踩坑**：Windows 子进程默认 stdout 编码可能随系统活动代码页走 GBK，导致中文协议字段乱码；`whitelistedEnv()` 显式注入 `PYTHONUTF8=1` 强制 Python 全链路走 UTF-8。
- **固定可信入口**：Go 只调用预先准备好的 `agent/.venv/Scripts/python.exe` + `-m minisca_agent`，**任务运行期间绝不执行上传 ZIP 中的任何 `pyproject.toml`、脚本或安装包动作**。

### 3. 异常退出兜底与状态守卫（`waitWorker`）
- 正常流程：Python 调用 `report.submit` → Go 核验引用并在数据库事务提交终态 → 返回 `report.accepted` → Python 发 `run.finish` 后正常退出。
- 异常退出：Python 崩溃或超时被终止时，`waitWorker` 捕获 `<-host.Done()` 并调用 `FinishRunReport(..., "failed", "{}")`。因为 `FinishRunReport` SQL 带 `WHERE id=$1::uuid AND status='running'` 守卫，若该 run 已正常完成（`completed`）或已暂停（`paused`），`RowsAffected() == 0` 返回 `Previous: true`，**绝不会把已成功/已暂停的结果误写成 `failed`**。

### 4. SSE 事件驱动与断线续传（`internal/httpapi/events.go`）
- **后台驱动原则**：审查是否执行只由 PostgreSQL 中的 `review_runs` 驱动；浏览器关闭、切换页面或网络断线**绝不中断后台执行**。
- **只读已提交事件**：SSE 只轮询（默认 1s）已提交到 `scan_events` 表的事件（终态与 `run.finished`/`run.paused` 同事务提交，前端不存在读到未提交脏状态的可能）。
- **双游标续传防丢防重**：首次订阅支持 `?cursor=N`；浏览器 `EventSource` 断线自动重连会带请求头 `Last-Event-ID`，服务端取 `max(cursor, Last-Event-ID)` 作为 `after` 游标继续向后推送；并用 `15s` 心跳（`: ping\n\n`）和 `X-Accel-Buffering: no` 防止反向代理缓冲断开。
- **推理过程隔离**：`writeSSE` 推送 `run.round` 前会主动剥离 `reasoning` 与 `reasoning_excerpt` 字段，保证模型内部长 CoT 不外泄到常规事件流。

---

## 三、面试高频追问

1. **面试官：为什么 Go 与 Python 要用 JSONL 进程管道，而不用 HTTP/gRPC？**
   - **答法要点**：① 无端口暴露与本地鉴权风险；② 进程生命期通过 stdin EOF 天然绑定，父进程退出子进程立即感知退出；③ 开发测试单二进制即可直接拉起固定 `.venv` 解释器，运维门槛极低；④ 通过 `request_id` + `pending` 表实现了在同一条管道上的异步并发请求关联。后续若要跨物理机拆分布署（V3），则由外层的 `Asynq/Redis + WorkerHost` 在容器节点内部继续复用这套单机沙箱协议。
2. **面试官：如果浏览器刷新页面或 SSE 断线重连，会不会重新触发扫描或漏掉进度？**
   - **答法要点**：不会。任务提交带 `Idempotency-Key` 与内容摘要校验；执行由 Go 后端独立 `context` 驱动，与 HTTP/SSE 连接生命周期解耦。SSE 仅只读消费已提交的 `scan_events`，断线重连通过 `Last-Event-ID`（与 `cursor` 取最大值）精确从断点 seq 续传，查询与刷新零新增模型调用。
