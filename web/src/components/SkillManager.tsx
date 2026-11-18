import { useEffect, useState } from 'react';
import { Alert, App as AntApp, Button, Empty, Form, Input, Popconfirm, Select, Skeleton } from 'antd';
import { DeleteOutlined, EditOutlined, PlusOutlined } from '@ant-design/icons';
import { ApiError, createSkill, deleteSkill, listSkills, updateSkill, type Skill } from '../api';
import { presetIcon } from '../presets';

const iconOptions = [
  { value: 'audit', label: '全面' },
  { value: 'auth', label: '鉴权' },
  { value: 'inject', label: '注入' },
  { value: 'secret', label: '敏感' },
  { value: 'custom', label: '自定义' },
];

interface FormValues {
  iconKey: string;
  title: string;
  description?: string;
  instructions: string;
}

// SkillManager 技能管理视图：服务端技能库的增删改（新审查可套用的需求
// 模板）。浏览器本地旧预设不自动迁移；默认四项随数据库初始化。
export function SkillManager() {
  const { message } = AntApp.useApp();
  const [skills, setSkills] = useState<Skill[] | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [form] = Form.useForm<FormValues>();
  const [editing, setEditing] = useState<Skill | null>(null);
  const [saving, setSaving] = useState(false);

  const reload = () => {
    listSkills()
      .then(setSkills)
      .catch((err: Error) => setError(err instanceof ApiError ? err.message : '技能库加载失败'));
  };
  useEffect(reload, []);

  const startEdit = (skill: Skill) => {
    setEditing(skill);
    form.setFieldsValue({
      iconKey: skill.icon_key,
      title: skill.title,
      description: skill.description,
      instructions: skill.instructions,
    });
  };

  const startCreate = () => {
    setEditing(null);
    form.resetFields();
    form.setFieldsValue({ iconKey: 'custom', title: '', description: '', instructions: '' });
  };

  const save = async () => {
    const values = await form.validateFields();
    const body = { ...values, icon_key: values.iconKey, description: values.description ?? '' };
    setSaving(true);
    try {
      if (editing) {
        await updateSkill(editing.id, body);
        message.success('技能已更新');
      } else {
        await createSkill(body);
        message.success('技能已新增');
      }
      setEditing(null);
      form.resetFields();
      reload();
    } catch (err) {
      message.error(err instanceof ApiError ? err.message : '保存失败，请重试');
    } finally {
      setSaving(false);
    }
  };

  const remove = async (skill: Skill) => {
    try {
      await deleteSkill(skill.id);
      if (editing?.id === skill.id) {
        setEditing(null);
        form.resetFields();
      }
      reload();
    } catch (err) {
      message.error(err instanceof ApiError ? err.message : '删除失败，请重试');
    }
  };

  return (
    <div className="ms-workpage">
      <header className="ms-workpage-head">
        <h2>技能管理</h2>
        <p>新审查可直接套用的需求模板；随平台保存，换浏览器仍在。</p>
      </header>
      {error && <Alert type="error" showIcon message="技能库加载失败" description={error} />}
      {!skills && !error && <Skeleton active paragraph={{ rows: 6 }} />}
      {skills && skills.length === 0 && <Empty description="技能库为空，可在下方新增" />}
      <ul className="ms-skill-list">
        {skills?.map((skill) => (
          <li key={skill.id} className="ms-skill-row">
            <span className="ms-skill-icon">{presetIcon(skill.icon_key)}</span>
            <span className="ms-skill-main">
              <span className="ms-skill-title">{skill.title}</span>
              <span className="ms-skill-desc">{skill.description || '（无说明）'}</span>
            </span>
            <span className="ms-skill-actions">
              <Button type="text" size="small" icon={<EditOutlined />} aria-label={`编辑 ${skill.title}`} onClick={() => startEdit(skill)} />
              <Popconfirm title={`删除技能「${skill.title}」？`} okText="删除" cancelText="取消" onConfirm={() => void remove(skill)}>
                <Button type="text" size="small" danger icon={<DeleteOutlined />} aria-label={`删除 ${skill.title}`} />
              </Popconfirm>
            </span>
          </li>
        ))}
      </ul>
      <div className="ms-skill-form-head">
        <strong>{editing ? `编辑：${editing.title}` : '新增技能'}</strong>
        {!editing && (
          <Button size="small" type="text" onClick={startCreate}>
            <PlusOutlined />新增
          </Button>
        )}
      </div>
      <Form form={form} layout="vertical" className="ms-skill-form" onFinish={() => void save()}>
        <div className="ms-skill-form-row">
          <Form.Item name="iconKey" label="图标" initialValue="custom" className="ms-skill-form-icon">
            <Select options={iconOptions} />
          </Form.Item>
          <Form.Item
            name="title" label="名称"
            rules={[{ required: true, message: '请输入技能名称' }, { max: 20, message: '名称不超过 20 字' }]}
          >
            <Input placeholder="如：配置文件专项" maxLength={20} />
          </Form.Item>
        </div>
        <Form.Item name="description" label="说明" rules={[{ max: 40, message: '说明不超过 40 字' }]}>
          <Input placeholder="一句话说明审查重点（可选）" maxLength={40} />
        </Form.Item>
        <Form.Item
          name="instructions" label="调查指令"
          rules={[{ required: true, message: '请输入调查指令' }, { max: 2000, message: '调查指令不超过 2000 字' }]}
        >
          <Input.TextArea placeholder="注入 Agent 执行目标的调查方法论（检查清单、排查路径、判定标准）" rows={5} maxLength={2000} showCount />
        </Form.Item>
        <div className="ms-skill-form-actions">
          {editing && (
            <Button onClick={() => {
              setEditing(null);
              form.resetFields();
            }}>
              取消编辑
            </Button>
          )}
          <Button type="primary" htmlType="submit" loading={saving}>
            {editing ? '保存修改' : '新增技能'}
          </Button>
        </div>
      </Form>
    </div>
  );
}
