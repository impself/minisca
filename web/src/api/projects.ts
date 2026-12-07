import { ApiError, getJSON, isObject, optionalString, requireOk, requireString, sendJSON } from './http';

// ── 项目与模型配置 ─────────────────────────────────
// 解析时只取公开字段，供应商密钥不进入前端状态；表单也不提供密钥输入。

export interface Project {
  id: string;
  name: string;
  description: string;
  created_at: string;
  updated_at: string;
}

export interface ModelProfile {
  id: string;
  name: string;
  provider: string;
  base_url: string;
  model: string;
  has_api_key: boolean;
  api_key_masked?: string;
  timeout_seconds: number;
  enabled: boolean;
  is_active: boolean;
  created_at: string;
  updated_at: string;
}

export interface ModelProfileInput {
  name: string;
  provider: string;
  base_url: string;
  model: string;
  api_key?: string;
  clear_api_key?: boolean;
  timeout_seconds: number;
  enabled: boolean;
  is_active?: boolean;
}

interface TestModelConnectionInput {
  profile_id?: string;
  provider?: string;
  base_url?: string;
  model?: string;
  api_key?: string;
  timeout_seconds?: number;
}

export interface TestModelConnectionResult {
  ok: boolean;
  latency_ms: number;
  model?: string;
  reply_preview?: string;
  error?: string;
}

function parseProject(data: unknown): Project {
  if (!isObject(data)) throw new ApiError('invalid_response', '项目字段无效', 0);
  return {
    id: requireString(data, 'id'),
    name: requireString(data, 'name'),
    description: optionalString(data, 'description') ?? '',
    created_at: requireString(data, 'created_at'),
    updated_at: requireString(data, 'updated_at'),
  };
}

function parseModelProfile(data: unknown): ModelProfile {
  if (!isObject(data)) throw new ApiError('invalid_response', '模型配置字段无效', 0);
  return {
    id: requireString(data, 'id'),
    name: requireString(data, 'name'),
    provider: requireString(data, 'provider'),
    base_url: optionalString(data, 'base_url') ?? '',
    model: requireString(data, 'model'),
    has_api_key: data.has_api_key === true,
    api_key_masked: optionalString(data, 'api_key_masked'),
    timeout_seconds: typeof data.timeout_seconds === 'number' ? data.timeout_seconds : 0,
    enabled: data.enabled === true,
    is_active: data.is_active === true,
    created_at: requireString(data, 'created_at'),
    updated_at: requireString(data, 'updated_at'),
  };
}

function parseTestModelConnectionResult(data: unknown): TestModelConnectionResult {
  if (!isObject(data)) throw new ApiError('invalid_response', '测试连接响应无效', 0);
  return {
    ok: data.ok === true,
    latency_ms: typeof data.latency_ms === 'number' ? data.latency_ms : 0,
    model: optionalString(data, 'model'),
    reply_preview: optionalString(data, 'reply_preview'),
    error: optionalString(data, 'error'),
  };
}

export function listProjects(query = ''): Promise<{ projects: Project[]; total: number }> {
  const params = new URLSearchParams({ limit: '100', offset: '0' });
  if (query) params.set('q', query);
  return getJSON(`/api/projects?${params}`, (data) => {
    if (!isObject(data) || !Array.isArray(data.projects) || typeof data.total !== 'number') {
      throw new ApiError('invalid_response', '项目列表响应无效', 0);
    }
    return { projects: data.projects.map(parseProject), total: data.total };
  });
}

export function createProject(input: { name: string; description: string }): Promise<Project> {
  return sendJSON('/api/projects', 'POST', input, parseProject, '新建项目失败');
}

export function updateProject(id: string, input: { name: string; description: string }): Promise<void> {
  return sendJSON(`/api/projects/${encodeURIComponent(id)}`, 'PUT', input, requireOk, '更新项目失败');
}

export function deleteProject(id: string): Promise<void> {
  return sendJSON(`/api/projects/${encodeURIComponent(id)}`, 'DELETE', undefined, requireOk, '删除项目失败');
}

export function listModelProfiles(): Promise<ModelProfile[]> {
  return getJSON('/api/model-profiles', (data) => {
    if (!isObject(data) || !Array.isArray(data.profiles)) {
      throw new ApiError('invalid_response', '模型配置响应无效', 0);
    }
    return data.profiles.map(parseModelProfile);
  });
}

export function createModelProfile(input: ModelProfileInput): Promise<ModelProfile> {
  return sendJSON('/api/model-profiles', 'POST', input, parseModelProfile, '新建模型配置失败');
}

export function updateModelProfile(id: string, input: ModelProfileInput): Promise<void> {
  return sendJSON(`/api/model-profiles/${encodeURIComponent(id)}`, 'PUT', input, requireOk, '更新模型配置失败');
}

export function deleteModelProfile(id: string): Promise<void> {
  return sendJSON(`/api/model-profiles/${encodeURIComponent(id)}`, 'DELETE', undefined, requireOk, '删除模型配置失败');
}

export function activateModelProfile(id: string): Promise<ModelProfile> {
  return sendJSON(
    `/api/model-profiles/${encodeURIComponent(id)}/activate`,
    'POST',
    undefined,
    parseModelProfile,
    '切换生效模型配置失败',
  );
}

export function testModelConnection(input: TestModelConnectionInput): Promise<TestModelConnectionResult> {
  return sendJSON(
    '/api/model-profiles/test',
    'POST',
    input,
    parseTestModelConnectionResult,
    '测试模型连接失败',
  );
}
