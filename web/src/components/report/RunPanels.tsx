import type { RunReport, ScanRun } from '../../api';
import { formatTime, stopReasonLabels } from '../../format';
import {
  controlStateViewMap,
  modelCallPurposeLabels,
  modelCallStatusView,
  runStatusView,
} from '../../status';
import { CopyButton } from '../CopyButton';
import { StatusChip } from '../StatusChip';

function RunMeta({ run, stopReason }: { run: RunReport['run']; stopReason?: string }) {
  return (
    <dl className="ms-meta-list">
      <div><dt>运行编号</dt><dd className="ms-mono">{run.id}<CopyButton text={run.id} label="复制运行编号" /></dd></div>
      <div><dt>状态</dt><dd>{runStatusView(run.status, run.control_state).label}</dd></div>
      <div><dt>任务代次</dt><dd className="ms-mono">第 {run.generation} 代</dd></div>
      <div><dt>控制状态</dt><dd><StatusChip view={controlStateViewMap[run.control_state]} /></dd></div>
      <div><dt>模型</dt><dd className="ms-mono">{run.model}</dd></div>
      {stopReason && <div><dt>停止原因</dt><dd>{stopReasonLabels[stopReason] ?? stopReason}</dd></div>}
      <div><dt>开始时间</dt><dd className="ms-mono">{formatTime(run.started_at)}</dd></div>
      {run.finished_at && <div><dt>结束时间</dt><dd className="ms-mono">{formatTime(run.finished_at)}</dd></div>}
      {run.failure && <div><dt>失败原因</dt><dd>{run.failure}</dd></div>}
    </dl>
  );
}

export function RunPanel({ report, runs }: { report: RunReport; runs: ScanRun[] }) {
  const run = report.run;
  return (
    <div className="ms-detail-panel">
      <RunMeta run={run} stopReason={run.report?.stop_reason} />
      {runs.length > 0 && (
        <table className="ms-detail-table">
          <thead>
            <tr><th>运行</th><th>状态</th><th>代次</th><th>重点</th><th>开始时间</th></tr>
          </thead>
          <tbody>
            {runs.map((item) => (
              <tr key={item.id} className={item.id === run.id ? 'is-current' : undefined}>
                <td className="ms-mono">{item.id.slice(0, 8)}</td>
                <td>{runStatusView(item.status, item.control_state).label}</td>
                <td className="ms-mono">第 {item.generation} 代</td>
                <td className="ms-detail-ellipsis" title={item.focus}>{item.focus || '—'}</td>
                <td className="ms-mono">{formatTime(item.started_at)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </div>
  );
}

export function CallsPanel({ report }: { report: RunReport }) {
  const tokens = report.model_calls.reduce(
    (sum, call) => sum + (call.prompt_tokens ?? 0) + (call.completion_tokens ?? 0), 0,
  );
  const unknown = report.model_calls.filter(
    (call) => call.prompt_tokens == null || call.completion_tokens == null,
  ).length;
  return (
    <div className="ms-detail-panel">
      <table className="ms-detail-table">
        <thead>
          <tr><th>调用编号</th><th>阶段</th><th>状态</th><th>输入 Token</th><th>输出 Token</th></tr>
        </thead>
        <tbody>
          {report.model_calls.map((call) => {
            const state = modelCallStatusView[call.status] ?? { label: call.status, tone: 'muted' as const };
            const stage = call.purpose ? (modelCallPurposeLabels[call.purpose] ?? call.purpose) : '—';
            return (
              <tr key={call.call_id}>
                <td className="ms-mono">{call.call_id.slice(0, 8)}</td>
                <td>{stage}</td>
                <td><StatusChip view={state} /></td>
                <td className="ms-mono">{call.prompt_tokens ?? '—'}</td>
                <td className="ms-mono">{call.completion_tokens ?? '—'}</td>
              </tr>
            );
          })}
        </tbody>
      </table>
      <p className="ms-chat-meta">已结算合计 {tokens.toLocaleString('zh-CN')} tokens；{unknown > 0 ? `${unknown} 条结果未知以 — 显示。` : '全部调用已结算。'}</p>
    </div>
  );
}
