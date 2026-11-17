import { useState } from 'react';
import { App as AntApp, Button, Form, Input, Modal, Popconfirm, Select, Typography } from 'antd';
import { DeleteOutlined, EditOutlined, PlusOutlined } from '@ant-design/icons';
import {
  presetIcon,
  resetPresets,
  updatePresets,
  usePresets,
  type PresetIconKey,
} from '../presets';

// PresetManager 管理浏览器本地保存的审查预设：预置四项，
// 支持新建、编辑、删除与恢复默认；不与服务端状态耦合。

interface FormValues {
  iconKey: PresetIconKey;
  title: string;
  description?: string;
  prompt: string;
}

const iconOptions = [
  { value: 'audit', label: '全面' },
  { value: 'auth', label: '鉴权' },
  { value: 'inject', label: '注入' },
  { value: 'secret', label: '敏感' },
  { value: 'custom', label: '自定义' },
];

export function PresetManager({ open, onClose }: { open: boolean; onClose: () => void }) {
  const { message } = AntApp.useApp();
  const presets = usePresets();
  const [form] = Form.useForm<FormValues>();
  const [editing, setEditing] = useState<number | null>(null);
  const isEditing = editing !== null;

  const startEdit = (index: number) => {
    const item = presets[index];
    setEditing(index);
    form.setFieldsValue(item);
  };

  const startCreate = () => {
    setEditing(null);
    form.resetFields();
    form.setFieldsValue({ iconKey: 'custom', title: '', description: '', prompt: '' });
  };

  const apply = async () => {
    const values = await form.validateFields();
    const preset = { ...values, description: values.description ?? '' };
    const next = presets.slice();
    if (isEditing) {
      next[editing] = preset;
    } else {
      next.push(preset);
    }
    updatePresets(next);
    message.success(isEditing ? '预设已更新' : '预设已新增');
    setEditing(null);
    form.resetFields();
  };

  const remove = (index: number) => {
    const next = presets.filter((_, i) => i !== index);
    updatePresets(next);
    if (editing === index) {
      setEditing(null);
      form.resetFields();
    } else if (editing !== null && editing > index) {
      setEditing(editing - 1);
    }
  };

  return (
    <Modal
      title="管理审查预设"
      open={open}
      onCancel={() => {
        setEditing(null);
        onClose();
      }}
      footer={null}
      width={560}
    >
      <ul className="ms-preset-list">
        {presets.map((item, index) => (
          <li key={`${item.title}:${index}`} className="ms-preset-row">
            <span className="ms-preset-row-icon">{presetIcon(item.iconKey)}</span>
            <span className="ms-preset-row-main">
              <span className="ms-preset-row-title">{item.title}</span>
              <span className="ms-preset-row-desc">{item.description || '（无说明）'}</span>
            </span>
            <span className="ms-preset-row-actions">
              <Button
                type="text" size="small" icon={<EditOutlined />} aria-label={`编辑 ${item.title}`}
                onClick={() => startEdit(index)}
              />
              <Popconfirm
                title="删除该预设？"
                okText="删除" cancelText="取消"
                onConfirm={() => remove(index)}
              >
                <Button type="text" size="small" danger icon={<DeleteOutlined />} aria-label={`删除 ${item.title}`} />
              </Popconfirm>
            </span>
          </li>
        ))}
        {presets.length === 0 && (
          <li className="ms-preset-row ms-preset-row--empty">暂无预设，可在下方新增或恢复默认。</li>
        )}
      </ul>
      <div className="ms-preset-form-head">
        <Typography.Text strong>{isEditing ? '编辑预设' : '新增预设'}</Typography.Text>
        <Button size="small" type="text" onClick={startCreate}>
          <PlusOutlined />新增
        </Button>
      </div>
      <Form form={form} layout="vertical" className="ms-preset-form" onFinish={() => void apply()}>
        <div className="ms-preset-form-row">
          <Form.Item name="iconKey" label="图标" initialValue="custom" className="ms-preset-form-icon">
            <Select options={iconOptions} />
          </Form.Item>
          <Form.Item
            name="title" label="名称"
            rules={[{ required: true, message: '请输入预设名称' }, { max: 20, message: '名称不超过 20 字' }]}
          >
            <Input placeholder="如：配置文件专项" maxLength={20} />
          </Form.Item>
        </div>
        <Form.Item name="description" label="说明" rules={[{ max: 40, message: '说明不超过 40 字' }]}>
          <Input placeholder="一句话说明审查重点（可选）" maxLength={40} />
        </Form.Item>
        <Form.Item
          name="prompt" label="需求文本"
          rules={[{ required: true, message: '请输入需求文本' }, { max: 500, message: '需求文本不超过 500 字' }]}
        >
          <Input.TextArea placeholder="选择该预设时填入主输入框的需求文本" rows={3} maxLength={500} showCount />
        </Form.Item>
        <div className="ms-preset-form-actions">
          <Popconfirm title="恢复四项默认预设？当前列表将被替换。" okText="恢复" cancelText="取消" onConfirm={() => {
            resetPresets();
            setEditing(null);
            form.resetFields();
            message.success('已恢复默认预设');
          }}>
            <Button>恢复默认</Button>
          </Popconfirm>
          <Button type="primary" htmlType="submit">{isEditing ? '保存修改' : '新增预设'}</Button>
        </div>
      </Form>
    </Modal>
  );
}
