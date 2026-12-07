import { useId, useMemo, useRef } from 'react';
import type { RunControlState, WorkEdge, WorkItem } from '../api';
import { workItemKindLabels } from '../status';
import {
  buildDagLayout,
  clipText,
  compactTokens,
  HEADER_H,
  NODE_H,
  NODE_W,
  type DagEdge,
  type DagNode,
} from './dagLayout';
import { effectiveWorkStatus, formatWorkDuration } from './workItemView';
import './WorkItemDag.css';

export function WorkItemDag({
  workItems,
  workEdges,
  selectedWorkId,
  controlState,
  onSelect,
}: {
  workItems: WorkItem[];
  workEdges: WorkEdge[];
  selectedWorkId: string | null;
  controlState?: RunControlState;
  onSelect: (workId: string | null) => void;
}) {
  const markerPrefix = useId().replace(/:/g, '');
  const nodeRefs = useRef<Map<string, SVGGElement>>(new Map());
  const layout = useMemo(() => buildDagLayout(workItems, workEdges), [workItems, workEdges]);

  const edgeIsHot = (edge: DagEdge) =>
    selectedWorkId !== null && (edge.upstreamId === selectedWorkId || edge.downstreamId === selectedWorkId);

  const orderedEdges = useMemo(() => {
    const normal: DagEdge[] = [];
    const hot: DagEdge[] = [];
    for (const edge of layout.edges) {
      if (selectedWorkId !== null && (edge.upstreamId === selectedWorkId || edge.downstreamId === selectedWorkId)) {
        hot.push(edge);
      } else {
        normal.push(edge);
      }
    }
    return [...normal, ...hot];
  }, [layout.edges, selectedWorkId]);

  const focusNode = (id: string) => {
    nodeRefs.current.get(id)?.focus();
  };

  const handleNodeKeyDown = (event: React.KeyboardEvent<SVGGElement>, node: DagNode) => {
    if (event.key === 'Enter' || event.key === ' ') {
      event.preventDefault();
      event.stopPropagation();
      onSelect(selectedWorkId === node.item.id ? null : node.item.id);
      return;
    }
    if (event.key === 'Escape') {
      event.preventDefault();
      onSelect(null);
      return;
    }
    const colItems = layout.columnNodes[node.col];
    if (event.key === 'ArrowDown' && node.row + 1 < colItems.length) {
      event.preventDefault();
      focusNode(colItems[node.row + 1].item.id);
    } else if (event.key === 'ArrowUp' && node.row > 0) {
      event.preventDefault();
      focusNode(colItems[node.row - 1].item.id);
    } else if (event.key === 'ArrowRight' || event.key === 'ArrowLeft') {
      const step = event.key === 'ArrowRight' ? 1 : -1;
      for (let c = node.col + step; c >= 0 && c < layout.columnNodes.length; c += step) {
        const targetCol = layout.columnNodes[c];
        if (targetCol.length > 0) {
          event.preventDefault();
          const targetRow = Math.min(node.row, targetCol.length - 1);
          focusNode(targetCol[targetRow].item.id);
          break;
        }
      }
    }
  };

  const arrowId = `${markerPrefix}-arrow`;
  const arrowHotId = `${markerPrefix}-arrow-hot`;
  const dotsId = `${markerPrefix}-dots`;

  return (
    <div className="ms-dag-card">
      <div className="ms-dag-toolbar">
        <span className="ms-dag-hint">
          点击或按回车检视节点，方向键在阶段间移动
        </span>
        <span className="ms-dag-stats ms-mono">
          {workItems.length} 节点 · {layout.edges.length} 条依赖边
        </span>
      </div>

      <div className="ms-dag-scroll">
        <svg
          className="ms-dag-svg"
          width={layout.worldW}
          height={layout.worldH}
          viewBox={`0 0 ${layout.worldW} ${layout.worldH}`}
          role="group"
          aria-label={`并行执行图，共 ${workItems.length} 个工作项，${layout.edges.length} 条依赖边`}
          onClick={() => onSelect(null)}
        >
          <defs>
            <pattern id={dotsId} width="24" height="24" patternUnits="userSpaceOnUse">
              <circle cx="1.5" cy="1.5" r="1" fill="var(--ms-dot-grid)" />
            </pattern>
            <marker
              id={arrowId}
              viewBox="0 0 8 8"
              refX="6.5"
              refY="4"
              markerWidth="6"
              markerHeight="6"
              orient="auto"
            >
              <path d="M 0 1 L 7 4 L 0 7 z" className="ms-dag-arrow" />
            </marker>
            <marker
              id={arrowHotId}
              viewBox="0 0 8 8"
              refX="6.5"
              refY="4"
              markerWidth="6"
              markerHeight="6"
              orient="auto"
            >
              <path d="M 0 1 L 7 4 L 0 7 z" className="ms-dag-arrow ms-dag-arrow--hot" />
            </marker>
          </defs>

          <rect className="ms-dag-bg" width={layout.worldW} height={layout.worldH} />
          <rect width={layout.worldW} height={layout.worldH} fill={`url(#${dotsId})`} />

          {/* 阶段列标题与未展开占位 */}
          <g className="ms-dag-columns" aria-hidden="true">
            {layout.columns.map((col) => (
              <g key={col.kind}>
                <text className="ms-dag-col-title" x={col.x + 2} y={20}>
                  {workItemKindLabels[col.kind]}
                </text>
                <text className="ms-dag-col-count ms-mono" x={col.x + NODE_W - 2} y={20}>
                  {col.items.length} 项
                </text>
                <line
                  className="ms-dag-col-rule"
                  x1={col.x}
                  y1={HEADER_H - 2}
                  x2={col.x + NODE_W}
                  y2={HEADER_H - 2}
                />
                {col.items.length === 0 && (
                  <g>
                    <rect
                      className="ms-dag-empty-box"
                      x={col.x}
                      y={layout.nodesTop + (layout.contentH - NODE_H) / 2}
                      width={NODE_W}
                      height={NODE_H}
                      rx={10}
                    />
                    <text
                      className="ms-dag-empty-text"
                      x={col.x + NODE_W / 2}
                      y={layout.nodesTop + layout.contentH / 2 + 4}
                    >
                      暂未展开
                    </text>
                  </g>
                )}
              </g>
            ))}
          </g>

          {/* 实际依赖边 */}
          <g className="ms-dag-edges">
            {orderedEdges.map((edge) => {
              const hot = edgeIsHot(edge);
              return (
                <path
                  key={edge.key}
                  className={`ms-dag-edge${hot ? ' ms-dag-edge--hot' : ''}`}
                  d={edge.d}
                  markerEnd={`url(#${hot ? arrowHotId : arrowId})`}
                >
                  <title>{`${edge.from.item.work_key} → ${edge.to.item.work_key}`}</title>
                </path>
              );
            })}
          </g>

          {/* 节点卡片 */}
          <g className="ms-dag-nodes">
            {layout.nodes.map((node) => {
              const { item } = node;
              const { view: statusView } = effectiveWorkStatus(item, controlState);
              const durationText = formatWorkDuration(item, controlState);
              const ownerText = item.owner_id ? clipText(item.owner_id, 13) : '未分配';
              const summaryParts = [`证据 ${item.evidence_count}`, `调用 ${item.call_count}`];
              if (item.total_tokens > 0) summaryParts.push(`${compactTokens(item.total_tokens)} tok`);
              if (item.attempt > 1) summaryParts.push(`第${item.attempt}次`);
              const summaryText = clipText(summaryParts.join(' · '), 25);
              const selected = selectedWorkId === item.id;
              const label = `${workItemKindLabels[item.kind]} ${item.work_key}，状态${statusView.label}，${durationText}${item.owner_id ? `，执行方 ${item.owner_id}` : ''}`;

              return (
                <g
                  key={item.id}
                  ref={(el) => {
                    if (el) nodeRefs.current.set(item.id, el);
                    else nodeRefs.current.delete(item.id);
                  }}
                  role="button"
                  tabIndex={0}
                  aria-pressed={selected}
                  aria-label={label}
                  data-work-id={item.id}
                  data-work-key={item.work_key}
                  data-work-kind={item.kind}
                  className={`ms-dag-node${selected ? ' ms-dag-node--selected' : ''}`}
                  onClick={(event) => {
                    event.stopPropagation();
                    onSelect(selected ? null : item.id);
                  }}
                  onKeyDown={(event) => handleNodeKeyDown(event, node)}
                >
                  <rect
                    className="ms-dag-node-box"
                    x={node.x}
                    y={node.y}
                    width={NODE_W}
                    height={NODE_H}
                    rx={10}
                  />
                  <rect
                    className={`ms-dag-strip ms-dag-strip--${statusView.tone}`}
                    x={node.x + 1}
                    y={node.y + 8}
                    width={3}
                    height={NODE_H - 16}
                    rx={1.5}
                  />
                  <text className="ms-dag-node-key ms-mono" x={node.x + 12} y={node.y + 23}>
                    {clipText(item.work_key, 14)}
                  </text>
                  <text
                    className={`ms-dag-node-status ms-dag-tone--${statusView.tone}`}
                    x={node.x + NODE_W - 10}
                    y={node.y + 23}
                  >
                    {statusView.label}
                  </text>
                  <text className="ms-dag-node-duration ms-mono" x={node.x + 12} y={node.y + 44}>
                    {clipText(durationText, 12)}
                  </text>
                  <text className="ms-dag-node-owner ms-mono" x={node.x + NODE_W - 10} y={node.y + 44}>
                    {ownerText}
                  </text>
                  <text className="ms-dag-node-meta ms-mono" x={node.x + 12} y={node.y + 65}>
                    {summaryText}
                  </text>
                  <title>
                    {[
                      `${workItemKindLabels[item.kind]} · ${item.work_key}`,
                      `状态：${statusView.label}`,
                      `耗时：${durationText}`,
                      `执行方：${item.owner_id ?? '未分配'}`,
                      `证据：${item.evidence_count} · 模型调用：${item.call_count} · 已知 Token：${item.total_tokens.toLocaleString('zh-CN')}`,
                    ].join('\n')}
                  </title>
                </g>
              );
            })}
          </g>
        </svg>
      </div>
    </div>
  );
}
