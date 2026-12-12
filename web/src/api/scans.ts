import { ApiError, getJSON, isObject, mutateJSON, optionalString, requireOk, requireString, responseError, sendJSON } from './http';
import { isSourceLocation } from './report';
import type { AttackSurfaceLocation } from './report';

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
  expanded_reason?: string;
  unchanged?: boolean;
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

export interface WorkItemVerdictRef extends AttackSurfaceLocation {
  evidence_id?: string;
}

export interface WorkItemVerdict {
  decision: string;
  reason: string;
  refs: WorkItemVerdictRef[];
}

export interface WorkItemBatchVerdict {
  candidate_id: string;
  target_location?: AttackSurfaceLocation;
  verdict?: WorkItemVerdict;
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
  verdict?: WorkItemVerdict;
  batch_verdicts: WorkItemBatchVerdict[];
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

export interface BusinessContext {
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

export function parseBusinessContext(data: unknown): BusinessContext | undefined {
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

export function parseControlState(value: unknown, invalidMessage?: string): RunControlState {
  if (value === undefined) return 'active';
  if (typeof value === 'string' && controlStates.includes(value as RunControlState)) {
    return value as RunControlState;
  }
  throw new ApiError('invalid_response', invalidMessage ?? `未知控制状态 ${String(value)}`, 0);
}

export function parseGeneration(value: unknown, invalidMessage?: string): number {
  if (value === undefined) return 1;
  if (typeof value === 'number' && Number.isInteger(value) && value >= 1) {
    return value;
  }
  throw new ApiError('invalid_response', invalidMessage ?? '运行版本字段无效', 0);
}

function parseWorkItem(data: unknown, invalidMessage?: string): WorkItem {
  if (!isObject(data)) throw new ApiError('invalid_response', invalidMessage ?? '步骤字段无效', 0);
  const kind = requireString(data, 'kind', invalidMessage);
  if (!workItemKinds.includes(kind as WorkItemKind)) {
    throw new ApiError('invalid_response', invalidMessage ?? `未知步骤阶段 ${kind}`, 0);
  }
  const status = requireString(data, 'status', invalidMessage);
  if (!workItemStatuses.includes(status as WorkItemStatus)) {
    throw new ApiError('invalid_response', invalidMessage ?? `未知步骤状态 ${status}`, 0);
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
    throw new ApiError('invalid_response', invalidMessage ?? '步骤依赖响应无效', 0);
  }
  return value.map((item) => {
    if (!isObject(item)) throw new ApiError('invalid_response', invalidMessage ?? '步骤依赖条目无效', 0);
    return {
      upstream_id: requireString(item, 'upstream_id', invalidMessage),
      downstream_id: requireString(item, 'downstream_id', invalidMessage),
    };
  });
}

function parseWorkItemEvidence(data: unknown): WorkItemEvidence {
  if (!isObject(data)) throw new ApiError('invalid_response', '步骤证据条目无效', 0);
  if (typeof data.start !== 'number' || typeof data.end !== 'number') {
    throw new ApiError('invalid_response', '步骤证据行范围无效', 0);
  }
  return {
    evidence_id: requireString(data, 'evidence_id', '步骤证据响应无效'),
    path: requireString(data, 'path', '步骤证据响应无效'),
    start: data.start,
    end: data.end,
    role: optionalString(data, 'role') ?? '',
    content_sha256: optionalString(data, 'content_sha256') ?? '',
  };
}

function parseWorkItemCall(data: unknown): WorkItemCall {
  if (!isObject(data)) throw new ApiError('invalid_response', '步骤模型调用条目无效', 0);
  return {
    call_id: requireString(data, 'call_id', '步骤模型调用响应无效'),
    purpose: optionalString(data, 'purpose') ?? '',
    status: requireString(data, 'status', '步骤模型调用响应无效'),
    model_name: optionalString(data, 'model_name') ?? '',
    prompt_tokens: typeof data.prompt_tokens === 'number' ? data.prompt_tokens : null,
    completion_tokens: typeof data.completion_tokens === 'number' ? data.completion_tokens : null,
    created_at: requireString(data, 'created_at', '步骤模型调用响应无效'),
  };
}

function parseAgentAssignments(data: unknown): AgentAssignment[] {
  if (!Array.isArray(data)) throw new ApiError('invalid_response', '执行步骤响应无效', 0);
  return data.map((item) => {
    if (!isObject(item)) throw new ApiError('invalid_response', '执行步骤条目无效', 0);
    return {
      work_id: requireString(item, 'work_id'),
      open_question: requireString(item, 'open_question'),
    };
  });
}

function parseWorkItemVerdictRefs(data: unknown): WorkItemVerdictRef[] {
  if (!Array.isArray(data)) return [];
  const refs: WorkItemVerdictRef[] = [];
  for (const item of data) {
    if (!isSourceLocation(item)) continue;
    refs.push({
      path: item.path,
      start: item.start,
      end: item.end,
      evidence_id: optionalString(item, 'evidence_id'),
    });
  }
  return refs;
}

function parseWorkItemVerdict(data: unknown, invalid: string): WorkItemVerdict | undefined {
  if (data === undefined || data === null) return undefined;
  if (!isObject(data)) throw new ApiError('invalid_response', invalid, 0);
  return {
    decision: requireString(data, 'decision', invalid),
    reason: optionalString(data, 'reason') ?? '',
    refs: parseWorkItemVerdictRefs(data.refs),
  };
}

function parseWorkItemBatchVerdicts(data: unknown, invalid: string): WorkItemBatchVerdict[] {
  if (data === undefined || data === null) return [];
  if (!Array.isArray(data)) throw new ApiError('invalid_response', invalid, 0);
  return data.map((item) => {
    if (!isObject(item)) throw new ApiError('invalid_response', invalid, 0);
    return {
      candidate_id: requireString(item, 'candidate_id', invalid),
      target_location: isSourceLocation(item.target_location)
        ? { path: item.target_location.path, start: item.target_location.start, end: item.target_location.end }
        : undefined,
      verdict: parseWorkItemVerdict(item.verdict, invalid),
    };
  });
}

export function parseWorkItemActivity(data: unknown): WorkItemActivity {
  if (data === undefined) return { assignments: [], batch_verdicts: [] };
  const invalid = '执行步骤结果响应无效';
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
          location: isSourceLocation(candidate.location)
            ? { path: candidate.location.path, start: candidate.location.start, end: candidate.location.end }
            : undefined,
        };
      }),
      excluded_count: summary.excluded_count,
      open_count: summary.open_count,
    };
  }
  return {
    open_question: optionalString(data, 'open_question'),
    target_location: isSourceLocation(data.target_location)
      ? { path: data.target_location.path, start: data.target_location.start, end: data.target_location.end }
      : undefined,
    assignments: data.assignments === undefined ? [] : parseAgentAssignments(data.assignments),
    findings,
    verdict: parseWorkItemVerdict(data.verdict, invalid),
    batch_verdicts: parseWorkItemBatchVerdicts(data.batch_verdicts, invalid),
  };
}

export function getAgentPlan(scanId: string, runId: string): Promise<AgentAssignment[]> {
  const path = `/api/scans/${encodeURIComponent(scanId)}/runs/${encodeURIComponent(runId)}/agent-plan`;
  return getJSON(path, (data) => {
    if (!isObject(data)) throw new ApiError('invalid_response', '执行步骤响应无效', 0);
    return parseAgentAssignments(data.assignments);
  });
}

export function getWorkItemDetail(scanId: string, runId: string, workId: string): Promise<WorkItemDetail> {
  const path = `/api/scans/${encodeURIComponent(scanId)}/runs/${encodeURIComponent(runId)}/work-items/${encodeURIComponent(workId)}`;
  return getJSON(path, (data) => {
    if (!isObject(data) || !Array.isArray(data.evidence) || !Array.isArray(data.model_calls)) {
      throw new ApiError('invalid_response', '步骤详情响应无效', 0);
    }
    return {
      work_item: parseWorkItem(data.work_item, '步骤详情响应无效'),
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
      throw new ApiError('invalid_response', invalidMessage ?? '步骤列表响应无效', 0);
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
    expanded_reason: optionalString(data, 'expanded_reason'),
    unchanged: data.unchanged === true,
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
        generation: parseGeneration(data.generation, '控制响应版本无效'),
        status: requireString(data, 'status', '控制响应缺少状态'),
        control_state: parseControlState(data.control_state, '控制响应控制状态无效'),
      };
    },
    failure,
  );
}

export interface SnapshotFile {
  path: string;
  bytes: number;
  sha256: string;
}

export function listSnapshotFiles(scanId: string): Promise<SnapshotFile[]> {
  return getJSON(`/api/scans/${encodeURIComponent(scanId)}/files`, (data) => {
    if (!isObject(data) || !Array.isArray(data.files)) {
      throw new ApiError('invalid_response', '文件列表响应无效', 0);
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
