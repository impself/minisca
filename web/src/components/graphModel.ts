import type { AttackChain, CandidateAnnotation, ReportCandidate } from '../api';

export interface CandidateGraphStatus {
  label: string;
  detail: string;
  stripClass: string;
  statusClass: string;
  isFalsePositive: boolean;
}

export interface AttackChainHop {
  from: number;
  to: number;
  step: number;
}

export interface ValidAttackChain {
  chainIndex: number;
  chain: AttackChain;
  validIndices: number[];
  hops: AttackChainHop[];
}

function reviewStatusLabel(candidate: ReportCandidate): { label: string; stripClass: string; statusClass: string } | null {
  const review = candidate.verification_review;
  if (!review) return null;
  if (review.status === 'confirmed_both') {
    return { label: '双方独立确认', stripClass: 'ms-gc-strip--verified', statusClass: 'ms-gc-status--verified' };
  }
  if (review.status === 'arbitrated_confirmed') {
    return { label: '争议仲裁确认', stripClass: 'ms-gc-strip--verified', statusClass: 'ms-gc-status--verified' };
  }
  if (review.status === 'disputed') {
    return {
      label: review.verifier_verdict === 'insufficient' ? '复核证据不足' : '复核有分歧',
      stripClass: 'ms-gc-strip--disputed',
      statusClass: 'ms-gc-status--disputed',
    };
  }
  return null;
}

// resolveCandidateGraphStatus 按「人工判定优先，独立复核次之，默认待人工核查」派生图谱节点状态。
export function resolveCandidateGraphStatus(
  candidate: ReportCandidate,
  annotation?: CandidateAnnotation,
): CandidateGraphStatus {
  const review = reviewStatusLabel(candidate);
  if (annotation?.verdict === 'confirmed') {
    return {
      label: '人工已确认',
      detail: review ? `人工已确认 · ${review.label}` : '人工已确认',
      stripClass: 'ms-gc-strip--confirmed',
      statusClass: 'ms-gc-status--confirmed',
      isFalsePositive: false,
    };
  }
  if (annotation?.verdict === 'false_positive') {
    return {
      label: '人工标误报',
      detail: review ? `人工标误报 · ${review.label}` : '人工标误报',
      stripClass: 'ms-gc-strip--fp',
      statusClass: 'ms-gc-status--fp',
      isFalsePositive: true,
    };
  }
  if (review) {
    return {
      label: review.label,
      detail: `${review.label} · 待人工核查`,
      stripClass: review.stripClass,
      statusClass: review.statusClass,
      isFalsePositive: false,
    };
  }
  return {
    label: '待人工核查',
    detail: '未经独立复核 · 待人工核查',
    stripClass: 'ms-gc-strip--cand',
    statusClass: '',
    isFalsePositive: false,
  };
}

// buildValidAttackChains 严格校验 0 <= idx < candidateCount，去重相邻重复节点后生成有向步序边。
export function buildValidAttackChains(
  chains: AttackChain[] | undefined,
  candidateCount: number,
): ValidAttackChain[] {
  if (!chains || chains.length === 0 || candidateCount <= 0) return [];
  const out: ValidAttackChain[] = [];
  chains.forEach((chain, chainIndex) => {
    const validIndices: number[] = [];
    for (const idx of chain.candidate_indices) {
      if (!Number.isInteger(idx) || idx < 0 || idx >= candidateCount) continue;
      if (validIndices.length > 0 && validIndices[validIndices.length - 1] === idx) continue;
      validIndices.push(idx);
    }
    if (validIndices.length === 0) return;
    const hops: AttackChainHop[] = [];
    for (let i = 0; i < validIndices.length - 1; i++) {
      hops.push({
        from: validIndices[i],
        to: validIndices[i + 1],
        step: i + 1,
      });
    }
    out.push({ chainIndex, chain, validIndices, hops });
  });
  return out;
}
