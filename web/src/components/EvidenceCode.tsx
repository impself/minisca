import { useEffect, useRef } from 'react';
import type { EvidenceDetail, ReportRef } from '../api';

// EvidenceCode 渲染证据原文：行号按读取起始连续编号，引用区间高亮并把
// 区间首行滚动到可视中部。供证据检视面板与图谱详情面板共用。
export function EvidenceCode({ detail, reference }: { detail: EvidenceDetail; reference: ReportRef }) {
  const firstLine = useRef<HTMLSpanElement>(null);
  useEffect(() => {
    firstLine.current?.scrollIntoView({ block: 'center', inline: 'nearest' });
  }, [detail.evidence_id, reference.start, reference.end]);

  return (
    <pre className="ms-mono ms-evidence-code" aria-label="已读取的源码">
      {detail.lines.map((line, index) => {
        const lineNumber = detail.start + index;
        const selected = lineNumber >= reference.start && lineNumber <= reference.end;
        return (
          <span
            key={lineNumber}
            ref={selected && lineNumber === reference.start ? firstLine : undefined}
            className={`ms-evidence-line${selected ? ' ms-evidence-line--selected' : ''}`}
          >{line}</span>
        );
      })}
    </pre>
  );
}

export interface SnapshotCodeViewerProps {
  lines: string[];
  highlightRange?: { start: number; end: number };
  readRanges?: [number, number][];
  ariaLabel?: string;
}

function inRanges(lineNumber: number, ranges?: [number, number][]): boolean {
  if (!ranges || ranges.length === 0) return false;
  return ranges.some(([start, end]) => lineNumber >= start && lineNumber <= end);
}

// SnapshotCodeViewer 渲染完整快照文件：独立不可选中行号槽 + 已读区间标记 + 引用区间高亮定位。
export function SnapshotCodeViewer({
  lines,
  highlightRange,
  readRanges,
  ariaLabel = '快照源码全文',
}: SnapshotCodeViewerProps) {
  const firstHighlight = useRef<HTMLDivElement>(null);
  const highlightStart = highlightRange?.start;
  const highlightEnd = highlightRange?.end;

  useEffect(() => {
    if (highlightStart !== undefined) {
      firstHighlight.current?.scrollIntoView({ block: 'center', inline: 'nearest' });
    }
  }, [highlightStart, highlightEnd, lines]);

  return (
    <div className="ms-mono ms-evidence-code ms-snapshot-code" role="region" aria-label={ariaLabel}>
      {lines.map((line, index) => {
        const lineNumber = index + 1;
        const selected = highlightStart !== undefined && highlightEnd !== undefined
          && lineNumber >= highlightStart && lineNumber <= highlightEnd;
        const isRead = inRanges(lineNumber, readRanges);
        const cls = [
          'ms-snapshot-line',
          selected ? 'ms-evidence-line--selected' : '',
          isRead ? 'ms-snapshot-line--read' : '',
        ].filter(Boolean).join(' ');

        return (
          <div
            key={lineNumber}
            ref={selected && lineNumber === highlightStart ? firstHighlight : undefined}
            className={cls}
          >
            <span className="ms-snapshot-gutter" aria-hidden="true">{lineNumber}</span>
            <span className="ms-snapshot-text">{line || ' '}</span>
          </div>
        );
      })}
    </div>
  );
}
