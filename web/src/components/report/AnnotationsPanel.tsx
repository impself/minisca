import { Empty } from 'antd';
import type { CandidateAnnotation, RunReport } from '../../api';
import { AnnotateControls } from './AnnotateControls';

// AnnotationsPanel 是人工审核汇总页签。判定状态由 ReportSwitcher 统一持有
// 并经 props 传入，与问题清单页签共用同一份数据。
export function AnnotationsPanel({ report, scanId, runId, annotations, onAnnotationChange }: {
  report: RunReport;
  scanId: string;
  runId: string;
  annotations: Record<string, CandidateAnnotation>;
  onAnnotationChange: (kind: CandidateAnnotation['kind'], index: number, next: CandidateAnnotation) => void;
}) {
  const rep = report.run.report!;
  const rows: Array<{ kind: CandidateAnnotation['kind']; index: number; title: string }> = [
    ...rep.candidates.map((item, index) => ({ kind: 'candidate' as const, index, title: item.title })),
    ...rep.excluded.map((item, index) => ({ kind: 'excluded' as const, index, title: item.title })),
  ];
  const annotatedCount = rows.filter((row) => annotations[`${row.kind}:${row.index}`]).length;
  return (
    <div className="ms-detail-panel">
      <p className="ms-chat-meta">已判定 {annotatedCount} / {rows.length} 条；判定属人工记录，不进入 Agent 调查上下文。</p>
      {rows.length === 0 && <Empty description="报告没有候选或排除项" />}
      <ul className="ms-anno-list">
        {rows.map((row) => {
          const annotation = annotations[`${row.kind}:${row.index}`];
          return (
            <li key={`${row.kind}:${row.index}`}>
              <span className={`ms-chip ${row.kind === 'candidate' ? 'ms-chip--error' : 'ms-chip--success'}`}>
                {row.kind === 'candidate' ? '候选' : '排除'}
              </span>
              <span className="ms-anno-title ms-detail-ellipsis" title={row.title}>{row.title}</span>
              <AnnotateControls
                scanId={scanId}
                runId={runId}
                kind={row.kind}
                index={row.index}
                annotation={annotation}
                onDone={(next) => onAnnotationChange(row.kind, row.index, next)}
              />
            </li>
          );
        })}
      </ul>
    </div>
  );
}
