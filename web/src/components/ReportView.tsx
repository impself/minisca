import { Suspense, lazy, useEffect, useMemo, useRef, useState } from 'react';
import { App as AntApp, Button, Collapse, Dropdown, Empty, Input, Segmented, Tooltip } from 'antd';
import type { MenuProps } from 'antd';
import {
  CodeOutlined,
  CopyOutlined,
  DownloadOutlined,
  DownOutlined,
  FileSearchOutlined,
  MinusCircleOutlined,
  QuestionCircleOutlined,
  SearchOutlined,
} from '@ant-design/icons';
import { CopyButton } from './CopyButton';
import { entrypointFollowUp } from './AttackSurfacePanel';
import { AttackChainsPanel } from './AttackChainsPanel';
import { BusinessProfilePanel } from './BusinessProfilePanel';
import { BusinessRuleList } from './BusinessRuleList';
import { triggerDownload } from '../download';
import { candidatePaths } from '../reportFields';
import { buildConfirmedJson, buildConfirmedMarkdown, buildFixPrompt, isConfirmed } from '../reportExport';
import { type CandidateAnnotation, type RunReport } from '../api';
import type { CodeInspectionTarget } from './report/types';
import { AnnotateControls } from './report/AnnotateControls';
import { BusinessEvidence, CandidateCard } from './report/CandidateCard';
import { CoverageMap, coverageLine } from './report/CoverageMap';
import { RefLink } from './report/RefLink';

export type { CodeInspectionTarget } from './report/types';

const SkillDraftDialog = lazy(() =>
  import('./SkillDraftDialog').then((m) => ({ default: m.SkillDraftDialog })),
);

type TriageFilter = 'all' | 'candidates' | 'pending' | 'confirmed' | 'false_positive' | 'excluded' | 'open';

const openItemKindLabels: Record<string, string> = {
  open: '待确认',
  reference_out_of_read: '引用待核对',
  missing_evidence: '缺少依据',
  investigation_stopped: '分析中止',
  entrypoint_gap: '入口待核对',
};

type TriageAnnotationMap = Record<string, CandidateAnnotation>;

export function ReportView({
  report,
  scanId,
  runId,
  annotations,
  onAnnotationChange,
  onInspectTarget,
  activeTarget,
  onPrefillFollowUp,
  onSkillSaved,
}: {
  report: RunReport;
  scanId: string;
  runId: string;
  /**
   * 人工判定由上层（ReportSwitcher）统一持有：问题清单与人工审核汇总两个
   * 页签读写同一份数据，避免一处改判后另一处仍按旧判定导出或生成修复提示。
   */
  annotations: TriageAnnotationMap;
  onAnnotationChange: (kind: CandidateAnnotation['kind'], index: number, next: CandidateAnnotation) => void;
  onInspectTarget: (target: CodeInspectionTarget | null) => void;
  activeTarget?: CodeInspectionTarget | null;
  onPrefillFollowUp?: (text: string) => void;
  onSkillSaved?: () => void;
}) {
  const rep = report.run.report!;
  const [draftIndex, setDraftIndex] = useState<number | null>(null);
  const entrypointsById = new Map(rep.attack_surface?.entrypoints.map((entry) => [entry.id, entry]));
  const businessRules = report.run.business_context?.rules;
  const { message } = AntApp.useApp();
  const [filter, setFilter] = useState<TriageFilter>('all');
  const [selectedRule, setSelectedRule] = useState<string | null>(null);
  const [query, setQuery] = useState('');
  const [focusedCandIdx, setFocusedCandIdx] = useState<number>(0);
  const [exportBusy, setExportBusy] = useState(false);
  const cardRefs = useRef<Map<number, HTMLLIElement>>(new Map());

  const q = query.trim().toLowerCase();

  const indexedCandidates = useMemo(() => (
    rep.candidates.map((item, index) => ({
      item,
      index,
      annotation: annotations[`candidate:${index}`],
    }))
  ), [rep.candidates, annotations]);

  const ruleCandidates = useMemo(() => selectedRule === null ? indexedCandidates
    : indexedCandidates.filter(({ item }) => item.rule_ids?.includes(selectedRule)), [indexedCandidates, selectedRule]);
  const ruleExcluded = useMemo(() => rep.excluded.map((item, index) => ({ item, index }))
    .filter(({ item }) => selectedRule === null || item.rule_ids?.includes(selectedRule)), [rep.excluded, selectedRule]);
  const ruleOpenItems = useMemo(() => selectedRule === null ? rep.open_items
    : rep.open_items.filter((item) => item.rule_ids?.includes(selectedRule)), [rep.open_items, selectedRule]);

  const counts = useMemo(() => {
    let pending = 0;
    let confirmed = 0;
    let fp = 0;
    for (const c of ruleCandidates) {
      const v = c.annotation?.verdict;
      if (v === 'confirmed') confirmed++;
      else if (v === 'false_positive') fp++;
      else pending++;
    }
    return { pending, confirmed, fp };
  }, [ruleCandidates]);

  const visibleCandidates = useMemo(() => {
    if (filter === 'excluded' || filter === 'open') return [];
    return ruleCandidates.filter(({ item, annotation }) => {
      if (filter === 'pending' && annotation?.verdict) return false;
      if (filter === 'confirmed' && annotation?.verdict !== 'confirmed') return false;
      if (filter === 'false_positive' && annotation?.verdict !== 'false_positive') return false;
      if (!q) return true;
      return (
        item.title.toLowerCase().includes(q)
        || item.location.path.toLowerCase().includes(q)
        || (item.description?.toLowerCase().includes(q) ?? false)
        || (item.impact?.toLowerCase().includes(q) ?? false)
      );
    });
  }, [ruleCandidates, filter, q]);

  const visibleExcluded = useMemo(() => {
    if (filter !== 'all' && filter !== 'excluded') return [];
    return ruleExcluded.filter(({ item }) => (
      !q
      || item.title.toLowerCase().includes(q)
      || item.reason.toLowerCase().includes(q)
      || (item.refs?.some((r) => r.path.toLowerCase().includes(q)) ?? false)
    ));
  }, [ruleExcluded, filter, q]);

  const visibleOpenItems = useMemo(() => {
    if (filter !== 'all' && filter !== 'open') return [];
    return ruleOpenItems.filter((item) => (
      !q
      || item.kind.toLowerCase().includes(q)
      || item.detail.toLowerCase().includes(q)
    ));
  }, [ruleOpenItems, filter, q]);

  // 键盘 J / K 切换当前可见候选条目
  useEffect(() => {
    if (visibleCandidates.length === 0) return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.ctrlKey || event.metaKey || event.altKey) return;
      const target = event.target as HTMLElement | null;
      if (
        target
        && (target.tagName === 'INPUT' || target.tagName === 'TEXTAREA' || target.tagName === 'SELECT' || target.isContentEditable)
      ) {
        return;
      }
      if (event.key !== 'j' && event.key !== 'k') return;
      const curPos = visibleCandidates.findIndex((c) => c.index === focusedCandIdx);
      const nextPos = event.key === 'j'
        ? Math.min(visibleCandidates.length - 1, curPos < 0 ? 0 : curPos + 1)
        : Math.max(0, curPos < 0 ? 0 : curPos - 1);
      const targetIdx = visibleCandidates[nextPos]?.index;
      if (targetIdx !== undefined) {
        event.preventDefault();
        setFocusedCandIdx(targetIdx);
        cardRefs.current.get(targetIdx)?.scrollIntoView({ block: 'nearest' });
      }
    };
    document.addEventListener('keydown', onKeyDown);
    return () => document.removeEventListener('keydown', onKeyDown);
  }, [visibleCandidates, focusedCandIdx]);

  const coverageLines = rep.coverage.files && rep.coverage.files.length > 0
    ? rep.coverage.files.map(coverageLine)
    : rep.coverage.files_read ?? [];
  const candidatePathsSet = candidatePaths(rep.candidates);

  const covTotalCount = rep.coverage.files?.length ?? rep.coverage.files_read?.length ?? 0;
  const covReadCount = rep.coverage.files
    ? rep.coverage.files.filter((f) => !f.unread_reason).length
    : covTotalCount;

  const confirmedEntries = useMemo(() => indexedCandidates.filter(isConfirmed), [indexedCandidates]);

  const copyConfirmedPrompt = async () => {
    if (confirmedEntries.length === 0 || exportBusy) return;
    setExportBusy(true);
    try {
      const promptText = await buildFixPrompt(
        scanId,
        runId,
        confirmedEntries.map((c) => ({ item: c.item, note: c.annotation.note })),
      );
      await navigator.clipboard.writeText(promptText);
      message.success(`已复制 ${confirmedEntries.length} 条已确认漏洞的修复 Prompt`);
    } catch {
      message.error('复制修复 Prompt 失败，请检查浏览器剪贴板权限');
    } finally {
      setExportBusy(false);
    }
  };

  const confirmedExportMenu: MenuProps['items'] = [
    {
      key: 'prompt',
      icon: <CopyOutlined />,
      label: '复制已确认修复 Prompt',
      onClick: () => void copyConfirmedPrompt(),
    },
    {
      key: 'md',
      icon: <DownloadOutlined />,
      label: '导出已确认 Markdown',
      onClick: () => {
        triggerDownload(
          `minisca-confirmed-${runId.slice(0, 8)}.md`,
          buildConfirmedMarkdown(runId, confirmedEntries),
          'text/markdown;charset=utf-8',
        );
      },
    },
    {
      key: 'json',
      icon: <DownloadOutlined />,
      label: '导出已确认 JSON',
      onClick: () => {
        triggerDownload(
          `minisca-confirmed-${runId.slice(0, 8)}.json`,
          buildConfirmedJson(scanId, runId, confirmedEntries),
          'application/json;charset=utf-8',
        );
      },
    },
  ];

  const filterBar = (
    <div className="ms-triage-bar">
      <div className="ms-triage-filters">
        <Segmented
          size="small"
          value={filter}
          onChange={(val) => setFilter(val as TriageFilter)}
          options={[
            { label: '全部', value: 'all' },
            { label: `问题 ${ruleCandidates.length}`, value: 'candidates' },
            { label: `待审核 ${counts.pending}`, value: 'pending' },
            { label: `已确认 ${counts.confirmed}`, value: 'confirmed' },
            { label: `误报 ${counts.fp}`, value: 'false_positive' },
            { label: `已排除 ${ruleExcluded.length}`, value: 'excluded' },
            { label: `待补充 ${ruleOpenItems.length}`, value: 'open' },
          ]}
        />
      </div>
      <div className="ms-triage-search-row">
        <Input
          allowClear
          size="small"
          prefix={<SearchOutlined />}
          placeholder="搜索问题标题、文件路径或描述…"
          aria-label="筛选问题条目"
          value={query}
          onChange={(e) => setQuery(e.target.value)}
          className="ms-triage-search"
        />
        {visibleCandidates.length > 1 && (
          <span className="ms-triage-kbd-hint" aria-hidden="true">
            <kbd>J</kbd>/<kbd>K</kbd> 切换条目
          </span>
        )}
        <Dropdown
          trigger={['click']}
          disabled={confirmedEntries.length === 0 || exportBusy}
          menu={{ items: confirmedExportMenu }}
        >
          <Tooltip
            title={confirmedEntries.length === 0
              ? '先将至少一条问题标为「确认漏洞」，即可导出清单或复制修复 Prompt'
              : '批量导出已确认漏洞或生成带源码片段的修复 Prompt'}
          >
            <Button
              size="small"
              icon={<DownloadOutlined />}
              loading={exportBusy}
              disabled={confirmedEntries.length === 0}
              className="ms-triage-export-btn"
            >
              已确认导出 ({confirmedEntries.length}) <DownOutlined />
            </Button>
          </Tooltip>
        </Dropdown>
      </div>
    </div>
  );

  const excludedContent = (
    <ul className="ms-excluded-list">
      {visibleExcluded.map(({ item, index }) => (
        <li key={index}>
          <MinusCircleOutlined style={{ color: 'var(--ms-success-text)' }} />
          <div className="ms-excluded-entry">
            <div className="ms-excluded-head">
              <strong>{item.title}</strong>
              <AnnotateControls
                scanId={scanId}
                runId={runId}
                kind="excluded"
                index={index}
                annotation={annotations[`excluded:${index}`]}
                onDone={(next) => onAnnotationChange('excluded', index, next)}
              />
            </div>
            <BusinessEvidence item={item} scanId={scanId} runId={runId} onInspectTarget={onInspectTarget} />
            <div className="ms-excluded-reason">{item.reason}</div>
            {item.refs && item.refs.length > 0 && (
              <div className="ms-candidate-refs">
                {item.refs.map((ref, idx) => (
                  <RefLink
                    key={idx}
                    scanId={scanId}
                    runId={runId}
                    ref={ref}
                    onInspectTarget={onInspectTarget}
                  />
                ))}
              </div>
            )}
          </div>
        </li>
      ))}
    </ul>
  );

  return (
    <div className="ms-report">
      {businessRules && (
        <BusinessRuleList
          rules={businessRules}
          review={{
            report: rep,
            selected: selectedRule,
            onSelect: (ruleId) => {
              setSelectedRule(ruleId);
              setFilter('all');
              setQuery('');
              setFocusedCandIdx(-1);
              onInspectTarget(null);
            },
          }}
        />
      )}
      {rep.business_profile && (
        <BusinessProfilePanel
          profile={rep.business_profile}
          scanId={scanId}
          runId={runId}
          activeTarget={activeTarget}
          onInspectTarget={onInspectTarget}
        />
      )}
      {rep.attack_chains && rep.attack_chains.length > 0 && (
        <AttackChainsPanel
          chains={rep.attack_chains}
          candidates={rep.candidates}
          onSelectCandidate={(idx) => {
            setFilter('all');
            setFocusedCandIdx(idx);
            cardRefs.current.get(idx)?.scrollIntoView({ behavior: 'smooth', block: 'center' });
          }}
        />
      )}
      {filterBar}

      {(filter === 'all' || filter === 'candidates' || filter === 'pending' || filter === 'confirmed' || filter === 'false_positive') && (
        visibleCandidates.length > 0 ? (
          <ul className="ms-candidate-list">
            {visibleCandidates.map(({ item, index, annotation }) => (
              <CandidateCard
                key={index}
                scanId={scanId}
                runId={runId}
                item={item}
                index={index}
                focused={focusedCandIdx === index}
                annotation={annotation}
                activeTarget={activeTarget}
                onFocus={() => setFocusedCandIdx(index)}
                onAnnotate={(idx, next) => onAnnotationChange('candidate', idx, next)}
                onInspectTarget={onInspectTarget}
                onOpenSkillDraft={setDraftIndex}
                cardRef={(el) => {
                  if (el) cardRefs.current.set(index, el);
                  else cardRefs.current.delete(index);
                }}
              />
            ))}
          </ul>
        ) : selectedRule !== null && filter === 'all' && (visibleExcluded.length > 0 || visibleOpenItems.length > 0) ? null : (
          <div className="ms-triage-empty">
            <Empty
              image={Empty.PRESENTED_IMAGE_SIMPLE}
              description={selectedRule && filter === 'all' && !q
                ? '本次报告暂无与该条款关联的审查条目'
                : ruleCandidates.length === 0 && selectedRule === null
                  ? '本次已审查范围内未形成漏洞候选'
                  : '当前筛选条件下没有匹配的候选条目'}
            />
          </div>
        )
      )}

      {visibleExcluded.length > 0 && (
        filter === 'excluded' || selectedRule !== null ? (
          <div className="ms-excluded-panel">
            {excludedContent}
          </div>
        ) : (
          <Collapse
            size="small"
            items={[{
              key: 'excluded',
              label: `已排除项（${visibleExcluded.length}）`,
              children: excludedContent,
            }]}
          />
        )
      )}

      {visibleOpenItems.length > 0 && (
        <section className="ms-open-section" aria-label="待补充核查">
          <div className="ms-open-head">
            <QuestionCircleOutlined style={{ color: 'var(--ms-warning-text)' }} />
            <span>待补充核查（{visibleOpenItems.length}）</span>
          </div>
          <ul className="ms-open-list">
            {visibleOpenItems.map((item, i) => {
              const kindLabel = openItemKindLabels[item.kind] ?? item.kind;
              const entry = item.entrypoint_id ? entrypointsById.get(item.entrypoint_id) : undefined;
              return (
                <li key={i} className="ms-open-card">
                  <div className="ms-open-card-main">
                    <span className="ms-field-key">
                      {kindLabel}{item.entrypoint_id ? ` · ${item.entrypoint_id}` : ''}
                      {item.rule_ids?.length ? ` · ${item.rule_ids.join('、')}` : ''}
                    </span>
                    <span>{item.detail}</span>
                  </div>
                  {(entry || onPrefillFollowUp) && (
                    <div className="ms-entrypoint-actions">
                      {entry && (
                        <Button
                          size="small"
                          type="link"
                          icon={<CodeOutlined />}
                          onClick={() => onInspectTarget({ path: entry.path, start: entry.start, end: entry.end })}
                        >
                          查看源码
                        </Button>
                      )}
                      {onPrefillFollowUp && (
                        <Button
                          size="small"
                          type="link"
                          icon={<FileSearchOutlined />}
                          onClick={() => onPrefillFollowUp(entry ? entrypointFollowUp(entry)
                            : `针对待补充项「${item.detail}」继续核对相关源码并给出明确结论。`)}
                        >
                          补充分析
                        </Button>
                      )}
                    </div>
                  )}
                </li>
              );
            })}
          </ul>
        </section>
      )}

      {filter === 'all' && (
        <Collapse
          size="small"
          items={[{
            key: 'coverage',
            label: `文件阅读覆盖（已读 ${covReadCount}/${covTotalCount}）`,
            children: (
              <div className="ms-coverage">
                <div className="ms-code-bar">
                  <span>覆盖分布概览</span>
                  <CopyButton
                    text={coverageLines.join('\n')}
                    label="复制覆盖明细"
                  />
                </div>
                {rep.coverage.files && rep.coverage.files.length > 0 && (
                  <div className="ms-coverage-map-wrap">
                    <CoverageMap files={rep.coverage.files} candidatePaths={candidatePathsSet} />
                    <div className="ms-coverage-legend" aria-hidden="true">
                      <span><i className="ms-cov-full" />已读</span>
                      <span><i className="ms-cov-partial" />部分读取</span>
                      <span><i className="ms-cov-unread" />未读取</span>
                      <span><i className="ms-cov-candidate-dot" />存在候选</span>
                    </div>
                  </div>
                )}
                <pre className="ms-mono ms-coverage-body">
                  {coverageLines.join('\n') || '（无覆盖记录）'}
                  {rep.coverage.note ? `\n${rep.coverage.note}` : ''}
                </pre>
              </div>
            ),
          }]}
        />
      )}
      {draftIndex !== null && (
        <Suspense fallback={null}>
          <SkillDraftDialog
            open
            scanId={scanId}
            runId={runId}
            findingIndex={draftIndex}
            onClose={() => setDraftIndex(null)}
            onSaved={() => onSkillSaved?.()}
          />
        </Suspense>
      )}
    </div>
  );
}
