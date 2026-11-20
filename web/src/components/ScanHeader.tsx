import { Button, Select, Tooltip, Typography } from 'antd';
import {
  DatabaseOutlined,
  LayoutOutlined,
  LoadingOutlined,
  LockOutlined,
  MenuFoldOutlined,
  MenuUnfoldOutlined,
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
  selectedRunId?: string | null;
  onSelectRun?: (runId: string) => void;
  canvasOpen?: boolean;
  onToggleCanvas?: () => void;
  onOpenSnapshotFiles?: () => void;
}

export function ScanHeader({
  scan,
  agentSession = null,
  loading,
  sidebarCollapsed,
  onToggleSidebar,
  onOpenSettings,
  selectedRunId,
  onSelectRun,
  canvasOpen = true,
  onToggleCanvas,
  onOpenSnapshotFiles,
}: ScanHeaderProps) {
  const status = scan ? importStatus[scan.import_status] : null;
  const title = loading
    ? '正在打开会话…'
    : agentSession
      ? (agentSession.title || '未命名对话')
      : scan?.goal || (scan ? '未填写需求的审查' : '新审查工作台');

  const activeRun = scan?.runs.find((r) => r.id === selectedRunId) ?? scan?.runs[0];
  const activeRunView = activeRun ? runStatusView(activeRun.status) : null;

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
        {scan?.snapshot_digest && (
          <Tooltip title={<>不可变快照（点击在画布浏览源码与覆盖）<br /><span className="ms-mono">{scan.snapshot_digest}</span></>}>
            {onOpenSnapshotFiles && scan.import_status === 'ready' ? (
              <button
                type="button"
                className="ms-model-pill ms-model-pill--btn"
                onClick={onOpenSnapshotFiles}
                aria-label="在审查画布查看快照文件与覆盖"
              >
                <DatabaseOutlined />
                <span className="ms-mono">{scan.snapshot_digest.slice(0, 8)}</span>
                {scan.file_count !== undefined && <span className="ms-model-pill-meta ms-mono">{scan.file_count} 文件</span>}
              </button>
            ) : (
              <span className="ms-model-pill" tabIndex={0}>
                <DatabaseOutlined />
                <span className="ms-mono">{scan.snapshot_digest.slice(0, 8)}</span>
                {scan.file_count !== undefined && <span className="ms-model-pill-meta ms-mono">{scan.file_count} 文件</span>}
              </span>
            )}
          </Tooltip>
        )}
        {scan && (
          <Tooltip title="受审源码仅限授权快照只读访问，模型与工具不可修改源码">
            <span className="ms-agent-badge">
              <LockOutlined />
              只读快照 · 证据核验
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
        {scan && scan.runs.length > 1 && onSelectRun ? (
          <Select
            size="small"
            className="ms-run-switcher"
            aria-label="切换审查运行版本"
            value={activeRun?.id}
            onChange={onSelectRun}
            popupMatchSelectWidth={260}
            options={scan.runs.map((run, idx) => {
              const num = String(scan.runs.length - idx).padStart(2, '0');
              const rv = runStatusView(run.status);
              const focusPart = run.focus?.trim() ? ` · ${run.focus.trim().slice(0, 18)}` : '';
              return {
                value: run.id,
                label: `Run #${num} · ${rv.label}${focusPart}`,
              };
            })}
          />
        ) : activeRun && activeRunView ? (
          <span className="ms-header-run" style={activeRunView.color ? { color: activeRunView.color } : undefined}>
            {activeRun.status === 'running'
              ? <MsLoader kind="ring" small label={activeRunView.label} />
              : <i className="ms-status-dot" style={activeRunView.color ? { background: activeRunView.color } : undefined} />}
            {activeRunView.label}
          </span>
        ) : null}
        {scan && scan.import_status === 'ready' && onToggleCanvas && (
          <Tooltip title={canvasOpen ? '收起右侧审查画布' : '展开右侧审查与源码画布'}>
            <Button
              size="small"
              type={canvasOpen ? 'default' : 'primary'}
              icon={<LayoutOutlined />}
              onClick={onToggleCanvas}
              className="ms-canvas-toggle-btn"
            >
              {canvasOpen ? '收起画布' : '审查画布'}
            </Button>
          </Tooltip>
        )}
        <Tooltip title="设置">
          <Button type="text" className="ms-header-icon" icon={<SettingOutlined />} onClick={onOpenSettings} aria-label="打开设置" />
        </Tooltip>
      </div>
    </div>
  );
}
