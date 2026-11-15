import { useEffect, useRef, useState } from 'react';
import { Alert, App as AntApp, Button, Spin, Tag, Typography } from 'antd';
import {
  BugOutlined,
  CheckCircleOutlined,
  CheckOutlined,
  CopyOutlined,
  FileSearchOutlined,
  FileZipOutlined,
  KeyOutlined,
  LoadingOutlined,
  LockOutlined,
  SafetyCertificateOutlined,
} from '@ant-design/icons';
import { Bubble } from '@ant-design/x';
import { Composer } from './Composer';
import { formatTime } from '../format';
import type { ScanDetail } from '../api';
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
};

const suggestions = [
  {
    icon: <KeyOutlined />,
    title: '核对鉴权与会话管理',
    description: '登录流程、令牌校验、权限绕过与会话失效',
    prompt: '请重点核对鉴权与会话管理：登录流程、令牌校验、权限绕过风险以及会话失效路径，并给出对应文件与代码位置。',
  },
  {
    icon: <BugOutlined />,
    title: '排查输入校验与注入',
    description: '参数校验、SQL / 命令注入与输出编码',
    prompt: '请排查输入校验与注入风险：外部参数校验、SQL 与命令注入、路径穿越以及输出编码，并标注可复现的代码位置。',
  },
  {
    icon: <LockOutlined />,
    title: '审阅敏感信息处理',
    description: '硬编码密钥、日志泄露与敏感数据落盘',
    prompt: '请审阅敏感信息处理：硬编码密钥与凭据、日志中的敏感字段、敏感数据落盘与传输保护，逐条列出证据。',
  },
  {
    icon: <FileSearchOutlined />,
    title: '梳理错误处理与日志',
    description: '异常分支、错误码一致性与日志可追溯性',
    prompt: '请梳理错误处理与日志：未处理的异常分支、错误码一致性、失败回退路径以及日志的可追溯性。',
  },
] as const;

function CopyMessage({ content }: { content: string }) {
  const { message } = AntApp.useApp();
  const [copied, setCopied] = useState(false);

  const copy = async () => {
    try {
      await navigator.clipboard.writeText(content);
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1500);
      message.success('已复制消息');
    } catch {
      message.error('复制失败，请手动选择文本');
    }
  };

  return (
    <Button
      type="text"
      size="small"
      icon={copied ? <CheckOutlined /> : <CopyOutlined />}
      aria-label={copied ? '消息已复制' : '复制消息'}
      title={copied ? '已复制' : '复制消息'}
      onClick={() => void copy()}
    />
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
  }, [detail, messages.length]);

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
    setMessages((current) => [...current, { id: crypto.randomUUID(), content }]);
  };

  const useSuggestion = (text: string) => {
    setPrompt(text);
    window.requestAnimationFrame(() => {
      (document.querySelector('.ms-sender-input') as HTMLElement | null)?.focus();
    });
  };

  if (loading || detailError) {
    return (
      <div className="ms-chat-state">
        {loading ? (
          <><Spin indicator={<LoadingOutlined spin />} /><p>正在读取会话与快照信息…</p></>
        ) : (
          <>
            <Alert type="error" showIcon message="无法打开会话" description={detailError} />
            <Button onClick={onNewScan}>返回新审查</Button>
          </>
        )}
      </div>
    );
  }

  return (
    <div className={`ms-chat ${hasThread ? 'ms-chat--thread' : 'ms-chat--welcome'}`}>
      <div className="ms-chat-messages" ref={scrollRef} onScroll={handleScroll}>
        {!hasThread && (
          <div className="ms-welcome">
            <div className="ms-welcome-logo"><SafetyCertificateOutlined /></div>
            <p className="ms-welcome-eyebrow">Source Code Audit Workspace</p>
            <h1>想从哪一处开始<span>核对</span>？</h1>
            <p className="ms-welcome-subtitle">
              上传一个 ZIP 源码包，再告诉我审查重点。MiniSCA 会保留原始需求与快照证据，不臆造结论。
            </p>
            <div className="ms-suggestion-row">
              {suggestions.map((item) => (
                <button
                  type="button"
                  className="ms-suggestion"
                  key={item.title}
                  title={item.description}
                  onClick={() => useSuggestion(item.prompt)}
                >
                  {item.icon}
                  <span>{item.title}</span>
                </button>
              ))}
            </div>
            <p className="ms-welcome-hint">选择一个重点开始，或直接拖入 ZIP</p>
          </div>
        )}

        {detail && (
          <>
            <div className="ms-message ms-message-user">
              <Bubble
                placement="end"
                content={
                  <div className="ms-user-content">
                    <div className="ms-message-file"><FileZipOutlined /> ZIP 源码快照</div>
                    <div className="ms-message-text">{detail.goal || '未填写额外需求'}</div>
                  </div>
                }
                footer={<CopyMessage content={detail.goal || '未填写额外需求'} />}
                classNames={{ content: 'ms-user-bubble', footer: 'ms-message-actions' }}
              />
            </div>
            <div className="ms-message ms-message-agent">
              <Bubble
                avatar={{ icon: <SafetyCertificateOutlined />, className: 'ms-agent-avatar' }}
                header={<span className="ms-message-author">MiniSCA</span>}
                variant="borderless"
                content={
                  <div className="ms-agent-content">
                    <div className="ms-agent-status-title">
                      {detail.import_status === 'ready' ? <CheckCircleOutlined /> : detail.import_status === 'importing' ? <LoadingOutlined spin /> : <FileZipOutlined />}
                      <strong>{importStatusText[detail.import_status]}</strong>
                      <Tag color={detail.import_status === 'ready' ? 'success' : detail.import_status === 'failed' ? 'error' : 'processing'}>
                        {detail.import_status}
                      </Tag>
                    </div>
                    {detail.import_status === 'failed' ? (
                      <Alert
                        type="error"
                        showIcon
                        message="导入未完成"
                        description={<Typography.Text copyable>{detail.import_error}</Typography.Text>}
                      />
                    ) : (
                      <p>{detail.import_status === 'ready'
                        ? '源码快照已保存，可以核对本次提交的完整信息。'
                        : '正在校验并保存源码，请不要重复提交。'}</p>
                    )}
                    <div className="ms-snapshot-card">
                      <div><span>创建时间</span><strong>{formatTime(detail.created_at)}</strong></div>
                      <div><span>分析范围</span><strong>整个源码快照</strong></div>
                      {detail.file_count !== undefined && <div><span>文件数量</span><strong>{detail.file_count} 个文件</strong></div>}
                      {detail.snapshot_digest && (
                        <div><span>快照摘要</span><Typography.Text code copyable={{ text: detail.snapshot_digest, tooltips: ['复制完整摘要', '已复制完整摘要'] }}>{detail.snapshot_digest.slice(0, 16)}…</Typography.Text></div>
                      )}
                    </div>
                    {detail.runs.length === 0 ? (
                      <p className="ms-chat-meta">审查运行尚未创建，当前状态不会标记为审查完成。</p>
                    ) : (
                      <div className="ms-run-list">
                        {detail.runs.map((run) => (
                          <div key={run.id}><span>运行 {run.id.slice(0, 8)}…</span><Tag>{run.status}</Tag><time>{formatTime(run.started_at)}</time></div>
                        ))}
                      </div>
                    )}
                    <div className="ms-events">
                      <div className="ms-events-head">
                        <span>导入事件</span>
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
                          {importEvents.map((event) => (
                            <li key={event.seq}>
                              <span>#{event.seq} {eventLabels[event.type] ?? event.type}</span>
                              <time>{formatTime(event.createdAt)}</time>
                            </li>
                          ))}
                        </ol>
                      )}
                    </div>
                  </div>
                }
                classNames={{ content: 'ms-agent-bubble' }}
              />
            </div>
          </>
        )}

        {messages.map((item) => (
          <div className="ms-message ms-message-user" key={item.id}>
            <Bubble
              placement="end"
              content={<div className="ms-message-text">{item.content}</div>}
              footer={<><span className="ms-draft-label">页面草稿</span><CopyMessage content={item.content} /></>}
              classNames={{ content: 'ms-user-bubble', footer: 'ms-message-actions' }}
            />
          </div>
        ))}
      </div>

      <div className="ms-chat-input-area">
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
  );
}
