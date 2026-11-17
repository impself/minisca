-- 审查技能：服务端管理的需求模板（标题、说明、提示文本），新审查
-- 可直接套用。替代仅存于浏览器的本地预设；本地旧预设不自动迁移。
CREATE TABLE skills (
    id UUID PRIMARY KEY DEFAULT uuidv7(),
    title TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    prompt TEXT NOT NULL,
    icon_key TEXT NOT NULL DEFAULT 'custom',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
INSERT INTO skills (title, description, prompt, icon_key) VALUES
    ('全面审计', '全量通读源码，覆盖鉴权、注入、敏感信息与错误处理',
     '请进行全面审计：通读全部源码，逐项核对鉴权与访问控制、输入校验与注入、敏感信息处理、错误处理与日志，输出候选、已有保护与未决项。', 'audit'),
    ('鉴权专项', '登录流程、令牌校验、权限绕过与会话失效',
     '请重点核对鉴权与会话管理：登录流程、令牌校验、权限绕过风险以及会话失效路径，并给出对应文件与代码位置。', 'auth'),
    ('注入排查', '参数校验、SQL / 命令注入与输出编码',
     '请排查输入校验与注入风险：外部参数校验、SQL 与命令注入、路径穿越以及输出编码，并标注可复现的代码位置。', 'inject'),
    ('敏感信息', '硬编码密钥、日志泄露与敏感数据保存',
     '请审阅敏感信息处理：硬编码密钥与凭据、日志中的敏感字段、敏感数据保存与传输保护，逐条列出证据。', 'secret');
