import { ApiError, getJSON, isObject, optionalString, requireString } from './http';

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

export function asInt(value: unknown): number {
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
