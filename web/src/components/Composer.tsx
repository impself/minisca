import { type ComponentRef, useEffect, useRef, useState, type DragEvent, type KeyboardEvent } from 'react';
import { App as AntApp, Checkbox, Input, Popover, Tooltip, Typography } from 'antd';
import {
  AimOutlined,
  ArrowUpOutlined,
  CloseOutlined,
  FileZipOutlined,
  ThunderboltOutlined,
  UploadOutlined,
} from '@ant-design/icons';
import { ApiError, createScan, type Skill } from '../api';
import { presetIcon } from '../presets';
import type { SendKey } from './SettingsPanel';

const maxZipBytes = 100 * 1024 * 1024;

const scopeTemplates = [
  {
    key: 'focus-auth',
    label: '重点检查认证与越权',
    desc: '优先调查身份认证、会话校验与水平/垂直权限控制',
    snippet: '重点检查身份认证、权限校验与敏感操作越权风险。',
  },
  {
    key: 'trace-sink',
    label: '跨文件污点与输入验证',
    desc: '核查入口参数到执行汇聚点的传递路径与已有净化保护',
    snippet: '重点追踪外部可控输入到文件、命令或数据库操作汇聚点的跨文件调用链与已有保护。',
  },
];

interface ComposerProps {
  skills: Skill[];
  selectedSkillIds: string[];
  onSkillChange: (ids: string[]) => void;
  prompt: string;
  onPromptChange: (value: string) => void;
  onSubmitted: (scanId: string) => void;
  /** 会话内的后续提交：以文本为补充重点发起一次新的审查。 */
  onFollowUp?: (focus: string, skillIds: string[]) => Promise<void>;
  onAttachmentChange?: (hasFile: boolean) => void;
  /** 范围草稿（分析对象/禁止读取）出现或清空时通知上层：样例快捷入口不支持自定义范围，需据此禁用。 */
  onScopeDraftChange?: (hasScope: boolean) => void;
  allowAttachment?: boolean;
  /** 非空时禁用发送并展示原因（如审查进行中）。 */
  blockedReason?: string;
  locked?: boolean;
  sendKey: SendKey;
  /** 新会话挂入的项目编号；个人范围时不带。 */
  scopeProjectId?: string;
  /** 合一工作台：无附件的纯文本发送创建通用对话；失败时 reject。 */
  onTextSubmit?: (text: string) => Promise<void>;
  /** 外部递增此计数时自动聚焦输入框（如点击未决项「补充审查」）。 */
  focusSignal?: number;
}

export function Composer({
  skills,
  selectedSkillIds,
  onSkillChange,
  prompt,
  onPromptChange,
  onSubmitted,
  onFollowUp,
  onAttachmentChange,
  onScopeDraftChange,
  allowAttachment = true,
  blockedReason,
  locked = false,
  sendKey,
  scopeProjectId,
  onTextSubmit,
  focusSignal = 0,
}: ComposerProps) {
  const { message } = AntApp.useApp();
  const [file, setFile] = useState<File | null>(null);
  const [submitting, setSubmitting] = useState(false);
  const [dragging, setDragging] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [scopePopOpen, setScopePopOpen] = useState(false);
  const [analyzePaths, setAnalyzePaths] = useState('');
  const [denyReadPaths, setDenyReadPaths] = useState('');
  const fileInput = useRef<HTMLInputElement>(null);
  const textareaRef = useRef<ComponentRef<typeof Input.TextArea>>(null);

  // 幂等键与提交内容绑定：相同内容重试复用原键（网络未知结果可取回原任务），
  // 失败后修改 ZIP 或需求再发送属于新的明确提交，使用新键，避免 409 死锁。
  const idemKey = useRef(crypto.randomUUID());
  const lastSignature = useRef<string | null>(null);

  useEffect(() => {
    if (focusSignal > 0) {
      textareaRef.current?.focus();
    }
  }, [focusSignal]);

  const hasSourceScope = Boolean(analyzePaths.trim() || denyReadPaths.trim());
  useEffect(() => {
    onScopeDraftChange?.(hasSourceScope);
  }, [hasSourceScope, onScopeDraftChange]);

  const invalidType = file !== null && !file.name.toLowerCase().endsWith('.zip');
  const oversize = file !== null && file.size > maxZipBytes;
  const localIssue = invalidType ? '只支持 ZIP 压缩包' : oversize ? '文件超过 100 MiB 上限' : null;
  const blocked = Boolean(blockedReason) || locked;
  const sendDisabled = submitting || localIssue !== null || blocked
    || (allowAttachment ? (!file && (hasSourceScope || !onTextSubmit || !prompt.trim())) : !prompt.trim());
  const bottomHint = blockedReason ?? (hasSourceScope ? '已填写限定路径，上传 ZIP 时提交'
    : allowAttachment ? 'ZIP 最大 100 MiB，默认分析并可读取整个快照' : '');

  const selectedSkills = skills.filter((s) => selectedSkillIds.includes(s.id));

  const chooseFile = (selected: File | null) => {
    setFile(selected);
    onAttachmentChange?.(selected !== null);
    setError(null);
  };

  const insertScopeTemplate = (snippet: string) => {
    const trimmed = prompt.trimEnd();
    const next = trimmed ? `${trimmed}\n${snippet}` : snippet;
    onPromptChange(next);
    setScopePopOpen(false);
    textareaRef.current?.focus();
  };

  const submit = async () => {
    if (sendDisabled) return;
    if (!allowAttachment) {
      const focus = prompt.trim();
      if (!focus || !onFollowUp) return;
      setSubmitting(true);
      setError(null);
      try {
        await onFollowUp(focus, selectedSkillIds);
        onPromptChange('');
      } catch (err) {
        setError(err instanceof ApiError ? err.message : '发起审查失败，请重试');
      } finally {
        setSubmitting(false);
      }
      return;
    }
    const zip = file;
    // 无附件的纯文本发送：附件驱动的模式二分——直接开始通用对话。
    if (!zip) {
      const text = prompt.trim();
      if (!text || !onTextSubmit) return;
      setSubmitting(true);
      setError(null);
      try {
        await onTextSubmit(text);
        onPromptChange('');
      } catch (err) {
        setError(err instanceof Error && err.message ? err.message : '发送失败，请重试');
      } finally {
        setSubmitting(false);
      }
      return;
    }
    setSubmitting(true);
    setError(null);
    const signature = JSON.stringify([zip.name, zip.size, zip.lastModified, prompt, selectedSkillIds, analyzePaths, denyReadPaths]);
    if (lastSignature.current !== signature) {
      idemKey.current = crypto.randomUUID();
      lastSignature.current = signature;
    }
    try {
      const toPaths = (value: string) => value.split('\n').map((path) => path.trim()).filter(Boolean);
      const result = await createScan(zip, prompt, idemKey.current, selectedSkillIds, scopeProjectId, {
        analyze: toPaths(analyzePaths),
        denyRead: toPaths(denyReadPaths),
      });
      message.success('已提交，源码导入中');
      setFile(null);
      setAnalyzePaths('');
      setDenyReadPaths('');
      onAttachmentChange?.(false);
      onPromptChange('');
      lastSignature.current = null;
      onSubmitted(result.scanId);
    } catch (err) {
      setError(err instanceof ApiError ? err.message : '提交失败，请重试');
    } finally {
      setSubmitting(false);
    }
  };

  const handleKeyDown = (event: KeyboardEvent<HTMLTextAreaElement>) => {
    if (event.key !== 'Enter' || event.nativeEvent.isComposing) return;
    const shouldSend = sendKey === 'enter'
      ? !event.shiftKey && !event.ctrlKey && !event.metaKey
      : event.ctrlKey || event.metaKey;
    if (shouldSend) {
      event.preventDefault();
      void submit();
    }
  };

  const handleDrop = (event: DragEvent<HTMLDivElement>) => {
    if (!allowAttachment) return;
    event.preventDefault();
    setDragging(false);
    chooseFile(event.dataTransfer.files[0] ?? null);
  };

  return (
    <div
      className={`ms-composer${dragging ? ' ms-composer--dragging' : ''}`}
      onDragEnter={(event) => {
        if (!allowAttachment) return;
        event.preventDefault();
        setDragging(true);
      }}
      onDragOver={(event) => {
        if (allowAttachment) event.preventDefault();
      }}
      onDragLeave={(event) => {
        if (event.currentTarget === event.target) setDragging(false);
      }}
      onDrop={handleDrop}
    >
      {file !== null && (
        <div className="ms-composer-file" aria-label={`已选择压缩包 ${file.name}`}>
          <span className="ms-composer-file-icon"><FileZipOutlined /></span>
          <span className="ms-composer-file-body">
            <span className="ms-composer-file-name">{file.name}</span>
            <span className="ms-composer-file-meta ms-mono">
              {Math.max(1, Math.round(file.size / 1024))} KB
              {localIssue ? ` · ${localIssue}` : ''}
            </span>
          </span>
          <button
            type="button"
            className="ms-composer-file-remove"
            aria-label={`移除 ${file.name}`}
            onClick={() => chooseFile(null)}
          >
            <CloseOutlined />
          </button>
        </div>
      )}
      {selectedSkills.length > 0 && (
        <div className="ms-composer-skills" aria-label="已选用的审查技能">
          {selectedSkills.map((skill) => (
            <Tooltip key={skill.id} title={skill.instructions}>
              <span className="ms-composer-skill-pill">
                {presetIcon(skill.icon_key)}
                <span>{skill.title}</span>
                {!blocked && (
                  <button
                    type="button"
                    aria-label={`移除技能 ${skill.title}`}
                    onClick={() => onSkillChange(selectedSkillIds.filter((id) => id !== skill.id))}
                  >
                    <CloseOutlined />
                  </button>
                )}
              </span>
            </Tooltip>
          ))}
        </div>
      )}
      <Input.TextArea
        ref={textareaRef}
        value={prompt}
        onChange={(event) => onPromptChange(event.target.value)}
        onKeyDown={handleKeyDown}
        disabled={submitting || blocked}
        autoSize={{ minRows: 2, maxRows: 8 }}
        variant="borderless"
        placeholder={allowAttachment
          ? '输入审查重点、读取限制，或将 ZIP 源码包拖拽到此处…'
          : '针对当前快照补充审查重点（如深挖某接口、核对保护措施）…'}
        aria-label="审查需求输入框"
        className="ms-composer-area"
      />
      <div className="ms-composer-toolbar">
        {allowAttachment && (
          <Tooltip title="添加 ZIP 源码包" placement="top">
            <button
              type="button"
              className="ms-tool-pill"
              aria-label="选择 ZIP 压缩包"
              onClick={() => fileInput.current?.click()}
            >
              <UploadOutlined />
              <input
                ref={fileInput}
                type="file"
                accept=".zip"
                hidden
                onChange={(event) => {
                  chooseFile(event.target.files?.[0] ?? null);
                  event.target.value = '';
                }}
              />
            </button>
          </Tooltip>
        )}
        <Popover
          trigger="click"
          placement="topLeft"
          arrow={false}
          open={scopePopOpen}
          onOpenChange={setScopePopOpen}
          content={
            <div className="ms-scope-pop">
              <p className="ms-skill-pop-title">审查范围与目标</p>
              {allowAttachment && (
                <>
                  <Input.TextArea
                    aria-label="分析对象"
                    placeholder="分析对象：每行一个相对路径"
                    rows={2}
                    value={analyzePaths}
                    onChange={(event) => setAnalyzePaths(event.target.value)}
                  />
                  <Input.TextArea
                    aria-label="禁止读取"
                    placeholder="禁止读取：每行一个相对路径"
                    rows={2}
                    value={denyReadPaths}
                    onChange={(event) => setDenyReadPaths(event.target.value)}
                  />
                </>
              )}
              <div className="ms-scope-pop-list">
                {scopeTemplates.map((tpl) => (
                  <button
                    key={tpl.key}
                    type="button"
                    className="ms-scope-pop-item"
                    onClick={() => insertScopeTemplate(tpl.snippet)}
                  >
                    <span className="ms-skill-pop-name">{tpl.label}</span>
                    <span className="ms-skill-pop-desc">{tpl.desc}</span>
                  </button>
                ))}
              </div>
            </div>
          }
        >
          <button
            type="button"
            className="ms-tool-pill ms-tool-pill--text"
            aria-label="设置审查范围与目标"
            disabled={blocked}
          >
            <AimOutlined />
            审查范围
          </button>
        </Popover>
        <Popover
          trigger="click"
          placement="topLeft"
          arrow={false}
          content={
            <div className="ms-skill-pop">
              <p className="ms-skill-pop-title">选用技能（最多三个）</p>
              <Checkbox.Group
                value={selectedSkillIds}
                onChange={(values) => onSkillChange(values.map(String).slice(0, 3))}
                className="ms-skill-pop-group"
                disabled={blocked}
              >
                {skills.map((skill) => (
                  <Checkbox key={skill.id} value={skill.id} className="ms-skill-pop-item">
                    <span className="ms-skill-pop-name">{presetIcon(skill.icon_key)} {skill.title}</span>
                    <span className="ms-skill-pop-desc">{skill.description}</span>
                  </Checkbox>
                ))}
              </Checkbox.Group>
            </div>
          }
        >
          <button type="button" className="ms-tool-pill ms-tool-pill--text" aria-label="选用 Agent 技能" disabled={blocked}>
            <ThunderboltOutlined />
            技能{selectedSkillIds.length > 0 ? ` ${selectedSkillIds.length}/3` : ''}
          </button>
        </Popover>
        {!allowAttachment && (
          <span className="ms-tool-chip ms-tool-chip--static">
            <FileZipOutlined />
            快照已固定
          </span>
        )}
        <span className="ms-composer-spacer" />
        {prompt.length > 0 && (
          <span className="ms-char-count ms-mono" aria-label={`已输入 ${prompt.length} 字`}>{prompt.length} 字</span>
        )}
        <Tooltip title={sendDisabled ? '输入消息或选择 ZIP' : '发送'} placement="top">
          <button
            type="button"
            className="ms-composer-send"
            aria-label="发送"
            disabled={sendDisabled}
            onClick={() => void submit()}
          >
            {submitting ? <span className="ms-composer-send-loading" /> : <ArrowUpOutlined />}
          </button>
        </Tooltip>
      </div>
      {(localIssue || error) && (
        <Typography.Text type="danger" className="ms-composer-error" role="alert">
          {error ?? localIssue}
        </Typography.Text>
      )}
      <div className="ms-composer-bottom">
        {sendKey === 'enter' ? 'Enter 发送 · Shift + Enter 换行' : 'Ctrl / ⌘ + Enter 发送 · Enter 换行'}
        {bottomHint ? ` · ${bottomHint}` : ''}
      </div>
    </div>
  );
}
