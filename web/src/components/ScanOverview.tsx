import { Alert, Descriptions, Table, Typography } from 'antd';
import type { ScanDetail, ScanRun } from '../api';

function formatTime(iso: string): string {
  return new Date(iso).toLocaleString();
}

// 会话概览：当前固定记录的关键信息。对话区域与执行记录随 S07、S08 交付。
export function ScanOverview({ scan }: { scan: ScanDetail }) {
  const columns = [
    { title: '运行编号', dataIndex: 'id', key: 'id', ellipsis: true },
    { title: '状态', dataIndex: 'status', key: 'status' },
    { title: '开始时间', dataIndex: 'started_at', key: 'started_at', render: formatTime },
    {
      title: '结束时间',
      dataIndex: 'finished_at',
      key: 'finished_at',
      render: (value?: string) => (value ? formatTime(value) : '—'),
    },
  ];
  return (
    <>
      {scan.import_error && (
        <Alert
          type="error"
          showIcon
          message="导入失败"
          description={<Typography.Text copyable>{scan.import_error}</Typography.Text>}
          style={{ marginBottom: 16 }}
        />
      )}
      <Descriptions
        title="会话信息"
        bordered
        size="small"
        column={1}
        items={[
          { key: 'goal', label: '原始需求', children: scan.goal || '（未填写）' },
          {
            key: 'snapshot',
            label: '快照摘要',
            children: scan.snapshot_digest ? (
              <Typography.Text style={{ fontSize: 12 }} copyable>
                {scan.snapshot_digest}
              </Typography.Text>
            ) : (
              '—'
            ),
          },
          { key: 'files', label: '文件数', children: scan.file_count ?? '—' },
          { key: 'created', label: '创建时间', children: formatTime(scan.created_at) },
        ]}
      />
      <Table<ScanRun>
        style={{ marginTop: 16 }}
        size="small"
        rowKey="id"
        columns={columns}
        dataSource={scan.runs}
        pagination={false}
        locale={{ emptyText: '尚未创建审查运行' }}
      />
    </>
  );
}
