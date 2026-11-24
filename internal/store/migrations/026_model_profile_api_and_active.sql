ALTER TABLE model_profiles
    ADD COLUMN api_key TEXT NOT NULL DEFAULT '',
    ADD COLUMN is_active BOOLEAN NOT NULL DEFAULT FALSE;

-- 同一时间最多允许一个模型配置处于生效状态。
CREATE UNIQUE INDEX idx_model_profiles_single_active
    ON model_profiles ((1))
    WHERE is_active;
