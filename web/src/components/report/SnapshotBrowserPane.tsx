import { useEffect, useMemo, useState } from 'react';
import { Alert, Empty, Input, Skeleton, Switch } from 'antd';
import { SearchOutlined } from '@ant-design/icons';
import {
  ApiError,
  browseSnapshotFile,
  listSnapshotFiles,
  type CoverageFile,
  type SnapshotFile,
} from '../../api';
import { formatRanges } from '../../format';
import { coverageStatusView } from '../../status';
import { CopyButton } from '../CopyButton';
import { SnapshotCodeViewer } from '../EvidenceCode';
import { StatusChip } from '../StatusChip';
import type { CodeAnchor } from './types';

// SnapshotBrowserPane 渲染当前快照的文件树与只读源码视图，叠加覆盖状态、候选标记与多段证据锚点。
export function SnapshotBrowserPane({
  scanId,
  coverageFiles,
  candidatePaths,
  selectedPath,
  highlightRange,
  anchors,
  onSelectPath,
}: {
  scanId: string;
  coverageFiles?: CoverageFile[];
  candidatePaths?: Set<string>;
  selectedPath?: string | null;
  highlightRange?: { start: number; end: number };
  anchors?: CodeAnchor[];
  onSelectPath?: (path: string) => void;
}) {
  const [files, setFiles] = useState<SnapshotFile[] | null>(null);
  const [filesError, setFilesError] = useState<string | null>(null);
  const [query, setQuery] = useState('');
  const [onlyCoveredOrCand, setOnlyCoveredOrCand] = useState(false);
  const [internalPath, setInternalPath] = useState<string | null>(null);
  const [lines, setLines] = useState<string[] | null>(null);
  const [linesError, setLinesError] = useState<string | null>(null);

  const activePath = selectedPath !== undefined ? selectedPath : internalPath;
  const setActivePath = (path: string) => {
    if (onSelectPath) onSelectPath(path);
    else setInternalPath(path);
  };

  useEffect(() => {
    let cancelled = false;
    setFiles(null);
    setFilesError(null);
    listSnapshotFiles(scanId)
      .then((list) => {
        if (!cancelled) {
          setFiles(list);
          if (!selectedPath && !internalPath && list.length > 0) {
            const firstCand = list.find((f) => candidatePaths?.has(f.path));
            const firstRead = list.find((f) => coverageFiles?.some((c) => c.path === f.path && !c.unread_reason));
            const initial = firstCand ?? firstRead ?? list[0];
            if (initial) setActivePath(initial.path);
          }
        }
      })
      .catch((err: Error) => {
        if (!cancelled) setFilesError(err instanceof ApiError ? err.message : '快照文件清单加载失败');
      });
    return () => {
      cancelled = true;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [scanId]);

  useEffect(() => {
    if (!activePath) {
      setLines(null);
      setLinesError(null);
      return;
    }
    let cancelled = false;
    setLines(null);
    setLinesError(null);
    browseSnapshotFile(scanId, activePath)
      .then((content) => {
        if (!cancelled) setLines(content);
      })
      .catch((err: Error) => {
        if (!cancelled) setLinesError(err instanceof ApiError ? err.message : '文件读取失败');
      });
    return () => {
      cancelled = true;
    };
  }, [scanId, activePath]);

  const covByPath = useMemo(() => {
    const map = new Map<string, CoverageFile>();
    for (const file of coverageFiles ?? []) {
      map.set(file.path, file);
    }
    return map;
  }, [coverageFiles]);

  const tree = useMemo(() => {
    if (!files) return null;
    const q = query.trim().toLowerCase();
    const dirs = new Map<string, SnapshotFile[]>();
    for (const file of files) {
      if (q && !file.path.toLowerCase().includes(q)) continue;
      if (onlyCoveredOrCand) {
        const cov = covByPath.get(file.path);
        const isRead = cov && !cov.unread_reason;
        const hasCand = candidatePaths?.has(file.path);
        if (!isRead && !hasCand) continue;
      }
      const slash = file.path.lastIndexOf('/');
      const dir = slash < 0 ? '' : file.path.slice(0, slash);
      const bucket = dirs.get(dir) ?? [];
      bucket.push(file);
      dirs.set(dir, bucket);
    }
    return [...dirs.entries()].sort(([a], [b]) => a.localeCompare(b));
  }, [files, query, onlyCoveredOrCand, covByPath, candidatePaths]);

  const activeCov = activePath ? covByPath.get(activePath) : undefined;

  return (
    <div className="ms-snapshot-browser">
      <div className="ms-snapshot-tree-pane">
        <div className="ms-snapshot-tree-tools">
          <Input
            allowClear
            size="small"
            prefix={<SearchOutlined />}
            placeholder="过滤文件路径…"
            aria-label="按路径过滤快照文件"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
          />
          {coverageFiles && coverageFiles.length > 0 && (
            <label className="ms-ft-switch">
              <Switch size="small" checked={onlyCoveredOrCand} onChange={setOnlyCoveredOrCand} />
              仅看已读/候选
            </label>
          )}
        </div>
        <div className="ms-code-tree-body">
          {filesError && <Alert type="error" showIcon message={filesError} />}
          {!files && !filesError && <Skeleton active paragraph={{ rows: 8 }} />}
          {tree && tree.map(([dir, entries]) => (
            <div key={dir || '.'} className="ms-code-dir">
              {dir !== '' && <div className="ms-code-dir-name ms-mono">{dir}/</div>}
              {entries.map((file) => {
                const name = file.path.slice(file.path.lastIndexOf('/') + 1);
                const cov = covByPath.get(file.path);
                const hasCand = candidatePaths?.has(file.path);
                const dotCls = !cov
                  ? 'ms-ft-dot--unknown'
                  : cov.role === 'denied'
                    ? 'ms-ft-dot--denied'
                    : cov.unread_reason
                      ? 'ms-ft-dot--unread'
                      : cov.partial
                        ? 'ms-ft-dot--partial'
                        : 'ms-ft-dot--full';
                return (
                  <button
                    type="button"
                    key={file.path}
                    className={`ms-code-file${activePath === file.path ? ' ms-code-file--active' : ''}`}
                    title={file.path}
                    onClick={() => setActivePath(file.path)}
                  >
                    <span className={`ms-ft-dot ${dotCls}`} aria-hidden="true" />
                    <span className="ms-ft-name ms-mono">{name}</span>
                    {hasCand && <span className="ms-ft-flag" title="存在候选问题">!</span>}
                    <span className="ms-code-file-size ms-mono">{Math.max(1, Math.round(file.bytes / 1024))}K</span>
                  </button>
                );
              })}
            </div>
          ))}
          {tree && tree.length === 0 && <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="没有匹配的文件" />}
        </div>
      </div>

      <div className="ms-snapshot-code-pane">
        {!activePath ? (
          <div className="ms-snapshot-code-empty">
            <Empty description="从左侧选择文件浏览源码" />
          </div>
        ) : (
          <>
            <div className="ms-code-bar">
              <div className="ms-snapshot-bar-left">
                <span className="ms-mono">{activePath}</span>
                {activeCov && <StatusChip view={coverageStatusView(activeCov)} />}
                {activeCov && activeCov.ranges.length > 0 && (
                  <span className="ms-mono ms-snapshot-ranges">
                    已读行 {formatRanges(activeCov.ranges)}
                  </span>
                )}
              </div>
              <div className="ms-snapshot-bar-right">
                {lines && <span className="ms-mono">{lines.length} 行</span>}
                {lines && <CopyButton text={lines.join('\n')} label="复制文件源码" />}
              </div>
            </div>
            {linesError && <Alert type="error" showIcon message={linesError} />}
            {!lines && !linesError && (
              <div className="ms-snapshot-skeleton">
                <Skeleton active title={false} paragraph={{ rows: 12 }} />
              </div>
            )}
            {lines && (
              <SnapshotCodeViewer
                lines={lines}
                highlightRange={highlightRange}
                anchors={anchors}
                readRanges={activeCov?.ranges}
              />
            )}
          </>
        )}
      </div>
    </div>
  );
}
