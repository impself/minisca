import { useRef, useState } from 'react';
import { App as AntApp, Button, Typography } from 'antd';
import { PaperClipOutlined, SendOutlined } from '@ant-design/icons';
import { Attachments, Sender } from '@ant-design/x';
import { ApiError, createScan } from '../api';

// ZIP 大小提示阈值与服务端一致（workspace.DefaultLimits.MaxZipBytes=100MiB）。
const maxZipBytes = 100 * 1024 * 1024;

interface ComposerProps {
  /** 提交成功后由父级切换到新会话。 */
  onSubmitted: (scanId: string) => void;
  /** 会话已绑定快照后输入框不可用（一个会话一个不可变快照）。 */
  disabled?: boolean;
  disabledHint?: string;
}

// Composer 是主聊天输入框：一个 ZIP 附件 + 可选需求，Ctrl/⌘+Enter 发送。
// 文件选择只做即时提示；实际校验（ZIP 内容、大小、路径）由服务端完成。
export function Composer({ onSubmitted, disabled = false, disabledHint }: ComposerProps) {
  const { message } = AntApp.useApp();
  const [file, setFile] = useState<File | null>(null);
  const [prompt, setPrompt] = useState('');
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);
  // 同一输入草稿期间复用同一提交键；提交成功后更换。
  const idemKey = useRef(crypto.randomUUID());

  const submit = async () => {
    if (!file || submitting) return;
    setSubmitting(true);
    setError(null);
    try {
      const result = await createScan(file, prompt, idemKey.current);
      message.success('已提交，源码导入中');
      setFile(null);
      setPrompt('');
      idemKey.current = crypto.randomUUID();
      onSubmitted(result.scanId);
    } catch (err) {
      // 保留文件与需求，用户修正后可重试；网络未知结果时原键复用可取回原任务。
      setError(err instanceof ApiError ? err.message : '提交失败，请重试');
    } finally {
      setSubmitting(false);
    }
  };

  if (disabled) {
    return (
      <div className="ms-composer ms-composer-disabled">
        <Sender
          readOnly
          placeholder={disabledHint ?? '如需审查新的源码，请新建审查'}
          value=""
          className="ms-composer-input"
        />
      </div>
    );
  }

  const invalidType = file !== null && !file.name.toLowerCase().endsWith('.zip');
  const oversize = file !== null && file.size > maxZipBytes;
  const localIssue = invalidType ? '只支持 ZIP 压缩包' : oversize ? '文件超过 100 MiB 上限' : null;
  const sendDisabled = file === null || localIssue !== null || submitting;

  return (
    <div className="ms-composer">
      <Sender
        value={prompt}
        onChange={setPrompt}
        onSubmit={() => void submit()}
        disabled={submitting}
        placeholder="上传一个 ZIP，可填写希望重点检查的内容…（Ctrl+Enter 发送）"
        className="ms-composer-input"
        actions={
          <Button
            type="primary"
            icon={<SendOutlined />}
            disabled={sendDisabled}
            loading={submitting}
            aria-label="发送"
            onClick={() => void submit()}
          />
        }
        header={
          file !== null && (
            <Attachments
              className="ms-composer-attachment"
              items={[
                {
                  uid: '1',
                  name: file.name,
                  size: file.size,
                  status: 'done',
                  description: localIssue ?? undefined,
                },
              ]}
              onRemove={() => setFile(null)}
            />
          )
        }
        prefix={
          <label aria-label="选择 ZIP 压缩包" className="ms-composer-attach">
            <PaperClipOutlined />
            <input
              type="file"
              accept=".zip"
              hidden
              onChange={(event) => {
                const selected = event.target.files?.[0] ?? null;
                setFile(selected);
                setError(null);
                event.target.value = '';
              }}
            />
          </label>
        }
      />
      {(localIssue || error) && (
        <Typography.Text type="danger" className="ms-composer-error" role="alert">
          {error ?? localIssue}
        </Typography.Text>
      )}
    </div>
  );
}
