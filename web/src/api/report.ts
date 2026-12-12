import { ApiError, getJSON, isObject, mutateJSON, optionalString, requireString } from './http';
import { parseBusinessContext, parseControlState, parseGeneration } from './scans';
import type { BusinessContext, RunControlState } from './scans';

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

export type ProfileBasis = 'source' | 'inferred';
export type ProfileAssumptionKind = 'source' | 'inferred' | 'unknown';

export interface BusinessProfileRole {
  name: string;
  permissions: string;
  basis: ProfileBasis;
  refs: ReportRef[];
}

export interface BusinessProfileFlow {
  name: string;
  assets: string;
  entrypoints: string[];
  basis: ProfileBasis;
  refs: ReportRef[];
}

export interface BusinessProfileTrustBoundary {
  boundary: string;
  detail: string;
  basis: ProfileBasis;
}

export interface BusinessProfileAssumption {
  kind: ProfileAssumptionKind;
  detail: string;
  refs: ReportRef[];
}

export interface BusinessProfile {
  summary: string;
  domain: string;
  roles: BusinessProfileRole[];
  core_flows: BusinessProfileFlow[];
  trust_boundaries: BusinessProfileTrustBoundary[];
  security_assumptions: BusinessProfileAssumption[];
  audit_priorities: string[];
  files_analyzed: string[];
}

export interface AttackChain {
  title: string;
  severity: 'critical' | 'high' | 'medium';
  candidate_indices: number[];
  steps: string[];
  business_impact: string;
}

interface ScanReportBody {
  format_version: string;
  stop_reason: string;
  business_profile?: BusinessProfile;
  attack_chains?: AttackChain[];
  candidates: ReportCandidate[];
  excluded: Array<ReportFindingEvidence & { title: string; reason: string }>;
  open_items: Array<{ kind: string; detail: string; rule_ids?: string[]; entrypoint_id?: string }>;
  coverage: CoverageBody;
  attack_surface?: AttackSurfaceInventory;
  scope_expansions?: Array<{ paths: string[]; reason: string; refs: ReportRef[] }>;
  prior_findings_review?: Array<{
    origin_run_id: string;
    candidate_index: number;
    title: string;
    status: 'fixed' | 'still_present' | 'needs_review' | 'not_rechecked';
    last_result?: 'fixed' | 'still_present';
    reason: string;
    refs?: ReportRef[];
  }>;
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
  status: 'confirmed_both' | 'arbitrated_confirmed' | 'disputed' | 'unverified';
  worker_verdict?: string;
  verifier_verdict?: string;
  work_id?: string;
  reason?: string;
  verifier_refs?: ReportRef[];
  arbiter_verdict?: string;
  arbiter_reason?: string;
  arbiter_refs?: ReportRef[];
}

interface ReportFindingEvidence {
  refs?: ReportRef[];
  rule_ids?: string[];
  trace_steps?: ReportTraceStep[];
}

export interface ReportCandidate extends ReportFindingEvidence {
  title: string;
  location: AttackSurfaceLocation;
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

export function isSourceLocation(value: unknown): value is Record<string, unknown> & AttackSurfaceLocation {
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
        generation: parseGeneration(data.run.generation, '报告运行版本无效'),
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
      const expansions = report.scope_expansions;
      if (expansions !== undefined && (!Array.isArray(expansions) || !expansions.every((entry) =>
        isObject(entry) && isStringArray(entry.paths) && typeof entry.reason === 'string' &&
        Array.isArray(entry.refs) && entry.refs.every((ref) => isSourceLocation(ref) && typeof ref.evidence_id === 'string')))) {
        throw new ApiError('invalid_response', '范围扩大依据无效', 0);
      }
      const reviewed = report.prior_findings_review;
      if (reviewed !== undefined && (!Array.isArray(reviewed) || !reviewed.every((entry) =>
        isObject(entry) && typeof entry.origin_run_id === 'string' && Number.isSafeInteger(entry.candidate_index) &&
        typeof entry.title === 'string' && typeof entry.reason === 'string' &&
        typeof entry.status === 'string' && ['fixed', 'still_present', 'needs_review', 'not_rechecked'].includes(entry.status) &&
        (entry.last_result === undefined || entry.last_result === 'fixed' || entry.last_result === 'still_present') &&
        (entry.refs === undefined || (Array.isArray(entry.refs) &&
          entry.refs.every((ref) => isSourceLocation(ref) && typeof ref.evidence_id === 'string')))))) {
        throw new ApiError('invalid_response', '旧漏洞复核结果无效', 0);
      }
      const attackSurface = parseAttackSurface(report.attack_surface);
      const businessProfile = parseBusinessProfile(report.business_profile);
      const attackChains = parseAttackChains(report.attack_chains);
      return {
        ...data,
        run: {
          ...runMeta,
          report: {
            ...report,
            attack_surface: attackSurface,
            business_profile: businessProfile,
            attack_chains: attackChains,
          },
          probe_report: null,
        },
      } as unknown as RunReport;
    },
  );
}

function parseAttackChains(value: unknown): AttackChain[] | undefined {
  if (!Array.isArray(value)) return undefined;
  const chains: AttackChain[] = [];
  for (const item of value) {
    if (!isObject(item) || typeof item.title !== 'string' || !item.title.trim()) continue;
    const sev = item.severity === 'critical' || item.severity === 'medium' ? item.severity : 'high';
    const indices = Array.isArray(item.candidate_indices)
      ? item.candidate_indices.filter((n): n is number => typeof n === 'number' && Number.isInteger(n) && n >= 0)
      : [];
    const steps = Array.isArray(item.steps)
      ? item.steps.filter((s): s is string => typeof s === 'string' && Boolean(s.trim()))
      : [];
    chains.push({
      title: item.title.trim(),
      severity: sev,
      candidate_indices: indices,
      steps,
      business_impact: typeof item.business_impact === 'string' ? item.business_impact.trim() : '',
    });
  }
  return chains.length > 0 ? chains : undefined;
}

function parseProfileRefs(value: unknown): ReportRef[] {
  if (!Array.isArray(value)) return [];
  const out: ReportRef[] = [];
  for (const item of value) {
    if (!isObject(item) || typeof item.path !== 'string' || typeof item.start !== 'number' || typeof item.end !== 'number') {
      continue;
    }
    out.push({
      path: item.path,
      start: item.start,
      end: item.end,
      evidence_id: optionalString(item, 'evidence_id'),
    });
  }
  return out;
}

function parseBusinessProfile(value: unknown): BusinessProfile | undefined {
  if (!isObject(value) || typeof value.summary !== 'string' || !value.summary.trim()) {
    return undefined;
  }
  const toBasis = (raw: unknown): ProfileBasis => (raw === 'source' ? 'source' : 'inferred');
  const toKind = (raw: unknown): ProfileAssumptionKind => (
    raw === 'source' || raw === 'unknown' ? raw : 'inferred'
  );
  const roles: BusinessProfileRole[] = Array.isArray(value.roles)
    ? value.roles.filter(isObject).map((r) => ({
      name: typeof r.name === 'string' ? r.name : '',
      permissions: typeof r.permissions === 'string' ? r.permissions : '',
      basis: toBasis(r.basis),
      refs: parseProfileRefs(r.refs),
    })).filter((r) => r.name)
    : [];
  const core_flows: BusinessProfileFlow[] = Array.isArray(value.core_flows)
    ? value.core_flows.filter(isObject).map((f) => ({
      name: typeof f.name === 'string' ? f.name : '',
      assets: typeof f.assets === 'string' ? f.assets : '',
      entrypoints: Array.isArray(f.entrypoints) ? f.entrypoints.filter((e): e is string => typeof e === 'string') : [],
      basis: toBasis(f.basis),
      refs: parseProfileRefs(f.refs),
    })).filter((f) => f.name)
    : [];
  const trust_boundaries: BusinessProfileTrustBoundary[] = Array.isArray(value.trust_boundaries)
    ? value.trust_boundaries.filter(isObject).map((t) => ({
      boundary: typeof t.boundary === 'string' ? t.boundary : '',
      detail: typeof t.detail === 'string' ? t.detail : '',
      basis: toBasis(t.basis),
    })).filter((t) => t.boundary)
    : [];
  const security_assumptions: BusinessProfileAssumption[] = Array.isArray(value.security_assumptions)
    ? value.security_assumptions.filter(isObject).map((a) => ({
      kind: toKind(a.kind),
      detail: typeof a.detail === 'string' ? a.detail : '',
      refs: parseProfileRefs(a.refs),
    })).filter((a) => a.detail)
    : [];
  return {
    summary: value.summary.trim(),
    domain: typeof value.domain === 'string' ? value.domain.trim() : '',
    roles,
    core_flows,
    trust_boundaries,
    security_assumptions,
    audit_priorities: Array.isArray(value.audit_priorities)
      ? value.audit_priorities.filter((p): p is string => typeof p === 'string' && Boolean(p.trim()))
      : [],
    files_analyzed: Array.isArray(value.files_analyzed)
      ? value.files_analyzed.filter((f): f is string => typeof f === 'string')
      : [],
  };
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
