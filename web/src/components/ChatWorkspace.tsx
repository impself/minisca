import { useEffect, useMemo, useRef, useState } from 'react';
import { Alert, Button, Segmented, Spin, Tabs, Tooltip } from 'antd';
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
  LockOutlined,
  MessageOutlined,
  SafetyCertificateOutlined,
  SearchOutlined,
  VerticalAlignBottomOutlined,
} from '@ant-design/icons';
import { Bubble } from '@ant-design/x';
import { Composer } from './Composer';
import { ScopeSelector, type Scope } from './ScopeSelector';
import { formatTime, runStatusView } from '../format';
import { presetIcon } from '../presets';
import {
  ApiError,
  createSampleScan,
  listSkills,
  startRun,
  type Project,
  type ScanDetail,
  type ScanItem,
  type Skill,
} from '../api';
import { CopyButton } from './CopyButton';
import type { CodeInspectionTarget } from './ReportView';
import { ReportSwitcher, SnapshotBrowserPane, type ReportTab } from './ReportSwitcher';
import { ExecutionTimeline } from './ExecutionTimeline';
import { ReasoningBlock } from './ReasoningBlock';
import { MsLoader } from './MsLoader';
import { createAgentSession, sendAgentMessage } from '../agentApi';
import { subscribeScanEvents, type EventConnStatus, type ScanEventMsg } from '../events';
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
}

const importStatusText = {
  importing: '源码导入中',
  ready: '源码已就绪',
  failed: '源码导入失败',
} as const;

const eventLabels: Record<string, string> = {
  'import.started': '导入开始',
  'import.completed': '导入完成',
  'import.failed': '导入失败',
  'scan.failed': '启动审查失败',
  'run.finished': '审查结束',
  'run.failed': '运行中断',
};

const roundStatusLabels: Record<string, string> = {
  ok: '调查',
  denied: '请求被拒',
  format_error: '回复格式错误',
  concluded: '给出结论',
  rounds_exhausted: '轮次用尽',
};

interface RoundAction {
  tool: string;
  path?: string;
  start?: number;
  end?: number;
  query?: string;
  prefix?: string;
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
      query: typeof act.query === 'string' ? act.query : undefined,
      prefix: typeof act.prefix === 'string' ? act.prefix : undefined,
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
}: ChatWorkspaceProps) {
  const [prompt, setPrompt] = useState('');
  const [selectedSkillIds, setSelectedSkillIds] = useState<string[]>([]);
  const [importEvents, setImportEvents] = useState<ScanEventMsg[]>([]);
  const [liveStream, setLiveStream] = useState<{
    callId: string;
    reasoning: string;
    content: string;
    phase: 'thinking' | 'answering';
  } | null>(null);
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
    } else if (importEvents.length > 0 || liveStream) {
      setHasNewProgress(true);
    }
  }, [detail, importEvents.length, liveStream]);

  const scanId = detail?.id;
  const terminalSeen = useRef(new Set<number>());
  useEffect(() => {
    if (!scanId) return;
    terminalSeen.current.clear();
    setImportEvents([]);
    setLiveStream(null);
    setConn(null);
    const close = subscribeScanEvents(
      scanId,
      (event) => {
        setImportEvents((current) =>
          current.some((item) => item.seq === event.seq)
            ? current
            : [...current, event].sort((a, b) => a.seq - b.seq),
        );
        if (event.type === 'run.round' || event.type === 'run.finished' || event.type === 'run.failed') {
          setLiveStream(null);
        }
        if (
          ['import.completed', 'import.failed', 'scan.failed', 'run.finished', 'run.failed'].includes(event.type) &&
          !terminalSeen.current.has(event.seq)
        ) {
          terminalSeen.current.add(event.seq);
          refreshRef.current();
        }
      },
      setConn,
      (delta) => {
        setLiveStream((current) => {
          const sameCall = current && current.callId === delta.callId;
          const baseReasoning = sameCall ? current.reasoning : '';
          const baseContent = sameCall ? current.content : '';
          const nextReasoning = baseReasoning + delta.reasoning;
          const nextContent = baseContent + delta.content;
          const nextPhase = delta.content ? 'answering' : (sameCall ? current.phase : 'thinking');
          return {
            callId: delta.callId,
            reasoning: nextReasoning,
            content: nextContent,
            phase: nextPhase,
          };
        });
      },
    );
    return close;
  }, [scanId]);

  const submitFollowUp = async (focus: string, skillIds: string[]) => {
    if (!detail) return;
    await startRun(detail.id, focus, skillIds);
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

  const submitSample = async (name: string) => {
    if (sampleLoading) return;
    setSampleLoading(name);
    setSampleError(null);
    const draftPrompt = prompt.trim();
    const draftSkills = [...selectedSkillIds];
    try {
      const result = await createSampleScan(name, draftPrompt);
      setPrompt('');
      onSubmitted(result.scanId);
    } catch (err) {
      // 同一演示样例在后端使用固定幂等键 demo:<name>，若此前已以空需求导入，带新重点请求会返回 409。
      // 此时自动回退为打开已有样例快照，并将用户刚填写的重点保留在会话内输入框中。
      if (err instanceof ApiError && err.status === 409 && draftPrompt) {
        try {
          const existing = await createSampleScan(name, '');
          setPrompt('');
          onSubmitted(existing.scanId, { prompt: draftPrompt, skillIds: draftSkills });
          return;
        } catch (fallbackErr) {
          setSampleError(fallbackErr instanceof ApiError ? fallbackErr.message : '样例导入失败，请重试');
          return;
        }
      }
      setSampleError(err instanceof ApiError ? err.message : '样例导入失败，请重试');
    } finally {
      setSampleLoading(null);
    }
  };

  const [skills, setSkills] = useState<Skill[]>([]);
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
  }, []);

  // 公开样例仅在已附加本地 ZIP 或正在导入时禁用；允许先填写重点或选技能再点击样例。
  const sampleDisabled = hasAttachment || sampleLoading !== null;
  const runInProgress = Boolean(detail?.runs.some((run) => run.status === 'running'));
  const composerBlocked = !detail
    ? undefined
    : detail.import_status !== 'ready'
      ? '源码尚未就绪，暂不能补充重点'
      : runInProgress
        ? '审查进行中，完成后再补充新的重点'
        : undefined;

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
                <div className="ms-agent-card-name">MiniSCA 源码审查工作台</div>
                <h1>审查源码，逐条核对证据</h1>
                <p>上传 ZIP 快照或选用公开样例发起安全审查，左侧追踪调查取证，右侧同屏分诊与对照原文。</p>
                <ol className="ms-welcome-steps">
                  <li><span className="ms-mono">1</span>锁定只读快照</li>
                  <li><span className="ms-mono">2</span>追踪轮次取证</li>
                  <li><span className="ms-mono">3</span>分诊与核对原文</li>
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
                <span className="ms-sample-label">公开样例快速导入：</span>
                {demoSamples.map((item) => (
                  <Tooltip key={item.name} title={hasAttachment ? '请先移除本地待上传的 ZIP' : `${item.desc}（支持先填重点与技能再点击导入）`}>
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
                  <span className="ms-sample-label">从已有就绪快照续审：</span>
                  {readyScans.slice(0, 4).map((scan) => (
                    <button
                      key={scan.id}
                      type="button"
                      className="ms-sample-chip"
                      onClick={() => onSelectScan(scan.id)}
                    >
                      <DatabaseOutlined />
                      <span className="ms-sample-scan-label">{scan.goal || '未填写需求的审查'}</span>
                      <span className="ms-sample-lang ms-mono">{scan.id.slice(0, 8)}</span>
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
              selectedSkillIds={selectedSkillIds}
              onSkillChange={setSelectedSkillIds}
              prompt={prompt}
              onPromptChange={setPrompt}
              onSubmitted={onSubmitted}
              onAttachmentChange={setHasAttachment}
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
  const goalText = detail.goal.trim() ? detail.goal : '未提供额外需求（按默认全量分析）';
  const selectedRun = detail.runs.find((run) => run.id === selectedRunId) ?? detail.runs[0];
  const chronologicalRuns = [...detail.runs].reverse();
  const canShowCanvas = detail.import_status === 'ready' && canvasOpen;
  const showLeftPane = !canvasMaximized && (!compactMode || !canShowCanvas || compactPane === 'stream');
  const showRightPane = canShowCanvas && (!compactMode || compactPane === 'canvas');

  const activeRunNumber = selectedRun
    ? detail.runs.length - detail.runs.findIndex((r) => r.id === selectedRun.id)
    : 0;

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
              { label: '调查与对话流', value: 'stream', icon: <MessageOutlined /> },
              { label: '审查与源码画布', value: 'canvas', icon: <CodeOutlined /> },
            ]}
          />
        </div>
      )}

      <div className="ms-workbench-body">
        {showLeftPane && (
          <section
            className="ms-workbench-left"
            style={!compactMode && showRightPane ? { flexBasis: `${leftWidth}px`, width: `${leftWidth}px` } : undefined}
            aria-label="调查取证与对话流"
          >
            {/* 紧凑基准状态栏（替代原有的大型假消息气泡） */}
            <div className="ms-baseline-strip">
              <div className="ms-baseline-main">
                {detail.import_status === 'ready'
                  ? <CheckCircleOutlined style={{ color: 'var(--ms-success-text)' }} />
                  : detail.import_status === 'importing'
                    ? <MsLoader kind="ring" small label="导入中" />
                    : <CloseCircleOutlined style={{ color: 'var(--ms-error-text)' }} />}
                <strong>{importStatusText[detail.import_status]}</strong>
                <span className="ms-baseline-sep">·</span>
                <span className="ms-mono ms-baseline-meta">{formatTime(detail.created_at)}</span>
                {detail.snapshot_digest && (
                  <Tooltip title={`快照摘要 ${detail.snapshot_digest}`}>
                    <span className="ms-baseline-digest ms-mono">
                      #{detail.snapshot_digest.slice(0, 8)}
                      <CopyButton text={detail.snapshot_digest} label="复制快照摘要" />
                    </span>
                  </Tooltip>
                )}
              </div>
              <Tooltip title="工具仅可读取授权快照范围；未读内容不得作为漏洞依据">
                <span className="ms-baseline-guard">
                  <LockOutlined /> 证据强校验
                </span>
              </Tooltip>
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
                      </div>
                    }
                    footer={<CopyButton text={goalText} label="复制需求" />}
                    classNames={{ content: 'ms-user-bubble', footer: 'ms-message-actions' }}
                  />
                </div>

                {/* 2. 后续补充重点与运行卡片 */}
                {chronologicalRuns.length === 0 ? (
                  <div className="ms-stream-notice">
                    {detail.import_status === 'importing'
                      ? <><MsLoader kind="sweep" label="导入中" /><span>正在校验并解包源码快照…</span></>
                      : <span>审查运行尚未创建，当前状态不会标记为审查完成。</span>}
                  </div>
                ) : (
                  chronologicalRuns.map((run, idx) => {
                    const runNumber = idx + 1;
                    const status = runStatusView(run.status);
                    const isSelected = selectedRun?.id === run.id;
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
                            <span className="ms-run-index ms-mono">Run #{String(runNumber).padStart(2, '0')}</span>
                            <span className={`ms-run-status ms-run-status--${run.status}`}>
                              {run.status === 'running' && <MsLoader kind="dots" label={status.label} />}
                              {status.label}
                            </span>
                            <time className="ms-mono">{clock(run.started_at)}</time>
                          </div>
                          <div className="ms-run-artifact-sub">
                            <span>{run.focus?.trim() ? `重点：${run.focus.trim()}` : '全量默认审查'}</span>
                            <span className="ms-run-artifact-cta">
                              {run.status === 'running' ? '查看实时源码 →' : '在右侧画布核对 →'}
                            </span>
                          </div>
                        </button>
                      </div>
                    );
                  })
                )}

                {/* 3. 结构化取证推理流（SSE 持久事件） */}
                <section className="ms-stream-events" aria-label="实时调查与取证动作">
                  <div className="ms-events-head">
                    <span>调查取证流</span>
                    {conn && (
                      <span className={`ms-conn${conn === 'connected' ? ' ms-conn--on' : ''}`}>
                        <i />{conn === 'connected' ? '实时连接' : '连接已断开，状态待更新'}
                      </span>
                    )}
                  </div>

                  {importEvents.length === 0 ? (
                    <p className="ms-events-empty">
                      {detail.import_status === 'importing' && <MsLoader kind="sweep" label="导入进行中" />}
                      {detail.import_status === 'importing' ? '正在等待导入事件…' : '暂无已保存的执行轮次事件'}
                    </p>
                  ) : (
                    <ol className="ms-round-stream">
                      {importEvents.map((event) => {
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
                        const statusKey = typeof payload.status === 'string' ? payload.status : '';
                        const note = typeof payload.note === 'string' ? payload.note : '';
                        const errText = typeof payload.error === 'string' ? payload.error : '';
                        const reasoningText = typeof payload.reasoning === 'string' && payload.reasoning.trim()
                          ? payload.reasoning
                          : (typeof payload.reasoning_excerpt === 'string' ? payload.reasoning_excerpt : '');
                        const actions = parseRoundActions(payload);
                        const usage = payload.usage as { prompt_tokens?: unknown; completion_tokens?: unknown } | undefined;
                        const tokStr = usage && typeof usage.prompt_tokens === 'number' && typeof usage.completion_tokens === 'number'
                          ? `${usage.prompt_tokens}/${usage.completion_tokens} tok`
                          : null;

                        return (
                          <li key={event.seq} className={`ms-round-card${statusKey === 'denied' || statusKey === 'format_error' ? ' ms-round-card--warn' : ''}`}>
                            <div className="ms-round-card-head">
                              <span className="ms-round-badge ms-mono">第 {round} 轮</span>
                              <span className="ms-round-status">{roundStatusLabels[statusKey] ?? statusKey}</span>
                              {tokStr && <span className="ms-round-tok ms-mono">{tokStr}</span>}
                              <time className="ms-mono" title={formatTime(event.createdAt)}>{clock(event.createdAt)}</time>
                            </div>
                            {reasoningText && (
                              <ReasoningBlock reasoning={reasoningText} />
                            )}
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
                                      <Tooltip key={idx} title="点击在右侧画布查看该源码文件">
                                        <button
                                          type="button"
                                          className="ms-action-chip ms-action-chip--clickable ms-mono"
                                          onClick={() => handleInspectFileFromStream(act.path!, act.start, act.end)}
                                        >
                                          <FileTextOutlined />
                                          <span>read {act.path}{rangeText}</span>
                                        </button>
                                      </Tooltip>
                                    );
                                  }
                                  const detailArg = act.query ? ` "${act.query}"` : act.prefix ? ` ${act.prefix}` : '';
                                  return (
                                    <span key={idx} className="ms-action-chip ms-mono">
                                      {act.tool === 'search' ? <SearchOutlined /> : <FileSearchOutlined />}
                                      <span>{act.tool}{detailArg}</span>
                                    </span>
                                  );
                                })}
                              </div>
                            )}
                          </li>
                        );
                      })}
                    </ol>
                  )}

                  {liveStream && (
                    <div className="ms-round-card ms-round-card--live">
                      <div className="ms-round-card-head">
                        <MsLoader kind="ring" small label="模型流式输出中" />
                        <span className="ms-round-status">
                          {liveStream.phase === 'thinking' ? '模型正在深度思考…' : '正在流式生成本轮决策…'}
                        </span>
                      </div>
                      {(liveStream.reasoning || liveStream.phase === 'thinking') && (
                        <ReasoningBlock
                          reasoning={liveStream.reasoning}
                          streaming={liveStream.phase === 'thinking'}
                        />
                      )}
                      {liveStream.content && (
                        <pre className="ms-mono ms-stream-preview">
                          {liveStream.content}
                          <span className="ms-stream-cursor" aria-hidden="true" />
                        </pre>
                      )}
                    </div>
                  )}

                  {runInProgress && !liveStream && (
                    <div className="ms-stream-live-row">
                      <MsLoader kind="dots" label="审查调查中" />
                      <span>Agent 正在调取源码并验证上下文…</span>
                    </div>
                  )}
                </section>
              </div>

              {hasNewProgress && (
                <button type="button" className="ms-new-progress-btn" onClick={scrollToBottom}>
                  <VerticalAlignBottomOutlined /> 有新进度
                </button>
              )}
            </div>

            <div className="ms-workbench-composer">
              <Composer
                skills={skills}
                selectedSkillIds={selectedSkillIds}
                onSkillChange={setSelectedSkillIds}
                prompt={prompt}
                onPromptChange={setPrompt}
                onSubmitted={onSubmitted}
                onFollowUp={detail.import_status === 'ready' ? submitFollowUp : undefined}
                allowAttachment={false}
                blockedReason={composerBlocked}
                sendKey={sendKey}
                focusSignal={focusSignal}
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
            {selectedRun && selectedRun.status !== 'running' ? (
              <ReportSwitcher
                key={selectedRun.id}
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
          <span className="ms-report-goal">{goal || '未填写需求的审查'}</span>
          {runNumber > 0 && (
            <span className="ms-badge ms-mono">Run #{String(runNumber).padStart(2, '0')}</span>
          )}
        </div>
        <div className="ms-report-topbar-status">
          {running ? (
            <span className="ms-live-pill">
              <MsLoader kind="wave" label="取证进行中" />
              <span>取证调查中（已读 {recentReadPaths.size} 文件）</span>
            </span>
          ) : (
            <span className="ms-badge">快照就绪 · 等待运行</span>
          )}
          <Tooltip title={maximized ? '恢复双栏协作视图' : '最大化画布'}>
            <Button
              type="text"
              size="small"
              icon={maximized ? <FullscreenExitOutlined /> : <FullscreenOutlined />}
              onClick={onToggleMaximize}
              aria-label={maximized ? '恢复双栏协作视图' : '最大化画布'}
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
            label: '快照源码浏览',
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
            label: `执行时间线 (${events.length})`,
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
