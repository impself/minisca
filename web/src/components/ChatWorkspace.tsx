import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { Alert, App as AntApp, Button, Segmented, Spin, Tabs, Tooltip } from 'antd';
import {
  BranchesOutlined,
  CheckCircleOutlined,
  CloseCircleOutlined,
  CodeOutlined,
  DatabaseOutlined,
  DiffOutlined,
  FileSearchOutlined,
  FileTextOutlined,
  FileZipOutlined,
  FullscreenExitOutlined,
  FullscreenOutlined,
  LoadingOutlined,
  MessageOutlined,
  PauseCircleOutlined,
  SafetyCertificateOutlined,
  SearchOutlined,
  ThunderboltOutlined,
  VerticalAlignBottomOutlined,
} from '@ant-design/icons';
import { Bubble } from '@ant-design/x';
import { BusinessReviewDialog } from './BusinessReviewDialog';
import { BusinessRuleList } from './BusinessRuleList';
import { Composer } from './Composer';
import { ScopeSelector, type Scope } from './ScopeSelector';
import { formatClock, formatTime, shortTime } from '../format';
import { presetIcon } from '../presets';
import {
  ApiError,
  cancelRun,
  controlScanFlow,
  createSampleScan,
  getRecommendedSkills,
  listSkills,
  listTools,
  pauseRun,
  resumeRun,
  startRun,
  stopPausedRun,
  type Project,
  type RunControlState,
  type ScanDetail,
  type ScanItem,
  type ScanRun,
  type Skill,
  type SkillRecommendations,
  type StageTiming,
  type ToolInfo,
  type WorkEdge,
  type WorkItem,
} from '../api';
import { CopyButton } from './CopyButton';
import type { CodeInspectionTarget } from './ReportView';
import { ReportSwitcher, SnapshotBrowserPane, type ReportTab } from './ReportSwitcher';
import { ExecutionTimeline } from './ExecutionTimeline';
import { MsLoader } from './MsLoader';
import { ReasoningBlock } from './ReasoningBlock';
import { createAgentSession, sendAgentMessage } from '../agentApi';
import { subscribeScanEvents, type EventConnStatus, type LiveThinkingMsg, type ScanEventMsg } from '../events';
import { type QueuedFollowUp } from '../followUpQueue';
import type { PromptTemplate } from '../promptTemplates';
import { runStateKey, runStatusView, scanEventView } from '../status';
import type { SendKey } from './SettingsPanel';

export interface CarriedDraft {
  scanId: string;
  prompt: string;
  skillIds: string[];
}

interface ChatWorkspaceProps {
  detail: ScanDetail | null;
  detailError: string | null;
  loading: boolean;
  sendKey: SendKey;
  promptTemplates: PromptTemplate[];
  scope: Scope;
  onScopeChange: (scope: Scope) => void;
  projects: Project[];
  readyScans?: ScanItem[];
  onSelectScan?: (scanId: string) => void;
  selectedRunId: string | null;
  onSelectRunId: (runId: string | null) => void;
  canvasOpen: boolean;
  onCanvasOpenChange: (open: boolean) => void;
  canvasTab: ReportTab;
  onCanvasTabChange: (tab: ReportTab) => void;
  /** 顶栏外部入口要求显示右栏画布时递增（用于窄屏从「分析过程」切至画布）。 */
  canvasFocusSignal?: number;
  carriedDraft?: CarriedDraft | null;
  onConsumeCarriedDraft?: () => void;
  onSubmitted: (scanId: string, carry?: { prompt: string; skillIds: string[] }) => void;
  /** 合一工作台：纯文本首发创建通用对话后回调（App 切换到该会话）。 */
  onAgentSubmitted: (id: string) => void;
  onNewScan: () => void;
  onRefreshDetail: () => void;
  onRefreshScans?: () => void;
  onOpenTools?: () => void;
  queuedFollowUps?: QueuedFollowUp[];
  dispatchingQueueId?: string;
  onEnqueueFollowUp?: (scanId: string, item: Omit<QueuedFollowUp, 'id' | 'idempotencyKey'>) => void;
  onRemoveQueuedFollowUp?: (scanId: string, itemId: string) => void;
  onRetryQueuedFollowUp?: (scanId: string, itemId: string) => void;
  onClearQueuedFollowUps?: (scanId: string) => void;
}

const importStatusText = {
  importing: '源码导入中',
  ready: '代码快照',
  failed: '源码导入失败',
} as const;

const roundStatusLabels: Record<string, string> = {
  ok: '进行中',
  denied: '已中止',
  format_error: '输出异常',
  concluded: '已完成',
  rounds_exhausted: '已达轮次上限',
};

const roundRoleLabels: Record<string, string> = {
  planner: '规划',
  worker: '调查',
  verifier: '独立复核',
};

const roundErrorLabels: Record<string, string> = {
  send_failed: '网络发送异常，本次调用结果未知',
  budget_exhausted: '已达到本次运行的调用或 Token 预算上限',
  user_paused: '已请求暂停，本次模型请求未发送',
  model_unavailable: '模型服务暂不可用',
  no_grant: '当前模式未授权调用模型',
};

interface RoundAction {
  tool: string;
  path?: string;
  start?: number;
  end?: number;
  query?: string;
  prefix?: string;
  symbol?: string;
}

function formatRoundAction(act: RoundAction): string {
  if (act.tool === 'symbols') {
    return act.symbol ? `查符号 ${act.symbol}` : (act.path ? `查符号 ${act.path}` : '结构导航');
  }
  if (act.tool === 'semgrep') {
    return act.path ? `Semgrep 扫描 ${act.path}` : 'Semgrep 扫描';
  }
  if (act.tool === 'tree') {
    return act.prefix ? `浏览目录 ${act.prefix}` : '浏览目录';
  }
  if (act.tool === 'search') {
    return act.query ? `搜索 "${act.query}"` : '搜索源码';
  }
  if (act.path) {
    return `${act.tool} ${act.path}`;
  }
  return act.tool;
}

function parseRoundActions(payload: Record<string, unknown>): RoundAction[] {
  if (!Array.isArray(payload.actions)) return [];
  const actions: RoundAction[] = [];
  for (const item of payload.actions) {
    if (typeof item !== 'object' || item === null) continue;
    const act = item as Record<string, unknown>;
    if (typeof act.tool !== 'string') continue;
    actions.push({
      tool: act.tool,
      path: typeof act.path === 'string' ? act.path : undefined,
      start: typeof act.start === 'number' ? act.start : undefined,
      end: typeof act.end === 'number' ? act.end : undefined,
      query: typeof act.query === 'string' ? act.query : (typeof act.needle === 'string' ? act.needle : undefined),
      prefix: typeof act.prefix === 'string' ? act.prefix : undefined,
      symbol: typeof act.symbol === 'string' ? act.symbol : undefined,
    });
  }
  return actions;
}

// 运行中的实时进度：模型流期间显示思考文本或正文接收量，Agent 执行工具时显示当前动作。
interface LiveRunStatus {
  runId: string;
  text: string;
  // 模型流是否仍在进行；结束后保留文本，直到下一次模型请求或运行终态。
  streaming: boolean;
  contentBytes: number;
  tool: RoundAction | null;
}

// 标题、加载文字与空正文提示由同一份进度推导，优先级：工具执行 → 正文接收 → 思考 → 等待。
function liveProgressView(live: LiveRunStatus): { label: string; busyLabel?: string; emptyText: string } {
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

export function ChatWorkspace({
  detail,
  detailError,
  loading,
  sendKey,
  promptTemplates,
  scope,
  onScopeChange,
  projects,
  readyScans = [],
  onSelectScan,
  selectedRunId,
  onSelectRunId,
  canvasOpen,
  onCanvasOpenChange,
  canvasTab,
  onCanvasTabChange,
  canvasFocusSignal = 0,
  carriedDraft,
  onConsumeCarriedDraft,
  onSubmitted,
  onAgentSubmitted,
  onNewScan,
  onRefreshDetail,
  onRefreshScans,
  onOpenTools,
  queuedFollowUps = [],
  dispatchingQueueId,
  onEnqueueFollowUp,
  onRemoveQueuedFollowUp,
  onRetryQueuedFollowUp,
  onClearQueuedFollowUps,
}: ChatWorkspaceProps) {
  const { message } = AntApp.useApp();
  const [prompt, setPrompt] = useState('');
  const [selectedSkillIds, setSelectedSkillIds] = useState<string[]>([]);
  const [importEvents, setImportEvents] = useState<ScanEventMsg[]>([]);
  const [liveThinking, setLiveThinking] = useState<LiveRunStatus | null>(null);
  const [expandedRuns, setExpandedRuns] = useState<Record<string, boolean>>({});
  const [businessReviewOpen, setBusinessReviewOpen] = useState(false);
  const [stoppingRunId, setStoppingRunId] = useState<string | null>(null);
  // 已受理暂停请求、等待当前轮次结束的运行。
  const [pausingRunId, setPausingRunId] = useState<string | null>(null);
  const [conn, setConn] = useState<EventConnStatus | null>(null);
  const [hasNewProgress, setHasNewProgress] = useState(false);
  const [focusSignal, setFocusSignal] = useState(0);
  const [restoredComposerOptions, setRestoredComposerOptions] = useState<{
    seq: number;
    carryContext?: boolean;
  } | null>(null);

  // 品牌入场动画只在该浏览器首次访问时播放；减动效偏好直接呈现静态字标。
  const [brandIntro] = useState<'play' | 'static'>(() => {
    if (window.matchMedia('(prefers-reduced-motion: reduce)').matches) return 'static';
    if (localStorage.getItem('ms-brand-intro-played')) return 'static';
    localStorage.setItem('ms-brand-intro-played', '1');
    return 'play';
  });

  // 双栏协同工作台状态：左栏宽度可拖拽，右栏支持最大化专注模式，窄屏支持快捷切换。
  const [leftWidth, setLeftWidth] = useState<number>(() => {
    const saved = Number(localStorage.getItem('ms-workbench-left-w'));
    return Number.isFinite(saved) && saved >= 340 && saved <= 660 ? saved : 440;
  });
  const [canvasMaximized, setCanvasMaximized] = useState(false);
  const [inspectTarget, setInspectTarget] = useState<CodeInspectionTarget | null>(null);
  const [compactPane, setCompactPane] = useState<'stream' | 'canvas'>('stream');
  const [compactMode, setCompactMode] = useState(() => matchMedia('(max-width: 1120px)').matches);
  const lastCanvasFocusSignal = useRef(canvasFocusSignal);

  useEffect(() => {
    if (canvasFocusSignal !== lastCanvasFocusSignal.current) {
      lastCanvasFocusSignal.current = canvasFocusSignal;
      setCompactPane('canvas');
    }
  }, [canvasFocusSignal]);

  const scrollRef = useRef<HTMLDivElement>(null);
  const stickToBottom = useRef(true);
  const refreshRef = useRef(onRefreshDetail);
  refreshRef.current = onRefreshDetail;

  useEffect(() => {
    const media = window.matchMedia('(max-width: 1120px)');
    const onChange = (event: MediaQueryListEvent) => setCompactMode(event.matches);
    media.addEventListener('change', onChange);
    return () => media.removeEventListener('change', onChange);
  }, []);

  // 接收跨会话转入的草稿（如从欢迎页带重点打开已有样例快照）
  useEffect(() => {
    if (detail && carriedDraft && carriedDraft.scanId === detail.id) {
      if (carriedDraft.prompt) setPrompt(carriedDraft.prompt);
      if (carriedDraft.skillIds.length > 0) setSelectedSkillIds(carriedDraft.skillIds);
      setFocusSignal((n) => n + 1);
      onConsumeCarriedDraft?.();
    }
  }, [detail, carriedDraft, onConsumeCarriedDraft]);

  // 切换会话时重置局部检视目标与滚动位置
  useEffect(() => {
    setInspectTarget(null);
    setCanvasMaximized(false);
    setHasNewProgress(false);
    stickToBottom.current = true;
  }, [detail?.id]);

  // 合一工作台的纯文本首发：创建通用会话（按当前范围挂项目）并发送首条消息。
  const submitAgentFirstMessage = async (text: string) => {
    const session = await createAgentSession(scope === 'personal' ? undefined : scope);
    await sendAgentMessage(session.id, text, crypto.randomUUID());
    onAgentSubmitted(session.id);
  };

  const hasThread = Boolean(detail);

  const handleScroll = () => {
    const element = scrollRef.current;
    if (!element) return;
    const nearBottom = element.scrollHeight - element.scrollTop - element.clientHeight < 48;
    stickToBottom.current = nearBottom;
    if (nearBottom) setHasNewProgress(false);
  };

  const scrollToBottom = () => {
    const element = scrollRef.current;
    if (!element) return;
    element.scrollTop = element.scrollHeight;
    stickToBottom.current = true;
    setHasNewProgress(false);
  };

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
    } else if (importEvents.length > 0) {
      setHasNewProgress(true);
    }
  }, [detail, importEvents.length, liveThinking?.text]);

  const scanId = detail?.id;
  const terminalSeen = useRef(new Set<number>());
  useEffect(() => {
    if (!scanId) return;
    terminalSeen.current.clear();
    setImportEvents([]);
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
        setImportEvents((current) =>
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

  // 续审幂等键与提交内容绑定：内容不变的重试（网络失败后重发、双击）
  // 复用原键取回原运行；每次成功的提交后清空签名，之后即使同文字再发送
  // 也换新键，按新的明确提交执行（换技能、失败后重发同理）。
  const followUpIdemKey = useRef(crypto.randomUUID());
  const followUpSignature = useRef<string | null>(null);
  const submitFollowUp = async (focus: string, skillIds: string[], carryContext = false) => {
    if (!detail) return;
    const signature = JSON.stringify([detail.id, focus, skillIds, carryContext]);
    if (followUpSignature.current !== signature) {
      followUpIdemKey.current = crypto.randomUUID();
      followUpSignature.current = signature;
    }
    await startRun(detail.id, focus, followUpIdemKey.current, skillIds, carryContext);
    followUpSignature.current = null;
    onSelectRunId(null);
    onRefreshDetail();
  };

  const toggleSkill = (id: string) => {
    setSelectedSkillIds((current) => {
      if (current.includes(id)) return current.filter((item) => item !== id);
      if (current.length >= 3) return current;
      return [...current, id];
    });
  };

  const demoSamples = [
    { name: 'dropnote', label: 'dropnote', lang: 'Go', desc: '文本片段分享服务' },
    { name: 'logdigest', label: 'logdigest', lang: 'Python', desc: '访问日志摘要工具' },
    { name: 'tokenvault', label: 'tokenvault', lang: 'Java', desc: '令牌保险箱' },
  ];
  const [sampleLoading, setSampleLoading] = useState<string | null>(null);
  const [sampleError, setSampleError] = useState<string | null>(null);
  const [hasAttachment, setHasAttachment] = useState(false);
  const [hasScopeDraft, setHasScopeDraft] = useState(false);

  const submitSample = async (name: string) => {
    if (sampleLoading) return;
    setSampleLoading(name);
    setSampleError(null);
    const draftPrompt = prompt.trim();
    const draftSkills = [...selectedSkillIds];
    try {
      const result = await createSampleScan(name, draftPrompt);
      setPrompt('');
      if (result.conflict) {
        onSubmitted(result.scanId, { prompt: draftPrompt, skillIds: draftSkills });
        return;
      }
      onSubmitted(result.scanId);
    } catch (err) {
      setSampleError(err instanceof ApiError ? err.message : '样例导入失败，请重试');
    } finally {
      setSampleLoading(null);
    }
  };

  const [skills, setSkills] = useState<Skill[]>([]);
  const [skillRefreshTick, setSkillRefreshTick] = useState(0);
  const [recommended, setRecommended] = useState<SkillRecommendations | null>(null);
  const [toolsInfo, setToolsInfo] = useState<ToolInfo[]>([]);
  useEffect(() => {
    let cancelled = false;
    listSkills()
      .then((list) => {
        if (!cancelled) setSkills(list);
      })
      .catch(() => {
        // 技能库加载失败只影响快捷卡片，输入区仍可手写需求。
      });
    return () => {
      cancelled = true;
    };
  }, [skillRefreshTick]);

  useEffect(() => {
    let cancelled = false;
    listTools()
      .then((list) => {
        if (!cancelled) setToolsInfo(list);
      })
      .catch(() => {
        // 工具目录读取失败时隐藏状态条即可，不影响核心会话。
      });
    return () => {
      cancelled = true;
    };
  }, []);

  // 快照就绪后只读提取语言与框架标签并匹配推荐技能，严禁自动加入已选技能列表。
  const readyScanId = detail?.import_status === 'ready' ? detail.id : null;
  useEffect(() => {
    if (!readyScanId) {
      setRecommended(null);
      return;
    }
    let cancelled = false;
    getRecommendedSkills(readyScanId)
      .then((res) => {
        if (!cancelled) setRecommended(res);
      })
      .catch(() => {
        if (!cancelled) setRecommended(null);
      });
    return () => {
      cancelled = true;
    };
  }, [readyScanId, skillRefreshTick]);

  const semgrepTool = toolsInfo.find((item) => item.name === 'semgrep');
  const symbolsTool = toolsInfo.find((item) => item.name === 'symbols');
  const semgrepVer = typeof semgrepTool?.limits.engine_version === 'string' ? semgrepTool.limits.engine_version : '';
  const semgrepRuleCount = typeof semgrepTool?.limits.rule_count === 'number' ? semgrepTool.limits.rule_count : 0;
  const semgrepSummary = !semgrepTool
    ? ''
    : semgrepTool.status === 'available'
      ? `Semgrep ${semgrepVer ? `v${semgrepVer}` : 'CLI'} · ${semgrepRuleCount} 条规则`
      : `Semgrep 未就绪（${semgrepRuleCount} 条规则）`;

  // 公开样例按默认范围执行：已附加本地 ZIP、正在导入或填写了范围草稿时禁用。
  // 范围草稿（分析对象/禁止读取）只随 ZIP 提交生效，样例入口会静默忽略它。
  const sampleDisabled = hasAttachment || sampleLoading !== null || hasScopeDraft;
  const runningRun = detail?.runs.find((run) => run.status === 'running') ?? null;
  const runningIsScanFlow = Boolean(runningRun && runningRun.work_items.length > 0);
  const runInProgress = Boolean(runningRun);
  const pausedRun = detail?.runs.find((run) => run.status === 'paused') ?? null;
  const composerBlocked = !detail
    ? undefined
    : detail.import_status !== 'ready'
      ? '源码尚未就绪，暂不能补充重点'
      : pausedRun
        ? pausedRun.work_items.length > 0
          ? '当前审查已暂停，请先在右侧选择继续执行或取消运行'
          : pausedRun.pause_reason === 'user_paused'
            ? '当前审查已暂停，请先在右侧选择继续或结束'
            : '当前审查因预算上限暂停，请先在右侧选择继续或结束'
        : undefined;

  // ScanFlow 运行的工作项状态在 Worker 进程间推进，不逐项写入 SSE；仅在当前查看
  // 进行中的 ScanFlow 运行且页面可见时做只读刷新，非 ScanFlow 或已结束运行零轮询。
  useEffect(() => {
    if (!runningIsScanFlow) return;
    const timer = window.setInterval(() => {
      if (document.visibilityState === 'visible') {
        refreshRef.current();
      }
    }, 3000);
    return () => window.clearInterval(timer);
  }, [runningIsScanFlow, scanId]);

  const handleCancelRunning = async (run: ScanRun) => {
    if (!detail || stoppingRunId) return;
    setStoppingRunId(run.id);
    try {
      if (run.work_items.length > 0) {
        await controlScanFlow(detail.id, {
          run_id: run.id,
          generation: run.generation,
          action: 'cancel',
        });
      } else {
        await cancelRun(detail.id, run.id);
      }
      setLiveThinking(null);
      onRefreshDetail();
      onRefreshScans?.();
    } catch (err) {
      if (err instanceof ApiError && err.message) {
        message.error(err.message);
      }
      onRefreshDetail();
    } finally {
      setStoppingRunId(null);
    }
  };

  const handlePauseRunning = async (run: ScanRun) => {
    if (!detail || pausingRunId) return;
    setPausingRunId(run.id);
    try {
      if (run.work_items.length > 0) {
        await controlScanFlow(detail.id, {
          run_id: run.id,
          generation: run.generation,
          action: 'pause',
        });
        setPausingRunId(null);
        onRefreshDetail();
        onRefreshScans?.();
        return;
      }
      await pauseRun(detail.id, run.id);
    } catch (err) {
      if (err instanceof ApiError && err.message) {
        message.error(err.message);
      }
      setPausingRunId(null);
      onRefreshDetail();
    }
  };

  const handleComposerFollowUp = async (focus: string, skillIds: string[], carryContext = false) => {
    if (!detail) return;
    if ((runInProgress || queuedFollowUps.length > 0) && onEnqueueFollowUp) {
      onEnqueueFollowUp(detail.id, { focus, skillIds: [...skillIds], carryContext });
      return;
    }
    await submitFollowUp(focus, skillIds, carryContext);
  };

  const handleInspectFileFromStream = (path: string, start?: number, end?: number) => {
    setInspectTarget({ path, start, end });
    onCanvasOpenChange(true);
    onCanvasTabChange('code');
    if (compactMode) setCompactPane('canvas');
  };

  const handlePrefillFollowUp = useCallback((text: string) => {
    setPrompt(text);
    setFocusSignal((n) => n + 1);
    setCanvasMaximized(false);
    if (compactMode) setCompactPane('stream');
  }, [compactMode]);

  const handleToggleCanvasMaximize = useCallback(() => {
    setCanvasMaximized((v) => !v);
  }, []);

  const handleOpenBusinessReview = useCallback(() => {
    setBusinessReviewOpen(true);
  }, []);

  // 分栏拖拽调宽
  const startResize = (event: React.MouseEvent<HTMLDivElement>) => {
    event.preventDefault();
    const startX = event.clientX;
    const startWidth = leftWidth;
    const onMove = (moveEvent: MouseEvent) => {
      const next = Math.min(660, Math.max(340, startWidth + (moveEvent.clientX - startX)));
      setLeftWidth(next);
    };
    const onUp = (upEvent: MouseEvent) => {
      const next = Math.min(660, Math.max(340, startWidth + (upEvent.clientX - startX)));
      localStorage.setItem('ms-workbench-left-w', String(next));
      document.removeEventListener('mousemove', onMove);
      document.removeEventListener('mouseup', onUp);
    };
    document.addEventListener('mousemove', onMove);
    document.addEventListener('mouseup', onUp);
  };

  if (loading || (detailError && !detail)) {
    return (
      <div className="ms-chat-state">
        {loading ? (
          <><Spin indicator={<LoadingOutlined spin />} /><p>正在读取会话与快照信息…</p></>
        ) : (
          <>
            <Alert type="error" showIcon message="无法打开会话" description={detailError} />
            <Button onClick={onRefreshDetail}>重试</Button>
            <Button onClick={onNewScan}>返回新审查</Button>
          </>
        )}
      </div>
    );
  }

  // ── 欢迎态：快照优先发起台 ────────────────────────
  if (!hasThread || !detail) {
    return (
      <div className="ms-chat ms-chat--welcome">
        <div className="ms-chat-messages">
          <div className="ms-chat-column">
            <div className="ms-welcome">
              <div className={`ms-agent-card${brandIntro === 'play' ? ' ms-intro-play' : ''}`}>
                <span className="ms-agent-card-avatar">
                  {brandIntro === 'play' && (
                    <svg className="ms-intro-ring" viewBox="0 0 48 48" aria-hidden="true">
                      <defs>
                        <linearGradient id="ms-intro-grad" x1="0" y1="0" x2="1" y2="1">
                          <stop offset="0" stopColor="var(--ms-accent-hover)" />
                          <stop offset="1" stopColor="var(--ms-accent)" />
                        </linearGradient>
                      </defs>
                      <circle
                        className="ms-intro-ring-arc"
                        cx="24"
                        cy="24"
                        r="21"
                        fill="none"
                        stroke="url(#ms-intro-grad)"
                        strokeWidth="2.5"
                        strokeLinecap="round"
                        pathLength={100}
                      />
                    </svg>
                  )}
                  <SafetyCertificateOutlined />
                </span>
                <h1>代码安全审查</h1>
                <p>上传 ZIP 代码包开始分析，每条结论都可直接对照源码</p>
              </div>
              <ScopeSelector
                value={scope}
                onChange={onScopeChange}
                projects={projects}
              />
              <div className="ms-starter-grid">
                {skills.map((item) => (
                  <button
                    type="button"
                    className={`ms-starter${selectedSkillIds.includes(item.id) ? ' ms-starter--active' : ''}`}
                    key={item.id}
                    aria-pressed={selectedSkillIds.includes(item.id)}
                    title={item.instructions}
                    onClick={() => toggleSkill(item.id)}
                  >
                    <span className="ms-starter-title">{presetIcon(item.icon_key)}{item.title}</span>
                    <span className="ms-starter-desc">{item.description}</span>
                  </button>
                ))}
              </div>
              <div className="ms-sample-row">
                <span className="ms-sample-label">示例项目：</span>
                {demoSamples.map((item) => (
                  <Tooltip key={item.name} title={hasScopeDraft
                    ? '已填写范围限定，请上传 ZIP 提交'
                    : hasAttachment ? '请先移除已选中的 ZIP' : item.desc}>
                    <button
                      type="button"
                      className="ms-sample-chip"
                      disabled={sampleDisabled}
                      onClick={() => void submitSample(item.name)}
                    >
                      {sampleLoading === item.name ? '导入中…' : item.label}
                      <span className="ms-sample-lang ms-mono">{item.lang}</span>
                    </button>
                  </Tooltip>
                ))}
              </div>
              {readyScans.length > 0 && onSelectScan && (
                <div className="ms-sample-row">
                  <span className="ms-sample-label">最近代码包：</span>
                  {readyScans.slice(0, 4).map((scan) => (
                    <button
                      key={scan.id}
                      type="button"
                      className="ms-sample-chip"
                      onClick={() => onSelectScan(scan.id)}
                    >
                      <DatabaseOutlined />
                      <span className="ms-sample-scan-label">{scan.goal || '默认全量审查'}</span>
                      <span className="ms-sample-lang ms-mono">{scan.id.slice(0, 8)}</span>
                    </button>
                  ))}
                </div>
              )}
              {semgrepTool && (
                <div className="ms-engine-strip">
                  <button
                    type="button"
                    className="ms-engine-chip"
                    onClick={() => onOpenTools?.()}
                    title="点击查看本地分析引擎与完整 Semgrep 规则清单"
                  >
                    <span className={`ms-engine-dot${semgrepTool.status === 'available' ? ' is-ready' : ''}`} />
                    <span>{semgrepSummary}</span>
                    {symbolsTool?.status === 'available' && <span className="ms-engine-sep">· Tree-sitter AST</span>}
                    <span className="ms-engine-link">查看规则清单 →</span>
                  </button>
                </div>
              )}
              {sampleError && <p className="ms-sample-error" role="alert">{sampleError}</p>}
            </div>
          </div>
        </div>
        <div className="ms-chat-input-area">
          <div className="ms-chat-column">
            <Composer
              skills={skills}
              promptTemplates={promptTemplates}
              selectedSkillIds={selectedSkillIds}
              onSkillChange={setSelectedSkillIds}
              prompt={prompt}
              onPromptChange={setPrompt}
              onSubmitted={onSubmitted}
              baseScans={readyScans}
              onAttachmentChange={setHasAttachment}
              onScopeDraftChange={setHasScopeDraft}
              allowAttachment
              locked={sampleLoading !== null}
              sendKey={sendKey}
              scopeProjectId={scope === 'personal' ? undefined : scope}
              onTextSubmit={submitAgentFirstMessage}
              focusSignal={focusSignal}
            />
          </div>
        </div>
      </div>
    );
  }

  // ── 会话态：双栏协同审查工作台 ──────────────────
  const goalText = detail.goal.trim() ? detail.goal : '全面安全审查（默认全量）';
  const diffSummary = detail.diff_summary;
  const affectedEntrypointsStatus = diffSummary?.affected_entrypoints_status;
  const selectedRun = detail.runs.find((run) => run.id === selectedRunId) ?? detail.runs[0];
  const hasTechnicalReport = detail.runs.some((run) => run.status === 'completed' && !run.business_context);
  const businessReviewBlocked = runInProgress || Boolean(pausedRun) || Boolean(dispatchingQueueId);
  const chronologicalRuns = [...detail.runs].reverse();
  const canShowCanvas = detail.import_status === 'ready' && canvasOpen;
  const showLeftPane = !canvasMaximized && (!compactMode || !canShowCanvas || compactPane === 'stream');
  const showRightPane = canShowCanvas && (!compactMode || compactPane === 'canvas');

  const activeRunNumber = selectedRun
    ? detail.runs.length - detail.runs.findIndex((r) => r.id === selectedRun.id)
    : 0;

  const runIdSet = new Set(chronologicalRuns.map((r) => r.id));
  const scanLevelEvents: ScanEventMsg[] = [];
  const eventsByRunId = new Map<string, ScanEventMsg[]>();
  for (const ev of importEvents) {
    const rid = typeof ev.payload.run_id === 'string' ? ev.payload.run_id : '';
    if (rid && runIdSet.has(rid)) {
      const list = eventsByRunId.get(rid);
      if (list) list.push(ev);
      else eventsByRunId.set(rid, [ev]);
    } else {
      scanLevelEvents.push(ev);
    }
  }

  const selectedRunEvents = selectedRun
    ? [...scanLevelEvents, ...(eventsByRunId.get(selectedRun.id) ?? [])].sort((a, b) => a.seq - b.seq)
    : scanLevelEvents;

  const renderStreamEvent = (event: ScanEventMsg) => {
    if (event.type !== 'run.round') {
      const view = scanEventView(event);
      const gen = typeof event.payload.generation === 'number' ? `第 ${event.payload.generation} 代` : '';
      return (
        <li key={event.seq} className="ms-milestone-event">
          <span className="ms-mono ms-event-seq">#{event.seq}</span>
          <span className={`ms-event-chip ms-event-chip--${view.tone}`}>
            {view.label}
          </span>
          {gen && <span className="ms-milestone-detail ms-mono">{gen}</span>}
          <time className="ms-mono" title={formatTime(event.createdAt)}>{formatClock(new Date(event.createdAt))}</time>
        </li>
      );
    }
    const payload = event.payload;
    const round = typeof payload.round === 'number' ? payload.round : '?';
    const roleKey = typeof payload.role === 'string' ? payload.role : '';
    const statusKey = typeof payload.status === 'string' ? payload.status : '';
    const note = typeof payload.note === 'string' ? payload.note : '';
    const rawErrText = typeof payload.error === 'string' ? payload.error : '';
    const errText = roundErrorLabels[rawErrText] ?? rawErrText;
    const actions = parseRoundActions(payload);
    const usage = payload.usage as { prompt_tokens?: unknown; completion_tokens?: unknown } | undefined;
    const tokStr = usage && typeof usage.prompt_tokens === 'number' && typeof usage.completion_tokens === 'number'
      ? `${usage.prompt_tokens + usage.completion_tokens} tok`
      : null;

    return (
      <li key={event.seq} className={`ms-round-card${statusKey === 'denied' || statusKey === 'format_error' ? ' ms-round-card--warn' : ''}`}>
        <div className="ms-round-card-head">
          <span className="ms-round-badge ms-mono">第 {round} 轮</span>
          {roleKey && (
            <span className="ms-chip ms-chip--info">
              {roundRoleLabels[roleKey] ?? roleKey}
            </span>
          )}
          <span className="ms-round-status">{roundStatusLabels[statusKey] ?? statusKey}</span>
          {tokStr && <span className="ms-round-tok ms-mono">{tokStr}</span>}
          <time className="ms-mono" title={formatTime(event.createdAt)}>{formatClock(new Date(event.createdAt))}</time>
        </div>
        {note && <p className="ms-round-note">{note}</p>}
        {errText && <p className="ms-round-err">{errText}</p>}
        {actions.length > 0 && (
          <div className="ms-round-actions">
            {actions.map((act, idx) => {
              if (act.tool === 'read' && act.path) {
                const rangeText = act.start !== undefined && act.end !== undefined
                  ? `:${act.start}-${act.end}`
                  : '';
                return (
                  <Tooltip key={idx} title="点击查看源码">
                    <button
                      type="button"
                      className="ms-action-chip ms-action-chip--clickable ms-mono"
                      onClick={() => handleInspectFileFromStream(act.path!, act.start, act.end)}
                    >
                      <FileTextOutlined />
                      <span>阅读 {act.path}{rangeText}</span>
                    </button>
                  </Tooltip>
                );
              }
              return (
                <span key={idx} className="ms-action-chip ms-mono">
                  {act.tool === 'search' ? <SearchOutlined /> : <FileSearchOutlined />}
                  <span>{formatRoundAction(act)}</span>
                </span>
              );
            })}
          </div>
        )}
      </li>
    );
  };

  return (
    <div className="ms-workbench">
      {hasTechnicalReport && (
        <BusinessReviewDialog
          scanId={detail.id}
          open={businessReviewOpen}
          blocked={businessReviewBlocked}
          onClose={() => setBusinessReviewOpen(false)}
          onStarted={(runId) => {
            setBusinessReviewOpen(false);
            setInspectTarget(null);
            onSelectRunId(runId);
            onCanvasOpenChange(true);
            onCanvasTabChange('list');
            if (compactMode) setCompactPane('canvas');
            onRefreshDetail();
            onRefreshScans?.();
          }}
        />
      )}
      {detailError && (
        <Alert
          type="warning"
          showIcon
          banner
          message="状态待更新"
          description={detailError}
          action={<Button size="small" onClick={onRefreshDetail}>重试</Button>}
        />
      )}
      {compactMode && canShowCanvas && (
        <div className="ms-compact-bar">
          <Segmented
            size="small"
            block
            value={compactPane}
            onChange={(val) => setCompactPane(val as 'stream' | 'canvas')}
            options={[
              { label: '分析过程', value: 'stream', icon: <MessageOutlined /> },
              { label: '审查报告', value: 'canvas', icon: <CodeOutlined /> },
            ]}
          />
        </div>
      )}

      <div className="ms-workbench-body">
        {showLeftPane && (
          <section
            className="ms-workbench-left"
            style={!compactMode && showRightPane ? { flexBasis: `${leftWidth}px`, width: `${leftWidth}px` } : undefined}
            aria-label="分析过程"
          >
            <div className="ms-baseline-strip">
              <div className="ms-baseline-main">
                {detail.import_status === 'ready'
                  ? <CheckCircleOutlined style={{ color: 'var(--ms-success-text)' }} />
                  : detail.import_status === 'importing'
                    ? <MsLoader kind="ring" small label="导入中" />
                    : <CloseCircleOutlined style={{ color: 'var(--ms-error-text)' }} />}
                <strong>{importStatusText[detail.import_status]}</strong>
                <span className="ms-baseline-sep">·</span>
                <time className="ms-mono ms-baseline-meta" title={formatTime(detail.created_at)}>
                  {shortTime(detail.created_at)}
                </time>
                {detail.source_kind === 'git' && detail.git_commit && (
                  <Tooltip title={`${detail.git_url ?? ''}${detail.git_ref ? ` @ ${detail.git_ref}` : ''} (${detail.git_commit})`}>
                    <span className="ms-baseline-digest ms-mono">
                      <BranchesOutlined /> {detail.git_commit.slice(0, 7)}
                    </span>
                  </Tooltip>
                )}
                {detail.snapshot_digest && (
                  <Tooltip title={`代码包摘要 ${detail.snapshot_digest}`}>
                    <span className="ms-baseline-digest ms-mono">
                      #{detail.snapshot_digest.slice(0, 8)}
                      <CopyButton text={detail.snapshot_digest} label="复制摘要" />
                    </span>
                  </Tooltip>
                )}
              </div>
              {semgrepTool && (
                <button
                  type="button"
                  className="ms-baseline-engine-btn"
                  onClick={() => onOpenTools?.()}
                  title="查看已加载的 Semgrep 引擎版本与本地规则清单"
                >
                  <span className={`ms-engine-dot${semgrepTool.status === 'available' ? ' is-ready' : ''}`} />
                  <span>{semgrepSummary}</span>
                </button>
              )}
            </div>

            {detail.import_status === 'failed' && (
              <div className="ms-import-error-box">
                <div className="ms-code-block">
                  <div className="ms-code-bar">
                    <span className="ms-mono">import error</span>
                    <CopyButton text={detail.import_error ?? ''} label="复制错误信息" showLabel />
                  </div>
                  <pre className="ms-mono">{detail.import_error || '服务端未返回失败原因'}</pre>
                </div>
              </div>
            )}

            <div className="ms-stream-scroll" ref={scrollRef} onScroll={handleScroll}>
              <div className="ms-stream-inner">
                {/* 1. 用户初始提交 */}
                <div className="ms-message ms-message-user">
                  <Bubble
                    placement="end"
                    header={
                      <span className="ms-message-head">
                        <span className="ms-user-avatar">你</span>
                      </span>
                    }
                    content={
                      <div className="ms-user-content">
                        <div className="ms-message-file">
                          {detail.source_kind === 'git'
                            ? <><BranchesOutlined /> Git 仓库快照{detail.git_ref ? ` · ${detail.git_ref}` : ''}{detail.git_commit ? ` (${detail.git_commit.slice(0, 7)})` : ''}</>
                            : <><FileZipOutlined /> ZIP 源码快照</>}
                        </div>
                        <div className="ms-message-text">{goalText}</div>
                        {diffSummary && (
                          <div className="ms-diff-summary-box" role="region" aria-label="增量变更摘要">
                            <span className="ms-diff-summary-head">
                              <DiffOutlined /> 增量复审（相对 #{diffSummary.base_task_id.slice(0, 8)}）
                            </span>
                            <span className="ms-mono ms-diff-summary-counts">
                              +{diffSummary.added.length} 新增 · ~{diffSummary.modified.length} 修改 · -{diffSummary.deleted.length} 删除
                              {affectedEntrypointsStatus !== undefined || diffSummary.affected_entrypoints?.length
                                ? ` · 已识别 ${diffSummary.affected_entrypoints?.length ?? 0} 处受影响入口`
                                : ''}
                              {affectedEntrypointsStatus === 'truncated' && ' · 入口清单已截断'}
                              {affectedEntrypointsStatus === 'incomplete' && ' · 入口清单不完整'}
                              {affectedEntrypointsStatus === undefined && ' · 入口清单完整性未知'}
                            </span>
                          </div>
                        )}
                        {detail.analyze_paths.length > 0 && <p>分析对象：{detail.analyze_paths.join('、')}</p>}
                        {detail.deny_read_paths.length > 0 && <p>禁止读取：{detail.deny_read_paths.join('、')}</p>}
                      </div>
                    }
                    footer={<CopyButton text={goalText} label="复制需求" />}
                    classNames={{ content: 'ms-user-bubble', footer: 'ms-message-actions' }}
                  />
                </div>

                {/* 2. 代码导入里程碑（紧跟初始提交） */}
                {(scanLevelEvents.length > 0 || conn) && (
                  <section className="ms-stream-import-events" aria-label="代码导入记录">
                    <div className="ms-events-head">
                      <span>代码导入</span>
                      {conn && (
                        <span className={`ms-conn${conn === 'connected' ? ' ms-conn--on' : ''}`}>
                          <i />{conn === 'connected' ? '实时同步' : '连接已断开'}
                        </span>
                      )}
                    </div>
                    {scanLevelEvents.length > 0 ? (
                      <ol className="ms-round-stream">
                        {scanLevelEvents.map(renderStreamEvent)}
                      </ol>
                    ) : (
                      detail.import_status === 'importing' && (
                        <p className="ms-events-empty">
                          <MsLoader kind="sweep" label="导入中" />
                          正在等待代码导入…
                        </p>
                      )
                    )}
                  </section>
                )}

                {/* 3. 按时间顺序逐次展示每次审查与各自的分析过程 */}
                {chronologicalRuns.length === 0 ? (
                  <div className="ms-stream-notice">
                    {detail.import_status === 'importing'
                      ? <><MsLoader kind="sweep" label="导入中" /><span>正在校验并解包代码…</span></>
                      : <span>代码已导入，可在下方输入审查重点开始分析。</span>}
                  </div>
                ) : (
                  chronologicalRuns.map((run, idx) => {
                    const runNumber = idx + 1;
                    const status = runStatusView(run.status, run.control_state);
                    const stateKey = runStateKey(run.status, run.control_state);
                    const isSelected = selectedRun?.id === run.id;
                    const isRunning = run.status === 'running';
                    const workDone = run.work_items.filter((item) => item.status === 'succeeded').length;
                    const runEvents = eventsByRunId.get(run.id) ?? [];
                    const defaultOpen = isRunning || isSelected;
                    const isExpanded = expandedRuns[run.id] ?? defaultOpen;
                    // 实时进度只属于当前展示的运行；其他运行的残留进度不显示。
                    const runLive = liveThinking?.runId === run.id ? liveThinking : null;
                    const progress = runLive ? liveProgressView(runLive) : null;
                    return (
                      <div key={run.id} className="ms-run-turn">
                        {(run.focus?.trim() || run.business_context) && (
                          <div className="ms-message ms-message-user">
                            <Bubble
                              placement="end"
                              header={
                                <span className="ms-message-head">
                                  <span>{run.business_context ? '业务续审' : '补充重点'}</span>
                                  <time className="ms-mono">{formatClock(new Date(run.started_at))}</time>
                                  <span className="ms-user-avatar">你</span>
                                </span>
                              }
                              content={(
                                <>
                                  {run.focus && <div className="ms-message-text">{run.focus}</div>}
                                  {run.business_context && <BusinessRuleList rules={run.business_context.rules} />}
                                </>
                              )}
                              classNames={{ content: 'ms-user-bubble' }}
                            />
                          </div>
                        )}
                        <button
                          type="button"
                          className={`ms-run-artifact${isSelected ? ' ms-run-artifact--active' : ''}`}
                          onClick={() => {
                            if (!isSelected) setInspectTarget(null);
                            onSelectRunId(run.id);
                            onCanvasOpenChange(true);
                            if (compactMode) setCompactPane('canvas');
                          }}
                        >
                          <div className="ms-run-artifact-head">
                            <span className="ms-run-index">第 {runNumber} 次审查{run.business_context ? ' · 业务续审' : ''}</span>
                            <span className={`ms-run-status ms-run-status--${stateKey}`}>
                              {isRunning && <MsLoader kind="dots" label={status.label} />}
                              {status.label}
                            </span>
                            {run.generation > 1 && <span className="ms-run-gen ms-mono">第 {run.generation} 代</span>}
                            <time className="ms-mono">{formatClock(new Date(run.started_at))}</time>
                          </div>
                          <div className="ms-run-artifact-sub">
                            <span>
                              {run.focus?.trim()
                                ? `重点：${run.focus.trim()}`
                                : run.business_context
                                  ? `用户业务规则 ${run.business_context.rules.length} 条`
                                  : run.work_items.length > 0
                                    ? `工作项 ${workDone}/${run.work_items.length} 已完成`
                                    : '全量默认审查'}
                            </span>
                            <span className="ms-run-artifact-cta">
                              {isRunning ? '查看进度' : '查看详情'}
                            </span>
                          </div>
                        </button>

                        {(runEvents.length > 0 || isRunning) && (
                          <div className="ms-run-events-block">
                            {runEvents.length > 0 && (
                              <button
                                type="button"
                                className="ms-run-events-toggle"
                                aria-expanded={isExpanded}
                                onClick={() => setExpandedRuns((prev) => ({ ...prev, [run.id]: !isExpanded }))}
                              >
                                <span>{isExpanded ? '收起' : '展开'}分析过程（{runEvents.length} 条记录）</span>
                              </button>
                            )}
                            {isExpanded && runEvents.length > 0 && (
                              <ol className="ms-round-stream">
                                {runEvents.map(renderStreamEvent)}
                              </ol>
                            )}
                            {isRunning && (
                              <div className="ms-stream-live-thinking">
                                <ReasoningBlock
                                  reasoning={runLive?.text ?? ''}
                                  streaming={runLive ? runLive.streaming : true}
                                  defaultExpanded
                                  label={progress?.label ?? '正在等待模型输出…'}
                                  busyLabel={progress?.busyLabel}
                                  emptyText={progress?.emptyText}
                                />
                              </div>
                            )}
                          </div>
                        )}
                      </div>
                    );
                  })
                )}
              </div>

              {hasNewProgress && (
                <button type="button" className="ms-new-progress-btn" onClick={scrollToBottom}>
                  <VerticalAlignBottomOutlined /> 有新进度
                </button>
              )}
            </div>

            <div className="ms-workbench-composer">
              {queuedFollowUps.length > 0 && (
                <div className="ms-queue-bar" aria-label="待发送队列">
                  <div className="ms-queue-head">
                    <span>
                      {queuedFollowUps[0]?.error
                        ? `待发送队列（${queuedFollowUps.length}）· 队首提交被拒绝，请修改或重试`
                        : `待发送队列（${queuedFollowUps.length}）· 当前轮次结束后自动发送`}
                    </span>
                    <button
                      type="button"
                      className="ms-queue-clear"
                      disabled={queuedFollowUps.length === 1 && queuedFollowUps[0]?.id === dispatchingQueueId}
                      onClick={() => onClearQueuedFollowUps?.(detail.id)}
                    >
                      清空
                    </button>
                  </div>
                  <ol className="ms-queue-list">
                    {queuedFollowUps.map((item, idx) => {
                      const isDispatching = dispatchingQueueId === item.id;
                      return (
                        <li key={item.id} className={`ms-queue-item${item.error ? ' ms-queue-item--error' : ''}`}>
                          <div className="ms-queue-row">
                            <span className="ms-queue-idx ms-mono">#{idx + 1}</span>
                            <span className="ms-queue-text">{item.focus}</span>
                            {item.skillIds.length > 0 && (
                              <span className="ms-chip ms-chip--info">{item.skillIds.length} 技能</span>
                            )}
                            {item.error && (
                              <>
                                <button
                                  type="button"
                                  className="ms-queue-action"
                                  onClick={() => {
                                    setPrompt(item.focus);
                                    setSelectedSkillIds(item.skillIds.filter((id) => skills.some((s) => s.id === id)));
                                    setRestoredComposerOptions((prev) => ({
                                      seq: (prev?.seq ?? 0) + 1,
                                      carryContext: item.carryContext,
                                    }));
                                    onRemoveQueuedFollowUp?.(detail.id, item.id);
                                    setFocusSignal((n) => n + 1);
                                  }}
                                >
                                  填回编辑
                                </button>
                                <button
                                  type="button"
                                  className="ms-queue-action"
                                  onClick={() => onRetryQueuedFollowUp?.(detail.id, item.id)}
                                >
                                  重试
                                </button>
                              </>
                            )}
                            {isDispatching ? (
                              <span className="ms-chip ms-chip--info">发送中…</span>
                            ) : (
                              <button
                                type="button"
                                className="ms-queue-remove"
                                aria-label={`移出队列第 ${idx + 1} 条`}
                                onClick={() => onRemoveQueuedFollowUp?.(detail.id, item.id)}
                              >
                                <CloseCircleOutlined />
                              </button>
                            )}
                          </div>
                          {item.error && (
                            <p className="ms-queue-error" role="alert">
                              未能启动：{item.error}
                            </p>
                          )}
                        </li>
                      );
                    })}
                  </ol>
                </div>
              )}
              {recommended && recommended.recommendations.length > 0 && !composerBlocked && (
                <div className="ms-recommended-skills" role="region" aria-label="推荐审查技能">
                  <div className="ms-recommended-skills-head">
                    <span className="ms-recommended-skills-title">
                      <ThunderboltOutlined /> 推荐技能
                    </span>
                    {recommended.detected_tags.length > 0 && (
                      <span className="ms-recommended-tags ms-mono" title="从当前只读快照识别的技术标签">
                        识别标签：{recommended.detected_tags.join(' / ')}
                      </span>
                    )}
                  </div>
                  <div className="ms-recommended-skills-list">
                    {recommended.recommendations.slice(0, 6).map((rec) => {
                      const active = selectedSkillIds.includes(rec.skill.id);
                      const atLimit = !active && selectedSkillIds.length >= 3;
                      return (
                        <button
                          key={rec.skill.id}
                          type="button"
                          className={`ms-recommended-skill-btn${active ? ' ms-recommended-skill-btn--active' : ''}`}
                          aria-pressed={active}
                          disabled={atLimit}
                          title={rec.skill.description || rec.skill.title}
                          onClick={() => {
                            if (active) {
                              setSelectedSkillIds(selectedSkillIds.filter((id) => id !== rec.skill.id));
                            } else if (selectedSkillIds.length < 3) {
                              setSelectedSkillIds([...selectedSkillIds, rec.skill.id]);
                            }
                          }}
                        >
                          <span>{active ? '✓' : '+'} {rec.skill.title}</span>
                          <span className="ms-recommended-match ms-mono">{rec.matched_tags.join(' · ')}</span>
                        </button>
                      );
                    })}
                  </div>
                </div>
              )}
              <Composer
                skills={skills}
                promptTemplates={promptTemplates}
                selectedSkillIds={selectedSkillIds}
                onSkillChange={setSelectedSkillIds}
                prompt={prompt}
                onPromptChange={setPrompt}
                onSubmitted={onSubmitted}
                onFollowUp={detail.import_status === 'ready' ? handleComposerFollowUp : undefined}
                // 只有已经形成结论的运行才有可带入的候选与待核查事项。
                carryAvailable={hasTechnicalReport}
                allowAttachment={false}
                blockedReason={composerBlocked}
                sendKey={sendKey}
                focusSignal={focusSignal}
                restoreOptions={restoredComposerOptions}
                queueMode={runInProgress}
                onStopRunning={runningRun ? () => void handleCancelRunning(runningRun) : undefined}
                stoppingRunning={Boolean(runningRun && stoppingRunId === runningRun.id)}
                stopLabel={runningIsScanFlow ? '取消' : '停止'}
                stopTooltip={runningIsScanFlow ? '取消当前审查并终止未完成工作项' : '立即停止当前审查'}
                onPauseRunning={runningRun ? () => void handlePauseRunning(runningRun) : undefined}
                pausingRunning={Boolean(runningRun && pausingRunId === runningRun.id)}
                pauseTooltip={runningIsScanFlow
                  ? '暂停当前审查（保留已提交工作项结果，恢复时进入新代次）'
                  : '当前轮次结束后暂停并保存进度，之后可继续审查'}
              />
            </div>
          </section>
        )}

        {!compactMode && showLeftPane && showRightPane && (
          <div
            className="ms-workbench-resizer"
            role="separator"
            aria-orientation="vertical"
            aria-label="拖动调整调查流与审查画布宽度（双击重置）"
            tabIndex={0}
            onMouseDown={startResize}
            onDoubleClick={() => {
              setLeftWidth(440);
              localStorage.setItem('ms-workbench-left-w', '440');
            }}
            onKeyDown={(e) => {
              if (e.key === 'ArrowLeft') setLeftWidth((w) => Math.max(340, w - 20));
              if (e.key === 'ArrowRight') setLeftWidth((w) => Math.min(660, w + 20));
            }}
          />
        )}

        {showRightPane && (
          <section className="ms-workbench-right" aria-label="审查分诊与源码画布">
            {selectedRun?.status === 'paused' && (
              <PauseRunBanner
                key={`${selectedRun.id}:${selectedRun.generation}`}
                scanId={detail.id}
                run={selectedRun}
                onUpdated={() => {
                  onRefreshDetail();
                  onRefreshScans?.();
                }}
              />
            )}
            {selectedRun && selectedRun.status !== 'running' ? (
              <ReportSwitcher
                key={`${selectedRun.id}:${selectedRun.status}:${selectedRun.control_state}:${selectedRun.generation}`}
                scanId={detail.id}
                runId={selectedRun.id}
                goal={detail.goal}
                runs={detail.runs}
                events={selectedRunEvents}
                activeTab={canvasTab}
                onTabChange={onCanvasTabChange}
                inspectTarget={inspectTarget}
                onInspectTarget={setInspectTarget}
                maximized={canvasMaximized}
                onToggleMaximize={handleToggleCanvasMaximize}
                onPrefillFollowUp={handlePrefillFollowUp}
                onStartBusinessReview={hasTechnicalReport ? handleOpenBusinessReview : undefined}
                businessReviewBlocked={businessReviewBlocked}
                onSkillSaved={() => setSkillRefreshTick((n) => n + 1)}
              />
            ) : (
              <LiveAuditCanvas
                scanId={detail.id}
                runId={selectedRun?.id}
                goal={detail.goal}
                runNumber={activeRunNumber}
                running={Boolean(selectedRun?.status === 'running')}
                events={selectedRunEvents}
                workItems={selectedRun?.work_items ?? []}
                workEdges={selectedRun?.work_edges ?? []}
                stageTimings={selectedRun?.stage_timings ?? []}
                generation={selectedRun?.generation}
                controlState={selectedRun?.control_state}
                activeTab={canvasTab}
                onTabChange={onCanvasTabChange}
                inspectTarget={inspectTarget}
                onInspectTarget={setInspectTarget}
                maximized={canvasMaximized}
                onToggleMaximize={() => setCanvasMaximized((v) => !v)}
              />
            )}
          </section>
        )}
      </div>
    </div>
  );
}

// LiveAuditCanvas 在运行尚未产生成品报告时，提供实时快照浏览与执行时间线，保持右栏即时可用。
function LiveAuditCanvas({
  scanId,
  runId,
  goal,
  runNumber,
  running,
  events,
  workItems,
  workEdges,
  stageTimings,
  generation,
  controlState,
  activeTab,
  onTabChange,
  inspectTarget,
  onInspectTarget,
  maximized,
  onToggleMaximize,
}: {
  scanId: string;
  runId?: string;
  goal: string;
  runNumber: number;
  running: boolean;
  events: ScanEventMsg[];
  workItems: WorkItem[];
  workEdges: WorkEdge[];
  stageTimings: StageTiming[];
  generation?: number;
  controlState?: RunControlState;
  activeTab: ReportTab;
  onTabChange: (tab: ReportTab) => void;
  inspectTarget: CodeInspectionTarget | null;
  onInspectTarget: (target: CodeInspectionTarget | null) => void;
  maximized: boolean;
  onToggleMaximize: () => void;
}) {
  // 顶栏「查看代码包源码」和流内 read 动作通过上层 activeTab='code' 切到源码页；
  // 初始默认态（list）下 ScanFlow 显示时间线、本地运行显示代码浏览。
  const tab: 'code' | 'timeline' = activeTab === 'code'
    ? 'code'
    : activeTab === 'calls'
      ? 'timeline'
      : workItems.length > 0
        ? 'timeline'
        : 'code';
  const recentReadPaths = useMemo(() => {
    const set = new Set<string>();
    for (const ev of events) {
      if (ev.type !== 'run.round') continue;
      for (const act of parseRoundActions(ev.payload)) {
        if (act.tool === 'read' && act.path) set.add(act.path);
      }
    }
    return set;
  }, [events]);
  const workDone = workItems.filter((item) => item.status === 'succeeded').length;
  const timelineLabel = workItems.length > 0
    ? `Agent 分工 (${workDone}/${workItems.length} 项)`
    : 'Agent 分工';

  return (
    <div className="ms-audit-canvas">
      <div className="ms-report-topbar">
        <div className="ms-report-topbar-main">
          <span className="ms-report-goal">{goal || '全面安全审查'}</span>
          {runNumber > 0 && (
            <span className="ms-badge">第 {runNumber} 次</span>
          )}
          {generation !== undefined && (generation > 1 || workItems.length > 0) && (
            <span className="ms-badge ms-mono">第 {generation} 代</span>
          )}
        </div>
        <div className="ms-report-topbar-status">
          {running ? (
            <span className="ms-live-pill">
              <MsLoader kind="wave" label="分析中" />
              <span>
                {workItems.length > 0
                  ? `执行中（已完成 ${workDone}/${workItems.length} 项）`
                  : `分析中（已读 ${recentReadPaths.size} 文件）`}
              </span>
            </span>
          ) : (
            <span className="ms-badge">代码已就绪 · 等待开始</span>
          )}
          <Tooltip title={maximized ? '恢复双栏' : '全屏查看'}>
            <Button
              type="text"
              size="small"
              icon={maximized ? <FullscreenExitOutlined /> : <FullscreenOutlined />}
              onClick={onToggleMaximize}
              aria-label={maximized ? '恢复双栏' : '全屏查看'}
            />
          </Tooltip>
        </div>
      </div>

      <Tabs
        className="ms-report-tabs ms-canvas-tabs"
        activeKey={tab}
        onChange={(k) => onTabChange(k === 'code' ? 'code' : 'calls')}
        size="small"
        items={[
          {
            key: 'code',
            label: '代码浏览',
            children: (
              <div className="ms-canvas-code-tab">
                <SnapshotBrowserPane
                  scanId={scanId}
                  selectedPath={inspectTarget?.path}
                  highlightRange={
                    inspectTarget?.start !== undefined && inspectTarget?.end !== undefined
                      ? { start: inspectTarget.start, end: inspectTarget.end }
                      : undefined
                  }
                  onSelectPath={(path) => onInspectTarget({ path })}
                />
              </div>
            ),
          },
          {
            key: 'timeline',
            label: timelineLabel,
            children: (
              <div className="ms-canvas-scroll">
                <ExecutionTimeline
                  events={events}
                  workItems={workItems}
                  workEdges={workEdges}
                  stageTimings={stageTimings}
                  scanId={scanId}
                  runId={runId}
                  generation={generation}
                  controlState={controlState}
                  onInspectTarget={(next) => {
                    onInspectTarget(next);
                    onTabChange('code');
                  }}
                />
              </div>
            ),
          },
        ]}
      />
    </div>
  );
}

// PauseRunBanner 是暂停运行的确认条：ScanFlow 运行经控制接口按代次恢复或取消，
// 本地运行按预算或检查点继续或结束。
function PauseRunBanner({
  scanId,
  run,
  onUpdated,
}: {
  scanId: string;
  run: ScanRun;
  onUpdated: () => void;
}) {
  const isScanFlow = run.work_items.length > 0;
  const [busy, setBusy] = useState<'continue' | 'stop' | 'cancel' | null>(null);
  const [err, setErr] = useState<string | null>(null);

  const handleScanFlowAction = async (action: 'resume' | 'cancel') => {
    setErr(null);
    setBusy(action === 'resume' ? 'continue' : 'cancel');
    try {
      await controlScanFlow(scanId, {
        run_id: run.id,
        generation: run.generation,
        action,
      });
      onUpdated();
    } catch (error) {
      setErr(error instanceof ApiError ? error.message : '操作失败，请刷新后重试');
      onUpdated();
    } finally {
      setBusy(null);
    }
  };

  if (isScanFlow) {
    const doneCount = run.work_items.filter((item) => item.status === 'succeeded').length;
    return (
      <div className="ms-pause-banner" role="region" aria-label="任务暂停控制">
        <div className="ms-pause-banner-head">
          <span className="ms-pause-banner-title">
            <PauseCircleOutlined />
            已暂停（第 {run.generation} 代），已提交的工作项结果已保留
          </span>
          <span className="ms-pause-banner-meta ms-mono">
            已完成 {doneCount}/{run.work_items.length} 项
            {(run.used_calls ?? 0) > 0 ? ` · 调用 ${run.used_calls} 次` : ''}
          </span>
        </div>
        <div className="ms-pause-banner-controls">
          <div className="ms-pause-banner-actions">
            <Button
              type="primary"
              size="small"
              loading={busy === 'continue'}
              disabled={busy !== null && busy !== 'continue'}
              onClick={() => void handleScanFlowAction('resume')}
            >
              继续执行（第 {run.generation + 1} 代）
            </Button>
            <Button
              size="small"
              danger
              loading={busy === 'cancel'}
              disabled={busy !== null && busy !== 'cancel'}
              onClick={() => void handleScanFlowAction('cancel')}
            >
              取消运行
            </Button>
          </div>
        </div>
        {err && <Alert type="error" showIcon message={err} />}
      </div>
    );
  }

  const handleResume = async () => {
    setErr(null);
    setBusy('continue');
    try {
      await resumeRun(scanId, run.id);
      onUpdated();
    } catch (error) {
      setErr(error instanceof ApiError ? error.message : '恢复审查失败，请重试');
    } finally {
      setBusy(null);
    }
  };

  const handleStop = async () => {
    setErr(null);
    setBusy('stop');
    try {
      await stopPausedRun(scanId, run.id);
      onUpdated();
    } catch (error) {
      setErr(error instanceof ApiError ? error.message : '结束审查失败，请重试');
    } finally {
      setBusy(null);
    }
  };

  return (
    <div className="ms-pause-banner" role="region" aria-label="审查暂停确认">
      <div className="ms-pause-banner-head">
        <span className="ms-pause-banner-title">
          <PauseCircleOutlined />
          已暂停，审查进度已保存到检查点
        </span>
        <span className="ms-pause-banner-meta ms-mono">
          已调用 {run.used_calls ?? 0} 次 · {(run.used_tokens ?? 0).toLocaleString()} Token
        </span>
      </div>
      <div className="ms-pause-banner-controls">
        <div className="ms-pause-banner-actions">
          <Button
            type="primary"
            size="small"
            loading={busy === 'continue'}
            disabled={busy !== null && busy !== 'continue'}
            onClick={() => void handleResume()}
          >
            从断点继续审查
          </Button>
          <Button
            size="small"
            danger
            loading={busy === 'stop'}
            disabled={busy !== null && busy !== 'stop'}
            onClick={() => void handleStop()}
          >
            就此结束
          </Button>
        </div>
      </div>
      {err && <Alert type="error" showIcon message={err} />}
    </div>
  );
}
