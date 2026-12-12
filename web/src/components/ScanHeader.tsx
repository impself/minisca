import { Button, Select, Tooltip, Typography } from 'antd';
import {
  DatabaseOutlined,
  LayoutOutlined,
  LoadingOutlined,
  MenuFoldOutlined,
  MenuUnfoldOutlined,
  SettingOutlined,
} from '@ant-design/icons';
import type { ScanDetail } from '../api';
import { defaultScanGoalLabel, importStatusView, runStatusView } from '../status';
import { RescanPanel } from './RescanPanel';
import { StatusDot } from './StatusChip';

interface ScanHeaderProps {
  scan: ScanDetail | null;
  /** 打开的是通用对话时，提供会话标题与运行无关的状态。 */
  agentSession: { title: string } | null;
  loading: boolean;
  sidebarCollapsed: boolean;
  onToggleSidebar: () => void;
  onOpenSettings: () => void;
  selectedRunId?: string | null;
  onSelectRun?: (runId: string) => void;
  canvasOpen: boolean;
  onToggleCanvas?: () => void;
  onOpenSnapshotFiles?: () => void;
  /** 以当前会话为基线创建复审任务后，切换到新会话。 */
  onRescanSubmitted?: (scanId: string) => void;
}

export function ScanHeader({
  scan,
  agentSession,
  loading,
  sidebarCollapsed,
  onToggleSidebar,
  onOpenSettings,
  selectedRunId,
  onSelectRun,
  canvasOpen,
  onToggleCanvas,
  onOpenSnapshotFiles,
  onRescanSubmitted,
}: ScanHeaderProps) {
  const status = scan ? importStatusView[scan.import_status] : null;
  const title = loading
    ? '正在加载…'
    : agentSession
      ? (agentSession.title || '未命名对话')
      : scan?.goal || (scan ? defaultScanGoalLabel : '代码审查');

  const activeRun = scan?.runs.find((r) => r.id === selectedRunId) ?? scan?.runs[0];
  const activeRunView = activeRun ? runStatusView(activeRun.status, activeRun.control_state) : null;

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
          <Tooltip title={<>代码包只读，点击查看源码<br /><span className="ms-mono">{scan.snapshot_digest}</span></>}>
            {onOpenSnapshotFiles && scan.import_status === 'ready' ? (
              <button
                type="button"
                className="ms-model-pill ms-model-pill--btn"
                onClick={onOpenSnapshotFiles}
                aria-label="查看代码包源码"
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
      </div>

      <div className="ms-header-actions">
        {scan && scan.import_status === 'ready' && onRescanSubmitted && (
          <RescanPanel key={scan.id} scan={scan} onSubmitted={onRescanSubmitted} />
        )}
        {status && scan?.import_status !== 'ready' && (
          <StatusDot view={status} className="ms-header-status" />
        )}
        {scan && scan.runs.length > 1 && onSelectRun ? (
          <Select
            size="small"
            className="ms-run-switcher"
            aria-label="切换审查次数"
            value={activeRun?.id}
            onChange={onSelectRun}
            popupMatchSelectWidth={260}
            options={scan.runs.map((run, idx) => {
              const num = scan.runs.length - idx;
              const rv = runStatusView(run.status, run.control_state);
              const focusPart = run.focus?.trim() ? ` · ${run.focus.trim().slice(0, 18)}` : '';
              return {
                value: run.id,
                label: `第 ${num} 次 · ${rv.label}${focusPart}`,
              };
            })}
          />
        ) : activeRun && activeRunView ? (
          <StatusDot view={activeRunView} loading={activeRun.status === 'running'} className="ms-header-run" />
        ) : null}
        {scan && scan.import_status === 'ready' && onToggleCanvas && (
          <Tooltip title={canvasOpen ? '收起右侧报告' : '展开右侧报告'}>
            <Button
              size="small"
              type={canvasOpen ? 'default' : 'primary'}
              icon={<LayoutOutlined />}
              onClick={onToggleCanvas}
              className="ms-canvas-toggle-btn"
            >
              {canvasOpen ? '收起报告' : '展开报告'}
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
