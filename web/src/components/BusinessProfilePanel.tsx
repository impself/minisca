import type { BusinessProfile } from '../api';
import { RefLink } from './report/RefLink';
import type { CodeInspectionTarget } from './report/types';

const basisMeta: Record<string, { label: string; cls: string }> = {
  source: { label: '源码依据', cls: 'ms-chip ms-chip--ok' },
  inferred: { label: '推断', cls: 'ms-chip ms-chip--info' },
  unknown: { label: '未知', cls: 'ms-chip ms-chip--warn' },
};

export function BusinessProfilePanel({
  profile,
  scanId,
  runId,
  activeTarget,
  onInspectTarget,
}: {
  profile: BusinessProfile;
  scanId: string;
  runId: string;
  activeTarget?: CodeInspectionTarget | null;
  onInspectTarget: (target: CodeInspectionTarget | null) => void;
}) {
  return (
    <details className="ms-business-profile" open>
      <summary className="ms-business-profile-summary">
        <span className="ms-label">业务背景画像</span>
        {profile.domain && <span className="ms-business-profile-domain">{profile.domain}</span>}
        {profile.files_analyzed.length > 0 && (
          <span className="ms-mono ms-business-profile-meta">
            已读 {profile.files_analyzed.length} 份源码
          </span>
        )}
      </summary>
      <div className="ms-business-profile-body">
        <p className="ms-business-profile-text">{profile.summary}</p>

        {profile.roles.length > 0 && (
          <div className="ms-business-profile-section">
            <div className="ms-field-key">角色与权限边界</div>
            <ul className="ms-business-profile-list">
              {profile.roles.map((role, idx) => {
                const badge = basisMeta[role.basis] ?? basisMeta.inferred;
                return (
                  <li key={`${role.name}-${idx}`} className="ms-business-profile-item">
                    <div className="ms-business-profile-row">
                      <strong>{role.name}</strong>
                      <span className={badge.cls}>{badge.label}</span>
                      <span>{role.permissions}</span>
                    </div>
                    {role.refs.length > 0 && (
                      <div className="ms-candidate-refs">
                        {role.refs.map((ref, rIdx) => (
                          <RefLink
                            key={rIdx}
                            scanId={scanId}
                            runId={runId}
                            ref={ref}
                            active={Boolean(
                              activeTarget
                              && activeTarget.path === ref.path
                              && activeTarget.start === ref.start
                              && activeTarget.end === ref.end,
                            )}
                            onInspectTarget={onInspectTarget}
                          />
                        ))}
                      </div>
                    )}
                  </li>
                );
              })}
            </ul>
          </div>
        )}

        {profile.core_flows.length > 0 && (
          <div className="ms-business-profile-section">
            <div className="ms-field-key">核心业务流程与敏感资产</div>
            <ul className="ms-business-profile-list">
              {profile.core_flows.map((flow, idx) => {
                const badge = basisMeta[flow.basis] ?? basisMeta.inferred;
                return (
                  <li key={`${flow.name}-${idx}`} className="ms-business-profile-item">
                    <div className="ms-business-profile-row">
                      <strong>{flow.name}</strong>
                      <span className={badge.cls}>{badge.label}</span>
                      <span>资产：{flow.assets}</span>
                    </div>
                    {flow.entrypoints.length > 0 && (
                      <div className="ms-business-profile-eps ms-mono">
                        入口：{flow.entrypoints.join(' · ')}
                      </div>
                    )}
                    {flow.refs.length > 0 && (
                      <div className="ms-candidate-refs">
                        {flow.refs.map((ref, rIdx) => (
                          <RefLink
                            key={rIdx}
                            scanId={scanId}
                            runId={runId}
                            ref={ref}
                            active={Boolean(
                              activeTarget
                              && activeTarget.path === ref.path
                              && activeTarget.start === ref.start
                              && activeTarget.end === ref.end,
                            )}
                            onInspectTarget={onInspectTarget}
                          />
                        ))}
                      </div>
                    )}
                  </li>
                );
              })}
            </ul>
          </div>
        )}

        {profile.trust_boundaries.length > 0 && (
          <div className="ms-business-profile-section">
            <div className="ms-field-key">信任边界</div>
            <ul className="ms-business-profile-list">
              {profile.trust_boundaries.map((tb, idx) => {
                const badge = basisMeta[tb.basis] ?? basisMeta.inferred;
                return (
                  <li key={`${tb.boundary}-${idx}`} className="ms-business-profile-item">
                    <div className="ms-business-profile-row">
                      <strong>{tb.boundary}</strong>
                      <span className={badge.cls}>{badge.label}</span>
                      <span>{tb.detail}</span>
                    </div>
                  </li>
                );
              })}
            </ul>
          </div>
        )}

        {profile.security_assumptions.length > 0 && (
          <div className="ms-business-profile-section">
            <div className="ms-field-key">安全假设与未知项</div>
            <ul className="ms-business-profile-list">
              {profile.security_assumptions.map((item, idx) => {
                const badge = basisMeta[item.kind] ?? basisMeta.inferred;
                return (
                  <li key={idx} className="ms-business-profile-item">
                    <div className="ms-business-profile-row">
                      <span className={badge.cls}>{badge.label}</span>
                      <span>{item.detail}</span>
                    </div>
                    {item.refs.length > 0 && (
                      <div className="ms-candidate-refs">
                        {item.refs.map((ref, rIdx) => (
                          <RefLink
                            key={rIdx}
                            scanId={scanId}
                            runId={runId}
                            ref={ref}
                            active={Boolean(
                              activeTarget
                              && activeTarget.path === ref.path
                              && activeTarget.start === ref.start
                              && activeTarget.end === ref.end,
                            )}
                            onInspectTarget={onInspectTarget}
                          />
                        ))}
                      </div>
                    )}
                  </li>
                );
              })}
            </ul>
          </div>
        )}

        {profile.audit_priorities.length > 0 && (
          <div className="ms-business-profile-section">
            <div className="ms-field-key">结合业务的优先审计重点</div>
            <ul className="ms-business-profile-priorities">
              {profile.audit_priorities.map((p, idx) => (
                <li key={idx}>{p}</li>
              ))}
            </ul>
          </div>
        )}
      </div>
    </details>
  );
}
