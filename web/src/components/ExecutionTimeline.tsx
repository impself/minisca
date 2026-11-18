import type { ScanEventMsg } from '../events';
import { formatTime } from '../format';
import { eventTone } from '../status';
import './ExecutionTimeline.css';

const labels: Record<string, string> = {
  'import.started': '导入开始',
  'import.completed': '导入完成',
  'import.failed': '导入失败',
  'scan.failed': '启动失败',
  'run.round': '调查轮次',
  'run.finished': '审查结束',
  'run.failed': '运行中断',
};

function summary(event: ScanEventMsg): string {
  if (event.type !== 'run.round') return '';
  const payload = event.payload;
  const round = typeof payload.round === 'number' ? `第 ${payload.round} 轮` : '调查轮次';
  const status = typeof payload.status === 'string' ? ` · ${payload.status}` : '';
  const actions = Array.isArray(payload.actions)
    ? payload.actions.filter((item): item is Record<string, unknown> => typeof item === 'object' && item !== null)
      .map((item) => (typeof item.tool === 'string' ? item.tool : ''))
      .filter(Boolean).join('、')
    : '';
  return `${round}${status}${actions ? ` · ${actions}` : ''}`;
}

export function ExecutionTimeline({ events }: { events: ScanEventMsg[] }) {
  if (events.length === 0) {
    return <p className="ms-chat-meta">当前会话还没有已保存的执行事件。</p>;
  }
  return (
    <ol className="ms-timeline-list">
      {[...events].reverse().map((event) => (
        <li key={event.seq} className="ms-timeline-item">
          <div className="ms-timeline-mark">
            <span className={`ms-event-chip ms-event-chip--${eventTone[event.type] ?? ''}`}>
              {labels[event.type] ?? event.type}
            </span>
            <time className="ms-mono" title={formatTime(event.createdAt)}>
              {new Date(event.createdAt).toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit', hour12: false })}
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
