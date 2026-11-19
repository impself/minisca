import { Button, Tooltip, Typography } from 'antd';
import {
  DatabaseOutlined,
  LoadingOutlined,
  MenuFoldOutlined,
  MenuUnfoldOutlined,
  SafetyCertificateOutlined,
  SettingOutlined,
} from '@ant-design/icons';
import type { ScanDetail } from '../api';
import { runStatusView } from '../format';
import { MsLoader } from './MsLoader';

const importStatus = {
  importing: { text: '导入中', color: 'var(--ms-warning-text)' },
  ready: { text: '源码已导入', color: 'var(--ms-success-text)' },
  failed: { text: '导入失败', color: 'var(--ms-error-text)' },
} as const;

interface ScanHeaderProps {
  scan: ScanDetail | null;
  /** 打开的是通用对话时，提供会话标题与运行无关的状态。 */
  agentSession?: { title: string } | null;
  loading: boolean;
  sidebarCollapsed: boolean;
  onToggleSidebar: () => void;
  onOpenSettings: () => void;
}

export function ScanHeader({ scan, agentSession = null, loading, sidebarCollapsed, onToggleSidebar, onOpenSettings }: ScanHeaderProps) {
  const status = scan ? importStatus[scan.import_status] : null;
  const title = loading
    ? '正在打开会话…'
    : agentSession
      ? (agentSession.title || '未命名对话')
      : scan?.goal || (scan ? '未填写需求的审查' : '新会话');
  return (
    <div className="ms-scan-header">
      <div className="ms-scan-heading">
        <Tooltip title={sidebarCollapsed ? '展开会话栏' : '收起会话栏'}>
          <Button
            type="text"
            className="ms-header-icon"
            icon={sidebarCollapsed ? <MenuUnfoldOutlined /> : <MenuFoldOutlined />}
            onClick={onToggleSidebar}
            aria-label={sidebarCollapsed ? '展开会话栏' : '收起会话栏'}
          />
        </Tooltip>
        <Tooltip title={title} trigger={['hover', 'focus']}>
          <Typography.Text strong className="ms-scan-title" ellipsis tabIndex={0}>
            {title}
          </Typography.Text>
        </Tooltip>
        {loading && <LoadingOutlined className="ms-header-loading" />}
        <span className="ms-agent-badge">
          <SafetyCertificateOutlined />
          MiniSCA 审查 Agent
        </span>
        {scan?.snapshot_digest && (
          <Tooltip title={<>快照摘要<br /><span className="ms-mono">{scan.snapshot_digest}</span></>}>
            <span className="ms-model-pill" tabIndex={0}>
              <DatabaseOutlined />
              <span className="ms-mono">{scan.snapshot_digest.slice(0, 8)}</span>
              {scan.file_count !== undefined && <span className="ms-model-pill-meta ms-mono">{scan.file_count} 文件</span>}
            </span>
          </Tooltip>
        )}
      </div>
      <div className="ms-header-actions">
        {status && (
          <span className="ms-header-status" style={{ color: status.color }}>
            <i className="ms-status-dot" style={{ background: status.color }} />
            {status.text}
          </span>
        )}
        {scan && scan.runs.length > 0 && (() => {
          const run = runStatusView(scan.runs[0].status);
          return (
            <span className="ms-header-run" style={run.color ? { color: run.color } : undefined}>
              {scan.runs[0].status === 'running'
                ? <MsLoader kind="ring" small label={run.label} />
                : <i className="ms-status-dot" style={run.color ? { background: run.color } : undefined} />}
              {run.label}
            </span>
          );
        })()}
        <Tooltip title="设置">
          <Button type="text" className="ms-header-icon" icon={<SettingOutlined />} onClick={onOpenSettings} aria-label="打开设置" />
        </Tooltip>
      </div>
    </div>
  );
}
