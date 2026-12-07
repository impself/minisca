import { useEffect, useId, useMemo, useRef, useState } from 'react';
import { Alert, App as AntApp, Button, Skeleton } from 'antd';
import { CloseOutlined } from '@ant-design/icons';
import {
  ApiError,
  getEvidence,
  getWorkItemDetail,
  type RunControlState,
  type WorkEdge,
  type WorkItem,
  type WorkItemDetail,
  type WorkItemKind,
} from '../api';
import { formatClock, formatDurationMs, formatTime } from '../format';
import {
  modelCallPurposeLabels,
  modelCallStatusView,
  statusOf,
  workItemKindLabels,
  workItemStatusView,
  type StatusView,
} from '../status';
import { CopyButton } from './CopyButton';
import { AgentWorkResult } from './AgentWorkResults';
import type { CodeInspectionTarget } from './ReportView';
import { StatusChip } from './StatusChip';
import './WorkItemDag.css';

export const stageOrder: readonly WorkItemKind[] = ['plan', 'investigate', 'verify', 'finalize'];

const pausedRunningWorkView: StatusView = { label: '暂停挂起', tone: 'warn' };

const evidenceRoleLabels: Record<string, string> = {
  planner: '规划',
  worker: '调查',
  verifier: '独立复核',
  investigator: '调查',
};

// 固定四列分层布局参数：保证 1024–2560px 与 200% 放大下文字清晰且节点互不重叠。
const NODE_W = 192;
const NODE_H = 80;
const COL_GAP = 48;
const ROW_GAP = 14;
const PAD_X = 16;
const HEADER_H = 30;
const PAD_BOTTOM = 16;

interface DagNode {
  item: WorkItem;
  col: number;
  row: number;
  x: number;
  y: number;
}

interface DagEdge {
  key: string;
  upstreamId: string;
  downstreamId: string;
  from: DagNode;
  to: DagNode;
  d: string;
}

export function effectiveWorkStatus(
  item: WorkItem,
  controlState?: RunControlState,
): { view: StatusView; active: boolean } {
  if (item.status === 'running' && controlState === 'paused') {
    return { view: pausedRunningWorkView, active: false };
  }
  return { view: workItemStatusView[item.status], active: item.status === 'running' };
}

export function formatWorkDuration(item: WorkItem, controlState?: RunControlState): string {
  if (item.duration_ms !== undefined) return formatDurationMs(item.duration_ms);
  if (item.status === 'running') {
    return controlState === 'paused' ? '暂停挂起' : '执行中';
  }
  if (item.status === 'waiting_deps' || item.status === 'ready' || item.status === 'retry_wait') {
    return workItemStatusView[item.status].label;
  }
  return '耗时未知';
}

function clipText(text: string, max: number): string {
  const chars = [...text];
  return chars.length > max ? `${chars.slice(0, max - 1).join('')}…` : text;
}

function compactTokens(tokens: number): string {
  if (tokens >= 10_000) return `${(tokens / 1000).toFixed(1)}k`;
  return tokens.toLocaleString('zh-CN');
}

function compareWorkKey(a: WorkItem, b: WorkItem): number {
  const diff = a.work_key.localeCompare(b.work_key, 'en', { numeric: true });
  return diff !== 0 ? diff : a.id.localeCompare(b.id);
}

function buildDagLayout(workItems: WorkItem[], workEdges: WorkEdge[]) {
  const columns = stageOrder.map((kind, col) => ({
    kind,
    col,
    x: PAD_X + col * (NODE_W + COL_GAP),
    items: workItems.filter((item) => item.kind === kind).sort(compareWorkKey),
  }));

  const colById = new Map<string, number>();
  for (const col of columns) {
    for (const item of col.items) colById.set(item.id, col.col);
  }

  // 统计跨越非空中间列的依赖边，在列头与节点间预留独立走线带，避免穿过中间列节点。
  const seenEdge = new Set<string>();
  const validEdges: WorkEdge[] = [];
  let skipOverOccupiedCount = 0;
  for (const edge of workEdges) {
    const key = `${edge.upstream_id}->${edge.downstream_id}`;
    if (seenEdge.has(key)) continue;
    const fromCol = colById.get(edge.upstream_id);
    const toCol = colById.get(edge.downstream_id);
    if (fromCol === undefined || toCol === undefined) continue;
    seenEdge.add(key);
    validEdges.push(edge);
    if (toCol - fromCol > 1) {
      const hasMiddle = columns.some((c) => c.col > fromCol && c.col < toCol && c.items.length > 0);
      if (hasMiddle) skipOverOccupiedCount += 1;
    }
  }

  const topLanePad = skipOverOccupiedCount > 0 ? 18 + Math.min(skipOverOccupiedCount, 4) * 6 : 12;
  const nodesTop = HEADER_H + topLanePad;
  const maxRows = Math.max(1, ...columns.map((c) => c.items.length));
  const contentH = maxRows * NODE_H + (maxRows - 1) * ROW_GAP;

  const nodes: DagNode[] = [];
  const nodeById = new Map<string, DagNode>();
  const columnNodes: DagNode[][] = columns.map(() => []);

  for (const col of columns) {
    const count = col.items.length;
    const colH = count * NODE_H + Math.max(0, count - 1) * ROW_GAP;
    const startY = nodesTop + (contentH - colH) / 2;
    col.items.forEach((item, row) => {
      const node: DagNode = {
        item,
        col: col.col,
        row,
        x: col.x,
        y: startY + row * (NODE_H + ROW_GAP),
      };
      nodes.push(node);
      nodeById.set(item.id, node);
      columnNodes[col.col].push(node);
    });
  }

  let skipIndex = 0;
  const edges: DagEdge[] = validEdges.map((edge) => {
    const from = nodeById.get(edge.upstream_id)!;
    const to = nodeById.get(edge.downstream_id)!;
    let d: string;
    if (to.col - from.col > 1 && columns.some((c) => c.col > from.col && c.col < to.col && c.items.length > 0)) {
      const laneY = HEADER_H + 8 + (skipIndex % 4) * 6;
      skipIndex += 1;
      const x1 = from.x + NODE_W;
      const y1 = from.y + 18;
      const x2 = to.x - 2;
      const y2 = to.y + 18;
      d = `M ${x1} ${y1} C ${x1 + 36} ${laneY}, ${x2 - 36} ${laneY}, ${x2} ${y2}`;
    } else if (to.col > from.col) {
      const x1 = from.x + NODE_W;
      const y1 = from.y + NODE_H / 2;
      const x2 = to.x - 2;
      const y2 = to.y + NODE_H / 2;
      const mx = (x1 + x2) / 2;
      d = `M ${x1} ${y1} C ${mx} ${y1}, ${mx} ${y2}, ${x2} ${y2}`;
    } else {
      const x1 = from.x + NODE_W / 2;
      const y1 = from.y + NODE_H;
      const x2 = to.x + NODE_W / 2;
      const y2 = to.y - 2;
      const my = (y1 + y2) / 2;
      d = `M ${x1} ${y1} C ${x1} ${my}, ${x2} ${my}, ${x2} ${y2}`;
    }
    return {
      key: `${edge.upstream_id}->${edge.downstream_id}`,
      upstreamId: edge.upstream_id,
      downstreamId: edge.downstream_id,
      from,
      to,
      d,
    };
  });

  const worldW = PAD_X * 2 + stageOrder.length * NODE_W + (stageOrder.length - 1) * COL_GAP;
  const worldH = nodesTop + contentH + PAD_BOTTOM;

  return { columns, columnNodes, nodes, edges, worldW, worldH, nodesTop, contentH };
}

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

export function WorkItemInspector({
  scanId,
  runId,
  item,
  workItems,
  workEdges,
  controlState,
  onSelectWorkItem,
  onInspectTarget,
}: {
  scanId?: string;
  runId?: string;
  item: WorkItem;
  workItems: WorkItem[];
  workEdges: WorkEdge[];
  controlState?: RunControlState;
  onSelectWorkItem: (workId: string | null) => void;
  onInspectTarget?: (target: CodeInspectionTarget) => void;
}) {
  const { message } = AntApp.useApp();
  const [detail, setDetail] = useState<WorkItemDetail | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [reloadTick, setReloadTick] = useState(0);
  const [openingEvidenceId, setOpeningEvidenceId] = useState<string | null>(null);

  useEffect(() => {
    if (!scanId || !runId) {
      setDetail(null);
      setLoading(false);
      setError(null);
      return;
    }
    let cancelled = false;
    setDetail(null);
    setLoading(true);
    setError(null);
    getWorkItemDetail(scanId, runId, item.id)
      .then((res) => {
        if (!cancelled) setDetail(res);
      })
      .catch((err: Error) => {
        if (!cancelled) {
          setError(err instanceof ApiError ? err.message : '工作项详情读取失败');
        }
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [scanId, runId, item.id, item.updated_at, reloadTick]);

  const current = detail?.work_item ?? item;
  const { view: statusView } = effectiveWorkStatus(current, controlState);
  const durationText = formatWorkDuration(current, controlState);

  const byId = useMemo(() => new Map(workItems.map((w) => [w.id, w])), [workItems]);
  const upstreamItems = useMemo(
    () => workEdges
      .filter((e) => e.downstream_id === item.id)
      .map((e) => byId.get(e.upstream_id))
      .filter((w): w is WorkItem => w !== undefined),
    [workEdges, item.id, byId],
  );
  const downstreamItems = useMemo(
    () => workEdges
      .filter((e) => e.upstream_id === item.id)
      .map((e) => byId.get(e.downstream_id))
      .filter((w): w is WorkItem => w !== undefined),
    [workEdges, item.id, byId],
  );

  const unknownTokenCalls = detail
    ? detail.model_calls.filter((c) => c.prompt_tokens === null || c.completion_tokens === null).length
    : 0;

  const openEvidence = async (evidenceId: string) => {
    if (!scanId || !runId || !onInspectTarget) return;
    setOpeningEvidenceId(evidenceId);
    try {
      const ev = await getEvidence(scanId, runId, evidenceId);
      onInspectTarget({
        path: ev.path,
        start: ev.start,
        end: ev.end,
        evidenceId,
        evidenceDetail: ev,
        reference: {
          path: ev.path,
          start: ev.start,
          end: ev.end,
          evidence_id: evidenceId,
        },
      });
    } catch (err) {
      message.error(err instanceof ApiError ? err.message : '源码证据读取失败');
    } finally {
      setOpeningEvidenceId(null);
    }
  };

  return (
    <section className="ms-dag-inspector" aria-label="当前节点检视器" aria-busy={loading}>
      <div className="ms-dag-inspector-head">
        <div className="ms-dag-inspector-title">
          <span className="ms-timeline-section-title">当前节点检视器</span>
          <span className="ms-badge">{workItemKindLabels[current.kind]}</span>
          <span className="ms-mono ms-dag-inspector-key">{current.work_key}</span>
          <StatusChip view={statusView} />
          <span className="ms-badge ms-mono">第 {current.generation} 代</span>
        </div>
        <Button
          type="text"
          size="small"
          icon={<CloseOutlined />}
          onClick={() => onSelectWorkItem(null)}
          aria-label="关闭节点检视器"
        />
      </div>

      <dl className="ms-meta-list ms-dag-inspector-meta">
        <div>
          <dt>执行方</dt>
          <dd className="ms-mono">{current.owner_id ?? '未分配'}</dd>
        </div>
        <div>
          <dt>耗时</dt>
          <dd className="ms-mono">{durationText}</dd>
        </div>
        <div>
          <dt>开始时间</dt>
          <dd className="ms-mono">{current.started_at ? formatTime(current.started_at) : '未知'}</dd>
        </div>
        <div>
          <dt>结束时间</dt>
          <dd className="ms-mono">
            {current.finished_at
              ? formatTime(current.finished_at)
              : current.status === 'running'
                ? (controlState === 'paused' ? '暂停挂起' : '执行中')
                : '未知'}
          </dd>
        </div>
        <div>
          <dt>尝试次数</dt>
          <dd className="ms-mono">
            {current.attempt > 0
              ? `${current.attempt}${current.max_attempts > 0 ? ` / ${current.max_attempts}` : ''}`
              : '未领取'}
          </dd>
        </div>
        <div>
          <dt>已知 Token</dt>
          <dd className="ms-mono">
            {current.total_tokens.toLocaleString('zh-CN')}
            {unknownTokenCalls > 0 ? `（含 ${unknownTokenCalls} 次用量未知）` : ''}
          </dd>
        </div>
        <div>
          <dt>节点编号</dt>
          <dd className="ms-mono">
            {current.id.slice(0, 8)}
            <CopyButton text={current.id} label="复制工作项编号" />
          </dd>
        </div>
        {(upstreamItems.length > 0 || downstreamItems.length > 0) && (
          <div>
            <dt>依赖关联</dt>
            <dd className="ms-dag-dep-links">
              {upstreamItems.length > 0 && (
                <span className="ms-dag-dep-group">
                  前置：
                  {upstreamItems.map((u) => (
                    <Button
                      key={u.id}
                      type="link"
                      size="small"
                      className="ms-mono ms-dag-dep-btn"
                      onClick={() => onSelectWorkItem(u.id)}
                    >
                      {u.work_key}
                    </Button>
                  ))}
                </span>
              )}
              {downstreamItems.length > 0 && (
                <span className="ms-dag-dep-group">
                  后续：
                  {downstreamItems.map((d) => (
                    <Button
                      key={d.id}
                      type="link"
                      size="small"
                      className="ms-mono ms-dag-dep-btn"
                      onClick={() => onSelectWorkItem(d.id)}
                    >
                      {d.work_key}
                    </Button>
                  ))}
                </span>
              )}
            </dd>
          </div>
        )}
      </dl>

      {loading && <Skeleton active title={false} paragraph={{ rows: 3 }} />}
      {error && (
        <Alert
          type="warning"
          showIcon
          message="工作项详情暂不可读"
          description={error}
          action={
            <Button size="small" onClick={() => setReloadTick((n) => n + 1)}>
              重试
            </Button>
          }
        />
      )}

      {detail && (
        <div className="ms-dag-inspector-sections">
          <AgentWorkResult activity={detail.activity} kind={current.kind} />
          <div className="ms-dag-inspector-block">
            <div className="ms-dag-inspector-subhead">
              <span>读取证据</span>
              <span className="ms-mono">{detail.evidence.length} 条</span>
            </div>
            {detail.evidence.length === 0 ? (
              <p className="ms-chat-meta">本节点未记录源码读取凭证。</p>
            ) : (
              <ul className="ms-dag-evidence-list" aria-label="节点读取证据">
                {detail.evidence.map((ev) => {
                  const loc = `${ev.path}:${ev.start}${ev.end === ev.start ? '' : `–${ev.end}`}`;
                  return (
                    <li key={ev.evidence_id} className="ms-dag-evidence-row">
                      {onInspectTarget && scanId && runId ? (
                        <Button
                          type="link"
                          size="small"
                          className="ms-mono ms-dag-evidence-link"
                          loading={openingEvidenceId === ev.evidence_id}
                          onClick={() => void openEvidence(ev.evidence_id)}
                          aria-label={`查看证据 ${loc}`}
                        >
                          {loc}
                        </Button>
                      ) : (
                        <span className="ms-mono">{loc}</span>
                      )}
                      <span className="ms-dag-evidence-meta">
                        {ev.role && <span>{evidenceRoleLabels[ev.role] ?? ev.role}</span>}
                        {ev.content_sha256 && (
                          <span className="ms-mono" title={`SHA256 ${ev.content_sha256}`}>
                            {ev.content_sha256.slice(0, 12)}
                          </span>
                        )}
                      </span>
                    </li>
                  );
                })}
              </ul>
            )}
          </div>

          <div className="ms-dag-inspector-block">
            <div className="ms-dag-inspector-subhead">
              <span>关联模型调用</span>
              <span className="ms-mono">{detail.model_calls.length} 次</span>
            </div>
            {detail.model_calls.length === 0 ? (
              <p className="ms-chat-meta">本节点未记录模型调用。</p>
            ) : (
              <div className="ms-dag-calls-wrap">
                <table className="ms-detail-table">
                  <thead>
                    <tr>
                      <th>调用编号</th>
                      <th>阶段</th>
                      <th>模型</th>
                      <th>状态</th>
                      <th>输入 Token</th>
                      <th>输出 Token</th>
                      <th>时间</th>
                    </tr>
                  </thead>
                  <tbody>
                    {detail.model_calls.map((call) => (
                      <tr key={call.call_id}>
                        <td className="ms-mono" title={call.call_id}>{call.call_id.slice(0, 8)}</td>
                        <td>{call.purpose ? (modelCallPurposeLabels[call.purpose] ?? call.purpose) : '—'}</td>
                        <td className="ms-mono">{call.model_name || '—'}</td>
                        <td><StatusChip view={statusOf(modelCallStatusView, call.status)} /></td>
                        <td className="ms-mono">
                          {call.prompt_tokens !== null ? call.prompt_tokens.toLocaleString('zh-CN') : '未知'}
                        </td>
                        <td className="ms-mono">
                          {call.completion_tokens !== null ? call.completion_tokens.toLocaleString('zh-CN') : '未知'}
                        </td>
                        <td className="ms-mono" title={formatTime(call.created_at)}>
                          {formatClock(new Date(call.created_at))}
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )}
          </div>
        </div>
      )}
    </section>
  );
}
