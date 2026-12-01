import type { BusinessRule } from '../api';

export function BusinessRuleList({ rules }: { rules: BusinessRule[] }) {
  return (
    <details className="ms-business-rules">
      <summary>用户业务规则（{rules.length} 条）</summary>
      <dl>
        {rules.map((rule) => (
          <div key={rule.id}>
            <dt className="ms-mono">{rule.id}</dt>
            <dd>{rule.text}</dd>
          </div>
        ))}
      </dl>
    </details>
  );
}
