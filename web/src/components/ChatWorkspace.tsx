import { Alert, Tag, Typography } from 'antd';
import { FileZipOutlined, SafetyOutlined } from '@ant-design/icons';
import { Bubble } from '@ant-design/x';
import { Composer } from './Composer';
import { formatTime } from '../format';
import type { ScanDetail } from '../api';

interface ChatWorkspaceProps {
  detail: ScanDetail | null;
  detailError: string | null;
  onSubmitted: (scanId: string) => void;
  onNewScan: () => void;
}

const importStatusText = {
  importing: '源码导入中',
  ready: '源码已导入，等待审查运行创建',
  failed: '导入失败',
} as const;

// 聊天工作台：空会话为居中的品牌区+主输入框（TypingMind 工作台形态）；
// 打开会话后为消息流+底部输入框。执行事件流随 S08 接入。
export function ChatWorkspace({ detail, detailError, onSubmitted, onNewScan }: ChatWorkspaceProps) {
  if (!detail) {
    return (
      <div className="ms-chat-empty">
        <div className="ms-chat-hero">
          <SafetyOutlined className="ms-chat-logo" />
          <Typography.Title level={2} className="ms-chat-title">
            审查源码，逐条核对证据
          </Typography.Title>
          <Typography.Text type="secondary">
            上传一个 ZIP，可填写希望重点检查的内容。分析对象与可读取范围均为整个快照；可在需求中提出限制。
          </Typography.Text>
        </div>
        <Composer onSubmitted={onSubmitted} />
      </div>
    );
  }

  const status = importStatusText[detail.import_status];
  return (
    <div className="ms-chat">
      <div className="ms-chat-messages">
        {detailError && <Alert type="error" showIcon message={detailError} />}
        <Bubble
          placement="end"
          avatar={{ icon: <FileZipOutlined /> }}
          content={
            <div>
              <Typography.Text strong>{detail.goal || '（未填写需求）'}</Typography.Text>
              <div className="ms-chat-meta">
                提交于 {formatTime(detail.created_at)} · 默认分析并读取整个快照
              </div>
            </div>
          }
        />
        {detail.import_status === 'failed' ? (
          <Bubble
            content={
              <Alert
                type="error"
                showIcon
                message="导入失败"
                description={
                  <Typography.Text copyable style={{ fontSize: 12 }}>
                    {detail.import_error}
                  </Typography.Text>
                }
              />
            }
          />
        ) : (
          <Bubble
            content={
              <div>
                <Tag color={detail.import_status === 'ready' ? 'success' : 'processing'}>
                  {status}
                </Tag>
                {detail.snapshot_digest && (
                  <div className="ms-chat-meta">
                    快照摘要{' '}
                    <Typography.Text style={{ fontSize: 12 }} copyable>
                      {detail.snapshot_digest.slice(0, 16)}…
                    </Typography.Text>
                    {detail.file_count !== undefined && ` · ${detail.file_count} 个文件`}
                  </div>
                )}
                {detail.runs.length === 0 ? (
                  <div className="ms-chat-meta">审查运行尚未创建（Agent 执行随后续版本接入）</div>
                ) : (
                  detail.runs.map((run) => (
                    <div className="ms-chat-meta" key={run.id}>
                      运行 {run.id.slice(0, 8)}… · {run.status} · 开始于 {formatTime(run.started_at)}
                    </div>
                  ))
                )}
              </div>
            }
          />
        )}
      </div>
      <Composer onSubmitted={onSubmitted} disabled disabledHint="如需审查新的源码，请新建审查" />
      <button className="ms-chat-newlink" onClick={onNewScan}>
        新建审查
      </button>
    </div>
  );
}
