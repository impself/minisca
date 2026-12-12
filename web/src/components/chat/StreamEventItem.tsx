import { Tooltip } from 'antd';
import { FileSearchOutlined, FileTextOutlined, SearchOutlined } from '@ant-design/icons';
import { formatClock, formatTime } from '../../format';
import type { ScanEventMsg } from '../../events';
import { roundRoleLabels, roundStatusLabels, scanEventView } from '../../status';
import { formatRoundAction, parseRoundActions, roundErrorLabels } from '../roundEvent';
import { AgentMarkdown } from '../AgentMarkdown';

interface StreamEventItemProps {
  event: ScanEventMsg;
  onInspectFile: (path: string, start?: number, end?: number) => void;
}

export function StreamEventItem({ event, onInspectFile }: StreamEventItemProps) {
  if (event.type !== 'run.round') {
    const view = scanEventView(event);
    return (
      <li className="ms-milestone-event">
        <span className="ms-mono ms-event-seq">#{event.seq}</span>
        <span className={`ms-event-chip ms-event-chip--${view.tone}`}>
          {view.label}
        </span>
        {event.type === 'run.scope_expanded' && <span className="ms-event-paths">{event.payload.paths.join('、')}</span>}
        <time className="ms-mono" title={formatTime(event.createdAt)}>{formatClock(new Date(event.createdAt))}</time>
      </li>
    );
  }
  const payload = event.payload;
  const round = typeof payload.round === 'number' ? payload.round : '?';
  const roleKey = typeof payload.role === 'string' ? payload.role : '';
  const statusKey = typeof payload.status === 'string' ? payload.status : '';
  const note = typeof payload.note === 'string' ? payload.note : '';
  const rawErrText = typeof payload.error === 'string' ? payload.error : '';
  const errText = roundErrorLabels[rawErrText] ?? rawErrText;
  const actions = parseRoundActions(payload);
  const usage = payload.usage as { prompt_tokens?: unknown; completion_tokens?: unknown } | undefined;
  const tokStr = usage && typeof usage.prompt_tokens === 'number' && typeof usage.completion_tokens === 'number'
    ? `${usage.prompt_tokens + usage.completion_tokens} Token`
    : null;

  return (
    <li className={`ms-round-card${statusKey === 'denied' || statusKey === 'format_error' ? ' ms-round-card--warn' : ''}`}>
      <div className="ms-round-card-head">
        <span className="ms-round-badge ms-mono">第 {round} 步</span>
        {roleKey && (
          <span className="ms-chip ms-chip--muted">
            {roundRoleLabels[roleKey] ?? roleKey}
          </span>
        )}
        <span className="ms-round-status">{roundStatusLabels[statusKey] ?? statusKey}</span>
        {tokStr && <span className="ms-round-tok ms-mono">{tokStr}</span>}
        <time className="ms-mono" title={formatTime(event.createdAt)}>{formatClock(new Date(event.createdAt))}</time>
      </div>
      {note && (
        <div className="ms-round-note">
          <AgentMarkdown content={note} />
        </div>
      )}
      {errText && <p className="ms-round-err">{errText}</p>}
      {actions.length > 0 && (
        <div className="ms-round-actions">
          {actions.map((act, idx) => {
            if (act.tool === 'read' && act.path) {
              const rangeText = act.start !== undefined && act.end !== undefined
                ? `:${act.start}-${act.end}`
                : '';
              return (
                <Tooltip key={idx} title="点击查看源码">
                  <button
                    type="button"
                    className="ms-action-chip ms-action-chip--clickable ms-mono"
                    onClick={() => onInspectFile(act.path!, act.start, act.end)}
                  >
                    <FileTextOutlined />
                    <span>阅读 {act.path}{rangeText}</span>
                  </button>
                </Tooltip>
              );
            }
            return (
              <span key={idx} className="ms-action-chip ms-mono">
                {act.tool === 'search' ? <SearchOutlined /> : <FileSearchOutlined />}
                <span>{formatRoundAction(act)}</span>
              </span>
            );
          })}
        </div>
      )}
    </li>
  );
}
