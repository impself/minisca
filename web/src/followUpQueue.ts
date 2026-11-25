import type { RunBudgetOption } from './api';

export interface QueuedFollowUp {
  id: string;
  idempotencyKey: string;
  focus: string;
  skillIds: string[];
  budget?: RunBudgetOption;
  carryContext: boolean;
  /** 服务端拒绝提交时保留原因，等待用户修改或手动重试，不再自动静默丢弃。 */
  error?: string;
}

const STORAGE_KEY = 'ms-follow-queue-v1';

export function readFollowUpQueues(): Record<string, QueuedFollowUp[]> {
  try {
    const raw = localStorage.getItem(STORAGE_KEY);
    if (!raw) return {};
    const parsed: unknown = JSON.parse(raw);
    if (typeof parsed !== 'object' || parsed === null || Array.isArray(parsed)) return {};
    const out: Record<string, QueuedFollowUp[]> = {};
    for (const [scanId, list] of Object.entries(parsed)) {
      if (!Array.isArray(list)) continue;
      const valid = list
        .filter((item): item is Record<string, unknown> => (
          typeof item === 'object' && item !== null && typeof (item as Record<string, unknown>).focus === 'string'
        ))
        .map((item) => ({
          id: typeof item.id === 'string' && item.id ? item.id : crypto.randomUUID(),
          // 绑定在排队条目的固定提交键：即使请求中途断开，刷新或重连复用同一键也能幂等对齐。
          idempotencyKey: typeof item.idempotencyKey === 'string' && item.idempotencyKey
            ? item.idempotencyKey
            : crypto.randomUUID(),
          focus: String(item.focus),
          skillIds: Array.isArray(item.skillIds)
            ? item.skillIds.filter((s): s is string => typeof s === 'string')
            : [],
          budget: typeof item.budget === 'object' && item.budget !== null
            ? (item.budget as RunBudgetOption)
            : undefined,
          carryContext: item.carryContext === true,
          error: typeof item.error === 'string' && item.error ? item.error : undefined,
        }));
      if (valid.length > 0) out[scanId] = valid;
    }
    return out;
  } catch {
    return {};
  }
}

export function writeFollowUpQueues(map: Record<string, QueuedFollowUp[]>) {
  try {
    if (Object.keys(map).length === 0) localStorage.removeItem(STORAGE_KEY);
    else localStorage.setItem(STORAGE_KEY, JSON.stringify(map));
  } catch {
    // 隐私模式下忽略 localStorage 写入受限。
  }
}
