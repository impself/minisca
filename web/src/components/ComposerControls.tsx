import { Tooltip } from 'antd';
import type { ReactNode } from 'react';
import type { SendKey } from './SettingsPanel';

// Composer 与 AgentComposer 共用的输入框小部件。发送键判定不在此共用：
// 两个输入框对 Ctrl/⌘ + Enter 的处理有意不同。
export function ComposerCharCount({ count }: { count: number }) {
  return (
    <span className="ms-char-count ms-mono" aria-label={`已输入 ${count} 字`}>{count} 字</span>
  );
}

export function ComposerStopButton({
  label,
  busyLabel,
  tooltip,
  ariaLabel,
  disabled,
  onClick,
}: {
  label: string;
  busyLabel: string;
  tooltip: ReactNode;
  ariaLabel: string;
  disabled: boolean;
  onClick: () => void;
}) {
  return (
    <Tooltip title={tooltip} placement="top">
      <button
        type="button"
        className="ms-composer-stop"
        aria-label={ariaLabel}
        disabled={disabled}
        onClick={onClick}
      >
        <span className="ms-composer-stop-sq" aria-hidden="true" />
        <span>{disabled ? busyLabel : label}</span>
      </button>
    </Tooltip>
  );
}

export function ComposerShortcutHint({ sendKey, hint }: { sendKey: SendKey; hint?: string }) {
  return (
    <div className="ms-composer-bottom">
      {sendKey === 'enter' ? 'Enter 发送 · Shift + Enter 换行' : 'Ctrl / ⌘ + Enter 发送 · Enter 换行'}
      {hint ? ` · ${hint}` : ''}
    </div>
  );
}
