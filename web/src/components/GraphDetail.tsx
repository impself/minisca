import { useEffect, useState } from 'react';
import { Alert, Button, Skeleton, Tabs } from 'antd';
import {
  ApiError,
  getEvidence,
  type CandidateAnnotation,
  type EvidenceDetail,
  type ReportCandidate,
  type ReportRef,
} from '../api';
import { traceNodes } from '../format';
import { candidateRefs, locationText, verificationText } from '../reportFields';
import { EvidenceCode } from './EvidenceCode';
import { resolveCandidateGraphStatus, type ValidAttackChain } from './graphModel';
import type { CodeInspectionTarget } from './ReportView';

type DetailTab = 'detail' | 'evidence' | 'trace' | 'chain';

const chainSeverityLabel: Record<'critical' | 'high' | 'medium', string> = {
  critical: '严重',
  high: '高危',
  medium: '中危',
};

// GraphDetail 是图谱右侧详情面板：候选五字段、证据原文（经证据接口
// 懒加载，唯一允许的网络请求）、链路 Trace 与组合攻击链详情。
export function GraphDetail({
  scanId,
  runId,
  candidate,
  candidateIndex = null,
  annotation,
  selectedChain = null,
  candidates = [],
  activeRef,
  onRefSelect,
  onSelectCandidate,
  onInspectTarget,
}: {
  scanId: string;
  runId: string;
  candidate: ReportCandidate | null;
  candidateIndex?: number | null;
  annotation?: CandidateAnnotation;
  selectedChain?: ValidAttackChain | null;
  candidates?: ReportCandidate[];
  activeRef: ReportRef | null;
  onRefSelect: (ref: ReportRef) => void;
  onSelectCandidate?: (index: number | null) => void;
  onInspectTarget?: (target: CodeInspectionTarget) => void;
}) {
  const [tab, setTab] = useState<DetailTab>('detail');
  const [evidence, setEvidence] = useState<EvidenceDetail | null>(null);
  const [evidenceError, setEvidenceError] = useState<string | null>(null);
  const [evidenceMissing, setEvidenceMissing] = useState(false);

  useEffect(() => {
    const id = activeRef?.evidence_id;
    if (!id) {
      setEvidence(null);
      setEvidenceError(null);
      setEvidenceMissing(false);
      return;
    }
    let cancelled = false;
    setEvidence(null);
    setEvidenceError(null);
    setEvidenceMissing(false);
    getEvidence(scanId, runId, id)
      .then((detail) => {
        if (!cancelled) setEvidence(detail);
      })
      .catch((err: Error) => {
        if (!cancelled) {
          // 404 多为历史报告缺少运行级取证关联：给出确定的原因，并提供
          // 只读快照对应位置的入口，而不是让用户对着重试提示。
          if (err instanceof ApiError && err.status === 404) {
            setEvidenceError('找不到这次审查的读取记录（报告生成时没有保存，或记录已清理）');
            setEvidenceMissing(true);
          } else {
            setEvidenceError(err instanceof ApiError ? err.message : '源码原文读取失败');
          }
        }
      });
    return () => {
      cancelled = true;
    };
  }, [scanId, runId, activeRef?.evidence_id]);

  // 选中引用切到证据页签；换候选回到详情页签；仅选中攻击链时切到攻击链页签。
  useEffect(() => {
    if (activeRef) setTab('evidence');
  }, [activeRef]);
  useEffect(() => {
    if (candidate) setTab('detail');
  }, [candidate]);
  useEffect(() => {
    if (selectedChain && !candidate) setTab('chain');
    else if (!selectedChain && tab === 'chain') setTab('detail');
  }, [selectedChain, candidate, tab]);

  const refs: ReportRef[] = candidate ? candidateRefs(candidate) : [];
  const statusInfo = candidate ? resolveCandidateGraphStatus(candidate, annotation) : null;

  const items = [
    ...(selectedChain ? [{
      key: 'chain',
      label: '攻击链',
      children: (
        <div className="ms-gd-body">
          <div className="ms-gd-chain-head">
            <span className={`ms-graph-chain-sev ms-graph-chain-sev--${selectedChain.chain.severity}`}>
              {chainSeverityLabel[selectedChain.chain.severity]}
            </span>
            <p className="ms-gd-title">{selectedChain.chain.title}</p>
          </div>
          <div className="ms-gd-refs">
            <span className="ms-field-key">涉及问题</span>
            {selectedChain.validIndices.map((idx, stepIdx) => {
              const targetCand = candidates[idx];
              if (!targetCand) return null;
              return (
                <button
                  key={`${idx}:${stepIdx}`}
                  type="button"
                  className="ms-ref-link ms-mono"
                  onClick={() => onSelectCandidate?.(idx)}
                >
                  #{String(idx + 1).padStart(2, '0')} {targetCand.title}
                </button>
              );
            })}
          </div>
          {selectedChain.chain.steps.length > 0 && (
            <div>
              <span className="ms-field-key">攻击步序</span>
              <ol className="ms-gd-chain-steps">
                {selectedChain.chain.steps.map((step, i) => (
                  <li key={i}>{step}</li>
                ))}
              </ol>
            </div>
          )}
          {selectedChain.chain.business_impact && (
            <p className="ms-gd-field">
              <span className="ms-field-key">业务影响</span>
              {selectedChain.chain.business_impact}
            </p>
          )}
        </div>
      ),
    }] : []),
    {
      key: 'detail',
      label: '问题详情',
      children: candidate ? (
        <div className="ms-gd-body">
          <p className="ms-gd-title">
            {candidateIndex !== null ? `#${String(candidateIndex + 1).padStart(2, '0')} ` : ''}
            {candidate.title}
          </p>
          {statusInfo && (
            <div className="ms-gd-status-row">
              <span className="ms-badge">{statusInfo.detail}</span>
              {annotation?.note && <span className="ms-chat-meta">备注：{annotation.note}</span>}
            </div>
          )}
          <p className="ms-gd-field">
            <span className="ms-field-key">漏洞位置</span>
            <span className="ms-mono">{locationText(candidate.location)}</span>
          </p>
          {candidate.description && (
            <p className="ms-gd-field"><span className="ms-field-key">描述</span>{candidate.description}</p>
          )}
          {candidate.poc && (
            <p className="ms-gd-field"><span className="ms-field-key">PoC／验证</span>{candidate.poc}</p>
          )}
          <p className="ms-gd-field"><span className="ms-field-key">验证状态</span>{verificationText(candidate)}</p>
          {candidate.impact && (
            <p className="ms-gd-field"><span className="ms-field-key">影响范围</span>{candidate.impact}</p>
          )}
          {candidate.verification_review?.reason && (
            <p className="ms-gd-field">
              <span className="ms-field-key">复核意见</span>
              {candidate.verification_review.reason}
            </p>
          )}
          {candidate.verification_review?.arbiter_reason && (
            <p className="ms-gd-field">
              <span className="ms-field-key">仲裁结论</span>
              {candidate.verification_review.arbiter_reason}
            </p>
          )}
          <div className="ms-gd-refs">
            <span className="ms-field-key">引用</span>
            {refs.map((ref, i) => (
              <button
                key={i}
                type="button"
                className={`ms-ref-link ms-mono${ref.evidence_id ? '' : ' ms-ref-link--unverified'}`}
                onClick={() => {
                  if (ref.evidence_id) {
                    onRefSelect(ref);
                  } else if (onInspectTarget) {
                    onInspectTarget({ path: ref.path, start: ref.start, end: ref.end, reference: ref });
                  }
                }}
              >
                {locationText(ref)}
              </button>
            ))}
          </div>
        </div>
      ) : (
        <p className="ms-gd-empty">在图中点击一个问题查看详情。</p>
      ),
    },
    {
      key: 'evidence',
      label: '源码原文',
      children: !activeRef ? (
        <p className="ms-gd-empty">在问题详情中点击位置查看原文。</p>
      ) : !activeRef.evidence_id ? (
        <p className="ms-gd-empty">这条引用没有关联的读取记录，无法显示原文。</p>
      ) : evidenceError ? (
        <div>
          <Alert type={evidenceMissing ? 'warning' : 'error'} showIcon message="源码原文读取失败" description={evidenceError} />
          {evidenceMissing && onInspectTarget && (
            <Button
              size="small"
              style={{ marginTop: 8 }}
              onClick={() => onInspectTarget({
                path: activeRef.path,
                start: activeRef.start,
                end: activeRef.end,
                reference: activeRef,
              })}
            >
              在代码包中查看该位置
            </Button>
          )}
        </div>
      ) : evidence ? (
        <div className="ms-gd-body">
          <div className="ms-gd-evidence-bar">
            <p className="ms-chat-meta ms-mono">
              {evidence.path} · {evidence.start}-{evidence.end} / {evidence.total_lines} 行 · {evidence.sha256.slice(0, 16)}…
            </p>
            {onInspectTarget && (
              <Button
                size="small"
                type="link"
                onClick={() => onInspectTarget({
                  path: evidence.path,
                  start: activeRef.start,
                  end: activeRef.end,
                  evidenceId: activeRef.evidence_id,
                  evidenceDetail: evidence,
                  reference: activeRef,
                  initialView: 'full',
                })}
              >
                完整文件预览
              </Button>
            )}
          </div>
          <EvidenceCode detail={evidence} reference={activeRef} />
        </div>
      ) : (
        <Skeleton active title={false} paragraph={{ rows: 8 }} />
      ),
    },
    {
      key: 'trace',
      label: '漏洞链路',
      children: candidate?.trace_steps && candidate.trace_steps.length > 0 ? (
        <ol className="ms-trace">
          {candidate.trace_steps.map((step, i) => (
            <li key={i} className="ms-trace-node">
              <span>{step.description}</span>
              <button
                type="button"
                className={`ms-ref-link ms-mono${step.evidence_id ? '' : ' ms-ref-link--unverified'}`}
                onClick={() => {
                  if (step.evidence_id) {
                    onRefSelect(step);
                  } else if (onInspectTarget) {
                    onInspectTarget({ path: step.path, start: step.start, end: step.end, reference: step });
                  }
                }}
              >
                {locationText(step)}
              </button>
            </li>
          ))}
        </ol>
      ) : candidate?.trace ? (
        <ol className="ms-trace">
          {traceNodes(candidate.trace).map((node, i) => (
            <li key={i} className="ms-trace-node ms-mono">{node}</li>
          ))}
        </ol>
      ) : (
        <p className="ms-gd-empty">{candidate ? '这个问题没有漏洞链路。' : '在图中选择一个问题后查看漏洞链路。'}</p>
      ),
    },
  ];

  return (
    <Tabs
      className="ms-gd"
      activeKey={tab}
      onChange={(key) => setTab(key as DetailTab)}
      size="small"
      items={items}
    />
  );
}
