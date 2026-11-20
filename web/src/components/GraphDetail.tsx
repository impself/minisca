import { useEffect, useState } from 'react';
import { Alert, Button, Skeleton, Tabs } from 'antd';
import { ApiError, getEvidence, type EvidenceDetail, type ReportCandidate, type ReportRef } from '../api';
import { traceNodes } from '../format';
import { EvidenceCode } from './EvidenceCode';
import type { CodeInspectionTarget } from './ReportView';

type DetailTab = 'detail' | 'evidence' | 'trace';

// GraphDetail 是图谱右侧详情面板：候选五字段、证据原文（经证据接口
// 懒加载，唯一允许的网络请求）与链路 Trace 时间轴。无 evidence_id 的
// 引用渲染为不可点击的纯文本。
export function GraphDetail({ scanId, runId, candidate, activeRef, onRefSelect, onInspectTarget }: {
  scanId: string;
  runId: string;
  candidate: ReportCandidate | null;
  activeRef: ReportRef | null;
  onRefSelect: (ref: ReportRef) => void;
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
            setEvidenceError('无法确认本次运行的取证记录（该报告早于取证关联机制或无运行级读取记录）');
            setEvidenceMissing(true);
          } else {
            setEvidenceError(err instanceof ApiError ? err.message : '证据回查失败');
          }
        }
      });
    return () => {
      cancelled = true;
    };
  }, [scanId, runId, activeRef?.evidence_id]);

  // 选中引用即切到证据页签；换候选回到详情页签。
  useEffect(() => {
    if (activeRef) setTab('evidence');
  }, [activeRef]);
  useEffect(() => {
    if (candidate) setTab('detail');
  }, [candidate]);

  const refs: ReportRef[] = candidate
    ? (candidate.refs?.length
      ? candidate.refs
      : [{ path: candidate.location.path, start: candidate.location.start, end: candidate.location.end }])
    : [];

  return (
    <Tabs
      className="ms-gd"
      activeKey={tab}
      onChange={(key) => setTab(key as DetailTab)}
      size="small"
      items={[
        {
          key: 'detail',
          label: '候选详情',
          children: candidate ? (
            <div className="ms-gd-body">
              <p className="ms-gd-title">{candidate.title}</p>
              <p className="ms-gd-field">
                <span className="ms-field-key">位置</span>
                <span className="ms-mono">{candidate.location.path}:{candidate.location.start}-{candidate.location.end}</span>
              </p>
              {candidate.description && (
                <p className="ms-gd-field"><span className="ms-field-key">描述</span>{candidate.description}</p>
              )}
              {candidate.poc && (
                <p className="ms-gd-field"><span className="ms-field-key">PoC／验证</span>{candidate.poc}</p>
              )}
              <p className="ms-gd-field"><span className="ms-field-key">验证状态</span>{candidate.verification || '未运行验证'}</p>
              {candidate.impact && (
                <p className="ms-gd-field"><span className="ms-field-key">影响范围</span>{candidate.impact}</p>
              )}
              <div className="ms-gd-refs">
                <span className="ms-field-key">引用</span>
                {refs.map((ref, i) => (
                  ref.evidence_id ? (
                    <button key={i} type="button" className="ms-ref-link ms-mono" onClick={() => onRefSelect(ref)}>
                      {ref.path}:{ref.start}-{ref.end}
                    </button>
                  ) : (
                    <code key={i} className="ms-ref-plain ms-mono">{ref.path}:{ref.start}-{ref.end}</code>
                  )
                ))}
              </div>
            </div>
          ) : (
            <p className="ms-gd-empty">在画布中点击候选节点查看详情。</p>
          ),
        },
        {
          key: 'evidence',
          label: '证据原文',
          children: !activeRef ? (
            <p className="ms-gd-empty">在候选详情中点击引用查看原文。</p>
          ) : !activeRef.evidence_id ? (
            <p className="ms-gd-empty">该引用没有证据编号，不能回查原文。</p>
          ) : evidenceError ? (
            <div>
              <Alert type={evidenceMissing ? 'warning' : 'error'} showIcon message="证据回查失败" description={evidenceError} />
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
                  在只读快照中查看该位置
                </Button>
              )}
            </div>
          ) : evidence ? (
            <div className="ms-gd-body">
              <p className="ms-chat-meta ms-mono">
                {evidence.path} · {evidence.start}-{evidence.end} / {evidence.total_lines} 行 · {evidence.sha256.slice(0, 16)}…
              </p>
              <EvidenceCode detail={evidence} reference={activeRef} />
            </div>
          ) : (
            <Skeleton active title={false} paragraph={{ rows: 8 }} />
          ),
        },
        {
          key: 'trace',
          label: '链路 Trace',
          children: candidate?.trace ? (
            <ol className="ms-trace">
              {traceNodes(candidate.trace).map((node, i) => (
                <li key={i} className="ms-trace-node ms-mono">{node}</li>
              ))}
            </ol>
          ) : (
            <p className="ms-gd-empty">{candidate ? '该候选没有链路描述。' : '在画布中选择候选节点后查看链路。'}</p>
          ),
        },
      ]}
    />
  );
}
