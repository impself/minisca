import { useEffect, useRef, useState } from 'react';
import { Alert, Button, Spin } from 'antd';
import {
  CheckCircleOutlined,
  CloseCircleOutlined,
  FileZipOutlined,
  LoadingOutlined,
  SafetyCertificateOutlined,
} from '@ant-design/icons';
import { Bubble } from '@ant-design/x';
import { Composer } from './Composer';
import { ScopeSelector, type Scope } from './ScopeSelector';
import { formatTime, runStatusView } from '../format';
import { presetIcon } from '../presets';
import { listSkills, type Project, type Skill } from '../api';
import { ApiError, createSampleScan, startRun, type ScanDetail } from '../api';
import { CopyButton } from './CopyButton';
import { EvidencePanel, type EvidenceSelection } from './ReportView';
import { ReportSwitcher } from './ReportSwitcher';
import { MsLoader } from './MsLoader';
import { createAgentSession, sendAgentMessage } from '../agentApi';
import { subscribeScanEvents, type EventConnStatus, type ScanEventMsg } from '../events';
import { eventTone } from '../status';
import type { SendKey } from './SettingsPanel';

interface ChatWorkspaceProps {
  detail: ScanDetail | null;
  detailError: string | null;
  loading: boolean;
  sendKey: SendKey;
  scope: Scope;
  onScopeChange: (scope: Scope) => void;
  projects: Project[];
  onSubmitted: (scanId: string) => void;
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

// roundSummary 把已保存的轮次状态、行动和 token 用量整理为一行。
const roundStatusLabels: Record<string, string> = {
  ok: '调查',
  denied: '请求被拒',
  format_error: '回复格式错误',
  concluded: '给出结论',
  rounds_exhausted: '轮次用尽',
};

function roundSummary(payload: Record<string, unknown>): string {
  const round = typeof payload.round === 'number' ? payload.round : '?';
  const status = typeof payload.status === 'string' ? payload.status : '';
  const head = `第 ${round} 轮·${roundStatusLabels[status] ?? status}`;
  const note = typeof payload.note === 'string' ? payload.note : '';
  const parts: string[] = [];
  if (Array.isArray(payload.actions)) {
    for (const item of payload.actions) {
      if (typeof item === 'object' && item !== null) {
        const act = item as Record<string, unknown>;
        if (typeof act.tool === 'string') {
          parts.push(act.tool === 'read' && typeof act.path === 'string'
            ? `read ${act.path}` : act.tool);
        }
      }
    }
  }
  let text = head;
  if (parts.length > 0) text += `：${parts.join('、')}`;
  if (note) text += parts.length > 0 ? `（${note}）` : `：${note}`;
  if (!parts.length && !note && typeof payload.error === 'string' && payload.error) {
    text += `：${payload.error}`;
  }
  const usage = payload.usage as { prompt_tokens?: unknown; completion_tokens?: unknown } | undefined;
  if (usage && typeof usage.prompt_tokens === 'number' && typeof usage.completion_tokens === 'number') {
    text += ` · ${usage.prompt_tokens}/${usage.completion_tokens} tok`;
  }
  return text;
}

// 事件类型色签：导入/运行阶段用语义色小标签区分，正文摘要跟随其后。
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
  onSubmitted,
  onAgentSubmitted,
  onNewScan,
  onRefreshDetail,
}: ChatWorkspaceProps) {
  const [prompt, setPrompt] = useState('');
  const [importEvents, setImportEvents] = useState<ScanEventMsg[]>([]);
  const [conn, setConn] = useState<EventConnStatus | null>(null);
  // 品牌入场动画只在该浏览器首次访问时播放；减动效偏好直接呈现静态字标。
  const [brandIntro] = useState<'play' | 'static'>(() => {
    if (window.matchMedia('(prefers-reduced-motion: reduce)').matches) return 'static';
    if (localStorage.getItem('ms-brand-intro-played')) return 'static';
    localStorage.setItem('ms-brand-intro-played', '1');
    return 'play';
  });
  const scrollRef = useRef<HTMLDivElement>(null);
  const stickToBottom = useRef(true);
  const refreshRef = useRef(onRefreshDetail);

  // 合一工作台的纯文本首发：创建通用会话（按当前范围挂项目）并发送首条消息。
  // 失败向上抛给 Composer 的错误区；成功后交给 App 切换到该会话。
  const submitAgentFirstMessage = async (text: string) => {
    const session = await createAgentSession(scope === 'personal' ? undefined : scope);
    await sendAgentMessage(session.id, text, crypto.randomUUID());
    onAgentSubmitted(session.id);
  };
  refreshRef.current = onRefreshDetail;
  const hasThread = Boolean(detail);

  // 仅当阅读位置原本接近底部时跟随新消息，避免打断对历史内容的查看。
  const handleScroll = () => {
    const element = scrollRef.current;
    if (element) {
      stickToBottom.current = element.scrollHeight - element.scrollTop - element.clientHeight < 48;
    }
  };

  useEffect(() => {
    const element = scrollRef.current;
    if (element && stickToBottom.current) element.scrollTop = element.scrollHeight;
  }, [detail, importEvents.length]);

  // 终态事件按序号去重，每个导入或运行终态各触发一次详情刷新。
  const scanId = detail?.id;
  const terminalSeen = useRef(new Set<number>());
  useEffect(() => {
    if (!scanId) return;
    terminalSeen.current.clear();
    setImportEvents([]);
    setConn(null);
    const close = subscribeScanEvents(
      scanId,
      (event) => {
        setImportEvents((current) =>
          current.some((item) => item.seq === event.seq)
            ? current
            : [...current, event].sort((a, b) => a.seq - b.seq),
        );
        if (
          ['import.completed', 'import.failed', 'scan.failed', 'run.finished', 'run.failed'].includes(event.type) &&
          !terminalSeen.current.has(event.seq)
        ) {
          terminalSeen.current.add(event.seq);
          refreshRef.current();
        }
      },
      setConn,
    );
    return close;
  }, [scanId]);

  // 会话内的后续提交：以输入文本为补充重点，在既有快照上发起一次新的
  // 审查；成功后刷新详情，新运行与补充重点随即出现在会话中。
  const submitFollowUp = async (focus: string, skillIds: string[]) => {
    if (!detail) return;
    await startRun(detail.id, focus, skillIds);
    setSelectedRunId(null);
    onRefreshDetail();
  };

  // 快捷卡片即技能本体：点击切换选用（最多三个），不再把指令文本灌进输入框。
  const toggleSkill = (id: string) => {
    setSelectedSkillIds((current) => {
      if (current.includes(id)) return current.filter((item) => item !== id);
      if (current.length >= 3) return current;
      return [...current, id];
    });
  };

  // samples 演示样例：一键导入公开源码并进入同一执行路径。
  const demoSamples = [
    { name: 'dropnote', label: 'dropnote', lang: 'Go', desc: '文本片段分享服务' },
    { name: 'logdigest', label: 'logdigest', lang: 'Python', desc: '访问日志摘要工具' },
    { name: 'tokenvault', label: 'tokenvault', lang: 'Java', desc: '令牌保险箱' },
  ];
  const [sampleLoading, setSampleLoading] = useState<string | null>(null);
  const [evidenceSelection, setEvidenceSelection] = useState<EvidenceSelection | null>(null);
  const [selectedRunId, setSelectedRunId] = useState<string | null>(null);
  const [sampleError, setSampleError] = useState<string | null>(null);
  const [hasAttachment, setHasAttachment] = useState(false);
  const [selectedSkillIds, setSelectedSkillIds] = useState<string[]>([]);
  const submitSample = async (name: string) => {
    if (sampleLoading) return;
    setSampleLoading(name);
    setSampleError(null);
    try {
      const result = await createSampleScan(name, '');
      onSubmitted(result.scanId);
    } catch (err) {
      setSampleError(err instanceof ApiError ? err.message : '样例导入失败，请重试');
    } finally {
      setSampleLoading(null);
    }
  };
  // 欢迎页快捷卡片来自服务端技能库（技能管理页维护）。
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

  // 草稿或已选 ZIP 未处理时禁用样例入口：样例会切换工作区，当前输入随
  // 组件卸载丢失；样例请求期间同样锁定草稿编辑。
  const hasDraft = Boolean(prompt.trim()) || hasAttachment;
  const sampleDisabled = hasDraft || sampleLoading !== null;
  const runInProgress = Boolean(detail?.runs.some((run) => run.status === 'running'));
  const composerBlocked = !detail
    ? undefined
    : detail.import_status !== 'ready'
      ? '源码尚未就绪，暂不能补充重点'
      : runInProgress
        ? '审查进行中，完成后再补充新的重点'
        : undefined;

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

  const goalText = detail?.goal.trim() ? detail.goal : '未提供额外需求（按默认全量分析）';
  const selectedRun = detail?.runs.find((run) => run.id === selectedRunId) ?? detail?.runs[0];
  const statusSummary = detail
    ? [
        importStatusText[detail.import_status],
        `创建时间：${formatTime(detail.created_at)}`,
        '分析范围：整个源码快照',
        detail.file_count !== undefined ? `文件数量：${detail.file_count}` : null,
        detail.snapshot_digest ? `快照摘要：${detail.snapshot_digest}` : null,
        detail.import_error ? `失败原因：${detail.import_error}` : null,
      ].filter(Boolean).join('\n')
    : '';

  return (
    <div className={`ms-chat ${hasThread ? 'ms-chat--thread' : 'ms-chat--welcome'}`}>
      <div className="ms-chat-messages" ref={scrollRef} onScroll={handleScroll}>
        <div className="ms-chat-column">
          {!hasThread && (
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
                <div className="ms-agent-card-name">MiniSCA 审查 Agent</div>
                <h1>审查源码，逐条核对证据</h1>
                <p>上传 ZIP 发起源码审查，或直接输入问题开始对话。</p>
                <ol className="ms-welcome-steps">
                  <li><span className="ms-mono">1</span>提交源码</li>
                  <li><span className="ms-mono">2</span>查看审查记录</li>
                  <li><span className="ms-mono">3</span>核对报告与原文</li>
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
                <span className="ms-sample-label">先用公开样例体验：</span>
                {demoSamples.map((item) => (
                  <button
                    type="button"
                    key={item.name}
                    className="ms-sample-chip"
                    disabled={sampleDisabled}
                    title={hasDraft ? '请先处理当前草稿和已选文件' : undefined}
                    onClick={() => void submitSample(item.name)}
                  >
                    {sampleLoading === item.name ? '导入中…' : item.label}
                    <span className="ms-sample-lang ms-mono">{item.lang}</span>
                  </button>
                ))}
              </div>
              {sampleError && <p className="ms-sample-error" role="alert">{sampleError}</p>}
            </div>
          )}

          {detail && (
            <>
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
              {[...detail.runs].reverse().filter((run) => run.focus?.trim()).map((run) => (
                <div className="ms-message ms-message-user" key={`focus-${run.id}`}>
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
              ))}
              {detail.import_status === 'ready' && (
                <div className="ms-message ms-message-agent">
                  <Bubble
                    avatar={{ icon: <SafetyCertificateOutlined />, className: 'ms-agent-avatar' }}
                    header={
                      <span className="ms-message-head">
                        <strong>审查边界</strong>
                        <span>本次审查的读取与证据约束</span>
                      </span>
                    }
                    variant="borderless"
                    content={
                      <ul className="ms-boundary-list">
                        <li>
                          <span className="ms-boundary-key">访问限制</span>
                          <span className="ms-boundary-value">
                            工具读取检查快照与授权范围；Python 进程使用环境变量白名单，操作系统权限限制仍待验证。
                          </span>
                        </li>
                        <li>
                          <span className="ms-boundary-key">证据要求</span>
                          <span className="ms-boundary-value">
                            候选必须引用实际读到的文件与行号；未读内容不得作为结论依据。
                          </span>
                        </li>
                      </ul>
                    }
                    classNames={{ content: 'ms-agent-bubble' }}
                  />
                </div>
              )}
              <div className="ms-message ms-message-agent">
                <Bubble
                  avatar={{ icon: <SafetyCertificateOutlined />, className: 'ms-agent-avatar' }}
                  header={
                    <span className="ms-message-head">
                      <strong>审查状态</strong>
                      <span className="ms-mono">{detail.runs.length} 次运行</span>
                    </span>
                  }
                  variant="borderless"
                  content={
                    <div className="ms-agent-content">
                      <div className="ms-agent-status-title">
                        {detail.import_status === 'ready'
                          ? <CheckCircleOutlined style={{ color: 'var(--ms-success-text)' }} />
                          : detail.import_status === 'importing'
                            ? <MsLoader kind="ring" small label="导入中" />
                            : <CloseCircleOutlined style={{ color: 'var(--ms-error-text)' }} />}
                        <strong>{importStatusText[detail.import_status]}</strong>
                      </div>
                      {detail.import_status !== 'failed' && (
                        <p>{detail.import_status === 'ready'
                          ? '源码快照已保存，可以核对本次提交的完整信息。'
                          : '正在校验并保存源码，请不要重复提交。'}</p>
                      )}
                      {detail.import_status === 'failed' && (
                        <div className="ms-code-block">
                          <div className="ms-code-bar">
                            <span className="ms-mono">import error</span>
                            <CopyButton text={detail.import_error ?? ''} label="复制错误信息" showLabel />
                          </div>
                          <pre className="ms-mono">{detail.import_error || '服务端未返回失败原因'}</pre>
                        </div>
                      )}
                      <dl className="ms-snapshot-card">
                        <div><dt>创建时间</dt><dd className="ms-mono">{formatTime(detail.created_at)}</dd></div>
                        <div><dt>分析范围</dt><dd>整个源码快照</dd></div>
                        {detail.file_count !== undefined && <div><dt>文件数量</dt><dd className="ms-mono">{detail.file_count}</dd></div>}
                        {detail.snapshot_digest && (
                          <div>
                            <dt>快照摘要</dt>
                            <dd className="ms-mono ms-digest">
                              <span title={detail.snapshot_digest}>{detail.snapshot_digest.slice(0, 16)}…</span>
                              <CopyButton text={detail.snapshot_digest} label="复制完整摘要" />
                            </dd>
                          </div>
                        )}
                      </dl>
                      {detail.runs.length === 0 ? (
                        <p className="ms-chat-meta">审查运行尚未创建，当前状态不会标记为审查完成。</p>
                      ) : (
                        <div className="ms-run-list">
                          {detail.runs.map((run, index) => {
                            const status = runStatusView(run.status);
                            return (
                              <button
                                type="button"
                                key={run.id}
                                className="ms-run-item"
                                aria-pressed={selectedRun?.id === run.id}
                                title={`run ${run.id}${run.focus?.trim() ? ` · 重点：${run.focus}` : ''}`}
                                onClick={() => {
                                  setSelectedRunId(run.id);
                                  setEvidenceSelection(null);
                                }}
                              >
                                <span className="ms-run-index ms-mono">{String(index + 1).padStart(2, '0')}</span>
                                <span className="ms-run-label">第 {index + 1} 次审查</span>
                                <span className={`ms-run-status ms-run-status--${run.status}`}>
                                  {run.status === 'running' && <MsLoader kind="dots" label={status.label} />}
                                  {status.label}
                                </span>
                                <time className="ms-mono">{formatTime(run.started_at)}</time>
                              </button>
                            );
                          })}
                        </div>
                      )}
                      {selectedRun && (selectedRun.status === 'running' ? (
                        <div className="ms-run-pending">
                          <MsLoader kind="wave" label="审查进行中" />
                          <p className="ms-chat-meta">审查进行中，报告尚未保存</p>
                        </div>
                      ) : (
                        <ReportSwitcher
                          key={selectedRun.id}
                          scanId={detail.id}
                          runId={selectedRun.id}
                          goal={detail.goal}
                          runs={detail.runs}
                          events={importEvents}
                          onOpenRef={setEvidenceSelection}
                        />
                      ))}
                      <EvidencePanel selection={evidenceSelection} onClose={() => setEvidenceSelection(null)} />
                      <div className="ms-events">
                        <div className="ms-events-head">
                          <span>执行记录</span>
                          {conn && (
                            <span className={`ms-conn${conn === 'connected' ? ' ms-conn--on' : ''}`}>
                              <i />{conn === 'connected' ? '实时' : '连接已断开，状态待更新'}
                            </span>
                          )}
                        </div>
                        {importEvents.length === 0 ? (
                          <p className="ms-events-empty">
                            {detail.import_status === 'importing' && <MsLoader kind="sweep" label="导入进行中" />}
                            {detail.import_status === 'importing' ? '正在等待导入事件…' : '暂无已保存事件'}
                          </p>
                        ) : (
                          <ol className="ms-events-list">
                            {importEvents.map((event) => (
                              <li key={event.seq}>
                                <span>
                  <span className="ms-mono ms-event-seq">#{event.seq}</span>
                  <span className={`ms-event-chip${eventTone[event.type] ? ` ms-event-chip--${eventTone[event.type]}` : ''}`}>
                    {eventLabels[event.type] ?? event.type}
                  </span>
                  {event.type === 'run.round' ? roundSummary(event.payload) : null}
                </span>
                                <time className="ms-mono" title={formatTime(event.createdAt)}>{clock(event.createdAt)}</time>
                              </li>
                            ))}
                          </ol>
                        )}
                      </div>
                    </div>
                  }
                  footer={<CopyButton text={statusSummary} label="复制状态摘要" />}
                  classNames={{ content: 'ms-agent-bubble', footer: 'ms-message-actions ms-message-actions--agent' }}
                />
              </div>
            </>
          )}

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
            onFollowUp={detail && detail.import_status === 'ready' ? submitFollowUp : undefined}
            onAttachmentChange={setHasAttachment}
            allowAttachment={!detail}
            blockedReason={composerBlocked}
            locked={sampleLoading !== null}
            sendKey={sendKey}
            scopeProjectId={scope === 'personal' ? undefined : scope}
            onTextSubmit={submitAgentFirstMessage}
          />
        </div>
      </div>
    </div>
  );
}
