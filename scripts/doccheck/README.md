# 文档结构校验

两个脚本检查 `docs/PROJECT_DEVELOPMENT.md` 与 `docs/MVP.md` 的结构不变量，防止修订文档时
误改阶段预算、学习日、验收项、代码示例和本地链接。

- 运行：`make doccheck`，或直接 `python scripts/doccheck/verify_project_doc.py`、
  `python scripts/doccheck/verify_mvp_doc.py`。
- 依赖：`pip install -r scripts/doccheck/requirements.txt`（markdown-it-py）。
- 如果确实要调整文档结构（阶段数、预算、验收项数量、JSON 示例数量），先与文档同步修改
  脚本中的常量，再运行校验；校验通过才能提交。
- 禁用措辞检查是历史评审约定，用于避免规格文档中出现含糊或夸张的说法。修改禁用列表属于
  文档规则变更，需要记录理由。
