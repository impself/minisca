import { BugOutlined, FileSearchOutlined, KeyOutlined, LockOutlined } from '@ant-design/icons';

// 审查重点模板：欢迎页快捷卡片与输入框“审查重点”菜单共用，选择后只填入需求文本。
export const starterPrompts = [
  {
    icon: <KeyOutlined />,
    title: '核对鉴权与会话管理',
    description: '登录流程、令牌校验、权限绕过与会话失效',
    prompt: '请重点核对鉴权与会话管理：登录流程、令牌校验、权限绕过风险以及会话失效路径，并给出对应文件与代码位置。',
  },
  {
    icon: <BugOutlined />,
    title: '排查输入校验与注入',
    description: '参数校验、SQL / 命令注入与输出编码',
    prompt: '请排查输入校验与注入风险：外部参数校验、SQL 与命令注入、路径穿越以及输出编码，并标注可复现的代码位置。',
  },
  {
    icon: <LockOutlined />,
    title: '审阅敏感信息处理',
    description: '硬编码密钥、日志泄露与敏感数据落盘',
    prompt: '请审阅敏感信息处理：硬编码密钥与凭据、日志中的敏感字段、敏感数据落盘与传输保护，逐条列出证据。',
  },
  {
    icon: <FileSearchOutlined />,
    title: '梳理错误处理与日志',
    description: '异常分支、错误码一致性与日志可追溯性',
    prompt: '请梳理错误处理与日志：未处理的异常分支、错误码一致性、失败回退路径以及日志的可追溯性。',
  },
] as const;
