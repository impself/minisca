import { useMemo, useState, type ReactNode } from 'react';
import { Input, Switch, Tooltip } from 'antd';
import { DownOutlined, RightOutlined, SearchOutlined } from '@ant-design/icons';

// 图谱左侧文件面板的文件规格：state 取覆盖四态；unknown 为旧报告回退
// （只有 files_read 概要，无行数与读取状态）。
export interface GraphFileSpec {
  path: string;
  state: 'full' | 'partial' | 'unread' | 'denied' | 'unknown';
  readLines: number;
  totalLines: number;
  candidateCount: number;
  ranges: [number, number][];
}

interface DirNode {
  dirs: Map<string, DirNode>;
  dirPaths: string[];
  files: GraphFileSpec[];
}

function buildTree(files: GraphFileSpec[]): DirNode {
  const root: DirNode = { dirs: new Map(), dirPaths: [], files: [] };
  for (const file of files) {
    const parts = file.path.split('/');
    let node = root;
    for (let i = 0; i < parts.length - 1; i++) {
      if (!node.dirs.has(parts[i])) {
        node.dirs.set(parts[i], { dirs: new Map(), dirPaths: [...node.dirPaths, parts[i]], files: [] });
      }
      node = node.dirs.get(parts[i])!;
    }
    node.files.push(file);
  }
  return root;
}

const dotClass: Record<GraphFileSpec['state'], string> = {
  full: 'ms-ft-dot--full',
  partial: 'ms-ft-dot--partial',
  unread: 'ms-ft-dot--unread',
  denied: 'ms-ft-dot--denied',
  unknown: 'ms-ft-dot--unknown',
};

// GraphFileTree 由 coverage 构建目录树：文件行 = 状态圆点 + 文件名 +
// 行数与候选角标；支持本地搜索与"仅看相关文件"（候选涉及的文件及其
// 上溯目录）。旧报告回退为纯文件名清单。
export function GraphFileTree({ files, relatedPaths, selectedFile, onSelect }: {
  files: GraphFileSpec[];
  relatedPaths: Set<string>;
  selectedFile: string | null;
  onSelect: (path: string) => void;
}) {
  const [query, setQuery] = useState('');
  const [relatedOnly, setRelatedOnly] = useState(false);
  // 默认展开包含候选文件的目录链，其余目录折叠。
  const [expanded, setExpanded] = useState<Set<string>>(() => {
    const init = new Set<string>();
    for (const file of files) {
      if (file.candidateCount > 0) {
        const parts = file.path.split('/');
        for (let i = 1; i < parts.length; i++) init.add(parts.slice(0, i).join('/'));
      }
    }
    return init;
  });

  const visible = useMemo(() => {
    const q = query.trim().toLowerCase();
    return files.filter((file) => {
      if (relatedOnly && !relatedPaths.has(file.path)) return false;
      if (q && !file.path.toLowerCase().includes(q)) return false;
      return true;
    });
  }, [files, relatedOnly, query]);

  const tree = useMemo(() => buildTree(visible), [visible]);

  const toggleDir = (dirPath: string) => {
    setExpanded((current) => {
      const next = new Set(current);
      if (next.has(dirPath)) next.delete(dirPath);
      else next.add(dirPath);
      return next;
    });
  };

  let rowKey = 0;
  const renderDir = (node: DirNode, depth: number): ReactNode => {
    // dirPaths 已包含目录自身名字，即目录的完整相对路径。
    const dirPath = node.dirPaths.join('/');
    const name = node.dirPaths[node.dirPaths.length - 1];
    const open = expanded.has(dirPath);
    return (
      <div key={`d${rowKey++}`}>
        <button
          type="button"
          className="ms-ft-row ms-ft-row--dir"
          style={{ paddingLeft: 8 + depth * 12 }}
          onClick={() => toggleDir(dirPath)}
          aria-expanded={open}
        >
          {open ? <DownOutlined /> : <RightOutlined />}
          <span className="ms-ft-name">{name}</span>
        </button>
        {open && renderLevel(node, depth + 1)}
      </div>
    );
  };

  const renderLevel = (node: DirNode, depth: number): ReactNode => (
    <>
      {[...node.dirs.entries()].map(([, child]) => renderDir(child, depth))}
      {node.files.map((file) => (
        <div
          key={file.path}
          className={`ms-ft-row${selectedFile === file.path ? ' ms-ft-row--active' : ''}`}
          style={{ paddingLeft: 20 + depth * 12 }}
          role="button"
          tabIndex={0}
          aria-pressed={selectedFile === file.path}
          aria-label={`${file.path}${file.totalLines > 0 ? `，已读 ${file.readLines}/${file.totalLines} 行` : ''}${file.candidateCount > 0 ? `，问题 ${file.candidateCount} 项` : ''}`}
          onClick={() => onSelect(file.path)}
          onKeyDown={(event) => {
            if (event.key === 'Enter' || event.key === ' ') {
              event.preventDefault();
              onSelect(file.path);
            }
          }}
        >
          <i className={`ms-ft-dot ${dotClass[file.state]}`} />
          <Tooltip title={file.path}>
            <span className="ms-ft-name">{file.path.split('/').pop()}</span>
          </Tooltip>
          {file.candidateCount > 0 && <span className="ms-ft-flag ms-mono">{file.candidateCount}</span>}
          {file.state !== 'unknown' && file.totalLines > 0 && (
            <span className="ms-ft-lines ms-mono">{file.readLines}/{file.totalLines}</span>
          )}
        </div>
      ))}
    </>
  );

  return (
    <div className="ms-ft">
      <div className="ms-ft-tools">
        <Input
          size="small"
          allowClear
          prefix={<SearchOutlined />}
          placeholder="过滤文件"
          aria-label="按路径过滤文件"
          value={query}
          onChange={(event) => setQuery(event.target.value)}
        />
        <Tooltip title="仅显示问题涉及的文件">
          <span className="ms-ft-switch">
            相关
            <Switch size="small" checked={relatedOnly} onChange={setRelatedOnly} aria-label="仅显示问题涉及的文件" />
          </span>
        </Tooltip>
      </div>
      <div className="ms-ft-body">
        {visible.length === 0 ? (
          <p className="ms-ft-empty">{query ? '没有匹配的文件' : '代码包中没有文件记录'}</p>
        ) : (
          renderLevel(tree, 0)
        )}
      </div>
    </div>
  );
}
