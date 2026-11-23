import { useEffect, useMemo, useState } from 'react';
import { Alert, Skeleton, Tag } from 'antd';
import { ApiError, listTools, parseSemgrepDetails, type SemgrepToolDetails, type ToolInfo } from '../api';

const toolNameLabels: Record<string, string> = {
  tree: '目录浏览',
  search: '代码检索',
  read: '源码读取',
  symbols: '语法符号解析',
  semgrep: 'Semgrep 规则扫描',
};

function formatLimitValue(value: unknown): string {
  if (value === null || value === undefined) return '—';
  if (typeof value === 'string' || typeof value === 'number' || typeof value === 'boolean') {
    return String(value);
  }
  if (Array.isArray(value)) {
    return value.map((item) => formatLimitValue(item)).join('、');
  }
  if (typeof value === 'object') {
    return Object.entries(value as Record<string, unknown>)
      .map(([k, v]) => `${k}=${formatLimitValue(v)}`)
      .join(', ');
  }
  return String(value);
}

const limitUnitFormatters: Record<string, (value: unknown) => string> = {
  page: (value) => {
    if (value && typeof value === 'object' && 'default' in value) {
      return `默认每页 ${formatLimitValue((value as { default: unknown }).default)} 条`;
    }
    return `分页 ${formatLimitValue(value)}`;
  },
  page_default: (value) => `默认每页 ${formatLimitValue(value)} 条`,
  snippet_width_chars: (value) => `摘录上限 ${formatLimitValue(value)} 字`,
  max_lines_per_read: (value) => `单次最多 ${formatLimitValue(value)} 行`,
  max_bytes_per_read: (value) => `单次上限 ${formatLimitValue(value)} 字节`,
  tool_version: (value) => `引擎 ${formatLimitValue(value)}`,
  engine_version: (value) => `Semgrep CLI v${formatLimitValue(value)}`,
  driver: (value) => `驱动：${value === 'wsl' ? 'WSL2' : '本地原生'}`,
  max_items_per_call: (value) => `单次最多 ${formatLimitValue(value)} 个符号`,
  languages: (value) => `支持语言：${formatLimitValue(value)}`,
  rules_version: (value) => `规则集 ${formatLimitValue(value)}`,
  rule_files_count: (value) => `${formatLimitValue(value)} 个规则文件`,
  rule_count: (value) => `共 ${formatLimitValue(value)} 条本地规则`,
  max_findings_per_call: (value) => `单次最多 ${formatLimitValue(value)} 条告警`,
  offline_metrics: (value) => (value ? '已关闭遥测（--metrics=off）' : '默认指标'),
};

function formatToolLimits(limits: Record<string, unknown>): string[] {
  return Object.entries(limits).map(([key, value]) => {
    const formatter = limitUnitFormatters[key];
    return formatter ? formatter(value) : `${key}: ${formatLimitValue(value)}`;
  });
}

// ToolsPanel 工具管理视图：平台工具注册表（服务端真实能力与限制）。
// V1 工具为固定集合；V2 起接入的分析器随验收追加注册，不提供假开关。
export function ToolsPanel({ embedded = false }: { embedded?: boolean }) {
  const [tools, setTools] = useState<ToolInfo[] | null>(null);
  const [error, setError] = useState<string | null>(null);
  useEffect(() => {
    let cancelled = false;
    listTools()
      .then((list) => {
        if (!cancelled) setTools(list);
      })
      .catch((err: Error) => {
        if (!cancelled) setError(err instanceof ApiError ? err.message : '工具注册表加载失败');
      });
    return () => {
      cancelled = true;
    };
  }, []);

  const content = (
    <>
      {error && <Alert type="error" showIcon message="分析能力加载失败" description={error} />}
      {!tools && !error && <Skeleton active paragraph={{ rows: 4 }} />}
      <ul className="ms-tools-list">
        {tools?.map((tool) => {
          const semgrepDetails = tool.name === 'semgrep' ? parseSemgrepDetails(tool) : null;
          return (
            <li key={tool.name} className="ms-tool-row">
              <div className="ms-tool-head">
                <span className="ms-tool-name" title={tool.name}>
                  {toolNameLabels[tool.name] ?? tool.name}
                </span>
                <Tag color={tool.status === 'available' ? 'success' : 'warning'}>
                  {tool.status === 'available' ? '可用' : '未就绪'}
                </Tag>
              </div>
              <p className="ms-tool-summary">{tool.summary}</p>
              <p className="ms-tool-limits">
                {formatToolLimits(tool.limits).map((item, idx) => (
                  <span key={idx}>{item}</span>
                ))}
              </p>
              {semgrepDetails && <SemgrepRuleCatalog status={tool.status} details={semgrepDetails} />}
            </li>
          );
        })}
      </ul>
    </>
  );

  if (embedded) {
    return <div className="ms-tools-embedded">{content}</div>;
  }

  return (
    <div className="ms-workpage">
      <header className="ms-workpage-head">
        <h2>分析能力</h2>
        <p>当前已启用的代码阅读与静态分析能力。</p>
      </header>
      {content}
    </div>
  );
}

function SemgrepRuleCatalog({ status, details }: { status: string; details: SemgrepToolDetails }) {
  const [langFilter, setLangFilter] = useState<string>('all');
  const langCounts = useMemo(() => {
    const counts = new Map<string, number>();
    for (const rule of details.rules) {
      for (const lang of rule.languages) {
        counts.set(lang, (counts.get(lang) ?? 0) + 1);
      }
    }
    return Array.from(counts.entries()).sort((a, b) => a[0].localeCompare(b[0]));
  }, [details.rules]);

  const visibleRules = useMemo(() => {
    if (langFilter === 'all') return details.rules;
    return details.rules.filter((rule) => rule.languages.includes(langFilter));
  }, [details.rules, langFilter]);

  return (
    <div className="ms-semgrep-inventory">
      {status !== 'available' && details.error && (
        <Alert type="warning" showIcon message="Semgrep 本地引擎或规则未就绪" description={details.error} />
      )}
      <div className="ms-semgrep-note">
        <span>
          目录 <code className="ms-mono">{details.rules_dir}/</code>
          {details.rules_digest ? <> · 摘要 <code className="ms-mono">{details.rules_digest.slice(0, 12)}</code></> : null}
        </span>
        <span>
          已接入完整 Semgrep CLI 本地执行，默认仅挂载当前仓库基线规则（未连接在线规则库）；将自定义或社区 YAML 放入该目录即可自动加载。
        </span>
      </div>
      {details.rules.length > 0 && (
        <>
          <div className="ms-semgrep-lang-bar" role="group" aria-label="按语言筛选 Semgrep 规则">
            <button
              type="button"
              className={`ms-filter-pill${langFilter === 'all' ? ' is-active' : ''}`}
              onClick={() => setLangFilter('all')}
            >
              全部 ({details.rules.length})
            </button>
            {langCounts.map(([lang, count]) => (
              <button
                key={lang}
                type="button"
                className={`ms-filter-pill ms-mono${langFilter === lang ? ' is-active' : ''}`}
                onClick={() => setLangFilter(lang)}
              >
                {lang} ({count})
              </button>
            ))}
          </div>
          <ul className="ms-semgrep-rule-list" aria-label="本地 Semgrep 规则列表">
            {visibleRules.map((rule) => (
              <li key={rule.id} className="ms-semgrep-rule-row">
                <div className="ms-semgrep-rule-head">
                  <code className="ms-semgrep-rule-id ms-mono">{rule.id}</code>
                  <div className="ms-semgrep-rule-tags">
                    {rule.cwe && <Tag color="blue">{rule.cwe}</Tag>}
                    <Tag color={rule.severity === 'ERROR' ? 'error' : 'warning'}>{rule.severity}</Tag>
                    <span className="ms-semgrep-rule-file ms-mono">{rule.file}</span>
                  </div>
                </div>
                <p className="ms-semgrep-rule-msg">{rule.message}</p>
              </li>
            ))}
          </ul>
        </>
      )}
    </div>
  );
}
