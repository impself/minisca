// API 入口：fetch 封装、外部数据校验与错误结构。内部组件只消费
// 这里确定的类型；服务端错误按 {error:{code,message}} 结构解析。

export interface ScanItem {
  id: string;
  goal: string;
  import_status: 'importing' | 'ready' | 'failed';
  created_at: string;
  project_id?: string;
}

export interface ScanRun {
  id: string;
  status: string;
  focus?: string;
  started_at: string;
  finished_at?: string;
}

export interface ScanDetail extends ScanItem {
  import_error?: string;
  snapshot_digest?: string;
  file_count?: number;
  analyze_paths: string[];
  deny_read_paths: string[];
  runs: ScanRun[];
}

export class ApiError extends Error {
  constructor(
    public code: string,
    message: string,
    public status: number,
  ) {
    super(message);
  }
}

async function getJSON<T>(path: string, validate: (data: unknown) => T): Promise<T> {
  const resp = await fetch(path);
  const body = await resp.json().catch(() => null);
  if (!resp.ok) {
    const err = body as { error?: { code?: string; message?: string } } | null;
    throw new ApiError(
      err?.error?.code ?? 'unknown_error',
      err?.error?.message ?? `请求失败（HTTP ${resp.status}）`,
      resp.status,
    );
  }
  return validate(body);
}

const isObject = (data: unknown): data is Record<string, unknown> =>
  typeof data === 'object' && data !== null && !Array.isArray(data);

function requireString(data: Record<string, unknown>, field: string): string {
  const value = data[field];
  if (typeof value !== 'string') throw new ApiError('invalid_response', `响应字段 ${field} 缺失`, 0);
  return value;
}

function optionalString(data: Record<string, unknown>, field: string): string | undefined {
  const value = data[field];
  return typeof value === 'string' ? value : undefined;
}

const importStatuses = ['importing', 'ready', 'failed'];

function parseScanItem(data: unknown): ScanItem {
  if (!isObject(data)) throw new ApiError('invalid_response', '会话字段无效', 0);
  const status = requireString(data, 'import_status');
  if (!importStatuses.includes(status)) {
    throw new ApiError('invalid_response', `未知导入状态 ${status}`, 0);
  }
  return {
    id: requireString(data, 'id'),
    goal: requireString(data, 'goal'),
    import_status: status as ScanItem['import_status'],
    created_at: requireString(data, 'created_at'),
    project_id: optionalString(data, 'project_id'),
  };
}

export function listScans(offset = 0, query = ''): Promise<{ scans: ScanItem[]; total: number }> {
  const params = new URLSearchParams({ limit: '20', offset: String(offset) });
  if (query) {
    params.set('q', query);
  }
  return getJSON(`/api/scans?${params}`, (data) => {
    if (!isObject(data) || !Array.isArray(data.scans) || typeof data.total !== 'number') {
      throw new ApiError('invalid_response', '会话列表响应无效', 0);
    }
    return { scans: data.scans.map(parseScanItem), total: data.total };
  });
}

export function getScan(id: string): Promise<ScanDetail> {
  return getJSON(`/api/scans/${encodeURIComponent(id)}`, (data) => {
    if (!isObject(data) || !Array.isArray(data.runs)) {
      throw new ApiError('invalid_response', '会话详情响应无效', 0);
    }
    return {
      ...parseScanItem(data),
      import_error: optionalString(data, 'import_error'),
      snapshot_digest: optionalString(data, 'snapshot_digest'),
      file_count: typeof data.file_count === 'number' ? data.file_count : undefined,
      analyze_paths: parseScopePaths(data.analyze_paths),
      deny_read_paths: parseScopePaths(data.deny_read_paths),
      runs: data.runs.map((run) => {
        if (!isObject(run)) throw new ApiError('invalid_response', '运行字段无效', 0);
        return {
          id: requireString(run, 'id'),
          status: requireString(run, 'status'),
          focus: optionalString(run, 'focus'),
          started_at: requireString(run, 'started_at'),
          finished_at: optionalString(run, 'finished_at'),
        };
      }),
    };
  });
}

function parseScopePaths(value: unknown): string[] {
  if (value === undefined) return [];
  if (!Array.isArray(value) || !value.every((path): path is string => typeof path === 'string')) {
    throw new ApiError('invalid_response', '审查范围路径无效', 0);
  }
  return value;
}

export interface CreateScanResult {
  scanId: string;
  importStatus: string;
}

// createScan 提交一个 ZIP 与可选需求。同一次明确提交复用同一 idempotencyKey，
// 服务端按相同键返回原任务或 409。projectId 非空时新会话直接挂到该项目下。
export async function createScan(
  archive: File,
  prompt: string,
  idempotencyKey: string,
  skillIds: string[] = [],
  projectId?: string,
  sourceScope?: { analyze: string[]; denyRead: string[] },
): Promise<CreateScanResult> {
  const form = new FormData();
  form.append('archive', archive);
  if (prompt) {
    form.append('prompt', prompt);
  }
  if (skillIds.length > 0) {
    form.append('skills', skillIds.join(','));
  }
  if (projectId) {
    form.append('project_id', projectId);
  }
  sourceScope?.analyze.forEach((path) => form.append('analyze_paths', path));
  sourceScope?.denyRead.forEach((path) => form.append('deny_read_paths', path));
  const resp = await fetch('/api/scans', {
    method: 'POST',
    headers: { 'Idempotency-Key': idempotencyKey },
    body: form,
  });
  const body = await resp.json().catch(() => null);
  if (!resp.ok) {
    const err = body as { error?: { code?: string; message?: string } } | null;
    throw new ApiError(
      err?.error?.code ?? 'unknown_error',
      err?.error?.message ?? `提交失败（HTTP ${resp.status}）`,
      resp.status,
    );
  }
  if (!isObject(body) || typeof body.scan_id !== 'string') {
    throw new ApiError('invalid_response', '提交响应无效', 0);
  }
  return {
    scanId: body.scan_id,
    importStatus: typeof body.import_status === 'string' ? body.import_status : 'importing',
  };
}

// RunReport 是一次运行的持久原始报告（run 行含 report 字段）。
export interface RunReport {
  run: {
    id: string;
    status: string;
    model: string;
    started_at: string;
    finished_at?: string;
    failure?: string | null;
    report: ScanReportBody | null;
  };
  model_calls: Array<{
    call_id: string;
    status: string;
    prompt_tokens?: number | null;
    completion_tokens?: number | null;
  }>;
  annotations: CandidateAnnotation[];
}

// CandidateAnnotation 是用户对候选（确认／误报）或排除项（排除正确／
// 有误）的人工判定；同一键重复提交覆盖。
export interface CandidateAnnotation {
  kind: 'candidate' | 'excluded';
  item_index: number;
  verdict: 'confirmed' | 'false_positive' | 'correct' | 'incorrect';
  note: string;
}

// annotateRunItem 保存一条人工判定（kind 与 verdict 的合法组合由服务端校验）。
export async function annotateRunItem(scanId: string, runId: string, annotation: CandidateAnnotation): Promise<void> {
  const resp = await fetch(`/api/scans/${encodeURIComponent(scanId)}/runs/${encodeURIComponent(runId)}/annotations`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(annotation),
  });
  if (!resp.ok) {
    const body = await resp.json().catch(() => null);
    const err = body as { error?: { code?: string; message?: string } } | null;
    throw new ApiError(
      err?.error?.code ?? 'unknown_error',
      err?.error?.message ?? `标注失败（HTTP ${resp.status}）`,
      resp.status,
    );
  }
}

export interface ScanReportBody {
  format_version: string;
  stop_reason: string;
  candidates: ReportCandidate[];
  excluded: Array<{ title: string; reason: string; refs?: ReportRef[] }>;
  open_items: Array<{ kind: string; detail: string }>;
  coverage: CoverageBody;
}

// CoverageFile 是单文件的覆盖状态：已读区间、行数与未读原因。
// 旧报告只有 files_read 概要，新报告带逐文件 files 清单。
export interface CoverageFile {
  path: string;
  role: string;
  ranges: [number, number][];
  read_lines: number;
  total_lines: number;
  partial: boolean;
  unread_reason?: string;
}

export interface CoverageBody {
  files?: CoverageFile[];
  files_read?: string[];
  note?: string;
}

export interface ReportCandidate {
  title: string;
  location: { path: string; start: number; end: number };
  description?: string;
  poc?: string;
  verification?: string;
  impact?: string;
  trace?: string;
  refs?: ReportRef[];
}

export interface ReportRef {
  path: string;
  start: number;
  end: number;
  evidence_id?: string;
}

export interface EvidenceDetail {
  evidence_id: string;
  path: string;
  start: number;
  end: number;
  total_lines: number;
  sha256: string;
  lines: string[];
}

// getReport 读取一次运行的持久报告与调用账本（与下载同一份 JSON 导出；
// /report 端点是扁平 run 行，形状不同）。coverage.files 的 ranges 在
// Go 端未读取时序列化为 null，这里归一化为空数组，内部组件不再判空。
export async function getReport(scanId: string, runId: string): Promise<RunReport> {
  return getJSON(
    `/api/scans/${encodeURIComponent(scanId)}/runs/${encodeURIComponent(runId)}/report.json`,
    (data) => {
      if (!isObject(data) || !isObject(data.run) || !Array.isArray(data.model_calls)
        || !Array.isArray(data.annotations)) {
        throw new ApiError('invalid_response', '报告响应无效', 0);
      }
      const report = data.run.report;
      if (report === null || (isObject(report) && Object.keys(report).length === 0)) {
        return { ...data, run: { ...data.run, report: null } } as unknown as RunReport;
      }
      if (!isObject(report) || typeof report.format_version !== 'string'
        || typeof report.stop_reason !== 'string' || !Array.isArray(report.candidates)
        || !Array.isArray(report.excluded) || !Array.isArray(report.open_items)
        || !isObject(report.coverage)) {
        throw new ApiError('invalid_response', '报告内容无效', 0);
      }
      if (Array.isArray(report.coverage.files)) {
        for (const file of report.coverage.files) {
          if (isObject(file) && !Array.isArray(file.ranges)) {
            file.ranges = [];
          }
        }
      }
      return data as unknown as RunReport;
    },
  );
}

// getEvidence 按证据编号回查授权原文与行号。
export async function getEvidence(scanId: string, runId: string, evidenceId: string): Promise<EvidenceDetail> {
  return getJSON(
    `/api/scans/${encodeURIComponent(scanId)}/runs/${encodeURIComponent(runId)}/evidence/${encodeURIComponent(evidenceId)}`,
    (data) => {
      if (!isObject(data) || typeof data.path !== 'string' || !Array.isArray(data.lines)) {
        throw new ApiError('invalid_response', '证据响应无效', 0);
      }
      return {
        evidence_id: requireString(data, 'evidence_id'),
        path: requireString(data, 'path'),
        start: typeof data.start === 'number' ? data.start : 0,
        end: typeof data.end === 'number' ? data.end : 0,
        total_lines: typeof data.total_lines === 'number' ? data.total_lines : 0,
        sha256: requireString(data, 'sha256'),
        lines: data.lines.map(String),
      };
    },
  );
}

// createSampleScan 从服务端公开样例一键导入（重复请求返回原任务）。
export async function createSampleScan(sample: string, goal = ''): Promise<CreateScanResult> {
  const resp = await fetch('/api/scans/sample', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ sample, goal }),
  });
  const body = await resp.json().catch(() => null);
  if (!resp.ok) {
    const err = body as { error?: { code?: string; message?: string } } | null;
    throw new ApiError(
      err?.error?.code ?? 'unknown_error',
      err?.error?.message ?? `提交失败（HTTP ${resp.status}）`,
      resp.status,
    );
  }
  if (!isObject(body) || typeof body.scan_id !== 'string') {
    throw new ApiError('invalid_response', '提交响应无效', 0);
  }
  return {
    scanId: body.scan_id,
    importStatus: typeof body.import_status === 'string' ? body.import_status : 'importing',
  };
}

// startRun 在既有会话上按补充重点发起一次新的审查。idempotencyKey 绑定
// 本次提交内容：内容不变的重试复用同键（服务端返回原运行）；每次成功
// 提交后调用方应换新键，让同文字的下一次发送也按新的明确提交执行。
export async function startRun(scanId: string, focus: string, idempotencyKey: string, skillIds: string[] = []): Promise<string> {
  const resp = await fetch(`/api/scans/${encodeURIComponent(scanId)}/runs`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', 'Idempotency-Key': idempotencyKey },
    body: JSON.stringify({ focus, skill_ids: skillIds }),
  });
  const body = await resp.json().catch(() => null);
  if (!resp.ok) {
    const err = body as { error?: { code?: string; message?: string } } | null;
    throw new ApiError(
      err?.error?.code ?? 'unknown_error',
      err?.error?.message ?? `发起审查失败（HTTP ${resp.status}）`,
      resp.status,
    );
  }
  if (!isObject(body) || typeof body.run_id !== 'string') {
    throw new ApiError('invalid_response', '发起审查响应无效', 0);
  }
  return body.run_id;
}

// ── 平台工作台：技能库、快照浏览、工具注册表 ──

export interface Skill {
  id: string;
  title: string;
  description: string;
  instructions: string;
  icon_key: string;
}

export interface SnapshotFile {
  path: string;
  bytes: number;
  sha256: string;
}

export interface ToolInfo {
  name: string;
  status: string;
  summary: string;
  limits: Record<string, unknown>;
}

export async function listSkills(): Promise<Skill[]> {
  return getJSON('/api/skills', (data) => {
    if (!isObject(data) || !Array.isArray(data.skills)) {
      throw new ApiError('invalid_response', '技能响应无效', 0);
    }
    return data.skills.map((item: unknown) => {
      if (!isObject(item) || typeof item.id !== 'string' || typeof item.title !== 'string'
        || typeof item.instructions !== 'string') {
        throw new ApiError('invalid_response', '技能字段无效', 0);
      }
      return {
        id: item.id,
        title: item.title,
        description: typeof item.description === 'string' ? item.description : '',
        instructions: item.instructions,
        icon_key: typeof item.icon_key === 'string' ? item.icon_key : 'custom',
      };
    });
  });
}

async function mutateSkill(method: string, path: string, body?: unknown): Promise<void> {
  const resp = await fetch(path, {
    method,
    headers: body !== undefined ? { 'Content-Type': 'application/json' } : undefined,
    body: body !== undefined ? JSON.stringify(body) : undefined,
  });
  if (!resp.ok) {
    const errBody = await resp.json().catch(() => null);
    const err = errBody as { error?: { code?: string; message?: string } } | null;
    throw new ApiError(
      err?.error?.code ?? 'unknown_error',
      err?.error?.message ?? `操作失败（HTTP ${resp.status}）`,
      resp.status,
    );
  }
}

export function createSkill(skill: Omit<Skill, 'id'>): Promise<void> {
  return mutateSkill('POST', '/api/skills', skill);
}

export function updateSkill(id: string, skill: Omit<Skill, 'id'>): Promise<void> {
  return mutateSkill('PUT', `/api/skills/${encodeURIComponent(id)}`, skill);
}

export function deleteSkill(id: string): Promise<void> {
  return mutateSkill('DELETE', `/api/skills/${encodeURIComponent(id)}`);
}

export function listSnapshotFiles(scanId: string): Promise<SnapshotFile[]> {
  return getJSON(`/api/scans/${encodeURIComponent(scanId)}/files`, (data) => {
    if (!isObject(data) || !Array.isArray(data.files)) {
      throw new ApiError('invalid_response', '快照清单响应无效', 0);
    }
    return data.files;
  });
}

export function browseSnapshotFile(scanId: string, path: string): Promise<string[]> {
  return getJSON(`/api/scans/${encodeURIComponent(scanId)}/file?path=${encodeURIComponent(path)}`, (data) => {
    if (!isObject(data) || !Array.isArray(data.lines)) {
      throw new ApiError('invalid_response', '文件内容响应无效', 0);
    }
    return data.lines.map(String);
  });
}

export function listTools(): Promise<ToolInfo[]> {
  return getJSON('/api/tools', (data) => {
    if (!isObject(data) || !Array.isArray(data.tools)) {
      throw new ApiError('invalid_response', '工具注册表响应无效', 0);
    }
    return data.tools;
  });
}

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
  timeout_seconds: number;
  enabled: boolean;
  created_at: string;
  updated_at: string;
}

export type ModelProfileInput = Pick<
  ModelProfile, 'name' | 'provider' | 'base_url' | 'model' | 'timeout_seconds' | 'enabled'
>;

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
    timeout_seconds: typeof data.timeout_seconds === 'number' ? data.timeout_seconds : 0,
    enabled: data.enabled === true,
    created_at: requireString(data, 'created_at'),
    updated_at: requireString(data, 'updated_at'),
  };
}

async function sendJSON<T>(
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
    const err = data as { error?: { code?: string; message?: string } } | null;
    throw new ApiError(
      err?.error?.code ?? 'unknown_error',
      err?.error?.message ?? `${failure}（HTTP ${resp.status}）`,
      resp.status,
    );
  }
  return validate(data);
}

function requireOk(data: unknown): void {
  if (!isObject(data) || data.ok !== true) {
    throw new ApiError('invalid_response', '响应缺少 ok=true', 0);
  }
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

export function setScanProject(scanId: string, projectId: string): Promise<void> {
  return sendJSON(
    `/api/scans/${encodeURIComponent(scanId)}/project`,
    'POST',
    { project_id: projectId },
    requireOk,
    '分配项目失败',
  );
}

export function deleteScan(scanId: string): Promise<void> {
  return sendJSON(
    `/api/scans/${encodeURIComponent(scanId)}`,
    'DELETE',
    undefined,
    requireOk,
    '删除审查会话失败',
  );
}
