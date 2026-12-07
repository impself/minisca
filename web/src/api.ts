// API 入口：fetch 封装、外部数据校验与错误结构。内部组件只消费
// 这里确定的类型；服务端错误按 {error:{code,message}} 结构解析。

export interface AffectedEntrypoint {
  id: string;
  kind: string;
  method?: string;
  route: string;
  handler_symbol?: string;
  path: string;
  start: number;
  end: number;
}

export interface SnapshotDiffSummary {
  base_task_id: string;
  base_commit?: string;
  head_commit?: string;
  added: string[];
  modified: string[];
  deleted: string[];
  affected_entrypoints?: AffectedEntrypoint[];
  affected_entrypoints_status?: 'complete' | 'incomplete' | 'truncated';
}

export interface ScanItem {
  id: string;
  goal: string;
  import_status: 'importing' | 'ready' | 'failed';
  source_kind?: 'zip' | 'git';
  git_commit?: string;
  base_task_id?: string;
  created_at: string;
  project_id?: string;
  running?: boolean;
  paused?: boolean;
  pending_verdicts?: number;
}

export type RunControlState = 'active' | 'paused' | 'cancelled';

export type WorkItemKind = 'plan' | 'investigate' | 'verify' | 'finalize';

export type WorkItemStatus =
  | 'waiting_deps'
  | 'ready'
  | 'running'
  | 'succeeded'
  | 'retry_wait'
  | 'failed'
  | 'skipped'
  | 'cancelled';

export interface WorkEdge {
  upstream_id: string;
  downstream_id: string;
}

export interface WorkItem {
  id: string;
  kind: WorkItemKind;
  work_key: string;
  generation: number;
  status: WorkItemStatus;
  pending_deps: number;
  attempt: number;
  max_attempts: number;
  owner_id?: string;
  updated_at: string;
  started_at?: string;
  finished_at?: string;
  duration_ms?: number;
  evidence_count: number;
  call_count: number;
  total_tokens: number;
}

export interface WorkItemEvidence {
  evidence_id: string;
  path: string;
  start: number;
  end: number;
  role: string;
  content_sha256: string;
}

export interface WorkItemCall {
  call_id: string;
  purpose: string;
  status: string;
  model_name: string;
  prompt_tokens: number | null;
  completion_tokens: number | null;
  created_at: string;
}

export interface AgentAssignment {
  work_id: string;
  open_question: string;
}

export interface WorkItemActivity {
  open_question?: string;
  target_location?: AttackSurfaceLocation;
  assignments: AgentAssignment[];
  findings?: {
    candidates: Array<{ title: string; location?: AttackSurfaceLocation }>;
    excluded_count: number;
    open_count: number;
  };
  verdict?: { decision: string; reason: string };
}

export interface WorkItemDetail {
  work_item: WorkItem;
  evidence: WorkItemEvidence[];
  model_calls: WorkItemCall[];
  activity: WorkItemActivity;
}

export interface StageTiming {
  stage: WorkItemKind;
  item_count: number;
  known_count: number;
  duration_ms?: number;
  call_count: number;
  total_tokens: number;
}

export interface ScanRun {
  id: string;
  status: string;
  generation: number;
  control_state: RunControlState;
  focus?: string;
  used_calls?: number;
  used_tokens?: number;
  pause_reason?: string;
  business_context?: BusinessContext;
  work_items: WorkItem[];
  work_edges: WorkEdge[];
  stage_timings: StageTiming[];
  started_at: string;
  finished_at?: string;
}

export interface BusinessRule {
  id: string;
  text: string;
}

interface BusinessContext {
  rules: BusinessRule[];
}

export interface ScanFlowControlState {
  run_id: string;
  generation: number;
  status: string;
  control_state: RunControlState;
}

export interface ScanDetail extends ScanItem {
  git_url?: string;
  git_ref?: string;
  diff_summary?: SnapshotDiffSummary;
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

export function responseError(resp: Response, body: unknown, failure = '请求失败'): ApiError {
  const err = body as { error?: { code?: string; message?: string } } | null;
  return new ApiError(
    err?.error?.code ?? 'unknown_error',
    err?.error?.message ?? `${failure}（HTTP ${resp.status}）`,
    resp.status,
  );
}

async function getJSON<T>(path: string, validate: (data: unknown) => T): Promise<T> {
  const resp = await fetch(path);
  const body = await resp.json().catch(() => null);
  if (!resp.ok) {
    throw responseError(resp, body, '请求失败');
  }
  return validate(body);
}

export const isObject = (data: unknown): data is Record<string, unknown> =>
  typeof data === 'object' && data !== null && !Array.isArray(data);

function requireString(data: Record<string, unknown>, field: string, invalidMessage?: string): string {
  const value = data[field];
  if (typeof value !== 'string') throw new ApiError('invalid_response', invalidMessage ?? `响应字段 ${field} 缺失`, 0);
  return value;
}

function optionalString(data: Record<string, unknown>, field: string): string | undefined {
  const value = data[field];
  return typeof value === 'string' ? value : undefined;
}

function parseBusinessContext(data: unknown): BusinessContext | undefined {
  if (data == null) return undefined;
  if (!isObject(data) || !Array.isArray(data.rules)) {
    throw new ApiError('invalid_response', '业务规则响应无效', 0);
  }
  return {
    rules: data.rules.map((rule: unknown) => {
      if (!isObject(rule)) throw new ApiError('invalid_response', '业务规则条目无效', 0);
      return { id: requireString(rule, 'id'), text: requireString(rule, 'text') };
    }),
  };
}

const importStatuses = ['importing', 'ready', 'failed'];

function parseScanItem(data: unknown): ScanItem {
  if (!isObject(data)) throw new ApiError('invalid_response', '会话字段无效', 0);
  const status = requireString(data, 'import_status');
  if (!importStatuses.includes(status)) {
    throw new ApiError('invalid_response', `未知导入状态 ${status}`, 0);
  }
  const sourceKind = optionalString(data, 'source_kind');
  return {
    id: requireString(data, 'id'),
    goal: requireString(data, 'goal'),
    import_status: status as ScanItem['import_status'],
    source_kind: sourceKind === 'git' ? 'git' : 'zip',
    git_commit: optionalString(data, 'git_commit'),
    base_task_id: optionalString(data, 'base_task_id'),
    created_at: requireString(data, 'created_at'),
    project_id: optionalString(data, 'project_id'),
    running: data.running === true,
    paused: data.paused === true,
    pending_verdicts: typeof data.pending_verdicts === 'number' ? data.pending_verdicts : undefined,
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

const controlStates: readonly RunControlState[] = ['active', 'paused', 'cancelled'];
const workItemKinds: readonly WorkItemKind[] = ['plan', 'investigate', 'verify', 'finalize'];
const workItemStatuses: readonly WorkItemStatus[] = [
  'waiting_deps',
  'ready',
  'running',
  'succeeded',
  'retry_wait',
  'failed',
  'skipped',
  'cancelled',
];

function parseControlState(value: unknown, invalidMessage?: string): RunControlState {
  if (value === undefined) return 'active';
  if (typeof value === 'string' && controlStates.includes(value as RunControlState)) {
    return value as RunControlState;
  }
  throw new ApiError('invalid_response', invalidMessage ?? `未知控制状态 ${String(value)}`, 0);
}

function parseGeneration(value: unknown, invalidMessage?: string): number {
  if (value === undefined) return 1;
  if (typeof value === 'number' && Number.isInteger(value) && value >= 1) {
    return value;
  }
  throw new ApiError('invalid_response', invalidMessage ?? '运行代次字段无效', 0);
}

function parseWorkItem(data: unknown, invalidMessage?: string): WorkItem {
  if (!isObject(data)) throw new ApiError('invalid_response', invalidMessage ?? '工作项字段无效', 0);
  const kind = requireString(data, 'kind', invalidMessage);
  if (!workItemKinds.includes(kind as WorkItemKind)) {
    throw new ApiError('invalid_response', invalidMessage ?? `未知工作项阶段 ${kind}`, 0);
  }
  const status = requireString(data, 'status', invalidMessage);
  if (!workItemStatuses.includes(status as WorkItemStatus)) {
    throw new ApiError('invalid_response', invalidMessage ?? `未知工作项状态 ${status}`, 0);
  }
  return {
    id: requireString(data, 'id', invalidMessage),
    kind: kind as WorkItemKind,
    work_key: requireString(data, 'work_key', invalidMessage),
    generation: parseGeneration(data.generation, invalidMessage),
    status: status as WorkItemStatus,
    pending_deps: typeof data.pending_deps === 'number' ? data.pending_deps : 0,
    attempt: typeof data.attempt === 'number' ? data.attempt : 0,
    max_attempts: typeof data.max_attempts === 'number' ? data.max_attempts : 0,
    owner_id: optionalString(data, 'owner_id'),
    updated_at: requireString(data, 'updated_at', invalidMessage),
    started_at: optionalString(data, 'started_at'),
    finished_at: optionalString(data, 'finished_at'),
    duration_ms: typeof data.duration_ms === 'number' && data.duration_ms >= 0 ? data.duration_ms : undefined,
    evidence_count: typeof data.evidence_count === 'number' ? data.evidence_count : 0,
    call_count: typeof data.call_count === 'number' ? data.call_count : 0,
    total_tokens: typeof data.total_tokens === 'number' ? data.total_tokens : 0,
  };
}

function parseWorkEdges(value: unknown, invalidMessage?: string): WorkEdge[] {
  if (value === undefined || value === null) return [];
  if (!Array.isArray(value)) {
    throw new ApiError('invalid_response', invalidMessage ?? '工作项依赖响应无效', 0);
  }
  return value.map((item) => {
    if (!isObject(item)) throw new ApiError('invalid_response', invalidMessage ?? '工作项依赖条目无效', 0);
    return {
      upstream_id: requireString(item, 'upstream_id', invalidMessage),
      downstream_id: requireString(item, 'downstream_id', invalidMessage),
    };
  });
}

function parseWorkItemEvidence(data: unknown): WorkItemEvidence {
  if (!isObject(data)) throw new ApiError('invalid_response', '工作项证据条目无效', 0);
  if (typeof data.start !== 'number' || typeof data.end !== 'number') {
    throw new ApiError('invalid_response', '工作项证据行范围无效', 0);
  }
  return {
    evidence_id: requireString(data, 'evidence_id', '工作项证据响应无效'),
    path: requireString(data, 'path', '工作项证据响应无效'),
    start: data.start,
    end: data.end,
    role: optionalString(data, 'role') ?? '',
    content_sha256: optionalString(data, 'content_sha256') ?? '',
  };
}

function parseWorkItemCall(data: unknown): WorkItemCall {
  if (!isObject(data)) throw new ApiError('invalid_response', '工作项模型调用条目无效', 0);
  return {
    call_id: requireString(data, 'call_id', '工作项模型调用响应无效'),
    purpose: optionalString(data, 'purpose') ?? '',
    status: requireString(data, 'status', '工作项模型调用响应无效'),
    model_name: optionalString(data, 'model_name') ?? '',
    prompt_tokens: typeof data.prompt_tokens === 'number' ? data.prompt_tokens : null,
    completion_tokens: typeof data.completion_tokens === 'number' ? data.completion_tokens : null,
    created_at: requireString(data, 'created_at', '工作项模型调用响应无效'),
  };
}

function parseAgentAssignments(data: unknown): AgentAssignment[] {
  if (!Array.isArray(data)) throw new ApiError('invalid_response', 'Agent 分工响应无效', 0);
  return data.map((item) => {
    if (!isObject(item)) throw new ApiError('invalid_response', 'Agent 分工条目无效', 0);
    return {
      work_id: requireString(item, 'work_id'),
      open_question: requireString(item, 'open_question'),
    };
  });
}

function parseWorkItemActivity(data: unknown): WorkItemActivity {
  if (data === undefined) return { assignments: [] };
  const invalid = 'Agent 工作项结果响应无效';
  if (!isObject(data)) throw new ApiError('invalid_response', invalid, 0);
  const summary = data.findings;
  let findings: WorkItemActivity['findings'];
  if (summary !== undefined) {
    if (!isObject(summary) || !Array.isArray(summary.candidates)
      || typeof summary.excluded_count !== 'number' || typeof summary.open_count !== 'number') {
      throw new ApiError('invalid_response', invalid, 0);
    }
    findings = {
      candidates: summary.candidates.map((candidate) => {
        if (!isObject(candidate)) throw new ApiError('invalid_response', invalid, 0);
        return {
          title: requireString(candidate, 'title', invalid),
          location: isSourceLocation(candidate.location) ? candidate.location : undefined,
        };
      }),
      excluded_count: summary.excluded_count,
      open_count: summary.open_count,
    };
  }
  return {
    open_question: optionalString(data, 'open_question'),
    target_location: isSourceLocation(data.target_location) ? data.target_location : undefined,
    assignments: data.assignments === undefined ? [] : parseAgentAssignments(data.assignments),
    findings,
    verdict: isObject(data.verdict) ? {
      decision: requireString(data.verdict, 'decision', invalid),
      reason: requireString(data.verdict, 'reason', invalid),
    } : undefined,
  };
}

export function getAgentPlan(scanId: string, runId: string): Promise<AgentAssignment[]> {
  const path = `/api/scans/${encodeURIComponent(scanId)}/runs/${encodeURIComponent(runId)}/agent-plan`;
  return getJSON(path, (data) => {
    if (!isObject(data)) throw new ApiError('invalid_response', 'Agent 分工响应无效', 0);
    return parseAgentAssignments(data.assignments);
  });
}

export function getWorkItemDetail(scanId: string, runId: string, workId: string): Promise<WorkItemDetail> {
  const path = `/api/scans/${encodeURIComponent(scanId)}/runs/${encodeURIComponent(runId)}/work-items/${encodeURIComponent(workId)}`;
  return getJSON(path, (data) => {
    if (!isObject(data) || !Array.isArray(data.evidence) || !Array.isArray(data.model_calls)) {
      throw new ApiError('invalid_response', '工作项详情响应无效', 0);
    }
    return {
      work_item: parseWorkItem(data.work_item, '工作项详情响应无效'),
      evidence: data.evidence.map(parseWorkItemEvidence),
      model_calls: data.model_calls.map(parseWorkItemCall),
      activity: parseWorkItemActivity(data.activity),
    };
  });
}

function parseStageTimings(value: unknown, invalidMessage?: string): StageTiming[] {
  if (value === undefined || value === null) return [];
  if (!Array.isArray(value)) {
    throw new ApiError('invalid_response', invalidMessage ?? '阶段耗时响应无效', 0);
  }
  return value.map((item) => {
    if (!isObject(item)) throw new ApiError('invalid_response', invalidMessage ?? '阶段耗时条目无效', 0);
    const stage = requireString(item, 'stage', invalidMessage);
    if (!workItemKinds.includes(stage as WorkItemKind)) {
      throw new ApiError('invalid_response', invalidMessage ?? `未知阶段 ${stage}`, 0);
    }
    return {
      stage: stage as WorkItemKind,
      item_count: typeof item.item_count === 'number' ? item.item_count : 0,
      known_count: typeof item.known_count === 'number' ? item.known_count : 0,
      duration_ms: typeof item.duration_ms === 'number' && item.duration_ms >= 0 ? item.duration_ms : undefined,
      call_count: typeof item.call_count === 'number' ? item.call_count : 0,
      total_tokens: typeof item.total_tokens === 'number' ? item.total_tokens : 0,
    };
  });
}

function parseScanRun(data: unknown, invalidMessage?: string): ScanRun {
  if (!isObject(data)) throw new ApiError('invalid_response', invalidMessage ?? '运行字段无效', 0);
  let workItems: WorkItem[] = [];
  if (data.work_items !== undefined) {
    if (!Array.isArray(data.work_items)) {
      throw new ApiError('invalid_response', invalidMessage ?? '工作项列表响应无效', 0);
    }
    workItems = data.work_items.map((item) => parseWorkItem(item, invalidMessage));
  }
  return {
    id: requireString(data, 'id', invalidMessage),
    status: requireString(data, 'status', invalidMessage),
    generation: parseGeneration(data.generation, invalidMessage),
    control_state: parseControlState(data.control_state, invalidMessage),
    focus: optionalString(data, 'focus'),
    used_calls: typeof data.used_calls === 'number' ? data.used_calls : undefined,
    used_tokens: typeof data.used_tokens === 'number' ? data.used_tokens : undefined,
    pause_reason: optionalString(data, 'pause_reason'),
    business_context: parseBusinessContext(data.business_context),
    work_items: workItems,
    work_edges: parseWorkEdges(data.work_edges, invalidMessage),
    stage_timings: parseStageTimings(data.stage_timings, invalidMessage),
    started_at: requireString(data, 'started_at', invalidMessage),
    finished_at: optionalString(data, 'finished_at'),
  };
}

function parseDiffSummary(data: unknown): SnapshotDiffSummary | undefined {
  if (data == null) return undefined;
  if (!isObject(data)) throw new ApiError('invalid_response', '增量差异摘要无效', 0);
  const status = data.affected_entrypoints_status;
  if (status !== undefined && status !== 'complete' && status !== 'incomplete' && status !== 'truncated') {
    throw new ApiError('invalid_response', '受影响入口清单状态无效', 0);
  }
  const parseList = (v: unknown) => (Array.isArray(v) ? v.filter((x): x is string => typeof x === 'string') : []);
  const affected: AffectedEntrypoint[] = Array.isArray(data.affected_entrypoints)
    ? data.affected_entrypoints.filter(isObject).map((ep) => ({
      id: optionalString(ep, 'id') ?? '',
      kind: optionalString(ep, 'kind') ?? '',
      method: optionalString(ep, 'method'),
      route: optionalString(ep, 'route') ?? '',
      handler_symbol: optionalString(ep, 'handler_symbol'),
      path: optionalString(ep, 'path') ?? '',
      start: typeof ep.start === 'number' ? ep.start : 0,
      end: typeof ep.end === 'number' ? ep.end : 0,
    }))
    : [];
  return {
    base_task_id: requireString(data, 'base_task_id', '增量差异基线缺失'),
    base_commit: optionalString(data, 'base_commit'),
    head_commit: optionalString(data, 'head_commit'),
    added: parseList(data.added),
    modified: parseList(data.modified),
    deleted: parseList(data.deleted),
    affected_entrypoints: affected.length > 0 ? affected : undefined,
    affected_entrypoints_status: status,
  };
}

export function getScan(id: string): Promise<ScanDetail> {
  return getJSON(`/api/scans/${encodeURIComponent(id)}`, (data) => {
    if (!isObject(data) || !Array.isArray(data.runs)) {
      throw new ApiError('invalid_response', '会话详情响应无效', 0);
    }
    return {
      ...parseScanItem(data),
      git_url: optionalString(data, 'git_url'),
      git_ref: optionalString(data, 'git_ref'),
      diff_summary: parseDiffSummary(data.diff_summary),
      import_error: optionalString(data, 'import_error'),
      snapshot_digest: optionalString(data, 'snapshot_digest'),
      file_count: typeof data.file_count === 'number' ? data.file_count : undefined,
      analyze_paths: parseScopePaths(data.analyze_paths),
      deny_read_paths: parseScopePaths(data.deny_read_paths),
      runs: data.runs.map((run) => parseScanRun(run)),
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

interface CreateScanResult {
  scanId: string;
  /** true 表示固定提交键已绑定不同内容（换重点或换额度），scanId 指向已有会话。 */
  conflict?: boolean;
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
  baseTaskId?: string,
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
  if (baseTaskId) {
    form.append('base_task_id', baseTaskId);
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
    throw responseError(resp, body, '提交失败');
  }
  if (!isObject(body) || typeof body.scan_id !== 'string') {
    throw new ApiError('invalid_response', '提交响应无效', 0);
  }
  return { scanId: body.scan_id };
}

export async function createGitScan(input: {
  gitUrl: string;
  ref?: string;
  prompt?: string;
  idempotencyKey: string;
  skillIds?: string[];
  projectId?: string;
  baseTaskId?: string;
  sourceScope?: { analyze: string[]; denyRead: string[] };
}): Promise<CreateScanResult> {
  const payload: Record<string, unknown> = {
    git_url: input.gitUrl,
    prompt: input.prompt ?? '',
  };
  if (input.ref) payload.ref = input.ref;
  if (input.projectId) payload.project_id = input.projectId;
  if (input.baseTaskId) payload.base_task_id = input.baseTaskId;
  if (input.skillIds && input.skillIds.length > 0) payload.skill_ids = input.skillIds;
  if (input.sourceScope?.analyze.length) payload.analyze_paths = input.sourceScope.analyze;
  if (input.sourceScope?.denyRead.length) payload.deny_read_paths = input.sourceScope.denyRead;
  const resp = await fetch('/api/scans/git', {
    method: 'POST',
    headers: {
      'Content-Type': 'application/json',
      'Idempotency-Key': input.idempotencyKey,
    },
    body: JSON.stringify(payload),
  });
  const body = await resp.json().catch(() => null);
  if (!resp.ok) {
    throw responseError(resp, body, 'Git 仓库导入失败');
  }
  if (!isObject(body) || typeof body.scan_id !== 'string') {
    throw new ApiError('invalid_response', '提交响应无效', 0);
  }
  return { scanId: body.scan_id };
}

export interface ProbeAssessment {
  call_id: string;
  decision: string;
  category: string;
  line: number;
  reason?: string;
}

export interface ProbeCheck {
  path: string;
  verification_review: {
    status: string;
    work_id: string;
    evidence_id: string;
    model_assessment?: ProbeAssessment;
  };
}

export interface ProbeReportBody {
  kind: 'source-probe' | 'source-review';
  snapshot_digest: string;
  checks: ProbeCheck[];
}

// RunReport 是一次运行的持久原始报告（run 行含 report 字段）。
export interface RunReport {
  run: {
    id: string;
    status: string;
    generation: number;
    control_state: RunControlState;
    model: string;
    started_at: string;
    finished_at?: string;
    failure?: string | null;
    business_context?: BusinessContext;
    report: ScanReportBody | null;
    probe_report?: ProbeReportBody | null;
  };
  model_calls: Array<{
    call_id: string;
    purpose?: string;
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

export function annotateRunItem(scanId: string, runId: string, annotation: CandidateAnnotation): Promise<void> {
  return mutateJSON('POST', `/api/scans/${encodeURIComponent(scanId)}/runs/${encodeURIComponent(runId)}/annotations`, '标注失败', annotation);
}

interface ScanReportBody {
  format_version: string;
  stop_reason: string;
  candidates: ReportCandidate[];
  excluded: Array<ReportFindingEvidence & { title: string; reason: string }>;
  open_items: Array<{ kind: string; detail: string; rule_ids?: string[]; entrypoint_id?: string }>;
  coverage: CoverageBody;
  attack_surface?: AttackSurfaceInventory;
}

export type EntrypointCoverage = 'covered' | 'read_unconcluded' | 'unread';

export interface AttackSurfaceLocation {
  path: string;
  start: number;
  end: number;
}

export interface AttackSurfaceEntry extends AttackSurfaceLocation {
  id: string;
  kind: string;
  method: string;
  route: string;
  handler_symbol: string;
  role: 'primary' | 'auxiliary';
  auth_hints: string[];
  param_hints: string[];
  coverage_status: EntrypointCoverage;
}

export interface AttackSurfaceInventory {
  complete: boolean;
  incomplete_reasons: string[];
  entrypoints: AttackSurfaceEntry[];
  dynamic_notes: Array<AttackSurfaceLocation & { reason: string }>;
  gap_summary: Record<EntrypointCoverage, number>;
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

interface CoverageBody {
  files?: CoverageFile[];
  files_read?: string[];
  note?: string;
}

export interface VerificationReview {
  status: 'confirmed_both' | 'disputed' | 'unverified';
  worker_verdict?: string;
  verifier_verdict?: string;
  work_id?: string;
  reason?: string;
  verifier_refs?: ReportRef[];
}

interface ReportFindingEvidence {
  refs?: ReportRef[];
  rule_ids?: string[];
  trace_steps?: ReportTraceStep[];
}

export interface ReportCandidate extends ReportFindingEvidence {
  title: string;
  location: { path: string; start: number; end: number };
  description?: string;
  poc?: string;
  verification?: string;
  impact?: string;
  trace?: string;
  verification_review?: VerificationReview;
}

export interface ReportRef {
  path: string;
  start: number;
  end: number;
  evidence_id?: string;
}

export interface ReportTraceStep extends ReportRef {
  description: string;
  evidence_id: string;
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

function parseProbeReport(report: Record<string, unknown>): ProbeReportBody | null {
  if ((report.kind !== 'source-probe' && report.kind !== 'source-review') || !Array.isArray(report.checks)) {
    return null;
  }
  const checks: ProbeCheck[] = [];
  for (const item of report.checks) {
    if (!isObject(item) || typeof item.path !== 'string' || !isObject(item.verification_review)) continue;
    const rev = item.verification_review;
    const rawAssess = isObject(rev.model_assessment) ? rev.model_assessment : null;
    checks.push({
      path: item.path,
      verification_review: {
        status: typeof rev.status === 'string' ? rev.status : 'unknown',
        work_id: typeof rev.work_id === 'string' ? rev.work_id : '',
        evidence_id: typeof rev.evidence_id === 'string' ? rev.evidence_id : '',
        model_assessment: rawAssess
          ? {
            call_id: typeof rawAssess.call_id === 'string' ? rawAssess.call_id : '',
            decision: typeof rawAssess.decision === 'string' ? rawAssess.decision : '',
            category: typeof rawAssess.category === 'string' ? rawAssess.category : '',
            line: typeof rawAssess.line === 'number' ? rawAssess.line : 0,
            reason: optionalString(rawAssess, 'reason'),
          }
          : undefined,
      },
    });
  }
  return {
    kind: report.kind,
    snapshot_digest: typeof report.snapshot_digest === 'string' ? report.snapshot_digest : '',
    checks,
  };
}

function isSourceLocation(value: unknown): value is Record<string, unknown> & AttackSurfaceLocation {
  return isObject(value) && typeof value.path === 'string' && value.path !== ''
    && typeof value.start === 'number' && Number.isSafeInteger(value.start) && value.start > 0
    && typeof value.end === 'number' && Number.isSafeInteger(value.end) && value.end >= value.start;
}

function isStringArray(value: unknown): value is string[] {
  return Array.isArray(value) && value.every((item) => typeof item === 'string');
}

function isAttackSurfaceEntry(value: unknown): value is AttackSurfaceEntry {
  return isSourceLocation(value) && typeof value.id === 'string' && value.id !== ''
    && typeof value.kind === 'string' && typeof value.method === 'string' && typeof value.route === 'string'
    && typeof value.handler_symbol === 'string' && (value.role === 'primary' || value.role === 'auxiliary')
    && isStringArray(value.auth_hints) && isStringArray(value.param_hints)
    && (value.coverage_status === 'covered' || value.coverage_status === 'read_unconcluded'
      || value.coverage_status === 'unread');
}

function parseAttackSurface(value: unknown): AttackSurfaceInventory | undefined {
  if (value === undefined) return undefined;
  if (!isObject(value) || typeof value.complete !== 'boolean' || !isStringArray(value.incomplete_reasons)
    || !Array.isArray(value.entrypoints) || !value.entrypoints.every(isAttackSurfaceEntry)
    || !Array.isArray(value.dynamic_notes)
    || !value.dynamic_notes.every((note) => isSourceLocation(note) && typeof note.reason === 'string')
    || !isObject(value.gap_summary)
    || ![value.gap_summary.covered, value.gap_summary.read_unconcluded, value.gap_summary.unread]
      .every((count) => typeof count === 'number' && Number.isSafeInteger(count) && count >= 0)) {
    throw new ApiError('invalid_response', '攻击面清单响应无效', 0);
  }
  return value as unknown as AttackSurfaceInventory;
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
      const runMeta = {
        ...data.run,
        generation: parseGeneration(data.run.generation, '报告运行代次无效'),
        control_state: parseControlState(data.run.control_state, '报告控制状态无效'),
        business_context: parseBusinessContext(data.run.business_context),
      };
      const report = data.run.report;
      if (report === null || (isObject(report) && Object.keys(report).length === 0)) {
        return { ...data, run: { ...runMeta, report: null, probe_report: null } } as unknown as RunReport;
      }
      if (isObject(report)) {
        const probe = parseProbeReport(report);
        if (probe) {
          return { ...data, run: { ...runMeta, report: null, probe_report: probe } } as unknown as RunReport;
        }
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
      for (const item of [...report.candidates, ...report.excluded]) {
        if (!isObject(item)
          || (item.rule_ids != null && (!Array.isArray(item.rule_ids) || !item.rule_ids.every((id) => typeof id === 'string')))
          || (item.trace_steps != null && (!Array.isArray(item.trace_steps) || !item.trace_steps.every(isTraceStep)))) {
          throw new ApiError('invalid_response', '报告证据字段无效', 0);
        }
      }
      for (const item of report.open_items) {
        if (!isObject(item) || (item.entrypoint_id !== undefined && typeof item.entrypoint_id !== 'string')) {
          throw new ApiError('invalid_response', '待核查入口编号无效', 0);
        }
      }
      const attackSurface = parseAttackSurface(report.attack_surface);
      return {
        ...data,
        run: { ...runMeta, report: { ...report, attack_surface: attackSurface }, probe_report: null },
      } as unknown as RunReport;
    },
  );
}

function isTraceStep(data: unknown): data is ReportTraceStep {
  return isObject(data) && typeof data.path === 'string' && typeof data.description === 'string'
    && typeof data.evidence_id === 'string' && typeof data.start === 'number' && typeof data.end === 'number'
    && Number.isInteger(data.start) && Number.isInteger(data.end) && data.start >= 1 && data.end >= data.start;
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
  const payload: Record<string, unknown> = { sample, goal };
  const resp = await fetch('/api/scans/sample', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(payload),
  });
  const body = await resp.json().catch(() => null);
  if (!resp.ok) {
    // 固定提交键冲突：服务端带回已有会话编号，调用方直接打开会话。
    if (resp.status === 409 && isObject(body) && typeof body.scan_id === 'string') {
      return { scanId: body.scan_id, conflict: true };
    }
    throw responseError(resp, body, '提交失败');
  }
  if (!isObject(body) || typeof body.scan_id !== 'string') {
    throw new ApiError('invalid_response', '提交响应无效', 0);
  }
  return { scanId: body.scan_id };
}

// startRun 在既有会话上按补充重点发起一次新的审查。
export async function startRun(
  scanId: string,
  focus: string,
  idempotencyKey: string,
  skillIds: string[] = [],
  carryContext = false,
  businessRules?: string[],
): Promise<string> {
  const payload: Record<string, unknown> = { focus, skill_ids: skillIds };
  if (carryContext) payload.carry_context = true;
  if (businessRules) payload.business_context = { rules: businessRules };
  const resp = await fetch(`/api/scans/${encodeURIComponent(scanId)}/runs`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', 'Idempotency-Key': idempotencyKey },
    body: JSON.stringify(payload),
  });
  const body = await resp.json().catch(() => null);
  if (!resp.ok) {
    throw responseError(resp, body, '发起审查失败');
  }
  if (!isObject(body) || typeof body.run_id !== 'string') {
    throw new ApiError('invalid_response', '发起审查响应无效', 0);
  }
  return body.run_id;
}

export async function resumeRun(scanId: string, runId: string): Promise<ScanRun> {
  const resp = await fetch(`/api/scans/${encodeURIComponent(scanId)}/runs/${encodeURIComponent(runId)}/resume`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: '{}',
  });
  const body = await resp.json().catch(() => null);
  if (!resp.ok) {
    throw responseError(resp, body, '恢复审查失败');
  }
  return parseScanRun(body, '恢复审查响应无效');
}

export function stopPausedRun(scanId: string, runId: string): Promise<void> {
  return mutateJSON('POST', `/api/scans/${encodeURIComponent(scanId)}/runs/${encodeURIComponent(runId)}/stop`, '结束审查失败', {});
}

// pauseRun 请求暂停正在运行的审查：当前轮次结束后生效，进度经检查点保留，
// 之后可以继续审查。受理不代表已暂停，实际状态以 run.paused 事件为准。
export function pauseRun(scanId: string, runId: string): Promise<void> {
  return mutateJSON('POST', `/api/scans/${encodeURIComponent(scanId)}/runs/${encodeURIComponent(runId)}/pause`, '暂停审查失败', {});
}

export function cancelRun(scanId: string, runId: string): Promise<void> {
  return mutateJSON('POST', `/api/scans/${encodeURIComponent(scanId)}/runs/${encodeURIComponent(runId)}/cancel`, '中止审查失败', {});
}

// controlScanFlow 调用 V3 任务控制接口（pause / resume / cancel），按当前代次校验状态。
export function controlScanFlow(
  scanId: string,
  input: { run_id: string; generation: number; action: 'pause' | 'resume' | 'cancel' },
): Promise<ScanFlowControlState> {
  const failure = input.action === 'pause'
    ? '暂停运行失败'
    : input.action === 'resume'
      ? '恢复运行失败'
      : '取消运行失败';
  return sendJSON(
    `/api/scans/${encodeURIComponent(scanId)}/controls`,
    'POST',
    input,
    (data) => {
      if (!isObject(data)) throw new ApiError('invalid_response', '控制响应无效', 0);
      return {
        run_id: requireString(data, 'run_id', '控制响应缺少运行编号'),
        generation: parseGeneration(data.generation, '控制响应代次无效'),
        status: requireString(data, 'status', '控制响应缺少状态'),
        control_state: parseControlState(data.control_state, '控制响应控制状态无效'),
      };
    },
    failure,
  );
}

// ── 平台工作台：技能库、快照浏览、工具注册表 ──

export interface Skill {
  id: string;
  slug: string;
  title: string;
  description: string;
  instructions: string;
  skill_md: string;
  icon_key: string;
  tags: string[];
  source_run_id?: string;
  file_count: number;
  has_scripts: boolean;
}

export interface SkillDraft {
  category: string;
  category_label: string;
  slug: string;
  title: string;
  description: string;
  icon_key: string;
  tags: string[];
  source_run_id: string;
  check_steps: string[];
  false_positive_exclusions: string[];
  skill_md: string;
}

export interface SkillRecommendation {
  skill: Skill;
  matched_tags: string[];
  score: number;
}

export interface SkillRecommendations {
  detected_tags: string[];
  recommendations: SkillRecommendation[];
}

export interface SkillFileMeta {
  path: string;
  size_bytes: number;
  updated_at: string;
}

export interface SkillFile extends SkillFileMeta {
  content: string;
  binary: boolean;
}

export interface SkillDetail extends Skill {
  files: SkillFileMeta[];
}

export interface SkillWriteInput {
  slug?: string;
  title?: string;
  description?: string;
  instructions?: string;
  skill_md?: string;
  icon_key?: string;
  tags?: string[];
  source_run_id?: string;
}

export interface SnapshotFile {
  path: string;
  bytes: number;
  sha256: string;
}

interface SemgrepRuleMeta {
  id: string;
  file: string;
  languages: string[];
  severity: string;
  cwe?: string;
  message: string;
}

export interface SemgrepToolDetails {
  rules_dir: string;
  rules_digest: string;
  error?: string;
  rules: SemgrepRuleMeta[];
}

export interface ToolInfo {
  name: string;
  status: string;
  summary: string;
  limits: Record<string, unknown>;
  details?: Record<string, unknown>;
}

export function parseSemgrepDetails(tool: ToolInfo): SemgrepToolDetails | null {
  if (!isObject(tool.details)) return null;
  const rawRules = Array.isArray(tool.details.rules) ? tool.details.rules : [];
  const rules: SemgrepRuleMeta[] = [];
  for (const item of rawRules) {
    if (!isObject(item) || typeof item.id !== 'string') continue;
    rules.push({
      id: item.id,
      file: typeof item.file === 'string' ? item.file : '',
      languages: Array.isArray(item.languages) ? item.languages.filter((x): x is string => typeof x === 'string') : [],
      severity: typeof item.severity === 'string' ? item.severity : 'WARNING',
      cwe: optionalString(item, 'cwe'),
      message: typeof item.message === 'string' ? item.message : '',
    });
  }
  return {
    rules_dir: typeof tool.details.rules_dir === 'string' ? tool.details.rules_dir : 'rules/semgrep',
    rules_digest: typeof tool.details.rules_digest === 'string' ? tool.details.rules_digest : '',
    error: optionalString(tool.details, 'error'),
    rules,
  };
}

function parseSkill(item: unknown): Skill {
  if (!isObject(item) || typeof item.id !== 'string' || typeof item.title !== 'string'
    || typeof item.instructions !== 'string') {
    throw new ApiError('invalid_response', '技能字段无效', 0);
  }
  return {
    id: item.id,
    slug: typeof item.slug === 'string' ? item.slug : '',
    title: item.title,
    description: typeof item.description === 'string' ? item.description : '',
    instructions: item.instructions,
    skill_md: typeof item.skill_md === 'string' ? item.skill_md : '',
    icon_key: typeof item.icon_key === 'string' ? item.icon_key : 'custom',
    tags: Array.isArray(item.tags) ? item.tags.filter((x): x is string => typeof x === 'string') : [],
    source_run_id: optionalString(item, 'source_run_id'),
    file_count: typeof item.file_count === 'number' ? item.file_count : 0,
    has_scripts: Boolean(item.has_scripts),
  };
}

function parseSkillDetail(data: unknown): SkillDetail {
  const base = parseSkill(data);
  const rawFiles = isObject(data) && Array.isArray(data.files) ? data.files : [];
  const files: SkillFileMeta[] = [];
  for (const f of rawFiles) {
    if (!isObject(f) || typeof f.path !== 'string') continue;
    files.push({
      path: f.path,
      size_bytes: typeof f.size_bytes === 'number' ? f.size_bytes : 0,
      updated_at: typeof f.updated_at === 'string' ? f.updated_at : '',
    });
  }
  return { ...base, files };
}

export async function listSkills(): Promise<Skill[]> {
  return getJSON('/api/skills', (data) => {
    if (!isObject(data) || !Array.isArray(data.skills)) {
      throw new ApiError('invalid_response', '技能响应无效', 0);
    }
    return data.skills.map(parseSkill);
  });
}

export async function getSkill(id: string): Promise<SkillDetail> {
  return getJSON(`/api/skills/${encodeURIComponent(id)}`, parseSkillDetail);
}

export async function generateSkillDraft(
  scanId: string,
  runId: string,
  findingIndex: number,
  category?: string,
): Promise<SkillDraft> {
  const path = `/api/scans/${encodeURIComponent(scanId)}/runs/${encodeURIComponent(runId)}/findings/${findingIndex}/skill-draft`;
  const resp = await fetch(path, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(category ? { category } : {}),
  });
  const body = await resp.json().catch(() => null);
  if (!resp.ok) {
    throw responseError(resp, body, '生成技能草稿失败');
  }
  if (!isObject(body) || !Array.isArray(body.tags) || !Array.isArray(body.check_steps)
    || !Array.isArray(body.false_positive_exclusions)) {
    throw new ApiError('invalid_response', '技能草稿响应无效', 0);
  }
  return {
    category: requireString(body, 'category', '技能草稿响应无效'),
    category_label: requireString(body, 'category_label', '技能草稿响应无效'),
    slug: requireString(body, 'slug', '技能草稿响应无效'),
    title: requireString(body, 'title', '技能草稿响应无效'),
    description: optionalString(body, 'description') ?? '',
    icon_key: optionalString(body, 'icon_key') ?? 'custom',
    tags: body.tags.filter((x): x is string => typeof x === 'string'),
    source_run_id: requireString(body, 'source_run_id', '技能草稿响应无效'),
    check_steps: body.check_steps.filter((x): x is string => typeof x === 'string'),
    false_positive_exclusions: body.false_positive_exclusions.filter((x): x is string => typeof x === 'string'),
    skill_md: requireString(body, 'skill_md', '技能草稿响应无效'),
  };
}

export async function getRecommendedSkills(scanId: string): Promise<SkillRecommendations> {
  return getJSON(`/api/scans/${encodeURIComponent(scanId)}/recommended-skills`, (data) => {
    if (!isObject(data) || !Array.isArray(data.detected_tags) || !Array.isArray(data.recommendations)) {
      throw new ApiError('invalid_response', '推荐技能响应无效', 0);
    }
    return {
      detected_tags: data.detected_tags.filter((x): x is string => typeof x === 'string'),
      recommendations: data.recommendations.map((item) => {
        if (!isObject(item) || !Array.isArray(item.matched_tags)) {
          throw new ApiError('invalid_response', '推荐技能条目无效', 0);
        }
        return {
          skill: parseSkill(item.skill),
          matched_tags: item.matched_tags.filter((x): x is string => typeof x === 'string'),
          score: typeof item.score === 'number' ? item.score : 0,
        };
      }),
    };
  });
}

async function mutateJSON(method: 'POST' | 'PUT' | 'DELETE', path: string, failure: string, body?: unknown): Promise<void> {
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

export async function createSkill(skill: SkillWriteInput): Promise<string> {
  return sendJSON('/api/skills', 'POST', skill, (data) => {
    if (!isObject(data) || typeof data.id !== 'string') {
      throw new ApiError('invalid_response', '新增技能响应无效', 0);
    }
    return data.id;
  }, '新增技能失败');
}

export async function updateSkill(id: string, skill: SkillWriteInput): Promise<SkillDetail> {
  return sendJSON(`/api/skills/${encodeURIComponent(id)}`, 'PUT', skill, parseSkillDetail, '保存技能失败');
}

export function deleteSkill(id: string): Promise<void> {
  return mutateJSON('DELETE', `/api/skills/${encodeURIComponent(id)}`, '删除技能失败');
}

export async function importSkillPackage(file: File, targetSkillId?: string): Promise<SkillDetail> {
  const form = new FormData();
  form.append('file', file);
  if (targetSkillId) {
    form.append('skill_id', targetSkillId);
  }
  const resp = await fetch('/api/skills/import', { method: 'POST', body: form });
  const data = await resp.json().catch(() => null);
  if (!resp.ok) {
    throw responseError(resp, data, '导入技能包失败');
  }
  return parseSkillDetail(data);
}

export function skillExportUrl(id: string): string {
  return `/api/skills/${encodeURIComponent(id)}/export.zip`;
}

export async function getSkillFile(id: string, path: string): Promise<SkillFile> {
  return getJSON(`/api/skills/${encodeURIComponent(id)}/file?path=${encodeURIComponent(path)}`, (data) => {
    if (!isObject(data) || typeof data.path !== 'string' || typeof data.content !== 'string') {
      throw new ApiError('invalid_response', '技能文件响应无效', 0);
    }
    return {
      path: data.path,
      content: data.content,
      binary: data.binary === true,
      size_bytes: typeof data.size_bytes === 'number' ? data.size_bytes : data.content.length,
      updated_at: typeof data.updated_at === 'string' ? data.updated_at : '',
    };
  });
}

export async function upsertSkillFile(id: string, path: string, content: string, binary: boolean): Promise<SkillFile> {
  return sendJSON(`/api/skills/${encodeURIComponent(id)}/file`, 'PUT', { path, content, binary }, (data) => {
    if (!isObject(data) || typeof data.path !== 'string' || typeof data.content !== 'string') {
      throw new ApiError('invalid_response', '保存技能文件响应无效', 0);
    }
    return {
      path: data.path,
      content: data.content,
      binary: data.binary === true,
      size_bytes: typeof data.size_bytes === 'number' ? data.size_bytes : data.content.length,
      updated_at: typeof data.updated_at === 'string' ? data.updated_at : '',
    };
  }, '保存技能文件失败');
}

export function deleteSkillFile(id: string, path: string): Promise<void> {
  return mutateJSON('DELETE', `/api/skills/${encodeURIComponent(id)}/file?path=${encodeURIComponent(path)}`, '删除技能文件失败');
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
    throw responseError(resp, data, failure);
  }
  return validate(data);
}

export function requireOk(data: unknown): void {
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

// ── 漏洞台账与集中用量总览 ──────────────────────────

export interface FindingItem {
  scan_id: string;
  scan_goal: string;
  project_id?: string;
  project_name: string;
  run_id: string;
  run_started_at: string;
  run_status: string;
  item_index: number;
  title: string;
  location: string;
  path: string;
  start_line: number;
  end_line: number;
  description: string;
  poc: string;
  verification: string;
  impact: string;
  has_evidence: boolean;
  review_status: 'confirmed_both' | 'disputed' | 'unverified';
  review_reason?: string;
  verdict: 'pending' | 'confirmed' | 'false_positive';
  note: string;
}

interface FindingsSummary {
  total: number;
  pending: number;
  confirmed: number;
  false_positive: number;
  confirmed_both: number;
  disputed: number;
  unverified: number;
}

export interface FindingsResponse {
  findings: FindingItem[];
  summary: FindingsSummary;
}

interface FindingsQuery {
  scope?: 'latest' | 'all';
  projectId?: string;
  verdict?: string;
  reviewStatus?: string;
  query?: string;
}

function asInt(value: unknown): number {
  return typeof value === 'number' && Number.isFinite(value) ? value : 0;
}

function parseFindingItem(data: unknown): FindingItem {
  if (!isObject(data)) throw new ApiError('invalid_response', '漏洞条目无效', 0);
  const reviewRaw = optionalString(data, 'review_status');
  const reviewStatus: FindingItem['review_status'] =
    reviewRaw === 'confirmed_both' || reviewRaw === 'disputed' ? reviewRaw : 'unverified';
  const verdictRaw = optionalString(data, 'verdict');
  const verdict: FindingItem['verdict'] =
    verdictRaw === 'confirmed' || verdictRaw === 'false_positive' ? verdictRaw : 'pending';
  return {
    scan_id: requireString(data, 'scan_id'),
    scan_goal: optionalString(data, 'scan_goal') ?? '',
    project_id: optionalString(data, 'project_id'),
    project_name: optionalString(data, 'project_name') ?? '',
    run_id: requireString(data, 'run_id'),
    run_started_at: requireString(data, 'run_started_at'),
    run_status: optionalString(data, 'run_status') ?? '',
    item_index: asInt(data.item_index),
    title: optionalString(data, 'title') ?? '',
    location: optionalString(data, 'location') ?? '',
    path: optionalString(data, 'path') ?? '',
    start_line: asInt(data.start_line),
    end_line: asInt(data.end_line),
    description: optionalString(data, 'description') ?? '',
    poc: optionalString(data, 'poc') ?? '',
    verification: optionalString(data, 'verification') ?? '',
    impact: optionalString(data, 'impact') ?? '',
    has_evidence: data.has_evidence === true,
    review_status: reviewStatus,
    review_reason: optionalString(data, 'review_reason'),
    verdict,
    note: optionalString(data, 'note') ?? '',
  };
}

export function listFindings(query: FindingsQuery = {}): Promise<FindingsResponse> {
  const params = new URLSearchParams();
  if (query.scope) params.set('scope', query.scope);
  if (query.projectId) params.set('project_id', query.projectId);
  if (query.verdict) params.set('verdict', query.verdict);
  if (query.reviewStatus) params.set('review_status', query.reviewStatus);
  if (query.query?.trim()) params.set('q', query.query.trim());
  const qs = params.toString();
  return getJSON(`/api/findings${qs ? `?${qs}` : ''}`, (data) => {
    if (!isObject(data) || !Array.isArray(data.findings) || !isObject(data.summary)) {
      throw new ApiError('invalid_response', '漏洞台账响应无效', 0);
    }
    const s = data.summary;
    return {
      findings: data.findings.map(parseFindingItem),
      summary: {
        total: asInt(s.total),
        pending: asInt(s.pending),
        confirmed: asInt(s.confirmed),
        false_positive: asInt(s.false_positive),
        confirmed_both: asInt(s.confirmed_both),
        disputed: asInt(s.disputed),
        unverified: asInt(s.unverified),
      },
    };
  });
}

interface UsageSummary {
  total_calls: number;
  completed_calls: number;
  unknown_calls: number;
  failed_calls: number;
  denied_calls: number;
  in_flight_calls: number;
  prompt_tokens: number;
  completion_tokens: number;
  total_tokens: number;
  reserved_tokens: number;
  agent_calls: number;
  agent_total_tokens: number;
  total_runs: number;
  completed_runs: number;
  failed_runs: number;
  running_runs: number;
}

export interface UsageModelRow {
  model: string;
  calls: number;
  unknown_calls: number;
  prompt_tokens: number;
  completion_tokens: number;
  total_tokens: number;
}

export interface UsagePurposeRow {
  purpose: string;
  calls: number;
  unknown_calls: number;
  prompt_tokens: number;
  completion_tokens: number;
  total_tokens: number;
}

export interface UsageProjectRow {
  project_key: string;
  project_name: string;
  calls: number;
  unknown_calls: number;
  total_tokens: number;
}

interface UsageStopReasonRow {
  reason: string;
  count: number;
}

export interface UsageAnomalyRow {
  call_id: string;
  scan_id?: string;
  scan_goal: string;
  run_id?: string;
  purpose: string;
  status: string;
  reserved_tokens: number;
  created_at: string;
}

export interface UsageOverview {
  summary: UsageSummary;
  by_model: UsageModelRow[];
  by_purpose: UsagePurposeRow[];
  by_project: UsageProjectRow[];
  stop_reasons: UsageStopReasonRow[];
  recent_anomalies: UsageAnomalyRow[];
}

export function getUsageOverview(): Promise<UsageOverview> {
  return getJSON('/api/usage', (data) => {
    if (
      !isObject(data) ||
      !isObject(data.summary) ||
      !Array.isArray(data.by_model) ||
      !Array.isArray(data.by_purpose) ||
      !Array.isArray(data.by_project) ||
      !Array.isArray(data.stop_reasons) ||
      !Array.isArray(data.recent_anomalies)
    ) {
      throw new ApiError('invalid_response', '用量统计响应无效', 0);
    }
    const s = data.summary;
    return {
      summary: {
        total_calls: asInt(s.total_calls),
        completed_calls: asInt(s.completed_calls),
        unknown_calls: asInt(s.unknown_calls),
        failed_calls: asInt(s.failed_calls),
        denied_calls: asInt(s.denied_calls),
        in_flight_calls: asInt(s.in_flight_calls),
        prompt_tokens: asInt(s.prompt_tokens),
        completion_tokens: asInt(s.completion_tokens),
        total_tokens: asInt(s.total_tokens),
        reserved_tokens: asInt(s.reserved_tokens),
        agent_calls: asInt(s.agent_calls),
        agent_total_tokens: asInt(s.agent_total_tokens),
        total_runs: asInt(s.total_runs),
        completed_runs: asInt(s.completed_runs),
        failed_runs: asInt(s.failed_runs),
        running_runs: asInt(s.running_runs),
      },
      by_model: data.by_model.filter(isObject).map((row) => ({
        model: optionalString(row, 'model') ?? '未记录',
        calls: asInt(row.calls),
        unknown_calls: asInt(row.unknown_calls),
        prompt_tokens: asInt(row.prompt_tokens),
        completion_tokens: asInt(row.completion_tokens),
        total_tokens: asInt(row.total_tokens),
      })),
      by_purpose: data.by_purpose.filter(isObject).map((row) => ({
        purpose: optionalString(row, 'purpose') ?? 'unknown',
        calls: asInt(row.calls),
        unknown_calls: asInt(row.unknown_calls),
        prompt_tokens: asInt(row.prompt_tokens),
        completion_tokens: asInt(row.completion_tokens),
        total_tokens: asInt(row.total_tokens),
      })),
      by_project: data.by_project.filter(isObject).map((row) => ({
        project_key: optionalString(row, 'project_key') ?? '__personal',
        project_name: optionalString(row, 'project_name') ?? '个人会话',
        calls: asInt(row.calls),
        unknown_calls: asInt(row.unknown_calls),
        total_tokens: asInt(row.total_tokens),
      })),
      stop_reasons: data.stop_reasons.filter(isObject).map((row) => ({
        reason: optionalString(row, 'reason') ?? 'unknown',
        count: asInt(row.count),
      })),
      recent_anomalies: data.recent_anomalies.filter(isObject).map((row) => ({
        call_id: requireString(row, 'call_id'),
        scan_id: optionalString(row, 'scan_id'),
        scan_goal: optionalString(row, 'scan_goal') ?? '',
        run_id: optionalString(row, 'run_id'),
        purpose: optionalString(row, 'purpose') ?? 'unknown',
        status: optionalString(row, 'status') ?? '',
        reserved_tokens: asInt(row.reserved_tokens),
        created_at: requireString(row, 'created_at'),
      })),
    };
  });
}
