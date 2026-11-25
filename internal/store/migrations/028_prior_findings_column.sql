-- 上一轮审查线索与执行目标分开保存：线索不再拼进 composed_goal 按标题切回。
-- 只新增字段，不改写任何历史行——composed_goal 是用户需求与技能指令的原文，
-- 无法可靠判断其中的标记来自旧版线索字段还是用户自己引用，迁移不得移动
-- 用户内容。新运行把线索写入本列，历史运行的 composed_goal 原样保留。
ALTER TABLE review_runs ADD COLUMN prior_findings TEXT NOT NULL DEFAULT '';
