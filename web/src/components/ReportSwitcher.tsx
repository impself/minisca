import { memo, useEffect, useMemo, useState } from 'react';
import { Alert, Button, Collapse, Dropdown, Empty, Skeleton, Tabs, Tooltip } from 'antd';
import {
  DownloadOutlined,
  DownOutlined,
  FileTextOutlined,
  FullscreenExitOutlined,
  FullscreenOutlined,
} from '@ant-design/icons';
import {
  ApiError,
  getReport,
  type CandidateAnnotation,
  type RunReport,
  type ScanRun,
} from '../api';
import { stopReasonLabels } from '../format';
import { runStatusView } from '../status';
import { CopyButton } from './CopyButton';
import { AttackSurfacePanel } from './AttackSurfacePanel';
import { StatusChip } from './StatusChip';
import { ReportView, type CodeInspectionTarget } from './ReportView';
import { GraphWorkbench } from './GraphWorkbench';
import { RunComparePanel } from './RunCompare';
import { ExecutionTimeline } from './ExecutionTimeline';
import { SnapshotBrowserPane } from './report/SnapshotBrowserPane';
import { CoverageTable } from './report/CoverageTable';
import { InlineCodeInspector } from './report/InlineCodeInspector';
import { ProbeReportPanel } from './report/ProbeReportPanel';
import { CallsPanel, RunPanel } from './report/RunPanels';
import { AnnotationsPanel } from './report/AnnotationsPanel';
import type { ScanEventMsg } from '../events';

export type ReportTab = 'list' | 'code' | 'graph' | 'compare' | 'calls';

export { SnapshotBrowserPane } from './report/SnapshotBrowserPane';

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
      label: 'Agent 分工',
      children: (
        <div className="ms-canvas-scroll">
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
          <RunPanel report={report} runs={runs} />
          <CallsPanel report={report} />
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
