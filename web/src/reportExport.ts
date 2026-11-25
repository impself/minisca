import {
  getEvidence,
  type CandidateAnnotation,
  type EvidenceDetail,
  type ReportCandidate,
  type ReportRef,
} from './api';

// 已确认漏洞的批量导出与修复建议 Prompt：全部由已加载的报告、人工判定和
// 取证片段生成，不调用模型。字段名与服务端 Markdown 报告保持一致。

interface ConfirmedCandidate {
  item: ReportCandidate;
  index: number;
  annotation: CandidateAnnotation;
}

export function isConfirmed(entry: {
  item: ReportCandidate;
  index: number;
  annotation?: CandidateAnnotation;
}): entry is ConfirmedCandidate {
  return entry.annotation?.verdict === 'confirmed';
}

function locationOf(item: ReportCandidate): string {
  return `${item.location.path}:${item.location.start}-${item.location.end}`;
}

function reviewLine(item: ReportCandidate): string {
  const review = item.verification_review;
  if (!review) return '';
  const label = review.status === 'confirmed_both' ? '双方独立确认'
    : review.status === 'disputed' ? '存在分歧'
      : '未经独立复核';
  return review.reason ? `${label}（${review.reason}）` : label;
}

export function buildConfirmedMarkdown(runId: string, confirmed: ConfirmedCandidate[]): string {
  const lines = [
    '# MiniSCA 已确认漏洞',
    '',
    `- 运行编号：\`${runId}\``,
    `- 导出时间：${new Date().toLocaleString('zh-CN', { hour12: false })}`,
    `- 范围：人工判定为「确认漏洞」的候选，共 ${confirmed.length} 项`,
    '',
  ];
  confirmed.forEach(({ item, annotation }, i) => {
    lines.push(`### ${i + 1}. ${item.title}`, '');
    lines.push(`- 位置：\`${locationOf(item)}\``);
    const review = reviewLine(item);
    if (review) lines.push(`- 独立复核：${review}`);
    if (item.description) lines.push(`- 描述：${item.description}`);
    if (item.poc) lines.push(`- PoC／验证：${item.poc}`);
    lines.push(`- 验证状态：${item.verification || '未运行验证'}`);
    if (item.impact) lines.push(`- 影响范围：${item.impact}`);
    if (item.trace) lines.push(`- 链路 Trace：${item.trace}`);
    lines.push(`- 人工判定：确认漏洞${annotation.note ? `（${annotation.note}）` : ''}`, '');
  });
  return lines.join('\n');
}

export function buildConfirmedJson(scanId: string, runId: string, confirmed: ConfirmedCandidate[]): string {
  return JSON.stringify({
    exported_at: new Date().toISOString(),
    scan_id: scanId,
    run_id: runId,
    filter: { verdict: 'confirmed' },
    candidates: confirmed.map(({ item, index, annotation }) => ({ item_index: index, ...item, annotation })),
  }, null, 2);
}

// 同一份证据只取一次；取不到时返回 null，由调用方在结果里注明。
async function snippetOf(
  scanId: string,
  runId: string,
  ref: ReportRef,
  cache: Map<string, Promise<EvidenceDetail | null>>,
): Promise<EvidenceDetail | null> {
  if (!ref.evidence_id) return null;
  let pending = cache.get(ref.evidence_id);
  if (!pending) {
    pending = getEvidence(scanId, runId, ref.evidence_id).catch(() => null);
    cache.set(ref.evidence_id, pending);
  }
  return pending;
}

// buildFixPrompt 生成可直接交给编码助手的修复请求：每条漏洞带五字段摘要与
// 相关源码片段。note 是人工核查备注，供修复时参考。
export async function buildFixPrompt(
  scanId: string,
  runId: string,
  items: Array<{ item: ReportCandidate; note?: string }>,
): Promise<string> {
  const cache = new Map<string, Promise<EvidenceDetail | null>>();
  const sections = await Promise.all(items.map(async ({ item, note }, i) => {
    const refs: ReportRef[] = item.refs?.length
      ? item.refs
      : [{ path: item.location.path, start: item.location.start, end: item.location.end }];
    const snippets = await Promise.all(refs.map(async (ref) => ({
      ref,
      detail: await snippetOf(scanId, runId, ref, cache),
    })));
    const lines = [
      `## 漏洞 ${i + 1}：${item.title}`,
      '',
      `- 位置：\`${locationOf(item)}\``,
      `- 验证状态：${item.verification || '未运行验证'}`,
    ];
    if (note) lines.push(`- 人工核查备注：${note}`);
    if (item.impact) lines.push(`- 影响范围：${item.impact}`);
    lines.push('', '### 漏洞描述', '', item.description || '（报告未填写描述）');
    if (item.poc) lines.push('', '### PoC／验证', '', item.poc);
    if (item.trace) lines.push('', '### 链路 Trace', '', item.trace);
    lines.push('', '### 相关源码');
    for (const { ref, detail } of snippets) {
      lines.push('', `\`${ref.path}:${ref.start}-${ref.end}\``);
      if (detail) {
        lines.push('```', detail.lines.join('\n'), '```');
      } else {
        lines.push('（未取得该区间的取证片段，请先读取此文件确认当前内容）');
      }
    }
    return lines.join('\n');
  }));

  return [
    `请修复以下 ${items.length} 个已确认的安全漏洞（MiniSCA 静态审查结果）。要求：`,
    '- 改动尽量小，不改变接口与正常业务行为；',
    '- 修复后逐条说明改了什么、为什么能消除该问题、如何验证；',
    '- 「相关源码」是审查时的只读取证片段，动手前先读取相关文件确认当前内容。',
    '',
    sections.join('\n\n'),
    '',
  ].join('\n');
}
