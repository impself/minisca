// 通用会话 SSE 订阅：只接收已落库的消息，断线由浏览器按 Last-Event-ID 续传。
import type { AgentMessage } from './agentApi';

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
    const value = message as Record<string, unknown>;
    if (
      typeof value.id !== 'string' || typeof value.session_id !== 'string'
      || typeof value.role !== 'string' || typeof value.content !== 'string'
      || typeof value.status !== 'string' || typeof value.created_at !== 'string'
      || typeof value.seq !== 'number'
    ) {
      return;
    }
    onMessage({
      id: value.id,
      seq: value.seq,
      session_id: value.session_id,
      role: value.role === 'user' ? 'user' : 'assistant',
      content: value.content,
      reasoning: typeof value.reasoning === 'string' && value.reasoning ? value.reasoning : undefined,
      status: value.status === 'failed' ? 'failed' : 'completed',
      call_id: typeof value.call_id === 'string' ? value.call_id : undefined,
      created_at: value.created_at,
    });
  });
  return () => source.close();
}
