import { useEffect, useState } from 'react';
import { BulbOutlined, CaretRightOutlined } from '@ant-design/icons';
import { MsLoader } from './MsLoader';

interface ReasoningBlockProps {
  reasoning: string;
  streaming?: boolean;
  defaultExpanded?: boolean;
  label?: string;
  /** 非空表示模型流已结束但后续工作仍在进行（如执行工具）：标题栏保持加载动画并显示该字样。 */
  busyLabel?: string;
  /** 没有思考文本时正文区显示的说明。 */
  emptyText?: string;
}

// ReasoningBlock 展示模型思考过程（LoopForge 风格可折叠 Thinking Accordion）：
// 流式思考期间自动展开显示实时推理；结束后若用户未手动干预则平滑折叠，点击随时展收。
export function ReasoningBlock({
  reasoning,
  streaming = false,
  defaultExpanded = false,
  label,
  busyLabel,
  emptyText,
}: ReasoningBlockProps) {
  const [expanded, setExpanded] = useState(streaming || defaultExpanded);
  const [userToggled, setUserToggled] = useState(false);

  useEffect(() => {
    if (userToggled) return;
    if (streaming) setExpanded(true);
    else setExpanded(defaultExpanded);
  }, [streaming, defaultExpanded, userToggled]);

  const text = reasoning.trim();
  const busy = Boolean(busyLabel);
  if (!text && !streaming && !busy) return null;

  const charCount = text.length;
  const title = label
    ?? (streaming
      ? (charCount > 0 ? `正在思考… · ${charCount} 字` : '正在思考…')
      : `已深度思考 · ${charCount} 字`);

  return (
    <div className={`ms-reasoning${expanded ? ' ms-reasoning--open' : ''}${streaming || busy ? ' ms-reasoning--live' : ''}`}>
      <button
        type="button"
        className="ms-reasoning-head"
        aria-expanded={expanded}
        onClick={() => {
          setUserToggled(true);
          setExpanded((v) => !v);
        }}
      >
        <CaretRightOutlined className={`ms-reasoning-caret${expanded ? ' ms-reasoning-caret--open' : ''}`} />
        {streaming || busy
          ? <MsLoader kind="ring" small label={busyLabel ?? '正在思考'} />
          : <BulbOutlined className="ms-reasoning-icon" />}
        <span className="ms-reasoning-title">{title}</span>
      </button>
      {expanded && (
        <div className="ms-reasoning-body">
          <div className="ms-reasoning-text">
            {text || emptyText || '等待模型输出思考过程…'}
            {streaming && <span className="ms-stream-cursor" aria-hidden="true" />}
          </div>
        </div>
      )}
    </div>
  );
}
