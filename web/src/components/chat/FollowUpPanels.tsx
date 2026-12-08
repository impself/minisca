import { CloseCircleOutlined, ThunderboltOutlined } from '@ant-design/icons';
import type { SkillRecommendations } from '../../api';
import type { QueuedFollowUp } from '../../followUpQueue';

interface QueuedFollowUpBarProps {
  items: QueuedFollowUp[];
  dispatchingQueueId?: string | null;
  onClear?: () => void;
  onEditItem: (item: QueuedFollowUp) => void;
  onRetryItem?: (itemId: string) => void;
  onRemoveItem?: (itemId: string) => void;
}

export function QueuedFollowUpBar({
  items,
  dispatchingQueueId,
  onClear,
  onEditItem,
  onRetryItem,
  onRemoveItem,
}: QueuedFollowUpBarProps) {
  if (items.length === 0) return null;
  return (
    <div className="ms-queue-bar" aria-label="待发送队列">
      <div className="ms-queue-head">
        <span>
          {items[0]?.error
            ? `待发送队列（${items.length}）· 队首提交被拒绝，请修改或重试`
            : `待发送队列（${items.length}）· 当前轮次结束后自动发送`}
        </span>
        <button
          type="button"
          className="ms-queue-clear"
          disabled={items.length === 1 && items[0]?.id === dispatchingQueueId}
          onClick={() => onClear?.()}
        >
          清空
        </button>
      </div>
      <ol className="ms-queue-list">
        {items.map((item, idx) => {
          const isDispatching = dispatchingQueueId === item.id;
          return (
            <li key={item.id} className={`ms-queue-item${item.error ? ' ms-queue-item--error' : ''}`}>
              <div className="ms-queue-row">
                <span className="ms-queue-idx ms-mono">#{idx + 1}</span>
                <span className="ms-queue-text">{item.focus}</span>
                {item.skillIds.length > 0 && (
                  <span className="ms-chip ms-chip--info">{item.skillIds.length} 技能</span>
                )}
                {item.error && (
                  <>
                    <button
                      type="button"
                      className="ms-queue-action"
                      onClick={() => onEditItem(item)}
                    >
                      填回编辑
                    </button>
                    <button
                      type="button"
                      className="ms-queue-action"
                      onClick={() => onRetryItem?.(item.id)}
                    >
                      重试
                    </button>
                  </>
                )}
                {isDispatching ? (
                  <span className="ms-chip ms-chip--info">发送中…</span>
                ) : (
                  <button
                    type="button"
                    className="ms-queue-remove"
                    aria-label={`移出队列第 ${idx + 1} 条`}
                    onClick={() => onRemoveItem?.(item.id)}
                  >
                    <CloseCircleOutlined />
                  </button>
                )}
              </div>
              {item.error && (
                <p className="ms-queue-error" role="alert">
                  未能启动：{item.error}
                </p>
              )}
            </li>
          );
        })}
      </ol>
    </div>
  );
}

interface RecommendedSkillsBarProps {
  recommended: SkillRecommendations;
  selectedSkillIds: string[];
  skillLimit: number;
  onToggleSkill: (id: string) => void;
}

export function RecommendedSkillsBar({
  recommended,
  selectedSkillIds,
  skillLimit,
  onToggleSkill,
}: RecommendedSkillsBarProps) {
  if (recommended.recommendations.length === 0) return null;
  return (
    <div className="ms-recommended-skills" role="region" aria-label="推荐审查技能">
      <div className="ms-recommended-skills-head">
        <span className="ms-recommended-skills-title">
          <ThunderboltOutlined /> 推荐技能
        </span>
        {recommended.detected_tags.length > 0 && (
          <span className="ms-recommended-tags ms-mono" title="从当前只读快照识别的技术标签">
            识别标签：{recommended.detected_tags.join(' / ')}
          </span>
        )}
      </div>
      <div className="ms-recommended-skills-list">
        {recommended.recommendations.slice(0, 6).map((rec) => {
          const active = selectedSkillIds.includes(rec.skill.id);
          const atLimit = !active && selectedSkillIds.length >= skillLimit;
          return (
            <button
              key={rec.skill.id}
              type="button"
              className={`ms-recommended-skill-btn${active ? ' ms-recommended-skill-btn--active' : ''}`}
              aria-pressed={active}
              disabled={atLimit}
              title={rec.skill.description || rec.skill.title}
              onClick={() => onToggleSkill(rec.skill.id)}
            >
              <span>{active ? '✓' : '+'} {rec.skill.title}</span>
              <span className="ms-recommended-match ms-mono">{rec.matched_tags.join(' · ')}</span>
            </button>
          );
        })}
      </div>
    </div>
  );
}
