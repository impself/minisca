import test from 'node:test';
import assert from 'node:assert/strict';
import { ApiError } from '../src/api/http';
import { parseWorkItemActivity } from '../src/api/scans';
import { buildValidAttackChains, resolveCandidateGraphStatus } from '../src/components/graphModel';
import {
  collectCandidateAnchorsForPath,
  collectReportAnchorsForPath,
  findMatchingAnchorIndex,
  resolveFocusRange,
} from '../src/components/report/codeAnchors';
import type { AttackChain, CandidateAnnotation, ReportCandidate } from '../src/api';

test('parseWorkItemActivity 解析批量复核 batch_verdicts 与证据引用', () => {
  const empty = parseWorkItemActivity(undefined);
  assert.deepEqual(empty.assignments, []);
  assert.deepEqual(empty.batch_verdicts, []);

  const activity = parseWorkItemActivity({
    batch_verdicts: [
      {
        candidate_id: 'C1',
        target_location: { path: 'src/auth.go', start: 10, end: 18 },
        verdict: {
          decision: 'support',
          reason: '未做参数化绑定',
          refs: [
            { path: 'src/auth.go', start: 12, end: 15, evidence_id: 'ev-101' },
            { path: 'src/db.go', start: 40, end: 42 },
            { path: 'bad.go', start: 0, end: 5 }, // 非法行号应被过滤
          ],
        },
      },
      {
        candidate_id: 'C2',
        target_location: { path: 'src/order.go', start: 50, end: 60 },
      },
    ],
  });

  assert.equal(activity.batch_verdicts.length, 2);
  assert.equal(activity.batch_verdicts[0].candidate_id, 'C1');
  assert.deepEqual(activity.batch_verdicts[0].target_location, { path: 'src/auth.go', start: 10, end: 18 });
  assert.equal(activity.batch_verdicts[0].verdict?.decision, 'support');
  assert.equal(activity.batch_verdicts[0].verdict?.refs.length, 2);
  assert.equal(activity.batch_verdicts[0].verdict?.refs[0].evidence_id, 'ev-101');
  assert.equal(activity.batch_verdicts[0].verdict?.refs[1].evidence_id, undefined);
  assert.equal(activity.batch_verdicts[1].verdict, undefined);
});

test('parseWorkItemActivity 对非法 batch_verdicts 结构抛出 ApiError', () => {
  assert.throws(
    () => parseWorkItemActivity({ batch_verdicts: 'not-an-array' }),
    (err: unknown) => err instanceof ApiError,
  );
  assert.throws(
    () => parseWorkItemActivity({ batch_verdicts: [{ target_location: { path: 'a.go', start: 1, end: 2 } }] }),
    (err: unknown) => err instanceof ApiError,
  );
});

test('resolveCandidateGraphStatus 按人工判定与真实复核状态派生图谱状态', () => {
  const baseCand: ReportCandidate = {
    title: 'SQL 注入',
    location: { path: 'app.go', start: 10, end: 12 },
  };

  assert.equal(resolveCandidateGraphStatus(baseCand).label, '待人工核查');

  assert.equal(
    resolveCandidateGraphStatus({
      ...baseCand,
      verification_review: { status: 'confirmed_both' },
    }).label,
    '双方独立确认',
  );

  assert.equal(
    resolveCandidateGraphStatus({
      ...baseCand,
      verification_review: { status: 'arbitrated_confirmed' },
    }).label,
    '争议仲裁确认',
  );

  assert.equal(
    resolveCandidateGraphStatus({
      ...baseCand,
      verification_review: { status: 'disputed', verifier_verdict: 'insufficient' },
    }).label,
    '复核证据不足',
  );

  assert.equal(
    resolveCandidateGraphStatus({
      ...baseCand,
      verification_review: { status: 'disputed', verifier_verdict: 'exclude' },
    }).label,
    '复核有分歧',
  );

  const confirmedAnn: CandidateAnnotation = { kind: 'candidate', item_index: 0, verdict: 'confirmed', note: '' };
  const confirmedStatus = resolveCandidateGraphStatus(
    { ...baseCand, verification_review: { status: 'disputed' } },
    confirmedAnn,
  );
  assert.equal(confirmedStatus.label, '人工已确认');
  assert.equal(confirmedStatus.isFalsePositive, false);

  const fpAnn: CandidateAnnotation = { kind: 'candidate', item_index: 0, verdict: 'false_positive', note: '已净化' };
  const fpStatus = resolveCandidateGraphStatus(
    { ...baseCand, verification_review: { status: 'confirmed_both' } },
    fpAnn,
  );
  assert.equal(fpStatus.label, '人工标误报');
  assert.equal(fpStatus.isFalsePositive, true);
});

test('buildValidAttackChains 严格边界校验并去除相邻重复与非法索引', () => {
  const chains: AttackChain[] = [
    {
      title: '越权提权链',
      severity: 'critical',
      candidate_indices: [-1, 0, 0, 2, 99, 1.5, 1],
      steps: ['步 1', '步 2'],
      business_impact: '接管管理员',
    },
    {
      title: '全部越界的链',
      severity: 'medium',
      candidate_indices: [5, -2],
      steps: [],
      business_impact: '',
    },
  ];

  const valid = buildValidAttackChains(chains, 3);
  assert.equal(valid.length, 1);
  assert.deepEqual(valid[0].validIndices, [0, 2, 1]);
  assert.deepEqual(valid[0].hops, [
    { from: 0, to: 2, step: 1 },
    { from: 2, to: 1, step: 2 },
  ]);
  assert.deepEqual(buildValidAttackChains(chains, 0), []);
});

test('collectCandidateAnchorsForPath 与 collectReportAnchorsForPath 收集排序命名锚点', () => {
  const candA: ReportCandidate = {
    title: '注入',
    location: { path: 'srv/handler.go', start: 40, end: 45 },
    trace_steps: [
      { path: 'srv/handler.go', start: 12, end: 15, evidence_id: 'ev-1', description: '读取参数' },
      { path: 'srv/other.go', start: 3, end: 5, evidence_id: 'ev-2', description: '无关文件' },
    ],
    verification_review: {
      status: 'arbitrated_confirmed',
      verifier_refs: [{ path: 'srv/handler.go', start: 25, end: 28, evidence_id: 'ev-3' }],
      arbiter_refs: [{ path: 'srv/handler.go', start: 50, end: 52, evidence_id: 'ev-4' }],
    },
  };

  const single = collectCandidateAnchorsForPath(candA, 'srv/handler.go', 0);
  assert.deepEqual(
    single.map((a) => [a.kind, a.start, a.end]),
    [
      ['trace', 12, 15],
      ['verifier', 25, 28],
      ['primary', 40, 45],
      ['arbiter', 50, 52],
    ],
  );
  assert.equal(findMatchingAnchorIndex(single, { start: 40, end: 45 }), 2);
  assert.equal(findMatchingAnchorIndex(single, { start: 26, end: 30 }), 1);
  // 外部明确传入与全部锚点均无重叠的行区间时（例如源码浏览器点击攻击面入口），
  // 返回 -1 避免劫持用户请求的高亮区间。
  assert.equal(findMatchingAnchorIndex(single, { start: 99, end: 100 }), -1);
  assert.equal(findMatchingAnchorIndex(single, undefined), 0);
  assert.equal(findMatchingAnchorIndex([], { start: 1, end: 2 }), -1);

  // 相交锚点只用于标记当前锚点，不得覆盖用户点击的精确区间。
  const clickedFocus = resolveFocusRange(single[1], { start: 26, end: 30 }, null);
  assert.deepEqual(clickedFocus, { start: 26, end: 30 });
  // 手动切换锚点后才改用锚点区间；外部区间变化后，这次选择失效。
  assert.deepEqual(resolveFocusRange(single[1], { start: 26, end: 30 }, clickedFocus), { start: 25, end: 28 });
  assert.deepEqual(resolveFocusRange(single[1], { start: 27, end: 30 }, clickedFocus), { start: 27, end: 30 });
  assert.deepEqual(resolveFocusRange(single[1], undefined, null), { start: 25, end: 28 });

  const candB: ReportCandidate = {
    title: '越权',
    location: { path: 'srv/handler.go', start: 8, end: 10 },
  };
  const all = collectReportAnchorsForPath([candA, candB], 'srv/handler.go');
  assert.equal(all.length, 5);
  assert.equal(all[0].label, '#02 主位置');
  assert.equal(all[0].start, 8);
});
