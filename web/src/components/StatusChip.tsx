import type { ReactNode } from 'react';
import type { StatusView } from '../status';
import { MsLoader } from './MsLoader';

export function StatusChip({ view, className }: { view: StatusView; className?: string }) {
  return <span className={`ms-chip ms-chip--${view.tone}${className ? ` ${className}` : ''}`}>{view.label}</span>;
}

export function StatusDot({
  view,
  loading = false,
  className = 'ms-history-status',
  children,
}: { view: StatusView; loading?: boolean; className?: string; children?: ReactNode }) {
  return (
    <span className={className} style={view.color ? { color: view.color } : undefined}>
      {loading
        ? <MsLoader kind="ring" small label={view.label} />
        : <i className="ms-status-dot" style={view.color ? { background: view.color } : undefined} />}
      {view.label}
      {children}
    </span>
  );
}
