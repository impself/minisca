import { useEffect, useMemo, useRef, useState, type KeyboardEvent } from 'react';
import { Alert, App as AntApp, Button, Input, Popover, Select, Spin, Tooltip } from 'antd';
import { ArrowUpOutlined, BulbOutlined, LoadingOutlined } from '@ant-design/icons';
import { Bubble } from '@ant-design/x';
import {
  listModelProfiles,
  type ModelProfile,
  type Project,
} from '../api';
import {
  AgentApiError,
  sendAgentMessageStream,
  setAgentSessionModel,
  setAgentSessionProject,
  stopAgentCall,
  type AgentDetail,
  type AgentMessage,
} from '../agentApi';
import { subscribeAgentEvents, type AgentConnStatus } from '../agentEvents';
import { AgentMarkdown } from './AgentMarkdown';
import { ReasoningBlock } from './ReasoningBlock';
import { MsLoader } from './MsLoader';
import type { SendKey } from './SettingsPanel';

interface AgentWorkspaceProps {
  detail: AgentDetail | null;
  detailError: string | null;
  loading: boolean;
  sendKey: SendKey;
  projects: Project[];
  onRefresh: () => void;
  onNew: () => void;
}

export function AgentWorkspace({
  detail,
  detailError,
  loading,
  sendKey,
  projects,
  onRefresh,
  onNew,
}: AgentWorkspaceProps) {
  const [draft, setDraft] = useState('');
  const [sending, setSending] = useState(false);
  // 已发出停止请求、等待流式响应带着已保存的部分回复结束。
  const [stopping, setStopping] = useState(false);
  const [streamingReply, setStreamingReply] = useState<{
    userContent: string;
    reasoning: string;
    content: string;
    phase: 'thinking' | 'answering';
  } | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [messages, setMessages] = useState<AgentMessage[]>([]);
  const [conn, setConn] = useState<AgentConnStatus | null>(null);
  const { message } = AntApp.useApp();
  const [profiles, setProfiles] = useState<ModelProfile[]>([]);
  const [configError, setConfigError] = useState<string | null>(null);
  const [savingProject, setSavingProject] = useState(false);
  const [savingModel, setSavingModel] = useState(false);
  const scrollRef = useRef<HTMLDivElement>(null);
  const stickToBottom = useRef(true);
  const sessionId = detail?.session.id;
  const serverGenerating = Boolean(
    detail?.generating || detail?.model_calls.some((call) => call.status === 'authorized'),
  );
  const isGenerating = sending || serverGenerating;
  const sendingRef = useRef(sending);
  sendingRef.current = sending;
  const refreshRef = useRef(onRefresh);
  refreshRef.current = onRefresh;

  useEffect(() => {
    let cancelled = false;
    void listModelProfiles()
      .then((modelProfiles) => {
        if (!cancelled) setProfiles(modelProfiles);
      })
      .catch((err: Error) => {
        if (!cancelled) setConfigError(err.message || '模型配置加载失败');
      });
    return () => { cancelled = true; };
  }, []);

  const projectOptions = useMemo(
    () => [
      { value: '', label: '未指定项目' },
      ...projects.map((project) => ({ value: project.id, label: project.name })),
    ],
    [projects],
  );

  const modelOptions = useMemo(
    () => [
      { value: '', label: '服务端默认模型' },
      ...profiles.map((profile) => ({
        value: profile.id,
        label: `${profile.name} · ${profile.model}${profile.enabled ? '' : '（已停用）'}`,
        disabled: !profile.enabled,
      })),
    ],
    [profiles],
  );

  const changeProject = async (value: string) => {
    if (!sessionId || savingProject) return;
    setSavingProject(true);
    try {
      await setAgentSessionProject(sessionId, value);
      onRefresh();
    } catch (err) {
      message.error(err instanceof AgentApiError ? err.message : '项目保存失败');
    } finally {
      setSavingProject(false);
    }
  };

  const changeModel = async (value: string) => {
    if (!sessionId || savingModel) return;
    setSavingModel(true);
    try {
      await setAgentSessionModel(sessionId, value);
      onRefresh();
    } catch (err) {
      message.error(err instanceof AgentApiError ? err.message : '模型保存失败');
    } finally {
      setSavingModel(false);
    }
  };

  useEffect(() => {
    setMessages(detail?.messages ?? []);
    setError(null);
  }, [detail]);

  useEffect(() => {
    setStopping(false);
    setStreamingReply(null);
  }, [sessionId]);

  useEffect(() => {
    if (!sessionId) return;
    return subscribeAgentEvents(sessionId, (msg) => {
      setMessages((current) => (current.some((item) => item.id === msg.id)
        ? current
        : [...current, msg].sort((a, b) => a.seq - b.seq)));
      // 刷新或切回会话后在途回复完成：由事件触发重取，及时清除停止按钮并同步用量。
      if (msg.role === 'assistant' && !sendingRef.current) {
        refreshRef.current();
      }
    }, setConn);
  }, [sessionId]);

  useEffect(() => {
    const element = scrollRef.current;
    if (element && stickToBottom.current) element.scrollTop = element.scrollHeight;
  }, [messages, streamingReply]);

  const usage = useMemo(() => {
    const calls = detail?.model_calls ?? [];
    const tokens = calls.reduce(
      (sum, call) => sum + (call.prompt_tokens ?? 0) + (call.completion_tokens ?? 0), 0,
    );
    const unknown = calls.filter((call) => call.prompt_tokens == null || call.completion_tokens == null).length;
    return { count: calls.length, tokens, unknown };
  }, [detail]);

  const submit = async () => {
    const content = draft.trim();
    if (!content || isGenerating || !sessionId) return;
    setDraft('');
    setSending(true);
    setError(null);
    setStreamingReply({ userContent: content, reasoning: '', content: '', phase: 'thinking' });
    try {
      const result = await sendAgentMessageStream(sessionId, content, crypto.randomUUID(), (delta) => {
        setStreamingReply((current) => {
          if (!current) return current;
          const nextReasoning = current.reasoning + (delta.reasoning ?? '');
          const nextContent = current.content + (delta.content ?? '');
          const nextPhase = delta.content ? 'answering' : current.phase;
          return { ...current, reasoning: nextReasoning, content: nextContent, phase: nextPhase };
        });
      });
      setStreamingReply(null);
      setMessages((current) => current.some((item) => item.id === result.message.id)
        ? current
        : [...current, result.message].sort((a, b) => a.seq - b.seq));
      onRefresh();
    } catch (err) {
      setStreamingReply(null);
      setDraft(content);
      setError(err instanceof AgentApiError ? err.message : '发送失败，请重试');
    } finally {
      setSending(false);
    }
  };

  const stop = async () => {
    if (!sessionId || stopping) return;
    setStopping(true);
    try {
      await stopAgentCall(sessionId);
    } catch (err) {
      setStopping(false);
      // 若此时刚巧生成完毕，刷新详情以恢复正常状态。
      if (err instanceof AgentApiError && err.code === 'call_not_running') {
        refreshRef.current();
        return;
      }
      message.error(err instanceof AgentApiError ? err.message : '停止生成失败，请重试');
    }
  };

  // 回复结束后恢复发送按钮；停止请求失败时已在 catch 中复位。
  useEffect(() => {
    if (!isGenerating) setStopping(false);
  }, [isGenerating]);

  const onKeyDown = (event: KeyboardEvent<HTMLTextAreaElement>) => {
    if (event.key !== 'Enter' || event.nativeEvent.isComposing) return;
    const withModifier = event.ctrlKey || event.metaKey;
    if (sendKey === 'enter' ? !event.shiftKey : withModifier) {
      event.preventDefault();
      void submit();
    }
  };

  if (loading || detailError) {
    return (
      <div className="ms-chat-state">
        {loading ? (
          <><Spin indicator={<LoadingOutlined spin />} /><p>正在读取通用会话…</p></>
        ) : (
          <>
            <Alert type="error" showIcon message="无法打开会话" description={detailError} />
            <Button onClick={onRefresh}>重试</Button>
            <Button onClick={onNew}>新建对话</Button>
          </>
        )}
      </div>
    );
  }

  // 合一工作台：本组件只在已有通用会话时渲染；欢迎态由 ChatWorkspace 统一承担。
  if (!detail) {
    return (
      <div className="ms-chat-state">
        <Spin indicator={<LoadingOutlined spin />} />
        <p>正在读取会话…</p>
      </div>
    );
  }

  return (
    <div className="ms-chat ms-chat--thread">
      <div className="ms-agent-chat-bar">
        <span className="ms-agent-chat-title">{detail.session.title || '未命名对话'}</span>
        <div className="ms-agent-chat-selects">
          <span className="ms-agent-chat-field">
            项目
            <Select
              aria-label="会话所属项目"
              size="small"
              placeholder="选择项目"
              value={detail.session.project_id || undefined}
              options={projectOptions}
              loading={savingProject}
              disabled={savingProject}
              onChange={(value) => void changeProject(value)}
            />
          </span>
          <span className="ms-agent-chat-field">
            模型
            <Select
              aria-label="会话使用的模型配置"
              size="small"
              placeholder="服务端默认"
              value={detail.session.model_profile_id || undefined}
              options={modelOptions}
              loading={savingModel}
              disabled={savingModel}
              onChange={(value) => void changeModel(value)}
            />
          </span>
          {configError && <span className="ms-chat-meta" title={configError}>配置未加载</span>}
        </div>
        <span className="ms-agent-chat-usage ms-mono">
          调用 {usage.count} · {usage.tokens} tok{usage.unknown ? ` · ${usage.unknown} 条未知` : ''}
        </span>
        {conn && (
          <span className={`ms-conn${conn === 'connected' ? ' ms-conn--on' : ''}`}>
            <i />{conn === 'connected' ? '实时' : '连接已断开'}
          </span>
        )}
      </div>
      <div className="ms-chat-messages" ref={scrollRef} onScroll={() => {
        const element = scrollRef.current;
        if (element) stickToBottom.current = element.scrollHeight - element.scrollTop - element.clientHeight < 48;
      }}>
        <div className="ms-chat-column">
          {messages.map((message) => (
            <div className={`ms-message ms-message-${message.role}`} key={message.id}>
              <Bubble
                placement={message.role === 'user' ? 'end' : 'start'}
                avatar={message.role === 'assistant' ? { icon: <span className="ms-agent-chat-avatar">M</span> } : undefined}
                variant={message.role === 'user' ? 'filled' : 'borderless'}
                content={(
                  <div className="ms-agent-msg-stack">
                    {message.role === 'assistant' && message.reasoning && (
                      <ReasoningBlock reasoning={message.reasoning} />
                    )}
                    {message.role === 'assistant' ? (
                      <AgentMarkdown content={message.content} />
                    ) : (
                      <div className="ms-message-text">{message.content}</div>
                    )}
                  </div>
                )}
                classNames={{ content: message.role === 'user' ? 'ms-user-bubble' : 'ms-agent-bubble' }}
              />
            </div>
          ))}
          {streamingReply && (
            <>
              {!messages.some((m) => m.role === 'user' && m.content === streamingReply.userContent) && (
                <div className="ms-message ms-message-user">
                  <Bubble
                    placement="end"
                    variant="filled"
                    content={<div className="ms-message-text">{streamingReply.userContent}</div>}
                    classNames={{ content: 'ms-user-bubble' }}
                  />
                </div>
              )}
              <div className="ms-message ms-message-agent">
                <Bubble
                  placement="start"
                  avatar={{ icon: <span className="ms-agent-chat-avatar">M</span> }}
                  variant="borderless"
                  content={(
                    <div className="ms-agent-msg-stack">
                      {(streamingReply.reasoning || streamingReply.phase === 'thinking') && (
                        <ReasoningBlock
                          reasoning={streamingReply.reasoning}
                          streaming={streamingReply.phase === 'thinking'}
                        />
                      )}
                      {streamingReply.content ? (
                        <AgentMarkdown content={streamingReply.content} streaming />
                      ) : (
                        !streamingReply.reasoning && (
                          <div className="ms-stream-live-row">
                            <MsLoader kind="dots" label="等待模型输出" />
                            <span>正在连接模型并流式生成…</span>
                          </div>
                        )
                      )}
                    </div>
                  )}
                  classNames={{ content: 'ms-agent-bubble' }}
                />
              </div>
            </>
          )}
          {serverGenerating && !streamingReply && (
            <div className="ms-message ms-message-agent">
              <Bubble
                placement="start"
                avatar={{ icon: <span className="ms-agent-chat-avatar">M</span> }}
                variant="borderless"
                content={(
                  <div className="ms-stream-live-row">
                    <MsLoader kind="dots" label="回复生成中" />
                    <span>正在后台继续生成回复，可点击下方「停止」中断并保留已生成内容…</span>
                  </div>
                )}
                classNames={{ content: 'ms-agent-bubble' }}
              />
            </div>
          )}
          {messages.length === 0 && !streamingReply && !serverGenerating && (
            <p className="ms-chat-meta">还没有消息，发送第一条问题开始对话。</p>
          )}
        </div>
      </div>
      <div className="ms-chat-input-area">
        <div className="ms-chat-column">
          <AgentComposer
            draft={draft}
            onDraft={setDraft}
            onKeyDown={onKeyDown}
            onSend={() => void submit()}
            onStop={() => void stop()}
            sending={isGenerating}
            stopping={stopping}
            sendKey={sendKey}
            placeholder={isGenerating ? '回复生成中，可点击停止或等待完成…' : '继续提问…'}
          />
          {error && <p className="ms-composer-error" role="alert">{error}</p>}
        </div>
      </div>
    </div>
  );
}

interface AgentComposerProps {
  draft: string;
  onDraft: (value: string) => void;
  onKeyDown: (event: KeyboardEvent<HTMLTextAreaElement>) => void;
  onSend: () => void;
  // 生成期间显示停止按钮；停止后已生成的内容会保留。
  onStop: () => void;
  sending: boolean;
  stopping: boolean;
  sendKey: SendKey;
  placeholder: string;
}

const agentPromptTemplates = [
  {
    key: 'audit-snippet',
    label: '排查代码片段隐患',
    desc: '结合输入来源、鉴权边界与危险调用逐项核查',
    text: '请分析以下源码片段可能存在的安全隐患，逐条给出风险位置、成立条件与最小修复方案：\n\n```\n\n```',
  },
  {
    key: 'minimal-patch',
    label: '给出最小修复补丁',
    desc: '不改变现有接口，说明修复原因与回归验证方法',
    text: '针对上述问题，请给出最小改动的安全修复补丁，并说明为什么能消除该风险以及如何测试验证。',
  },
  {
    key: 'trace-exploit',
    label: '梳理利用链与前置条件',
    desc: '区分代码事实、触发前提与未知部分',
    text: '请梳理该漏洞的完整触发路径、攻击者前置条件与潜在影响范围，没有源码依据的部分请明确标注为推断或未知。',
  },
  {
    key: 'authz-boundary',
    label: '核对鉴权与越权边界',
    desc: '检查认证拦截、资源归属校验与异常分支',
    text: '请重点核对以下接口的身份认证、角色权限与资源归属（IDOR）校验，列出可能被绕过的路径。',
  },
];

function AgentComposer({
  draft, onDraft, onKeyDown, onSend, onStop, sending, stopping, sendKey, placeholder,
}: AgentComposerProps) {
  const [tplOpen, setTplOpen] = useState(false);
  return (
    <div className="ms-composer ms-agent-composer">
      <Input.TextArea
        value={draft}
        onChange={(event) => onDraft(event.target.value)}
        onKeyDown={onKeyDown}
        placeholder={placeholder}
        autoSize={{ minRows: 2, maxRows: 8 }}
        variant="borderless"
        aria-label="对话消息"
        className="ms-composer-area"
      />
      <div className="ms-composer-toolbar">
        <Popover
          trigger="click"
          placement="topLeft"
          arrow={false}
          open={tplOpen}
          onOpenChange={setTplOpen}
          content={
            <div className="ms-skill-pop">
              <p className="ms-skill-pop-title">安全分析提问模板</p>
              <div className="ms-skill-pop-group">
                {agentPromptTemplates.map((tpl) => (
                  <button
                    key={tpl.key}
                    type="button"
                    className="ms-agent-tpl-item"
                    onClick={() => {
                      onDraft(draft.trim() ? `${draft.trimEnd()}\n\n${tpl.text}` : tpl.text);
                      setTplOpen(false);
                    }}
                  >
                    <span className="ms-skill-pop-name">{tpl.label}</span>
                    <span className="ms-skill-pop-desc">{tpl.desc}</span>
                  </button>
                ))}
              </div>
            </div>
          }
        >
          <button type="button" className="ms-tool-pill ms-tool-pill--text" aria-label="插入提问模板" disabled={sending}>
            <BulbOutlined />
            <span className="ms-tool-pill-label">提问模板</span>
          </button>
        </Popover>
        <span className="ms-composer-spacer" />
        {draft.length > 0 && (
          <span className="ms-char-count ms-mono" aria-label={`已输入 ${draft.length} 字`}>{draft.length} 字</span>
        )}
        {sending ? (
          <Tooltip title="停止生成，已生成的内容会保留" placement="top">
            <button
              type="button"
              className="ms-composer-stop"
              aria-label="停止生成"
              disabled={stopping}
              onClick={onStop}
            >
              <span className="ms-composer-stop-sq" aria-hidden="true" />
              <span>{stopping ? '停止中…' : '停止'}</span>
            </button>
          </Tooltip>
        ) : (
          <button
            type="button"
            className="ms-composer-send"
            aria-label="发送"
            disabled={!draft.trim()}
            onClick={onSend}
          >
            <ArrowUpOutlined />
          </button>
        )}
      </div>
      <div className="ms-composer-bottom">
        {sendKey === 'enter' ? 'Enter 发送 · Shift + Enter 换行' : 'Ctrl / ⌘ + Enter 发送 · Enter 换行'}
      </div>
    </div>
  );
}
