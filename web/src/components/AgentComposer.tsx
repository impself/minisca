import { useRef, type ComponentRef, type KeyboardEvent } from 'react';
import { Input } from 'antd';
import { ArrowUpOutlined } from '@ant-design/icons';
import { appendPromptTemplate, type PromptTemplate } from '../promptTemplates';
import { PromptTemplatePicker } from './PromptTemplatePicker';
import { ComposerCharCount, ComposerShortcutHint, ComposerStopButton } from './ComposerControls';
import type { SendKey } from './SettingsPanel';

interface AgentComposerProps {
  draft: string;
  onDraft: (value: string) => void;
  promptTemplates: PromptTemplate[];
  onKeyDown: (event: KeyboardEvent<HTMLTextAreaElement>) => void;
  onSend: () => void;
  // 生成期间显示停止按钮；停止后已生成的内容会保留。
  onStop: () => void;
  sending: boolean;
  stopping: boolean;
  sendKey: SendKey;
  placeholder: string;
}

export function AgentComposer({
  draft, onDraft, promptTemplates, onKeyDown, onSend, onStop, sending, stopping, sendKey, placeholder,
}: AgentComposerProps) {
  const textareaRef = useRef<ComponentRef<typeof Input.TextArea>>(null);
  return (
    <div className="ms-composer ms-agent-composer">
      <Input.TextArea
        ref={textareaRef}
        value={draft}
        onChange={(event) => onDraft(event.target.value)}
        onKeyDown={onKeyDown}
        placeholder={placeholder}
        autoSize={{ minRows: 2, maxRows: 8 }}
        variant="borderless"
        aria-label="对话消息"
        className="ms-composer-area"
      />
      <div className="ms-composer-toolbar">
        <PromptTemplatePicker templates={promptTemplates} disabled={sending} onInsert={(text) => {
          onDraft(appendPromptTemplate(draft, text));
          textareaRef.current?.focus();
        }} />
        <span className="ms-composer-spacer" />
        {draft.length > 0 && <ComposerCharCount count={draft.length} />}
        {sending ? (
          <ComposerStopButton
            label="停止"
            busyLabel="停止中…"
            tooltip="停止生成，已生成的内容会保留"
            ariaLabel="停止生成"
            disabled={stopping}
            onClick={onStop}
          />
        ) : (
          <button
            type="button"
            className="ms-composer-send"
            aria-label="发送"
            disabled={!draft.trim()}
            onClick={onSend}
          >
            <ArrowUpOutlined />
          </button>
        )}
      </div>
      <ComposerShortcutHint sendKey={sendKey} />
    </div>
  );
}
