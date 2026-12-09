import { useEffect, useState } from 'react';
import { App as AntApp, Button, Input, Popover, Tooltip } from 'antd';
import {
  CheckOutlined,
  CopyOutlined,
  EditOutlined,
  ExclamationCircleOutlined,
  SafetyOutlined,
  ThunderboltOutlined,
} from '@ant-design/icons';
import { CopyButton } from '../CopyButton';
import { RefLink } from './RefLink';
import { traceNodes } from '../../format';
import { candidateRefs, verificationText } from '../../reportFields';
import { buildFixPrompt } from '../../reportExport';
import { ApiError, annotateRunItem, type CandidateAnnotation, type ReportCandidate } from '../../api';
import { collectCandidateAnchorsForPath } from './codeAnchors';
import type { CodeInspectionTarget } from './types';

// 判定用两个并排按钮而不是下拉：一次点击完成判定，已选项保持高亮。
function CandidateVerdictButtons({ scanId, runId, index, annotation, onAnnotate }: {
  scanId: string;
  runId: string;
  index: number;
  annotation: CandidateAnnotation | undefined;
  onAnnotate: (index: number, annotation: CandidateAnnotation) => void;
}) {
  const { message } = AntApp.useApp();
  const [busy, setBusy] = useState<'confirmed' | 'false_positive' | null>(null);
  const decide = (verdict: 'confirmed' | 'false_positive') => {
    if (busy) return;
    setBusy(verdict);
    const next: CandidateAnnotation = { kind: 'candidate', item_index: index, verdict, note: annotation?.note ?? '' };
    annotateRunItem(scanId, runId, next)
      .then(() => onAnnotate(index, next))
      .catch((err: Error) => message.error(err instanceof ApiError ? `判定失败：${err.message}` : '判定失败，请重试'))
      .finally(() => setBusy(null));
  };
  return (
    <div className="ms-verdict-btns" role="group" aria-label="人工判定">
      <Button
        size="small"
        type={annotation?.verdict === 'confirmed' ? 'primary' : 'default'}
        aria-pressed={annotation?.verdict === 'confirmed'}
        loading={busy === 'confirmed'}
        disabled={busy !== null && busy !== 'confirmed'}
        onClick={() => decide('confirmed')}
      >
        确认漏洞
      </Button>
      <Button
        size="small"
        type={annotation?.verdict === 'false_positive' ? 'primary' : 'default'}
        aria-pressed={annotation?.verdict === 'false_positive'}
        loading={busy === 'false_positive'}
        disabled={busy !== null && busy !== 'false_positive'}
        onClick={() => decide('false_positive')}
      >
        误报
      </Button>
    </div>
  );
}

function CandidateNoteButton({ scanId, runId, index, annotation, onAnnotate }: {
  scanId: string;
  runId: string;
  index: number;
  annotation: CandidateAnnotation | undefined;
  onAnnotate: (index: number, annotation: CandidateAnnotation) => void;
}) {
  const { message } = AntApp.useApp();
  const [open, setOpen] = useState(false);
  const [note, setNote] = useState(annotation?.note ?? '');
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    if (open) setNote(annotation?.note ?? '');
  }, [open, annotation?.note]);

  const save = async (verdict: CandidateAnnotation['verdict']) => {
    setBusy(true);
    try {
      const next: CandidateAnnotation = { kind: 'candidate', item_index: index, verdict, note };
      await annotateRunItem(scanId, runId, next);
      onAnnotate(index, next);
      setOpen(false);
    } catch (err) {
      message.error(err instanceof ApiError ? `保存理由失败：${err.message}` : '保存理由失败，请重试');
    } finally {
      setBusy(false);
    }
  };

  return (
    <Popover
      trigger="click"
      open={open}
      onOpenChange={setOpen}
      title="备注"
      content={
        <div className="ms-anno-pop">
          <Input.TextArea
            value={note}
            onChange={(event) => setNote(event.target.value)}
            placeholder="记录依据或误报原因（500 字内）"
            rows={3}
            maxLength={500}
            aria-label="判定理由"
          />
          <div className="ms-anno-pop-actions">
            <Button size="small" disabled={busy} onClick={() => void save('false_positive')}>误报</Button>
            <Button size="small" type="primary" disabled={busy} onClick={() => void save(annotation?.verdict === 'false_positive' ? 'confirmed' : (annotation?.verdict ?? 'confirmed'))}>
              保存
            </Button>
          </div>
        </div>
      }
    >
      <Tooltip title={annotation?.note ? `备注：${annotation.note}` : '添加备注'}>
        <Button type="text" size="small" icon={<EditOutlined />} className="ms-anno-note-btn" aria-label="添加备注">
          {annotation?.note ? '已备注' : '备注'}
        </Button>
      </Tooltip>
    </Popover>
  );
}

function CandidateFixPromptButton({ scanId, runId, item, note, confirmed }: {
  scanId: string;
  runId: string;
  item: ReportCandidate;
  note?: string;
  confirmed: boolean;
}) {
  const { message } = AntApp.useApp();
  const [busy, setBusy] = useState(false);
  const [copied, setCopied] = useState(false);

  // 修复 Prompt 声明的是「已确认漏洞」：待核对或误报条目不得以确认口径
  // 导出，先经人工判定确认后开放。
  if (!confirmed) {
    return (
      <Tooltip title="先判定为「确认漏洞」，才能生成修复提示词">
        <Button
          type="text"
          size="small"
          icon={<CopyOutlined />}
          disabled
          className="ms-anno-note-btn"
          aria-label="复制修复提示词（需先确认漏洞）"
        >
          修复提示词
        </Button>
      </Tooltip>
    );
  }

  const copy = async () => {
    if (busy) return;
    setBusy(true);
    try {
      const text = await buildFixPrompt(scanId, runId, [{ item, note }]);
      await navigator.clipboard.writeText(text);
      setCopied(true);
      message.success('已复制修复提示词，可直接交给编码助手');
      setTimeout(() => setCopied(false), 1800);
    } catch {
      message.error('复制失败，请检查浏览器剪贴板权限');
    } finally {
      setBusy(false);
    }
  };

  return (
    <Tooltip title="生成带源码片段的修复提示词并复制">
      <Button
        type="text"
        size="small"
        icon={copied ? <CheckOutlined /> : <CopyOutlined />}
        loading={busy}
        className="ms-anno-note-btn"
        aria-label="复制修复提示词"
        onClick={() => void copy()}
      >
        {copied ? '已复制' : '修复提示词'}
      </Button>
    </Tooltip>
  );
}

export function CandidateCard({
  scanId,
  runId,
  item,
  index,
  focused,
  annotation,
  activeTarget,
  onFocus,
  onAnnotate,
  onInspectTarget,
  onOpenSkillDraft,
  cardRef,
}: {
  scanId: string;
  runId: string;
  item: ReportCandidate;
  index: number;
  focused: boolean;
  annotation: CandidateAnnotation | undefined;
  activeTarget?: CodeInspectionTarget | null;
  onFocus: () => void;
  onAnnotate: (index: number, annotation: CandidateAnnotation) => void;
  onInspectTarget: (target: CodeInspectionTarget) => void;
  onOpenSkillDraft?: (index: number) => void;
  cardRef?: (el: HTMLLIElement | null) => void;
}) {
  const refs = candidateRefs(item);
  const inspectWithAnchors = (target: CodeInspectionTarget) => {
    const anchors = collectCandidateAnchorsForPath(item, target.path, index);
    onInspectTarget(anchors.length > 0 ? { ...target, anchors } : target);
  };
  const hasVerifiedEvidence = Boolean(item.refs?.some((r) => Boolean(r.evidence_id)));
  const isFP = annotation?.verdict === 'false_positive';
  const isConfirmed = annotation?.verdict === 'confirmed';
  const review = item.verification_review;
  const reviewBadge = review?.status === 'confirmed_both'
    ? { label: '两方都确认', cls: 'ms-chip--ok' }
    : review?.status === 'arbitrated_confirmed'
      ? { label: '仲裁后确认', cls: 'ms-chip--ok' }
      : review?.verifier_verdict === 'insufficient'
        ? { label: '复核认为依据不足', cls: 'ms-chip--warn' }
        : review?.status === 'disputed'
          ? { label: '复核有分歧', cls: 'ms-chip--warn' }
          : { label: '未经复核', cls: 'ms-chip--muted' };

  return (
    <li
      ref={cardRef}
      className={[
        'ms-candidate',
        focused ? 'ms-candidate--focused' : '',
        isFP ? 'ms-candidate--fp' : '',
        isConfirmed ? 'ms-candidate--confirmed' : '',
      ].filter(Boolean).join(' ')}
      onClick={onFocus}
    >
      <div className="ms-candidate-head">
        <span className="ms-cand-code ms-mono">#{String(index + 1).padStart(2, '0')}</span>
        <ExclamationCircleOutlined className="ms-cand-icon" />
        <strong>{item.title}</strong>
        <Tooltip title={review?.reason || reviewBadge.label}>
          <span className={`ms-chip ${reviewBadge.cls}`}>{reviewBadge.label}</span>
        </Tooltip>
        <div className="ms-candidate-verdict-group" onClick={(e) => e.stopPropagation()}>
          <CandidateVerdictButtons
            scanId={scanId}
            runId={runId}
            index={index}
            annotation={annotation}
            onAnnotate={onAnnotate}
          />
          <CandidateNoteButton
            scanId={scanId}
            runId={runId}
            index={index}
            annotation={annotation}
            onAnnotate={onAnnotate}
          />
          <CandidateFixPromptButton
            scanId={scanId}
            runId={runId}
            item={item}
            note={annotation?.note}
            confirmed={isConfirmed}
          />
          {isConfirmed && onOpenSkillDraft && (
            <Tooltip title="把这条问题保存成可复用的审查技能">
              <Button
                size="small"
                icon={<ThunderboltOutlined />}
                aria-label={`保存为技能 #${String(index + 1).padStart(2, '0')}`}
                onClick={() => onOpenSkillDraft(index)}
              >
                保存为技能
              </Button>
            </Tooltip>
          )}
        </div>
      </div>

      <div className="ms-evidence-meta">
        <span className={hasVerifiedEvidence ? 'ms-evidence-meta-ok' : 'ms-evidence-meta-warn'}>
          <SafetyOutlined /> {hasVerifiedEvidence ? '已关联源码' : '引用待确认'}
        </span>
        <span className="ms-baseline-sep">·</span>
        <span>{verificationText(item)}</span>
        {annotation?.note && (
          <>
            <span className="ms-baseline-sep">·</span>
            <span className="ms-triad-note" title={annotation.note}>
              备注：{annotation.note}
            </span>
          </>
        )}
      </div>

      <BusinessEvidence item={item} scanId={scanId} runId={runId} onInspectTarget={inspectWithAnchors} />

      {/* ① 漏洞位置与引用 */}
      <div className="ms-cand-section">
        <span className="ms-field-key">漏洞位置</span>
        <div className="ms-candidate-refs">
          {refs.map((ref, i) => {
            const isActive = Boolean(
              activeTarget
              && activeTarget.path === ref.path
              && activeTarget.start === ref.start
              && activeTarget.end === ref.end,
            );
            return (
              <RefLink
                key={i}
                scanId={scanId}
                runId={runId}
                ref={ref}
                active={isActive}
                onInspectTarget={inspectWithAnchors}
              />
            );
          })}
        </div>
      </div>

      {/* ② 问题描述 */}
      {item.description && (
        <div className="ms-cand-section">
          <span className="ms-field-key">问题描述</span>
          <p className="ms-candidate-text">{item.description}</p>
        </div>
      )}

      {/* ③ 验证思路 */}
      {item.poc && (
        <div className="ms-cand-section">
          <span className="ms-field-key">验证思路</span>
          <div className="ms-code-block ms-cand-poc">
            <div className="ms-code-bar">
              <span>{verificationText(item)}</span>
              <CopyButton text={item.poc} label="复制" />
            </div>
            <pre className="ms-mono">{item.poc}</pre>
          </div>
        </div>
      )}

      {/* ④ 影响范围 */}
      {item.impact && (
        <div className="ms-cand-section">
          <span className="ms-field-key">影响范围</span>
          <p className="ms-candidate-text">{item.impact}</p>
        </div>
      )}

      {/* ⑤ 漏洞链路 Trace */}
      {item.trace && !item.trace_steps?.length && (
        <div className="ms-cand-section">
          <span className="ms-field-key">漏洞链路 Trace</span>
          <ol className="ms-trace">
            {traceNodes(item.trace).map((node, i) => (
              <li key={i} className="ms-trace-node ms-mono">
                <span className="ms-trace-step">{String(i + 1).padStart(2, '0')}</span>
                {node}
              </li>
            ))}
          </ol>
        </div>
      )}

      {review && review.status === 'disputed' && (
        <div className="ms-cand-section ms-review-dispute">
          <span className="ms-field-key">{reviewBadge.label}</span>
          {review.reason && <p className="ms-candidate-text">{review.reason}</p>}
          {review.verifier_refs && review.verifier_refs.length > 0 && (
            <div className="ms-candidate-refs">
              {review.verifier_refs.map((ref, i) => (
                <RefLink
                  key={`vr-${i}`}
                  scanId={scanId}
                  runId={runId}
                  ref={ref}
                  active={Boolean(
                    activeTarget
                    && activeTarget.path === ref.path
                    && activeTarget.start === ref.start
                    && activeTarget.end === ref.end,
                  )}
                  onInspectTarget={inspectWithAnchors}
                />
              ))}
            </div>
          )}
        </div>
      )}
      {review && review.status !== 'disputed' && (
        review.status === 'confirmed_both'
        || review.status === 'arbitrated_confirmed'
        || (review.verifier_refs && review.verifier_refs.length > 0)
        || (review.arbiter_refs && review.arbiter_refs.length > 0)
      ) && (
        <details className="ms-review-fold">
          <summary>{reviewBadge.label} · 查看依据与引用</summary>
          <div className="ms-review-fold-body">
            {review.reason && <p className="ms-candidate-text">{review.reason}</p>}
            {review.arbiter_reason && <p className="ms-candidate-text">仲裁结论：{review.arbiter_reason}</p>}
            {review.verifier_refs && review.verifier_refs.length > 0 && (
              <div className="ms-candidate-refs">
                {review.verifier_refs.map((ref, i) => (
                  <RefLink
                    key={`vr-${i}`}
                    scanId={scanId}
                    runId={runId}
                    ref={ref}
                    active={Boolean(
                      activeTarget
                      && activeTarget.path === ref.path
                      && activeTarget.start === ref.start
                      && activeTarget.end === ref.end,
                    )}
                    onInspectTarget={inspectWithAnchors}
                  />
                ))}
              </div>
            )}
            {review.arbiter_refs && review.arbiter_refs.length > 0 && (
              <div className="ms-candidate-refs">
                {review.arbiter_refs.map((ref, i) => (
                  <RefLink
                    key={`ar-${i}`}
                    scanId={scanId}
                    runId={runId}
                    ref={ref}
                    active={Boolean(
                      activeTarget
                      && activeTarget.path === ref.path
                      && activeTarget.start === ref.start
                      && activeTarget.end === ref.end,
                    )}
                    onInspectTarget={inspectWithAnchors}
                  />
                ))}
              </div>
            )}
          </div>
        </details>
      )}
    </li>
  );
}

export function BusinessEvidence({ item, scanId, runId, onInspectTarget }: {
  item: Pick<ReportCandidate, 'rule_ids' | 'trace_steps'>;
  scanId: string;
  runId: string;
  onInspectTarget: (target: CodeInspectionTarget) => void;
}) {
  return (
    <>
      {Boolean(item.rule_ids?.length) && (
        <div className="ms-cand-section">
          <span className="ms-field-key">相关业务规则</span>
          <span className="ms-mono">{item.rule_ids?.join('、')}</span>
        </div>
      )}
      {Boolean(item.trace_steps?.length) && (
        <div className="ms-cand-section">
          <span className="ms-field-key">源码步骤</span>
          <ol className="ms-business-steps">
            {item.trace_steps?.map((step, index) => (
              <li key={index}>
                <span>{step.description}</span>
                <RefLink scanId={scanId} runId={runId} ref={step} onInspectTarget={onInspectTarget} />
              </li>
            ))}
          </ol>
        </div>
      )}
    </>
  );
}
