import { Suspense, lazy, useMemo } from 'react';
import { Button, Skeleton, Tabs, Tooltip } from 'antd';
import { FullscreenExitOutlined, FullscreenOutlined } from '@ant-design/icons';
import { type RunControlState, type StageTiming, type WorkEdge, type WorkItem } from '../api';
import { type ScanEventMsg } from '../events';
import type { CodeInspectionTarget } from './ReportView';
import type { ReportTab } from './ReportSwitcher';
import { MsLoader } from './MsLoader';
import { parseRoundActions } from './roundEvent';

const SnapshotBrowserPane = lazy(() =>
  import('./report/SnapshotBrowserPane').then((m) => ({ default: m.SnapshotBrowserPane })),
);
const ExecutionTimeline = lazy(() =>
  import('./ExecutionTimeline').then((m) => ({ default: m.ExecutionTimeline })),
);

const liveTabSkeleton = (
  <div className="ms-canvas-skeleton">
    <Skeleton active paragraph={{ rows: 6 }} />
  </div>
);

// 顶栏「查看代码包源码」和流内 read 动作通过上层 activeTab='code' 切到源码页；
// 初始默认态（list）下 ScanFlow 显示时间线、本地运行显示代码浏览。
function canvasTabKey(activeTab: ReportTab, hasWorkItems: boolean): 'code' | 'timeline' {
  if (activeTab === 'code') return 'code';
  if (activeTab === 'calls') return 'timeline';
  return hasWorkItems ? 'timeline' : 'code';
}

// LiveAuditCanvas 在运行尚未产生成品报告时，提供实时快照浏览与执行时间线，保持右栏即时可用。
export function LiveAuditCanvas({
  scanId,
  runId,
  runNumber,
  running,
  events,
  workItems,
  workEdges,
  stageTimings,
  controlState,
  activeTab,
  onTabChange,
  inspectTarget,
  onInspectTarget,
  maximized,
  onToggleMaximize,
}: {
  scanId: string;
  runId?: string;
  runNumber: number;
  running: boolean;
  events: ScanEventMsg[];
  workItems: WorkItem[];
  workEdges: WorkEdge[];
  stageTimings: StageTiming[];
  controlState?: RunControlState;
  activeTab: ReportTab;
  onTabChange: (tab: ReportTab) => void;
  inspectTarget: CodeInspectionTarget | null;
  onInspectTarget: (target: CodeInspectionTarget | null) => void;
  maximized: boolean;
  onToggleMaximize: () => void;
}) {
  const tab = canvasTabKey(activeTab, workItems.length > 0);
  const recentReadPaths = useMemo(() => {
    const set = new Set<string>();
    for (const ev of events) {
      if (ev.type !== 'run.round') continue;
      for (const act of parseRoundActions(ev.payload)) {
        if (act.tool === 'read' && act.path) set.add(act.path);
      }
    }
    return set;
  }, [events]);
  const workDone = workItems.filter((item) => item.status === 'succeeded').length;
  const timelineLabel = workItems.length > 0
    ? `执行步骤 (${workDone}/${workItems.length})`
    : '执行步骤';

  return (
    <div className="ms-audit-canvas">
      <div className="ms-report-topbar">
        <div className="ms-report-topbar-main">
          {runNumber > 0 && (
            <span className="ms-report-goal">第 {runNumber} 次审查</span>
          )}
        </div>
        <div className="ms-report-topbar-status">
          {running ? (
            <span className="ms-live-pill">
              <MsLoader kind="wave" label="分析中" />
              <span>
                {workItems.length > 0
                  ? `执行中（已完成 ${workDone}/${workItems.length} 项）`
                  : `分析中（已读 ${recentReadPaths.size} 文件）`}
              </span>
            </span>
          ) : (
            <span className="ms-badge">代码已就绪 · 等待开始</span>
          )}
          <Tooltip title={maximized ? '恢复双栏' : '全屏查看'}>
            <Button
              type="text"
              size="small"
              icon={maximized ? <FullscreenExitOutlined /> : <FullscreenOutlined />}
              onClick={onToggleMaximize}
              aria-label={maximized ? '恢复双栏' : '全屏查看'}
            />
          </Tooltip>
        </div>
      </div>

      <Tabs
        className="ms-report-tabs ms-canvas-tabs"
        activeKey={tab}
        onChange={(k) => onTabChange(k === 'code' ? 'code' : 'calls')}
        size="small"
        items={[
          {
            key: 'code',
            label: '源码',
            children: (
              <div className="ms-canvas-code-tab">
                <Suspense fallback={liveTabSkeleton}>
                  <SnapshotBrowserPane
                    scanId={scanId}
                    selectedPath={inspectTarget?.path}
                    highlightRange={
                      inspectTarget?.start !== undefined && inspectTarget?.end !== undefined
                        ? { start: inspectTarget.start, end: inspectTarget.end }
                        : undefined
                    }
                    onSelectPath={(path) => onInspectTarget({ path })}
                  />
                </Suspense>
              </div>
            ),
          },
          {
            key: 'timeline',
            label: timelineLabel,
            children: (
              <div className="ms-canvas-scroll">
                <Suspense fallback={liveTabSkeleton}>
                  <ExecutionTimeline
                    events={events}
                    workItems={workItems}
                    workEdges={workEdges}
                    stageTimings={stageTimings}
                    scanId={scanId}
                    runId={runId}
                    controlState={controlState}
                    onInspectTarget={(next) => {
                      onInspectTarget(next);
                      onTabChange('code');
                    }}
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
