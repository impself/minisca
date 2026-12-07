import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { Button, Tooltip } from 'antd';
import {
  AimOutlined,
  CompressOutlined,
  ZoomInOutlined,
  ZoomOutOutlined,
} from '@ant-design/icons';
import type { ReportCandidate } from '../api';
import { clipText } from '../format';
import type { GraphFileSpec } from './GraphFileTree';

// 图谱画布的确定性二部布局：文件列在左（含读取状态与被引用区间），
// 候选列在右，连边为水平贝塞尔曲线。不依赖力导向等随机布局，同一份
// 报告永远渲染同一张图。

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
  x: number;
  y: number;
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

export function GraphCanvas({ files, candidates, edges, selectedCandidate, selectedFile, focusFile, onSelectCandidate, onSelectFile }: {
  files: GraphFileSpec[];
  candidates: ReportCandidate[];
  edges: GraphEdgeSpec[];
  selectedCandidate: number | null;
  selectedFile: string | null;
  focusFile: { path: string; nonce: number } | null;
  onSelectCandidate: (index: number | null) => void;
  onSelectFile: (path: string | null) => void;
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
    const candsH = candidates.length * CAND_H + (candidates.length - 1) * CAND_GAP;
    const contentH = Math.max(filesH, candsH);
    const candNodes: CandNode[] = candidates.map((item, index) => ({
      index,
      title: item.title,
      location: `${item.location.path}:${item.location.start}-${item.location.end}`,
      x: PAD + FILE_W + COL_GAP,
      // 候选列在内容高度内垂直居中，短列不会顶对齐失衡。
      y: PAD + (contentH - candsH) / 2 + index * (CAND_H + CAND_GAP),
    }));
    return {
      fileNodes,
      candNodes,
      worldW: PAD * 2 + FILE_W + COL_GAP + CAND_W,
      worldH: PAD * 2 + contentH,
    };
  }, [files, candidates]);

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

  // 高亮集合：选中候选 → 其引用的文件与连边；选中文件 → 引用它的候选。
  const hotFilePaths = useMemo(() => {
    if (selectedCandidate != null) {
      return new Set(edges.filter((e) => e.candIndex === selectedCandidate).map((e) => e.filePath));
    }
    if (selectedFile != null) return new Set([selectedFile]);
    return null;
  }, [edges, selectedCandidate, selectedFile]);

  const hotCandIndexes = useMemo(() => {
    if (selectedFile != null) {
      return new Set(edges.filter((e) => e.filePath === selectedFile).map((e) => e.candIndex));
    }
    if (selectedCandidate != null) return new Set([selectedCandidate]);
    return null;
  }, [edges, selectedCandidate, selectedFile]);

  const fileDimmed = (path: string) => hotFilePaths != null && !hotFilePaths.has(path);
  const candDimmed = (index: number) => hotCandIndexes != null && !hotCandIndexes.has(index);
  const edgeHot = (edge: GraphEdgeSpec) =>
    (selectedCandidate != null && edge.candIndex === selectedCandidate)
    || (selectedFile != null && edge.filePath === selectedFile);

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
        onPointerUp={() => {
          const drag = dragRef.current;
          dragRef.current = null;
          // 点击空白处（未拖动且不在节点上）清除选中。
          if (drag && !drag.moved) {
            onSelectCandidate(null);
            onSelectFile(null);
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
            // 候选引用经读取范围校验必为已读文件，文件清单必含其节点。
            const file = layout.fileNodes[fileIndex.get(edge.filePath)!];
            const cand = layout.candNodes[edge.candIndex];
            const x1 = file.x + FILE_W;
            const y1 = file.y + file.h / 2;
            const x2 = cand.x;
            const y2 = cand.y + CAND_H / 2;
            const mx = (x1 + x2) / 2;
            return (
              <path
                key={i}
                className={`ms-gc-edge${edgeHot(edge) ? ' ms-gc-edge--hot' : ''}${edge.hasEvidence ? '' : ' ms-gc-edge--plain'}`}
                d={`M ${x2} ${y2} C ${mx} ${y2}, ${mx} ${y1}, ${x1} ${y1}`}
              >
                <title>{`${cand.location} ↔ ${edge.filePath}${edge.hasEvidence ? '' : '（无证据编号，虚线）'}`}</title>
              </path>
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
              aria-label={`候选 #C${String(cand.index + 1).padStart(2, '0')} ${cand.title}，位于 ${cand.location}`}
              className={`ms-gc-node ms-gc-cand${candDimmed(cand.index) ? ' ms-gc-dim' : ''}${selectedCandidate === cand.index ? ' ms-gc-node--sel' : ''}`}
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
              <rect className="ms-gc-strip ms-gc-strip--cand" x={cand.x} y={cand.y + 6} width={3} height={CAND_H - 12} rx={1.5} />
              <text className="ms-gc-title" x={cand.x + 12} y={cand.y + 24}>
                {clipText(cand.title, 20)}
              </text>
              <text className="ms-gc-path ms-mono" x={cand.x + 12} y={cand.y + 44}>
                {clipText(cand.location, 34)}
              </text>
              <text className="ms-gc-status" x={cand.x + 12} y={cand.y + 62}>待人工核查</text>
              <title>{cand.title}</title>
            </g>
          ))}
        </g>
      </svg>

      <div className="ms-gc-legend" aria-label="图例">
        <div className="ms-gc-legend-title">图例</div>
        <span><i className="ms-gc-strip ms-gc-strip--cand" />候选节点</span>
        <span><i className="ms-gc-strip ms-gc-strip--full" />文件 · 已读</span>
        <span><i className="ms-gc-strip ms-gc-strip--partial" />部分读取</span>
        <span><i className="ms-gc-strip ms-gc-strip--unread" />未读</span>
        <span><i className="ms-gc-strip ms-gc-strip--denied" />禁止读取</span>
        <span><i className="ms-gc-legend-line" />引用 · 有证据</span>
        <span><i className="ms-gc-legend-line ms-gc-legend-line--dash" />引用 · 无证据编号</span>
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
            className={selectedCandidate === cand.index ? 'ms-gc-mm-cand ms-gc-mm--hot' : 'ms-gc-mm-cand'}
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
