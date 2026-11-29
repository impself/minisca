-- V3-S14 安全隔离：为隔离 Worker 提供专用最小权限数据库角色 minisca_worker_role，
-- 允许操作当前 schema 中的任务、运行、工作项、证据、事件与调用账本，物理禁止读取 model_profiles 表
-- （含上游供应商 base_url 与真实 api_key）。只有管理员与受控 model-gateway 身份可读取 model_profiles。
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'minisca_worker_role') THEN
        CREATE ROLE minisca_worker_role NOLOGIN;
    END IF;
EXCEPTION
    WHEN duplicate_object THEN
        NULL;
END $$;

DO $$
DECLARE
    target_schema TEXT := current_schema();
BEGIN
    EXECUTE format('GRANT CONNECT ON DATABASE %I TO minisca_worker_role', current_database());
    EXECUTE format('GRANT USAGE ON SCHEMA %I TO minisca_worker_role', target_schema);
    EXECUTE format('GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA %I TO minisca_worker_role', target_schema);
    EXECUTE format('GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA %I TO minisca_worker_role', target_schema);
    EXECUTE format('ALTER DEFAULT PRIVILEGES IN SCHEMA %I GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO minisca_worker_role', target_schema);
    EXECUTE format('ALTER DEFAULT PRIVILEGES IN SCHEMA %I GRANT USAGE, SELECT ON SEQUENCES TO minisca_worker_role', target_schema);

    -- 物理禁止 Worker 角色与 PUBLIC 读取模型供应商密钥表。
    EXECUTE format('REVOKE ALL ON TABLE %I.model_profiles FROM PUBLIC', target_schema);
    EXECUTE format('REVOKE ALL ON TABLE %I.model_profiles FROM minisca_worker_role', target_schema);

    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'minisca_worker') THEN
        GRANT minisca_worker_role TO minisca_worker;
        EXECUTE format('REVOKE ALL ON TABLE %I.model_profiles FROM minisca_worker', target_schema);
    END IF;
END $$;
