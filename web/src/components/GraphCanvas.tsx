import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { Button, Tooltip } from 'antd';
import {
  AimOutlined,
  CompressOutlined,
  ZoomInOutlined,
  ZoomOutOutlined,
} from '@ant-design/icons';
import type { CandidateAnnotation, ReportCandidate } from '../api';
import { clipText } from '../format';
import type { GraphFileSpec } from './GraphFileTree';
import {
  resolveCandidateGraphStatus,
  type CandidateGraphStatus,
  type ValidAttackChain,
} from './graphModel';

// 图谱画布的确定性二部布局：文件列在左（含读取状态与被引用区间），
// 候选列在右，连边为水平贝塞尔曲线；组合攻击链在候选列右侧以有向弧线呈现。
// 不依赖力导向等随机布局，同一份报告永远渲染同一张图。

const FILE_W = 300;
const CAND_W = 280;
const COL_GAP = 190;
const PAD = 32;
const FILE_GAP = 14;
const CAND_GAP = 18;
const CAND_H = 76;
const MINIMAP_W = 152;
const MINIMAP_H = 96;
// 自适应时内容让开左上角面板开关与左下角缩放控件，避免节点被浮层压住。
const SAFE_LEFT = 52;
const SAFE_TOP = 76;
// 图例与缩略图只在画布宽于 620px 时显示（见 workbench.css 的容器查询），显示时右侧同样让位。
const LEGEND_MIN_W = 620;
const SAFE_RIGHT = 180;

export interface GraphEdgeSpec {
  candIndex: number;
  filePath: string;
  hasEvidence: boolean;
}

interface FileNode extends GraphFileSpec {
  x: number;
  y: number;
  h: number;
}

interface CandNode {
  index: number;
  title: string;
  location: string;
  status: CandidateGraphStatus;
  x: number;
  y: number;
}

interface ChainArc {
  chainIndex: number;
  chainTitle: string;
  severity: ValidAttackChain['chain']['severity'];
  from: number;
  to: number;
  step: number;
  pathD: string;
  midX: number;
  midY: number;
  badgeText: string;
}

interface ViewState {
  x: number;
  y: number;
  k: number;
}

const clamp = (v: number, lo: number, hi: number) => Math.min(hi, Math.max(lo, v));

const stateStrip: Record<GraphFileSpec['state'], string> = {
  full: 'ms-gc-strip--full',
  partial: 'ms-gc-strip--partial',
  unread: 'ms-gc-strip--unread',
  denied: 'ms-gc-strip--denied',
  unknown: 'ms-gc-strip--unknown',
};

export function GraphCanvas({
  files,
  candidates,
  edges,
  annotations,
  attackChains = [],
  selectedCandidate,
  selectedFile,
  selectedChain = null,
  focusFile,
  onSelectCandidate,
  onSelectFile,
  onSelectChain,
}: {
  files: GraphFileSpec[];
  candidates: ReportCandidate[];
  edges: GraphEdgeSpec[];
  annotations?: Record<string, CandidateAnnotation>;
  attackChains?: ValidAttackChain[];
  selectedCandidate: number | null;
  selectedFile: string | null;
  selectedChain?: number | null;
  focusFile: { path: string; nonce: number } | null;
  onSelectCandidate: (index: number | null) => void;
  onSelectFile: (path: string | null) => void;
  onSelectChain?: (chainIndex: number | null) => void;
}) {
  const wrapRef = useRef<HTMLDivElement>(null);
  const svgRef = useRef<SVGSVGElement>(null);
  const sizeRef = useRef({ w: 0, h: 0 });
  const [view, setView] = useState<ViewState>({ x: 0, y: 0, k: 1 });
  const dragRef = useRef<{ px: number; py: number; moved: boolean } | null>(null);
  // 用户手动平移/缩放后，容器尺寸变化不再自动重适配，避免覆盖用户视角。
  const touchedRef = useRef(false);

  const layout = useMemo(() => {
    const fileNodes: FileNode[] = [];
    let cursor = PAD;
    for (const file of files) {
      const rows = Math.min(file.ranges.length || 1, 4);
      const h = 46 + (rows - 1) * 15;
      fileNodes.push({ ...file, x: PAD, y: cursor, h });
      cursor += h + FILE_GAP;
    }
    const filesH = Math.max(cursor - FILE_GAP - PAD, 0);
    const candsH = candidates.length * CAND_H + Math.max(candidates.length - 1, 0) * CAND_GAP;
    const contentH = Math.max(filesH, candsH);
    const candNodes: CandNode[] = candidates.map((item, index) => ({
      index,
      title: item.title,
      location: `${item.location.path}:${item.location.start}-${item.location.end}`,
      status: resolveCandidateGraphStatus(item, annotations?.[`candidate:${index}`]),
      x: PAD + FILE_W + COL_GAP,
      // 候选列在内容高度内垂直居中，短列不会顶对齐失衡。
      y: PAD + (contentH - candsH) / 2 + index * (CAND_H + CAND_GAP),
    }));

    const chainArcs: ChainArc[] = [];
    let maxArcExtend = 0;
    const multiChains = attackChains.filter((c) => c.hops.length > 0).length > 1;
    attackChains.forEach((vc, order) => {
      vc.hops.forEach((hop) => {
        const fromNode = candNodes[hop.from];
        const toNode = candNodes[hop.to];
        if (!fromNode || !toNode) return;
        const rightX = fromNode.x + CAND_W;
        const laneShift = (order % 3 - 1) * 5;
        const y1 = fromNode.y + CAND_H / 2 + laneShift;
        const y2 = toNode.y + CAND_H / 2 + laneShift;
        const span = Math.abs(hop.to - hop.from);
        const arcOffset = 52 + Math.min(span, 5) * 22 + (order % 4) * 26;
        const cx = rightX + arcOffset;
        const midX = rightX + arcOffset * 0.75;
        const midY = (y1 + y2) / 2;
        if (arcOffset > maxArcExtend) maxArcExtend = arcOffset;
        chainArcs.push({
          chainIndex: vc.chainIndex,
          chainTitle: vc.chain.title,
          severity: vc.chain.severity,
          from: hop.from,
          to: hop.to,
          step: hop.step,
          pathD: `M ${rightX} ${y1} C ${cx} ${y1}, ${cx} ${y2}, ${rightX + 3} ${y2}`,
          midX,
          midY,
          badgeText: multiChains ? `L${order + 1}·${hop.step}` : `${hop.step}`,
        });
      });
    });

    const chainRailW = maxArcExtend > 0 ? maxArcExtend + 28 : 0;
    return {
      fileNodes,
      candNodes,
      chainArcs,
      worldW: PAD * 2 + FILE_W + COL_GAP + CAND_W + chainRailW,
      worldH: PAD * 2 + contentH,
    };
  }, [files, candidates, annotations, attackChains]);

  const fileIndex = useMemo(() => {
    const map = new Map<string, number>();
    layout.fileNodes.forEach((node, i) => map.set(node.path, i));
    return map;
  }, [layout]);

  const fit = useCallback(() => {
    const { w, h } = sizeRef.current;
    if (!w || !h) return;
    touchedRef.current = false;
    const safeRight = w > LEGEND_MIN_W ? SAFE_RIGHT : 0;
    const availW = w - SAFE_LEFT - safeRight;
    const k = clamp(Math.min(availW / layout.worldW, (h - SAFE_TOP) / layout.worldH) * 0.96, 0.2, 1.4);
    setView({
      k,
      x: SAFE_LEFT + (availW - layout.worldW * k) / 2,
      y: SAFE_TOP + (h - SAFE_TOP - layout.worldH * k) / 2,
    });
  }, [layout]);

  const reset = useCallback(() => {
    const { w, h } = sizeRef.current;
    touchedRef.current = true;
    setView({ k: 1, x: (w - layout.worldW) / 2, y: (h - layout.worldH) / 2 });
  }, [layout]);

  useLayoutEffect(() => {
    const element = wrapRef.current;
    if (!element) return;
    const measure = () => {
      sizeRef.current = { w: element.clientWidth, h: element.clientHeight };
    };
    measure();
    fit();
    const observer = new ResizeObserver(() => {
      measure();
      if (!touchedRef.current) fit();
    });
    observer.observe(element);
    return () => observer.disconnect();
  }, [fit]);

  // 文件树点击文件 → 视口居中到该节点（保持当前缩放）。
  useEffect(() => {
    if (!focusFile) return;
    const node = layout.fileNodes.find((f) => f.path === focusFile.path);
    const { w, h } = sizeRef.current;
    if (!node || !w || !h) return;
    touchedRef.current = true;
    setView((current) => ({
      ...current,
      x: w / 2 - (node.x + FILE_W / 2) * current.k,
      y: h / 2 - (node.y + node.h / 2) * current.k,
    }));
  }, [focusFile, layout]);

  // 滚轮缩放围绕光标；wheel 必须非被动监听才能阻止页面滚动。
  useEffect(() => {
    const svg = svgRef.current;
    if (!svg) return;
    const onWheel = (event: WheelEvent) => {
      event.preventDefault();
      touchedRef.current = true;
      const rect = svg.getBoundingClientRect();
      const px = event.clientX - rect.left;
      const py = event.clientY - rect.top;
      setView((current) => {
        const k = clamp(current.k * Math.exp(-event.deltaY * 0.0016), 0.2, 3);
        return {
          k,
          x: px - ((px - current.x) / current.k) * k,
          y: py - ((py - current.y) / current.k) * k,
        };
      });
    };
    svg.addEventListener('wheel', onWheel, { passive: false });
    return () => svg.removeEventListener('wheel', onWheel);
  }, []);

  const zoomBy = (factor: number) => {
    const { w, h } = sizeRef.current;
    touchedRef.current = true;
    setView((current) => {
      const k = clamp(current.k * factor, 0.2, 3);
      return {
        k,
        x: w / 2 - ((w / 2 - current.x) / current.k) * k,
        y: h / 2 - ((h / 2 - current.y) / current.k) * k,
      };
    });
  };

  const activeChainObj = useMemo(
    () => (selectedChain != null ? attackChains.find((c) => c.chainIndex === selectedChain) ?? null : null),
    [attackChains, selectedChain],
  );

  // 高亮集合：选中攻击链 → 链上候选及关联文件；选中候选 → 其引用文件；选中文件 → 引用它的候选。
  const hotCandIndexes = useMemo(() => {
    if (selectedCandidate != null) return new Set([selectedCandidate]);
    if (activeChainObj) return new Set(activeChainObj.validIndices);
    if (selectedFile != null) {
      return new Set(edges.filter((e) => e.filePath === selectedFile).map((e) => e.candIndex));
    }
    return null;
  }, [edges, selectedCandidate, selectedFile, activeChainObj]);

  const hotFilePaths = useMemo(() => {
    if (selectedCandidate != null) {
      return new Set(edges.filter((e) => e.candIndex === selectedCandidate).map((e) => e.filePath));
    }
    if (activeChainObj) {
      const chainCands = new Set(activeChainObj.validIndices);
      return new Set(edges.filter((e) => chainCands.has(e.candIndex)).map((e) => e.filePath));
    }
    if (selectedFile != null) return new Set([selectedFile]);
    return null;
  }, [edges, selectedCandidate, selectedFile, activeChainObj]);

  const fileDimmed = (path: string) => hotFilePaths != null && !hotFilePaths.has(path);
  const candDimmed = (index: number) => hotCandIndexes != null && !hotCandIndexes.has(index);
  const edgeHot = (edge: GraphEdgeSpec) =>
    (selectedCandidate != null && edge.candIndex === selectedCandidate)
    || (activeChainObj != null && selectedCandidate == null && activeChainObj.validIndices.includes(edge.candIndex))
    || (selectedFile != null && edge.filePath === selectedFile);
  const arcHot = (arc: ChainArc) =>
    selectedChain === arc.chainIndex
    || (selectedChain == null && selectedCandidate != null && (arc.from === selectedCandidate || arc.to === selectedCandidate));
  const arcDimmed = (arc: ChainArc) =>
    (selectedChain != null && selectedChain !== arc.chainIndex)
    || (selectedChain == null && hotCandIndexes != null && !hotCandIndexes.has(arc.from) && !hotCandIndexes.has(arc.to));

  const minimapScale = Math.min(MINIMAP_W / layout.worldW, MINIMAP_H / layout.worldH);
  const onMinimapPointer = (event: React.PointerEvent<SVGSVGElement>) => {
    const rect = event.currentTarget.getBoundingClientRect();
    const wx = (event.clientX - rect.left) / minimapScale;
    const wy = (event.clientY - rect.top) / minimapScale;
    const { w, h } = sizeRef.current;
    touchedRef.current = true;
    setView((current) => ({ ...current, x: w / 2 - wx * current.k, y: h / 2 - wy * current.k }));
  };

  return (
    <div className="ms-gc" ref={wrapRef}>
      <svg
        ref={svgRef}
        className="ms-gc-svg"
        onPointerDown={(event) => {
          dragRef.current = { px: event.clientX, py: event.clientY, moved: false };
        }}
        onPointerMove={(event) => {
          const drag = dragRef.current;
          if (!drag) return;
          const dx = event.clientX - drag.px;
          const dy = event.clientY - drag.py;
          if (!drag.moved && Math.abs(dx) + Math.abs(dy) > 3) drag.moved = true;
          if (!drag.moved) return;
          drag.px = event.clientX;
          drag.py = event.clientY;
          touchedRef.current = true;
          setView((current) => ({ ...current, x: current.x + dx, y: current.y + dy }));
        }}
        onPointerUp={(event) => {
          const drag = dragRef.current;
          dragRef.current = null;
          // 仅点击空白背景（未拖动且不在节点或攻击链弧线上）才清除选中，避免 pointerup 早于 click 冲掉选中态。
          if (drag && !drag.moved) {
            const hitInteractive = event.target instanceof Element
              && Boolean(event.target.closest('.ms-gc-node, .ms-gc-chain-group'));
            if (!hitInteractive) {
              onSelectCandidate(null);
              onSelectFile(null);
              onSelectChain?.(null);
            }
          }
        }}
        onPointerLeave={() => {
          dragRef.current = null;
        }}
        role="application"
        aria-label="候选与证据引用图谱"
      >
        <defs>
          <pattern id="ms-gc-dots" width="24" height="24" patternUnits="userSpaceOnUse">
            <circle cx="1.5" cy="1.5" r="1" fill="var(--ms-dot-grid)" />
          </pattern>
          <marker
            id="ms-gc-chain-arrow"
            viewBox="0 0 10 10"
            refX="8"
            refY="5"
            markerWidth="6"
            markerHeight="6"
            orient="auto-start-reverse"
          >
            <path d="M 0 1.5 L 8.5 5 L 0 8.5 z" className="ms-gc-chain-arrow" />
          </marker>
          <marker
            id="ms-gc-chain-arrow-hot"
            viewBox="0 0 10 10"
            refX="8"
            refY="5"
            markerWidth="7"
            markerHeight="7"
            orient="auto-start-reverse"
          >
            <path d="M 0 1.5 L 8.5 5 L 0 8.5 z" className="ms-gc-chain-arrow--hot" />
          </marker>
        </defs>
        <rect className="ms-gc-bg" width="100%" height="100%" />
        <g transform={`translate(${view.x},${view.y}) scale(${view.k})`}>
          <rect
            x={-1600}
            y={-1000}
            width={layout.worldW + 3200}
            height={layout.worldH + 2000}
            fill="url(#ms-gc-dots)"
          />
          {edges.map((edge, i) => {
            const fi = fileIndex.get(edge.filePath);
            if (fi === undefined) return null;
            const file = layout.fileNodes[fi];
            const cand = layout.candNodes[edge.candIndex];
            if (!file || !cand) return null;
            const x1 = file.x + FILE_W;
            const y1 = file.y + file.h / 2;
            const x2 = cand.x;
            const y2 = cand.y + CAND_H / 2;
            const mx = (x1 + x2) / 2;
            const hot = edgeHot(edge);
            const dim = hotCandIndexes != null && !hot;
            return (
              <path
                key={i}
                className={[
                  'ms-gc-edge',
                  hot ? 'ms-gc-edge--hot' : '',
                  dim ? 'ms-gc-dim' : '',
                  edge.hasEvidence ? '' : 'ms-gc-edge--plain',
                ].filter(Boolean).join(' ')}
                d={`M ${x2} ${y2} C ${mx} ${y2}, ${mx} ${y1}, ${x1} ${y1}`}
              >
                <title>{`${cand.location} ↔ ${edge.filePath}${edge.hasEvidence ? '' : '（无证据编号，虚线）'}`}</title>
              </path>
            );
          })}
          {layout.chainArcs.map((arc, i) => {
            const hot = arcHot(arc);
            const dim = arcDimmed(arc);
            const badgeW = Math.max(20, arc.badgeText.length * 7 + 8);
            return (
              <g
                key={`${arc.chainIndex}:${arc.step}:${i}`}
                role="button"
                tabIndex={0}
                aria-label={`组合攻击链 ${arc.chainTitle} 第 ${arc.step} 步：#C${String(arc.from + 1).padStart(2, '0')} 到 #C${String(arc.to + 1).padStart(2, '0')}`}
                className={`ms-gc-chain-group${hot ? ' ms-gc-chain-group--hot' : ''}${dim ? ' ms-gc-dim' : ''}`}
                onClick={(event) => {
                  event.stopPropagation();
                  onSelectChain?.(selectedChain === arc.chainIndex ? null : arc.chainIndex);
                }}
                onKeyDown={(event) => {
                  if (event.key === 'Enter' || event.key === ' ') {
                    event.preventDefault();
                    event.stopPropagation();
                    onSelectChain?.(selectedChain === arc.chainIndex ? null : arc.chainIndex);
                  }
                }}
              >
                <path
                  className={`ms-gc-chain-arc${hot ? ' ms-gc-chain-arc--hot' : ''}`}
                  d={arc.pathD}
                  markerEnd={hot ? 'url(#ms-gc-chain-arrow-hot)' : 'url(#ms-gc-chain-arrow)'}
                />
                <rect
                  className={`ms-gc-chain-badge${hot ? ' ms-gc-chain-badge--hot' : ''}`}
                  x={arc.midX - badgeW / 2}
                  y={arc.midY - 9}
                  width={badgeW}
                  height={18}
                  rx={9}
                />
                <text
                  className={`ms-gc-chain-step ms-mono${hot ? ' ms-gc-chain-step--hot' : ''}`}
                  x={arc.midX}
                  y={arc.midY + 3.5}
                >
                  {arc.badgeText}
                </text>
                <title>{`组合攻击链：${arc.chainTitle}（第 ${arc.step} 步：#${arc.from + 1} → #${arc.to + 1}）`}</title>
              </g>
            );
          })}
          {layout.fileNodes.map((file) => (
            <g
              key={file.path}
              role="button"
              tabIndex={0}
              aria-pressed={selectedFile === file.path}
              aria-label={`文件 ${file.path}${file.candidateCount > 0 ? `，${file.candidateCount} 条候选` : ''}`}
              className={`ms-gc-node${fileDimmed(file.path) ? ' ms-gc-dim' : ''}${selectedFile === file.path ? ' ms-gc-node--sel' : ''}`}
              onClick={(event) => {
                event.stopPropagation();
                onSelectFile(selectedFile === file.path ? null : file.path);
              }}
              onKeyDown={(event) => {
                if (event.key === 'Enter' || event.key === ' ') {
                  event.preventDefault();
                  event.stopPropagation();
                  onSelectFile(selectedFile === file.path ? null : file.path);
                }
              }}
            >
              <rect x={file.x} y={file.y} width={FILE_W} height={file.h} rx={8} />
              <rect className={`ms-gc-strip ${stateStrip[file.state]}`} x={file.x} y={file.y + 6} width={3} height={file.h - 12} rx={1.5} />
              <text className="ms-gc-path ms-mono" x={file.x + 12} y={file.y + 19}>
                {clipText(file.path, 40)}
              </text>
              {file.state !== 'unknown' && file.ranges.length > 0 && (
                <text className="ms-gc-ranges ms-mono" x={file.x + 12} y={file.y + 34}>
                  {clipText(file.ranges.map(([s, e]) => `${s}-${e}`).join('、'), 44)}
                  {file.ranges.length > 4 ? ` +${file.ranges.length - 4}` : ''}
                </text>
              )}
              {file.candidateCount > 0 && (
                <text className="ms-gc-flag ms-mono" x={file.x + FILE_W - 10} y={file.y + 19}>
                  {file.candidateCount}
                </text>
              )}
              <title>{`${file.path}${file.totalLines > 0 ? `（${file.readLines}/${file.totalLines} 行）` : ''}`}</title>
            </g>
          ))}
          {layout.candNodes.map((cand) => (
            <g
              key={cand.index}
              role="button"
              tabIndex={0}
              aria-pressed={selectedCandidate === cand.index}
              aria-label={`候选 #C${String(cand.index + 1).padStart(2, '0')} ${cand.title}，${cand.status.detail}，位于 ${cand.location}`}
              className={[
                'ms-gc-node',
                'ms-gc-cand',
                cand.status.isFalsePositive ? 'ms-gc-cand--fp' : '',
                candDimmed(cand.index) ? 'ms-gc-dim' : '',
                selectedCandidate === cand.index ? 'ms-gc-node--sel' : '',
              ].filter(Boolean).join(' ')}
              onClick={(event) => {
                event.stopPropagation();
                onSelectCandidate(selectedCandidate === cand.index ? null : cand.index);
              }}
              onKeyDown={(event) => {
                if (event.key === 'Enter' || event.key === ' ') {
                  event.preventDefault();
                  event.stopPropagation();
                  onSelectCandidate(selectedCandidate === cand.index ? null : cand.index);
                }
              }}
            >
              <rect x={cand.x} y={cand.y} width={CAND_W} height={CAND_H} rx={8} />
              <rect
                className={`ms-gc-strip ${cand.status.stripClass}`}
                x={cand.x}
                y={cand.y + 6}
                width={3}
                height={CAND_H - 12}
                rx={1.5}
              />
              <text className="ms-gc-title" x={cand.x + 12} y={cand.y + 24}>
                {`#${String(cand.index + 1).padStart(2, '0')} ${clipText(cand.title, 18)}`}
              </text>
              <text className="ms-gc-path ms-mono" x={cand.x + 12} y={cand.y + 44}>
                {clipText(cand.location, 34)}
              </text>
              <text className={`ms-gc-status ${cand.status.statusClass}`} x={cand.x + 12} y={cand.y + 62}>
                {cand.status.label}
              </text>
              <title>{`#${String(cand.index + 1).padStart(2, '0')} ${cand.title}（${cand.status.detail}）`}</title>
            </g>
          ))}
        </g>
      </svg>

      <div className="ms-gc-legend" aria-label="图例">
        <div className="ms-gc-legend-title">图例</div>
        <span><i className="ms-gc-strip ms-gc-strip--confirmed" />确认 / 双重确认</span>
        <span><i className="ms-gc-strip ms-gc-strip--disputed" />复核分歧 / 证据不足</span>
        <span><i className="ms-gc-strip ms-gc-strip--fp" />人工标误报</span>
        <span><i className="ms-gc-strip ms-gc-strip--full" />文件 · 已读</span>
        <span><i className="ms-gc-strip ms-gc-strip--partial" />部分读取</span>
        <span><i className="ms-gc-strip ms-gc-strip--unread" />未读 / 禁读</span>
        <span><i className="ms-gc-legend-line" />引用 · 有证据</span>
        <span><i className="ms-gc-legend-line ms-gc-legend-line--dash" />引用 · 无证据编号</span>
        {layout.chainArcs.length > 0 && (
          <span><i className="ms-gc-legend-line ms-gc-legend-line--chain" />组合攻击链</span>
        )}
      </div>

      <div className="ms-gc-controls">
        <Tooltip title="放大">
          <Button type="text" size="small" icon={<ZoomInOutlined />} onClick={() => zoomBy(1.25)} aria-label="放大" />
        </Tooltip>
        <Tooltip title="缩小">
          <Button type="text" size="small" icon={<ZoomOutOutlined />} onClick={() => zoomBy(0.8)} aria-label="缩小" />
        </Tooltip>
        <Tooltip title="自适应">
          <Button type="text" size="small" icon={<CompressOutlined />} onClick={fit} aria-label="自适应画布" />
        </Tooltip>
        <Tooltip title="重置">
          <Button type="text" size="small" icon={<AimOutlined />} onClick={reset} aria-label="重置视图" />
        </Tooltip>
      </div>

      <svg
        className="ms-gc-minimap"
        viewBox={`0 0 ${MINIMAP_W} ${MINIMAP_H}`}
        role="img"
        aria-label="图谱缩略图"
        onPointerDown={onMinimapPointer}
      >
        <rect
          className="ms-gc-mm-view"
          x={(0 - view.x / view.k) * minimapScale}
          y={(0 - view.y / view.k) * minimapScale}
          width={(sizeRef.current.w / view.k) * minimapScale}
          height={(sizeRef.current.h / view.k) * minimapScale}
        />
        {layout.candNodes.map((cand) => (
          <rect
            key={cand.index}
            className={
              selectedCandidate === cand.index || (activeChainObj?.validIndices.includes(cand.index))
                ? 'ms-gc-mm-cand ms-gc-mm--hot'
                : 'ms-gc-mm-cand'
            }
            x={cand.x * minimapScale}
            y={cand.y * minimapScale}
            width={CAND_W * minimapScale}
            height={CAND_H * minimapScale}
          />
        ))}
        {layout.fileNodes.map((file) => (
          <rect
            key={file.path}
            className="ms-gc-mm-file"
            x={file.x * minimapScale}
            y={file.y * minimapScale}
            width={FILE_W * minimapScale}
            height={file.h * minimapScale}
          />
        ))}
      </svg>
    </div>
  );
}
