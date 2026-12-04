import type { StatusView } from '../status';
import { MsLoader } from './MsLoader';

export function StatusChip({ view, className }: { view: StatusView; className?: string }) {
  return <span className={`ms-chip ms-chip--${view.tone}${className ? ` ${className}` : ''}`}>{view.label}</span>;
}

export function StatusDot({ view, loading = false }: { view: StatusView; loading?: boolean }) {
  return (
    <span className="ms-history-status" style={view.color ? { color: view.color } : undefined}>
      {loading
        ? <MsLoader kind="ring" small label={view.label} />
        : <i className="ms-status-dot" style={view.color ? { background: view.color } : undefined} />}
      {view.label}
    </span>
  );
}
