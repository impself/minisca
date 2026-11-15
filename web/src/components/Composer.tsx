import { useRef, useState, type DragEvent, type KeyboardEvent } from 'react';
import { App as AntApp, Button, Tooltip, Typography } from 'antd';
import { FileZipOutlined, LockOutlined, PaperClipOutlined, SendOutlined } from '@ant-design/icons';
import { Attachments, Sender } from '@ant-design/x';
import { ApiError, createScan } from '../api';
import type { SendKey } from './SettingsPanel';

const maxZipBytes = 100 * 1024 * 1024;

interface ComposerProps {
  prompt: string;
  onPromptChange: (value: string) => void;
  onSubmitted: (scanId: string) => void;
  onMessage: (content: string) => void;
  allowAttachment?: boolean;
  sendKey: SendKey;
}

export function Composer({
  prompt,
  onPromptChange,
  onSubmitted,
  onMessage,
  allowAttachment = true,
  sendKey,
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
  const sendDisabled = submitting || localIssue !== null || (!file && !prompt.trim());

  const chooseFile = (selected: File | null) => {
    setFile(selected);
    setError(null);
  };

  const submit = async () => {
    if (sendDisabled) return;
    if (!file) {
      onMessage(prompt.trim());
      onPromptChange('');
      setError(null);
      return;
    }
    setSubmitting(true);
    setError(null);
    const signature = `${file.name}:${file.size}:${file.lastModified}:${prompt}`;
    if (lastSignature.current !== signature) {
      idemKey.current = crypto.randomUUID();
      lastSignature.current = signature;
    }
    try {
      const result = await createScan(file, prompt, idemKey.current);
      message.success('已提交，源码导入中');
      setFile(null);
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
        disabled={submitting}
        autoSize={{ minRows: 1, maxRows: 6 }}
        placeholder={allowAttachment
          ? '描述这次审查的重点，或添加 ZIP 源码包…'
          : '补充这条审查的备注或后续需求…'}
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
              onRemove={() => setFile(null)}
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
                    className="ms-composer-attach"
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
              <span className="ms-composer-scope">
                {allowAttachment ? <LockOutlined /> : <FileZipOutlined />}
                {allowAttachment ? '整个源码快照' : '快照已固定'}
              </span>
            </div>
            <Tooltip title={sendDisabled ? '输入消息或选择 ZIP' : '发送'}>
              <Button
                type="primary"
                className="ms-composer-send"
                icon={<SendOutlined />}
                disabled={sendDisabled}
                loading={submitting}
                aria-label="发送"
                onClick={() => void submit()}
              />
            </Tooltip>
          </div>
        }
      />
      <div className="ms-composer-bottom">
        <span>{sendKey === 'enter' ? 'Enter 发送 · Shift + Enter 换行' : 'Ctrl / ⌘ + Enter 发送 · Enter 换行'}</span>
        <span>{allowAttachment ? 'ZIP 最大 100 MiB' : '补充内容仅作为当前页面草稿'}</span>
      </div>
      {(localIssue || error) && (
        <Typography.Text type="danger" className="ms-composer-error" role="alert">
          {error ?? localIssue}
        </Typography.Text>
      )}
    </div>
  );
}
