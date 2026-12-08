import { Suspense, lazy, memo, useEffect, useMemo, useState } from 'react';
import { Alert, Button, Collapse, Dropdown, Empty, Skeleton, Tabs } from 'antd';
import {
  CodeOutlined,
  DownloadOutlined,
  DownOutlined,
  FileTextOutlined,
} from '@ant-design/icons';
import type { ScanRun } from '../api';
import { formatInt } from '../format';
import { runStatusView, stopReasonLabels } from '../status';
import { candidatePaths } from '../reportFields';
import { useRunReportAnnotations } from '../hooks/useRunReportAnnotations';
import { AttackSurfacePanel } from './AttackSurfacePanel';
import { StatusChip } from './StatusChip';
import { ReportView, type CodeInspectionTarget } from './ReportView';
import { ReportTopbar } from './report/ReportTopbar';
import { CoverageTable } from './report/CoverageTable';
import { InlineCodeInspector } from './report/InlineCodeInspector';
import { ProbeReportPanel } from './report/ProbeReportPanel';
import { CallsPanel, RunPanel } from './report/RunPanels';
import { AnnotationsPanel } from './report/AnnotationsPanel';
import { collectReportAnchorsForPath } from './report/codeAnchors';
import type { ScanEventMsg } from '../events';

export type ReportTab = 'list' | 'code' | 'graph' | 'compare' | 'calls';

const GraphWorkbench = lazy(() => import('./GraphWorkbench').then((m) => ({ default: m.GraphWorkbench })));
const RunComparePanel = lazy(() => import('./RunCompare').then((m) => ({ default: m.RunComparePanel })));
const ExecutionTimeline = lazy(() => import('./ExecutionTimeline').then((m) => ({ default: m.ExecutionTimeline })));
const SnapshotBrowserPane = lazy(() =>
  import('./report/SnapshotBrowserPane').then((m) => ({ default: m.SnapshotBrowserPane })),
);

const tabSkeleton = (
  <div className="ms-canvas-skeleton">
    <Skeleton active paragraph={{ rows: 6 }} />
  </div>
);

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
  const { report, error, annotations, changeAnnotation } = useRunReportAnnotations(scanId, runId);
  const [internalTab, setInternalTab] = useState<ReportTab>('list');
  const [internalTarget, setInternalTarget] = useState<CodeInspectionTarget | null>(null);
  // 图谱与 Agent 分工页签内点击引用时，在原地停靠预览，不粗暴打断当前上下文。
  // 按来源页签绑定预览，避免 AntD Tabs 保活非活动面板时跨页签串台或双挂载并发请求。
  const [inlinePreview, setInlinePreview] = useState<{
    tab: 'graph' | 'calls';
    target: CodeInspectionTarget;
  } | null>(null);

  useEffect(() => {
    setInlinePreview(null);
  }, [runId]);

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

  const candidates = report?.run.report?.candidates;
  const codeFileAnchors = useMemo(() => {
    if (!candidates || !currentTarget?.path) return undefined;
    const list = collectReportAnchorsForPath(candidates, currentTarget.path);
    return list.length > 0 ? list : undefined;
  }, [candidates, currentTarget?.path]);

  const openInlinePreview = (sourceTab: 'graph' | 'calls', next: CodeInspectionTarget) => {
    if (next.anchors && next.anchors.length > 0) {
      setInlinePreview({ tab: sourceTab, target: next });
      return;
    }
    const anchors = candidates ? collectReportAnchorsForPath(candidates, next.path) : [];
    setInlinePreview({
      tab: sourceTab,
      target: anchors.length > 0 ? { ...next, anchors } : next,
    });
  };

  const jumpPreviewToList = () => {
    if (!inlinePreview) return;
    setTarget(inlinePreview.target);
    setInlinePreview(null);
    setTab('list');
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
        <ReportTopbar
          goal={goal}
          runId={runId}
          main={(run.generation > 1 || workItems.length > 0) && (
            <span className="ms-badge ms-mono">第 {run.generation} 代</span>
          )}
          status={
            <>
              <StatusChip view={runView} />
              <Button size="small" icon={<DownloadOutlined />} href={`${downloadBase}.json`} download>
                JSON
              </Button>
            </>
          }
          maximized={maximized}
          onToggleMaximize={onToggleMaximize}
        />

        <Tabs
          className="ms-report-tabs ms-canvas-tabs"
          activeKey={fallbackTab}
          onChange={(key) => setTab(key as ReportTab)}
          size="small"
          items={[
            {
              key: 'calls',
              label: 'Agent 分工',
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
                    <Suspense fallback={tabSkeleton}>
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
                    </Suspense>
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
                  <Suspense fallback={tabSkeleton}>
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
                  </Suspense>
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

  const candidatePathsSet = candidatePaths(rep.candidates);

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
          {' · '}消耗 <strong className="ms-mono">{formatInt(tokens)}</strong> tokens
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
        key: 'sarif',
        icon: <CodeOutlined />,
        label: <a href={`${downloadBase}.sarif`} download>导出 SARIF (.sarif)</a>,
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
          <Suspense fallback={tabSkeleton}>
            <SnapshotBrowserPane
              scanId={scanId}
              coverageFiles={coverageFiles}
              candidatePaths={candidatePathsSet}
              selectedPath={currentTarget?.path}
              highlightRange={
                currentTarget?.start !== undefined && currentTarget?.end !== undefined
                  ? { start: currentTarget.start, end: currentTarget.end }
                  : undefined
              }
              anchors={codeFileAnchors}
              onSelectPath={(path) => setTarget({ path })}
            />
          </Suspense>
          {rep.attack_surface && (
            <div className="ms-canvas-coverage-drawer">
              <AttackSurfacePanel
                inventory={rep.attack_surface}
                onInspect={({ path, start, end }) => {
                  // 在源码浏览页签内点击攻击面入口直接原地更新高亮，不踢回问题清单。
                  setTarget({ path, start, end });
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
        <div className="ms-report-graph-host ms-inline-preview-host">
          <div className="ms-inline-preview-main">
            <Suspense fallback={tabSkeleton}>
              <GraphWorkbench
                scanId={scanId}
                report={report}
                annotations={annotations}
                onInspectTarget={(next) => openInlinePreview('graph', next)}
              />
            </Suspense>
          </div>
          {effectiveTab === 'graph' && inlinePreview?.tab === 'graph' && (
            <div className="ms-inline-preview-dock">
              <InlineCodeInspector
                scanId={scanId}
                target={inlinePreview.target}
                coverageFiles={coverageFiles}
                onClose={() => setInlinePreview(null)}
                onJumpToList={jumpPreviewToList}
              />
            </div>
          )}
        </div>
      ),
    },
    ...(runs.length > 1 ? [{
      key: 'compare',
      label: `多轮对比 (${runs.length})`,
      children: (
        <div className="ms-canvas-scroll">
          <Suspense fallback={tabSkeleton}>
            <RunComparePanel scanId={scanId} runId={runId} runs={runs} />
          </Suspense>
        </div>
      ),
    }] : []),
    {
      key: 'calls',
      label: 'Agent 分工',
      children: (
        <div className="ms-inline-preview-host">
          <div className="ms-canvas-scroll ms-inline-preview-main">
            <Collapse
              key={runId}
              size="small"
              className="ms-detail-collapse"
              defaultActiveKey={['timeline']}
              items={[
                {
                  key: 'timeline',
                  label: workItems.length > 0
                    ? `分工详情（${workItems.length} 项）`
                    : '分工详情',
                  children: (
                    <Suspense fallback={tabSkeleton}>
                      <ExecutionTimeline
                        events={events}
                        workItems={workItems}
                        workEdges={workEdges}
                        stageTimings={stageTimings}
                        scanId={scanId}
                        runId={runId}
                        generation={run.generation}
                        controlState={run.control_state}
                        report={rep}
                        onInspectTarget={(next) => openInlinePreview('calls', next)}
                      />
                    </Suspense>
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
            <RunPanel report={report} runs={runs} />
            <CallsPanel report={report} />
          </div>
          {effectiveTab === 'calls' && inlinePreview?.tab === 'calls' && (
            <div className="ms-inline-preview-dock">
              <InlineCodeInspector
                scanId={scanId}
                target={inlinePreview.target}
                coverageFiles={coverageFiles}
                onClose={() => setInlinePreview(null)}
                onJumpToList={jumpPreviewToList}
              />
            </div>
          )}
        </div>
      ),
    },
  ];

  return (
    <div className="ms-audit-canvas">
      <ReportTopbar
        goal={goal}
        runId={runId}
        status={
          <>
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
          </>
        }
        maximized={maximized}
        onToggleMaximize={onToggleMaximize}
      />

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
