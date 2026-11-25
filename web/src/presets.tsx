import type { ReactNode } from 'react';
import {
  AuditOutlined,
  BugOutlined,
  KeyOutlined,
  LockOutlined,
  StarOutlined,
} from '@ant-design/icons';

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
