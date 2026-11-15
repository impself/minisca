import { Button, Tooltip, Typography } from 'antd';
import { LoadingOutlined, SafetyCertificateOutlined, SettingOutlined } from '@ant-design/icons';
import type { ScanDetail } from '../api';

const importStatus = {
  importing: { text: '导入中', color: 'var(--ms-warning-text)' },
  ready: { text: '源码已导入', color: 'var(--ms-success-text)' },
  failed: { text: '导入失败', color: 'var(--ms-error-text)' },
} as const;

interface ScanHeaderProps {
  scan: ScanDetail | null;
  loading: boolean;
  onOpenSettings: () => void;
}

export function ScanHeader({ scan, loading, onOpenSettings }: ScanHeaderProps) {
  const status = scan ? importStatus[scan.import_status] : null;
  return (
    <div className="ms-scan-header">
      <div className="ms-scan-heading">
        <span className="ms-header-mark"><SafetyCertificateOutlined /></span>
        <Tooltip title={scan?.goal || (loading ? '正在打开会话' : '新审查')} trigger={['hover', 'focus']}>
          <Typography.Text strong className="ms-scan-title" ellipsis tabIndex={0}>
            {loading ? '正在打开会话…' : scan?.goal || '新审查'}
          </Typography.Text>
        </Tooltip>
        {loading && <LoadingOutlined className="ms-header-loading" />}
        {status && (
          <span className="ms-header-status" style={{ color: status.color }}>
            <i className="ms-status-dot" style={{ background: status.color }} />
            {status.text}
          </span>
        )}
        {scan && scan.runs.length > 0 && <span className="ms-header-run">{scan.runs[0].status}</span>}
      </div>
      <div className="ms-header-actions">
        <span className="ms-header-badge"><i className="ms-status-dot" />本地工作区</span>
        <span className="ms-header-divider" />
        <Button type="text" className="ms-agent-button" icon={<SafetyCertificateOutlined />} onClick={onOpenSettings}>
          MiniSCA Agent
        </Button>
        <Tooltip title="设置">
          <Button type="text" icon={<SettingOutlined />} onClick={onOpenSettings} aria-label="打开设置" />
        </Tooltip>
      </div>
    </div>
  );
}
