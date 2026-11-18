-- 技能语义升级：prompt（需求模板）改为 instructions（Agent 调查指令）。
-- 技能在发起审查时选用，正文经 Go 并入 Agent 执行目标。
ALTER TABLE skills RENAME COLUMN prompt TO instructions;
