import { Button } from 'antd';
import type { BusinessRule, RunReport } from '../api';

type RuleReview = {
  report: NonNullable<RunReport['run']['report']>;
  selected: string | null;
  onSelect: (ruleId: string | null) => void;
};

export function BusinessRuleList({ rules, review }: { rules: BusinessRule[]; review?: RuleReview }) {
  return (
    <details className="ms-business-rules" open={review ? true : undefined}>
      <summary>{review ? '按条款查看' : '用户业务规则'}（{rules.length} 条）</summary>
      {review?.selected && (
        <Button type="link" size="small" onClick={() => review.onSelect(null)}>返回全部条款</Button>
      )}
      <dl>
        {rules.map((rule) => {
          const counts = review && [
            { label: '候选', count: review.report.candidates.filter((item) => item.rule_ids?.includes(rule.id)).length },
            { label: '已排除', count: review.report.excluded.filter((item) => item.rule_ids?.includes(rule.id)).length },
            { label: '待补充', count: review.report.open_items.filter((item) => item.rule_ids?.includes(rule.id)).length },
          ];
          const status = counts?.filter(({ count }) => count > 0).map(({ label, count }) => `${label} ${count}`).join(' · ');
          return (
            <div key={rule.id}>
              <dt className="ms-mono">{rule.id}</dt>
              <dd>
                {rule.text}
                {review && (
                  <div className="ms-business-rule-result">
                    <span>{status || '暂无关联结论'}</span>
                    <Button
                      type="link"
                      size="small"
                      aria-pressed={review.selected === rule.id}
                      aria-label={`查看 ${rule.id} 的审查结果`}
                      onClick={() => review.onSelect(rule.id)}
                    >
                      {review.selected === rule.id ? '正在查看' : '查看结果'}
                    </Button>
                  </div>
                )}
              </dd>
            </div>
          );
        })}
      </dl>
    </details>
  );
}
