-- 缓存命中的输入 token 随调用结算入账：供应商把它报告在 prompt_tokens 之内，
-- 供离线统计提示缓存命中，不参与任何强制限制；未报告时为 NULL。
ALTER TABLE model_calls ADD COLUMN cached_tokens INT;
