// 通用会话 SSE 订阅：只接收已落库的消息，断线由浏览器按 Last-Event-ID 续传。
import { parseMessage, type AgentMessage } from './agentApi';

export type AgentConnStatus = 'connected' | 'disconnected';

export function subscribeAgentEvents(
  sessionId: string,
  onMessage: (message: AgentMessage) => void,
  onStatus: (status: AgentConnStatus) => void,
): () => void {
  const source = new EventSource(
    `/api/agent/sessions/${encodeURIComponent(sessionId)}/events?cursor=0`,
  );
  source.onopen = () => onStatus('connected');
  source.onerror = () => onStatus('disconnected');
  source.addEventListener('agent.message', (ev: MessageEvent<string>) => {
    let parsed: unknown;
    try {
      parsed = JSON.parse(ev.data);
    } catch {
      return;
    }
    if (typeof parsed !== 'object' || parsed === null) return;
    const data = parsed as Record<string, unknown>;
    const message = data.message;
    if (data.session_id !== sessionId || typeof message !== 'object' || message === null) return;
    // 单条事件字段无效时按原行为静默丢弃，不中断订阅。
    try {
      onMessage(parseMessage(message));
    } catch {
      return;
    }
  });
  return () => source.close();
}
