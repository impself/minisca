import { useState } from 'react';
import { DiffOutlined } from '@ant-design/icons';
import type { SnapshotDiffSummary } from '../../api';

interface IncrementalPrecheckProps {
  diff: SnapshotDiffSummary;
  /** 本次任务的分析对象；与改动文件集合一致时，说明范围由增量自动收窄。 */
  analyzePaths: string[];
  /** 打开上一版会话；未提供时基线编号只作展示。 */
  onOpenBase?: () => void;
  /** 点击改动文件或受影响入口时在右栏打开源码。 */
  onInspectPath: (path: string, start?: number, end?: number) => void;
}

function affectedStatusSuffix(status: SnapshotDiffSummary['affected_entrypoints_status']): string {
  switch (status) {
    case 'complete':
      return '';
    case 'truncated':
      return ' · 入口列表未列全';
    case 'incomplete':
      return ' · 入口列表不完整';
    default:
      return ' · 入口列表完整性未知';
  }
}

// IncrementalPrecheck 展示导入时确定的改动与入口摘要，全部来自服务端 diff_summary：
// 不依赖模型结果，也不在前端推断审查结论。
export function IncrementalPrecheck({ diff, analyzePaths, onOpenBase, onInspectPath }: IncrementalPrecheckProps) {
  const [expanded, setExpanded] = useState(false);
  const entrypoints = diff.affected_entrypoints ?? [];
  const changed = new Set([...diff.added, ...diff.modified]);
  const scopeIsChangedOnly = analyzePaths.length === changed.size && analyzePaths.every((path) => changed.has(path));
  const fileGroups = [
    { label: '新增', paths: diff.added, inSnapshot: true },
    { label: '修改', paths: diff.modified, inSnapshot: true },
    { label: '删除', paths: diff.deleted, inSnapshot: false },
  ];
  const baseShortId = diff.base_task_id.slice(0, 8);
  const baseCommit = diff.base_commit?.slice(0, 12);

  return (
    <section className="ms-precheck" aria-label="影响预检">
      <div className="ms-precheck-head">
        <span className="ms-precheck-title"><DiffOutlined /> 影响预检</span>
        {onOpenBase ? (
          <button type="button" className="ms-precheck-base" title="打开上一版会话" onClick={onOpenBase}>
            对比 <span className="ms-mono">#{baseShortId}</span>
          </button>
        ) : (baseShortId || baseCommit) && (
          <span className="ms-precheck-base">
            对比 <span className="ms-mono">{baseShortId ? `#${baseShortId}` : baseCommit}</span>
          </span>
        )}
        <button
          type="button"
          className="ms-precheck-toggle"
          aria-expanded={expanded}
          onClick={() => setExpanded((value) => !value)}
        >
          {expanded ? '收起明细' : '展开明细'}
        </button>
      </div>
      <div className="ms-precheck-rows">
        <div className="ms-precheck-row">
          <span className="ms-label">改动</span>
          <span className="ms-mono ms-precheck-value">
            +{diff.added.length} 新增 · ~{diff.modified.length} 修改 · -{diff.deleted.length} 删除
          </span>
        </div>
        {(diff.affected_entrypoints_status !== undefined || entrypoints.length > 0) && (
          <div className="ms-precheck-row">
            <span className="ms-label">入口</span>
            <span className="ms-precheck-value">
              涉及 {entrypoints.length} 个入口{affectedStatusSuffix(diff.affected_entrypoints_status)}
            </span>
          </div>
        )}
        <div className="ms-precheck-row">
          <span className="ms-label">范围</span>
          <span className="ms-precheck-value">
            {diff.unchanged ? '源码快照与上一版一致，本轮无需调用模型'
              : diff.expanded_reason ?? (scopeIsChangedOnly ? '从改动文件开始，按需核对相关文件' : '分析对象为手动指定的范围，见上方提交内容')}
          </span>
        </div>
      </div>
      {expanded && (
        <div className="ms-precheck-detail">
          {entrypoints.length > 0 && (
            <div>
              <p className="ms-label">受影响入口</p>
              <ul className="ms-precheck-list">
                {entrypoints.map((entry) => (
                  <li key={`${entry.id}:${entry.path}:${entry.start}`}>
                    <button
                      type="button"
                      className="ms-precheck-link"
                      onClick={() => onInspectPath(entry.path, entry.start, entry.end)}
                    >
                      <span>{[entry.method, entry.route].filter(Boolean).join(' ') || entry.kind}</span>
                      <span className="ms-precheck-loc">
                        {entry.path}:{entry.start}-{entry.end}
                      </span>
                    </button>
                  </li>
                ))}
              </ul>
            </div>
          )}
          {fileGroups.filter((group) => group.paths.length > 0).map((group) => (
            <div key={group.label}>
              <p className="ms-label">
                {group.label} <span className="ms-mono">{group.paths.length}</span>
              </p>
              <ul className="ms-precheck-list">
                {group.paths.map((path) => (
                  <li key={path}>
                    {group.inSnapshot ? (
                      <button type="button" className="ms-precheck-link" onClick={() => onInspectPath(path)}>
                        <span>{path}</span>
                      </button>
                    ) : (
                      /* 被删除的文件不在当前快照内，没有可打开的源码。 */
                      <span className="ms-precheck-removed">{path}</span>
                    )}
                  </li>
                ))}
              </ul>
            </div>
          ))}
        </div>
      )}
    </section>
  );
}
