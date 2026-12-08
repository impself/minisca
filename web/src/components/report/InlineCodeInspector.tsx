import { useEffect, useRef, useState } from 'react';
import { Alert, Button, Segmented, Skeleton, Tooltip } from 'antd';
import { CloseOutlined, CodeOutlined, UnorderedListOutlined } from '@ant-design/icons';
import { CopyButton } from '../CopyButton';
import { EvidenceCode, SnapshotCodeViewer } from '../EvidenceCode';
import { formatRanges } from '../../format';
import { locationText } from '../../reportFields';
import { ApiError, browseSnapshotFile, type CoverageFile } from '../../api';
import type { CodeInspectionTarget } from './types';

// InlineCodeInspector 是右栏内嵌的源码与证据对照检视器：
// 支持在「取证片段（带 SHA256）」与「完整快照文件（高亮多段命名锚点与已读区间）」间无缝切换。
export function InlineCodeInspector({
  scanId,
  target,
  coverageFiles,
  onClose,
  onJumpToList,
}: {
  scanId: string;
  target: CodeInspectionTarget;
  coverageFiles?: CoverageFile[];
  onClose: () => void;
  onJumpToList?: () => void;
}) {
  const hasEvidence = Boolean(target.evidenceDetail && target.reference);
  const fileKey = `${scanId}\0${target.path}`;
  const [viewMode, setViewMode] = useState<'evidence' | 'full'>(() =>
    target.initialView === 'full' ? 'full' : (hasEvidence ? 'evidence' : 'full'),
  );
  const prevFileKeyRef = useRef(fileKey);
  const [loadedFile, setLoadedFile] = useState<{ key: string; lines: string[] } | null>(null);
  const [loadingFull, setLoadingFull] = useState(false);
  const [fullError, setFullError] = useState<string | null>(null);
  const [retryTick, setRetryTick] = useState(0);

  // 同文件切换行区间时，若用户已在「完整文件」模式阅读上下文则保持在完整文件模式，
  // 且不清空已缓存的完整文件内容，避免重复请求 /api/scans/:id/file。
  useEffect(() => {
    const fileChanged = prevFileKeyRef.current !== fileKey;
    prevFileKeyRef.current = fileKey;
    if (!hasEvidence) {
      setViewMode('full');
      return;
    }
    if (target.initialView) {
      setViewMode(target.initialView);
      return;
    }
    if (fileChanged) {
      setViewMode('evidence');
    }
  }, [fileKey, hasEvidence, target.initialView, target.evidenceDetail?.evidence_id, target.start, target.end]);

  // 仅当扫描或文件路径变化时重置错误与旧文件缓存。
  useEffect(() => {
    setFullError(null);
  }, [fileKey]);

  const fullLines = loadedFile?.key === fileKey ? loadedFile.lines : null;

  useEffect(() => {
    if (viewMode !== 'full' || fullLines !== null) return;
    let cancelled = false;
    setLoadingFull(true);
    setFullError(null);
    browseSnapshotFile(scanId, target.path)
      .then((lines) => {
        if (!cancelled) setLoadedFile({ key: fileKey, lines });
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
  }, [scanId, target.path, fileKey, viewMode, fullLines, retryTick]);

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
          {onJumpToList && (
            <Tooltip title="在问题清单中对照该位置">
              <Button
                type="text"
                size="small"
                icon={<UnorderedListOutlined />}
                onClick={onJumpToList}
                aria-label="在问题清单中查看"
              >
                清单
              </Button>
            </Tooltip>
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
              <Button size="small" onClick={() => setRetryTick((n) => n + 1)}>重试</Button>
            )}
          />
        ) : fullLines ? (
          <SnapshotCodeViewer
            lines={fullLines}
            highlightRange={target.start !== undefined && target.end !== undefined
              ? { start: target.start, end: target.end }
              : undefined}
            anchors={target.anchors}
            readRanges={covFile?.ranges}
          />
        ) : null}
      </div>
    </section>
  );
}
