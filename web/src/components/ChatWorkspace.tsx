import { Suspense, lazy, useEffect, useRef, useState } from 'react';
import { Alert, App as AntApp, Button, Segmented, Skeleton, Spin, Tooltip } from 'antd';
import {
  BranchesOutlined,
  CheckCircleOutlined,
  CloseCircleOutlined,
  CodeOutlined,
  DatabaseOutlined,
  DiffOutlined,
  FileZipOutlined,
  LoadingOutlined,
  MessageOutlined,
  SafetyCertificateOutlined,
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
  createSampleScan,
  startRun,
  type Project,
  type ScanDetail,
  type ScanItem,
  type ScanRun,
  type ToolInfo,
} from '../api';
import { CopyButton } from './CopyButton';
import type { CodeInspectionTarget } from './ReportView';
import type { ReportTab } from './ReportSwitcher';
import { MsLoader } from './MsLoader';
import { ReasoningBlock } from './ReasoningBlock';
import { PauseRunBanner, controlRun, isScanFlowRun } from './PauseRunBanner';
import { createAgentSession, sendAgentMessage } from '../agentApi';
import { type ScanEventMsg } from '../events';
import { type QueuedFollowUp } from '../followUpQueue';
import type { PromptTemplate } from '../promptTemplates';
import { runStateKey, runStatusView } from '../status';
import { StreamEventItem } from './chat/StreamEventItem';
import { IncrementalPrecheck } from './chat/IncrementalPrecheck';
import { QueuedFollowUpBar, RecommendedSkillsBar } from './chat/FollowUpPanels';
import type { SendKey } from './SettingsPanel';
import {
  useWorkbenchLayout,
  WORKBENCH_LEFT_DEFAULT,
  WORKBENCH_LEFT_MAX,
  WORKBENCH_LEFT_MIN,
} from '../hooks/useWorkbenchLayout';
import { useScanStream, liveProgressView } from '../hooks/useScanStream';
import { useSkillCatalog } from '../hooks/useSkillCatalog';
import { useSubmissionKey } from '../hooks/useSubmissionKey';

export interface CarriedDraft {
  scanId: string;
  prompt: string;
  skillIds: string[];
}

const ReportSwitcher = lazy(() =>
  import('./ReportSwitcher').then((m) => ({ default: m.ReportSwitcher })),
);
const LiveAuditCanvas = lazy(() =>
  import('./LiveAuditCanvas').then((m) => ({ default: m.LiveAuditCanvas })),
);

const canvasLoadingFallback = (
  <div className="ms-canvas-skeleton">
    <Skeleton active paragraph={{ rows: 8 }} />
  </div>
);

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
  importing: '正在准备代码',
  ready: '代码已就绪',
  failed: '代码准备失败',
} as const;

// 已选技能数量上限。
const SKILL_LIMIT = 3;

// shortId 取标识符前 8 位展示；shortCommit 按 git 惯例取提交哈希前 7 位。
function shortId(id: string): string {
  return id.slice(0, 8);
}

function shortCommit(commit: string): string {
  return commit.slice(0, 7);
}

function clockOf(value: string): string {
  return formatClock(new Date(value));
}

function composerBlockedReason(detail: ScanDetail, pausedRun: ScanRun | null): string | undefined {
  if (detail.import_status !== 'ready') return '代码还在准备，暂时不能补充重点';
  if (pausedRun) {
    if (isScanFlowRun(pausedRun)) return '本次审查已暂停，请先在上方选择继续或取消';
    if (pausedRun.pause_reason === 'user_paused') return '本次审查已暂停，请先在上方选择继续或结束';
    return '本次审查因用量上限暂停，请先在上方选择继续或结束';
  }
  return undefined;
}

function runArtifactSummary(run: ScanRun, workDone: number): string {
  const focus = run.focus?.trim();
  if (focus) return `重点：${focus}`;
  if (run.business_context) return `业务规则 ${run.business_context.rules.length} 条`;
  if (isScanFlowRun(run)) return `分析任务 ${workDone}/${run.work_items.length} 已完成`;
  return '全面安全审查';
}

// 引擎状态只给结论：版本与规则数量在「工具」页展示，不占主流程。 
function engineSummaryOf(tool: ToolInfo | undefined): string {
  if (!tool) return '';
  return tool.status === 'available' ? '分析引擎已就绪' : '分析引擎未就绪';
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
  const [expandedRuns, setExpandedRuns] = useState<Record<string, boolean>>({});
  const [businessReviewOpen, setBusinessReviewOpen] = useState(false);
  const [stoppingRunId, setStoppingRunId] = useState<string | null>(null);
  // 已受理暂停请求、等待当前轮次结束的运行。
  const [pausingRunId, setPausingRunId] = useState<string | null>(null);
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

  const {
    leftWidth,
    setLeftWidth,
    canvasMaximized,
    setCanvasMaximized,
    inspectTarget,
    setInspectTarget,
    compactPane,
    setCompactPane,
    compactMode,
  } = useWorkbenchLayout(canvasFocusSignal);

  const refreshRef = useRef(onRefreshDetail);
  refreshRef.current = onRefreshDetail;

  // 接收跨会话转入的草稿（如从欢迎页带重点打开已有样例快照）
  useEffect(() => {
    if (detail && carriedDraft && carriedDraft.scanId === detail.id) {
      if (carriedDraft.prompt) setPrompt(carriedDraft.prompt);
      if (carriedDraft.skillIds.length > 0) setSelectedSkillIds(carriedDraft.skillIds);
      setFocusSignal((n) => n + 1);
      onConsumeCarriedDraft?.();
    }
  }, [detail, carriedDraft, onConsumeCarriedDraft]);

  const {
    streamEvents,
    liveThinking,
    setLiveThinking,
    conn,
    hasNewProgress,
    setHasNewProgress,
    scrollRef,
    stickToBottom,
  } = useScanStream({
    detail,
    refreshRef,
    setInspectTarget,
    setCanvasMaximized,
    setExpandedRuns,
    setStoppingRunId,
    setPausingRunId,
    setRestoredComposerOptions,
  });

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

  const { followUpIdemKey, followUpSignature } = useSubmissionKey();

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
      if (current.length >= SKILL_LIMIT) return current;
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

  const { skills, setSkillRefreshTick, recommended, toolsInfo } = useSkillCatalog(detail);

  const semgrepTool = toolsInfo.find((item) => item.name === 'semgrep');
  const engineSummary = engineSummaryOf(semgrepTool);

  // 公开样例按默认范围执行：已附加本地 ZIP、正在导入或填写了范围草稿时禁用。
  // 范围草稿（分析对象/禁止读取）只随 ZIP 提交生效，样例入口会静默忽略它。
  const sampleDisabled = hasAttachment || sampleLoading !== null || hasScopeDraft;
  const runningRun = detail?.runs.find((run) => run.status === 'running') ?? null;
  const runningIsScanFlow = Boolean(runningRun && isScanFlowRun(runningRun));
  const runInProgress = Boolean(runningRun);
  const pausedRun = detail?.runs.find((run) => run.status === 'paused') ?? null;
  const composerBlocked = detail ? composerBlockedReason(detail, pausedRun) : undefined;

  const scanId = detail?.id;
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
      await controlRun(run, 'cancel', detail.id);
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
      await controlRun(run, 'pause', detail.id);
      if (isScanFlowRun(run)) {
        setPausingRunId(null);
        onRefreshDetail();
        onRefreshScans?.();
        return;
      }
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

  // 打开画布并切到指定页签；可携带一个源码检视目标。
  const openCanvas = (tab: ReportTab, target: CodeInspectionTarget | null) => {
    setInspectTarget(target);
    onCanvasOpenChange(true);
    onCanvasTabChange(tab);
    if (compactMode) setCompactPane('canvas');
  };

  const handleInspectFileFromStream = (path: string, start?: number, end?: number) => {
    openCanvas('code', { path, start, end });
  };

  const handlePrefillFollowUp = (text: string) => {
    setPrompt(text);
    setFocusSignal((n) => n + 1);
    setCanvasMaximized(false);
    if (compactMode) setCompactPane('stream');
  };

  const handleToggleCanvasMaximize = () => {
    setCanvasMaximized((v) => !v);
  };

  const handleOpenBusinessReview = () => {
    setBusinessReviewOpen(true);
  };

  // 分栏拖拽调宽
  const startResize = (event: React.MouseEvent<HTMLDivElement>) => {
    event.preventDefault();
    const startX = event.clientX;
    const startWidth = leftWidth;
    const onMove = (moveEvent: MouseEvent) => {
      const next = Math.min(WORKBENCH_LEFT_MAX, Math.max(WORKBENCH_LEFT_MIN, startWidth + (moveEvent.clientX - startX)));
      setLeftWidth(next);
    };
    const onUp = (upEvent: MouseEvent) => {
      const next = Math.min(WORKBENCH_LEFT_MAX, Math.max(WORKBENCH_LEFT_MIN, startWidth + (upEvent.clientX - startX)));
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
          <><Spin indicator={<LoadingOutlined spin />} /><p>正在读取会话与代码包信息…</p></>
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
                <div className="ms-agent-card-head">
                  <span className="ms-agent-card-avatar">
                    {brandIntro === 'play' && (
                      <svg className="ms-intro-ring" viewBox="0 0 48 48" aria-hidden="true">
                        <circle
                          className="ms-intro-ring-arc"
                          cx="24"
                          cy="24"
                          r="21"
                          fill="none"
                          stroke="var(--ms-on-solid)"
                          strokeWidth="2"
                          strokeLinecap="square"
                          pathLength={100}
                        />
                      </svg>
                    )}
                    <SafetyCertificateOutlined />
                  </span>
                  <span className="ms-label ms-agent-card-eyebrow">MiniSCA</span>
                </div>
                <h1>代码安全审查</h1>
                <p>上传代码包即可开始，每条结论都对应源码位置</p>
                <ol className="ms-hero-steps">
                  <li className="ms-hero-step">
                    <span className="ms-hero-step-index">01</span>
                    <span className="ms-hero-step-title">上传代码包</span>
                    <span className="ms-hero-step-desc">ZIP 或 Git 仓库，全程只读</span>
                  </li>
                  <li className="ms-hero-step">
                    <span className="ms-hero-step-index">02</span>
                    <span className="ms-hero-step-title">等待分析</span>
                    <span className="ms-hero-step-desc">过程和依据随时可以回看</span>
                  </li>
                  <li className="ms-hero-step">
                    <span className="ms-hero-step-index">03</span>
                    <span className="ms-hero-step-title">核对结论</span>
                    <span className="ms-hero-step-desc">逐条打开源码，确认或标为误报</span>
                  </li>
                </ol>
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
                <span className="ms-sample-label">试用示例：</span>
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
                      {sampleLoading === item.name ? '准备中…' : item.label}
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
                      <span className="ms-sample-scan-label">{scan.goal || '全面安全审查'}</span>
                      <span className="ms-sample-lang ms-mono">{shortTime(scan.created_at)}</span>
                    </button>
                  ))}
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
  const goalText = detail.goal.trim() ? detail.goal : '全面安全审查';
  const diffSummary = detail.diff_summary;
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
  for (const ev of streamEvents) {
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

  const renderStreamEvent = (event: ScanEventMsg) => (
    <StreamEventItem key={event.seq} event={event} onInspectFile={handleInspectFileFromStream} />
  );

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
            openCanvas('list', null);
            onSelectRunId(runId);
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
              { label: '审查结果', value: 'canvas', icon: <CodeOutlined /> },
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
                      <BranchesOutlined /> {shortCommit(detail.git_commit)}
                    </span>
                  </Tooltip>
                )}
                {diffSummary?.base_task_id && (
                  <>
                    <span className="ms-baseline-sep">·</span>
                    {onSelectScan ? (
                      <Tooltip title="打开上一版会话">
                        <button
                          type="button"
                          className="ms-baseline-link"
                          onClick={() => onSelectScan(diffSummary.base_task_id)}
                        >
                          <DiffOutlined /> 复审 · 对比 <span className="ms-mono">#{shortId(diffSummary.base_task_id)}</span>
                        </button>
                      </Tooltip>
                    ) : (
                      <span className="ms-baseline-digest">
                        <DiffOutlined /> 复审 · 对比 <span className="ms-mono">#{shortId(diffSummary.base_task_id)}</span>
                      </span>
                    )}
                  </>
                )}
              </div>
              {semgrepTool && (
                <button
                  type="button"
                  className="ms-baseline-engine-btn"
                  onClick={() => onOpenTools?.()}
                  title="查看分析引擎与规则清单"
                >
                  <span className={`ms-engine-dot${semgrepTool.status === 'available' ? ' is-ready' : ''}`} />
                  <span>{engineSummary}</span>
                </button>
              )}
            </div>

            {detail.import_status === 'failed' && (
              <div className="ms-import-error-box">
                <div className="ms-code-block">
                  <div className="ms-code-bar">
                    <span>失败原因</span>
                    <CopyButton text={detail.import_error ?? ''} label="复制错误信息" showLabel />
                  </div>
                  <pre className="ms-mono">{detail.import_error || '未提供失败原因'}</pre>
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
                            ? <><BranchesOutlined /> Git 仓库代码{detail.git_ref ? ` · ${detail.git_ref}` : ''}{detail.git_commit ? ` (${shortCommit(detail.git_commit)})` : ''}</>
                            : <><FileZipOutlined /> ZIP 代码包</>}
                        </div>
                        <div className="ms-message-text">{goalText}</div>
                        {detail.analyze_paths.length > 0 && <p>分析对象：{detail.analyze_paths.join('、')}</p>}
                        {detail.deny_read_paths.length > 0 && <p>禁止读取：{detail.deny_read_paths.join('、')}</p>}
                      </div>
                    }
                    footer={<CopyButton text={goalText} label="复制需求" />}
                    classNames={{ content: 'ms-user-bubble', footer: 'ms-message-actions' }}
                  />
                </div>

                {diffSummary && (
                  <IncrementalPrecheck
                    diff={diffSummary}
                    analyzePaths={detail.analyze_paths}
                    onOpenBase={onSelectScan && diffSummary.base_task_id ? () => onSelectScan(diffSummary.base_task_id) : undefined}
                    onInspectPath={handleInspectFileFromStream}
                  />
                )}

                {/* 2. 代码导入里程碑（紧跟初始提交） */}
                {(scanLevelEvents.length > 0 || conn) && (
                  <section className="ms-stream-import-events" aria-label="代码准备记录">
                    <div className="ms-events-head">
                      <span>代码准备</span>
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
                          正在准备代码…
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
                      : <span>代码已就绪，在下方填写审查重点即可开始分析。</span>}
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
                                  <span>{run.business_context ? '按业务规则复查' : '补充重点'}</span>
                                  <time className="ms-mono">{clockOf(run.started_at)}</time>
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
                            <span className="ms-run-index">第 {runNumber} 次审查{run.business_context ? ' · 按业务规则' : ''}</span>
                            <span className={`ms-run-status ms-run-status--${stateKey}`}>
                              {isRunning && <MsLoader kind="dots" label={status.label} />}
                              {status.label}
                            </span>
                            <time className="ms-mono">{clockOf(run.started_at)}</time>
                          </div>
                          <div className="ms-run-artifact-sub">
                            <span>
                              {runArtifactSummary(run, workDone)}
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
                                <span>{isExpanded ? '收起' : '展开'}分析过程（{runEvents.length} 条）</span>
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

            {pausedRun && (
              <PauseRunBanner
                key={`${pausedRun.id}:${pausedRun.generation}`}
                scanId={detail.id}
                run={pausedRun}
                onUpdated={() => {
                  onRefreshDetail();
                  onRefreshScans?.();
                }}
              />
            )}

            <div className="ms-workbench-composer">
              <QueuedFollowUpBar
                items={queuedFollowUps}
                dispatchingQueueId={dispatchingQueueId}
                onClear={() => onClearQueuedFollowUps?.(detail.id)}
                onEditItem={(item) => {
                  setPrompt(item.focus);
                  setSelectedSkillIds(item.skillIds.filter((id) => skills.some((s) => s.id === id)));
                  setRestoredComposerOptions((prev) => ({
                    seq: (prev?.seq ?? 0) + 1,
                    carryContext: item.carryContext,
                  }));
                  onRemoveQueuedFollowUp?.(detail.id, item.id);
                  setFocusSignal((n) => n + 1);
                }}
                onRetryItem={(itemId) => onRetryQueuedFollowUp?.(detail.id, itemId)}
                onRemoveItem={(itemId) => onRemoveQueuedFollowUp?.(detail.id, itemId)}
              />
              {recommended && !composerBlocked && (
                <RecommendedSkillsBar
                  recommended={recommended}
                  selectedSkillIds={selectedSkillIds}
                  skillLimit={SKILL_LIMIT}
                  onToggleSkill={toggleSkill}
                />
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
                stopTooltip={runningIsScanFlow ? '取消本次审查，未完成的步骤不再执行' : '停止本次审查'}
                onPauseRunning={runningRun ? () => void handlePauseRunning(runningRun) : undefined}
                pausingRunning={Boolean(runningRun && pausingRunId === runningRun.id)}
                pauseTooltip={runningIsScanFlow
                  ? '暂停本次审查，已完成的步骤会保留'
                  : '当前步骤结束后暂停并保存进度，之后可以继续'}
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
              setLeftWidth(WORKBENCH_LEFT_DEFAULT);
              localStorage.setItem('ms-workbench-left-w', String(WORKBENCH_LEFT_DEFAULT));
            }}
            onKeyDown={(e) => {
              if (e.key === 'ArrowLeft') setLeftWidth((w) => Math.max(WORKBENCH_LEFT_MIN, w - 20));
              if (e.key === 'ArrowRight') setLeftWidth((w) => Math.min(WORKBENCH_LEFT_MAX, w + 20));
            }}
          />
        )}

        {showRightPane && (
          <section className="ms-workbench-right" aria-label="审查结果与源码">
            {selectedRun?.status === 'paused' && !showLeftPane && (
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
            <Suspense fallback={canvasLoadingFallback}>
              {selectedRun && selectedRun.status !== 'running' ? (
                <ReportSwitcher
                  key={`${selectedRun.id}:${selectedRun.status}:${selectedRun.control_state}:${selectedRun.generation}`}
                  scanId={detail.id}
                  runId={selectedRun.id}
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
                  runNumber={activeRunNumber}
                  running={Boolean(selectedRun?.status === 'running')}
                  events={selectedRunEvents}
                  workItems={selectedRun?.work_items ?? []}
                  workEdges={selectedRun?.work_edges ?? []}
                  stageTimings={selectedRun?.stage_timings ?? []}
                  controlState={selectedRun?.control_state}
                  activeTab={canvasTab}
                  onTabChange={onCanvasTabChange}
                  inspectTarget={inspectTarget}
                  onInspectTarget={setInspectTarget}
                  maximized={canvasMaximized}
                  onToggleMaximize={() => setCanvasMaximized((v) => !v)}
                />
              )}
            </Suspense>
          </section>
        )}
      </div>
    </div>
  );
}
