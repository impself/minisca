import type { CoverageFile } from '../../api';
import { formatRanges } from '../../format';
import { coverageRoleLabel } from '../../status';

export function coverageLine(file: CoverageFile): string {
  const role = coverageRoleLabel[file.role] ?? file.role;
  if (file.unread_reason) return `${file.path}（${role}）：${file.unread_reason}`;
  const ranges = formatRanges(file.ranges);
  const total = file.total_lines > 0
    ? `（${file.read_lines}/${file.total_lines} 行${file.partial ? '，部分读取' : ''}）`
    : '';
  return `${file.path}（${role}）：已读 ${ranges}${total}`;
}

interface CoverageTile {
  file: CoverageFile;
  x: number;
  y: number;
  w: number;
  h: number;
}

const MAP_W = 640;
const MAP_H = 128;

function coverageTiles(files: CoverageFile[]): CoverageTile[] {
  const items = files
    .map((file) => ({ file, area: Math.max(file.total_lines || file.read_lines || 12, 12) }))
    .sort((a, b) => b.area - a.area);
  const tiles: CoverageTile[] = [];
  const place = (list: typeof items, x: number, y: number, w: number, h: number) => {
    if (list.length === 0 || w < 1 || h < 1) return;
    if (list.length === 1) {
      tiles.push({ file: list[0].file, x, y, w, h });
      return;
    }
    const total = list.reduce((sum, item) => sum + item.area, 0);
    let acc = 0;
    let split = 1;
    for (let i = 0; i < list.length - 1; i++) {
      acc += list[i].area;
      if (acc >= total / 2) {
        split = i + 1;
        break;
      }
    }
    const frac = list.slice(0, split).reduce((sum, item) => sum + item.area, 0) / total;
    if (w >= h) {
      const head = w * frac;
      place(list.slice(0, split), x, y, head, h);
      place(list.slice(split), x + head, y, w - head, h);
    } else {
      const head = h * frac;
      place(list.slice(0, split), x, y, w, head);
      place(list.slice(split), x, y + head, w, h - head);
    }
  };
  place(items, 0, 0, MAP_W, MAP_H);
  return tiles;
}

function tileClass(file: CoverageFile): string {
  if (file.role === 'denied') return 'ms-cov-denied';
  if (file.unread_reason) return 'ms-cov-unread';
  return file.partial ? 'ms-cov-partial' : 'ms-cov-full';
}

export function CoverageMap({ files, candidatePaths }: { files: CoverageFile[]; candidatePaths: Set<string> }) {
  const tiles = coverageTiles(files);
  const readCount = files.filter((f) => !f.unread_reason).length;
  return (
    <svg
      className="ms-coverage-map"
      viewBox={`0 0 ${MAP_W} ${MAP_H}`}
      role="img"
      aria-label={`覆盖分布概览：共 ${files.length} 个文件，已读 ${readCount} 个`}
    >
      {tiles.map((tile) => (
        <g key={tile.file.path}>
          <rect
            className={tileClass(tile.file)}
            x={tile.x}
            y={tile.y}
            width={tile.w}
            height={tile.h}
          />
          {candidatePaths.has(tile.file.path) && tile.w >= 10 && tile.h >= 10 && (
            <circle
              className="ms-cov-candidate"
              cx={tile.x + tile.w - 5}
              cy={tile.y + 5}
              r={2.5}
            />
          )}
          <title>{`${tile.file.path} — ${coverageLine(tile.file)}${candidatePaths.has(tile.file.path) ? '；存在问题' : ''}`}</title>
        </g>
      ))}
    </svg>
  );
}
