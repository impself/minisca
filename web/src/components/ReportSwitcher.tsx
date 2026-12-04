import { memo, useEffect, useMemo, useState } from 'react';
import { Alert, App as AntApp, Button, Collapse, Dropdown, Empty, Input, Skeleton, Switch, Tabs, Tooltip } from 'antd';
import {
  DownloadOutlined,
  DownOutlined,
  FileTextOutlined,
  FullscreenExitOutlined,
  FullscreenOutlined,
  SearchOutlined,
} from '@ant-design/icons';
import {
  ApiError,
  browseSnapshotFile,
  getEvidence,
  getReport,
  listSnapshotFiles,
  type CandidateAnnotation,
  type CoverageFile,
  type ProbeReportBody,
  type RunReport,
  type ScanRun,
  type SnapshotFile,
} from '../api';
import { formatTime, stopReasonLabels } from '../format';
import {
  controlStateViewMap,
  coverageRoleLabel,
  coverageStatusView,
  modelCallPurposeLabels,
  modelCallStatusView,
  runStatusView,
} from '../status';
import { CopyButton } from './CopyButton';
import { AttackSurfacePanel } from './AttackSurfacePanel';
import { SnapshotCodeViewer } from './EvidenceCode';
import { StatusChip } from './StatusChip';
import {
  AnnotateControls,
  InlineCodeInspector,
  ReportView,
  type CodeInspectionTarget,
} from './ReportView';
import { GraphWorkbench } from './GraphWorkbench';
import { RunComparePanel } from './RunCompare';
import { ExecutionTimeline } from './ExecutionTimeline';
import type { ScanEventMsg } from '../events';

export type ReportTab = 'list' | 'code' | 'graph' | 'compare' | 'calls';

interface ReportSwitcherProps {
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
  onStartBusinessReview?: () => void;
  businessReviewBlocked?: boolean;
  onSkillSaved?: () => void;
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
export const ReportSwitcher = memo(function ReportSwitcher({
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
  onStartBusinessReview,
  businessReviewBlocked = false,
  onSkillSaved,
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

  // 人工判定的唯一来源：问题清单与人工审核汇总两个页签都读写这一份，
  // 任一处保存成功后另一处立即一致（修复提示、批量导出、筛选计数同步）。
  // 以报告自带的判定为基底、叠加本页保存过的修改：报告加载完成的那一帧
  // 数据就是对的，不存在「先空后满」的中间帧。修改按运行编号隔离——同一
  // 组件实例在切换运行时不卸载，条目下标在各运行间会复用。
  const [annotationEdits, setAnnotationEdits] = useState<{ runId: string; items: Record<string, CandidateAnnotation> }>(
    { runId: '', items: {} },
  );
  const edits = annotationEdits.runId === runId ? annotationEdits.items : {};
  const annotations = useMemo(() => {
    const merged: Record<string, CandidateAnnotation> = {};
    for (const a of report?.annotations ?? []) {
      merged[`${a.kind}:${a.item_index}`] = a;
    }
    return { ...merged, ...edits };
  }, [report, edits]);
  const changeAnnotation = (kind: CandidateAnnotation['kind'], index: number, next: CandidateAnnotation) => {
    setAnnotationEdits((current) => ({
      runId,
      items: { ...(current.runId === runId ? current.items : {}), [`${kind}:${index}`]: next },
    }));
  };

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
  const currentRun = runs.find((item) => item.id === runId);
  const workItems = currentRun?.work_items ?? [];
  const workEdges = currentRun?.work_edges ?? [];
  const stageTimings = currentRun?.stage_timings ?? [];
  const downloadBase = `/api/scans/${encodeURIComponent(scanId)}/runs/${encodeURIComponent(runId)}/report`;

  if (!rep) {
    const runView = runStatusView(run.status, run.control_state);
    const fallbackTab: 'calls' | 'code' = tab === 'code' ? 'code' : 'calls';
    return (
      <div className="ms-audit-canvas">
        <div className="ms-report-topbar">
          <div className="ms-report-topbar-main">
            <span className="ms-report-goal" title={goal || undefined}>{goal || '全面安全审查'}</span>
            <span className="ms-report-id ms-mono" title={`运行编号 ${runId}`}>
              #{runId.slice(0, 8)}<CopyButton text={runId} label="复制运行编号" />
            </span>
            {(run.generation > 1 || workItems.length > 0) && (
              <span className="ms-badge ms-mono">第 {run.generation} 代</span>
            )}
          </div>
          <div className="ms-report-topbar-status">
            <StatusChip view={runView} />
            <Button size="small" icon={<DownloadOutlined />} href={`${downloadBase}.json`} download>
              JSON
            </Button>
            {onToggleMaximize && (
              <Tooltip title={maximized ? '恢复双栏' : '全屏查看'}>
                <Button
                  type="text"
                  size="small"
                  icon={maximized ? <FullscreenExitOutlined /> : <FullscreenOutlined />}
                  onClick={onToggleMaximize}
                  aria-label={maximized ? '恢复双栏' : '全屏查看'}
                />
              </Tooltip>
            )}
          </div>
        </div>

        <Tabs
          className="ms-report-tabs ms-canvas-tabs"
          activeKey={fallbackTab}
          onChange={(key) => setTab(key as ReportTab)}
          size="small"
          items={[
            {
              key: 'calls',
              label: workItems.length > 0 ? `执行明细 (${workItems.length} 项)` : '执行明细',
              children: (
                <div className="ms-canvas-scroll">
                  {run.probe_report ? (
                    <ProbeReportPanel
                      probe={run.probe_report}
                      scanId={scanId}
                      runId={runId}
                      onInspect={setTarget}
                    />
                  ) : run.control_state === 'cancelled' ? (
                    <Alert
                      type="info"
                      showIcon
                      message="本次运行已取消"
                      description={run.failure || '未完成的工作项已取消，已完成的结果与事件保留备查。'}
                    />
                  ) : run.status === 'failed' ? (
                    <Alert
                      type="error"
                      showIcon
                      message="运行以失败结束"
                      description={run.failure || '该运行没有已保存的报告。'}
                    />
                  ) : run.status !== 'paused' ? (
                    <Empty description={run.status === 'running' ? '审查进行中，报告尚未保存' : '该运行没有已保存的报告'} />
                  ) : null}
                  {currentTarget && (
                    <div className="ms-triage-inspector-pane">
                      <InlineCodeInspector
                        scanId={scanId}
                        target={currentTarget}
                        onClose={() => setTarget(null)}
                      />
                    </div>
                  )}
                  <div className="ms-detail-panel">
                    <ExecutionTimeline
                      events={events}
                      workItems={workItems}
                      workEdges={workEdges}
                      stageTimings={stageTimings}
                      scanId={scanId}
                      runId={runId}
                      generation={run.generation}
                      controlState={run.control_state}
                      onInspectTarget={setTarget}
                    />
                  </div>
                  <RunPanel report={report} runs={runs} />
                  {report.model_calls.length > 0 && <CallsPanel report={report} />}
                </div>
              ),
            },
            {
              key: 'code',
              label: '源码浏览',
              children: (
                <div className="ms-canvas-code-tab">
                  <SnapshotBrowserPane
                    scanId={scanId}
                    selectedPath={currentTarget?.path}
                    highlightRange={
                      currentTarget?.start !== undefined && currentTarget?.end !== undefined
                        ? { start: currentTarget.start, end: currentTarget.end }
                        : undefined
                    }
                    onSelectPath={(path) => setTarget({ path })}
                  />
                </div>
              ),
            },
          ]}
        />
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

  const candidatePaths = new Set(rep.candidates.flatMap((item) => [
    item.location.path,
    ...(item.refs?.map((ref) => ref.path) ?? []),
  ]));

  const effectiveTab = tab === 'compare' && runs.length <= 1 ? 'list' : tab;

  const statStrip = (
    <div className="ms-stat-summary">
      <div className="ms-stat-strip">
        <div className="ms-stat-card ms-stat-card--error">
          <span className="ms-stat-value ms-mono">{rep.candidates.length}</span>
          <span className="ms-stat-label">发现问题</span>
        </div>
        <div className="ms-stat-card ms-stat-card--success">
          <span className="ms-stat-value ms-mono">{rep.excluded.length}</span>
          <span className="ms-stat-label">已排除</span>
        </div>
        <div className="ms-stat-card ms-stat-card--warning">
          <span className="ms-stat-value ms-mono">{rep.open_items.length}</span>
          <span className="ms-stat-label">待确认</span>
        </div>
        <div className="ms-stat-card">
          <span className="ms-stat-value ms-mono">{coverageLabel}</span>
          <span className="ms-stat-label">已读文件</span>
        </div>
      </div>
      <div className="ms-stat-usage">
        <span>
          模型调用 <strong className="ms-mono">{report.model_calls.length}</strong> 次
          {unknownCalls > 0 ? `（${unknownCalls} 次结果未知）` : ''}
          {' · '}消耗 <strong className="ms-mono">{tokens.toLocaleString('zh-CN')}</strong> tokens
        </span>
      </div>
    </div>
  );

  const exportMenu = {
    items: [
      {
        key: 'md',
        icon: <FileTextOutlined />,
        label: <a href={`${downloadBase}.md`} download>导出 Markdown 报告</a>,
      },
      {
        key: 'json',
        icon: <DownloadOutlined />,
        label: <a href={`${downloadBase}.json`} download>导出 JSON 数据</a>,
      },
    ],
  };

  const tabItems = [
    {
      key: 'list',
      label: `问题清单 (${rep.candidates.length})`,
      children: (
        <div className={`ms-triage-split${currentTarget ? ' ms-triage-split--inspecting' : ''}`}>
          <div className="ms-triage-list-pane">
            <ReportView
              report={report}
              scanId={scanId}
              runId={runId}
              annotations={annotations}
              onAnnotationChange={changeAnnotation}
              activeTarget={currentTarget}
              onInspectTarget={setTarget}
              onPrefillFollowUp={onPrefillFollowUp}
              onSkillSaved={onSkillSaved}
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
      label: `源码浏览 (${coverageLabel})`,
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
          {rep.attack_surface && (
            <div className="ms-canvas-coverage-drawer">
              <AttackSurfacePanel
                inventory={rep.attack_surface}
                onInspect={({ path, start, end }) => {
                  setTarget({ path, start, end });
                  setTab('list');
                }}
                onPrefillFollowUp={onPrefillFollowUp}
              />
            </div>
          )}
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
              setTarget(next);
              setTab('list');
            }}
          />
        </div>
      ),
    },
    ...(runs.length > 1 ? [{
      key: 'compare',
      label: `多轮对比 (${runs.length})`,
      children: <div className="ms-canvas-scroll"><RunComparePanel scanId={scanId} runId={runId} runs={runs} /></div>,
    }] : []),
    {
      key: 'calls',
      label: '执行明细',
      children: (
        <div className="ms-canvas-scroll">
          <RunPanel report={report} runs={runs} />
          <CallsPanel report={report} />
          <Collapse
            size="small"
            className="ms-detail-collapse"
            defaultActiveKey={workItems.length > 0 ? ['timeline'] : undefined}
            items={[
              {
                key: 'timeline',
                label: workItems.length > 0
                  ? `执行时间线（${workItems.length} 项 · ${events.length} 条事件）`
                  : `执行时间线（${events.length} 条）`,
                children: (
                  <ExecutionTimeline
                    events={events}
                    workItems={workItems}
                    workEdges={workEdges}
                    stageTimings={stageTimings}
                    scanId={scanId}
                    runId={runId}
                    generation={run.generation}
                    controlState={run.control_state}
                    onInspectTarget={(next) => {
                      setTarget(next);
                      setTab('list');
                    }}
                  />
                ),
              },
              {
                key: 'annotations',
                label: `人工审核汇总（${Object.keys(annotations).length} 条已判定）`,
                children: (
                  <AnnotationsPanel
                    report={report}
                    scanId={scanId}
                    runId={runId}
                    annotations={annotations}
                    onAnnotationChange={changeAnnotation}
                  />
                ),
              },
            ]}
          />
        </div>
      ),
    },
  ];

  return (
    <div className="ms-audit-canvas">
      <div className="ms-report-topbar">
        <div className="ms-report-topbar-main">
          <span className="ms-report-goal" title={goal || undefined}>{goal || '全面安全审查'}</span>
          <span className="ms-report-id ms-mono" title={`运行编号 ${runId}`}>
            #{runId.slice(0, 8)}<CopyButton text={runId} label="复制运行编号" />
          </span>
        </div>
        <div className="ms-report-topbar-status">
          <span className="ms-badge">{stopReasonLabels[rep.stop_reason] ?? rep.stop_reason}</span>
          {onStartBusinessReview && (
            <Button size="small" disabled={businessReviewBlocked} onClick={onStartBusinessReview}>
              按业务规则续审
            </Button>
          )}
          <Dropdown menu={exportMenu} trigger={['click']}>
            <Button size="small" icon={<DownloadOutlined />}>
              导出 <DownOutlined />
            </Button>
          </Dropdown>
          {onToggleMaximize && (
            <Tooltip title={maximized ? '恢复双栏' : '全屏查看'}>
              <Button
                type="text"
                size="small"
                icon={maximized ? <FullscreenExitOutlined /> : <FullscreenOutlined />}
                onClick={onToggleMaximize}
                aria-label={maximized ? '恢复双栏' : '全屏查看'}
              />
            </Tooltip>
          )}
        </div>
      </div>

      {statStrip}

      <Tabs
        className="ms-report-tabs ms-canvas-tabs"
        activeKey={effectiveTab}
        onChange={(key) => setTab(key as ReportTab)}
        size="small"
        items={tabItems}
      />
    </div>
  );
});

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

const probeStatusLabels: Record<string, string> = {
  source_read: '源码核对一致',
  source_changed: '源码摘要不一致',
};

const probeDecisionLabels: Record<string, string> = {
  needs_review: '需进一步复核',
  no_issue_in_range: '区间内未见问题',
  insufficient: '上下文不足',
};

function ProbeReportPanel({
  probe,
  scanId,
  runId,
  onInspect,
}: {
  probe: ProbeReportBody;
  scanId: string;
  runId: string;
  onInspect: (target: CodeInspectionTarget) => void;
}) {
  const { message } = AntApp.useApp();
  const [loadingId, setLoadingId] = useState<string | null>(null);

  const openEvidence = async (evidenceId: string) => {
    setLoadingId(evidenceId);
    try {
      const detail = await getEvidence(scanId, runId, evidenceId);
      onInspect({
        path: detail.path,
        start: detail.start,
        end: detail.end,
        evidenceId,
        evidenceDetail: detail,
        reference: {
          path: detail.path,
          start: detail.start,
          end: detail.end,
          evidence_id: evidenceId,
        },
      });
    } catch (err) {
      message.error(err instanceof ApiError ? err.message : '证据读取失败');
    } finally {
      setLoadingId(null);
    }
  };

  return (
    <div className="ms-detail-panel">
      <p className="ms-chat-meta">
        {probe.kind === 'source-review' ? '指定区间独立复核' : '无模型源码读取诊断'}
        {' · '}共 {probe.checks.length} 项
      </p>
      <table className="ms-detail-table">
        <thead>
          <tr><th>工作项</th><th>文件</th><th>核对状态</th><th>复核结论</th><th>证据</th></tr>
        </thead>
        <tbody>
          {probe.checks.map((item) => {
            const rev = item.verification_review;
            const assess = rev.model_assessment;
            const assessText = assess
              ? assess.reason === 'prior_result_unavailable'
                ? '原模型回复不可用'
                : `${probeDecisionLabels[assess.decision] ?? assess.decision}${assess.line > 0 ? ` · 第 ${assess.line} 行` : ''}`
              : '—';
            return (
              <tr key={`${rev.work_id}:${item.path}`}>
                <td className="ms-mono">{rev.work_id || '—'}</td>
                <td className="ms-mono ms-detail-ellipsis" title={item.path}>{item.path}</td>
                <td>{probeStatusLabels[rev.status] ?? rev.status}</td>
                <td>{assessText}</td>
                <td>
                  {rev.evidence_id ? (
                    <Button
                      type="link"
                      size="small"
                      loading={loadingId === rev.evidence_id}
                      onClick={() => void openEvidence(rev.evidence_id)}
                    >
                      查看证据
                    </Button>
                  ) : '—'}
                </td>
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}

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

function RunPanel({ report, runs }: { report: RunReport; runs: ScanRun[] }) {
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

// AnnotationsPanel 是人工审核汇总页签。判定状态由 ReportSwitcher 统一持有
// 并经 props 传入，与问题清单页签共用同一份数据。
function AnnotationsPanel({ report, scanId, runId, annotations, onAnnotationChange }: {
  report: RunReport;
  scanId: string;
  runId: string;
  annotations: Record<string, CandidateAnnotation>;
  onAnnotationChange: (kind: CandidateAnnotation['kind'], index: number, next: CandidateAnnotation) => void;
}) {
  const rep = report.run.report!;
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
                onDone={(next) => onAnnotationChange(row.kind, row.index, next)}
              />
            </li>
          );
        })}
      </ul>
    </div>
  );
}
