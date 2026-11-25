-- 模型调用的实际归属：每次调用登记发送时实际使用的模型名与配置编号。
-- 运行中途切换生效模型后，用量统计从调用记录读取，不再按运行创建时
-- 保存的模型汇总；历史调用未记录时按运行创建时的模型回退。
ALTER TABLE model_calls ADD COLUMN model_name TEXT NOT NULL DEFAULT '';
ALTER TABLE model_calls ADD COLUMN model_profile_id UUID REFERENCES model_profiles(id) ON DELETE SET NULL;
