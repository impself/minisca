import type { CoverageFile, EntrypointCoverage, RunControlState, ScanItem, WorkItemKind, WorkItemStatus } from './api';
import type { ScanEventMsg } from './events';

// 所有状态只在这里定义中文标签、语义色和可选圆点色；组件只消费结果。
type ChipTone = 'ok' | 'warn' | 'error' | 'info' | 'muted';

export interface StatusView {
  label: string;
  tone: ChipTone;
  color?: string;
}

export const importStatusView: Record<ScanItem['import_status'], StatusView> = {
  ready: { label: '代码已就绪', tone: 'ok', color: 'var(--ms-success-text)' },
  importing: { label: '正在准备代码', tone: 'info', color: 'var(--ms-warning-text)' },
  failed: { label: '代码准备失败', tone: 'error', color: 'var(--ms-error-text)' },
};

export const taskStatusView: Record<ScanItem['import_status'], StatusView> = {
  ready: { label: '已就绪', tone: 'ok' },
  importing: { label: '正在准备代码', tone: 'info' },
  failed: { label: '代码准备失败', tone: 'error' },
};

export const agentSessionView: StatusView = {
  label: '通用会话', tone: 'info', color: 'var(--ms-text-2)',
};

export function runStateKey(status: string, controlState?: string): string {
  if (controlState === 'cancelled') return 'cancelled';
  if (controlState === 'paused' || status === 'paused') return 'paused';
  return status;
}

export const runStatusViewMap: Record<string, StatusView> = {
  running: { label: '审查中', tone: 'warn', color: 'var(--ms-warning-text)' },
  paused: { label: '已暂停', tone: 'warn', color: 'var(--ms-warning-text)' },
  cancelled: { label: '已取消', tone: 'muted', color: 'var(--ant-color-text-secondary)' },
  completed: { label: '已完成', tone: 'ok', color: 'var(--ms-success-text)' },
  failed: { label: '执行失败', tone: 'error', color: 'var(--ms-error-text)' },
};

export function runStatusView(status: string, controlState?: string): StatusView {
  const key = runStateKey(status, controlState);
  return runStatusViewMap[key] ?? { label: key, tone: 'muted' };
}

export const controlStateViewMap: Record<RunControlState, StatusView> = {
  active: { label: '活跃', tone: 'info' },
  paused: { label: '已暂停', tone: 'warn' },
  cancelled: { label: '已取消', tone: 'muted' },
};

export const workItemKindLabels: Record<WorkItemKind, string> = {
  plan: '规划',
  investigate: '调查',
  verify: '复核',
  finalize: '汇总',
};

export const workItemStatusView: Record<WorkItemStatus, StatusView> = {
  waiting_deps: { label: '等待前置', tone: 'muted' },
  ready: { label: '待领取', tone: 'info' },
  running: { label: '执行中', tone: 'warn' },
  succeeded: { label: '已完成', tone: 'ok' },
  retry_wait: { label: '等待重试', tone: 'warn' },
  failed: { label: '失败', tone: 'error' },
  skipped: { label: '已跳过', tone: 'muted' },
  cancelled: { label: '已取消', tone: 'muted' },
};

export const modelCallPurposeLabels: Record<string, string> = {
  profile: '业务梳理',
  plan: '规划',
  investigate: '调查',
  verify: '复核',
  arbitrate: '仲裁',
  synthesize: '汇总结论',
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
  primary: '主要分析',
  auxiliary: '参考',
  denied: '禁止读取',
};

export const entrypointCoverageView: Record<EntrypointCoverage, StatusView> = {
  covered: { label: '已有关联结论', tone: 'info' },
  read_unconcluded: { label: '已读待确认', tone: 'warn' },
  unread: { label: '未读', tone: 'muted' },
};

export function coverageStatusView(file: CoverageFile): StatusView {
  if (file.role === 'denied') return { label: '禁止读取', tone: 'muted' };
  if (file.unread_reason) return { label: file.unread_reason, tone: 'muted' };
  return file.partial ? { label: '部分读取', tone: 'warn' } : { label: '已读', tone: 'ok' };
}

export function scanEventView(event: ScanEventMsg): StatusView {
  if (event.type === 'run.scope_expanded') return { label: '已扩大审查范围', tone: 'info' };
  const payload = event.payload;
  switch (event.type) {
    case 'import.started':
      return { label: '开始准备代码', tone: 'info' };
    case 'import.completed':
      return { label: '代码已就绪', tone: 'ok' };
    case 'import.failed':
      return { label: '代码准备失败', tone: 'error' };
    case 'scan.failed':
      return { label: '启动失败', tone: 'error' };
    case 'run.round':
      return { label: '分析步骤', tone: 'info' };
    case 'run.paused':
      return {
        label: payload.reason === 'user_paused' ? '手动暂停' : '因用量上限暂停',
        tone: 'warn',
      };
    case 'run.resumed':
      return {
        label: typeof payload.generation === 'number' ? '恢复执行' : '解除用量上限',
        tone: 'info',
      };
    case 'run.finished':
      if (payload.control_state === 'cancelled') {
        return { label: '已取消', tone: 'muted' };
      }
      if (payload.status === 'failed') {
        return { label: '执行失败', tone: 'error' };
      }
      if (payload.finalized_from === 'paused') {
        return { label: '暂停后结束', tone: 'ok' };
      }
      return { label: '审查完成', tone: 'ok' };
    case 'run.failed':
      return { label: '审查中断', tone: 'error' };
  }
}

export function statusOf(value: Record<string, StatusView>, key: string): StatusView {
  return value[key] ?? { label: key, tone: 'muted' };
}

// stopReasonLabels 报告停止原因的自然中文标签。
export const stopReasonLabels: Record<string, string> = {
  model_concluded: '已完成',
  source_unchanged: '源码一致，未调用模型',
  budget_exhausted: '已达用量上限',
  user_paused: '已暂停',
  rounds_exhausted: '已达分析上限',
  model_unavailable: '模型暂不可用',
  format_error: '输出异常',
};

// 轮次事件的角色与状态文案：聊天区与执行时间线共用同一份。
export const roundRoleLabels: Record<string, string> = {
  profiler: '业务梳理',
  planner: '规划',
  worker: '调查',
  verifier: '复核',
  arbiter: '仲裁',
  synthesizer: '汇总结论',
};

export const roundStatusLabels: Record<string, string> = {
  ok: '进行中',
  denied: '已中止',
  format_error: '输出异常',
  concluded: '已完成',
  rounds_exhausted: '已达分析上限',
};

// defaultScanGoalLabel 是扫描未填写目标时的统一兜底文案。
export const defaultScanGoalLabel = '全面安全审查';
