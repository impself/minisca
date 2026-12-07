import type { WorkEdge, WorkItem } from '../api';
import { stageOrder } from './workItemView';

// 固定四列分层布局参数：保证 1024–2560px 与 200% 放大下文字清晰且节点互不重叠。
export const NODE_W = 192;
export const NODE_H = 80;
const COL_GAP = 48;
const ROW_GAP = 14;
const PAD_X = 16;
export const HEADER_H = 30;
const PAD_BOTTOM = 16;

export interface DagNode {
  item: WorkItem;
  col: number;
  row: number;
  x: number;
  y: number;
}

export interface DagEdge {
  key: string;
  upstreamId: string;
  downstreamId: string;
  from: DagNode;
  to: DagNode;
  d: string;
}

export function clipText(text: string, max: number): string {
  const chars = [...text];
  return chars.length > max ? `${chars.slice(0, max - 1).join('')}…` : text;
}

export function compactTokens(tokens: number): string {
  if (tokens >= 10_000) return `${(tokens / 1000).toFixed(1)}k`;
  return tokens.toLocaleString('zh-CN');
}

function compareWorkKey(a: WorkItem, b: WorkItem): number {
  const diff = a.work_key.localeCompare(b.work_key, 'en', { numeric: true });
  return diff !== 0 ? diff : a.id.localeCompare(b.id);
}

export function buildDagLayout(workItems: WorkItem[], workEdges: WorkEdge[]) {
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
