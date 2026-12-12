# MiniSCA GitHub 增量安全审查交接

交接时间：2026-12-13 00:59（北京时间）。当前会话的目标已暂停。用户将指定其他 Agent 继续实现和验收；原会话负责审核，不在同一工作目录并行修改。

## 交付目标

MiniSCA 读取团队已有的公有和私有 GitHub 仓库。收到合并请求及后续提交时，用 Git 变更行与相关定义安排安全审查；证据指向其他文件时加入调查范围并通知用户。报告分别记录本次新增风险候选和已确认旧漏洞的新版状态；证据不足交给人工。每个合并请求维护一条汇总评论。用固定输入核对检出、误报、源码证据、耗时和模型用量。用户要求检验耗时和用量目标：真实瓶颈要有测量，目标为核心路径提速 100 倍、常见小改动模型用量约减半，保留实际结果与未达项。

## 工作区与依据

- 工作目录：`D:\desktop\jobs\projects\minisca`，PowerShell。交接时 `HEAD=a8041cd25a82b531df4f2b7f7a9d148dbcf28838`，大量未提交改动包含用户既有工作。执行 `git status --short --branch` 查看当前状态，保留所有已有修改、删除和资料；不使用 Git 恢复代码，未经要求不提交、不推送 MiniSCA。
- 仓库约定：[AGENTS.md](D:/desktop/jobs/projects/minisca/AGENTS.md)。接入与验收：[GitHub 功能规格](D:/desktop/jobs/projects/minisca/docs/specs/GitHub合并请求安全审查.md)、[Actions 模板](D:/desktop/jobs/projects/minisca/docs/examples/minisca-github-review.yml)。
- [12 月 12 日验收记录](D:/desktop/jobs/projects/minisca/data/doc-updates/20261212-github-change-scope/verification.md)：公有固定提交性能旧对照；私有 GitHub 真实触发、真实模型、报告、单条评论创建与更新；相同源码零模型调用；范围通知的数据库及 HTTP 测试。
- [12 月 13 日对照验收记录](D:/desktop/jobs/projects/minisca/data/doc-updates/20261213-paired-github-audit/verification.md)：同版本全量与增量对照、耗时取数、回归日志。完整代码版本清单见同目录 `reviewed-tree-sha256.csv`。该目录由 Git 忽略。
- 实现位置：`internal/app/github_review.go` 固定 GitHub SHA、解析变更、提交任务；`github_plan.go` 用改动安排调查和核对扩展证据；`github_recheck.go` 规划和接收旧漏洞复核；`scanflow_stages.go` 提交子任务及范围通知；`scanflow_finalize.go` 汇总。`agent/src/minisca_agent/base_agent.py` 接受带源码证据的扩大请求；`web/src/events.ts` 与报告组件消费事件和结论；`eval/src/minisca_eval/git_pair.py` 比较两份报告并生成匿名材料。

## 仍在运行的任务

这是交接时的状态。接手后应先检查本机接口与输出文件，任务可能已经结束。不要因一次查询超时重复提交、重建专用数据库或停止正在处理的模型请求。

- 已锁定公有样例：[impself/k1LoW_gh-copilot-review #1](https://github.com/impself/k1LoW_gh-copilot-review/pull/1)。基准 `5f3765a9ef25d9c5a57699418bed105d9ac54691`，待审提交 `c74c32244d3c6184e1e0f15f230aff92aa24ddc8`，待审源码树与 ReviewBench 样本提交 `f98281938e63acd1d2df9b89d6af98dcf58c9fa8` 一致。两组使用同一二进制、GLM-5.3 和同机两个 PostgreSQL Worker，串行提交。
- 增量组已经结束：报告 HTTP 200，`598.870` 秒、23 次完成调用、260,138 Token。终稿 0 条候选、3 条待核对，未扩大范围。真实调用等待占审查时间 97.9%，不能据此判定检出率。完整账本和统计留在验收目录。
- 全量组已提交，交接时仍在执行。任务 `01a26b23-9b71-7b4b-afa8-7f1b7e3bb334`，运行 `01a26b23-9b9c-79ef-9e0c-7b76109ab4b1`。在分钟级等待中用 `Invoke-RestMethod 'http://127.0.0.1:18094/api/scans/01a26b23-9b71-7b4b-afa8-7f1b7e3bb334' | Select-Object -ExpandProperty runs` 或本目录 `run-pair.log`、`provider-timing.jsonl` 核实。不要输出整份模型原文与凭据。
- `run-pair.ps1` 结束时下载 `full-report.json` 并核对两组源码摘要和模型，写 `pair-summary.json`。另有 `finish-pair.ps1` 等待该文件并生成 `pair-comparison.json` 与 `anonymous-review/`。先查 `finish-pair.log`，已成功则不要重跑或覆盖匿名分组；如等待进程不存在且已有两份报告，使用规格中的 `minisca-eval git-pair`，输出到新目录。按实际账本记录实际加速倍数和用量变化，不沿用旧对照的 12.9 倍。若在途失败，保留原始结果并调查原因，禁止把中断当作零候选。
- 本轮服务只绑定本机，专用数据库目录 `postgres-runtime`；运行过程记录 `runtime.json`。原提交命令的 `finally` 调用 `stop-local.ps1`。接手后核对 `stop-local.log` 与端口 `18094/18096/55449`，仅关闭本轮拥有的进程。Docker 曾卡在创建一个没有监听端口的专用容器；如果仍存在，确认容器精确名称 `minisca-e2e-pair-pg-20261213` 及实际状态再清理。不得触碰 `minisca-postgres-1`。本地密钥文件只由脚本使用，禁止读取到输出或交接材料。

## 待办与验收证据

1. **收集当前两组的最终测量和评分。** 保存 SHA、输入摘要、模型配置、报告散列、模型账本、阶段耗时、GitHub 导入时间。使用独立评审人员或用户批准的独立评测流程，在报告固定后核对新增风险和源码证据。同表列出应报、已保护、待补证据、预设之外待核对；以有效证据核对跨文件判断，仅有行号或文件名不能计分。`anonymous-review/review.json` 可交给独立评审；`key.json` 和 `metrics.json` 不与评审材料同发。没有标签、待确认或样本少时据实记录，保留未核查分母。
2. **用真实模型验证自动扩大范围。** 已通过归属检查、读权限、事务保存、事件流、前端构建和 Markdown 导出测试。已有公有和私有真实模型运行读取了关联文件，却未产生扩大范围事件。用获准发送的公开源码做静态审查，选择包含关键跨文件逻辑的实际改动，验证源工作项读取两处源码、派发新的调查、浏览器显示新增文件、报告证据可点击、GitHub 只显示允许的汇总字段。不要强行把无须扩大范围的样例当正例。
3. **真实复核旧漏洞三个状态。** PostgreSQL 测试已证明当前版本和独立读取的凭证要求；本轮额外测过中间版本删除、后续版本恢复同一函数时能重新定位，测试见 `recheck-anchor-verified.log`。选用已授权的公开源码和由用户或独立评审明确确认的旧候选，录入确认后验证新版的「已修复」「仍存在」和「待人工核对」，同时核对历史报告未改。不得自行写入人工确认来声称通过真实验收；不得运行源码或编写利用步骤。
4. **完成公有 GitHub 工作流与评论隐私验收。** 在用户给的公有 Fork 上已运行真实源码审查，GitHub Actions 自动触发和写入评论尚未验收。临时更改默认分支或 Actions 策略仍需用户明确同意；仍为 `main`，不能改写其提交或默认设置。工作流只处理可信事件与 GitHub 元数据，禁止检出执行合并请求提交；不要在公有 Fork 安装可接收未知工作流的常驻自托管执行器。验证实际事件、对应 SHA、报告 HTTP 200、只存在一条机器人评论、第二次提交更新同一个评论编号。公开评论不得含候选数量、源码、路径、证据或凭据。恢复本轮设定并记录实际恢复结果。私有测试仓库 `impself/minisca-pr-e2e-20261211` 获准创建，仅使用获准的公开 Go 源码；已有验收记录见上一轮目录。涉及超过 Actions 等待窗口的终态自动回写，当前模板只有等待窗口内自动更新和再次触发刷新；如把跨窗口自动回写列为验收项，需给出验证和所需凭据授权。

## 安全与权限范围

- 只做防御性的静态源码审查、源码证据核对与修复验证；不运行导入的程序、测试、依赖、工作流或攻击载荷。真实模型只接收用户已批准的公开样例源码；私有仓库的访问测试只用这批公开内容的副本。不要读 `data/samples-notes/`；不要在开发、工具返回或在线 Agent 中读取或传送 ReviewBench 答案、独立人工标注或其他受限答案。不要复制任何密钥、数据库连接串、测试令牌。
- 外部写入限用户已批准的仓库、测试分支和用途。不能把临时私有仓库授权用于修改公有 Fork 的设置。改动前重新读取当前文件及 Git 状态；测试使用专用数据库，保留日志，结束后关闭本轮进程。

## 推荐技能与审核交付

- `test-engineer`／`verifier`：用真实运行、账本和 SHA 把验收条目逐项判定；单元与集成测试不计作模型质量成绩。
- `minisca-frontend` 与 `playwright`：需要核查页面时用真实接口和浏览器 DOM；用户未要求截图或图像识别。
- `code-review`：把实现和测试交给原会话审查。交付时提供基准与最终版本、差异路径、测试命令及退出状态、证据路径、外部写入与清理情况及未通过项。等用户指示审核时才由原会话检查，不自动提交或合并。
