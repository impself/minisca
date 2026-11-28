import type { RunControlState, WorkItem, WorkItemKind } from '../api';
import type { ScanEventMsg } from '../events';
import { formatClock, formatTime } from '../format';
import { scanEventView, workItemKindLabels, workItemStatusView, type StatusView } from '../status';
import { MsLoader } from './MsLoader';
import { StatusChip } from './StatusChip';
import './ExecutionTimeline.css';

const stageOrder: readonly WorkItemKind[] = ['plan', 'investigate', 'verify', 'finalize'];

const roleLabels: Record<string, string> = {
  planner: '规划',
  worker: '调查',
  verifier: '独立复核',
};

const statusLabels: Record<string, string> = {
  ok: '进行中',
  concluded: '已完成',
  denied: '已中止',
  rounds_exhausted: '已达轮次上限',
  format_error: '输出异常',
};

const toolLabels: Record<string, string> = {
  tree: '浏览目录',
  search: '搜索源码',
  read: '阅读源码',
  symbols: '查符号',
  semgrep: 'Semgrep 扫描',
};

function eventSummary(event: ScanEventMsg): string {
  const payload = event.payload;
  const gen = typeof payload.generation === 'number' ? `第 ${payload.generation} 代` : '';
  if (event.type === 'run.round') {
    const round = typeof payload.round === 'number' ? `第 ${payload.round} 轮` : '分析轮次';
    const role = typeof payload.role === 'string' && payload.role ? ` · ${roleLabels[payload.role] ?? payload.role}` : '';
    const status = typeof payload.status === 'string' ? ` · ${statusLabels[payload.status] ?? payload.status}` : '';
    const actions = Array.isArray(payload.actions)
      ? payload.actions.filter((item): item is Record<string, unknown> => typeof item === 'object' && item !== null)
        .map((item) => (typeof item.tool === 'string' ? (toolLabels[item.tool] ?? item.tool) : ''))
        .filter(Boolean).join('、')
      : '';
    return `${round}${role}${status}${actions ? ` · ${actions}` : ''}`;
  }
  if (event.type === 'run.paused') {
    const reason = payload.reason === 'user_paused' ? '用户手动暂停' : '达到单次预算提醒';
    return [gen, reason].filter(Boolean).join(' · ');
  }
  if (event.type === 'run.resumed') {
    if (gen) return `进入${gen}，保留已提交结果`;
    const calls = typeof payload.max_calls === 'number' && payload.max_calls > 0 ? `调用上限 ${payload.max_calls}` : '';
    const tokens = typeof payload.max_tokens === 'number' && payload.max_tokens > 0 ? `Token 上限 ${payload.max_tokens.toLocaleString('zh-CN')}` : '';
    return [calls, tokens].filter(Boolean).join(' · ') || '已恢复审查';
  }
  if (event.type === 'run.finished') {
    if (payload.control_state === 'cancelled') {
      return [gen, '未完成工作项已取消'].filter(Boolean).join(' · ');
    }
    if (payload.status === 'failed') {
      return [gen, '运行以失败结束'].filter(Boolean).join(' · ');
    }
    if (payload.finalized_from === 'paused') {
      return '按暂停前成果结束';
    }
    return [gen, '报告已保存'].filter(Boolean).join(' · ');
  }
  if (event.type === 'run.failed') {
    if (payload.reason === 'instance_interrupted') return '执行实例中断，材料已保留';
    return typeof payload.reason === 'string' && payload.reason ? payload.reason : '运行异常中断';
  }
  if (event.type === 'import.completed') {
    return typeof payload.file_count === 'number' ? `共导入 ${payload.file_count} 个文件` : '源码快照已就绪';
  }
  if (event.type === 'import.failed' || event.type === 'scan.failed') {
    return typeof payload.reason === 'string' && payload.reason ? payload.reason : '';
  }
  return '';
}

const pausedRunningWorkView: StatusView = { label: '暂停挂起', tone: 'warn' };

function effectiveWorkStatus(item: WorkItem, controlState?: RunControlState): { view: StatusView; active: boolean } {
  if (item.status === 'running' && controlState === 'paused') {
    return { view: pausedRunningWorkView, active: false };
  }
  return { view: workItemStatusView[item.status], active: item.status === 'running' };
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
  generation,
  controlState,
}: {
  events: ScanEventMsg[];
  workItems?: WorkItem[];
  generation?: number;
  controlState?: RunControlState;
}) {
  if (events.length === 0 && workItems.length === 0) {
    return <p className="ms-chat-meta">暂无执行事件。</p>;
  }

  const stageGroups = stageOrder
    .map((kind) => ({
      kind,
      items: workItems.filter((item) => item.kind === kind),
    }))
    .filter((group) => group.items.length > 0);
  const displayGen = generation ?? workItems[0]?.generation;

  return (
    <div className="ms-timeline-wrap">
      {stageGroups.length > 0 && (
        <section className="ms-timeline-stages" aria-label="工作项分项状态">
          <div className="ms-timeline-section-head">
            <span className="ms-timeline-section-title">工作项分项</span>
            {displayGen !== undefined && <span className="ms-badge ms-mono">第 {displayGen} 代</span>}
            <span className="ms-timeline-section-meta ms-mono">{summarizeWorkItems(workItems, controlState)}</span>
          </div>
          <div className="ms-timeline-stage-list">
            {stageGroups.map((group) => (
              <div key={group.kind} className="ms-timeline-stage">
                <div className="ms-timeline-stage-head">
                  <span className="ms-timeline-stage-name">{workItemKindLabels[group.kind]}</span>
                  <span className="ms-timeline-stage-count ms-mono">{group.items.length} 项</span>
                </div>
                <ol className="ms-timeline-work-list">
                  {group.items.map((item) => {
                    const { view: statusView, active } = effectiveWorkStatus(item, controlState);
                    return (
                      <li key={item.id} className="ms-timeline-work-item">
                        <span className="ms-timeline-work-key ms-mono" title={item.id}>{item.work_key}</span>
                        <span className="ms-timeline-work-status">
                          {active && <MsLoader kind="dots" label={statusView.label} />}
                          <StatusChip view={statusView} />
                        </span>
                        <span className="ms-timeline-work-meta ms-mono">
                          {item.pending_deps > 0 && <span>待前置 {item.pending_deps}</span>}
                          {item.attempt > 0 && (
                            <span>尝试 {item.attempt}{item.max_attempts > 0 ? `/${item.max_attempts}` : ''}</span>
                          )}
                          {item.owner_id && (
                            <span className="ms-timeline-work-owner" title={`执行者 ${item.owner_id}`}>
                              {item.owner_id}
                            </span>
                          )}
                        </span>
                        <time className="ms-mono ms-timeline-work-time" title={formatTime(item.updated_at)}>
                          {formatClock(new Date(item.updated_at))}
                        </time>
                      </li>
                    );
                  })}
                </ol>
              </div>
            ))}
          </div>
        </section>
      )}

      {events.length > 0 && (
        <section className="ms-timeline-events" aria-label="持久执行事件">
          {stageGroups.length > 0 && (
            <div className="ms-timeline-section-head">
              <span className="ms-timeline-section-title">持久事件</span>
              <span className="ms-timeline-section-meta ms-mono">{events.length} 条</span>
            </div>
          )}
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
