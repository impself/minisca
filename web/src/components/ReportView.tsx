import { useEffect, useMemo, useRef, useState } from 'react';
import { Alert, App as AntApp, Button, Collapse, Dropdown, Empty, Input, Popover, Segmented, Select, Skeleton, Tooltip } from 'antd';
import type { MenuProps } from 'antd';
import {
  CheckCircleOutlined,
  CheckOutlined,
  CloseOutlined,
  CodeOutlined,
  CopyOutlined,
  DownloadOutlined,
  DownOutlined,
  EditOutlined,
  ExclamationCircleOutlined,
  FileSearchOutlined,
  MinusCircleOutlined,
  QuestionCircleOutlined,
  RightOutlined,
  SafetyOutlined,
  SearchOutlined,
  ThunderboltOutlined,
} from '@ant-design/icons';
import { CopyButton } from './CopyButton';
import { entrypointFollowUp } from './AttackSurfacePanel';
import { BusinessRuleList } from './BusinessRuleList';
import { EvidenceCode, SnapshotCodeViewer } from './EvidenceCode';
import { SkillDraftDialog } from './SkillDraftDialog';
import { triggerDownload } from '../download';
import { traceNodes } from '../format';
import { buildConfirmedJson, buildConfirmedMarkdown, buildFixPrompt, isConfirmed } from '../reportExport';
import { coverageRoleLabel } from '../status';
import {
  ApiError,
  annotateRunItem,
  browseSnapshotFile,
  getEvidence,
  type CandidateAnnotation,
  type CoverageFile,
  type EvidenceDetail,
  type ReportCandidate,
  type ReportRef,
  type RunReport,
} from '../api';

export interface CodeInspectionTarget {
  path: string;
  start?: number;
  end?: number;
  evidenceId?: string;
  evidenceDetail?: EvidenceDetail;
  reference?: ReportRef;
}

function coverageLine(file: CoverageFile): string {
  const role = coverageRoleLabel[file.role] ?? file.role;
  if (file.unread_reason) return `${file.path}（${role}）：${file.unread_reason}`;
  const ranges = file.ranges.map(([start, end]) => `${start}-${end}`).join('、');
  const total = file.total_lines > 0
    ? `（${file.read_lines}/${file.total_lines} 行${file.partial ? '，部分读取' : ''}）`
    : '';
  return `${file.path}（${role}）：已读 ${ranges}${total}`;
}

interface CoverageTile {
  file: CoverageFile;
  x: number;
  y: number;
  w: number;
  h: number;
}

const MAP_W = 640;
const MAP_H = 128;

function coverageTiles(files: CoverageFile[]): CoverageTile[] {
  const items = files
    .map((file) => ({ file, area: Math.max(file.total_lines || file.read_lines || 12, 12) }))
    .sort((a, b) => b.area - a.area);
  const tiles: CoverageTile[] = [];
  const place = (list: typeof items, x: number, y: number, w: number, h: number) => {
    if (list.length === 0 || w < 1 || h < 1) return;
    if (list.length === 1) {
      tiles.push({ file: list[0].file, x, y, w, h });
      return;
    }
    const total = list.reduce((sum, item) => sum + item.area, 0);
    let acc = 0;
    let split = 1;
    for (let i = 0; i < list.length - 1; i++) {
      acc += list[i].area;
      if (acc >= total / 2) {
        split = i + 1;
        break;
      }
    }
    const frac = list.slice(0, split).reduce((sum, item) => sum + item.area, 0) / total;
    if (w >= h) {
      const head = w * frac;
      place(list.slice(0, split), x, y, head, h);
      place(list.slice(split), x + head, y, w - head, h);
    } else {
      const head = h * frac;
      place(list.slice(0, split), x, y, w, head);
      place(list.slice(split), x, y + head, w, h - head);
    }
  };
  place(items, 0, 0, MAP_W, MAP_H);
  return tiles;
}

function tileClass(file: CoverageFile): string {
  if (file.role === 'denied') return 'ms-cov-denied';
  if (file.unread_reason) return 'ms-cov-unread';
  return file.partial ? 'ms-cov-partial' : 'ms-cov-full';
}

function CoverageMap({ files, candidatePaths }: { files: CoverageFile[]; candidatePaths: Set<string> }) {
  const tiles = coverageTiles(files);
  const readCount = files.filter((f) => !f.unread_reason).length;
  return (
    <svg
      className="ms-coverage-map"
      viewBox={`0 0 ${MAP_W} ${MAP_H}`}
      role="img"
      aria-label={`覆盖分布概览：共 ${files.length} 个文件，已读 ${readCount} 个`}
    >
      {tiles.map((tile) => (
        <g key={tile.file.path}>
          <rect
            className={tileClass(tile.file)}
            x={tile.x}
            y={tile.y}
            width={tile.w}
            height={tile.h}
          />
          {candidatePaths.has(tile.file.path) && tile.w >= 10 && tile.h >= 10 && (
            <circle
              className="ms-cov-candidate"
              cx={tile.x + tile.w - 5}
              cy={tile.y + 5}
              r={2.5}
            />
          )}
          <title>{`${tile.file.path} — ${coverageLine(tile.file)}${candidatePaths.has(tile.file.path) ? '；存在候选' : ''}`}</title>
        </g>
      ))}
    </svg>
  );
}

// RefLink 是候选与排除项位置的引用链接：有 evidence_id 时点击经证据接口
// 回查原文；无 evidence_id 时仍支持通过只读快照浏览查看对应文件位置。
function RefLink({
  scanId,
  runId,
  ref: item,
  active = false,
  onInspectTarget,
}: {
  scanId: string;
  runId: string;
  ref: ReportRef;
  active?: boolean;
  onInspectTarget: (target: CodeInspectionTarget) => void;
}) {
  const { message } = AntApp.useApp();
  const [loading, setLoading] = useState(false);

  if (!item.evidence_id) {
    return (
      <Tooltip title="无证据编号，点击在快照浏览器查看该文件位置">
        <button
          type="button"
          className={`ms-ref-link ms-ref-link--unverified ms-mono${active ? ' ms-ref-link--active' : ''}`}
          onClick={() => onInspectTarget({ path: item.path, start: item.start, end: item.end, reference: item })}
        >
          {item.path}:{item.start}-{item.end} <RightOutlined />
        </button>
      </Tooltip>
    );
  }

  return (
    <Tooltip title="点击在画布内检视取证原文与完整文件">
      <button
        type="button"
        className={`ms-ref-link ms-mono${active ? ' ms-ref-link--active' : ''}`}
        disabled={loading}
        onClick={async () => {
          setLoading(true);
          try {
            const detail = await getEvidence(scanId, runId, item.evidence_id!);
            onInspectTarget({
              path: detail.path,
              start: item.start,
              end: item.end,
              evidenceId: item.evidence_id,
              evidenceDetail: detail,
              reference: item,
            });
          } catch (err) {
            // 历史报告可能没有本次运行的取证关联（取证关联机制之前完成，
            // 且检查点无读取记录可证明）：降级为打开只读快照对应位置。
            if (err instanceof ApiError && err.status === 404) {
              message.warning('无法确认本次运行的取证记录，已打开只读快照对应位置');
              onInspectTarget({ path: item.path, start: item.start, end: item.end, reference: item });
              return;
            }
            message.error(err instanceof ApiError ? `证据回查失败：${err.message}` : '证据回查失败，请重试');
          } finally {
            setLoading(false);
          }
        }}
      >
        {item.path}:{item.start}-{item.end} <RightOutlined />
      </button>
    </Tooltip>
  );
}

// verdictMeta 人工判定的显示文案与语义色（候选与排除项各自的取值集）。
const verdictMeta: Record<CandidateAnnotation['kind'], Record<CandidateAnnotation['verdict'], { label: string; color: string }>> = {
  candidate: {
    confirmed: { label: '已确认', color: 'var(--ms-error-text)' },
    false_positive: { label: '误报', color: 'var(--ant-color-text-tertiary)' },
    correct: { label: '', color: '' },
    incorrect: { label: '', color: '' },
  },
  excluded: {
    confirmed: { label: '', color: '' },
    false_positive: { label: '', color: '' },
    correct: { label: '排除正确', color: 'var(--ms-success-text)' },
    incorrect: { label: '排除有误', color: 'var(--ms-warning-text)' },
  },
};

// AnnotateControls 是条目级人工判定操作组：Popover 内填可选理由后提交。
export function AnnotateControls({ scanId, runId, kind, index, annotation, onDone }: {
  scanId: string;
  runId: string;
  kind: CandidateAnnotation['kind'];
  index: number;
  annotation: CandidateAnnotation | undefined;
  onDone: (annotation: CandidateAnnotation) => void;
}) {
  const { message } = AntApp.useApp();
  const [note, setNote] = useState(annotation?.note ?? '');
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const options = Object.entries(verdictMeta[kind]).filter(([, meta]) => meta.label !== '');

  useEffect(() => {
    if (open) setNote(annotation?.note ?? '');
  }, [open, annotation?.note]);

  const submit = async (verdict: CandidateAnnotation['verdict']) => {
    setBusy(true);
    try {
      const next = { kind, item_index: index, verdict, note };
      await annotateRunItem(scanId, runId, next);
      onDone(next);
      setOpen(false);
    } catch (err) {
      message.error(err instanceof ApiError ? `标注失败：${err.message}` : '标注失败，请重试');
    } finally {
      setBusy(false);
    }
  };
  return (
    <Popover
      trigger="click"
      open={open}
      onOpenChange={setOpen}
      title="人工判定与理由"
      content={
        <div className="ms-anno-pop">
          <Input.TextArea
            value={note}
            onChange={(event) => setNote(event.target.value)}
            placeholder="理由（可选，500 字内）"
            rows={2}
            maxLength={500}
            aria-label="标注理由"
          />
          <div className="ms-anno-pop-actions">
            {options.map(([value, meta]) => (
              <Button key={value} size="small" disabled={busy} onClick={() => void submit(value as CandidateAnnotation['verdict'])}>
                {meta.label}
              </Button>
            ))}
          </div>
        </div>
      }
    >
      {annotation ? (
        <span className="ms-anno-badge" style={{ color: verdictMeta[kind][annotation.verdict].color }} role="button" tabIndex={0}>
          <CheckCircleOutlined />
          {verdictMeta[kind][annotation.verdict].label}
          {annotation.note ? <span className="ms-anno-note">：{annotation.note}</span> : null}
        </span>
      ) : (
        <span className="ms-anno-badge ms-anno-badge--pending" role="button" tabIndex={0}>
          待人工核查
        </span>
      )}
    </Popover>
  );
}

function CandidateVerdictSelect({ scanId, runId, index, annotation, onAnnotate }: {
  scanId: string;
  runId: string;
  index: number;
  annotation: CandidateAnnotation | undefined;
  onAnnotate: (index: number, annotation: CandidateAnnotation) => void;
}) {
  const { message } = AntApp.useApp();
  const [busy, setBusy] = useState(false);
  return (
    <Select
      size="small"
      className="ms-anno-select"
      aria-label="人工判定"
      placeholder="待审核"
      value={annotation?.verdict}
      disabled={busy}
      options={[
        { value: 'confirmed', label: '确认漏洞' },
        { value: 'false_positive', label: '误报' },
      ]}
      onChange={(verdict) => {
        setBusy(true);
        const next: CandidateAnnotation = { kind: 'candidate', item_index: index, verdict, note: annotation?.note ?? '' };
        annotateRunItem(scanId, runId, next)
          .then(() => onAnnotate(index, next))
          .catch((err: Error) => message.error(err instanceof ApiError ? `标注失败：${err.message}` : '标注失败，请重试'))
          .finally(() => setBusy(false));
      }}
    />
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
      title="补充人工判定理由"
      content={
        <div className="ms-anno-pop">
          <Input.TextArea
            value={note}
            onChange={(event) => setNote(event.target.value)}
            placeholder="记录核查依据或误报原因（500 字内）"
            rows={3}
            maxLength={500}
            aria-label="判定理由"
          />
          <div className="ms-anno-pop-actions">
            <Button size="small" disabled={busy} onClick={() => void save('false_positive')}>误报</Button>
            <Button size="small" type="primary" disabled={busy} onClick={() => void save(annotation?.verdict === 'false_positive' ? 'confirmed' : (annotation?.verdict ?? 'confirmed'))}>
              保存并确认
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
      <Tooltip title="先人工判定为「确认漏洞」后，才能生成修复 Prompt">
        <Button
          type="text"
          size="small"
          icon={<CopyOutlined />}
          disabled
          className="ms-anno-note-btn"
          aria-label="复制修复 Prompt（待人工确认）"
        >
          修复 Prompt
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
      message.success('已复制修复 Prompt，可直接交给编码助手');
      setTimeout(() => setCopied(false), 1800);
    } catch {
      message.error('复制修复 Prompt 失败，请检查浏览器剪贴板权限');
    } finally {
      setBusy(false);
    }
  };

  return (
    <Tooltip title="生成带源码片段的修复 Prompt 并复制">
      <Button
        type="text"
        size="small"
        icon={copied ? <CheckOutlined /> : <CopyOutlined />}
        loading={busy}
        className="ms-anno-note-btn"
        aria-label="复制修复 Prompt"
        onClick={() => void copy()}
      >
        {copied ? '已复制' : '修复 Prompt'}
      </Button>
    </Tooltip>
  );
}

function CandidateCard({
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
  const refs = item.refs?.length
    ? item.refs
    : [{ path: item.location.path, start: item.location.start, end: item.location.end }];
  const hasVerifiedEvidence = Boolean(item.refs?.some((r) => Boolean(r.evidence_id)));
  const isFP = annotation?.verdict === 'false_positive';
  const isConfirmed = annotation?.verdict === 'confirmed';
  const review = item.verification_review;
  const reviewBadge = review?.status === 'confirmed_both'
    ? { label: '双方独立确认', cls: 'ms-chip--ok' }
    : review?.verifier_verdict === 'insufficient'
      ? { label: '复核证据不足', cls: 'ms-chip--warn' }
      : review?.status === 'disputed'
        ? { label: '复核有分歧', cls: 'ms-chip--warn' }
        : { label: '未经独立复核', cls: 'ms-chip--muted' };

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
          <CandidateVerdictSelect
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
            <Tooltip title="基于固定模板生成通用 SKILL.md 草稿（零模型调用，不复制报告原文）">
              <Button
                size="small"
                icon={<ThunderboltOutlined />}
                aria-label={`沉淀为技能 #${String(index + 1).padStart(2, '0')}`}
                onClick={() => onOpenSkillDraft(index)}
              >
                沉淀为技能
              </Button>
            </Tooltip>
          )}
        </div>
      </div>

      <div className="ms-evidence-meta">
        <span className={hasVerifiedEvidence ? 'ms-evidence-meta-ok' : 'ms-evidence-meta-warn'}>
          <SafetyOutlined /> {hasVerifiedEvidence ? '已关联源码证据' : '引用待核对'}
        </span>
        <span className="ms-baseline-sep">·</span>
        <span>{item.verification || '未运行验证'}</span>
        {annotation?.note && (
          <>
            <span className="ms-baseline-sep">·</span>
            <span className="ms-triad-note" title={annotation.note}>
              备注：{annotation.note}
            </span>
          </>
        )}
      </div>

      <BusinessEvidence item={item} scanId={scanId} runId={runId} onInspectTarget={onInspectTarget} />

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
                onInspectTarget={onInspectTarget}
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
              <span>{item.verification || '未运行验证'}</span>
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

      {/* ⑤ 调用链路 */}
      {item.trace && !item.trace_steps?.length && (
        <div className="ms-cand-section">
          <span className="ms-field-key">调用链路</span>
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
                  onInspectTarget={onInspectTarget}
                />
              ))}
            </div>
          )}
        </div>
      )}
      {review && review.status !== 'disputed' && (review.status === 'confirmed_both' || (review.verifier_refs && review.verifier_refs.length > 0)) && (
        <details className="ms-review-fold">
          <summary>{reviewBadge.label} · 查看复核依据与引用</summary>
          <div className="ms-review-fold-body">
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
                    onInspectTarget={onInspectTarget}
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

function BusinessEvidence({ item, scanId, runId, onInspectTarget }: {
  item: Pick<ReportCandidate, 'rule_ids' | 'trace_steps'>;
  scanId: string;
  runId: string;
  onInspectTarget: (target: CodeInspectionTarget) => void;
}) {
  return (
    <>
      {Boolean(item.rule_ids?.length) && (
        <div className="ms-cand-section">
          <span className="ms-field-key">适用业务规则</span>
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

// InlineCodeInspector 是右栏内嵌的源码与证据对照检视器：
// 支持在「取证片段（带 SHA256）」与「完整快照文件（高亮引用行与已读区间）」间无缝切换。
export function InlineCodeInspector({
  scanId,
  target,
  coverageFiles,
  onClose,
}: {
  scanId: string;
  target: CodeInspectionTarget;
  coverageFiles?: CoverageFile[];
  onClose: () => void;
}) {
  const hasEvidence = Boolean(target.evidenceDetail);
  const [viewMode, setViewMode] = useState<'evidence' | 'full'>(hasEvidence ? 'evidence' : 'full');
  const [fullLines, setFullLines] = useState<string[] | null>(null);
  const [loadingFull, setLoadingFull] = useState(false);
  const [fullError, setFullError] = useState<string | null>(null);

  useEffect(() => {
    setViewMode(target.evidenceDetail ? 'evidence' : 'full');
    setFullLines(null);
    setFullError(null);
  }, [target.path, target.evidenceDetail?.evidence_id, target.start, target.end]);

  useEffect(() => {
    if (viewMode !== 'full' || fullLines !== null) return;
    let cancelled = false;
    setLoadingFull(true);
    setFullError(null);
    browseSnapshotFile(scanId, target.path)
      .then((lines) => {
        if (!cancelled) setFullLines(lines);
      })
      .catch((err: Error) => {
        if (!cancelled) setFullError(err instanceof ApiError ? err.message : '快照文件读取失败');
      })
      .finally(() => {
        if (!cancelled) setLoadingFull(false);
      });
    return () => {
      cancelled = true;
    };
  }, [scanId, target.path, viewMode, fullLines]);

  const covFile = coverageFiles?.find((f) => f.path === target.path);
  const rangeLabel = target.start !== undefined && target.end !== undefined
    ? `${target.path}:${target.start}-${target.end}`
    : target.path;

  const copyPayload = viewMode === 'evidence' && target.evidenceDetail
    ? target.evidenceDetail.lines.join('\n')
    : (fullLines?.join('\n') ?? '');

  return (
    <section className="ms-inline-inspector" aria-label="源码与证据对照检视">
      <div className="ms-inspector-bar">
        <div className="ms-inspector-title">
          <CodeOutlined />
          <Tooltip title={`${rangeLabel}${target.evidenceDetail ? ` · 内容校验 ${target.evidenceDetail.sha256.slice(0, 12)}` : ''}`}>
            <span className="ms-mono ms-inspector-path">{rangeLabel}</span>
          </Tooltip>
          {covFile && covFile.ranges.length > 0 && (
            <span className="ms-inspector-read-hint ms-mono">
              已读 {covFile.ranges.map(([s, e]) => `${s}-${e}`).join('、')}
            </span>
          )}
        </div>
        <div className="ms-inspector-actions">
          {hasEvidence && (
            <Segmented
              size="small"
              value={viewMode}
              onChange={(val) => setViewMode(val as 'evidence' | 'full')}
              options={[
                { label: '证据片段', value: 'evidence' },
                { label: '完整文件', value: 'full' },
              ]}
            />
          )}
          <CopyButton text={rangeLabel} label="复制引用" />
          {copyPayload && <CopyButton text={copyPayload} label="复制源码" />}
          <Tooltip title="关闭源码检视">
            <Button type="text" size="small" icon={<CloseOutlined />} onClick={onClose} aria-label="关闭源码检视" />
          </Tooltip>
        </div>
      </div>

      <div className="ms-inspector-body">
        {viewMode === 'evidence' && target.evidenceDetail && target.reference ? (
          <EvidenceCode detail={target.evidenceDetail} reference={target.reference} />
        ) : loadingFull ? (
          <Skeleton active title={false} paragraph={{ rows: 8 }} />
        ) : fullError ? (
          <Alert
            type="error"
            showIcon
            message="无法读取完整文件"
            description={fullError}
            action={(
              <Button size="small" onClick={() => setFullLines(null)}>重试</Button>
            )}
          />
        ) : fullLines ? (
          <SnapshotCodeViewer
            lines={fullLines}
            highlightRange={target.start !== undefined && target.end !== undefined
              ? { start: target.start, end: target.end }
              : undefined}
            readRanges={covFile?.ranges}
          />
        ) : null}
      </div>
    </section>
  );
}

type TriageFilter = 'all' | 'candidates' | 'pending' | 'confirmed' | 'false_positive' | 'excluded' | 'open';

const openItemKindLabels: Record<string, string> = {
  open: '待确认',
  reference_out_of_read: '引用待核对',
  missing_evidence: '缺少依据',
  investigation_stopped: '分析中止',
  entrypoint_gap: '入口待核对',
};

type TriageAnnotationMap = Record<string, CandidateAnnotation>;

export function ReportView({
  report,
  scanId,
  runId,
  annotations,
  onAnnotationChange,
  onInspectTarget,
  activeTarget,
  onPrefillFollowUp,
  onSkillSaved,
}: {
  report: RunReport;
  scanId: string;
  runId: string;
  /**
   * 人工判定由上层（ReportSwitcher）统一持有：问题清单与人工审核汇总两个
   * 页签读写同一份数据，避免一处改判后另一处仍按旧判定导出或生成修复提示。
   */
  annotations: TriageAnnotationMap;
  onAnnotationChange: (kind: CandidateAnnotation['kind'], index: number, next: CandidateAnnotation) => void;
  onInspectTarget: (target: CodeInspectionTarget | null) => void;
  activeTarget?: CodeInspectionTarget | null;
  onPrefillFollowUp?: (text: string) => void;
  onSkillSaved?: () => void;
}) {
  const rep = report.run.report!;
  const [draftIndex, setDraftIndex] = useState<number | null>(null);
  const entrypointsById = new Map(rep.attack_surface?.entrypoints.map((entry) => [entry.id, entry]));
  const businessRules = report.run.business_context?.rules;
  const { message } = AntApp.useApp();
  const [filter, setFilter] = useState<TriageFilter>('all');
  const [selectedRule, setSelectedRule] = useState<string | null>(null);
  const [query, setQuery] = useState('');
  const [focusedCandIdx, setFocusedCandIdx] = useState<number>(0);
  const [exportBusy, setExportBusy] = useState(false);
  const cardRefs = useRef<Map<number, HTMLLIElement>>(new Map());

  const q = query.trim().toLowerCase();

  const indexedCandidates = useMemo(() => (
    rep.candidates.map((item, index) => ({
      item,
      index,
      annotation: annotations[`candidate:${index}`],
    }))
  ), [rep.candidates, annotations]);

  const ruleCandidates = useMemo(() => selectedRule === null ? indexedCandidates
    : indexedCandidates.filter(({ item }) => item.rule_ids?.includes(selectedRule)), [indexedCandidates, selectedRule]);
  const ruleExcluded = useMemo(() => rep.excluded.map((item, index) => ({ item, index }))
    .filter(({ item }) => selectedRule === null || item.rule_ids?.includes(selectedRule)), [rep.excluded, selectedRule]);
  const ruleOpenItems = useMemo(() => selectedRule === null ? rep.open_items
    : rep.open_items.filter((item) => item.rule_ids?.includes(selectedRule)), [rep.open_items, selectedRule]);

  const counts = useMemo(() => {
    let pending = 0;
    let confirmed = 0;
    let fp = 0;
    for (const c of ruleCandidates) {
      const v = c.annotation?.verdict;
      if (v === 'confirmed') confirmed++;
      else if (v === 'false_positive') fp++;
      else pending++;
    }
    return { pending, confirmed, fp };
  }, [ruleCandidates]);

  const visibleCandidates = useMemo(() => {
    if (filter === 'excluded' || filter === 'open') return [];
    return ruleCandidates.filter(({ item, annotation }) => {
      if (filter === 'pending' && annotation?.verdict) return false;
      if (filter === 'confirmed' && annotation?.verdict !== 'confirmed') return false;
      if (filter === 'false_positive' && annotation?.verdict !== 'false_positive') return false;
      if (!q) return true;
      return (
        item.title.toLowerCase().includes(q)
        || item.location.path.toLowerCase().includes(q)
        || (item.description?.toLowerCase().includes(q) ?? false)
        || (item.impact?.toLowerCase().includes(q) ?? false)
      );
    });
  }, [ruleCandidates, filter, q]);

  const visibleExcluded = useMemo(() => {
    if (filter !== 'all' && filter !== 'excluded') return [];
    return ruleExcluded.filter(({ item }) => (
      !q
      || item.title.toLowerCase().includes(q)
      || item.reason.toLowerCase().includes(q)
      || (item.refs?.some((r) => r.path.toLowerCase().includes(q)) ?? false)
    ));
  }, [ruleExcluded, filter, q]);

  const visibleOpenItems = useMemo(() => {
    if (filter !== 'all' && filter !== 'open') return [];
    return ruleOpenItems.filter((item) => (
      !q
      || item.kind.toLowerCase().includes(q)
      || item.detail.toLowerCase().includes(q)
    ));
  }, [ruleOpenItems, filter, q]);

  // 键盘 J / K 切换当前可见候选条目
  useEffect(() => {
    if (visibleCandidates.length === 0) return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.ctrlKey || event.metaKey || event.altKey) return;
      const target = event.target as HTMLElement | null;
      if (
        target
        && (target.tagName === 'INPUT' || target.tagName === 'TEXTAREA' || target.tagName === 'SELECT' || target.isContentEditable)
      ) {
        return;
      }
      if (event.key !== 'j' && event.key !== 'k') return;
      const curPos = visibleCandidates.findIndex((c) => c.index === focusedCandIdx);
      const nextPos = event.key === 'j'
        ? Math.min(visibleCandidates.length - 1, curPos < 0 ? 0 : curPos + 1)
        : Math.max(0, curPos < 0 ? 0 : curPos - 1);
      const targetIdx = visibleCandidates[nextPos]?.index;
      if (targetIdx !== undefined) {
        event.preventDefault();
        setFocusedCandIdx(targetIdx);
        cardRefs.current.get(targetIdx)?.scrollIntoView({ block: 'nearest' });
      }
    };
    document.addEventListener('keydown', onKeyDown);
    return () => document.removeEventListener('keydown', onKeyDown);
  }, [visibleCandidates, focusedCandIdx]);

  const coverageLines = rep.coverage.files && rep.coverage.files.length > 0
    ? rep.coverage.files.map(coverageLine)
    : rep.coverage.files_read ?? [];
  const candidatePaths = new Set(rep.candidates.flatMap((item) => [
    item.location.path,
    ...(item.refs?.map((ref) => ref.path) ?? []),
  ]));

  const covTotalCount = rep.coverage.files?.length ?? rep.coverage.files_read?.length ?? 0;
  const covReadCount = rep.coverage.files
    ? rep.coverage.files.filter((f) => !f.unread_reason).length
    : covTotalCount;

  const confirmedEntries = useMemo(() => indexedCandidates.filter(isConfirmed), [indexedCandidates]);

  const copyConfirmedPrompt = async () => {
    if (confirmedEntries.length === 0 || exportBusy) return;
    setExportBusy(true);
    try {
      const promptText = await buildFixPrompt(
        scanId,
        runId,
        confirmedEntries.map((c) => ({ item: c.item, note: c.annotation.note })),
      );
      await navigator.clipboard.writeText(promptText);
      message.success(`已复制 ${confirmedEntries.length} 条已确认漏洞的修复 Prompt`);
    } catch {
      message.error('复制修复 Prompt 失败，请检查浏览器剪贴板权限');
    } finally {
      setExportBusy(false);
    }
  };

  const confirmedExportMenu: MenuProps['items'] = [
    {
      key: 'prompt',
      icon: <CopyOutlined />,
      label: '复制已确认修复 Prompt',
      onClick: () => void copyConfirmedPrompt(),
    },
    {
      key: 'md',
      icon: <DownloadOutlined />,
      label: '导出已确认 Markdown',
      onClick: () => {
        triggerDownload(
          `minisca-confirmed-${runId.slice(0, 8)}.md`,
          buildConfirmedMarkdown(runId, confirmedEntries),
          'text/markdown;charset=utf-8',
        );
      },
    },
    {
      key: 'json',
      icon: <DownloadOutlined />,
      label: '导出已确认 JSON',
      onClick: () => {
        triggerDownload(
          `minisca-confirmed-${runId.slice(0, 8)}.json`,
          buildConfirmedJson(scanId, runId, confirmedEntries),
          'application/json;charset=utf-8',
        );
      },
    },
  ];

  const filterBar = (
    <div className="ms-triage-bar">
      <div className="ms-triage-filters">
        <Segmented
          size="small"
          value={filter}
          onChange={(val) => setFilter(val as TriageFilter)}
          options={[
            { label: '全部', value: 'all' },
            { label: `问题 ${ruleCandidates.length}`, value: 'candidates' },
            { label: `待审核 ${counts.pending}`, value: 'pending' },
            { label: `已确认 ${counts.confirmed}`, value: 'confirmed' },
            { label: `误报 ${counts.fp}`, value: 'false_positive' },
            { label: `已排除 ${ruleExcluded.length}`, value: 'excluded' },
            { label: `待补充 ${ruleOpenItems.length}`, value: 'open' },
          ]}
        />
      </div>
      <div className="ms-triage-search-row">
        <Input
          allowClear
          size="small"
          prefix={<SearchOutlined />}
          placeholder="搜索问题标题、文件路径或描述…"
          aria-label="筛选问题条目"
          value={query}
          onChange={(e) => setQuery(e.target.value)}
          className="ms-triage-search"
        />
        {visibleCandidates.length > 1 && (
          <span className="ms-triage-kbd-hint" aria-hidden="true">
            <kbd>J</kbd>/<kbd>K</kbd> 切换条目
          </span>
        )}
        <Dropdown
          trigger={['click']}
          disabled={confirmedEntries.length === 0 || exportBusy}
          menu={{ items: confirmedExportMenu }}
        >
          <Tooltip
            title={confirmedEntries.length === 0
              ? '先将至少一条问题标为「确认漏洞」，即可导出清单或复制修复 Prompt'
              : '批量导出已确认漏洞或生成带源码片段的修复 Prompt'}
          >
            <Button
              size="small"
              icon={<DownloadOutlined />}
              loading={exportBusy}
              disabled={confirmedEntries.length === 0}
              className="ms-triage-export-btn"
            >
              已确认导出 ({confirmedEntries.length}) <DownOutlined />
            </Button>
          </Tooltip>
        </Dropdown>
      </div>
    </div>
  );

  const excludedContent = (
    <ul className="ms-excluded-list">
      {visibleExcluded.map(({ item, index }) => (
        <li key={index}>
          <MinusCircleOutlined style={{ color: 'var(--ms-success-text)' }} />
          <div className="ms-excluded-entry">
            <div className="ms-excluded-head">
              <strong>{item.title}</strong>
              <AnnotateControls
                scanId={scanId}
                runId={runId}
                kind="excluded"
                index={index}
                annotation={annotations[`excluded:${index}`]}
                onDone={(next) => onAnnotationChange('excluded', index, next)}
              />
            </div>
            <BusinessEvidence item={item} scanId={scanId} runId={runId} onInspectTarget={onInspectTarget} />
            <div className="ms-excluded-reason">{item.reason}</div>
            {item.refs && item.refs.length > 0 && (
              <div className="ms-candidate-refs">
                {item.refs.map((ref, idx) => (
                  <RefLink
                    key={idx}
                    scanId={scanId}
                    runId={runId}
                    ref={ref}
                    onInspectTarget={onInspectTarget}
                  />
                ))}
              </div>
            )}
          </div>
        </li>
      ))}
    </ul>
  );

  return (
    <div className="ms-report">
      {businessRules && (
        <BusinessRuleList
          rules={businessRules}
          review={{
            report: rep,
            selected: selectedRule,
            onSelect: (ruleId) => {
              setSelectedRule(ruleId);
              setFilter('all');
              setQuery('');
              setFocusedCandIdx(-1);
              onInspectTarget(null);
            },
          }}
        />
      )}
      {filterBar}

      {(filter === 'all' || filter === 'candidates' || filter === 'pending' || filter === 'confirmed' || filter === 'false_positive') && (
        visibleCandidates.length > 0 ? (
          <ul className="ms-candidate-list">
            {visibleCandidates.map(({ item, index, annotation }) => (
              <CandidateCard
                key={index}
                scanId={scanId}
                runId={runId}
                item={item}
                index={index}
                focused={focusedCandIdx === index}
                annotation={annotation}
                activeTarget={activeTarget}
                onFocus={() => setFocusedCandIdx(index)}
                onAnnotate={(idx, next) => onAnnotationChange('candidate', idx, next)}
                onInspectTarget={onInspectTarget}
                onOpenSkillDraft={setDraftIndex}
                cardRef={(el) => {
                  if (el) cardRefs.current.set(index, el);
                  else cardRefs.current.delete(index);
                }}
              />
            ))}
          </ul>
        ) : selectedRule !== null && filter === 'all' && (visibleExcluded.length > 0 || visibleOpenItems.length > 0) ? null : (
          <div className="ms-triage-empty">
            <Empty
              image={Empty.PRESENTED_IMAGE_SIMPLE}
              description={selectedRule && filter === 'all' && !q
                ? '本次报告暂无与该条款关联的审查条目'
                : ruleCandidates.length === 0 && selectedRule === null
                  ? '本次已审查范围内未形成漏洞候选'
                  : '当前筛选条件下没有匹配的候选条目'}
            />
          </div>
        )
      )}

      {visibleExcluded.length > 0 && (
        filter === 'excluded' || selectedRule !== null ? (
          <div className="ms-excluded-panel">
            {excludedContent}
          </div>
        ) : (
          <Collapse
            size="small"
            items={[{
              key: 'excluded',
              label: `已排除项（${visibleExcluded.length}）`,
              children: excludedContent,
            }]}
          />
        )
      )}

      {visibleOpenItems.length > 0 && (
        <section className="ms-open-section" aria-label="待补充核查">
          <div className="ms-open-head">
            <QuestionCircleOutlined style={{ color: 'var(--ms-warning-text)' }} />
            <span>待补充核查（{visibleOpenItems.length}）</span>
          </div>
          <ul className="ms-open-list">
            {visibleOpenItems.map((item, i) => {
              const kindLabel = openItemKindLabels[item.kind] ?? item.kind;
              const entry = item.entrypoint_id ? entrypointsById.get(item.entrypoint_id) : undefined;
              return (
                <li key={i} className="ms-open-card">
                  <div className="ms-open-card-main">
                    <span className="ms-field-key">
                      {kindLabel}{item.entrypoint_id ? ` · ${item.entrypoint_id}` : ''}
                      {item.rule_ids?.length ? ` · ${item.rule_ids.join('、')}` : ''}
                    </span>
                    <span>{item.detail}</span>
                  </div>
                  {(entry || onPrefillFollowUp) && (
                    <div className="ms-entrypoint-actions">
                      {entry && (
                        <Button
                          size="small"
                          type="link"
                          icon={<CodeOutlined />}
                          onClick={() => onInspectTarget({ path: entry.path, start: entry.start, end: entry.end })}
                        >
                          查看源码
                        </Button>
                      )}
                      {onPrefillFollowUp && (
                        <Button
                          size="small"
                          type="link"
                          icon={<FileSearchOutlined />}
                          onClick={() => onPrefillFollowUp(entry ? entrypointFollowUp(entry)
                            : `针对待补充项「${item.detail}」继续核对相关源码并给出明确结论。`)}
                        >
                          补充分析
                        </Button>
                      )}
                    </div>
                  )}
                </li>
              );
            })}
          </ul>
        </section>
      )}

      {filter === 'all' && (
        <Collapse
          size="small"
          items={[{
            key: 'coverage',
            label: `文件阅读覆盖（已读 ${covReadCount}/${covTotalCount}）`,
            children: (
              <div className="ms-coverage">
                <div className="ms-code-bar">
                  <span>覆盖分布概览</span>
                  <CopyButton
                    text={coverageLines.join('\n')}
                    label="复制覆盖明细"
                  />
                </div>
                {rep.coverage.files && rep.coverage.files.length > 0 && (
                  <div className="ms-coverage-map-wrap">
                    <CoverageMap files={rep.coverage.files} candidatePaths={candidatePaths} />
                    <div className="ms-coverage-legend" aria-hidden="true">
                      <span><i className="ms-cov-full" />已读</span>
                      <span><i className="ms-cov-partial" />部分读取</span>
                      <span><i className="ms-cov-unread" />未读取</span>
                      <span><i className="ms-cov-candidate-dot" />存在候选</span>
                    </div>
                  </div>
                )}
                <pre className="ms-mono ms-coverage-body">
                  {coverageLines.join('\n') || '（无覆盖记录）'}
                  {rep.coverage.note ? `\n${rep.coverage.note}` : ''}
                </pre>
              </div>
            ),
          }]}
        />
      )}
      <SkillDraftDialog
        open={draftIndex !== null}
        scanId={scanId}
        runId={runId}
        findingIndex={draftIndex}
        onClose={() => setDraftIndex(null)}
        onSaved={() => onSkillSaved?.()}
      />
    </div>
  );
}
