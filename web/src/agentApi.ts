export interface AgentSession {
  id: string;
  title: string;
  created_at: string;
  updated_at: string;
  project_id?: string | null;
  model_profile_id?: string | null;
}

export interface AgentMessage {
  id: string;
  seq: number;
  session_id: string;
  role: 'user' | 'assistant';
  content: string;
  reasoning?: string;
  status: 'completed' | 'failed';
  call_id?: string;
  created_at: string;
}

interface AgentStreamDelta {
  reasoning?: string;
  content?: string;
}

interface AgentModelCall {
  call_id: string;
  status: string;
  purpose: string;
  prompt_tokens?: number;
  completion_tokens?: number;
  created_at: string;
}

export interface AgentDetail {
  session: AgentSession;
  messages: AgentMessage[];
  model_calls: AgentModelCall[];
  generating?: boolean;
}

interface AgentChatResult {
  message: AgentMessage;
  replayed: boolean;
}

export class AgentApiError extends Error {
  constructor(
    public code: string,
    message: string,
    public status: number,
  ) {
    super(message);
  }
}

async function requestJSON<T>(path: string, init?: RequestInit): Promise<T> {
  const resp = await fetch(path, init);
  const body: unknown = await resp.json().catch(() => null);
  if (!resp.ok) {
    const err = body as { error?: { code?: string; message?: string } } | null;
    throw new AgentApiError(
      err?.error?.code ?? 'unknown_error',
      err?.error?.message ?? `请求失败（HTTP ${resp.status}）`,
      resp.status,
    );
  }
  if (body === null || typeof body !== 'object') {
    throw new AgentApiError('invalid_response', '响应格式无效', 0);
  }
  return body as T;
}

const isObject = (value: unknown): value is Record<string, unknown> =>
  typeof value === 'object' && value !== null && !Array.isArray(value);

function parseMessage(value: unknown): AgentMessage {
  if (!isObject(value) || typeof value.id !== 'string' || typeof value.session_id !== 'string'
    || typeof value.role !== 'string' || typeof value.content !== 'string'
    || typeof value.status !== 'string' || typeof value.created_at !== 'string'
    || typeof value.seq !== 'number') {
    throw new AgentApiError('invalid_response', '消息字段无效', 0);
  }
  return {
    id: value.id,
    seq: value.seq,
    session_id: value.session_id,
    role: value.role === 'user' ? 'user' : 'assistant',
    content: value.content,
    reasoning: typeof value.reasoning === 'string' && value.reasoning ? value.reasoning : undefined,
    status: value.status === 'failed' ? 'failed' : 'completed',
    call_id: typeof value.call_id === 'string' ? value.call_id : undefined,
    created_at: value.created_at,
  };
}

// createAgentSession 新建一条空会话；projectId 非空时直接挂到该项目下。
export function createAgentSession(projectId?: string): Promise<AgentSession> {
  return requestJSON<AgentSession>('/api/agent/sessions', {
    method: 'POST',
    ...(projectId ? { body: JSON.stringify({ project_id: projectId }) } : {}),
    headers: { 'Content-Type': 'application/json' },
  }).then((body) => {
    if (typeof body.id !== 'string' || typeof body.title !== 'string') {
      throw new AgentApiError('invalid_response', '会话响应无效', 0);
    }
    return body;
  });
}

export async function listAgentSessions(offset = 0, query = ''): Promise<{ sessions: AgentSession[]; total: number }> {
  const params = new URLSearchParams({ limit: '20', offset: String(offset) });
  if (query) params.set('q', query);
  const body = await requestJSON<{ sessions?: unknown; total?: unknown }>(`/api/agent/sessions?${params}`);
  if (!Array.isArray(body.sessions) || typeof body.total !== 'number') {
    throw new AgentApiError('invalid_response', '会话列表响应无效', 0);
  }
  return { sessions: body.sessions as AgentSession[], total: body.total };
}

export async function getAgentSession(id: string): Promise<AgentDetail> {
  const body = await requestJSON<{ session?: unknown; messages?: unknown; model_calls?: unknown; generating?: unknown }>(
    `/api/agent/sessions/${encodeURIComponent(id)}`,
  );
  const session = body.session;
  if (!isObject(session) || typeof session.id !== 'string' || typeof session.title !== 'string'
    || typeof session.created_at !== 'string' || typeof session.updated_at !== 'string'
    || !Array.isArray(body.messages) || !Array.isArray(body.model_calls)) {
    throw new AgentApiError('invalid_response', '会话详情响应无效', 0);
  }
  const calls = body.model_calls as AgentModelCall[];
  const generating = body.generating === true || calls.some((call) => call.status === 'authorized');
  return {
    session: {
      id: session.id,
      title: session.title,
      created_at: session.created_at,
      updated_at: session.updated_at,
      project_id: typeof session.project_id === 'string' ? session.project_id : null,
      model_profile_id: typeof session.model_profile_id === 'string' ? session.model_profile_id : null,
    },
    messages: body.messages.map(parseMessage),
    model_calls: calls,
    generating,
  };
}

export async function sendAgentMessage(id: string, content: string, requestId: string): Promise<AgentChatResult> {
  const body = await requestJSON<{ message?: unknown; replayed?: unknown }>(
    `/api/agent/sessions/${encodeURIComponent(id)}/messages`,
    {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'Idempotency-Key': requestId },
      body: JSON.stringify({ content }),
    },
  );
  if (!isObject(body.message)) {
    throw new AgentApiError('invalid_response', '消息响应无效', 0);
  }
  return { message: parseMessage(body.message), replayed: body.replayed === true };
}

// sendAgentMessageStream 以 SSE 流式接收模型思考过程与正文增量，结束后返回持久落库的消息。
export async function sendAgentMessageStream(
  id: string,
  content: string,
  requestId: string,
  onDelta: (delta: AgentStreamDelta) => void,
): Promise<AgentChatResult> {
  const resp = await fetch(`/api/agent/sessions/${encodeURIComponent(id)}/messages?stream=1`, {
    method: 'POST',
    headers: {
      'Content-Type': 'application/json',
      Accept: 'text/event-stream',
      'Idempotency-Key': requestId,
    },
    body: JSON.stringify({ content }),
  });

  const contentType = resp.headers.get('Content-Type') ?? '';
  if (!resp.ok || contentType.includes('application/json')) {
    const body: unknown = await resp.json().catch(() => null);
    if (!resp.ok) {
      const err = body as { error?: { code?: string; message?: string } } | null;
      throw new AgentApiError(
        err?.error?.code ?? 'unknown_error',
        err?.error?.message ?? `请求失败（HTTP ${resp.status}）`,
        resp.status,
      );
    }
    if (!isObject(body) || !isObject(body.message)) {
      throw new AgentApiError('invalid_response', '消息响应无效', 0);
    }
    return { message: parseMessage(body.message), replayed: body.replayed === true };
  }

  if (!resp.body) {
    throw new AgentApiError('invalid_response', '浏览器不支持流式响应读取', 0);
  }

  const reader = resp.body.getReader();
  const decoder = new TextDecoder('utf-8');
  let buffer = '';
  let finalResult: AgentChatResult | null = null;

  const processBlock = (rawBlock: string) => {
    const lines = rawBlock.split(/\r?\n/);
    let eventName = 'message';
    const dataLines: string[] = [];
    for (const line of lines) {
      if (line.startsWith('event:')) {
        eventName = line.slice(6).trim();
      } else if (line.startsWith('data:')) {
        dataLines.push(line.slice(5).trim());
      }
    }
    if (dataLines.length === 0) return;
    const rawData = dataLines.join('\n');
    let parsed: unknown;
    try {
      parsed = JSON.parse(rawData);
    } catch {
      return;
    }
    if (!isObject(parsed)) return;

    if (eventName === 'delta') {
      onDelta({
        reasoning: typeof parsed.reasoning === 'string' ? parsed.reasoning : undefined,
        content: typeof parsed.content === 'string' ? parsed.content : undefined,
      });
    } else if (eventName === 'error') {
      throw new AgentApiError(
        typeof parsed.code === 'string' ? parsed.code : 'stream_error',
        typeof parsed.message === 'string' ? parsed.message : '流式请求失败',
        0,
      );
    } else if (eventName === 'done' && isObject(parsed.message)) {
      finalResult = {
        message: parseMessage(parsed.message),
        replayed: parsed.replayed === true,
      };
    }
  };

  while (true) {
    const { done, value } = await reader.read();
    if (value) {
      buffer += decoder.decode(value, { stream: !done });
      const blocks = buffer.split(/\r?\n\r?\n/);
      buffer = blocks.pop() ?? '';
      for (const block of blocks) {
        if (block.trim()) processBlock(block);
      }
    }
    if (done) {
      if (buffer.trim()) processBlock(buffer);
      break;
    }
  }

  if (!finalResult) {
    throw new AgentApiError('invalid_response', '流式响应提前结束，未收到完整结果', 0);
  }
  return finalResult;
}

function requireOk(body: unknown): void {
  if (!isObject(body) || body.ok !== true) {
    throw new AgentApiError('invalid_response', '响应缺少 ok=true', 0);
  }
}

// stopAgentCall 停止会话在途的模型调用；已接收的部分回复照常保存。
export function stopAgentCall(id: string): Promise<void> {
  return requestJSON(
    `/api/agent/sessions/${encodeURIComponent(id)}/cancel`,
    {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({}),
    },
  ).then(requireOk);
}

// 会话归属写入后由调用方刷新详情，界面不提前假设写入已生效。
export function setAgentSessionProject(id: string, projectId: string): Promise<void> {
  return requestJSON(
    `/api/agent/sessions/${encodeURIComponent(id)}/project`,
    {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ project_id: projectId }),
    },
  ).then(requireOk);
}

export function setAgentSessionModel(id: string, profileId: string): Promise<void> {
  return requestJSON(
    `/api/agent/sessions/${encodeURIComponent(id)}/model`,
    {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ profile_id: profileId }),
    },
  ).then(requireOk);
}

export function deleteAgentSession(id: string): Promise<void> {
  return requestJSON(
    `/api/agent/sessions/${encodeURIComponent(id)}`,
    { method: 'DELETE' },
  ).then(requireOk);
}
