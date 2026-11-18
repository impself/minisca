import { useState } from 'react';
import { App as AntApp, Button, Collapse, Drawer, Input, Popover, Select, Tooltip } from 'antd';
import {
  CheckCircleOutlined,
  ExclamationCircleOutlined,
  MinusCircleOutlined,
  QuestionCircleOutlined,
  RightOutlined,
} from '@ant-design/icons';
import { CopyButton } from './CopyButton';
import { EvidenceCode } from './EvidenceCode';
import { traceNodes } from '../format';
import { ApiError, annotateRunItem, getEvidence, type CandidateAnnotation, type CoverageFile, type EvidenceDetail, type ReportCandidate, type ReportRef, type RunReport } from '../api';

export interface EvidenceSelection {
  detail: EvidenceDetail;
  reference: ReportRef;
}

const roleLabels: Record<string, string> = {
  primary: '分析对象',
  auxiliary: '辅助取证',
  denied: '禁止读取',
};

// coverageLine 渲染单文件覆盖：未读给原因，已读给区间与行数。
function coverageLine(file: CoverageFile): string {
  const role = roleLabels[file.role] ?? file.role;
  if (file.unread_reason) return `${file.path}（${role}）：${file.unread_reason}`;
  const ranges = file.ranges.map(([start, end]) => `${start}-${end}`).join('、');
  const total = file.total_lines > 0
    ? `（${file.read_lines}/${file.total_lines} 行${file.partial ? '，部分读取' : ''}）`
    : '';
  return `${file.path}（${role}）：已读 ${ranges}${total}`;
}

// -- 覆盖分布迷你图（的图形概览）--

// 面积=文件总行数（未读且行数未知时给固定小面积）；半面积二分递归切分，
// 沿长边切，得到近似 squarified 的稳定布局。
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

// CoverageMap：面积=行数、蓝深浅=已读程度、红点=存在候选；悬浮显示
// 单文件覆盖明细（与下方文字清单同源，图形仅为概览，不承担精确读数）。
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

// RefLink 是候选位置的引用链接：有 evidence_id 时点击经证据接口回查
// 原文，否则展示为不可回查的纯文本。
function RefLink({ scanId, ref: item, onOpen }: { scanId: string; ref: ReportRef; onOpen: (selection: EvidenceSelection) => void }) {
  const { message } = AntApp.useApp();
  const [loading, setLoading] = useState(false);
  if (!item.evidence_id) {
    return (
      <code className="ms-ref-plain ms-mono">
        {item.path}:{item.start}-{item.end}
      </code>
    );
  }
  return (
    <Tooltip title="查看快照原文">
      <button
        type="button"
        className="ms-ref-link ms-mono"
        disabled={loading}
        onClick={async () => {
          setLoading(true);
          try {
            onOpen({ detail: await getEvidence(scanId, item.evidence_id!), reference: item });
          } catch (err) {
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
export const verdictMeta: Record<CandidateAnnotation['kind'], Record<CandidateAnnotation['verdict'], { label: string; color: string }>> = {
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

// AnnotateControls 是条目级人工判定操作组：Popover 内填可选理由后提交；
// 已标注显示状态徽章与理由，可重判。
export function AnnotateControls({ scanId, runId, kind, index, annotation, onDone }: {
  scanId: string;
  runId: string;
  kind: CandidateAnnotation['kind'];
  index: number;
  annotation: CandidateAnnotation | undefined;
  onDone: (annotation: CandidateAnnotation) => void;
}) {
  const { message } = AntApp.useApp();
  const [note, setNote] = useState('');
  const [busy, setBusy] = useState(false);
  const options = Object.entries(verdictMeta[kind]).filter(([, meta]) => meta.label !== '');
  const submit = async (verdict: CandidateAnnotation['verdict']) => {
    setBusy(true);
    try {
      const next = { kind, item_index: index, verdict, note };
      await annotateRunItem(scanId, runId, next);
      onDone(next);
      setNote('');
    } catch (err) {
      message.error(err instanceof ApiError ? `标注失败：${err.message}` : '标注失败，请重试');
    } finally {
      setBusy(false);
    }
  };
  return (
    <Popover
      trigger="click"
      title="人工判定"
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

// CandidateVerdictSelect 是候选行内人工判定下拉：确认／误报直接在列表行
// 内切换，不弹层；已判定后可改判，理由经标注页签或详情补充。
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
      placeholder="待人工核查"
      value={annotation?.verdict}
      disabled={busy}
      options={[
        { value: 'confirmed', label: '已确认' },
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

function CandidateCard({ scanId, runId, item, index, annotation, onAnnotate, onOpenRef }: {
  scanId: string;
  runId: string;
  item: ReportCandidate;
  index: number;
  annotation: CandidateAnnotation | undefined;
  onAnnotate: (index: number, annotation: CandidateAnnotation) => void;
  onOpenRef: (selection: EvidenceSelection) => void;
}) {
  const primary = item.refs?.[0];
  return (
    <li className="ms-candidate">
      <div className="ms-candidate-head">
        <ExclamationCircleOutlined />
        <strong>{item.title}</strong>
        <CandidateVerdictSelect
          scanId={scanId}
          runId={runId}
          index={index}
          annotation={annotation}
          onAnnotate={onAnnotate}
        />
      </div>
      {primary && (
        <div className="ms-candidate-refs">
          {item.refs!.map((ref, i) => (
            <RefLink key={i} scanId={scanId} ref={ref} onOpen={onOpenRef} />
          ))}
        </div>
      )}
      {item.description && <p className="ms-candidate-text">{item.description}</p>}
      {item.poc && (
        <p className="ms-candidate-text">
          <span className="ms-field-key">PoC／验证</span>
          {item.poc}
        </p>
      )}
      <p className="ms-candidate-text">
        <span className="ms-field-key">验证状态</span>
        {item.verification || '未运行验证'}
      </p>
      {item.impact && (
        <p className="ms-candidate-text">
          <span className="ms-field-key">影响范围</span>
          {item.impact}
        </p>
      )}
      {item.trace && (
        <ol className="ms-trace">
          {traceNodes(item.trace).map((node, i) => (
            <li key={i} className="ms-trace-node ms-mono">
              {node}
            </li>
          ))}
        </ol>
      )}
    </li>
  );
}

// EvidencePanel 是引用点击后的源码详情：展示快照原文与行号。
export function EvidencePanel({ selection, onClose }: { selection: EvidenceSelection | null; onClose: () => void }) {
  const detail = selection?.detail;
  const reference = selection?.reference;

  return (
    <Drawer
      open={selection !== null}
      onClose={onClose}
      placement="right"
      width={560}
      title={detail && reference ? (
        <span className="ms-mono">{detail.path} · 引用 {reference.start}-{reference.end} / {detail.total_lines} 行</span>
      ) : null}
      styles={{ body: { padding: 16 } }}
      destroyOnHidden
    >
      {detail && reference && (
        <div className="ms-evidence">
          <EvidenceCode detail={detail} reference={reference} />
          <p className="ms-chat-meta">
            已读取 {detail.start}-{detail.end} 行；摘要 <span className="ms-mono">{detail.sha256.slice(0, 16)}…</span>
            ；原文与取证登记一致，由证据接口回查。
          </p>
        </div>
      )}
    </Drawer>
  );
}

// ReportView 渲染一次运行的持久报告清单视图：候选、排除、未决、
// 覆盖。数据与顶栏（状态徽章、下载、视图切换）由 ReportSwitcher 提供；
// 人工标注本地维护，标注后即时更新（导出与刷新时从持久记录重读）。
export function ReportView({ report, scanId, runId, onOpenRef }: { report: RunReport; scanId: string; runId: string; onOpenRef: (selection: EvidenceSelection) => void }) {
  const rep = report.run.report!;
  const [annotations, setAnnotations] = useState<Record<string, CandidateAnnotation>>(
    () => Object.fromEntries(report.annotations.map((a) => [`${a.kind}:${a.item_index}`, a])),
  );
  const upsert = (kind: 'candidate' | 'excluded', index: number, next: CandidateAnnotation) => {
    setAnnotations((current) => ({ ...current, [`${kind}:${index}`]: next }));
  };
  const coverageLines = rep.coverage.files && rep.coverage.files.length > 0
    ? rep.coverage.files.map(coverageLine)
    : rep.coverage.files_read ?? [];
  const candidatePaths = new Set(rep.candidates.flatMap((item) => [
    item.location.path,
    ...(item.refs?.map((ref) => ref.path) ?? []),
  ]));
  return (
    <div className="ms-report">
      {rep.candidates.length > 0 ? (
        <ul className="ms-candidate-list">
          {rep.candidates.map((item, i) => (
            <CandidateCard
              key={i}
              scanId={scanId}
              runId={runId}
              item={item}
              index={i}
              annotation={annotations[`candidate:${i}`]}
              onAnnotate={(index, next) => upsert('candidate', index, next)}
              onOpenRef={onOpenRef}
            />
          ))}
        </ul>
      ) : (
        <p className="ms-chat-meta">本次运行没有产出候选。</p>
      )}

      {rep.excluded.length > 0 && (
        <Collapse
          size="small"
          items={[{
            key: 'excluded',
            label: `已排除（${rep.excluded.length}）`,
            children: (
              <ul className="ms-excluded-list">
                {rep.excluded.map((item, i) => (
                  <li key={i}>
                    <MinusCircleOutlined style={{ color: 'var(--ms-success-text)' }} />
                    <div className="ms-excluded-entry">
                      <strong>{item.title}</strong>
                      <AnnotateControls
                        scanId={scanId}
                        runId={runId}
                        kind="excluded"
                        index={i}
                        annotation={annotations[`excluded:${i}`]}
                        onDone={(next) => upsert('excluded', i, next)}
                      />
                      <div>{item.reason}</div>
                      {item.refs && item.refs.length > 0 && (
                        <div className="ms-candidate-refs">
                          {item.refs.map((ref, index) => (
                            <RefLink key={index} scanId={scanId} ref={ref} onOpen={onOpenRef} />
                          ))}
                        </div>
                      )}
                    </div>
                  </li>
                ))}
              </ul>
            ),
          }]}
        />
      )}

      {rep.open_items.length > 0 && (
        <ul className="ms-open-list">
          {rep.open_items.map((item, i) => (
            <li key={i}>
              <QuestionCircleOutlined style={{ color: 'var(--ms-warning-text)' }} />
              <span className="ms-field-key">{item.kind}</span>
              {item.detail}
            </li>
          ))}
        </ul>
      )}

      <div className="ms-coverage">
        <div className="ms-code-bar">
          <span>覆盖明细</span>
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
    </div>
  );
}
