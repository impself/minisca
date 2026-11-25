import type { ScanEventMsg } from '../events';
import { formatClock, formatTime } from '../format';
import { eventTone } from '../status';
import './ExecutionTimeline.css';

const labels: Record<string, string> = {
  'import.started': '导入开始',
  'import.completed': '导入完成',
  'import.failed': '导入失败',
  'scan.failed': '启动失败',
  'run.round': '调查轮次',
  'run.paused': '预算暂停',
  'run.resumed': '预算恢复',
  'run.finished': '审查结束',
  'run.failed': '运行中断',
};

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

function summary(event: ScanEventMsg): string {
  if (event.type !== 'run.round') return '';
  const payload = event.payload;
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

// 手动暂停与预算暂停是同一事件类型，靠 payload.reason 区分。
function eventLabel(event: ScanEventMsg): string {
  if (event.type === 'run.paused' && event.payload.reason === 'user_paused') return '手动暂停';
  return labels[event.type] ?? event.type;
}

export function ExecutionTimeline({ events }: { events: ScanEventMsg[] }) {
  if (events.length === 0) {
    return <p className="ms-chat-meta">暂无执行事件。</p>;
  }
  return (
    <ol className="ms-timeline-list">
      {[...events].reverse().map((event) => (
        <li key={event.seq} className="ms-timeline-item">
          <div className="ms-timeline-mark">
            <span className={`ms-event-chip ms-event-chip--${eventTone[event.type] ?? ''}`}>
              {eventLabel(event)}
            </span>
            <time className="ms-mono" title={formatTime(event.createdAt)}>
              {formatClock(new Date(event.createdAt))}
            </time>
          </div>
          <div className="ms-timeline-body">
            <span className="ms-mono ms-timeline-seq">#{event.seq}</span>
            {summary(event) || <span>{event.type}</span>}
          </div>
        </li>
      ))}
    </ol>
  );
}
