import { useRef, type ComponentRef, type KeyboardEvent } from 'react';
import { Input, Tooltip } from 'antd';
import { ArrowUpOutlined } from '@ant-design/icons';
import { appendPromptTemplate, type PromptTemplate } from '../promptTemplates';
import { PromptTemplatePicker } from './PromptTemplatePicker';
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
        {draft.length > 0 && (
          <span className="ms-char-count ms-mono" aria-label={`已输入 ${draft.length} 字`}>{draft.length} 字</span>
        )}
        {sending ? (
          <Tooltip title="停止生成，已生成的内容会保留" placement="top">
            <button
              type="button"
              className="ms-composer-stop"
              aria-label="停止生成"
              disabled={stopping}
              onClick={onStop}
            >
              <span className="ms-composer-stop-sq" aria-hidden="true" />
              <span>{stopping ? '停止中…' : '停止'}</span>
            </button>
          </Tooltip>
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
      <div className="ms-composer-bottom">
        {sendKey === 'enter' ? 'Enter 发送 · Shift + Enter 换行' : 'Ctrl / ⌘ + Enter 发送 · Enter 换行'}
      </div>
    </div>
  );
}
