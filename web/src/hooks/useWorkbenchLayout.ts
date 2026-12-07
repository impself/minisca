import { useEffect, useRef, useState } from 'react';
import type { CodeInspectionTarget } from '../components/ReportView';

// 左栏宽度约束与双击重置默认值。
export const WORKBENCH_LEFT_MIN = 340;
export const WORKBENCH_LEFT_MAX = 660;
export const WORKBENCH_LEFT_DEFAULT = 440;
const COMPACT_BREAKPOINT = 1120;

// 双栏协同工作台状态：左栏宽度可拖拽，右栏支持最大化专注模式，窄屏支持快捷切换。
export function useWorkbenchLayout(canvasFocusSignal: number) {
  const [leftWidth, setLeftWidth] = useState<number>(() => {
    const saved = Number(localStorage.getItem('ms-workbench-left-w'));
    return Number.isFinite(saved) && saved >= WORKBENCH_LEFT_MIN && saved <= WORKBENCH_LEFT_MAX
      ? saved
      : WORKBENCH_LEFT_DEFAULT;
  });
  const [canvasMaximized, setCanvasMaximized] = useState(false);
  const [inspectTarget, setInspectTarget] = useState<CodeInspectionTarget | null>(null);
  const [compactPane, setCompactPane] = useState<'stream' | 'canvas'>('stream');
  const [compactMode, setCompactMode] = useState(() => matchMedia(`(max-width: ${COMPACT_BREAKPOINT}px)`).matches);
  const lastCanvasFocusSignal = useRef(canvasFocusSignal);

  useEffect(() => {
    if (canvasFocusSignal !== lastCanvasFocusSignal.current) {
      lastCanvasFocusSignal.current = canvasFocusSignal;
      setCompactPane('canvas');
    }
  }, [canvasFocusSignal]);

  useEffect(() => {
    const media = window.matchMedia(`(max-width: ${COMPACT_BREAKPOINT}px)`);
    const onChange = (event: MediaQueryListEvent) => setCompactMode(event.matches);
    media.addEventListener('change', onChange);
    return () => media.removeEventListener('change', onChange);
  }, []);

  return {
    leftWidth,
    setLeftWidth,
    canvasMaximized,
    setCanvasMaximized,
    inspectTarget,
    setInspectTarget,
    compactPane,
    setCompactPane,
    compactMode,
  };
}
