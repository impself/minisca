import type { RunControlState, WorkItem, WorkItemKind } from '../api';
import { formatDurationMs } from '../format';
import { workItemStatusView, type StatusView } from '../status';

export const stageOrder: readonly WorkItemKind[] = ['plan', 'investigate', 'verify', 'finalize'];

const pausedRunningWorkView: StatusView = { label: '暂停挂起', tone: 'warn' };

export function effectiveWorkStatus(
  item: WorkItem,
  controlState?: RunControlState,
): { view: StatusView; active: boolean } {
  if (item.status === 'running' && controlState === 'paused') {
    return { view: pausedRunningWorkView, active: false };
  }
  return { view: workItemStatusView[item.status], active: item.status === 'running' };
}

export function formatWorkDuration(item: WorkItem, controlState?: RunControlState): string {
  if (item.duration_ms !== undefined) return formatDurationMs(item.duration_ms);
  if (item.status === 'running') {
    return controlState === 'paused' ? '暂停挂起' : '执行中';
  }
  if (item.status === 'waiting_deps' || item.status === 'ready' || item.status === 'retry_wait') {
    return workItemStatusView[item.status].label;
  }
  return '耗时未知';
}
