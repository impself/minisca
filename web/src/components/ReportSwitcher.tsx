import { useEffect, useState } from 'react';
import { Alert, Button, Empty, Segmented, Skeleton } from 'antd';
import { CloseOutlined, DownloadOutlined, ExpandOutlined, FileTextOutlined } from '@ant-design/icons';
import { ApiError, getReport, type RunReport } from '../api';
import { stopReasonLabels } from '../format';
import { CopyButton } from './CopyButton';
import { ReportView, type EvidenceSelection } from './ReportView';
import { GraphWorkbench } from './GraphWorkbench';

type ReportMode = 'list' | 'graph';

// ReportSwitcher 是报告区的数据唯一入口：一次 getReport 读取持久报告，
// 清单与图谱两种视图共享同一份数据；证据原文在图谱内按需懒加载。
export function ReportSwitcher({ scanId, runId, goal, onOpenRef }: {
  scanId: string;
  runId: string;
  goal: string;
  onOpenRef: (selection: EvidenceSelection) => void;
}) {
  const [report, setReport] = useState<RunReport | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [mode, setMode] = useState<ReportMode>('list');
  const [expanded, setExpanded] = useState(false);

  useEffect(() => {
    let cancelled = false;
    setReport(null);
    setError(null);
    setExpanded(false);
    setMode('list');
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

  const closeOverlay = () => {
    setExpanded(false);
    setMode('list');
  };

  useEffect(() => {
    if (!expanded && mode !== 'graph') return;
    const onKey = (event: KeyboardEvent) => {
      if (event.key === 'Escape') closeOverlay();
    };
    document.addEventListener('keydown', onKey);
    return () => document.removeEventListener('keydown', onKey);
  }, [expanded, mode]);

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
  const downloadBase = `/api/scans/${encodeURIComponent(scanId)}/runs/${encodeURIComponent(runId)}/report`;
  const overlay = expanded || mode === 'graph';
  const coveredFiles = rep.coverage.files?.length ?? rep.coverage.files_read?.length ?? 0;

  return (
    <div className={`ms-report-switcher${overlay ? ' ms-report-switcher--overlay' : ''}`}>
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
        <Segmented
          size="small"
          value={mode}
          onChange={(value) => {
            setMode(value as ReportMode);
            if (value === 'graph') setExpanded(true);
          }}
          options={[
            { value: 'list', label: '清单' },
            { value: 'graph', label: '图谱' },
          ]}
        />
        <div className="ms-report-topbar-status">
          <span className="ms-badge ms-badge--error">候选 {rep.candidates.length}</span>
          <span className="ms-badge ms-badge--success">已排除 {rep.excluded.length}</span>
          <span className="ms-badge ms-badge--warning">未决 {rep.open_items.length}</span>
          <span className="ms-badge ms-mono">
            调用 {report.model_calls.length} · {tokens} tok{unknownCalls > 0 ? ` · ${unknownCalls} 条未知` : ''}
          </span>
          <span className="ms-badge">{stopReasonLabels[rep.stop_reason] ?? rep.stop_reason}</span>
          <Button
            type="text"
            size="small"
            icon={overlay ? <CloseOutlined /> : <ExpandOutlined />}
            onClick={() => overlay ? closeOverlay() : setExpanded(true)}
          >
            {overlay ? '收起' : '展开核对'}
          </Button>
          <Button href={`${downloadBase}.json`} download type="text" size="small" icon={<DownloadOutlined />} aria-label="下载 JSON 报告" title="下载 JSON 报告" />
          <Button href={`${downloadBase}.md`} download type="text" size="small" icon={<FileTextOutlined />} aria-label="下载 Markdown 报告" title="下载 Markdown 报告" />
        </div>
      </div>
      {!overlay ? (
        <div className="ms-report-summary">
          <span className="ms-report-summary-text">覆盖 {coveredFiles} 个文件；展开后逐条核对候选与证据原文。</span>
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
      ) : mode === 'list' ? (
        <ReportView report={report} scanId={scanId} runId={runId} onOpenRef={onOpenRef} />
      ) : (
        <GraphWorkbench scanId={scanId} report={report} />
      )}
    </div>
  );
}
