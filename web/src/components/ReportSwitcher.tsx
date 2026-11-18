import { useEffect, useState } from 'react';
import { Alert, Button, Empty, Skeleton, Tabs } from 'antd';
import { CloseOutlined, DownloadOutlined, ExpandOutlined, FileTextOutlined } from '@ant-design/icons';
import { ApiError, getReport, type CandidateAnnotation, type CoverageFile, type RunReport, type ScanRun } from '../api';
import { formatTime, stopReasonLabels } from '../format';
import { coverageRoleLabel, coverageStatusView, modelCallStatusView } from '../status';
import { CopyButton } from './CopyButton';
import { StatusChip } from './StatusChip';
import { AnnotateControls, ReportView, type EvidenceSelection } from './ReportView';
import { GraphWorkbench } from './GraphWorkbench';
import { RunComparePanel } from './RunCompare';
import { ExecutionTimeline } from './ExecutionTimeline';
import type { ScanEventMsg } from '../events';

type ReportTab = 'run' | 'compare' | 'timeline' | 'list' | 'graph' | 'coverage' | 'calls' | 'annotations' | 'export';

// ReportSwitcher 是报告区的数据唯一入口。内联态为摘要：统计条 + 候选
// 预览 + 展开入口；展开后是任务详情页签栏（运行／清单／图谱／覆盖／
// 调用／标注／导出），图谱页签直接在浮层内渲染大画布。全部数据来自
// 一次 getReport；证据原文在图谱内按需懒加载。
export function ReportSwitcher({ scanId, runId, goal, runs, events = [], onOpenRef }: {
  scanId: string;
  runId: string;
  goal: string;
  runs: ScanRun[];
  events?: ScanEventMsg[];
  onOpenRef: (selection: EvidenceSelection) => void;
}) {
  const [report, setReport] = useState<RunReport | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [expanded, setExpanded] = useState(false);
  const [tab, setTab] = useState<ReportTab>('list');

  useEffect(() => {
    let cancelled = false;
    setReport(null);
    setError(null);
    setExpanded(false);
    setTab('list');
    getReport(scanId, runId)
      .then((data) => {
        if (!cancelled) setReport(data);
      })
      .catch((err: Error) => {
        if (!cancelled) setError(err instanceof ApiError ? err.message : '报告加载失败');
      });
    return () => {
      cancelled = true;
    };
  }, [scanId, runId]);

  useEffect(() => {
    if (!expanded) return;
    const onKey = (event: KeyboardEvent) => {
      if (event.key === 'Escape') setExpanded(false);
    };
    document.addEventListener('keydown', onKey);
    return () => document.removeEventListener('keydown', onKey);
  }, [expanded]);

  if (error) {
    return <Alert type="warning" showIcon message="报告暂不可读" description={error} />;
  }
  if (!report) {
    return <Skeleton active paragraph={{ rows: 6 }} />;
  }

  const run = report.run;
  const rep = run.report;
  if (!rep) {
    let description = '该运行没有已保存的报告';
    if (run.status === 'running') description = '审查进行中，报告尚未保存';
    else if (run.failure) description = `审查失败：${run.failure}`;
    return <Empty description={description} />;
  }

  const tokens = report.model_calls.reduce(
    (sum, call) => sum + (call.prompt_tokens ?? 0) + (call.completion_tokens ?? 0),
    0,
  );
  const unknownCalls = report.model_calls.filter(
    (call) => call.prompt_tokens == null || call.completion_tokens == null,
  ).length;
  const coverageFiles = rep.coverage.files ?? [];
  const coverageRead = coverageFiles.filter((file) => !file.unread_reason).length;
  const coverageLabel = coverageFiles.length > 0
    ? `${coverageRead}/${coverageFiles.length}`
    : `${rep.coverage.files_read?.length ?? 0}`;
  const downloadBase = `/api/scans/${encodeURIComponent(scanId)}/runs/${encodeURIComponent(runId)}/report`;

  const statStrip = (
    <div className="ms-stat-strip">
      <div className="ms-stat-card ms-stat-card--error">
        <span className="ms-stat-value ms-mono">{rep.candidates.length}</span>
        <span className="ms-stat-label">候选</span>
      </div>
      <div className="ms-stat-card ms-stat-card--success">
        <span className="ms-stat-value ms-mono">{rep.excluded.length}</span>
        <span className="ms-stat-label">已排除</span>
      </div>
      <div className="ms-stat-card ms-stat-card--warning">
        <span className="ms-stat-value ms-mono">{rep.open_items.length}</span>
        <span className="ms-stat-label">未决</span>
      </div>
      <div className="ms-stat-card">
        <span className="ms-stat-value ms-mono">{coverageLabel}</span>
        <span className="ms-stat-label">覆盖文件</span>
      </div>
      <div className="ms-stat-card">
        <span className="ms-stat-value ms-mono">{report.model_calls.length}</span>
        <span className="ms-stat-label">调用{unknownCalls > 0 ? ` · ${unknownCalls} 未知` : ''}</span>
      </div>
      <div className="ms-stat-card">
        <span className="ms-stat-value ms-mono">{tokens.toLocaleString('zh-CN')}</span>
        <span className="ms-stat-label">token</span>
      </div>
    </div>
  );

  return (
    <div className={`ms-report-switcher${expanded ? ' ms-report-switcher--overlay' : ''}`}>
      <div className="ms-report-topbar">
        <div className="ms-report-topbar-main">
          <span className="ms-report-goal" title={goal || undefined}>{goal || '未填写需求的审查'}</span>
          <span className="ms-report-id ms-mono" title={scanId}>
            scan {scanId.slice(0, 8)}<CopyButton text={scanId} label="复制 scan_id" />
          </span>
          <span className="ms-report-id ms-mono" title={runId}>
            run {runId.slice(0, 8)}<CopyButton text={runId} label="复制 run_id" />
          </span>
        </div>
        <div className="ms-report-topbar-status">
          <span className="ms-badge">{stopReasonLabels[rep.stop_reason] ?? rep.stop_reason}</span>
          {expanded && (
            <>
              <Button href={`${downloadBase}.json`} download type="text" size="small" icon={<DownloadOutlined />} aria-label="下载 JSON 报告" title="下载 JSON 报告" />
              <Button href={`${downloadBase}.md`} download type="text" size="small" icon={<FileTextOutlined />} aria-label="下载 Markdown 报告" title="下载 Markdown 报告" />
            </>
          )}
          <Button
            type="text"
            size="small"
            icon={expanded ? <CloseOutlined /> : <ExpandOutlined />}
            onClick={() => setExpanded((open) => !open)}
          >
            {expanded ? '收起' : '展开核对'}
          </Button>
        </div>
      </div>

      {!expanded ? (
        <>
          {statStrip}
          <div className="ms-report-summary">
            {rep.candidates.length > 0 ? (
              <div className="ms-report-summary-peek">
                {rep.candidates.slice(0, 2).map((candidate, index) => (
                  <span className="ms-report-summary-item" key={`${candidate.location.path}-${index}`}>
                    <span className="ms-mono">{String(index + 1).padStart(2, '0')}</span>{candidate.title}
                  </span>
                ))}
                {rep.candidates.length > 2 && (
                  <span className="ms-report-summary-more">另有 {rep.candidates.length - 2} 条</span>
                )}
              </div>
            ) : (
              <span className="ms-report-summary-text">本次报告没有候选条目，已排除与未决项在展开后查看。</span>
            )}
          </div>
        </>
      ) : (
        <>
          <Tabs
            className="ms-report-tabs"
            activeKey={tab}
            onChange={(key) => setTab(key as ReportTab)}
            size="small"
            items={[
              { key: 'run', label: '运行', children: <RunPanel report={report} runs={runs} /> },
              { key: 'compare', label: '对比', children: <RunComparePanel scanId={scanId} runId={runId} runs={runs} /> },
              { key: 'timeline', label: '时间线', children: <ExecutionTimeline events={events} /> },
              { key: 'list', label: '清单', children: <ReportView report={report} scanId={scanId} runId={runId} onOpenRef={onOpenRef} /> },
              { key: 'graph', label: '图谱', children: <div className="ms-report-graph-host"><GraphWorkbench scanId={scanId} report={report} /></div> },
              { key: 'coverage', label: '覆盖', children: <CoveragePanel files={coverageFiles} fallback={rep.coverage.files_read ?? []} /> },
              { key: 'calls', label: `调用 ${report.model_calls.length}`, children: <CallsPanel report={report} /> },
              { key: 'annotations', label: '标注', children: <AnnotationsPanel report={report} scanId={scanId} runId={runId} /> },
              {
                key: 'export',
                label: '导出',
                children: (
                  <div className="ms-detail-panel">
                    <div className="ms-detail-row">
                      <Button type="primary" icon={<DownloadOutlined />} href={`${downloadBase}.json`} download>下载 JSON</Button>
                      <Button icon={<FileTextOutlined />} href={`${downloadBase}.md`} download>下载 Markdown</Button>
                    </div>
                    <RunMeta run={run} stopReason={rep.stop_reason} />
                  </div>
                ),
              },
            ]}
          />
        </>
      )}
    </div>
  );
}

// RunMeta 运行元信息清单（运行页签与导出页签共用）。
function RunMeta({ run, stopReason }: { run: RunReport['run']; stopReason: string }) {
  return (
    <dl className="ms-meta-list">
      <div><dt>运行编号</dt><dd className="ms-mono">{run.id}<CopyButton text={run.id} label="复制运行编号" /></dd></div>
      <div><dt>状态</dt><dd>{run.status}</dd></div>
      <div><dt>模型</dt><dd className="ms-mono">{run.model}</dd></div>
      <div><dt>停止原因</dt><dd>{stopReasonLabels[stopReason] ?? stopReason}</dd></div>
      <div><dt>开始时间</dt><dd className="ms-mono">{formatTime(run.started_at)}</dd></div>
      {run.finished_at && <div><dt>结束时间</dt><dd className="ms-mono">{formatTime(run.finished_at)}</dd></div>}
      {run.failure && <div><dt>失败原因</dt><dd>{run.failure}</dd></div>}
    </dl>
  );
}

// RunPanel 运行页签：当前运行元信息与同会话的运行列表。
function RunPanel({ report, runs }: { report: RunReport; runs: ScanRun[] }) {
  const run = report.run;
  return (
    <div className="ms-detail-panel">
      <RunMeta run={run} stopReason={run.report!.stop_reason} />
      {runs.length > 0 && (
        <table className="ms-detail-table">
          <thead>
            <tr><th>运行</th><th>状态</th><th>重点</th><th>开始时间</th></tr>
          </thead>
          <tbody>
            {runs.map((item) => (
              <tr key={item.id} className={item.id === run.id ? 'is-current' : undefined}>
                <td className="ms-mono">{item.id.slice(0, 8)}</td>
                <td>{item.status}</td>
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

// CoveragePanel 覆盖页签：逐文件状态表（与覆盖迷你图同源，含精确区间）。
function CoveragePanel({ files, fallback }: { files: CoverageFile[]; fallback: string[] }) {
  if (files.length === 0 && fallback.length === 0) {
    return <Empty description="报告没有覆盖记录" />;
  }
  if (files.length === 0) {
    return (
      <div className="ms-detail-panel">
        <p className="ms-chat-meta">旧格式报告只有已读文件概要。</p>
        <ul className="ms-coverage-list">{fallback.map((path) => <li key={path} className="ms-mono">{path}</li>)}</ul>
      </div>
    );
  }
  return (
    <div className="ms-detail-panel">
      <table className="ms-detail-table">
        <thead>
          <tr><th>文件</th><th>角色</th><th>状态</th><th>已读区间</th><th>行数</th></tr>
        </thead>
        <tbody>
          {files.map((file) => {
            const state = coverageStatusView(file);
            return (
              <tr key={file.path}>
                <td className="ms-mono ms-detail-ellipsis" title={file.path}>{file.path}</td>
                <td>{coverageRoleLabel[file.role] ?? file.role}</td>
                <td><StatusChip view={state} /></td>
                <td className="ms-mono">{file.ranges.map(([s, e]) => `${s}-${e}`).join('、') || '—'}</td>
                <td className="ms-mono">{file.total_lines > 0 ? `${file.read_lines}/${file.total_lines}` : '—'}</td>
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}

// CallsPanel 调用页签：本运行归属的模型调用账本。
function CallsPanel({ report }: { report: RunReport }) {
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
          <tr><th>调用</th><th>状态</th><th>prompt</th><th>completion</th></tr>
        </thead>
        <tbody>
          {report.model_calls.map((call) => {
            const state = modelCallStatusView[call.status] ?? { label: call.status, tone: 'muted' as const };
            return (
              <tr key={call.call_id}>
                <td className="ms-mono">{call.call_id.slice(0, 8)}</td>
                <td><StatusChip view={state} /></td>
                <td className="ms-mono">{call.prompt_tokens ?? '—'}</td>
                <td className="ms-mono">{call.completion_tokens ?? '—'}</td>
              </tr>
            );
          })}
        </tbody>
      </table>
      <p className="ms-chat-meta">已知 token 合计 {tokens.toLocaleString('zh-CN')}；未知用量 {unknown} 条以 — 显示。</p>
    </div>
  );
}

// AnnotationsPanel 标注页签：全部人工判定的汇总与改判。
function AnnotationsPanel({ report, scanId, runId }: { report: RunReport; scanId: string; runId: string }) {
  const rep = report.run.report!;
  const [annotations, setAnnotations] = useState<Record<string, CandidateAnnotation>>(
    () => Object.fromEntries(report.annotations.map((a) => [`${a.kind}:${a.item_index}`, a])),
  );
  const upsert = (kind: CandidateAnnotation['kind'], index: number, next: CandidateAnnotation) => {
    setAnnotations((current) => ({ ...current, [`${kind}:${index}`]: next }));
  };
  const rows: Array<{ kind: CandidateAnnotation['kind']; index: number; title: string }> = [
    ...rep.candidates.map((item, index) => ({ kind: 'candidate' as const, index, title: item.title })),
    ...rep.excluded.map((item, index) => ({ kind: 'excluded' as const, index, title: item.title })),
  ];
  const annotatedCount = rows.filter((row) => annotations[`${row.kind}:${row.index}`]).length;
  return (
    <div className="ms-detail-panel">
      <p className="ms-chat-meta">已判定 {annotatedCount} / {rows.length} 条；判定属人工记录，不进入 Agent 调查上下文。</p>
      {rows.length === 0 && <Empty description="报告没有候选或排除项" />}
      <ul className="ms-anno-list">
        {rows.map((row) => {
          const annotation = annotations[`${row.kind}:${row.index}`];
          return (
            <li key={`${row.kind}:${row.index}`}>
              <span className={`ms-chip ${row.kind === 'candidate' ? 'ms-chip--error' : 'ms-chip--success'}`}>
                {row.kind === 'candidate' ? '候选' : '排除'}
              </span>
              <span className="ms-anno-title ms-detail-ellipsis" title={row.title}>{row.title}</span>
              <AnnotateControls
                scanId={scanId}
                runId={runId}
                kind={row.kind}
                index={row.index}
                annotation={annotation}
                onDone={(next) => upsert(row.kind, row.index, next)}
              />
            </li>
          );
        })}
      </ul>
    </div>
  );
}
