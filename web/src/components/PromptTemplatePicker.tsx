import { useState } from 'react';
import { Popover } from 'antd';
import { BulbOutlined } from '@ant-design/icons';
import type { PromptTemplate } from '../promptTemplates';

export function PromptTemplatePicker({ templates, disabled, onInsert }: {
  templates: PromptTemplate[];
  disabled: boolean;
  onInsert: (text: string) => void;
}) {
  const [open, setOpen] = useState(false);
  return (
    <Popover
      trigger="click"
      placement="topLeft"
      arrow={false}
      open={open && !disabled}
      onOpenChange={setOpen}
      content={(
        <div className="ms-skill-pop">
          <p className="ms-skill-pop-title">选择模板，填入当前输入框</p>
          {templates.length > 0 ? (
            <div className="ms-skill-pop-group">
              {templates.map((template) => (
                <button
                  key={template.id}
                  type="button"
                  className="ms-prompt-template-option"
                  onClick={() => {
                    setOpen(false);
                    onInsert(template.text);
                  }}
                >
                  {template.title}
                </button>
              ))}
            </div>
          ) : <p className="ms-skill-pop-desc">暂无模板，可在侧栏「提示词模板」中添加。</p>}
        </div>
      )}
    >
      <button type="button" className="ms-tool-pill ms-tool-pill--text" aria-label="插入提示词模板" aria-expanded={open && !disabled} disabled={disabled}>
        <BulbOutlined />
        <span className="ms-tool-pill-label">模板</span>
      </button>
    </Popover>
  );
}
