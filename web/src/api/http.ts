// API 入口：fetch 封装、外部数据校验与错误结构。内部组件只消费
// 这里确定的类型；服务端错误按 {error:{code,message}} 结构解析。

export class ApiError extends Error {
  constructor(
    public code: string,
    message: string,
    public status: number,
  ) {
    super(message);
  }
}

export function responseError(resp: Response, body: unknown, failure = '请求失败'): ApiError {
  const err = body as { error?: { code?: string; message?: string } } | null;
  return new ApiError(
    err?.error?.code ?? 'unknown_error',
    err?.error?.message ?? `${failure}（HTTP ${resp.status}）`,
    resp.status,
  );
}

export async function getJSON<T>(path: string, validate: (data: unknown) => T): Promise<T> {
  const resp = await fetch(path);
  const body = await resp.json().catch(() => null);
  if (!resp.ok) {
    throw responseError(resp, body, '请求失败');
  }
  return validate(body);
}

export const isObject = (data: unknown): data is Record<string, unknown> =>
  typeof data === 'object' && data !== null && !Array.isArray(data);

export function requireString(data: Record<string, unknown>, field: string, invalidMessage?: string): string {
  const value = data[field];
  if (typeof value !== 'string') throw new ApiError('invalid_response', invalidMessage ?? `响应字段 ${field} 缺失`, 0);
  return value;
}

export function optionalString(data: Record<string, unknown>, field: string): string | undefined {
  const value = data[field];
  return typeof value === 'string' ? value : undefined;
}

export async function mutateJSON(method: 'POST' | 'PUT' | 'DELETE', path: string, failure: string, body?: unknown): Promise<void> {
  const resp = await fetch(path, {
    method,
    headers: body !== undefined ? { 'Content-Type': 'application/json' } : undefined,
    body: body !== undefined ? JSON.stringify(body) : undefined,
  });
  if (!resp.ok) {
    const data = await resp.json().catch(() => null);
    throw responseError(resp, data, failure);
  }
}

export async function sendJSON<T>(
  path: string,
  method: 'POST' | 'PUT' | 'DELETE',
  body: unknown,
  validate: (data: unknown) => T,
  failure: string,
): Promise<T> {
  const resp = await fetch(path, {
    method,
    headers: { 'Content-Type': 'application/json' },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  const data: unknown = await resp.json().catch(() => null);
  if (!resp.ok) {
    throw responseError(resp, data, failure);
  }
  return validate(data);
}

export function requireOk(data: unknown): void {
  if (!isObject(data) || data.ok !== true) {
    throw new ApiError('invalid_response', '响应缺少 ok=true', 0);
  }
}
