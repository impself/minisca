import { useEffect, useRef } from 'react';
import type { EvidenceDetail, ReportRef } from '../api';

// EvidenceCode 渲染证据原文：行号按读取起始连续编号，引用区间高亮并把
// 区间首行滚动到可视中部。供证据抽屉（EvidencePanel）与图谱详情面板共用。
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
