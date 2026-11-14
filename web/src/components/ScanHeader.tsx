import { Space, Tag, Typography } from 'antd';
import type { ScanDetail } from '../api';

const importStatus = {
  importing: { text: '导入中', color: 'processing' },
  ready: { text: '源码已导入', color: 'success' },
  failed: { text: '导入失败', color: 'error' },
} as const;

// 顶部区域（DESIGN.md 5.2）：会话标题与当前状态。运行选择与下载随后续步骤加入。
export function ScanHeader({ scan }: { scan: ScanDetail }) {
  const status = importStatus[scan.import_status];
  return (
    <Space size={12} style={{ minWidth: 0 }}>
      <Typography.Text
        strong
        style={{ fontSize: 20, fontWeight: 600 }}
        ellipsis={{ tooltip: scan.goal || '未命名审查' }}
      >
        {scan.goal || '未命名审查'}
      </Typography.Text>
      <Tag color={status.color}>{status.text}</Tag>
      {scan.runs.length > 0 && <Tag>最近运行：{scan.runs[0].status}</Tag>}
    </Space>
  );
}
