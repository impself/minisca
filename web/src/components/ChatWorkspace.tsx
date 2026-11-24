import { useEffect, useMemo, useRef, useState } from 'react';
import { Alert, Button, Input, Segmented, Spin, Tabs, Tooltip } from 'antd';
import {
  CheckCircleOutlined,
  CloseCircleOutlined,
  CodeOutlined,
  DatabaseOutlined,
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
  VerticalAlignBottomOutlined,
} from '@ant-design/icons';
import { Bubble } from '@ant-design/x';
import { Composer } from './Composer';
import { ScopeSelector, type Scope } from './ScopeSelector';
import { formatTime, runStatusView, shortTime } from '../format';
import { presetIcon } from '../presets';
import {
  ApiError,
  cancelRun,
  createSampleScan,
  listSkills,
  listTools,
  resumeRun,
  startRun,
  stopPausedRun,
  type Project,
  type RunBudgetOption,
  type ScanDetail,
  type ScanItem,
  type ScanRun,
  type Skill,
  type ToolInfo,
} from '../api';
import { CopyButton } from './CopyButton';
import type { CodeInspectionTarget } from './ReportView';
import { ReportSwitcher, SnapshotBrowserPane, type ReportTab } from './ReportSwitcher';
import { ExecutionTimeline } from './ExecutionTimeline';
import { MsLoader } from './MsLoader';
import { ReasoningBlock } from './ReasoningBlock';
import { createAgentSession, sendAgentMessage } from '../agentApi';
import { subscribeScanEvents, type EventConnStatus, type LiveThinkingMsg, type ScanEventMsg } from '../events';
import { eventTone } from '../status';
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
  carriedDraft?: CarriedDraft | null;
  onConsumeCarriedDraft?: () => void;
  onSubmitted: (scanId: string, carry?: { prompt: string; skillIds: string[] }) => void;
  /** 合一工作台：纯文本首发创建通用对话后回调（App 切换到该会话）。 */
  onAgentSubmitted: (id: string) => void;
  onNewScan: () => void;
  onRefreshDetail: () => void;
  onOpenTools?: () => void;
}

const importStatusText = {
  importing: '源码导入中',
  ready: '代码快照',
  failed: '源码导入失败',
} as const;

const eventLabels: Record<string, string> = {
  'import.started': '导入开始',
  'import.completed': '导入完成',
  'import.failed': '导入失败',
  'scan.failed': '启动审查失败',
  'run.paused': '已达预算上限，等待确认',
  'run.resumed': '已追加预算，继续审查',
  'run.finished': '审查完成',
  'run.failed': '审查中断',
};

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

const clock = (value: string | number) =>
  new Date(value).toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit', hour12: false });

export function ChatWorkspace({
  detail,
  detailError,
  loading,
  sendKey,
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
  carriedDraft,
  onConsumeCarriedDraft,
  onSubmitted,
  onAgentSubmitted,
  onNewScan,
  onRefreshDetail,
  onOpenTools,
}: ChatWorkspaceProps) {
  const [prompt, setPrompt] = useState('');
  const [selectedSkillIds, setSelectedSkillIds] = useState<string[]>([]);
  const [importEvents, setImportEvents] = useState<ScanEventMsg[]>([]);
  const [liveThinking, setLiveThinking] = useState<{ runId: string; text: string; purpose?: string } | null>(null);
  const [expandedRuns, setExpandedRuns] = useState<Record<string, boolean>>({});
  const [stoppingRunId, setStoppingRunId] = useState<string | null>(null);
  const [queuedFollowUps, setQueuedFollowUps] = useState<Array<{
    id: string;
    focus: string;
    skillIds: string[];
    budget?: RunBudgetOption;
  }>>([]);
  const drainingQueueRef = useRef(false);
  const [conn, setConn] = useState<EventConnStatus | null>(null);
  const [hasNewProgress, setHasNewProgress] = useState(false);
  const [focusSignal, setFocusSignal] = useState(0);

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
      element.scrollTop = element.scrollHeight;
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
    setQueuedFollowUps([]);
    setStoppingRunId(null);
    drainingQueueRef.current = false;
    setConn(null);
    const handleThinking = (msg: LiveThinkingMsg) => {
      if (msg.done) {
        setLiveThinking(null);
        return;
      }
      if (msg.reset) {
        setLiveThinking({ runId: msg.runId, text: msg.delta ?? '', purpose: msg.purpose });
        return;
      }
      if (msg.delta) {
        setLiveThinking((current) => ({
          runId: msg.runId,
          text: (current && current.runId === msg.runId ? current.text : '') + msg.delta,
          purpose: msg.purpose ?? current?.purpose,
        }));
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
          setLiveThinking(null);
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
    return close;
  }, [scanId]);

  // 续审幂等键与提交内容绑定：内容不变的重试（网络失败后重发、双击）
  // 复用原键取回原运行；每次成功的提交后清空签名，之后即使同文字再发送
  // 也换新键，按新的明确提交执行（换技能、失败后重发同理）。
  const followUpIdemKey = useRef(crypto.randomUUID());
  const followUpSignature = useRef<string | null>(null);
  const submitFollowUp = async (focus: string, skillIds: string[], budget?: RunBudgetOption) => {
    if (!detail) return;
    const signature = JSON.stringify([detail.id, focus, skillIds, budget?.maxCalls ?? 0, budget?.maxTokens ?? 0]);
    if (followUpSignature.current !== signature) {
      followUpIdemKey.current = crypto.randomUUID();
      followUpSignature.current = signature;
    }
    await startRun(detail.id, focus, followUpIdemKey.current, skillIds, budget);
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
  // 样例快捷入口与 ZIP 提交共用输入区的预算设置；用 ref 跟踪最新值。
  const sampleBudget = useRef<RunBudgetOption>({ maxCalls: 0, maxTokens: 0 });

  const submitSample = async (name: string) => {
    if (sampleLoading) return;
    setSampleLoading(name);
    setSampleError(null);
    const draftPrompt = prompt.trim();
    const draftSkills = [...selectedSkillIds];
    try {
      const result = await createSampleScan(name, draftPrompt, sampleBudget.current);
      setPrompt('');
      if (result.conflict) {
        // 固定提交键已绑定不同内容（换重点或换额度）：直接打开已有会话，
        // 重点与技能保留在输入框，用户按当前预算明确提交续审时新额度生效。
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
  const runInProgress = Boolean(runningRun);
  const runPaused = Boolean(detail?.runs.some((run) => run.status === 'paused'));
  const composerBlocked = !detail
    ? undefined
    : detail.import_status !== 'ready'
      ? '源码尚未就绪，暂不能补充重点'
      : runPaused
        ? '当前审查因预算上限暂停，请先在右侧选择继续或结束'
        : undefined;

  const handleCancelRunning = async (runId: string) => {
    if (!detail || stoppingRunId) return;
    setStoppingRunId(runId);
    try {
      await cancelRun(detail.id, runId);
      setLiveThinking(null);
      await onRefreshDetail();
    } catch {
      // 忽略已结束等竞态错误，刷新以同步最新状态。
      await onRefreshDetail();
    } finally {
      setStoppingRunId(null);
    }
  };

  const handleComposerFollowUp = async (focus: string, skillIds: string[], budget?: RunBudgetOption) => {
    if (runInProgress) {
      setQueuedFollowUps((prev) => [
        ...prev,
        { id: crypto.randomUUID(), focus, skillIds: [...skillIds], budget },
      ]);
      return;
    }
    await submitFollowUp(focus, skillIds, budget);
  };

  useEffect(() => {
    if (!detail || detail.import_status !== 'ready' || runInProgress || runPaused) return;
    if (queuedFollowUps.length === 0 || drainingQueueRef.current) return;
    const next = queuedFollowUps[0];
    drainingQueueRef.current = true;
    setQueuedFollowUps((prev) => prev.slice(1));
    void submitFollowUp(next.focus, next.skillIds, next.budget)
      .catch(() => {
        // 提交失败时恢复到队首，避免用户消息丢失。
        setQueuedFollowUps((prev) => [next, ...prev]);
      })
      .finally(() => {
        drainingQueueRef.current = false;
      });
  }, [detail, runInProgress, runPaused, queuedFollowUps]);

  const handleInspectFileFromStream = (path: string, start?: number, end?: number) => {
    setInspectTarget({ path, start, end });
    onCanvasOpenChange(true);
    onCanvasTabChange('code');
    if (compactMode) setCompactPane('canvas');
  };

  const handlePrefillFollowUp = (text: string) => {
    setPrompt(text);
    setFocusSignal((n) => n + 1);
    setCanvasMaximized(false);
    if (compactMode) setCompactPane('stream');
  };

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

  if (loading || detailError) {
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
              selectedSkillIds={selectedSkillIds}
              onSkillChange={setSelectedSkillIds}
              prompt={prompt}
              onPromptChange={setPrompt}
              onSubmitted={onSubmitted}
              onAttachmentChange={setHasAttachment}
              onScopeDraftChange={setHasScopeDraft}
              onBudgetChange={(budget) => {
                sampleBudget.current = budget;
              }}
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
  const selectedRun = detail.runs.find((run) => run.id === selectedRunId) ?? detail.runs[0];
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

  const renderStreamEvent = (event: ScanEventMsg) => {
    if (event.type !== 'run.round') {
      return (
        <li key={event.seq} className="ms-milestone-event">
          <span className="ms-mono ms-event-seq">#{event.seq}</span>
          <span className={`ms-event-chip${eventTone[event.type] ? ` ms-event-chip--${eventTone[event.type]}` : ''}`}>
            {eventLabels[event.type] ?? event.type}
          </span>
          <time className="ms-mono" title={formatTime(event.createdAt)}>{clock(event.createdAt)}</time>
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
          <time className="ms-mono" title={formatTime(event.createdAt)}>{clock(event.createdAt)}</time>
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
                        <div className="ms-message-file"><FileZipOutlined /> ZIP 源码快照</div>
                        <div className="ms-message-text">{goalText}</div>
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
                    const status = runStatusView(run.status);
                    const isSelected = selectedRun?.id === run.id;
                    const isRunning = run.status === 'running';
                    const runEvents = eventsByRunId.get(run.id) ?? [];
                    const defaultOpen = isRunning || isSelected;
                    const isExpanded = expandedRuns[run.id] ?? defaultOpen;
                    const runThinkingText = liveThinking?.runId === run.id ? liveThinking.text : '';
                    return (
                      <div key={run.id} className="ms-run-turn">
                        {run.focus?.trim() && (
                          <div className="ms-message ms-message-user">
                            <Bubble
                              placement="end"
                              header={
                                <span className="ms-message-head">
                                  <span>补充重点</span>
                                  <time className="ms-mono">{clock(run.started_at)}</time>
                                  <span className="ms-user-avatar">你</span>
                                </span>
                              }
                              content={<div className="ms-message-text">{run.focus}</div>}
                              classNames={{ content: 'ms-user-bubble' }}
                            />
                          </div>
                        )}
                        <button
                          type="button"
                          className={`ms-run-artifact${isSelected ? ' ms-run-artifact--active' : ''}`}
                          onClick={() => {
                            onSelectRunId(run.id);
                            onCanvasOpenChange(true);
                            if (compactMode) setCompactPane('canvas');
                          }}
                        >
                          <div className="ms-run-artifact-head">
                            <span className="ms-run-index">第 {runNumber} 次审查</span>
                            <span className={`ms-run-status ms-run-status--${run.status}`}>
                              {isRunning && <MsLoader kind="dots" label={status.label} />}
                              {status.label}
                            </span>
                            <time className="ms-mono">{clock(run.started_at)}</time>
                          </div>
                          <div className="ms-run-artifact-sub">
                            <span>{run.focus?.trim() ? `重点：${run.focus.trim()}` : '全量默认审查'}</span>
                            <span className="ms-run-artifact-cta">
                              {isRunning ? '查看进度' : '查看报告'}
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
                                  reasoning={runThinkingText}
                                  streaming
                                  defaultExpanded
                                  label={
                                    runThinkingText.trim()
                                      ? `模型思考中… · ${runThinkingText.trim().length} 字`
                                      : '正在等待模型思考…'
                                  }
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
                    <span>待发送队列（{queuedFollowUps.length}）· 当前轮次结束后自动发送</span>
                    <button
                      type="button"
                      className="ms-queue-clear"
                      onClick={() => setQueuedFollowUps([])}
                    >
                      清空
                    </button>
                  </div>
                  <ol className="ms-queue-list">
                    {queuedFollowUps.map((item, idx) => (
                      <li key={item.id} className="ms-queue-item">
                        <span className="ms-queue-idx ms-mono">#{idx + 1}</span>
                        <span className="ms-queue-text">{item.focus}</span>
                        {item.skillIds.length > 0 && (
                          <span className="ms-chip ms-chip--info">{item.skillIds.length} 技能</span>
                        )}
                        <button
                          type="button"
                          className="ms-queue-remove"
                          aria-label={`移出队列第 ${idx + 1} 条`}
                          onClick={() => setQueuedFollowUps((prev) => prev.filter((q) => q.id !== item.id))}
                        >
                          <CloseCircleOutlined />
                        </button>
                      </li>
                    ))}
                  </ol>
                </div>
              )}
              <Composer
                skills={skills}
                selectedSkillIds={selectedSkillIds}
                onSkillChange={setSelectedSkillIds}
                prompt={prompt}
                onPromptChange={setPrompt}
                onSubmitted={onSubmitted}
                onFollowUp={detail.import_status === 'ready' ? handleComposerFollowUp : undefined}
                allowAttachment={false}
                blockedReason={composerBlocked}
                sendKey={sendKey}
                focusSignal={focusSignal}
                queueMode={runInProgress}
                onStopRunning={runningRun ? () => void handleCancelRunning(runningRun.id) : undefined}
                stoppingRunning={Boolean(runningRun && stoppingRunId === runningRun.id)}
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
              <PauseBudgetBanner
                key={selectedRun.id}
                scanId={detail.id}
                run={selectedRun}
                onUpdated={onRefreshDetail}
              />
            )}
            {selectedRun && selectedRun.status !== 'running' ? (
              <ReportSwitcher
                key={`${selectedRun.id}:${selectedRun.status}`}
                scanId={detail.id}
                runId={selectedRun.id}
                goal={detail.goal}
                runs={detail.runs}
                events={importEvents}
                activeTab={canvasTab}
                onTabChange={onCanvasTabChange}
                inspectTarget={inspectTarget}
                onInspectTarget={setInspectTarget}
                maximized={canvasMaximized}
                onToggleMaximize={() => setCanvasMaximized((v) => !v)}
                onPrefillFollowUp={handlePrefillFollowUp}
              />
            ) : (
              <LiveAuditCanvas
                scanId={detail.id}
                goal={detail.goal}
                runNumber={activeRunNumber}
                running={Boolean(selectedRun?.status === 'running')}
                events={importEvents}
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
  goal,
  runNumber,
  running,
  events,
  inspectTarget,
  onInspectTarget,
  maximized,
  onToggleMaximize,
}: {
  scanId: string;
  goal: string;
  runNumber: number;
  running: boolean;
  events: ScanEventMsg[];
  inspectTarget: CodeInspectionTarget | null;
  onInspectTarget: (target: CodeInspectionTarget | null) => void;
  maximized: boolean;
  onToggleMaximize: () => void;
}) {
  const [tab, setTab] = useState<'code' | 'timeline'>('code');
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

  return (
    <div className="ms-audit-canvas">
      <div className="ms-report-topbar">
        <div className="ms-report-topbar-main">
          <span className="ms-report-goal">{goal || '全面安全审查'}</span>
          {runNumber > 0 && (
            <span className="ms-badge">第 {runNumber} 次</span>
          )}
        </div>
        <div className="ms-report-topbar-status">
          {running ? (
            <span className="ms-live-pill">
              <MsLoader kind="wave" label="分析中" />
              <span>分析中（已读 {recentReadPaths.size} 文件）</span>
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
        onChange={(k) => setTab(k as 'code' | 'timeline')}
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
            label: `执行记录 (${events.length})`,
            children: (
              <div className="ms-canvas-scroll">
                <ExecutionTimeline events={events} />
              </div>
            ),
          },
        ]}
      />
    </div>
  );
}

function PauseBudgetBanner({
  scanId,
  run,
  onUpdated,
}: {
  scanId: string;
  run: ScanRun;
  onUpdated: () => void;
}) {
  const showCallsInput = (run.max_calls ?? 0) > 0 || (run.max_tokens ?? 0) === 0;
  const showTokensInput = (run.max_tokens ?? 0) > 0 || (run.max_calls ?? 0) === 0;
  const [addCalls, setAddCalls] = useState((run.max_calls ?? 0) > 0 ? '10' : '');
  const [addTokens, setAddTokens] = useState((run.max_tokens ?? 0) > 0 ? '100000' : '');
  const [busy, setBusy] = useState<'resume' | 'unlimited' | 'stop' | null>(null);
  const [err, setErr] = useState<string | null>(null);

  const parseNonNeg = (raw: string, max: number) => {
    const n = Number.parseInt(raw.trim(), 10);
    if (!Number.isFinite(n) || n <= 0) return 0;
    return Math.min(max, n);
  };

  const handleResume = async (unlimited: boolean) => {
    setErr(null);
    const calls = parseNonNeg(addCalls, 500);
    const tokens = parseNonNeg(addTokens, 10_000_000);
    if (!unlimited && calls <= 0 && tokens <= 0) {
      setErr('请填写大于 0 的追加额度，或选择不限额度继续');
      return;
    }
    setBusy(unlimited ? 'unlimited' : 'resume');
    try {
      await resumeRun(scanId, run.id, unlimited ? { unlimited: true } : { add_calls: calls, add_tokens: tokens });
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
    <div className="ms-pause-banner" role="region" aria-label="单次预算提醒暂停确认">
      <div className="ms-pause-banner-head">
        <span className="ms-pause-banner-title">
          <PauseCircleOutlined /> 已达到单次预算提醒，审查已在检查点安全暂停
        </span>
        <span className="ms-pause-banner-meta ms-mono">
          调用 {run.used_calls ?? 0}/{run.max_calls ? run.max_calls : '不限'}
          {' · '}
          Token {(run.used_tokens ?? 0).toLocaleString()}/{run.max_tokens ? run.max_tokens.toLocaleString() : '不限'}
        </span>
      </div>
      <div className="ms-pause-banner-controls">
        {showCallsInput && (
          <label className="ms-pause-banner-input">
            <span>追加次数</span>
            <Input
              type="number"
              min={0}
              max={500}
              size="small"
              value={addCalls}
              disabled={busy !== null}
              onChange={(e) => setAddCalls(e.target.value)}
            />
          </label>
        )}
        {showTokensInput && (
          <label className="ms-pause-banner-input">
            <span>追加 Token</span>
            <Input
              type="number"
              min={0}
              max={10000000}
              step={10000}
              size="small"
              value={addTokens}
              disabled={busy !== null}
              onChange={(e) => setAddTokens(e.target.value)}
            />
          </label>
        )}
        <div className="ms-pause-banner-actions">
          <Button
            type="primary"
            size="small"
            loading={busy === 'resume'}
            disabled={busy !== null && busy !== 'resume'}
            onClick={() => void handleResume(false)}
          >
            追加额度继续
          </Button>
          <Button
            size="small"
            loading={busy === 'unlimited'}
            disabled={busy !== null && busy !== 'unlimited'}
            onClick={() => void handleResume(true)}
          >
            不限额度继续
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
