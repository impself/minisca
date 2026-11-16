import { useEffect, useRef, useState } from 'react';
import { Alert, App as AntApp, Button, Spin } from 'antd';
import {
  CheckCircleOutlined,
  CheckOutlined,
  CloseCircleOutlined,
  CopyOutlined,
  FileZipOutlined,
  LoadingOutlined,
  SafetyCertificateOutlined,
} from '@ant-design/icons';
import { Bubble } from '@ant-design/x';
import { Composer } from './Composer';
import { formatTime, runStatusView } from '../format';
import { presetIcon, usePresets } from '../presets';
import { ApiError, createSampleScan, type EvidenceDetail, type ScanDetail } from '../api';
import { EvidencePanel, ReportView } from './ReportView';
import { subscribeScanEvents, type EventConnStatus, type ScanEventMsg } from '../events';
import type { SendKey } from './SettingsPanel';

interface ChatWorkspaceProps {
  detail: ScanDetail | null;
  detailError: string | null;
  loading: boolean;
  sendKey: SendKey;
  onSubmitted: (scanId: string) => void;
  onNewScan: () => void;
  onRefreshDetail: () => void;
}

interface DraftMessage {
  id: string;
  content: string;
  createdAt: number;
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

// roundSummary 把 run.round 事件的 payload 摘成一行：轮次·状态 + 行动
// 与 token 用量；思考链（reasoning_excerpt）放悬浮提示。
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

const clock = (value: string | number) =>
  new Date(value).toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit', hour12: false });

export function CopyButton({ text, label, showLabel = false }: { text: string; label: string; showLabel?: boolean }) {
  const { message } = AntApp.useApp();
  const [copied, setCopied] = useState(false);

  const copy = async () => {
    try {
      await navigator.clipboard.writeText(text);
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1500);
    } catch {
      message.error('复制失败，请手动选择文本');
    }
  };

  return (
    <Button
      type="text"
      size="small"
      icon={copied ? <CheckOutlined /> : <CopyOutlined />}
      aria-label={copied ? '已复制' : label}
      title={copied ? '已复制' : label}
      onClick={() => void copy()}
    >
      {showLabel && (copied ? '已复制' : label)}
    </Button>
  );
}

export function ChatWorkspace({
  detail,
  detailError,
  loading,
  sendKey,
  onSubmitted,
  onNewScan,
  onRefreshDetail,
}: ChatWorkspaceProps) {
  const [messages, setMessages] = useState<DraftMessage[]>([]);
  const [prompt, setPrompt] = useState('');
  const [importEvents, setImportEvents] = useState<ScanEventMsg[]>([]);
  const [conn, setConn] = useState<EventConnStatus | null>(null);
  const scrollRef = useRef<HTMLDivElement>(null);
  const stickToBottom = useRef(true);
  const refreshRef = useRef(onRefreshDetail);
  refreshRef.current = onRefreshDetail;
  const hasThread = Boolean(detail || messages.length);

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
  }, [detail, messages.length, importEvents.length]);

  // 订阅当前会话的持久事件：按 seq 去重（重连重放安全），终态事件
  // 每个会话只触发一次详情刷新——重放再次到达时不再刷新，否则会形成
  // "刷新→重订阅→重放→再刷新"的自激循环。回调经 ref 引用，订阅生命周期
  // 只跟随会话编号。
  const scanId = detail?.id;
  const terminalSeen = useRef<string | null>(null);
  useEffect(() => {
    if (!scanId) return;
    terminalSeen.current = null;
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
          (event.type === 'import.completed' || event.type === 'import.failed') &&
          terminalSeen.current !== scanId
        ) {
          terminalSeen.current = scanId;
          refreshRef.current();
        }
      },
      setConn,
    );
    return close;
  }, [scanId]);

  const addDraft = (content: string) => {
    setMessages((current) => [...current, { id: crypto.randomUUID(), content, createdAt: Date.now() }]);
  };

  const fillStarter = (text: string) => {
    setPrompt(text);
    window.requestAnimationFrame(() => {
      (document.querySelector('.ms-sender-input') as HTMLElement | null)?.focus();
    });
  };

  // samples 演示样例：一键导入公开源码并进入同一执行路径。
  const demoSamples = [
    { name: 'dropnote', label: 'dropnote', lang: 'Go', desc: '文本片段分享服务' },
    { name: 'logdigest', label: 'logdigest', lang: 'Python', desc: '访问日志摘要工具' },
    { name: 'tokenvault', label: 'tokenvault', lang: 'Java', desc: '令牌保险箱' },
  ];
  const [sampleLoading, setSampleLoading] = useState<string | null>(null);
  const [evidenceDetail, setEvidenceDetail] = useState<EvidenceDetail | null>(null);
  const [sampleError, setSampleError] = useState<string | null>(null);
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
  const presets = usePresets();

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

  const goalText = detail?.goal || '未填写额外需求';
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
              <div className="ms-agent-card">
                <span className="ms-agent-card-avatar"><SafetyCertificateOutlined /></span>
                <div className="ms-agent-card-name">MiniSCA 审查 Agent</div>
                <h1>审查源码，逐条核对证据</h1>
                <p>上传一个 ZIP，可填写希望重点检查的内容。</p>
                <ol className="ms-welcome-steps">
                  <li><span className="ms-mono">1</span>提交源码</li>
                  <li><span className="ms-mono">2</span>查看审查记录</li>
                  <li><span className="ms-mono">3</span>核对报告与原文</li>
                </ol>
              </div>
              <div className="ms-starter-grid">
                {presets.map((item, index) => (
                  <button
                    type="button"
                    className="ms-starter"
                    key={`${item.title}:${index}`}
                    onClick={() => fillStarter(item.prompt)}
                  >
                    <span className="ms-starter-title">{presetIcon(item.iconKey)}{item.title}</span>
                    <span className="ms-starter-desc">{item.description}</span>
                  </button>
                ))}
              </div>
              <div className="ms-sample-row">
                <span className="ms-sample-label">没有源码？试用内置样例：</span>
                {demoSamples.map((item) => (
                  <button
                    type="button"
                    key={item.name}
                    className="ms-sample-chip"
                    disabled={sampleLoading !== null}
                    onClick={() => void submitSample(item.name)}
                  >
                    {sampleLoading === item.name ? '导入中…' : `${item.label}`}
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
              {detail.import_status === 'ready' && (
                <div className="ms-message ms-message-agent">
                  <Bubble
                    avatar={{ icon: <SafetyCertificateOutlined />, className: 'ms-agent-avatar' }}
                    header={
                      <span className="ms-message-head">
                        <strong>MiniSCA Agent</strong>
                        <span className="ms-mono">边界契约</span>
                      </span>
                    }
                    variant="borderless"
                    content={
                      <div className="ms-boundary">
                        <ul className="ms-boundary-list">
                          <li>
                            <span className="ms-boundary-key">只读快照</span>
                            <span className="ms-boundary-value">
                              {(detail.snapshot_digest ?? '').slice(0, 8) || '—'}
                              {detail.file_count !== undefined && ` · ${detail.file_count} 个文件`}
                              ；审查过程不执行被审代码的任何构建或测试。
                            </span>
                          </li>
                          <li>
                            <span className="ms-boundary-key">硬隔离</span>
                            <span className="ms-boundary-value">
                              供应商密钥、人工标签与数据库凭据对 Agent 不可见；快照外路径一律拒绝。
                            </span>
                          </li>
                          <li>
                            <span className="ms-boundary-key">分析范围</span>
                            <span className="ms-boundary-value">
                              {goalText.trim() ? `用户重点：${goalText.trim()}` : '整个快照（默认全量）'}
                            </span>
                          </li>
                          <li>
                            <span className="ms-boundary-key">证据要求</span>
                            <span className="ms-boundary-value">
                              候选必须引用实际读到的文件与行号；未读内容不得作为结论依据。
                            </span>
                          </li>
                        </ul>
                      </div>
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
                      <strong>MiniSCA Agent</strong>
                      {detail.file_count !== undefined && <span className="ms-mono">{detail.file_count} files</span>}
                    </span>
                  }
                  variant="borderless"
                  content={
                    <div className="ms-agent-content">
                      <div className="ms-agent-status-title">
                        {detail.import_status === 'ready'
                          ? <CheckCircleOutlined style={{ color: 'var(--ms-success-text)' }} />
                          : detail.import_status === 'importing'
                            ? <LoadingOutlined spin />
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
                          {detail.runs.map((run) => {
                            const status = runStatusView(run.status);
                            return (
                              <div key={run.id}>
                                <span className="ms-mono">run {run.id.slice(0, 8)}</span>
                                <span
                                  className="ms-run-status"
                                  style={status.color ? { color: status.color } : undefined}
                                >
                                  {status.label}
                                </span>
                                <time className="ms-mono">{formatTime(run.started_at)}</time>
                              </div>
                            );
                          })}
                        </div>
                      )}
                      {detail.runs
                        .filter((run) => run.status === 'completed')
                        .slice(0, 1)
                        .map((run) => (
                          <ReportView key={run.id} scanId={detail.id} runId={run.id} onOpenRef={setEvidenceDetail} />
                        ))}
                      <EvidencePanel detail={evidenceDetail} onClose={() => setEvidenceDetail(null)} />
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
                            {detail.import_status === 'importing' ? '正在等待导入事件…' : '暂无已保存事件'}
                          </p>
                        ) : (
                          <ol className="ms-events-list">
                            {importEvents.map((event) => {
                              const reasoning = event.type === 'run.round'
                                && typeof event.payload.reasoning_excerpt === 'string'
                                ? event.payload.reasoning_excerpt : '';
                              return (
                              <li key={event.seq}>
                                <span
                                  title={reasoning || undefined}
                                ><span className="ms-mono ms-event-seq">#{event.seq}</span>{event.type === 'run.round' ? roundSummary(event.payload) : (eventLabels[event.type] ?? event.type)}</span>
                                <time className="ms-mono" title={formatTime(event.createdAt)}>{clock(event.createdAt)}</time>
                              </li>
                              );
                            })}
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

          {messages.map((item) => (
            <div className="ms-message ms-message-user" key={item.id}>
              <Bubble
                placement="end"
                header={
                  <span className="ms-message-head">
                    <span className="ms-draft-label">页面草稿</span>
                    <time className="ms-mono">{clock(item.createdAt)}</time>
                    <span className="ms-user-avatar">你</span>
                  </span>
                }
                content={<div className="ms-message-text">{item.content}</div>}
                footer={<CopyButton text={item.content} label="复制消息" />}
                classNames={{ content: 'ms-user-bubble', footer: 'ms-message-actions' }}
              />
            </div>
          ))}
        </div>
      </div>

      <div className="ms-chat-input-area">
        <div className="ms-chat-column">
          {messages.length > 0 && (
            <div className="ms-draft-notice">纯文本仅作为当前页面草稿展示，不会创建运行或触发模型调用。</div>
          )}
          <Composer
            prompt={prompt}
            onPromptChange={setPrompt}
            onSubmitted={onSubmitted}
            onMessage={addDraft}
            allowAttachment={!detail}
            sendKey={sendKey}
          />
        </div>
      </div>
    </div>
  );
}
