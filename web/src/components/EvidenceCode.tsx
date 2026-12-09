import { useEffect, useMemo, useRef, useState } from 'react';
import { Button, Tooltip } from 'antd';
import { DownOutlined, UpOutlined } from '@ant-design/icons';
import type { EvidenceDetail, ReportRef } from '../api';
import type { CodeAnchor, CodeAnchorKind } from './report/types';
import { findMatchingAnchorIndex, resolveFocusRange } from './report/codeAnchors';

// EvidenceCode 渲染证据原文：行号按读取起始连续编号，引用区间高亮并把
// 区间首行滚动到可视中部。供证据检视面板与图谱详情面板共用。
export function EvidenceCode({ detail, reference }: { detail: EvidenceDetail; reference: ReportRef }) {
  const firstLine = useRef<HTMLSpanElement>(null);
  useEffect(() => {
    firstLine.current?.scrollIntoView({ block: 'center', inline: 'nearest' });
  }, [detail.evidence_id, reference.start, reference.end]);

  return (
    <pre className="ms-mono ms-evidence-code" aria-label="已读取的源码">
      {detail.lines.map((line, index) => {
        const lineNumber = detail.start + index;
        const selected = lineNumber >= reference.start && lineNumber <= reference.end;
        return (
          <span
            key={lineNumber}
            ref={selected && lineNumber === reference.start ? firstLine : undefined}
            className={`ms-evidence-line${selected ? ' ms-evidence-line--selected' : ''}`}
          >{line}</span>
        );
      })}
    </pre>
  );
}

interface SnapshotCodeViewerProps {
  lines: string[];
  highlightRange?: { start: number; end: number };
  anchors?: CodeAnchor[];
  readRanges?: [number, number][];
  ariaLabel?: string;
}

const anchorPriority: Record<CodeAnchorKind, number> = {
  primary: 4,
  arbiter: 3,
  verifier: 2,
  trace: 1,
};

function inRanges(lineNumber: number, ranges?: [number, number][]): boolean {
  if (!ranges || ranges.length === 0) return false;
  return ranges.some(([start, end]) => lineNumber >= start && lineNumber <= end);
}

function formatAnchorRange(anchor: CodeAnchor): string {
  return anchor.start === anchor.end ? `L${anchor.start}` : `L${anchor.start}-${anchor.end}`;
}

// SnapshotCodeViewer 渲染完整快照文件：独立不可选中行号槽 + 已读区间标记 +
// 多段命名锚点（主位置/链路/复核/仲裁）高亮与上/下一处步进定位。
export function SnapshotCodeViewer({
  lines,
  highlightRange,
  anchors,
  readRanges,
  ariaLabel = '代码包文件全文',
}: SnapshotCodeViewerProps) {
  const anchorList = useMemo(() => anchors ?? [], [anchors]);
  const [activeAnchorIdx, setActiveAnchorIdx] = useState<number>(() =>
    findMatchingAnchorIndex(anchorList, highlightRange),
  );
  const [scrollTick, setScrollTick] = useState(0);
  // 手动切换锚点时记下当时的行区间；外部区间变化后，点击区间重新生效。
  const [manualFocus, setManualFocus] = useState<{ start?: number; end?: number } | null>(null);
  const targetLineRef = useRef<HTMLDivElement>(null);

  const highlightStart = highlightRange?.start;
  const highlightEnd = highlightRange?.end;

  // 外部传入的行区间或锚点列表更新时，同步定位到对应锚点。
  useEffect(() => {
    if (anchorList.length === 0) {
      setActiveAnchorIdx(-1);
      return;
    }
    setActiveAnchorIdx(findMatchingAnchorIndex(
      anchorList,
      highlightStart !== undefined && highlightEnd !== undefined
        ? { start: highlightStart, end: highlightEnd }
        : undefined,
    ));
  }, [anchorList, highlightStart, highlightEnd]);

  const activeAnchor = activeAnchorIdx >= 0 && activeAnchorIdx < anchorList.length
    ? anchorList[activeAnchorIdx]
    : undefined;

  const focus = resolveFocusRange(activeAnchor, highlightRange, manualFocus);
  const focusStart = focus?.start;
  const focusEnd = focus?.end;

  useEffect(() => {
    if (focusStart !== undefined) {
      targetLineRef.current?.scrollIntoView({ block: 'center', inline: 'nearest' });
    }
  }, [focusStart, focusEnd, lines, scrollTick]);

  const anchorsStartingAt = useMemo(() => {
    const map = new Map<number, CodeAnchor[]>();
    for (const anchor of anchorList) {
      const bucket = map.get(anchor.start) ?? [];
      bucket.push(anchor);
      map.set(anchor.start, bucket);
    }
    return map;
  }, [anchorList]);

  const stepAnchor = (delta: number) => {
    if (anchorList.length === 0) return;
    setActiveAnchorIdx((prev) => {
      if (prev < 0) return delta >= 0 ? 0 : anchorList.length - 1;
      return (prev + delta + anchorList.length) % anchorList.length;
    });
    setManualFocus({ start: highlightStart, end: highlightEnd });
    setScrollTick((n) => n + 1);
  };

  return (
    <div className="ms-snapshot-viewer-wrap">
      {anchorList.length > 0 && (
        <div className="ms-anchor-bar" role="toolbar" aria-label="源码引用位置导航">
          <div className="ms-anchor-step">
            <span className="ms-mono ms-anchor-counter">
              {activeAnchorIdx >= 0
                ? `引用位置 ${activeAnchorIdx + 1}/${anchorList.length}`
                : `引用位置 共 ${anchorList.length} 处`}
            </span>
            <Tooltip title="上一处引用位置">
              <Button
                type="text"
                size="small"
                icon={<UpOutlined />}
                disabled={anchorList.length <= 1 && activeAnchorIdx >= 0}
                onClick={() => stepAnchor(-1)}
                aria-label="上一处引用位置"
              />
            </Tooltip>
            <Tooltip title="下一处引用位置">
              <Button
                type="text"
                size="small"
                icon={<DownOutlined />}
                disabled={anchorList.length <= 1 && activeAnchorIdx >= 0}
                onClick={() => stepAnchor(1)}
                aria-label="下一处引用位置"
              />
            </Tooltip>
          </div>
          <div className="ms-anchor-pills">
            {anchorList.map((anchor, idx) => (
              <button
                key={`${anchor.kind}:${anchor.start}:${anchor.end}:${idx}`}
                type="button"
                className={[
                  'ms-anchor-pill',
                  `ms-anchor-pill--${anchor.kind}`,
                  idx === activeAnchorIdx ? 'ms-anchor-pill--active' : '',
                ].filter(Boolean).join(' ')}
                onClick={() => {
                  setActiveAnchorIdx(idx);
                  setManualFocus({ start: highlightStart, end: highlightEnd });
                  setScrollTick((n) => n + 1);
                }}
              >
                <span>{anchor.label}</span>
                <span className="ms-mono">{formatAnchorRange(anchor)}</span>
              </button>
            ))}
          </div>
        </div>
      )}
      <div className="ms-mono ms-evidence-code ms-snapshot-code" role="region" aria-label={ariaLabel}>
        {lines.map((line, index) => {
          const lineNumber = index + 1;
          const selected = focusStart !== undefined && focusEnd !== undefined
            && lineNumber >= focusStart && lineNumber <= focusEnd;
          let dominantKind: CodeAnchorKind | null = null;
          if (anchorList.length > 0) {
            for (const anchor of anchorList) {
              if (lineNumber < anchor.start || lineNumber > anchor.end) continue;
              if (!dominantKind || anchorPriority[anchor.kind] > anchorPriority[dominantKind]) {
                dominantKind = anchor.kind;
              }
            }
          }
          const isRead = inRanges(lineNumber, readRanges);
          const startTags = anchorsStartingAt.get(lineNumber);
          const cls = [
            'ms-snapshot-line',
            dominantKind ? `ms-snapshot-line--anchor-${dominantKind}` : '',
            selected ? 'ms-evidence-line--selected' : '',
            isRead ? 'ms-snapshot-line--read' : '',
          ].filter(Boolean).join(' ');

          return (
            <div
              key={lineNumber}
              ref={selected && lineNumber === focusStart ? targetLineRef : undefined}
              className={cls}
            >
              <span className="ms-snapshot-gutter" aria-hidden="true">{lineNumber}</span>
              <span className="ms-snapshot-text">{line || ' '}</span>
              {startTags && startTags.length > 0 && (
                <span className="ms-anchor-tags" aria-hidden="true">
                  {startTags.map((tag, tagIdx) => (
                    <span
                      key={`${tag.kind}:${tagIdx}`}
                      className={`ms-anchor-tag ms-anchor-tag--${tag.kind}`}
                    >
                      {tag.label}
                    </span>
                  ))}
                </span>
              )}
            </div>
          );
        })}
      </div>
    </div>
  );
}
