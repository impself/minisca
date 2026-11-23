import type { ScanItem, CoverageFile } from './api';

// 所有状态只在这里定义中文标签、语义色和可选圆点色；组件只消费结果。
export type ChipTone = 'ok' | 'warn' | 'error' | 'info' | 'muted';

export interface StatusView {
  label: string;
  tone: ChipTone;
  color?: string;
}

export const importStatusView: Record<ScanItem['import_status'], StatusView> = {
  ready: { label: '源码已导入', tone: 'ok', color: 'var(--ms-success-text)' },
  importing: { label: '导入中', tone: 'info', color: 'var(--ms-warning-text)' },
  failed: { label: '导入失败', tone: 'error', color: 'var(--ms-error-text)' },
};

export const taskStatusView: Record<ScanItem['import_status'], StatusView> = {
  ready: { label: '已就绪', tone: 'ok' },
  importing: { label: '导入中', tone: 'info' },
  failed: { label: '导入失败', tone: 'error' },
};

export const agentSessionView: StatusView = {
  label: '通用会话', tone: 'info', color: 'var(--ms-accent)',
};

export const runStatusViewMap: Record<string, StatusView> = {
  running: { label: '审查中', tone: 'warn', color: 'var(--ms-warning-text)' },
  paused: { label: '已暂停', tone: 'warn', color: 'var(--ms-warning-text)' },
  completed: { label: '已完成', tone: 'ok', color: 'var(--ms-success-text)' },
  failed: { label: '已中止', tone: 'error', color: 'var(--ms-error-text)' },
};

export function runStatusView(status: string): StatusView {
  return runStatusViewMap[status] ?? { label: status, tone: 'muted' };
}

export const modelCallPurposeLabels: Record<string, string> = {
  plan: '规划',
  investigate: '调查',
  verify: '独立复核',
  summarize: '摘要',
  format: '整理',
};

export const modelCallStatusView: Record<string, StatusView> = {
  completed: { label: '已结算', tone: 'ok' },
  denied: { label: '未发送', tone: 'muted' },
  unknown: { label: '结果未知', tone: 'warn' },
  authorized: { label: '已授权', tone: 'info' },
  sent: { label: '已发送', tone: 'info' },
  failed: { label: '调用失败', tone: 'error' },
};

export const coverageRoleLabel: Record<string, string> = {
  primary: '分析对象',
  auxiliary: '辅助取证',
  denied: '禁止读取',
};

export function coverageStatusView(file: CoverageFile): StatusView {
  if (file.role === 'denied') return { label: '禁止读取', tone: 'muted' };
  if (file.unread_reason) return { label: file.unread_reason, tone: 'muted' };
  return file.partial ? { label: '部分读取', tone: 'warn' } : { label: '已读', tone: 'ok' };
}

export const eventTone: Record<string, ChipTone> = {
  'import.started': 'info',
  'import.completed': 'ok',
  'import.failed': 'error',
  'scan.failed': 'error',
  'run.round': 'info',
  'run.paused': 'warn',
  'run.resumed': 'info',
  'run.finished': 'ok',
  'run.failed': 'error',
};

export function statusOf(value: Record<string, StatusView>, key: string): StatusView {
  return value[key] ?? { label: key, tone: 'muted' };
}
