// SSE 订阅：事件在入口完成字段校验，组件只消费确定类型的消息。
// 浏览器 EventSource 断线后自动重连并携带 Last-Event-ID 续传。

// 事件类型清单是唯一来源：SSE 的 event: 名称与 TS 类型都从这里推导。
const KNOWN_EVENT_TYPES = [
  'import.started',
  'import.completed',
  'import.failed',
  'scan.failed',
  'run.round',
  'run.scope_expanded',
  'run.paused',
  'run.resumed',
  'run.finished',
  'run.failed',
] as const;

type ScanEventType = (typeof KNOWN_EVENT_TYPES)[number];

interface ScanEventBase {
  seq: number;
  createdAt: string;
}

export type ScanEventMsg = ScanEventBase & (
  { type: 'run.scope_expanded'; payload: { run_id: string; paths: string[] } } |
  { type: Exclude<ScanEventType, 'run.scope_expanded'>; payload: Record<string, unknown> }
);

export type EventConnStatus = 'connected' | 'disconnected';

interface LiveToolMsg {
  tool: string;
  path?: string;
  start?: number;
  end?: number;
  needle?: string;
  prefix?: string;
  symbol?: string;
}

export interface LiveThinkingMsg {
  scanId: string;
  runId: string;
  purpose?: string;
  reset?: boolean;
  done?: boolean;
  delta?: string;
  /** 本次模型调用已接收的正文累计字节数（不含思考）。 */
  contentBytes?: number;
  /** Agent 正在等待执行完成的工具调用。 */
  tool?: LiveToolMsg;
  /** 工具已执行返回：页面应立即清除对应的工具提示。 */
  toolDone?: boolean;
}

function parseLiveTool(value: unknown): LiveToolMsg | undefined {
  if (typeof value !== 'object' || value === null) return undefined;
  const tool = value as Record<string, unknown>;
  if (typeof tool.tool !== 'string') return undefined;
  const text = (field: unknown) => (typeof field === 'string' ? field : undefined);
  const line = (field: unknown) => (typeof field === 'number' ? field : undefined);
  return {
    tool: tool.tool,
    path: text(tool.path),
    start: line(tool.start),
    end: line(tool.end),
    needle: text(tool.needle),
    prefix: text(tool.prefix),
    symbol: text(tool.symbol),
  };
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
      if (type === 'run.scope_expanded') {
        if (!Array.isArray(payload.paths) || payload.paths.length === 0 ||
          !payload.paths.every((path) => typeof path === 'string' && path.length > 0) || typeof payload.run_id !== 'string') return;
        onEvent({ seq, type, payload: { run_id: payload.run_id, paths: payload.paths }, createdAt: data.created_at });
        return;
      }
      onEvent({
        seq,
        type,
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
        contentBytes: typeof data.content_bytes === 'number' ? data.content_bytes : undefined,
        tool: parseLiveTool(data.tool),
        toolDone: data.tool_done === true,
      });
    });
  }
  return () => source.close();
}
