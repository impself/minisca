import { useEffect, useState } from 'react';
import { Alert, Button, Segmented, Skeleton, Tooltip } from 'antd';
import { CloseOutlined, CodeOutlined } from '@ant-design/icons';
import { CopyButton } from '../CopyButton';
import { EvidenceCode, SnapshotCodeViewer } from '../EvidenceCode';
import { formatRanges } from '../../format';
import { locationText } from '../../reportFields';
import { ApiError, browseSnapshotFile, type CoverageFile } from '../../api';
import type { CodeInspectionTarget } from './types';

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
    ? locationText({ path: target.path, start: target.start, end: target.end })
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
              已读 {formatRanges(covFile.ranges)}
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
