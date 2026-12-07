import { ApiError, getJSON, isObject, optionalString, requireString } from './http';
import { asInt } from './findings';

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
