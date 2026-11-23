import { useCallback, useEffect, useState } from 'react';
import {
  Alert, App as AntApp, Button, Dropdown, Empty, Input, Segmented, Select, Table, Tag,
} from 'antd';
import type { MenuProps, TableProps } from 'antd';
import {
  CodeOutlined, DownloadOutlined, DownOutlined, ReloadOutlined,
} from '@ant-design/icons';
import {
  ApiError,
  annotateRunItem,
  listFindings,
  type FindingItem,
  type FindingsResponse,
  type Project,
} from '../api';
import { shortTime } from '../format';

interface FindingsViewProps {
  projects: Project[];
  onOpenScan: (scanId: string, runId?: string) => void;
}

const reviewLabelMap: Record<FindingItem['review_status'], { label: string; color: string }> = {
  confirmed_both: { label: '独立复核确认', color: 'success' },
  disputed: { label: '复核有分歧', color: 'warning' },
  unverified: { label: '待复核', color: 'default' },
};

const verdictLabelMap: Record<FindingItem['verdict'], string> = {
  pending: '待审核',
  confirmed: '确认漏洞',
  false_positive: '误报',
};

function findingRowKey(item: FindingItem): string {
  return `${item.run_id}:${item.item_index}`;
}

function triggerDownload(filename: string, content: string, mime: string) {
  const blob = new Blob([content], { type: mime });
  const url = URL.createObjectURL(blob);
  const link = document.createElement('a');
  link.href = url;
  link.download = filename;
  document.body.appendChild(link);
  link.click();
  link.remove();
  URL.revokeObjectURL(url);
}

function buildFindingsMarkdown(resp: FindingsResponse): string {
  const { summary, findings } = resp;
  const lines = [
    '# MiniSCA 漏洞台账导出',
    '',
    `- 导出时间：${new Date().toLocaleString('zh-CN', { hour12: false })}`,
    `- 统计概览：共 ${summary.total} 项（待审核 ${summary.pending} · 已确认 ${summary.confirmed} · 误报 ${summary.false_positive} · 复核分歧 ${summary.disputed}）`,
    `- 当前筛选条目：${findings.length} 项`,
    '',
  ];
  findings.forEach((item, idx) => {
    lines.push(
      `## ${idx + 1}. ${item.title || '未命名问题'}`,
      '',
      `- 所属审查：${item.scan_goal || '默认全量审查'}（${item.project_name} · \`${item.run_id.slice(0, 8)}\`）`,
      `- 漏洞位置：\`${item.location || '未标明路径'}\``,
      `- 人工判定：${verdictLabelMap[item.verdict]}${item.note ? `（备注：${item.note}）` : ''}`,
      `- 复核一致性：${reviewLabelMap[item.review_status].label}`,
      '',
      `**问题描述**：${item.description || '—'}`,
      '',
      `**验证思路 / PoC**：${item.poc || '—'}`,
      '',
      `**运行验证**：${item.verification || '未运行验证（仅源码推断）'}`,
      '',
      `**影响范围**：${item.impact || '—'}`,
      '',
    );
  });
  return lines.join('\n');
}

export function FindingsView({ projects, onOpenScan }: FindingsViewProps) {
  const { message } = AntApp.useApp();
  const [scope, setScope] = useState<'latest' | 'all'>('latest');
  const [projectId, setProjectId] = useState<string>('');
  const [verdict, setVerdict] = useState<string>('');
  const [reviewStatus, setReviewStatus] = useState<string>('');
  const [queryInput, setQueryInput] = useState('');
  const [query, setQuery] = useState('');
  const [data, setData] = useState<FindingsResponse | null>(null);
  const [error, setError] = useState<ApiError | Error | null>(null);
  const [loading, setLoading] = useState(false);
  const [savingKey, setSavingKey] = useState<string | null>(null);
  const [noteDrafts, setNoteDrafts] = useState<Record<string, string>>({});

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const result = await listFindings({ scope, projectId, verdict, reviewStatus, query });
      setData(result);
      setError(null);
    } catch (err) {
      setError(err instanceof Error ? err : new Error('漏洞台账加载失败'));
    } finally {
      setLoading(false);
    }
  }, [scope, projectId, verdict, reviewStatus, query]);

  useEffect(() => {
    void load();
  }, [load]);

  const handleVerdictChange = async (
    item: FindingItem,
    nextVerdict: 'confirmed' | 'false_positive',
  ) => {
    const key = findingRowKey(item);
    const note = (noteDrafts[key] ?? item.note).trim();
    setSavingKey(key);
    try {
      await annotateRunItem(item.scan_id, item.run_id, {
        kind: 'candidate',
        item_index: item.item_index,
        verdict: nextVerdict,
        note,
      });
      message.success(`已标记为${verdictLabelMap[nextVerdict]}`);
      await load();
    } catch (err) {
      message.error(err instanceof ApiError ? err.message : '保存判定失败，请重试');
    } finally {
      setSavingKey(null);
    }
  };

  const handleSaveNote = async (item: FindingItem) => {
    if (item.verdict === 'pending') {
      message.info('请先在左侧选择「确认漏洞」或「误报」，再保存备注');
      return;
    }
    const key = findingRowKey(item);
    const note = (noteDrafts[key] ?? item.note).trim();
    setSavingKey(key);
    try {
      await annotateRunItem(item.scan_id, item.run_id, {
        kind: 'candidate',
        item_index: item.item_index,
        verdict: item.verdict,
        note,
      });
      message.success('备注已保存');
      await load();
    } catch (err) {
      message.error(err instanceof ApiError ? err.message : '保存备注失败，请重试');
    } finally {
      setSavingKey(null);
    }
  };

  const dateStamp = new Date().toISOString().slice(0, 10).replace(/-/g, '');
  const exportMenu: MenuProps['items'] = [
    {
      key: 'md',
      label: '导出 Markdown 清单',
      onClick: () => {
        if (!data) return;
        triggerDownload(
          `minisca-findings-${dateStamp}.md`,
          buildFindingsMarkdown(data),
          'text/markdown;charset=utf-8',
        );
      },
    },
    {
      key: 'json',
      label: '导出 JSON 数据',
      onClick: () => {
        if (!data) return;
        triggerDownload(
          `minisca-findings-${dateStamp}.json`,
          JSON.stringify(
            {
              exported_at: new Date().toISOString(),
              filters: { scope, project_id: projectId, verdict, review_status: reviewStatus, q: query },
              ...data,
            },
            null,
            2,
          ),
          'application/json;charset=utf-8',
        );
      },
    },
  ];

  const summary = data?.summary;
  const rows = data?.findings ?? [];

  const columns: TableProps<FindingItem>['columns'] = [
    {
      title: '漏洞与位置',
      key: 'title',
      render: (_, item) => {
        const rev = reviewLabelMap[item.review_status];
        return (
          <div className="ms-findings-title-cell">
            <div className="ms-findings-title-row">
              <span className="ms-findings-title">{item.title || '未命名问题'}</span>
              <Tag color={rev.color} className="ms-findings-tag">{rev.label}</Tag>
            </div>
            <div className="ms-findings-loc-row">
              <code className="ms-mono ms-findings-loc">{item.location || '未标明路径'}</code>
              <span className={item.has_evidence ? 'ms-evidence-meta-ok' : 'ms-evidence-meta-warn'}>
                {item.has_evidence ? '已关联证据' : '引用待核对'}
              </span>
            </div>
          </div>
        );
      },
    },
    {
      title: '所属审查',
      key: 'scan',
      width: 240,
      render: (_, item) => (
        <div className="ms-findings-scan-cell">
          <span className="ms-findings-scan-goal" title={item.scan_goal || '默认全量审查'}>
            {item.scan_goal || '默认全量审查'}
          </span>
          <span className="ms-findings-scan-meta">
            <span>{item.project_name}</span>
            <span>·</span>
            <time className="ms-mono">{shortTime(item.run_started_at)}</time>
          </span>
        </div>
      ),
    },
    {
      title: '人工判定',
      key: 'verdict',
      width: 145,
      render: (_, item) => {
        const key = findingRowKey(item);
        return (
          <Select
            size="small"
            value={item.verdict === 'pending' ? undefined : item.verdict}
            placeholder="待审核"
            disabled={savingKey === key}
            onChange={(val) => void handleVerdictChange(item, val)}
            style={{ width: 120 }}
            aria-label={`人工判定 ${item.title}`}
            options={[
              { value: 'confirmed', label: '确认漏洞' },
              { value: 'false_positive', label: '误报' },
            ]}
          />
        );
      },
    },
    {
      title: '操作',
      key: 'actions',
      width: 108,
      render: (_, item) => (
        <Button
          type="link"
          size="small"
          icon={<CodeOutlined />}
          onClick={() => onOpenScan(item.scan_id, item.run_id)}
        >
          查看源码
        </Button>
      ),
    },
  ];

  const isNotFound = error instanceof ApiError && error.status === 404;

  return (
    <div className="ms-workpage">
      <header className="ms-workpage-head">
        <div>
          <h2>漏洞台账</h2>
          <p>跨项目汇总所有代码审查发现，支持快速分诊与批量导出。</p>
        </div>
        <div className="ms-findings-head-actions">
          <Button icon={<ReloadOutlined />} onClick={() => void load()} loading={loading}>
            刷新
          </Button>
          <Dropdown menu={{ items: exportMenu }} disabled={!data || rows.length === 0}>
            <Button type="primary" icon={<DownloadOutlined />}>
              导出 <DownOutlined />
            </Button>
          </Dropdown>
        </div>
      </header>

      {isNotFound ? (
        <Alert
          type="info"
          showIcon
          message="当前运行的服务端版本暂未启用漏洞台账接口"
          description="重启 minisca serve 后刷新页面，即可查看跨项目汇总的漏洞台账与待审核计数。"
        />
      ) : (
        error && <Alert type="error" showIcon message="漏洞台账加载失败" description={error.message} />
      )}

      {!isNotFound && (
        <>
          <div className="ms-stat-strip">
            <button
              type="button"
              className={`ms-stat-card ms-stat-card--warning ms-stat-card--interactive${verdict === 'pending' ? ' ms-stat-card--selected' : ''}`}
              onClick={() => setVerdict((v) => (v === 'pending' ? '' : 'pending'))}
            >
              <span className="ms-stat-value ms-mono">{summary?.pending ?? '—'}</span>
              <span className="ms-stat-label">待审核</span>
            </button>
            <button
              type="button"
              className={`ms-stat-card ms-stat-card--error ms-stat-card--interactive${verdict === 'confirmed' ? ' ms-stat-card--selected' : ''}`}
              onClick={() => setVerdict((v) => (v === 'confirmed' ? '' : 'confirmed'))}
            >
              <span className="ms-stat-value ms-mono">{summary?.confirmed ?? '—'}</span>
              <span className="ms-stat-label">确认漏洞</span>
            </button>
            <button
              type="button"
              className={`ms-stat-card ms-stat-card--success ms-stat-card--interactive${verdict === 'false_positive' ? ' ms-stat-card--selected' : ''}`}
              onClick={() => setVerdict((v) => (v === 'false_positive' ? '' : 'false_positive'))}
            >
              <span className="ms-stat-value ms-mono">{summary?.false_positive ?? '—'}</span>
              <span className="ms-stat-label">误报</span>
            </button>
            <button
              type="button"
              className={`ms-stat-card ms-stat-card--warning ms-stat-card--interactive${reviewStatus === 'disputed' ? ' ms-stat-card--selected' : ''}`}
              onClick={() => setReviewStatus((s) => (s === 'disputed' ? '' : 'disputed'))}
            >
              <span className="ms-stat-value ms-mono">{summary?.disputed ?? '—'}</span>
              <span className="ms-stat-label">复核分歧</span>
            </button>
          </div>

          <div className="ms-findings-toolbar">
            <Select
              value={projectId}
              onChange={setProjectId}
              style={{ width: 150 }}
              aria-label="按项目筛选"
              options={[
                { value: '', label: '全部项目' },
                { value: '__personal', label: '个人会话' },
                ...projects.map((p) => ({ value: p.id, label: p.name })),
              ]}
            />
            <Select
              value={verdict}
              onChange={setVerdict}
              style={{ width: 120 }}
              aria-label="按人工判定筛选"
              options={[
                { value: '', label: '全部判定' },
                { value: 'pending', label: '待审核' },
                { value: 'confirmed', label: '确认漏洞' },
                { value: 'false_positive', label: '误报' },
              ]}
            />
            <Select
              value={reviewStatus}
              onChange={setReviewStatus}
              style={{ width: 135 }}
              aria-label="按复核状态筛选"
              options={[
                { value: '', label: '全部复核' },
                { value: 'confirmed_both', label: '独立复核确认' },
                { value: 'disputed', label: '复核有分歧' },
                { value: 'unverified', label: '待复核' },
              ]}
            />
            <Segmented
              value={scope}
              onChange={(val) => setScope(val as 'latest' | 'all')}
              options={[
                { value: 'latest', label: '仅最新运行' },
                { value: 'all', label: '全部运行' },
              ]}
            />
            <Input.Search
              allowClear
              placeholder="搜索标题、文件或描述…"
              aria-label="搜索漏洞台账"
              className="ms-findings-search"
              value={queryInput}
              onChange={(e) => {
                setQueryInput(e.target.value);
                if (e.target.value === '') setQuery('');
              }}
              onSearch={(val) => setQuery(val)}
            />
          </div>

          <Table<FindingItem>
            rowKey={findingRowKey}
            columns={columns}
            dataSource={rows}
            loading={loading && !data}
            size="small"
            pagination={{ pageSize: 20, showSizeChanger: false, hideOnSinglePage: true }}
            locale={{ emptyText: <Empty description="当前筛选条件下暂无漏洞记录" /> }}
            expandable={{
              expandedRowRender: (item) => {
                const key = findingRowKey(item);
                const draft = noteDrafts[key] ?? item.note;
                return (
                  <div className="ms-findings-expand">
                    <div className="ms-findings-expand-grid">
                      <div>
                        <span className="ms-findings-field-label">问题描述</span>
                        <p>{item.description || '—'}</p>
                      </div>
                      <div>
                        <span className="ms-findings-field-label">验证思路 / PoC</span>
                        <p>{item.poc || '—'}</p>
                      </div>
                      <div>
                        <span className="ms-findings-field-label">运行验证</span>
                        <p className={item.verification && !item.verification.includes('未运行') ? undefined : 'ms-evidence-meta-warn'}>
                          {item.verification || '未运行验证（仅源码推断）'}
                        </p>
                      </div>
                      <div>
                        <span className="ms-findings-field-label">影响范围</span>
                        <p>{item.impact || '—'}</p>
                      </div>
                      {item.review_reason && (
                        <div>
                          <span className="ms-findings-field-label">复核说明</span>
                          <p>{item.review_reason}</p>
                        </div>
                      )}
                    </div>
                    <div className="ms-findings-note-row">
                      <Input
                        size="small"
                        maxLength={500}
                        placeholder="添加审核备注（如修复建议或排除依据）…"
                        value={draft}
                        onChange={(e) => setNoteDrafts((cur) => ({ ...cur, [key]: e.target.value }))}
                      />
                      <Button
                        size="small"
                        loading={savingKey === key}
                        onClick={() => void handleSaveNote(item)}
                      >
                        保存备注
                      </Button>
                    </div>
                  </div>
                );
              },
            }}
          />
        </>
      )}
    </div>
  );
}
