import { useRef, useState, type DragEvent, type KeyboardEvent } from 'react';
import { App as AntApp, Button, Dropdown, Tooltip, Typography } from 'antd';
import {
  ArrowUpOutlined,
  FileZipOutlined,
  LockOutlined,
  PaperClipOutlined,
  SettingOutlined,
  ThunderboltOutlined,
} from '@ant-design/icons';
import { Attachments, Sender } from '@ant-design/x';
import { ApiError, createScan } from '../api';
import { presetIcon, usePresets } from '../presets';
import { PresetManager } from './PresetManager';
import type { SendKey } from './SettingsPanel';

const maxZipBytes = 100 * 1024 * 1024;

interface ComposerProps {
  prompt: string;
  onPromptChange: (value: string) => void;
  onSubmitted: (scanId: string) => void;
  /** 会话内的后续提交：以文本为补充重点发起一次新的审查。 */
  onFollowUp?: (focus: string) => Promise<void>;
  onAttachmentChange?: (hasFile: boolean) => void;
  allowAttachment?: boolean;
  /** 非空时禁用发送并展示原因（如审查进行中）。 */
  blockedReason?: string;
  locked?: boolean;
  sendKey: SendKey;
}

export function Composer({
  prompt,
  onPromptChange,
  onSubmitted,
  onFollowUp,
  onAttachmentChange,
  allowAttachment = true,
  blockedReason,
  locked = false,
  sendKey,
}: ComposerProps) {
  const { message } = AntApp.useApp();
  const [file, setFile] = useState<File | null>(null);
  const [submitting, setSubmitting] = useState(false);
  const [dragging, setDragging] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [presetManagerOpen, setPresetManagerOpen] = useState(false);
  const presets = usePresets();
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
    || (allowAttachment ? !file : !prompt.trim());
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
        await onFollowUp(focus);
        onPromptChange('');
      } catch (err) {
        setError(err instanceof ApiError ? err.message : '发起审查失败，请重试');
      } finally {
        setSubmitting(false);
      }
      return;
    }
    const zip = file;
    if (!zip) return;
    setSubmitting(true);
    setError(null);
    const signature = `${zip.name}:${zip.size}:${zip.lastModified}:${prompt}`;
    if (lastSignature.current !== signature) {
      idemKey.current = crypto.randomUUID();
      lastSignature.current = signature;
    }
    try {
      const result = await createScan(zip, prompt, idemKey.current);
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
      className={`ms-composer ${dragging ? 'ms-composer--dragging' : ''}`}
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
      <Sender
        value={prompt}
        onChange={onPromptChange}
        onSubmit={() => void submit()}
        onKeyDown={handleKeyDown}
        submitType={false}
        disabled={submitting || blocked}
        autoSize={{ minRows: 2, maxRows: 9 }}
        placeholder={allowAttachment
          ? '输入审查需求，或将 ZIP 源码包拖拽到此处…'
          : '补充审查重点，发送后基于同一快照再次审查'}
        className="ms-composer-input"
        classNames={{ input: 'ms-sender-input', footer: 'ms-sender-footer' }}
        actions={false}
        header={
          file !== null && (
            <Attachments
              className="ms-composer-attachment"
              items={[{
                uid: '1',
                name: file.name,
                size: file.size,
                status: 'done',
                description: localIssue ?? undefined,
              }]}
              onRemove={() => chooseFile(null)}
            />
          )
        }
        footer={
          <div className="ms-composer-toolbar">
            <div className="ms-composer-tools">
              {allowAttachment && (
                <Tooltip title="添加 ZIP 源码包">
                  <label
                    aria-label="选择 ZIP 压缩包"
                    className="ms-tool-button"
                    tabIndex={0}
                    onKeyDown={(event) => {
                      if (event.key === 'Enter' || event.key === ' ') {
                        event.preventDefault();
                        fileInput.current?.click();
                      }
                    }}
                  >
                    <PaperClipOutlined />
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
                  </label>
                </Tooltip>
              )}
              <Dropdown
                disabled={submitting || blocked}
                trigger={['click']}
                placement="topLeft"
                menu={{
                  items: [
                    ...presets.map((item, index) => ({
                      key: `preset:${index}`,
                      icon: presetIcon(item.iconKey),
                      label: item.title,
                    })),
                    { type: 'divider' as const },
                    { key: 'manage', icon: <SettingOutlined />, label: '管理预设…' },
                  ],
                  onClick: ({ key }) => {
                    if (key === 'manage') {
                      setPresetManagerOpen(true);
                      return;
                    }
                    const index = Number(key.slice('preset:'.length));
                    const item = presets[index];
                    if (item) onPromptChange(item.prompt);
                  },
                }}
              >
                <button
                  type="button"
                  className="ms-tool-chip"
                  aria-label="选择审查重点模板"
                  disabled={submitting}
                >
                  <ThunderboltOutlined />审查重点
                </button>
              </Dropdown>
              <span className="ms-tool-chip ms-tool-chip--static">
                {allowAttachment ? <LockOutlined /> : <FileZipOutlined />}
                {allowAttachment ? '整个源码快照' : '快照已固定'}
              </span>
            </div>
            <div className="ms-composer-send-area">
              <span className="ms-char-count ms-mono" aria-label={`已输入 ${prompt.length} 字`}>{prompt.length} 字</span>
              <Tooltip title={sendDisabled ? '输入消息或选择 ZIP' : '发送'}>
                <Button
                  type="primary"
                  className="ms-composer-send"
                  icon={<ArrowUpOutlined />}
                  disabled={sendDisabled}
                  loading={submitting}
                  aria-label="发送"
                  onClick={() => void submit()}
                />
              </Tooltip>
            </div>
          </div>
        }
      />
      {(localIssue || error) && (
        <Typography.Text type="danger" className="ms-composer-error" role="alert">
          {error ?? localIssue}
        </Typography.Text>
      )}
      <PresetManager open={presetManagerOpen} onClose={() => setPresetManagerOpen(false)} />
      <div className="ms-composer-bottom">
        {sendKey === 'enter' ? 'Enter 发送 · Shift + Enter 换行' : 'Ctrl / ⌘ + Enter 发送 · Enter 换行'}
        {bottomHint ? ` · ${bottomHint}` : ''}
      </div>
    </div>
  );
}
