import { useRef, useState, type DragEvent, type KeyboardEvent } from 'react';
import { App as AntApp, Checkbox, Input, Popover, Tooltip, Typography } from 'antd';
import {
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
  allowAttachment?: boolean;
  /** 非空时禁用发送并展示原因（如审查进行中）。 */
  blockedReason?: string;
  locked?: boolean;
  sendKey: SendKey;
  /** 新会话挂入的项目编号；个人范围时不带。 */
  scopeProjectId?: string;
  /** 合一工作台：无附件的纯文本发送创建通用对话；失败时 reject。 */
  onTextSubmit?: (text: string) => Promise<void>;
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
  allowAttachment = true,
  blockedReason,
  locked = false,
  sendKey,
  scopeProjectId,
  onTextSubmit,
}: ComposerProps) {
  const { message } = AntApp.useApp();
  const [file, setFile] = useState<File | null>(null);
  const [submitting, setSubmitting] = useState(false);
  const [dragging, setDragging] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const fileInput = useRef<HTMLInputElement>(null);
  // 幂等键与提交内容绑定：相同内容重试复用原键（网络未知结果可取回原任务），
  // 失败后修改 ZIP 或需求再发送属于新的明确提交，使用新键，避免 409 死锁。
  const idemKey = useRef(crypto.randomUUID());
  const lastSignature = useRef<string | null>(null);

  const invalidType = file !== null && !file.name.toLowerCase().endsWith('.zip');
  const oversize = file !== null && file.size > maxZipBytes;
  const localIssue = invalidType ? '只支持 ZIP 压缩包' : oversize ? '文件超过 100 MiB 上限' : null;
  const blocked = Boolean(blockedReason) || locked;
  const sendDisabled = submitting || localIssue !== null || blocked
    || (allowAttachment ? (!file && (!onTextSubmit || !prompt.trim())) : !prompt.trim());
  const bottomHint = blockedReason ?? (allowAttachment ? 'ZIP 最大 100 MiB，分析范围为整个快照' : '');

  const chooseFile = (selected: File | null) => {
    setFile(selected);
    onAttachmentChange?.(selected !== null);
    setError(null);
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
    // 无附件的纯文本发送：附件驱动的模式二分——直接开始通用对话（LoopForge 式）。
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
    const signature = `${zip.name}:${zip.size}:${zip.lastModified}:${prompt}:${selectedSkillIds.join(',')}`;
    if (lastSignature.current !== signature) {
      idemKey.current = crypto.randomUUID();
      lastSignature.current = signature;
    }
    try {
      const result = await createScan(zip, prompt, idemKey.current, selectedSkillIds, scopeProjectId);
      message.success('已提交，源码导入中');
      setFile(null);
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
      <Input.TextArea
        value={prompt}
        onChange={(event) => onPromptChange(event.target.value)}
        onKeyDown={handleKeyDown}
        disabled={submitting || blocked}
        autoSize={{ minRows: 2, maxRows: 9 }}
        variant="borderless"
        placeholder={allowAttachment
          ? '输入审查需求，或将 ZIP 源码包拖拽到此处…'
          : '补充审查重点，发送后基于同一快照再次审查'}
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
