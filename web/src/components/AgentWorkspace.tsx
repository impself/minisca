import { useEffect, useMemo, useRef, useState, type KeyboardEvent } from 'react';
import { Alert, App as AntApp, Button, Input, Select, Spin } from 'antd';
import { LoadingOutlined, SendOutlined } from '@ant-design/icons';
import { Bubble } from '@ant-design/x';
import { ScopeSelector, type Scope } from './ScopeSelector';
import {
  listModelProfiles,
  listProjects,
  type ModelProfile,
  type Project,
} from '../api';
import {
  AgentApiError,
  createAgentSession,
  sendAgentMessage,
  setAgentSessionModel,
  setAgentSessionProject,
  type AgentDetail,
  type AgentMessage,
} from '../agentApi';
import { subscribeAgentEvents, type AgentConnStatus } from '../agentEvents';
import type { SendKey } from './SettingsPanel';

interface AgentWorkspaceProps {
  detail: AgentDetail | null;
  detailError: string | null;
  loading: boolean;
  sendKey: SendKey;
  onRefresh: () => void;
  onNew: () => void;
  onSubmitted: (id: string) => void;
}

const starters = [
  '帮我梳理一次源码审查应该先看哪些位置',
  '解释一下候选、排除项和未决项的区别',
  '把下面这段需求整理成可执行的检查清单',
];

export function AgentWorkspace({
  detail,
  detailError,
  loading,
  sendKey,
  onRefresh,
  onNew,
  onSubmitted,
}: AgentWorkspaceProps) {
  const [draft, setDraft] = useState('');
  const [sending, setSending] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [messages, setMessages] = useState<AgentMessage[]>([]);
  const [conn, setConn] = useState<AgentConnStatus | null>(null);
  const { message } = AntApp.useApp();
  const [scope, setScope] = useState<Scope>('personal');
  const [projects, setProjects] = useState<Project[]>([]);
  const [profiles, setProfiles] = useState<ModelProfile[]>([]);
  const [configError, setConfigError] = useState<string | null>(null);
  const [savingProject, setSavingProject] = useState(false);
  const [savingModel, setSavingModel] = useState(false);
  const [projectsLoading, setProjectsLoading] = useState(false);
  const scrollRef = useRef<HTMLDivElement>(null);
  const stickToBottom = useRef(true);
  const createdIdRef = useRef<string | null>(null);
  const sessionId = detail?.session.id;

  useEffect(() => {
    let cancelled = false;
    setProjectsLoading(true);
    void Promise.all([listProjects(), listModelProfiles()])
      .then(([projectResult, modelProfiles]) => {
        if (cancelled) return;
        setProjects(projectResult.projects);
        setProfiles(modelProfiles);
        setProjectsLoading(false);
      })
      .catch((err: Error) => {
        if (!cancelled) {
          setConfigError(err.message || '配置列表加载失败');
          setProjectsLoading(false);
        }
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

  const enabledModels = useMemo(() => profiles.filter((profile) => profile.enabled), [profiles]);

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
    if (!sessionId) return;
    return subscribeAgentEvents(sessionId, (message) => {
      setMessages((current) => current.some((item) => item.id === message.id)
        ? current
        : [...current, message].sort((a, b) => a.seq - b.seq));
    }, setConn);
  }, [sessionId]);

  useEffect(() => {
    const element = scrollRef.current;
    if (element && stickToBottom.current) element.scrollTop = element.scrollHeight;
  }, [messages]);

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
    if (!content || sending) return;
    setDraft('');
    setSending(true);
    setError(null);
    try {
      const id = sessionId ?? createdIdRef.current ?? (await createAgentSession()).id;
      createdIdRef.current = sessionId ? null : id;
      const result = await sendAgentMessage(id, content, crypto.randomUUID());
      if (!sessionId) {
        createdIdRef.current = null;
        onSubmitted(id);
        return;
      }
      setMessages((current) => current.some((item) => item.id === result.message.id)
        ? current
        : [...current, result.message].sort((a, b) => a.seq - b.seq));
      onRefresh();
    } catch (err) {
      setDraft(content);
      setError(err instanceof AgentApiError ? err.message : '发送失败，请重试');
    } finally {
      setSending(false);
    }
  };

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

  if (!detail) {
    return (
      <div className="ms-chat ms-chat--welcome">
        <div className="ms-chat-messages">
          <div className="ms-chat-column">
            <div className="ms-welcome ms-agent-home">
              <div className="ms-agent-card">
                <span className="ms-agent-card-name">Agent 工作台</span>
                <h1>先聊问题,再核对证据</h1>
                <p>通用对话可直接提问;源码证据与审查报告仍在审查工作台。</p>
              </div>
              <ScopeSelector
                value={scope}
                onChange={setScope}
                projects={projects}
                loading={projectsLoading}
              />
              <p className="ms-chat-meta">
                尚未指定会话模型,将使用服务端默认模型;密钥来自服务端环境,页面不填写
                {enabledModels.length > 0
                  ? `。可用模型:${enabledModels.map((profile) => profile.name).join('、')}`
                  : '。当前没有已启用的模型配置'}
                。
              </p>
              {configError && <p className="ms-composer-error" role="alert">{configError}</p>}
              <div className="ms-starter-grid">
                {starters.map((text) => (
                  <button type="button" className="ms-starter" key={text} onClick={() => setDraft(text)}>
                    <span className="ms-starter-desc">{text}</span>
                  </button>
                ))}
              </div>
            </div>
          </div>
        </div>
        <div className="ms-chat-input-area">
          <div className="ms-chat-column">
            <AgentComposer
              draft={draft}
              onDraft={setDraft}
              onKeyDown={onKeyDown}
              onSend={() => void submit()}
              sending={sending}
              sendKey={sendKey}
              placeholder="输入问题，发送后创建一条新的通用会话"
            />
            {error && <p className="ms-composer-error" role="alert">{error}</p>}
          </div>
        </div>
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
                content={<div className="ms-message-text">{message.content}</div>}
                classNames={{ content: message.role === 'user' ? 'ms-user-bubble' : 'ms-agent-bubble' }}
              />
            </div>
          ))}
          {messages.length === 0 && <p className="ms-chat-meta">还没有消息，发送第一条问题开始对话。</p>}
        </div>
      </div>
      <div className="ms-chat-input-area">
        <div className="ms-chat-column">
          <AgentComposer
            draft={draft}
            onDraft={setDraft}
            onKeyDown={onKeyDown}
            onSend={() => void submit()}
            sending={sending}
            sendKey={sendKey}
            placeholder="继续提问…"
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
  sending: boolean;
  sendKey: SendKey;
  placeholder: string;
}

function AgentComposer({
  draft, onDraft, onKeyDown, onSend, sending, sendKey, placeholder,
}: AgentComposerProps) {
  return (
    <div className="ms-composer ms-agent-composer">
      <div className="ms-composer-input">
        <Input.TextArea
          value={draft}
          onChange={(event) => onDraft(event.target.value)}
          onKeyDown={onKeyDown}
          placeholder={placeholder}
          autoSize={{ minRows: 2, maxRows: 8 }}
          aria-label="对话消息"
        />
      </div>
      <div className="ms-composer-toolbar">
        <span className="ms-chat-meta">
          {sendKey === 'enter' ? 'Enter 发送 · Shift+Enter 换行' : 'Ctrl/⌘+Enter 发送'}
        </span>
        <Button
          type="primary"
          icon={<SendOutlined />}
          loading={sending}
          disabled={!draft.trim()}
          onClick={onSend}
          className="ms-composer-send"
        >
          发送
        </Button>
      </div>
    </div>
  );
}
