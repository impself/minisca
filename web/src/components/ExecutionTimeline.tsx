import { useState } from 'react';
import { Segmented } from 'antd';
import type { RunControlState, RunReport, StageTiming, WorkEdge, WorkItem } from '../api';
import type { ScanEventMsg } from '../events';
import { formatClock, formatDurationMs, formatTime } from '../format';
import { roundRoleLabels, roundStatusLabels, scanEventView, workItemKindLabels } from '../status';
import { MsLoader } from './MsLoader';
import { AgentRunRoles, workRoles } from './AgentWorkResults';
import type { CodeInspectionTarget } from './ReportView';
import { StatusChip } from './StatusChip';
import { WorkItemDag } from './WorkItemDag';
import { WorkItemInspector } from './WorkItemInspector';
import { effectiveWorkStatus, formatWorkDuration, stageOrder } from './workItemView';
import './ExecutionTimeline.css';

const toolLabels: Record<string, string> = {
  tree: '浏览目录',
  search: '搜索源码',
  read: '阅读源码',
  symbols: '查符号',
  semgrep: 'Semgrep 扫描',
};

function eventSummary(event: ScanEventMsg): string {
  if (event.type === 'run.scope_expanded') return event.payload.paths.join('、');
  const payload = event.payload;
  if (event.type === 'run.round') {
    const round = typeof payload.round === 'number' ? `第 ${payload.round} 步` : '分析步骤';
    const role = typeof payload.role === 'string' && payload.role ? ` · ${roundRoleLabels[payload.role] ?? payload.role}` : '';
    const status = typeof payload.status === 'string' ? ` · ${roundStatusLabels[payload.status] ?? payload.status}` : '';
    const actions = Array.isArray(payload.actions)
      ? payload.actions.filter((item): item is Record<string, unknown> => typeof item === 'object' && item !== null)
        .map((item) => (typeof item.tool === 'string' ? (toolLabels[item.tool] ?? item.tool) : ''))
        .filter(Boolean).join('、')
      : '';
    return `${round}${role}${status}${actions ? ` · ${actions}` : ''}`;
  }
  if (event.type === 'run.paused') {
    return payload.reason === 'user_paused' ? '用户手动暂停' : '运行已暂停';
  }
  if (event.type === 'run.resumed') {
    return '已从上次保存的进度继续';
  }
  if (event.type === 'run.finished') {
    if (payload.control_state === 'cancelled') {
      return '未完成的分析任务已取消';
    }
    if (payload.status === 'failed') {
      return '运行以失败结束';
    }
    if (payload.finalized_from === 'paused') {
      return '按暂停前成果结束';
    }
    return '报告已保存';
  }
  if (event.type === 'run.failed') {
    if (payload.reason === 'instance_interrupted') return '服务中断，已保存的内容都还在';
    return typeof payload.reason === 'string' && payload.reason ? payload.reason : '运行异常中断';
  }
  if (event.type === 'import.completed') {
    return typeof payload.file_count === 'number' ? `共 ${payload.file_count} 个文件` : '代码已就绪';
  }
  if (event.type === 'import.failed' || event.type === 'scan.failed') {
    return typeof payload.reason === 'string' && payload.reason ? payload.reason : '';
  }
  return '';
}

function summarizeWorkItems(workItems: WorkItem[], controlState?: RunControlState): string {
  const succeeded = workItems.filter((item) => item.status === 'succeeded').length;
  const running = workItems.filter((item) => item.status === 'running').length;
  const ready = workItems.filter((item) => item.status === 'ready').length;
  const failed = workItems.filter((item) => item.status === 'failed').length;
  const cancelled = workItems.filter((item) => item.status === 'cancelled').length;
  const parts = [`已完成 ${succeeded}/${workItems.length}`];
  if (running > 0) {
    parts.push(controlState === 'paused' ? `暂停挂起 ${running}` : `执行中 ${running}`);
  }
  if (ready > 0) parts.push(`待领取 ${ready}`);
  if (failed > 0) parts.push(`失败 ${failed}`);
  if (cancelled > 0) parts.push(`已取消 ${cancelled}`);
  return parts.join(' · ');
}

export function ExecutionTimeline({
  events,
  workItems = [],
  workEdges = [],
  stageTimings = [],
  scanId,
  runId,
  controlState,
  report,
  onInspectTarget,
}: {
  events: ScanEventMsg[];
  workItems?: WorkItem[];
  workEdges?: WorkEdge[];
  stageTimings?: StageTiming[];
  scanId?: string;
  runId?: string;
  controlState?: RunControlState;
  report?: RunReport['run']['report'];
  onInspectTarget?: (target: CodeInspectionTarget) => void;
}) {
  const [viewMode, setViewMode] = useState<'dag' | 'list'>('list');
  const [selectedWorkId, setSelectedWorkId] = useState<string | null>(null);

  if (!runId && events.length === 0 && workItems.length === 0) {
    return <p className="ms-chat-meta">暂无执行事件。</p>;
  }

  const stageGroups = stageOrder
    .map((kind) => ({
      kind,
      items: workItems.filter((item) => item.kind === kind),
    }))
    .filter((group) => group.items.length > 0);
  const activeWorkItem = selectedWorkId
    ? workItems.find((item) => item.id === selectedWorkId) ?? null
    : null;
  const inspector = activeWorkItem && (
    <WorkItemInspector
      key={activeWorkItem.id}
      scanId={scanId}
      runId={runId}
      item={activeWorkItem}
      workItems={workItems}
      workEdges={workEdges}
      controlState={controlState}
      onSelectWorkItem={setSelectedWorkId}
      onInspectTarget={onInspectTarget}
    />
  );

  return (
    <div className="ms-timeline-wrap">
      {stageGroups.length === 0 && <AgentRunRoles key={runId} scanId={scanId} runId={runId} events={events} report={report} />}
      {stageGroups.length > 0 && (
        <section className="ms-timeline-stages" aria-label="执行步骤">
          <div className="ms-timeline-section-head">
            <span className="ms-timeline-section-title">执行步骤</span>
            <span className="ms-timeline-section-meta ms-mono">{summarizeWorkItems(workItems, controlState)}</span>
            <Segmented
              size="small"
              aria-label="执行步骤视图切换"
              value={viewMode}
              onChange={(val) => setViewMode(val as 'dag' | 'list')}
              options={[
                { label: '列表', value: 'list' },
                { label: '流程图', value: 'dag' },
              ]}
            />
          </div>

          {stageTimings.length > 0 && (
            <div className="ms-stage-timings" role="region" aria-label="阶段耗时摘要">
              {stageTimings.map((st) => (
                <div key={st.stage} className="ms-stage-timing-card">
                  <div className="ms-stage-timing-head">
                    <span className="ms-stage-timing-name">{workItemKindLabels[st.stage]}</span>
                    <span className="ms-stage-timing-count ms-mono">{st.item_count} 项</span>
                  </div>
                  <div className="ms-stage-timing-val ms-mono">
                    {st.duration_ms !== undefined ? formatDurationMs(st.duration_ms) : '耗时未知'}
                  </div>
                  <div className="ms-stage-timing-meta ms-mono">
                    {st.known_count > 0 && st.known_count < st.item_count && (
                      <span>已计时 {st.known_count}/{st.item_count}</span>
                    )}
                    <span>调用 {st.call_count}</span>
                    {st.total_tokens > 0 && <span>{st.total_tokens.toLocaleString('zh-CN')} Token</span>}
                  </div>
                </div>
              ))}
            </div>
          )}

          {viewMode === 'dag' ? (
            <>
              <WorkItemDag
                workItems={workItems}
                workEdges={workEdges}
                selectedWorkId={activeWorkItem?.id ?? null}
                controlState={controlState}
                onSelect={setSelectedWorkId}
              />
              {inspector}
            </>
          ) : (
            <div className="ms-timeline-stage-list">
              <p className="ms-chat-meta">点击某一步，查看它做了什么、发现了什么、读了哪些源码。</p>
              {stageGroups.map((group) => (
                <section key={group.kind} className="ms-timeline-stage" aria-label={workRoles[group.kind].name}>
                  <div className="ms-timeline-stage-head">
                    <span className="ms-timeline-stage-name">{workRoles[group.kind].name}</span>
                    <span className="ms-timeline-stage-count ms-mono">{group.items.length} 项</span>
                  </div>
                  <p className="ms-agent-work-text">{workRoles[group.kind].task}</p>
                  <ol className="ms-timeline-work-list">
                    {group.items.map((item) => {
                      const { view: statusView, active } = effectiveWorkStatus(item, controlState);
                      const selected = activeWorkItem?.id === item.id;
                      const durationText = formatWorkDuration(item, controlState);
                      return (
                        <li key={item.id}>
                          <button
                            type="button"
                            className={`ms-timeline-work-item${selected ? ' ms-timeline-work-item--selected' : ''}`}
                            aria-pressed={selected}
                            onClick={() => setSelectedWorkId(selected ? null : item.id)}
                          >
                            <span className="ms-timeline-work-key ms-mono" title={item.id}>{item.work_key}</span>
                            <span className="ms-timeline-work-status">
                              {active && <MsLoader kind="dots" label={statusView.label} />}
                              <StatusChip view={statusView} />
                            </span>
                            <span className="ms-timeline-work-meta ms-mono">
                              <span>{durationText}</span>
                              {item.pending_deps > 0 && <span>等前一步 {item.pending_deps}</span>}
                              {item.attempt > 0 && (
                                <span>尝试 {item.attempt}{item.max_attempts > 0 ? `/${item.max_attempts}` : ''}</span>
                              )}
                              {item.owner_id && (
                                <span className="ms-timeline-work-owner" title={`执行方 ${item.owner_id}`}>
                                  {item.owner_id}
                                </span>
                              )}
                              <span>证据 {item.evidence_count}</span>
                              <span>调用 {item.call_count}</span>
                            </span>
                            <time className="ms-mono ms-timeline-work-time" title={formatTime(item.updated_at)}>
                              {formatClock(new Date(item.updated_at))}
                            </time>
                          </button>
                          {selected && inspector}
                        </li>
                      );
                    })}
                  </ol>
                </section>
              ))}
            </div>
          )}

        </section>
      )}

      {events.length > 0 && (
        <section className="ms-timeline-events" aria-label="事件记录">
          <div className="ms-timeline-section-head">
            <span className="ms-timeline-section-title">事件记录</span>
            <span className="ms-timeline-section-meta ms-mono">{events.length} 条</span>
          </div>
          <ol className="ms-timeline-list">
            {[...events].reverse().map((event) => {
              const view = scanEventView(event);
              const detail = eventSummary(event);
              return (
                <li key={event.seq} className="ms-timeline-item">
                  <div className="ms-timeline-mark">
                    <span className={`ms-event-chip ms-event-chip--${view.tone}`}>
                      {view.label}
                    </span>
                    <time className="ms-mono" title={formatTime(event.createdAt)}>
                      {formatClock(new Date(event.createdAt))}
                    </time>
                  </div>
                  <div className="ms-timeline-body">
                    <span className="ms-mono ms-timeline-seq">#{event.seq}</span>
                    {detail || <span>{event.type}</span>}
                  </div>
                </li>
              );
            })}
          </ol>
        </section>
      )}
    </div>
  );
}
