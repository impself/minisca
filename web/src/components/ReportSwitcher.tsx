import { useEffect, useMemo, useState } from 'react';
import { Alert, Button, Empty, Input, Skeleton, Switch, Tabs, Tooltip } from 'antd';
import {
  DownloadOutlined,
  FileTextOutlined,
  FullscreenExitOutlined,
  FullscreenOutlined,
  SearchOutlined,
} from '@ant-design/icons';
import {
  ApiError,
  browseSnapshotFile,
  getReport,
  listSnapshotFiles,
  type CandidateAnnotation,
  type CoverageFile,
  type RunReport,
  type ScanRun,
  type SnapshotFile,
} from '../api';
import { formatTime, runStatusView, stopReasonLabels } from '../format';
import { coverageRoleLabel, coverageStatusView, modelCallStatusView } from '../status';
import { CopyButton } from './CopyButton';
import { SnapshotCodeViewer } from './EvidenceCode';
import { StatusChip } from './StatusChip';
import {
  AnnotateControls,
  InlineCodeInspector,
  ReportView,
  type CodeInspectionTarget,
  type EvidenceSelection,
} from './ReportView';
import { GraphWorkbench } from './GraphWorkbench';
import { RunComparePanel } from './RunCompare';
import { ExecutionTimeline } from './ExecutionTimeline';
import type { ScanEventMsg } from '../events';

export type ReportTab = 'list' | 'code' | 'graph' | 'timeline' | 'compare' | 'calls' | 'annotations';

export interface ReportSwitcherProps {
  scanId: string;
  runId: string;
  goal: string;
  runs: ScanRun[];
  events?: ScanEventMsg[];
  activeTab?: ReportTab;
  onTabChange?: (tab: ReportTab) => void;
  inspectTarget?: CodeInspectionTarget | null;
  onInspectTarget?: (target: CodeInspectionTarget | null) => void;
  maximized?: boolean;
  onToggleMaximize?: () => void;
  onPrefillFollowUp?: (text: string) => void;
  onOpenRef?: (selection: EvidenceSelection) => void;
}

// SnapshotBrowserPane 渲染当前快照的文件树与只读源码视图，叠加覆盖状态与候选标记。
export function SnapshotBrowserPane({
  scanId,
  coverageFiles,
  candidatePaths,
  selectedPath,
  highlightRange,
  onSelectPath,
}: {
  scanId: string;
  coverageFiles?: CoverageFile[];
  candidatePaths?: Set<string>;
  selectedPath?: string | null;
  highlightRange?: { start: number; end: number };
  onSelectPath?: (path: string) => void;
}) {
  const [files, setFiles] = useState<SnapshotFile[] | null>(null);
  const [filesError, setFilesError] = useState<string | null>(null);
  const [query, setQuery] = useState('');
  const [onlyCoveredOrCand, setOnlyCoveredOrCand] = useState(false);
  const [internalPath, setInternalPath] = useState<string | null>(null);
  const [lines, setLines] = useState<string[] | null>(null);
  const [linesError, setLinesError] = useState<string | null>(null);

  const activePath = selectedPath !== undefined ? selectedPath : internalPath;
  const setActivePath = (path: string) => {
    if (onSelectPath) onSelectPath(path);
    else setInternalPath(path);
  };

  useEffect(() => {
    let cancelled = false;
    setFiles(null);
    setFilesError(null);
    listSnapshotFiles(scanId)
      .then((list) => {
        if (!cancelled) {
          setFiles(list);
          if (!selectedPath && !internalPath && list.length > 0) {
            const firstCand = list.find((f) => candidatePaths?.has(f.path));
            const firstRead = list.find((f) => coverageFiles?.some((c) => c.path === f.path && !c.unread_reason));
            const initial = firstCand ?? firstRead ?? list[0];
            if (initial) setActivePath(initial.path);
          }
        }
      })
      .catch((err: Error) => {
        if (!cancelled) setFilesError(err instanceof ApiError ? err.message : '快照文件清单加载失败');
      });
    return () => {
      cancelled = true;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [scanId]);

  useEffect(() => {
    if (!activePath) {
      setLines(null);
      setLinesError(null);
      return;
    }
    let cancelled = false;
    setLines(null);
    setLinesError(null);
    browseSnapshotFile(scanId, activePath)
      .then((content) => {
        if (!cancelled) setLines(content);
      })
      .catch((err: Error) => {
        if (!cancelled) setLinesError(err instanceof ApiError ? err.message : '文件读取失败');
      });
    return () => {
      cancelled = true;
    };
  }, [scanId, activePath]);

  const covByPath = useMemo(() => {
    const map = new Map<string, CoverageFile>();
    for (const file of coverageFiles ?? []) {
      map.set(file.path, file);
    }
    return map;
  }, [coverageFiles]);

  const tree = useMemo(() => {
    if (!files) return null;
    const q = query.trim().toLowerCase();
    const dirs = new Map<string, SnapshotFile[]>();
    for (const file of files) {
      if (q && !file.path.toLowerCase().includes(q)) continue;
      if (onlyCoveredOrCand) {
        const cov = covByPath.get(file.path);
        const isRead = cov && !cov.unread_reason;
        const hasCand = candidatePaths?.has(file.path);
        if (!isRead && !hasCand) continue;
      }
      const slash = file.path.lastIndexOf('/');
      const dir = slash < 0 ? '' : file.path.slice(0, slash);
      const bucket = dirs.get(dir) ?? [];
      bucket.push(file);
      dirs.set(dir, bucket);
    }
    return [...dirs.entries()].sort(([a], [b]) => a.localeCompare(b));
  }, [files, query, onlyCoveredOrCand, covByPath, candidatePaths]);

  const activeCov = activePath ? covByPath.get(activePath) : undefined;

  return (
    <div className="ms-snapshot-browser">
      <div className="ms-snapshot-tree-pane">
        <div className="ms-snapshot-tree-tools">
          <Input
            allowClear
            size="small"
            prefix={<SearchOutlined />}
            placeholder="过滤文件路径…"
            aria-label="按路径过滤快照文件"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
          />
          {coverageFiles && coverageFiles.length > 0 && (
            <label className="ms-ft-switch">
              <Switch size="small" checked={onlyCoveredOrCand} onChange={setOnlyCoveredOrCand} />
              仅看已读/候选
            </label>
          )}
        </div>
        <div className="ms-code-tree-body">
          {filesError && <Alert type="error" showIcon message={filesError} />}
          {!files && !filesError && <Skeleton active paragraph={{ rows: 8 }} />}
          {tree && tree.map(([dir, entries]) => (
            <div key={dir || '.'} className="ms-code-dir">
              {dir !== '' && <div className="ms-code-dir-name ms-mono">{dir}/</div>}
              {entries.map((file) => {
                const name = file.path.slice(file.path.lastIndexOf('/') + 1);
                const cov = covByPath.get(file.path);
                const hasCand = candidatePaths?.has(file.path);
                const dotCls = !cov
                  ? 'ms-ft-dot--unknown'
                  : cov.role === 'denied'
                    ? 'ms-ft-dot--denied'
                    : cov.unread_reason
                      ? 'ms-ft-dot--unread'
                      : cov.partial
                        ? 'ms-ft-dot--partial'
                        : 'ms-ft-dot--full';
                return (
                  <button
                    type="button"
                    key={file.path}
                    className={`ms-code-file${activePath === file.path ? ' ms-code-file--active' : ''}`}
                    title={file.path}
                    onClick={() => setActivePath(file.path)}
                  >
                    <span className={`ms-ft-dot ${dotCls}`} aria-hidden="true" />
                    <span className="ms-ft-name ms-mono">{name}</span>
                    {hasCand && <span className="ms-ft-flag" title="存在候选问题">!</span>}
                    <span className="ms-code-file-size ms-mono">{Math.max(1, Math.round(file.bytes / 1024))}K</span>
                  </button>
                );
              })}
            </div>
          ))}
          {tree && tree.length === 0 && <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="没有匹配的文件" />}
        </div>
      </div>

      <div className="ms-snapshot-code-pane">
        {!activePath ? (
          <div className="ms-snapshot-code-empty">
            <Empty description="从左侧选择文件浏览源码" />
          </div>
        ) : (
          <>
            <div className="ms-code-bar">
              <div className="ms-snapshot-bar-left">
                <span className="ms-mono">{activePath}</span>
                {activeCov && <StatusChip view={coverageStatusView(activeCov)} />}
                {activeCov && activeCov.ranges.length > 0 && (
                  <span className="ms-mono ms-snapshot-ranges">
                    已读行 {activeCov.ranges.map(([s, e]) => `${s}-${e}`).join('、')}
                  </span>
                )}
              </div>
              <div className="ms-snapshot-bar-right">
                {lines && <span className="ms-mono">{lines.length} 行</span>}
                {lines && <CopyButton text={lines.join('\n')} label="复制文件源码" />}
              </div>
            </div>
            {linesError && <Alert type="error" showIcon message={linesError} />}
            {!lines && !linesError && (
              <div className="ms-snapshot-skeleton">
                <Skeleton active title={false} paragraph={{ rows: 12 }} />
              </div>
            )}
            {lines && (
              <SnapshotCodeViewer
                lines={lines}
                highlightRange={highlightRange}
                readRanges={activeCov?.ranges}
              />
            )}
          </>
        )}
      </div>
    </div>
  );
}

// ReportSwitcher 是右栏多模态审查画布的主体容器：
// 同一份持久报告支撑分诊清单、源码浏览、证据图谱、多轮对比、调用账本与人工标注。
export function ReportSwitcher({
  scanId,
  runId,
  goal,
  runs,
  events = [],
  activeTab,
  onTabChange,
  inspectTarget,
  onInspectTarget,
  maximized = false,
  onToggleMaximize,
  onPrefillFollowUp,
  onOpenRef,
}: ReportSwitcherProps) {
  const [report, setReport] = useState<RunReport | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [internalTab, setInternalTab] = useState<ReportTab>('list');
  const [internalTarget, setInternalTarget] = useState<CodeInspectionTarget | null>(null);

  const tab = activeTab ?? internalTab;
  const setTab = (next: ReportTab) => {
    if (onTabChange) onTabChange(next);
    else setInternalTab(next);
  };

  const currentTarget = inspectTarget !== undefined ? inspectTarget : internalTarget;
  const setTarget = (next: CodeInspectionTarget | null) => {
    if (onInspectTarget) onInspectTarget(next);
    else setInternalTarget(next);
  };

  useEffect(() => {
    let cancelled = false;
    setReport(null);
    setError(null);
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

  if (error) {
    return <Alert type="warning" showIcon message="报告暂不可读" description={error} />;
  }
  if (!report) {
    return (
      <div className="ms-canvas-skeleton">
        <Skeleton active paragraph={{ rows: 8 }} />
      </div>
    );
  }

  const run = report.run;
  const rep = run.report;
  if (!rep) {
    let description = '该运行没有已保存的报告';
    if (run.status === 'running') description = '审查进行中，报告尚未保存';
    else if (run.failure) description = `审查失败：${run.failure}`;
    return (
      <div className="ms-canvas-empty">
        <Empty description={description} />
      </div>
    );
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

  const candidatePaths = new Set(rep.candidates.flatMap((item) => [
    item.location.path,
    ...(item.refs?.map((ref) => ref.path) ?? []),
  ]));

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
    <div className="ms-audit-canvas">
      <div className="ms-report-topbar">
        <div className="ms-report-topbar-main">
          <span className="ms-report-goal" title={goal || undefined}>{goal || '未填写需求的审查'}</span>
          <span className="ms-report-id ms-mono" title={runId}>
            run {runId.slice(0, 8)}<CopyButton text={runId} label="复制 run_id" />
          </span>
        </div>
        <div className="ms-report-topbar-status">
          <span className="ms-badge">{stopReasonLabels[rep.stop_reason] ?? rep.stop_reason}</span>
          <Tooltip title="下载 JSON 报告">
            <Button href={`${downloadBase}.json`} download type="text" size="small" icon={<DownloadOutlined />} aria-label="下载 JSON 报告" />
          </Tooltip>
          <Tooltip title="下载 Markdown 报告">
            <Button href={`${downloadBase}.md`} download type="text" size="small" icon={<FileTextOutlined />} aria-label="下载 Markdown 报告" />
          </Tooltip>
          {onToggleMaximize && (
            <Tooltip title={maximized ? '恢复双栏协作视图' : '最大化审查画布'}>
              <Button
                type="text"
                size="small"
                icon={maximized ? <FullscreenExitOutlined /> : <FullscreenOutlined />}
                onClick={onToggleMaximize}
                aria-label={maximized ? '恢复双栏协作视图' : '最大化审查画布'}
              />
            </Tooltip>
          )}
        </div>
      </div>

      {statStrip}

      <Tabs
        className="ms-report-tabs ms-canvas-tabs"
        activeKey={tab}
        onChange={(key) => setTab(key as ReportTab)}
        size="small"
        items={[
          {
            key: 'list',
            label: `漏洞分诊 (${rep.candidates.length})`,
            children: (
              <div className={`ms-triage-split${currentTarget ? ' ms-triage-split--inspecting' : ''}`}>
                <div className="ms-triage-list-pane">
                  <ReportView
                    report={report}
                    scanId={scanId}
                    runId={runId}
                    activeTarget={currentTarget}
                    onInspectTarget={(next) => setTarget(next)}
                    onOpenRef={(sel) => {
                      onOpenRef?.(sel);
                      setTarget({
                        path: sel.detail.path,
                        start: sel.reference.start,
                        end: sel.reference.end,
                        evidenceId: sel.reference.evidence_id,
                        evidenceDetail: sel.detail,
                        reference: sel.reference,
                      });
                    }}
                    onPrefillFollowUp={onPrefillFollowUp}
                  />
                </div>
                {currentTarget && (
                  <div className="ms-triage-inspector-pane">
                    <InlineCodeInspector
                      scanId={scanId}
                      target={currentTarget}
                      coverageFiles={coverageFiles}
                      onClose={() => setTarget(null)}
                    />
                  </div>
                )}
              </div>
            ),
          },
          {
            key: 'code',
            label: `源码与覆盖 (${coverageLabel})`,
            children: (
              <div className="ms-canvas-code-tab">
                <SnapshotBrowserPane
                  scanId={scanId}
                  coverageFiles={coverageFiles}
                  candidatePaths={candidatePaths}
                  selectedPath={currentTarget?.path}
                  highlightRange={
                    currentTarget?.start !== undefined && currentTarget?.end !== undefined
                      ? { start: currentTarget.start, end: currentTarget.end }
                      : undefined
                  }
                  onSelectPath={(path) => setTarget({ path })}
                />
                {coverageFiles.length > 0 && (
                  <div className="ms-canvas-coverage-drawer">
                    <CoverageTable files={coverageFiles} />
                  </div>
                )}
              </div>
            ),
          },
          {
            key: 'graph',
            label: '证据图谱',
            children: (
              <div className="ms-report-graph-host">
                <GraphWorkbench
                  scanId={scanId}
                  report={report}
                  onInspectTarget={(next) => {
                    // 历史证据无法回查时的快照入口：与分诊视图共用同一个
                    // 检视目标，并切回分诊页签让内联检视器可见。
                    setTarget(next);
                    setTab('list');
                  }}
                />
              </div>
            ),
          },
          {
            key: 'timeline',
            label: '时间线',
            children: <div className="ms-canvas-scroll"><ExecutionTimeline events={events} /></div>,
          },
          {
            key: 'compare',
            label: runs.length > 1 ? `对比 (${runs.length})` : '对比',
            children: <div className="ms-canvas-scroll"><RunComparePanel scanId={scanId} runId={runId} runs={runs} /></div>,
          },
          {
            key: 'calls',
            label: `运行与账本 (${report.model_calls.length})`,
            children: (
              <div className="ms-canvas-scroll">
                <RunPanel report={report} runs={runs} />
                <CallsPanel report={report} />
              </div>
            ),
          },
          {
            key: 'annotations',
            label: '判定与导出',
            children: (
              <div className="ms-canvas-scroll">
                <div className="ms-detail-panel">
                  <div className="ms-detail-row">
                    <Button type="primary" icon={<DownloadOutlined />} href={`${downloadBase}.json`} download>下载 JSON 报告</Button>
                    <Button icon={<FileTextOutlined />} href={`${downloadBase}.md`} download>下载 Markdown 报告</Button>
                  </div>
                </div>
                <AnnotationsPanel report={report} scanId={scanId} runId={runId} />
              </div>
            ),
          },
        ]}
      />
    </div>
  );
}

// CoverageTable 逐文件覆盖状态表。
function CoverageTable({ files }: { files: CoverageFile[] }) {
  return (
    <details className="ms-coverage-details">
      <summary className="ms-coverage-details-summary">
        逐文件覆盖明细（{files.length} 个文件）
      </summary>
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
    </details>
  );
}

function RunMeta({ run, stopReason }: { run: RunReport['run']; stopReason: string }) {
  return (
    <dl className="ms-meta-list">
      <div><dt>运行编号</dt><dd className="ms-mono">{run.id}<CopyButton text={run.id} label="复制运行编号" /></dd></div>
      <div><dt>状态</dt><dd>{runStatusView(run.status).label}</dd></div>
      <div><dt>模型</dt><dd className="ms-mono">{run.model}</dd></div>
      <div><dt>停止原因</dt><dd>{stopReasonLabels[stopReason] ?? stopReason}</dd></div>
      <div><dt>开始时间</dt><dd className="ms-mono">{formatTime(run.started_at)}</dd></div>
      {run.finished_at && <div><dt>结束时间</dt><dd className="ms-mono">{formatTime(run.finished_at)}</dd></div>}
      {run.failure && <div><dt>失败原因</dt><dd>{run.failure}</dd></div>}
    </dl>
  );
}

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
                <td>{runStatusView(item.status).label}</td>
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

function AnnotationsPanel({ report, scanId, runId }: { report: RunReport; scanId: string; runId: string }) {
  const rep = report.run.report!;
  const [annotations, setAnnotations] = useState<Record<string, CandidateAnnotation>>(
    () => Object.fromEntries(report.annotations.map((a) => [`${a.kind}:${a.item_index}`, a])),
  );
  useEffect(() => {
    setAnnotations(Object.fromEntries(report.annotations.map((a) => [`${a.kind}:${a.item_index}`, a])));
  }, [report]);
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
