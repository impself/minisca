import { useEffect, useState } from 'react';
import { getAgentPlan, type AgentAssignment, type RunReport, type WorkItemActivity, type WorkItemKind } from '../api';
import type { ScanEventMsg } from '../events';
import { roundStatusLabels as timelineRoundStatusLabels } from '../status';

export const workRoles: Record<WorkItemKind, { name: string; task: string }> = {
  plan: { name: '规划 Agent', task: '确定审查重点，分配调查任务。' },
  investigate: { name: '调查 Agent', task: '阅读分配的源码，整理候选问题、排除项和待核查项。' },
  verify: { name: '独立复核 Agent', task: '按源码位置核对候选问题，给出独立结论。' },
  finalize: { name: '系统汇总', task: '合并已保存的结果、核对证据并生成报告。' },
};

const recordedRoles = [
  { role: 'planner', kind: 'plan' },
  { role: 'worker', kind: 'investigate' },
  { role: 'verifier', kind: 'verify' },
] as const;

const decisionLabels: Record<string, string> = {
  support: '支持候选',
  exclude: '建议排除',
  insufficient: '证据不足',
};

// ok 与 concluded 描述已保存的记录（运行结束后仍然成立），与事件时间线的「进行中/已完成」不同。
const roundStatusLabels: Record<string, string> = {
  ...timelineRoundStatusLabels,
  ok: '已记录本轮操作',
  concluded: '已提交结论',
};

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

export function AgentWorkResult({ activity, kind }: { activity: WorkItemActivity; kind: WorkItemKind }) {
  const { open_question: question, target_location: target, assignments, findings, verdict } = activity;
  return (
    <div className="ms-dag-inspector-block">
      <div className="ms-dag-inspector-subhead">分工与结果</div>
      <p className="ms-agent-work-text">{question || workRoles[kind].task}</p>
      {target && (
        <p className="ms-agent-work-text">复核位置：<code>{target.path}:{target.start}–{target.end}</code></p>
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
                    <code className="ms-agent-work-location">
                      {candidate.location.path}:{candidate.location.start}–{candidate.location.end}
                    </code>
                  )}
                </li>
              ))}
            </ul>
          )}
        </>
      )}
      {verdict && (
        <p className="ms-agent-work-text">
          <strong>{decisionLabels[verdict.decision] ?? '未取得明确复核结论'}</strong>
          {verdict.reason && `：${verdict.reason}`}
        </p>
      )}
      {assignments.length === 0 && !findings && !verdict && <p className="ms-chat-meta">暂无已保存的结果。</p>}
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

  const groups = recordedRoles.map(({ role, kind }) => {
    const rounds = new Map<string, { count: number; note: string; status: string }>();
    for (const event of events) {
      if (event.type !== 'run.round' || event.payload.role !== role) continue;
      const { work_id: workId, note, status } = event.payload;
      const key = typeof workId === 'string' ? workId : '';
      const previous = rounds.get(key);
      rounds.set(key, {
        count: (previous?.count ?? 0) + 1,
        note: typeof note === 'string' && note ? note : (previous?.note ?? ''),
        status: typeof status === 'string' ? status : '',
      });
    }
    return { kind, rounds };
  });
  const verdicts = report?.candidates.flatMap(({ title, verification_review: review }) => (
    review?.work_id && review.verifier_verdict && decisionLabels[review.verifier_verdict]
      ? [{ title, workId: review.work_id, decision: decisionLabels[review.verifier_verdict], reason: review.reason }]
      : []
  )) ?? [];
  const visibleGroups = groups.filter(({ kind, rounds }) => rounds.size > 0
    || (kind === 'plan' && assignments.length > 0) || (kind === 'verify' && verdicts.length > 0));

  return (
    <section aria-label="Agent 分工与结果">
      <div className="ms-timeline-section-head">
        <span className="ms-timeline-section-title">Agent 分工与结果</span>
      </div>
      {planError && <p className="ms-chat-meta" role="status">规划分工暂不可读。</p>}
      {visibleGroups.length === 0 && <p className="ms-chat-meta">暂无已保存的 Agent 分工记录。</p>}
      <div className="ms-timeline-stage-list">
        {visibleGroups.map(({ kind, rounds }) => (
          <section key={kind} className="ms-timeline-stage" aria-label={workRoles[kind].name}>
            <div className="ms-timeline-stage-name">{workRoles[kind].name}</div>
            <p className="ms-agent-work-text">{workRoles[kind].task}</p>
            {kind === 'plan' && assignments.length > 0 && <AssignmentList assignments={assignments} />}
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
            {kind === 'investigate' && report && (
              <>
                <strong>本次报告</strong>
                <FindingCounts candidates={report.candidates.length} excluded={report.excluded.length} open={report.open_items.length} />
              </>
            )}
            {kind === 'verify' && verdicts.length > 0 && (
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
