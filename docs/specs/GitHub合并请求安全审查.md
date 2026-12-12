# GitHub 合并请求安全审查

## 使用方式

1. 在目标 GitHub 仓库的默认分支中，将 [工作流模板](../examples/minisca-github-review.yml) 放到 `.github/workflows/minisca-review.yml`。模板支持创建合并请求、草稿转为待审查、新提交、重新打开和更改目标分支；也可以在 Actions 中手动输入合并请求编号。草稿和关闭的合并请求跳过审查。
2. 为 MiniSCA 配置环境变量 `MINISCA_GITHUB_REPOSITORIES`（用逗号分隔的 `owner/repo`）和 `MINISCA_GITHUB_BRIDGE_SECRET`（至少 32 字符的随机值）。把同一个随机值保存在目标仓库的 Actions Secret `MINISCA_GITHUB_BRIDGE_SECRET`。工作流用 GitHub 当次发放的令牌读取仓库；无需个人访问令牌。
3. 在目标仓库配置 Actions 变量 `MINISCA_URL`，指向 runner 可访问的 MiniSCA 地址。非本机地址使用 HTTPS。经公网接入时，仅转发 `/api/integrations/github/reviews` 及其状态子路径；MiniSCA 的日常页面和报告应保留在本机、受信网络或已有身份验证的反向代理后面。若页面地址与 runner 使用的地址不同，设置 `MINISCA_REPORT_URL`。
4. 按 [README](../../README.md#启动桌面-web) 手动启动 MiniSCA。加载配置的模型后，创建测试合并请求。查看 GitHub Actions 是否提交了任务、MiniSCA 是否生成了报告，以及合并请求是否出现汇总评论。再推送一个提交，核对审查对应的 SHA 和评论编号。

GitHub 托管 runner 无法访问电脑上的 `localhost`。只在受控测试环境中，可以把模板的 `runs-on` 改为专用的隔离 runner，并通过本机地址访问 MiniSCA。工作流读取合并请求的元数据，MiniSCA 只读导入源码；整个过程均不检出执行被审查仓库的程序、依赖或工作流。

GitHub 默认限制公有仓库使用 `pull_request_target`。安装模板时，请检查[当前仓库的 Actions 事件策略](https://docs.github.com/en/actions/reference/security/securely-using-pull_request_target#default-policy-for-pull_request_target)。需要授权时，只为这份工作流开启该事件。

## 审查范围和结果

- 服务端向 GitHub 查询合并请求，再按完整提交 SHA 导入只读源码。仓库编号、合并请求编号、目标提交和审查提交共同决定是否复用已创建的任务；轮询状态不启动新审查。公开和私有仓库都使用 MiniSCA 当前配置的模型。
- 同一目标版本下有已完成审查，且 GitHub 确认上一版是当前版本的祖先时，比较两个源码快照。没有可用的上一版时，使用 GitHub 合并请求的变更文件。初始调查以变更文件、完整的新版改动行区间和它们相交的代码定义为输入；缺少完整的行区间时检查整个变更文件。调查中可以读取相关调用方、保护措施与其他依赖。变更清单缺失、可能被截断、包含文件删除或重命名，或快照差异无法完整识别受影响入口时，扩大到完整源码，并说明范围变化。
- 新提交与已审查版本的源码快照完全一致时，本轮不调用模型。报告注明源码一致，并提供基准会话入口；GitHub 评论更新为当前提交。
- 初始调查需要把关联文件加入分析对象时，提交具体问题并引用本工作项已读取的改动文件及目标文件。候选主要位置在关联文件时，也会根据已读引用申请扩大范围，由子任务重新核对。服务端核对引用和权限，把子任务与 `run.scope_expanded` 事件一起保存。页面在分析过程中显示新增文件；报告 `scope_expansions` 保存原因与源码依据。禁读路径继续禁止读取。
- 同一合并请求的后续审查会复核基准报告中已人工确认的漏洞。能在新版找到全部位置时，由独立复核工作项读取并引用当前源码；有完整证据时记录「已修复」或「仍存在」，定位不明、证据不足或复核中断时交由人工核对。中间版本找不到原代码时，保留最后可定位的版本，供后续提交重新定位。证据文件未变且已有明确结果时，本轮保留原记录。新版报告独立记录这些状态，历史报告不变。
- 同一个合并请求维护一条汇总评论，回写前再次检查当前提交和目标提交。公开仓库只显示状态、提交和报告入口；私有仓库同时可显示本轮候选数量和范围说明。
- 工作流等待约 25 分钟。超过等待时间时，评论显示当前状态；审查完成后可从工作台查看结果，也可在 GitHub 再次运行工作流刷新评论。刷新复用同一提交的任务。

## 验证范围

`TestGitHubReviewBenchSourceInput` 从已授权的公开 Fork 读取真实 GitHub 差异，按 SHA 导出源码并校验变更文件。`TestGitHubReviewRouteBoundaries` 验证接入凭据、仓库白名单与请求边界，`TestGitHubWorkflowTemplateSyntax` 检查工作流文件和脚本能否解析。`TestGitHubRecheckRequiresCurrentVersionEvidence` 验证新版源码位置、独立读取记录和报告状态保存。

端到端验收要求实际 GitHub 工作流、已配置模型的 MiniSCA 服务和可回写的测试合并请求。需核对首次发布与再次更新使用同一个评论编号、重复提交不新增模型调用、公开评论不包含候选数量或源码证据。评测只把源码和差异交给审查端，参考答案由独立评分读取。实际模型用量按同模型、同目标提交比较，典型小改动的目标是比全量审查节省约一半。

在已批准的固定 Git 提交上，分别用 GitHub 接入接口和普通 Git 导入接口执行增量审查与全量审查。下载两份 JSON 报告后，在 `eval/` 运行：

```powershell
uv run --locked minisca-eval git-pair --incremental <增量报告.json> --full <全量报告.json> --out <评审材料目录>
```

命令核对源码摘要、已完成的模型调查调用和实际模型配置，生成 `review.json`、`key.json`、`metrics.json`。只把 `review.json` 和对应源码交给人工评审，保留分组表与性能记录。评审完成后使用独立保存的标签运行 `minisca-eval score`；本机脚本不会读取供应商密钥、执行样例或向模型发送评测答案。
