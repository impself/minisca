import { useState } from 'react';
import {
  Alert, App as AntApp, Button, Dropdown, Empty, Input, Segmented, Select, Table, Tag,
} from 'antd';
import type { MenuProps, TableProps } from 'antd';
import {
  CodeOutlined, DownloadOutlined, DownOutlined, ReloadOutlined,
} from '@ant-design/icons';
import {
  annotateRunItem,
  listFindings,
  type FindingItem,
  type FindingsResponse,
  type Project,
} from '../api';
import { triggerDownload } from '../download';
import { shortTime } from '../format';
import { useMutation } from '../hooks/useMutation';
import { useResource } from '../hooks/useResource';
import { defaultScanGoalLabel } from '../status';

interface FindingsViewProps {
  projects: Project[];
  onOpenScan: (scanId: string, runId?: string) => void;
}

const reviewLabelMap: Record<FindingItem['review_status'], { label: string; color: string }> = {
  confirmed_both: { label: '复核确认', color: 'success' },
  disputed: { label: '复核有分歧', color: 'warning' },
  unverified: { label: '未经复核', color: 'default' },
};

const verdictLabelMap: Record<FindingItem['verdict'], string> = {
  pending: '待确认',
  confirmed: '确认漏洞',
  false_positive: '误报',
};

const verdictFilterOptions = [
  { value: '', label: '全部判定' },
  ...Object.entries(verdictLabelMap).map(([value, label]) => ({ value, label })),
];

const reviewFilterOptions = [
  { value: '', label: '全部复核' },
  ...Object.entries(reviewLabelMap).map(([value, { label }]) => ({ value, label })),
];

function findingRowKey(item: FindingItem): string {
  return `${item.run_id}:${item.item_index}`;
}

function buildFindingsMarkdown(resp: FindingsResponse): string {
  const { summary, findings } = resp;
  const lines = [
    '# MiniSCA 问题汇总导出',
    '',
    `- 导出时间：${new Date().toLocaleString('zh-CN', { hour12: false })}`,
    `- 统计概览：共 ${summary.total} 项（待确认 ${summary.pending} · 确认漏洞 ${summary.confirmed} · 误报 ${summary.false_positive} · 复核分歧 ${summary.disputed}）`,
    `- 当前筛选条目：${findings.length} 项`,
    '',
  ];
  findings.forEach((item, idx) => {
    lines.push(
      `## ${idx + 1}. ${item.title || '未命名问题'}`,
      '',
      `- 所属审查：${item.scan_goal || defaultScanGoalLabel}（${item.project_name} · \`${item.run_id.slice(0, 8)}\`）`,
      `- 漏洞位置：\`${item.location || '未标明路径'}\``,
      `- 我的判定：${verdictLabelMap[item.verdict]}${item.note ? `（备注：${item.note}）` : ''}`,
      `- 复核状态：${reviewLabelMap[item.review_status].label}`,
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
  const [noteDrafts, setNoteDrafts] = useState<Record<string, string>>({});
  const { data, error, notFound, loading, reload } = useResource(
    () => listFindings({ scope, projectId, verdict, reviewStatus, query }),
    [scope, projectId, verdict, reviewStatus, query],
    '问题汇总加载失败',
  );
  const annotateMutation = useMutation();
  const [pendingVerdict, setPendingVerdict] = useState<{ key: string; verdict: 'confirmed' | 'false_positive' } | null>(null);
  const savingKey = annotateMutation.pendingKey;

  const annotate = async (
    item: FindingItem,
    nextVerdict: Exclude<FindingItem['verdict'], 'pending'>,
    successText: string,
    failureText: string,
  ) => {
    const key = findingRowKey(item);
    const note = (noteDrafts[key] ?? item.note).trim();
    await annotateMutation.run({
      key,
      action: () => annotateRunItem(item.scan_id, item.run_id, {
        kind: 'candidate',
        item_index: item.item_index,
        verdict: nextVerdict,
        note,
      }),
      success: successText,
      failure: failureText,
      onSuccess: reload,
    });
  };

  const handleVerdictChange = async (item: FindingItem, nextVerdict: 'confirmed' | 'false_positive') => {
    setPendingVerdict({ key: findingRowKey(item), verdict: nextVerdict });
    try {
      await annotate(item, nextVerdict, `已标记为${verdictLabelMap[nextVerdict]}`, '保存判定失败，请重试');
    } finally {
      setPendingVerdict(null);
    }
  };

  const handleSaveNote = async (item: FindingItem) => {
    if (item.verdict === 'pending') {
      message.info('请先点「确认漏洞」或「误报」，再保存备注');
      return;
    }
    await annotate(item, item.verdict, '备注已保存', '保存备注失败，请重试');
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
      title: '问题与位置',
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
      width: 220,
      render: (_, item) => (
        <div className="ms-findings-scan-cell">
          <span className="ms-findings-scan-goal" title={item.scan_goal || defaultScanGoalLabel}>
            {item.scan_goal || defaultScanGoalLabel}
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
      title: '我的判定',
      key: 'verdict',
      width: 172,
      render: (_, item) => {
        const key = findingRowKey(item);
        const busy = savingKey === key;
        const isPending = (verdict: 'confirmed' | 'false_positive') =>
          busy && pendingVerdict?.key === key && pendingVerdict.verdict === verdict;
        return (
          <div className="ms-verdict-btns" role="group" aria-label={`我的判定 ${item.title}`}>
            <Button
              size="small"
              type={item.verdict === 'confirmed' ? 'primary' : 'default'}
              aria-pressed={item.verdict === 'confirmed'}
              loading={isPending('confirmed')}
              disabled={busy && !isPending('confirmed')}
              onClick={() => void handleVerdictChange(item, 'confirmed')}
            >
              确认漏洞
            </Button>
            <Button
              size="small"
              type={item.verdict === 'false_positive' ? 'primary' : 'default'}
              aria-pressed={item.verdict === 'false_positive'}
              loading={isPending('false_positive')}
              disabled={busy && !isPending('false_positive')}
              onClick={() => void handleVerdictChange(item, 'false_positive')}
            >
              误报
            </Button>
          </div>
        );
      },
    },
    {
      title: '操作',
      key: 'actions',
      width: 96,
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

  const isNotFound = notFound;

  return (
    <div className="ms-workpage">
      <header className="ms-workpage-head">
        <div>
          <h2>问题汇总</h2>
        </div>
        <div className="ms-findings-head-actions">
          <Button icon={<ReloadOutlined />} onClick={() => void reload()} loading={loading}>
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
          message="当前服务版本还没有启用问题汇总接口"
          description="重启 minisca serve 后刷新页面，就能看到跨项目的问题汇总。"
        />
      ) : (
        error && <Alert type="error" showIcon message="问题汇总加载失败" description={error} />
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
              <span className="ms-stat-label">待确认</span>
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
              options={verdictFilterOptions}
            />
            <Select
              value={reviewStatus}
              onChange={setReviewStatus}
              style={{ width: 135 }}
              aria-label="按复核状态筛选"
              options={reviewFilterOptions}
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
              aria-label="搜索问题汇总"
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
            tableLayout="fixed"
            loading={loading && !data}
            size="small"
            pagination={{ pageSize: 20, showSizeChanger: false, hideOnSinglePage: true }}
            locale={{ emptyText: <Empty description="当前筛选条件下没有问题" /> }}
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
                        placeholder="添加备注（如修复建议或排除理由）…"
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
