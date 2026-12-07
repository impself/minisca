import { useEffect, useMemo, useState } from 'react';
import { ApiError, getReport, type CandidateAnnotation, type RunReport } from '../api';

// useRunReportAnnotations 加载一次运行的持久报告，并持有人工判定状态。
export function useRunReportAnnotations(scanId: string, runId: string): {
  report: RunReport | null;
  error: string | null;
  annotations: Record<string, CandidateAnnotation>;
  changeAnnotation: (kind: CandidateAnnotation['kind'], index: number, next: CandidateAnnotation) => void;
} {
  const [report, setReport] = useState<RunReport | null>(null);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    let cancelled = false;
    setReport(null);
    setError(null);
    getReport(scanId, runId)
      .then((data) => {
        if (!cancelled) setReport(data);
      })
      .catch((err: Error) => {
        if (!cancelled) setError(err instanceof ApiError ? err.message : '报告加载失败');
      });
    return () => {
      cancelled = true;
    };
  }, [scanId, runId]);

  // 人工判定的唯一来源：问题清单与人工审核汇总两个页签都读写这一份，
  // 任一处保存成功后另一处立即一致（修复提示、批量导出、筛选计数同步）。
  // 以报告自带的判定为基底、叠加本页保存过的修改：报告加载完成的那一帧
  // 数据就是对的，不存在「先空后满」的中间帧。修改按运行编号隔离——同一
  // 组件实例在切换运行时不卸载，条目下标在各运行间会复用。
  const [annotationEdits, setAnnotationEdits] = useState<{ runId: string; items: Record<string, CandidateAnnotation> }>(
    { runId: '', items: {} },
  );
  const edits = annotationEdits.runId === runId ? annotationEdits.items : {};
  const annotations = useMemo(() => {
    const merged: Record<string, CandidateAnnotation> = {};
    for (const a of report?.annotations ?? []) {
      merged[`${a.kind}:${a.item_index}`] = a;
    }
    return { ...merged, ...edits };
  }, [report, edits]);
  const changeAnnotation = (kind: CandidateAnnotation['kind'], index: number, next: CandidateAnnotation) => {
    setAnnotationEdits((current) => ({
      runId,
      items: { ...(current.runId === runId ? current.items : {}), [`${kind}:${index}`]: next },
    }));
  };

  return { report, error, annotations, changeAnnotation };
}
