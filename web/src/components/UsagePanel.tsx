import { useCallback, useEffect, useState } from 'react';
import { Alert, Button, Empty, Skeleton, Table, Tag } from 'antd';
import type { TableProps } from 'antd';
import { ReloadOutlined } from '@ant-design/icons';
import {
  ApiError,
  getUsageOverview,
  type UsageAnomalyRow,
  type UsageModelRow,
  type UsageOverview,
  type UsageProjectRow,
  type UsagePurposeRow,
} from '../api';
import { shortTime, stopReasonLabels } from '../format';
import { modelCallPurposeLabels, modelCallStatusView, statusOf } from '../status';
import { StatusChip } from './StatusChip';

interface UsagePanelProps {
  onOpenScan?: (scanId: string, runId?: string) => void;
}

const extraStopReasons: Record<string, string> = {
  ...stopReasonLabels,
  running: '运行中',
  failed_no_report: '异常中止（无报告）',
};

export function UsagePanel({ onOpenScan }: UsagePanelProps) {
  const [data, setData] = useState<UsageOverview | null>(null);
  const [error, setError] = useState<ApiError | Error | null>(null);
  const [loading, setLoading] = useState(false);

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const result = await getUsageOverview();
      setData(result);
      setError(null);
    } catch (err) {
      setError(err instanceof Error ? err : new Error('用量统计加载失败'));
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  if (error instanceof ApiError && error.status === 404) {
    return (
      <Alert
        type="info"
        showIcon
        message="当前运行的服务端版本暂未启用用量统计接口"
        description="重启 minisca serve 后刷新页面，即可查看集中汇总的模型调用次数、Token 消耗与异常账本。"
      />
    );
  }

  if (error) {
    return (
      <Alert
        type="error"
        showIcon
        message="用量统计加载失败"
        description={error.message}
        action={<Button size="small" onClick={() => void load()}>重试</Button>}
      />
    );
  }

  if (!data && loading) {
    return <Skeleton active paragraph={{ rows: 8 }} />;
  }

  if (!data) return null;

  const { summary } = data;

  const purposeColumns: TableProps<UsagePurposeRow>['columns'] = [
    {
      title: '调用阶段',
      dataIndex: 'purpose',
      key: 'purpose',
      render: (value: string) => modelCallPurposeLabels[value] ?? value,
    },
    {
      title: '调用次数',
      dataIndex: 'calls',
      key: 'calls',
      width: 88,
      render: (v: number) => <span className="ms-mono">{v}</span>,
    },
    {
      title: '未知',
      dataIndex: 'unknown_calls',
      key: 'unknown_calls',
      width: 68,
      render: (v: number) => (
        <span className={v > 0 ? 'ms-mono ms-evidence-meta-warn' : 'ms-mono'}>{v}</span>
      ),
    },
    {
      title: 'Token 总量',
      dataIndex: 'total_tokens',
      key: 'total_tokens',
      width: 112,
      render: (v: number) => <span className="ms-mono">{v.toLocaleString()}</span>,
    },
  ];

  const modelColumns: TableProps<UsageModelRow>['columns'] = [
    {
      title: '模型',
      dataIndex: 'model',
      key: 'model',
      ellipsis: true,
      render: (v: string) => <span className="ms-mono">{v}</span>,
    },
    {
      title: '调用次数',
      dataIndex: 'calls',
      key: 'calls',
      width: 88,
      render: (v: number) => <span className="ms-mono">{v}</span>,
    },
    {
      title: '输入 / 输出',
      key: 'io',
      width: 150,
      render: (_, r) => (
        <span className="ms-mono">{r.prompt_tokens.toLocaleString()} / {r.completion_tokens.toLocaleString()}</span>
      ),
    },
    {
      title: '总量',
      dataIndex: 'total_tokens',
      key: 'total_tokens',
      width: 100,
      render: (v: number) => <span className="ms-mono">{v.toLocaleString()}</span>,
    },
  ];

  const projectColumns: TableProps<UsageProjectRow>['columns'] = [
    { title: '归属空间', dataIndex: 'project_name', key: 'project_name' },
    {
      title: '调用次数',
      dataIndex: 'calls',
      key: 'calls',
      width: 100,
      render: (v: number) => <span className="ms-mono">{v}</span>,
    },
    {
      title: '未知调用',
      dataIndex: 'unknown_calls',
      key: 'unknown_calls',
      width: 100,
      render: (v: number) => <span className="ms-mono">{v}</span>,
    },
    {
      title: '累计 Token',
      dataIndex: 'total_tokens',
      key: 'total_tokens',
      width: 130,
      render: (v: number) => <span className="ms-mono">{v.toLocaleString()}</span>,
    },
  ];

  const anomalyColumns: TableProps<UsageAnomalyRow>['columns'] = [
    {
      title: '时间',
      dataIndex: 'created_at',
      key: 'created_at',
      width: 110,
      render: (v: string) => <span className="ms-mono">{shortTime(v)}</span>,
    },
    {
      title: '阶段',
      dataIndex: 'purpose',
      key: 'purpose',
      width: 90,
      render: (v: string) => modelCallPurposeLabels[v] ?? v,
    },
    {
      title: '状态',
      dataIndex: 'status',
      key: 'status',
      width: 98,
      render: (v: string) => <StatusChip view={statusOf(modelCallStatusView, v)} />,
    },
    {
      title: '预留额度',
      dataIndex: 'reserved_tokens',
      key: 'reserved_tokens',
      width: 96,
      render: (v: number) => <span className="ms-mono">{v > 0 ? v.toLocaleString() : '—'}</span>,
    },
    {
      title: '所属审查',
      key: 'scan',
      ellipsis: true,
      render: (_, r) => (r.scan_id ? (r.scan_goal || '默认全量审查') : '会话已删除（账本保留）'),
    },
    {
      title: '操作',
      key: 'action',
      width: 80,
      render: (_, r) => (
        r.scan_id && onOpenScan ? (
          <Button type="link" size="small" onClick={() => onOpenScan(r.scan_id!, r.run_id)}>
            查看
          </Button>
        ) : '—'
      ),
    },
  ];

  return (
    <div className="ms-usage-panel">
      <div className="ms-usage-toolbar">
        <span className="ms-stat-usage">
          输入 {summary.prompt_tokens.toLocaleString()} · 输出 {summary.completion_tokens.toLocaleString()} tokens
          {summary.reserved_tokens > 0 && ` · 在途预留 ${summary.reserved_tokens.toLocaleString()}`}
          {(summary.failed_calls > 0 || summary.denied_calls > 0) &&
            ` · 失败 ${summary.failed_calls} / 未发送 ${summary.denied_calls}`}
          {summary.agent_calls > 0 &&
            ` · 通用对话 ${summary.agent_calls} 次 (${summary.agent_total_tokens.toLocaleString()} tokens)`}
        </span>
        <Button size="small" icon={<ReloadOutlined />} onClick={() => void load()} loading={loading}>
          刷新
        </Button>
      </div>

      <div className="ms-stat-strip">
        <div className="ms-stat-card">
          <span className="ms-stat-value ms-mono">{summary.total_calls}</span>
          <span className="ms-stat-label">模型调用（已结算 {summary.completed_calls}）</span>
        </div>
        <div className="ms-stat-card">
          <span className="ms-stat-value ms-mono">{summary.total_tokens.toLocaleString()}</span>
          <span className="ms-stat-label">累计 Token</span>
        </div>
        <div className={`ms-stat-card${summary.unknown_calls > 0 ? ' ms-stat-card--warning' : ''}`}>
          <span className="ms-stat-value ms-mono">{summary.unknown_calls}</span>
          <span className="ms-stat-label">结果未知调用</span>
        </div>
        <div className="ms-stat-card">
          <span className="ms-stat-value ms-mono">{summary.total_runs}</span>
          <span className="ms-stat-label">
            审查运行（完成 {summary.completed_runs} / 中止 {summary.failed_runs}）
          </span>
        </div>
      </div>

      <div className="ms-usage-grid">
        <section className="ms-usage-card">
          <h3>按阶段分布</h3>
          <Table<UsagePurposeRow>
            rowKey="purpose"
            columns={purposeColumns}
            dataSource={data.by_purpose}
            pagination={false}
            size="small"
            locale={{ emptyText: <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="暂无调用记录" /> }}
          />
        </section>
        <section className="ms-usage-card">
          <h3>按模型分布</h3>
          <Table<UsageModelRow>
            rowKey="model"
            columns={modelColumns}
            dataSource={data.by_model}
            pagination={false}
            size="small"
            locale={{ emptyText: <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="暂无模型记录" /> }}
          />
        </section>
      </div>

      <div className="ms-usage-grid">
        <section className="ms-usage-card">
          <h3>按项目空间分布</h3>
          <Table<UsageProjectRow>
            rowKey="project_key"
            columns={projectColumns}
            dataSource={data.by_project}
            pagination={false}
            size="small"
            locale={{ emptyText: <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="暂无项目用量" /> }}
          />
        </section>
        <section className="ms-usage-card">
          <h3>运行停止原因分布</h3>
          {data.stop_reasons.length === 0 ? (
            <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="暂无审查运行" />
          ) : (
            <div className="ms-usage-reasons">
              {data.stop_reasons.map((item) => (
                <Tag key={item.reason} className="ms-usage-reason-tag">
                  <span>{extraStopReasons[item.reason] ?? item.reason}</span>
                  <strong className="ms-mono">{item.count}</strong>
                </Tag>
              ))}
            </div>
          )}
        </section>
      </div>

      <section className="ms-usage-card">
        <h3>异常与结果未知调用（最近 30 条）</h3>
        <Table<UsageAnomalyRow>
          rowKey="call_id"
          columns={anomalyColumns}
          dataSource={data.recent_anomalies}
          pagination={false}
          size="small"
          locale={{ emptyText: <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="当前无异常或未知调用" /> }}
        />
      </section>
    </div>
  );
}
