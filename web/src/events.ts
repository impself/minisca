// SSE 订阅：事件在入口完成字段校验，组件只消费确定类型的消息。
// 浏览器 EventSource 断线后自动重连并携带 Last-Event-ID 续传。

// 事件类型清单是唯一来源：SSE 的 event: 名称与 TS 类型都从这里推导。
const KNOWN_EVENT_TYPES = [
  'import.started',
  'import.completed',
  'import.failed',
  'scan.failed',
  'run.round',
  'run.paused',
  'run.resumed',
  'run.finished',
  'run.failed',
] as const;

export type ScanEventType = (typeof KNOWN_EVENT_TYPES)[number];

export interface ScanEventMsg {
  seq: number;
  type: ScanEventType;
  payload: Record<string, unknown>;
  createdAt: string;
}

export type EventConnStatus = 'connected' | 'disconnected';

export interface LiveThinkingMsg {
  scanId: string;
  runId: string;
  purpose?: string;
  reset?: boolean;
  done?: boolean;
  delta?: string;
}

export function subscribeScanEvents(
  scanId: string,
  onEvent: (event: ScanEventMsg) => void,
  onStatus: (status: EventConnStatus) => void,
  onThinking?: (msg: LiveThinkingMsg) => void,
): () => void {
  const source = new EventSource(
    `/api/scans/${encodeURIComponent(scanId)}/events?cursor=0`,
  );
  source.onopen = () => onStatus('connected');
  source.onerror = () => onStatus('disconnected');
  for (const type of KNOWN_EVENT_TYPES) {
    source.addEventListener(type, (ev: MessageEvent<string>) => {
      let parsed: unknown;
      try {
        parsed = JSON.parse(ev.data);
      } catch {
        return;
      }
      if (typeof parsed !== 'object' || parsed === null) return;
      const data = parsed as Record<string, unknown>;
      const seq = Number(ev.lastEventId);
      if (
        !Number.isInteger(seq) ||
        seq < 1 ||
        data.type !== type ||
        typeof data.scan_id !== 'string' ||
        typeof data.created_at !== 'string'
      ) {
        return;
      }
      const payload =
        typeof data.payload === 'object' && data.payload !== null
          ? (data.payload as Record<string, unknown>)
          : {};
      onEvent({
        seq,
        type: type as ScanEventType,
        payload,
        createdAt: data.created_at,
      });
    });
  }
  if (onThinking) {
    source.addEventListener('run.thinking', (ev: MessageEvent<string>) => {
      let parsed: unknown;
      try {
        parsed = JSON.parse(ev.data);
      } catch {
        return;
      }
      if (typeof parsed !== 'object' || parsed === null) return;
      const data = parsed as Record<string, unknown>;
      if (typeof data.scan_id !== 'string' || typeof data.run_id !== 'string') return;
      onThinking({
        scanId: data.scan_id,
        runId: data.run_id,
        purpose: typeof data.purpose === 'string' ? data.purpose : undefined,
        reset: data.reset === true,
        done: data.done === true,
        delta: typeof data.delta === 'string' ? data.delta : undefined,
      });
    });
  }
  return () => source.close();
}
