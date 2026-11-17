import type { ReactNode } from 'react';
import {
  AuditOutlined,
  BugOutlined,
  KeyOutlined,
  LockOutlined,
  StarOutlined,
} from '@ant-design/icons';

// 审查技能图标：技能库（服务端）与新审查快捷卡片共用。
export type PresetIconKey = 'audit' | 'auth' | 'inject' | 'secret' | 'custom';

const iconMap: Record<string, ReactNode> = {
  audit: <AuditOutlined />,
  auth: <KeyOutlined />,
  inject: <BugOutlined />,
  secret: <LockOutlined />,
  custom: <StarOutlined />,
};

export function presetIcon(key: string): ReactNode {
  return iconMap[key] ?? iconMap.custom;
}
