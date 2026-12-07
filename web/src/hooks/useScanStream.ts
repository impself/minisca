import { useEffect, useRef, useState } from 'react';
import type { Dispatch, SetStateAction } from 'react';
import type { ScanDetail } from '../api';
import { subscribeScanEvents, type EventConnStatus, type LiveThinkingMsg, type ScanEventMsg } from '../events';
import { formatRoundAction, parseRoundActions, type RoundAction } from '../components/roundEvent';
import type { CodeInspectionTarget } from '../components/ReportView';

// 运行中的实时进度：模型流期间显示思考文本或正文接收量，Agent 执行工具时显示当前动作。
export interface LiveRunStatus {
  runId: string;
  text: string;
  // 模型流是否仍在进行；结束后保留文本，直到下一次模型请求或运行终态。
  streaming: boolean;
  contentBytes: number;
  tool: RoundAction | null;
}

// 标题、加载文字与空正文提示由同一份进度推导，优先级：工具执行 → 正文接收 → 思考 → 等待。
export function liveProgressView(live: LiveRunStatus): { label: string; busyLabel?: string; emptyText: string } {
  if (live.tool) {
    return { label: `正在${formatRoundAction(live.tool)}…`, busyLabel: '执行中', emptyText: '模型未返回思考过程。' };
  }
  const received = live.contentBytes.toLocaleString('zh-CN');
  if (live.streaming && live.contentBytes > 0) {
    return { label: `正在生成回复 · 已接收 ${received} 字节`, emptyText: '该模型未返回思考过程，正文接收中…' };
  }
  if (live.streaming && live.text.trim()) {
    return { label: `模型思考中… · ${live.text.trim().length} 字`, emptyText: '' };
  }
  if (live.streaming) {
    return { label: '正在等待模型输出…', emptyText: '部分模型不返回思考过程，正文到达后会显示接收进度。' };
  }
  return { label: '正在整理分析结果…', busyLabel: '处理中', emptyText: '该模型未返回思考过程。' };
}

// 订阅一次扫描的 SSE 事件流：保存全部事件、实时思考进度、连接状态与
// 「有新进度」提示；终态事件触发重取报告，并复位其他状态组的会话内残留。
export function useScanStream({
  detail,
  refreshRef,
  setInspectTarget,
  setCanvasMaximized,
  setExpandedRuns,
  setStoppingRunId,
  setPausingRunId,
  setRestoredComposerOptions,
}: {
  detail: ScanDetail | null;
  refreshRef: { current: () => void };
  setInspectTarget: Dispatch<SetStateAction<CodeInspectionTarget | null>>;
  setCanvasMaximized: Dispatch<SetStateAction<boolean>>;
  setExpandedRuns: Dispatch<SetStateAction<Record<string, boolean>>>;
  setStoppingRunId: Dispatch<SetStateAction<string | null>>;
  setPausingRunId: Dispatch<SetStateAction<string | null>>;
  setRestoredComposerOptions: Dispatch<SetStateAction<{ seq: number; carryContext?: boolean } | null>>;
}) {
  const [streamEvents, setStreamEvents] = useState<ScanEventMsg[]>([]);
  const [liveThinking, setLiveThinking] = useState<LiveRunStatus | null>(null);
  const [conn, setConn] = useState<EventConnStatus | null>(null);
  const [hasNewProgress, setHasNewProgress] = useState(false);
  const scrollRef = useRef<HTMLDivElement>(null);
  const stickToBottom = useRef(true);
  const scanId = detail?.id;
  const terminalSeen = useRef(new Set<number>());

  // 切换会话时重置局部检视目标与滚动位置
  useEffect(() => {
    setInspectTarget(null);
    setCanvasMaximized(false);
    setHasNewProgress(false);
    stickToBottom.current = true;
  }, [detail?.id]);

  useEffect(() => {
    const element = scrollRef.current;
    if (!element) return;
    if (stickToBottom.current) {
      const raf = window.requestAnimationFrame(() => {
        if (scrollRef.current && stickToBottom.current) {
          scrollRef.current.scrollTop = scrollRef.current.scrollHeight;
        }
      });
      return () => window.cancelAnimationFrame(raf);
    } else if (streamEvents.length > 0) {
      setHasNewProgress(true);
    }
  }, [detail, streamEvents.length, liveThinking?.text]);

  useEffect(() => {
    if (!scanId) return;
    terminalSeen.current.clear();
    setStreamEvents([]);
    setLiveThinking(null);
    setExpandedRuns({});
    setStoppingRunId(null);
    setPausingRunId(null);
    setRestoredComposerOptions(null);
    setConn(null);

    // 高频流式增量（delta/contentBytes）按帧合并后统一写入状态，
    // 避免模型每秒推送数十个 chunk 触发整页高频重渲染与同步回流。
    let rafId: number | null = null;
    let pendingRunId = '';
    let pendingDelta = '';
    let pendingBytes: number | undefined;
    const flushBufferedThinking = () => {
      if (rafId !== null) {
        window.cancelAnimationFrame(rafId);
        rafId = null;
      }
      if (!pendingRunId || (!pendingDelta && pendingBytes === undefined)) return;
      const runId = pendingRunId;
      const delta = pendingDelta;
      const bytes = pendingBytes;
      pendingRunId = '';
      pendingDelta = '';
      pendingBytes = undefined;
      setLiveThinking((current) => {
        if (delta) {
          return {
            runId,
            text: (current && current.runId === runId ? current.text : '') + delta,
            streaming: true,
            contentBytes: bytes ?? (current && current.runId === runId ? current.contentBytes : 0),
            tool: null,
          };
        }
        return current && current.runId === runId && bytes !== undefined
          ? { ...current, contentBytes: bytes }
          : current;
      });
    };
    const clearBufferedThinking = () => {
      if (rafId !== null) {
        window.cancelAnimationFrame(rafId);
        rafId = null;
      }
      pendingRunId = '';
      pendingDelta = '';
      pendingBytes = undefined;
    };

    const handleThinking = (msg: LiveThinkingMsg) => {
      const [tool] = msg.tool ? parseRoundActions({ actions: [msg.tool] }) : [];
      if (msg.done) {
        flushBufferedThinking();
        setLiveThinking((current) => (
          current && current.runId === msg.runId ? { ...current, streaming: false } : current
        ));
        return;
      }
      if (msg.toolDone) {
        flushBufferedThinking();
        // 工具已返回：立即清掉提示，等待下一次模型请求重建进度。只作用于
        // 同一运行，避免误清其他运行的实时状态。
        setLiveThinking((current) => (
          current && current.runId === msg.runId && current.tool ? { ...current, tool: null } : current
        ));
        return;
      }
      if (msg.reset) {
        clearBufferedThinking();
        setLiveThinking({
          runId: msg.runId,
          text: msg.delta ?? '',
          streaming: !tool,
          contentBytes: msg.contentBytes ?? 0,
          tool: tool ?? null,
        });
        return;
      }
      if (tool) {
        flushBufferedThinking();
        // 模型调用已结束、Agent 开始执行工具：保留上一段思考文本，进度切到当前动作。
        setLiveThinking((current) => ({
          runId: msg.runId,
          text: current && current.runId === msg.runId ? current.text : '',
          streaming: false,
          contentBytes: 0,
          tool,
        }));
        return;
      }
      if (msg.delta || msg.contentBytes !== undefined) {
        if (pendingRunId && pendingRunId !== msg.runId) {
          flushBufferedThinking();
        }
        pendingRunId = msg.runId;
        if (msg.delta) pendingDelta += msg.delta;
        if (msg.contentBytes !== undefined) pendingBytes = msg.contentBytes;
        if (rafId === null) {
          rafId = window.requestAnimationFrame(flushBufferedThinking);
        }
      }
    };
    const close = subscribeScanEvents(
      scanId,
      (event) => {
        setStreamEvents((current) =>
          current.some((item) => item.seq === event.seq)
            ? current
            : [...current, event].sort((a, b) => a.seq - b.seq),
        );
        if (['run.paused', 'run.finished', 'run.failed'].includes(event.type)) {
          clearBufferedThinking();
          // 终态按运行编号对号：历史回放里旧运行的终态事件不得清掉
          // 进行中（或恢复中的同一）运行的实时进度。
          const evRun = typeof event.payload.run_id === 'string' ? event.payload.run_id : undefined;
          setLiveThinking((current) => (
            current && (evRun === undefined || current.runId === evRun) ? null : current
          ));
          // 暂停请求已生效（或运行先结束）：同一个运行恢复后要能再次暂停。
          setPausingRunId((p) => (p === null || evRun === undefined || p === evRun ? null : p));
        }
        if (
          ['import.completed', 'import.failed', 'scan.failed', 'run.paused', 'run.resumed', 'run.finished', 'run.failed'].includes(event.type) &&
          !terminalSeen.current.has(event.seq)
        ) {
          terminalSeen.current.add(event.seq);
          refreshRef.current();
        }
      },
      setConn,
      handleThinking,
    );
    return () => {
      clearBufferedThinking();
      close();
    };
  }, [scanId]);

  return { streamEvents, liveThinking, setLiveThinking, conn, hasNewProgress, setHasNewProgress, scrollRef, stickToBottom };
}
