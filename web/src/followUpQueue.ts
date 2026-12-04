export interface QueuedFollowUp {
  id: string;
  idempotencyKey: string;
  focus: string;
  skillIds: string[];
  carryContext: boolean;
  /** 服务端拒绝提交时保留原因，等待用户修改或手动重试，不再自动静默丢弃。 */
  error?: string;
}

export const followUpQueueStorageKey = 'ms-follow-queue-v1';

export function readFollowUpQueues(): Record<string, QueuedFollowUp[]> {
  try {
    const raw = localStorage.getItem(followUpQueueStorageKey);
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
          idempotencyKey: typeof item.idempotencyKey === 'string' && item.idempotencyKey
            ? item.idempotencyKey
            : crypto.randomUUID(),
          focus: String(item.focus),
          skillIds: Array.isArray(item.skillIds)
            ? item.skillIds.filter((s): s is string => typeof s === 'string')
            : [],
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
    if (Object.keys(map).length === 0) localStorage.removeItem(followUpQueueStorageKey);
    else localStorage.setItem(followUpQueueStorageKey, JSON.stringify(map));
  } catch {
    // 隐私模式下忽略 localStorage 写入受限。
  }
}
