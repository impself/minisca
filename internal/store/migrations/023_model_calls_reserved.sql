-- model_calls 预算预留：authorized/sent/unknown 状态的调用按 reserved_tokens
-- 占用运行总预算（输入估算 + 允许输出上限），完成结算后被真实用量取代；
-- 结果未知的调用保留预留额度，防止在途请求按零用量绕过 --max-tokens。
ALTER TABLE model_calls ADD COLUMN reserved_tokens INT NOT NULL DEFAULT 0;
