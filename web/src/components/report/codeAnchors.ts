import type { ReportCandidate } from '../../api';
import type { CodeAnchor, CodeAnchorKind } from './types';

function pushAnchor(
  out: CodeAnchor[],
  seen: Set<string>,
  kind: CodeAnchorKind,
  label: string,
  start: number,
  end: number,
) {
  if (!Number.isInteger(start) || start < 1) return;
  const safeEnd = Number.isInteger(end) && end >= start ? end : start;
  const key = `${kind}:${start}:${safeEnd}:${label}`;
  if (seen.has(key)) return;
  seen.add(key);
  out.push({ kind, label, start, end: safeEnd });
}

// collectCandidateAnchorsForPath 收集单条候选在指定文件上的多段命名锚点：
// 主位置、trace_steps、verifier_refs 与 arbiter_refs，按起始行排序去重。
export function collectCandidateAnchorsForPath(
  candidate: ReportCandidate,
  path: string,
  candidateIndex?: number,
): CodeAnchor[] {
  const out: CodeAnchor[] = [];
  const seen = new Set<string>();
  const prefix = candidateIndex !== undefined ? `#${String(candidateIndex + 1).padStart(2, '0')} ` : '';

  if (candidate.location.path === path) {
    pushAnchor(out, seen, 'primary', `${prefix}主位置`, candidate.location.start, candidate.location.end);
  }
  candidate.trace_steps?.forEach((step, idx) => {
    if (step.path !== path) return;
    pushAnchor(out, seen, 'trace', `${prefix}链路 #${idx + 1}`, step.start, step.end);
  });
  candidate.verification_review?.verifier_refs?.forEach((ref, idx) => {
    if (ref.path !== path) return;
    const suffix = (candidate.verification_review?.verifier_refs?.length ?? 0) > 1 ? ` #${idx + 1}` : '';
    pushAnchor(out, seen, 'verifier', `${prefix}复核${suffix}`, ref.start, ref.end);
  });
  candidate.verification_review?.arbiter_refs?.forEach((ref, idx) => {
    if (ref.path !== path) return;
    const suffix = (candidate.verification_review?.arbiter_refs?.length ?? 0) > 1 ? ` #${idx + 1}` : '';
    pushAnchor(out, seen, 'arbiter', `${prefix}仲裁${suffix}`, ref.start, ref.end);
  });

  return out.sort((a, b) => a.start - b.start || a.end - b.end);
}

// collectReportAnchorsForPath 聚合整份报告在当前文件上的全部候选锚点，供源码浏览器导航。
export function collectReportAnchorsForPath(candidates: ReportCandidate[], path: string): CodeAnchor[] {
  const out: CodeAnchor[] = [];
  const seen = new Set<string>();
  candidates.forEach((cand, idx) => {
    for (const anchor of collectCandidateAnchorsForPath(cand, path, idx)) {
      pushAnchor(out, seen, anchor.kind, anchor.label, anchor.start, anchor.end);
    }
  });
  return out.sort((a, b) => a.start - b.start || a.end - b.end);
}

export function findMatchingAnchorIndex(
  anchors: CodeAnchor[],
  range?: { start: number; end: number },
): number {
  if (anchors.length === 0) return -1;
  if (!range) return 0;
  const exact = anchors.findIndex((a) => a.start === range.start && a.end === range.end);
  if (exact >= 0) return exact;
  return anchors.findIndex((a) => a.start <= range.end && a.end >= range.start);
}

// resolveFocusRange 返回查看器当前高亮的区间：点击传入的区间保持原样，
// 只有手动切换锚点后才改用锚点区间；没有点击区间时定位到当前锚点。
export function resolveFocusRange(
  anchor: CodeAnchor | undefined,
  clicked: { start: number; end: number } | undefined,
  manual: { start?: number; end?: number } | null,
): { start: number; end: number } | undefined {
  const manualActive = manual !== null && clicked !== undefined
    && manual.start === clicked.start && manual.end === clicked.end;
  if (clicked && !manualActive) return clicked;
  return anchor && { start: anchor.start, end: anchor.end };
}
