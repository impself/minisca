import { useEffect, useState } from 'react';
import { Button } from 'antd';
import {
  getAgentPlan,
  type AgentAssignment,
  type RunReport,
  type WorkItemActivity,
  type WorkItemKind,
  type WorkItemVerdictRef,
} from '../api';
import type { ScanEventMsg } from '../events';
import { roundStatusLabels as timelineRoundStatusLabels } from '../status';

export const workRoles: Record<WorkItemKind, { name: string; task: string }> = {
  plan: { name: '规划 Agent', task: '结合业务画像确定审查重点，分配并行调查任务。' },
  investigate: { name: '调查 Agent', task: '阅读分配的源码，整理候选问题、排除项和待核查项。' },
  verify: { name: '独立复核 Agent', task: '按源码位置逐条或批量核对候选问题，给出独立结论与反证。' },
  finalize: {
    name: '系统汇总',
    task: '汇总调查与独立复核结果，必要时执行争议仲裁（Arbiter）与归约研判（Synthesizer），核对证据并生成最终报告。',
  },
};

interface RecordedRoleSpec {
  role: string;
  name: string;
  task: string;
  kind?: WorkItemKind;
}

const recordedRoles: readonly RecordedRoleSpec[] = [
  { role: 'profiler', name: '业务分析 Agent', task: '梳理源码业务域、角色权限、核心流程与信任边界，指导后续审查。' },
  { role: 'planner', name: workRoles.plan.name, task: workRoles.plan.task, kind: 'plan' },
  { role: 'worker', name: workRoles.investigate.name, task: workRoles.investigate.task, kind: 'investigate' },
  { role: 'verifier', name: workRoles.verify.name, task: workRoles.verify.task, kind: 'verify' },
  { role: 'arbiter', name: '争议仲裁 Agent', task: '针对调查与独立复核存在分歧的候选进行三方源码裁决。' },
  { role: 'synthesizer', name: '归约研判 Agent', task: '对已确认候选做语义去重归并，并基于源码证据识别组合攻击链。' },
];

const decisionLabels: Record<string, { label: string; cls: string }> = {
  support: { label: '支持候选', cls: 'ms-chip--ok' },
  exclude: { label: '建议排除', cls: 'ms-chip--warn' },
  insufficient: { label: '证据不足', cls: 'ms-chip--warn' },
};

// ok 与 concluded 描述已保存的记录（运行结束后仍然成立），与事件时间线的「进行中/已完成」不同。
const roundStatusLabels: Record<string, string> = {
  ...timelineRoundStatusLabels,
  ok: '已记录本轮操作',
  concluded: '已提交结论',
};

function formatLoc(loc: { path: string; start: number; end: number }): string {
  return `${loc.path}:${loc.start}${loc.end === loc.start ? '' : `–${loc.end}`}`;
}

function AssignmentList({ assignments }: { assignments: AgentAssignment[] }) {
  return (
    <ul className="ms-agent-work-list" aria-label="已保存的调查分工">
      {assignments.map((assignment, index) => (
        <li key={`${assignment.work_id}:${index}`}>
          <strong className="ms-mono">{assignment.work_id}</strong> {assignment.open_question}
        </li>
      ))}
    </ul>
  );
}

function FindingCounts({ candidates, excluded, open }: { candidates: number; excluded: number; open: number }) {
  return <p className="ms-agent-work-text">候选 {candidates} 项 · 排除 {excluded} 项 · 待核查 {open} 项</p>;
}

function VerdictRefLinks({
  refs,
  openingEvidenceId,
  onInspectRef,
}: {
  refs: WorkItemVerdictRef[];
  openingEvidenceId?: string | null;
  onInspectRef?: (ref: WorkItemVerdictRef) => void;
}) {
  if (refs.length === 0) return null;
  return (
    <div className="ms-batch-verdict-refs" aria-label="复核证据引用">
      {refs.map((ref, idx) => {
        const label = formatLoc(ref);
        if (!onInspectRef) {
          return <code key={`${label}:${idx}`} className="ms-agent-work-location">{label}</code>;
        }
        return (
          <Button
            key={`${ref.evidence_id ?? label}:${idx}`}
            type="link"
            size="small"
            className="ms-mono ms-dag-evidence-link"
            loading={Boolean(ref.evidence_id && openingEvidenceId === ref.evidence_id)}
            onClick={() => onInspectRef(ref)}
            aria-label={`查看复核引用 ${label}`}
          >
            {label}
          </Button>
        );
      })}
    </div>
  );
}

export function AgentWorkResult({
  activity,
  kind,
  openingEvidenceId,
  onInspectRef,
}: {
  activity: WorkItemActivity;
  kind: WorkItemKind;
  openingEvidenceId?: string | null;
  onInspectRef?: (ref: WorkItemVerdictRef) => void;
}) {
  const {
    open_question: question,
    target_location: target,
    assignments,
    findings,
    verdict,
    batch_verdicts: batchVerdicts,
  } = activity;

  const batchSummary = batchVerdicts.reduce(
    (acc, item) => {
      const dec = item.verdict?.decision;
      if (dec === 'support') acc.support++;
      else if (dec === 'exclude') acc.exclude++;
      else if (dec === 'insufficient') acc.insufficient++;
      else acc.pending++;
      return acc;
    },
    { support: 0, exclude: 0, insufficient: 0, pending: 0 },
  );

  const hasSavedResult = assignments.length > 0 || Boolean(findings) || Boolean(verdict) || batchVerdicts.length > 0;

  return (
    <div className="ms-dag-inspector-block">
      <div className="ms-dag-inspector-subhead">分工与结果</div>
      <p className="ms-agent-work-text">{question || workRoles[kind].task}</p>
      {target && (
        <p className="ms-agent-work-text">
          复核位置：
          {onInspectRef ? (
            <Button
              type="link"
              size="small"
              className="ms-mono ms-dag-evidence-link"
              onClick={() => onInspectRef(target)}
            >
              {formatLoc(target)}
            </Button>
          ) : (
            <code className="ms-mono">{formatLoc(target)}</code>
          )}
        </p>
      )}
      {assignments.length > 0 && <AssignmentList assignments={assignments} />}
      {findings && (
        <>
          <FindingCounts candidates={findings.candidates.length} excluded={findings.excluded_count} open={findings.open_count} />
          {findings.candidates.length > 0 && (
            <ul className="ms-agent-work-list" aria-label="本项候选问题">
              {findings.candidates.map((candidate, index) => (
                <li key={index}>
                  <span>{candidate.title}</span>
                  {candidate.location && (
                    onInspectRef ? (
                      <Button
                        type="link"
                        size="small"
                        className="ms-mono ms-dag-evidence-link"
                        onClick={() => onInspectRef(candidate.location!)}
                      >
                        {formatLoc(candidate.location)}
                      </Button>
                    ) : (
                      <code className="ms-agent-work-location">
                        {formatLoc(candidate.location)}
                      </code>
                    )
                  )}
                </li>
              ))}
            </ul>
          )}
        </>
      )}
      {verdict && (
        <div className="ms-batch-verdict-single">
          <p className="ms-agent-work-text">
            <strong>{decisionLabels[verdict.decision]?.label ?? '未取得明确复核结论'}</strong>
            {verdict.reason && `：${verdict.reason}`}
          </p>
          <VerdictRefLinks
            refs={verdict.refs}
            openingEvidenceId={openingEvidenceId}
            onInspectRef={onInspectRef}
          />
        </div>
      )}
      {batchVerdicts.length > 0 && (
        <div className="ms-batch-verdicts">
          <p className="ms-agent-work-text ms-mono">
            批量复核共 {batchVerdicts.length} 项 · 支持 {batchSummary.support} · 建议排除 {batchSummary.exclude}
            {batchSummary.insufficient > 0 ? ` · 证据不足 ${batchSummary.insufficient}` : ''}
            {batchSummary.pending > 0 ? ` · 待结论 ${batchSummary.pending}` : ''}
          </p>
          <ul className="ms-batch-verdict-list" aria-label="批量复核逐项明细">
            {batchVerdicts.map((entry, idx) => {
              const decision = entry.verdict ? decisionLabels[entry.verdict.decision] : undefined;
              return (
                <li key={`${entry.candidate_id}:${idx}`} className="ms-batch-verdict-item">
                  <div className="ms-batch-verdict-head">
                    <span className="ms-badge ms-mono">{entry.candidate_id}</span>
                    {entry.target_location && (
                      onInspectRef ? (
                        <Button
                          type="link"
                          size="small"
                          className="ms-mono ms-dag-evidence-link"
                          onClick={() => onInspectRef(entry.target_location!)}
                        >
                          {formatLoc(entry.target_location)}
                        </Button>
                      ) : (
                        <code className="ms-agent-work-location">{formatLoc(entry.target_location)}</code>
                      )
                    )}
                    <span className={`ms-chip ${decision?.cls ?? 'ms-chip--muted'}`}>
                      {decision?.label ?? (entry.verdict ? entry.verdict.decision : '暂无复核结论')}
                    </span>
                  </div>
                  {entry.verdict?.reason && (
                    <p className="ms-agent-work-text ms-batch-verdict-reason">{entry.verdict.reason}</p>
                  )}
                  {entry.verdict && (
                    <VerdictRefLinks
                      refs={entry.verdict.refs}
                      openingEvidenceId={openingEvidenceId}
                      onInspectRef={onInspectRef}
                    />
                  )}
                </li>
              );
            })}
          </ul>
        </div>
      )}
      {!hasSavedResult && <p className="ms-chat-meta">暂无已保存的结果。</p>}
    </div>
  );
}

export function AgentRunRoles({ scanId, runId, events, report }: {
  scanId?: string;
  runId?: string;
  events: ScanEventMsg[];
  report?: RunReport['run']['report'];
}) {
  const [assignments, setAssignments] = useState<AgentAssignment[]>([]);
  const [planError, setPlanError] = useState(false);
  const checkpointEvent = events.filter((event) => event.type === 'run.finished' || event.type === 'run.paused').at(-1)?.seq;
  const hasReport = !!report;

  useEffect(() => {
    if (!scanId || !runId || (!hasReport && checkpointEvent === undefined)) return;
    let cancelled = false;
    getAgentPlan(scanId, runId)
      .then((plan) => {
        if (cancelled) return;
        setAssignments(plan);
        setPlanError(false);
      })
      .catch(() => { if (!cancelled) setPlanError(true); });
    return () => { cancelled = true; };
  }, [scanId, runId, hasReport, checkpointEvent]);

  const groups = recordedRoles.map((spec) => {
    const rounds = new Map<string, { count: number; note: string; status: string }>();
    for (const event of events) {
      if (event.type !== 'run.round' || event.payload.role !== spec.role) continue;
      const { work_id: workId, note, status } = event.payload;
      const key = typeof workId === 'string' ? workId : '';
      const previous = rounds.get(key);
      rounds.set(key, {
        count: (previous?.count ?? 0) + 1,
        note: typeof note === 'string' && note ? note : (previous?.note ?? ''),
        status: typeof status === 'string' ? status : '',
      });
    }
    return { spec, rounds };
  });
  const verdicts = report?.candidates.flatMap(({ title, verification_review: review }) => (
    review?.work_id && review.verifier_verdict && decisionLabels[review.verifier_verdict]
      ? [{ title, workId: review.work_id, decision: decisionLabels[review.verifier_verdict].label, reason: review.reason }]
      : []
  )) ?? [];
  const visibleGroups = groups.filter(({ spec, rounds }) => rounds.size > 0
    || (spec.kind === 'plan' && assignments.length > 0) || (spec.kind === 'verify' && verdicts.length > 0));

  return (
    <section aria-label="Agent 分工与结果">
      <div className="ms-timeline-section-head">
        <span className="ms-timeline-section-title">Agent 分工与结果</span>
      </div>
      {planError && <p className="ms-chat-meta" role="status">规划分工暂不可读。</p>}
      {visibleGroups.length === 0 && <p className="ms-chat-meta">暂无已保存的 Agent 分工记录。</p>}
      <div className="ms-timeline-stage-list">
        {visibleGroups.map(({ spec, rounds }) => (
          <section key={spec.role} className="ms-timeline-stage" aria-label={spec.name}>
            <div className="ms-timeline-stage-name">{spec.name}</div>
            <p className="ms-agent-work-text">{spec.task}</p>
            {spec.kind === 'plan' && assignments.length > 0 && <AssignmentList assignments={assignments} />}
            {rounds.size > 0 && (
              <ul className="ms-agent-work-list" aria-label="已保存的执行记录">
                {Array.from(rounds, ([workId, round]) => (
                  <li key={workId}>
                    <strong className="ms-mono">{workId}</strong>{workId && ' · '}{round.count} 条记录
                    {roundStatusLabels[round.status] && ` · ${roundStatusLabels[round.status]}`}
                    {round.note && <p className="ms-agent-work-text">{round.note}</p>}
                  </li>
                ))}
              </ul>
            )}
            {spec.kind === 'investigate' && report && (
              <>
                <strong>本次报告</strong>
                <FindingCounts candidates={report.candidates.length} excluded={report.excluded.length} open={report.open_items.length} />
              </>
            )}
            {spec.kind === 'verify' && verdicts.length > 0 && (
              <ul className="ms-agent-work-list" aria-label="已保存的独立复核结论">
                {verdicts.map((verdict, index) => (
                  <li key={`${verdict.workId}:${index}`}>
                    <strong>{verdict.workId} · {verdict.decision}</strong>：{verdict.title}
                    {verdict.reason && <p className="ms-agent-work-text">{verdict.reason}</p>}
                  </li>
                ))}
              </ul>
            )}
          </section>
        ))}
      </div>
    </section>
  );
}
