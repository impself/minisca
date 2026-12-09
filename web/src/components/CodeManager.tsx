import { useEffect, useMemo, useState } from 'react';
import { Alert, Empty, Input, Skeleton } from 'antd';
import { FileOutlined, SearchOutlined } from '@ant-design/icons';
import { ApiError, browseSnapshotFile, listScans, listSnapshotFiles, type ScanItem, type SnapshotFile } from '../api';
import { formatTime, relativeTime } from '../format';
import { defaultScanGoalLabel } from '../status';

// CodeManager 代码管理视图：代码包列表 + 选中代码包的文件树 + 只读文件内容。
// 浏览走独立接口，不写入覆盖与证据记录。
export function CodeManager() {
  const [scans, setScans] = useState<ScanItem[] | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [selected, setSelected] = useState<string | null>(null);
  const [files, setFiles] = useState<SnapshotFile[] | null>(null);
  const [filesError, setFilesError] = useState<string | null>(null);
  const [query, setQuery] = useState('');
  const [openFile, setOpenFile] = useState<string | null>(null);
  const [lines, setLines] = useState<string[] | null>(null);
  const [linesError, setLinesError] = useState<string | null>(null);

  useEffect(() => {
    let cancelled = false;
    listScans(0, '')
      .then((result) => {
        if (!cancelled) setScans(result.scans.filter((item) => item.import_status === 'ready'));
      })
      .catch((err: Error) => {
        if (!cancelled) setError(err instanceof ApiError ? err.message : '代码包列表加载失败');
      });
    return () => {
      cancelled = true;
    };
  }, []);

  useEffect(() => {
    if (!selected) {
      setFiles(null);
      return;
    }
    let cancelled = false;
    setFiles(null);
    setFilesError(null);
    setOpenFile(null);
    listSnapshotFiles(selected)
      .then((list) => {
        if (!cancelled) setFiles(list);
      })
      .catch((err: Error) => {
        if (!cancelled) setFilesError(err instanceof ApiError ? err.message : '文件列表加载失败');
      });
    return () => {
      cancelled = true;
    };
  }, [selected]);

  useEffect(() => {
    if (!selected || !openFile) {
      setLines(null);
      setLinesError(null);
      return;
    }
    let cancelled = false;
    setLines(null);
    setLinesError(null);
    browseSnapshotFile(selected, openFile)
      .then((content) => {
        if (!cancelled) setLines(content);
      })
      .catch((err: Error) => {
        if (!cancelled) setLinesError(err instanceof ApiError ? err.message : '文件读取失败');
      });
    return () => {
      cancelled = true;
    };
  }, [selected, openFile]);

  // 按目录前缀把清单折叠成一级目录 + 文件两段展示。
  const tree = useMemo(() => {
    if (!files) return null;
    const q = query.trim().toLowerCase();
    const dirs = new Map<string, SnapshotFile[]>();
    for (const file of files) {
      if (q && !file.path.toLowerCase().includes(q)) continue;
      const slash = file.path.lastIndexOf('/');
      const dir = slash < 0 ? '' : file.path.slice(0, slash);
      const bucket = dirs.get(dir) ?? [];
      bucket.push(file);
      dirs.set(dir, bucket);
    }
    return [...dirs.entries()].sort(([a], [b]) => a.localeCompare(b));
  }, [files, query]);

  return (
    <div className="ms-workpage">
      <header className="ms-workpage-head">
        <h2>代码包</h2>
        <p>查看已上传的代码文件。</p>
      </header>
      <div className="ms-code-manager">
        <div className="ms-code-list">
          {error && <Alert type="error" showIcon message="代码包列表加载失败" description={error} />}
          {!scans && !error && <Skeleton active paragraph={{ rows: 6 }} />}
          {scans && scans.length === 0 && <Empty description="暂无可用代码包" />}
          {scans?.map((scan) => (
            <button
              type="button"
              key={scan.id}
              className={`ms-code-item${selected === scan.id ? ' ms-code-item--active' : ''}`}
              aria-pressed={selected === scan.id}
              onClick={() => setSelected(scan.id)}
            >
              <FileOutlined />
              <span className="ms-code-item-main">
                <span className="ms-code-item-title">{scan.goal || defaultScanGoalLabel}</span>
                <span className="ms-code-item-meta ms-mono">
                  {scan.id.slice(0, 8)} · <time title={formatTime(scan.created_at)}>{relativeTime(scan.created_at)}</time>
                </span>
              </span>
            </button>
          ))}
        </div>
        <div className="ms-code-tree">
          {!selected && <Empty description="选择左侧代码包浏览文件" />}
          {selected && filesError && <Alert type="error" showIcon message={filesError} />}
          {selected && !files && !filesError && <Skeleton active paragraph={{ rows: 8 }} />}
          {tree && (
            <>
              <Input
                allowClear
                size="small"
                prefix={<SearchOutlined />}
                placeholder="过滤文件"
                aria-label="按路径过滤文件"
                value={query}
                onChange={(event) => setQuery(event.target.value)}
              />
              <div className="ms-code-tree-body">
                {tree.map(([dir, entries]) => (
                  <div key={dir || '.'} className="ms-code-dir">
                    {dir !== '' && <div className="ms-code-dir-name ms-mono">{dir}/</div>}
                    {entries.map((file) => {
                      const name = file.path.slice(file.path.lastIndexOf('/') + 1);
                      return (
                        <button
                          type="button"
                          key={file.path}
                          className={`ms-code-file${openFile === file.path ? ' ms-code-file--active' : ''}`}
                          title={file.path}
                          onClick={() => setOpenFile(file.path)}
                        >
                          <span className="ms-mono">{name}</span>
                          <span className="ms-code-file-size ms-mono">{file.bytes} B</span>
                        </button>
                      );
                    })}
                  </div>
                ))}
                {tree.length === 0 && <Empty description="没有匹配的文件" />}
              </div>
            </>
          )}
        </div>
        <div className="ms-code-viewer">
          {!openFile && <Empty description="选择文件查看内容" />}
          {openFile && linesError && <Alert type="error" showIcon message={linesError} />}
          {openFile && !lines && !linesError && <Skeleton active paragraph={{ rows: 10 }} />}
          {lines && (
            <>
              <div className="ms-code-bar">
                <span className="ms-mono">{openFile}</span>
                <span className="ms-mono">{lines.length} 行</span>
              </div>
              <pre className="ms-mono ms-code-body">
                {lines.map((line, index) => (
                  <span key={index} className="ms-code-line">{line}</span>
                ))}
              </pre>
            </>
          )}
        </div>
      </div>
    </div>
  );
}
