import { useState } from 'react';
import { App as AntApp, Button, Empty, Form, Input, Modal, Popconfirm, Space, Tag, Typography } from 'antd';
import { PlusOutlined } from '@ant-design/icons';
import type { PromptTemplate } from '../promptTemplates';

type TemplateForm = Pick<PromptTemplate, 'title' | 'text'>;

export function PromptTemplateManager({ templates, onChange }: {
  templates: PromptTemplate[];
  onChange: (templates: PromptTemplate[]) => void;
}) {
  const { message } = AntApp.useApp();
  const [query, setQuery] = useState('');
  const [editing, setEditing] = useState<PromptTemplate | null>(null);
  const [editorOpen, setEditorOpen] = useState(false);
  const [form] = Form.useForm<TemplateForm>();
  const keyword = query.trim().toLowerCase();
  const visible = templates.filter((template) =>
    template.title.toLowerCase().includes(keyword) || template.text.toLowerCase().includes(keyword));

  function openEditor(template: PromptTemplate | null) {
    setEditing(template);
    form.resetFields();
    form.setFieldsValue({ title: template?.title ?? '', text: template?.text ?? '' });
    setEditorOpen(true);
  }

  function save(values: TemplateForm) {
    const template: PromptTemplate = {
      id: editing?.id ?? crypto.randomUUID(),
      title: values.title.trim(),
      text: values.text,
      builtIn: editing?.builtIn ?? false,
    };
    onChange(editing ? templates.map((item) => item.id === editing.id ? template : item) : [...templates, template]);
    setQuery('');
    setEditorOpen(false);
    message.success('模板已保存');
  }

  return (
    <div className="ms-workpage ms-prompt-template-page" role="region" aria-labelledby="ms-prompt-template-title" tabIndex={0}>
      <header className="ms-workpage-head">
        <h2 id="ms-prompt-template-title">提示词模板</h2>
        <p>保存常用的审查需求和提问，在会话输入区可以一键插入。模板只存在当前浏览器。</p>
      </header>
      <div className="ms-prompt-template-toolbar">
        <Input
          allowClear
          aria-label="搜索提示词模板"
          className="ms-tasks-search"
          placeholder="按名称或正文搜索"
          value={query}
          onChange={(event) => setQuery(event.target.value)}
        />
        <Button type="primary" icon={<PlusOutlined />} onClick={() => openEditor(null)}>新建模板</Button>
      </div>
      {visible.length > 0 ? (
        <ul className="ms-prompt-template-list">
          {visible.map((template) => (
            <li className="ms-prompt-template-row" key={template.id}>
              <div className="ms-prompt-template-summary">
                <div className="ms-prompt-template-name">
                  <strong>{template.title}</strong>
                  {template.builtIn && <Tag>内置</Tag>}
                </div>
                <Typography.Paragraph className="ms-prompt-template-preview" ellipsis={{ rows: 2 }}>{template.text}</Typography.Paragraph>
              </div>
              <Space wrap>
                <Button size="small" aria-label={`编辑 ${template.title}`} onClick={() => openEditor(template)}>编辑</Button>
                <Popconfirm
                  title={`删除模板「${template.title}」？`}
                  okText="删除"
                  cancelText="取消"
                  onConfirm={() => {
                    onChange(templates.filter((item) => item.id !== template.id));
                    message.success('模板已删除');
                  }}
                >
                  <Button size="small" danger type="text" aria-label={`删除 ${template.title}`}>删除</Button>
                </Popconfirm>
              </Space>
            </li>
          ))}
        </ul>
      ) : <Empty description={keyword ? '没有匹配的模板' : '还没有模板'} />}
      <Modal
        open={editorOpen}
        title={editing ? '编辑提示词模板' : '新建提示词模板'}
        okText="保存"
        cancelText="取消"
        onOk={() => form.submit()}
        onCancel={() => setEditorOpen(false)}
        forceRender
      >
        <Form
          form={form}
          layout="vertical"
          onFinish={save}
        >
          <Form.Item name="title" label="模板名称" rules={[{ required: true, whitespace: true, message: '请输入模板名称' }]}>
            <Input />
          </Form.Item>
          <Form.Item name="text" label="提示词正文" rules={[{ required: true, whitespace: true, message: '请输入提示词正文' }]}>
            <Input.TextArea rows={7} />
          </Form.Item>
        </Form>
      </Modal>
    </div>
  );
}
