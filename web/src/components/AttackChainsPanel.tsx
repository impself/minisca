import type { AttackChain, ReportCandidate } from '../api';

const severityMeta: Record<AttackChain['severity'], { label: string; cls: string }> = {
  critical: { label: '严重', cls: 'ms-chip ms-chip--error' },
  high: { label: '高危', cls: 'ms-chip ms-chip--warn' },
  medium: { label: '中危', cls: 'ms-chip ms-chip--info' },
};

export function AttackChainsPanel({
  chains,
  candidates,
  onSelectCandidate,
}: {
  chains: AttackChain[];
  candidates: ReportCandidate[];
  onSelectCandidate?: (index: number) => void;
}) {
  if (chains.length === 0) return null;
  return (
    <details className="ms-business-profile" open>
      <summary className="ms-business-profile-summary">
        <span className="ms-label">组合攻击链</span>
        <span className="ms-mono ms-business-profile-meta">共 {chains.length} 条串联路径</span>
      </summary>
      <div className="ms-business-profile-body">
        <ul className="ms-business-profile-list">
          {chains.map((chain, idx) => {
            const badge = severityMeta[chain.severity] ?? severityMeta.high;
            return (
              <li key={`${chain.title}-${idx}`} className="ms-business-profile-item ms-attack-chain-item">
                <div className="ms-business-profile-row">
                  <span className={badge.cls}>{badge.label}</span>
                  <strong>{chain.title}</strong>
                </div>
                {chain.candidate_indices.length > 0 && (
                  <div className="ms-attack-chain-links">
                    {chain.candidate_indices.map((cIdx) => {
                      const cand = candidates[cIdx];
                      const label = cand ? `#${cIdx + 1} ${cand.title}` : `#${cIdx + 1}`;
                      return (
                        <button
                          key={cIdx}
                          type="button"
                          className="ms-ref-link ms-mono"
                          onClick={() => onSelectCandidate?.(cIdx)}
                        >
                          {label}
                        </button>
                      );
                    })}
                  </div>
                )}
                {chain.steps.length > 0 && (
                  <ol className="ms-business-profile-priorities">
                    {chain.steps.map((step, sIdx) => (
                      <li key={sIdx}>{step}</li>
                    ))}
                  </ol>
                )}
                {chain.business_impact && (
                  <p className="ms-business-profile-text">综合业务影响：{chain.business_impact}</p>
                )}
              </li>
            );
          })}
        </ul>
      </div>
    </details>
  );
}
