// API 入口：fetch 封装、外部数据校验与错误结构。内部组件只消费
// 这里确定的类型；服务端错误按 {error:{code,message}} 结构解析。

export interface ScanItem {
  id: string;
  goal: string;
  import_status: 'importing' | 'ready' | 'failed';
  created_at: string;
}

export interface ScanRun {
  id: string;
  status: string;
  started_at: string;
  finished_at?: string;
}

export interface ScanDetail extends ScanItem {
  import_error?: string;
  snapshot_digest?: string;
  file_count?: number;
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
  typeof data === 'object' && data !== null;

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
      runs: data.runs.map((run) => {
        if (!isObject(run)) throw new ApiError('invalid_response', '运行字段无效', 0);
        return {
          id: requireString(run, 'id'),
          status: requireString(run, 'status'),
          started_at: requireString(run, 'started_at'),
          finished_at: optionalString(run, 'finished_at'),
        };
      }),
    };
  });
}

export interface CreateScanResult {
  scanId: string;
  importStatus: string;
}

// createScan 提交一个 ZIP 与可选需求。同一次明确提交复用同一 idempotencyKey，
// 服务端按相同键返回原任务或 409。
export async function createScan(
  archive: File,
  prompt: string,
  idempotencyKey: string,
): Promise<CreateScanResult> {
  const form = new FormData();
  form.append('archive', archive);
  if (prompt) {
    form.append('prompt', prompt);
  }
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
    report: ScanReportBody | null;
  };
  model_calls: Array<{
    call_id: string;
    status: string;
    prompt_tokens?: number;
    completion_tokens?: number;
  }>;
}

export interface ScanReportBody {
  format_version: string;
  stop_reason: string;
  candidates: ReportCandidate[];
  excluded: Array<{ title: string; reason: string; refs?: ReportRef[] }>;
  open_items: Array<{ kind: string; detail: string }>;
  coverage: { files_read?: string[]; note?: string };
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

// getReport 读取一次运行的持久报告与调用账本（走 S30 的 JSON 导出，
// 与下载同一份持久记录；/report 端点是 S21 验收的扁平 run 行，形状不同）。
export async function getReport(scanId: string, runId: string): Promise<RunReport> {
  const data = await getJSON(
    `/api/scans/${encodeURIComponent(scanId)}/runs/${encodeURIComponent(runId)}/report.json`,
    (data) => {
      if (!isObject(data) || !isObject(data.run)) {
        throw new ApiError('invalid_response', '报告响应无效', 0);
      }
      return data;
    },
  );
  return data as unknown as RunReport;
}

// getEvidence 按证据编号回查授权原文与行号。
export async function getEvidence(scanId: string, evidenceId: string): Promise<EvidenceDetail> {
  return getJSON(
    `/api/scans/${encodeURIComponent(scanId)}/evidence/${encodeURIComponent(evidenceId)}`,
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
