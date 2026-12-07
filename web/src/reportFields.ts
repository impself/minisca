import type { ReportCandidate, ReportRef } from './api';

// 报告字段的展示兜底与位置计算：渲染（CandidateCard 等）与导出
// （reportExport）两条路径共用。复核文案两条路径各自维护，不在这里合并。

// candidateRefs 返回候选的证据引用；旧报告没有 refs 时回退到主位置。
export function candidateRefs(candidate: ReportCandidate): ReportRef[] {
  return candidate.refs?.length
    ? candidate.refs
    : [{ path: candidate.location.path, start: candidate.location.start, end: candidate.location.end }];
}

// verificationText 兜底展示验证状态：报告缺该项时明确标注未运行验证。
export function verificationText(item: ReportCandidate): string {
  return item.verification || '未运行验证';
}

// locationText 生成 `path:start-end` 形式的位置串。
export function locationText(ref: { path: string; start: number; end: number }): string {
  return `${ref.path}:${ref.start}-${ref.end}`;
}

// candidatePaths 汇总候选主位置与全部引用涉及的文件，供覆盖图与快照浏览标注。
export function candidatePaths(candidates: ReportCandidate[]): Set<string> {
  return new Set(candidates.flatMap((item) => [
    item.location.path,
    ...(item.refs?.map((ref) => ref.path) ?? []),
  ]));
}
