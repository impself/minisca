import { useEffect, useState } from 'react';
import {
  Alert, App as AntApp, Button, Form, Input, InputNumber, Modal, Popconfirm, Space, Switch, Table, Tabs,
} from 'antd';
import type { TableProps } from 'antd';
import { DeleteOutlined, EditOutlined, PlusOutlined, ReloadOutlined } from '@ant-design/icons';
import {
  ApiError,
  createModelProfile,
  deleteModelProfile,
  listModelProfiles,
  updateModelProfile,
  type ModelProfile,
  type ModelProfileInput,
} from '../api';
import { formatTime } from '../format';
import type { StatusView } from '../status';
import { StatusChip } from './StatusChip';
import { UsagePanel } from './UsagePanel';

interface FormValues {
  name: string;
  provider: string;
  base_url?: string;
  model: string;
  timeout_seconds: number;
  enabled: boolean;
}

const enabledView: StatusView = { label: '已启用', tone: 'ok' };
const disabledView: StatusView = { label: '已停用', tone: 'muted' };

// 模型与用量管理：只维护公开接入参数，页面不展示也不接收 API 密钥；同时集中展示账本用量。
export function ModelManager({ onOpenScan }: { onOpenScan?: (scanId: string, runId?: string) => void } = {}) {
  const { message } = AntApp.useApp();
  const [profiles, setProfiles] = useState<ModelProfile[] | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [modalOpen, setModalOpen] = useState(false);
  const [editing, setEditing] = useState<ModelProfile | null>(null);
  const [saving, setSaving] = useState(false);
  const [form] = Form.useForm<FormValues>();

  const reload = () => {
    listModelProfiles()
      .then((result) => {
        setProfiles(result);
        setError(null);
      })
      .catch((err: Error) => setError(err instanceof ApiError ? err.message : '模型配置加载失败'));
  };

  useEffect(reload, []);

  const openCreate = () => {
    setEditing(null);
    form.resetFields();
    form.setFieldsValue({ name: '', provider: '', base_url: '', model: '', timeout_seconds: 60, enabled: true });
    setModalOpen(true);
  };

  const openEdit = (profile: ModelProfile) => {
    setEditing(profile);
    form.setFieldsValue({
      name: profile.name,
      provider: profile.provider,
      base_url: profile.base_url,
      model: profile.model,
      timeout_seconds: profile.timeout_seconds,
      enabled: profile.enabled,
    });
    setModalOpen(true);
  };

  const save = async () => {
    const values = await form.validateFields();
    const body: ModelProfileInput = {
      name: values.name.trim(),
      provider: values.provider.trim(),
      base_url: values.base_url?.trim() ?? '',
      model: values.model.trim(),
      timeout_seconds: values.timeout_seconds,
      enabled: values.enabled,
    };
    setSaving(true);
    try {
      if (editing) {
        await updateModelProfile(editing.id, body);
        message.success('模型配置已更新');
      } else {
        await createModelProfile(body);
        message.success('模型配置已创建');
      }
      setModalOpen(false);
      reload();
    } catch (err) {
      message.error(err instanceof ApiError ? err.message : '保存失败，请重试');
    } finally {
      setSaving(false);
    }
  };

  const remove = async (profile: ModelProfile) => {
    try {
      await deleteModelProfile(profile.id);
      message.success('模型配置已删除');
      reload();
    } catch (err) {
      message.error(err instanceof ApiError ? err.message : '删除失败，请重试');
    }
  };

  const columns: TableProps<ModelProfile>['columns'] = [
    { title: '名称', dataIndex: 'name', key: 'name', width: 160 },
    { title: '供应商', dataIndex: 'provider', key: 'provider', width: 120 },
    { title: '模型', dataIndex: 'model', key: 'model', ellipsis: true },
    {
      title: 'Base URL', dataIndex: 'base_url', key: 'base_url', ellipsis: true,
      render: (value: string) => value || '服务端默认',
    },
    {
      title: '超时', dataIndex: 'timeout_seconds', key: 'timeout_seconds', width: 90,
      render: (value: number) => `${value} 秒`,
    },
    {
      title: '状态', dataIndex: 'enabled', key: 'enabled', width: 100,
      render: (value: boolean) => <StatusChip view={value ? enabledView : disabledView} />,
    },
    {
      title: '创建时间', dataIndex: 'created_at', key: 'created_at', width: 190,
      render: (value: string) => formatTime(value),
    },
    {
      title: '操作', key: 'actions', width: 110,
      render: (_, record) => (
        <Space size={0}>
          <Button
            type="text" size="small" icon={<EditOutlined />}
            aria-label={`编辑 ${record.name}`} onClick={() => openEdit(record)}
          />
          <Popconfirm
            title={`删除模型配置「${record.name}」？`}
            okText="删除" cancelText="取消"
            onConfirm={() => void remove(record)}
          >
            <Button type="text" size="small" danger icon={<DeleteOutlined />} aria-label={`删除 ${record.name}`} />
          </Popconfirm>
        </Space>
      ),
    },
  ];

  return (
    <div className="ms-workpage">
      <header className="ms-workpage-head">
        <div>
          <h2>模型与用量</h2>
          <p>管理模型接入配置，集中查看调用次数、Token 消耗与异常记录。</p>
        </div>
      </header>
      <Tabs
        defaultActiveKey="profiles"
        items={[
          {
            key: 'profiles',
            label: '模型接入',
            children: (
              <div className="ms-usage-panel">
                <Alert
                  type="info"
                  showIcon
                  message="密钥来自服务端环境"
                  description="供应商 API 密钥由服务端环境变量提供，页面不展示、不填写，也不回传密钥。"
                />
                <div className="ms-tasks-toolbar">
                  <Button icon={<ReloadOutlined />} onClick={reload} aria-label="刷新模型配置列表">
                    刷新
                  </Button>
                  <Button type="primary" icon={<PlusOutlined />} onClick={openCreate}>
                    新建模型配置
                  </Button>
                </div>
                {error && <Alert type="error" showIcon message="模型配置加载失败" description={error} />}
                <Table<ModelProfile>
                  rowKey="id"
                  columns={columns}
                  dataSource={profiles ?? []}
                  loading={profiles === null}
                  pagination={false}
                  size="small"
                />
              </div>
            ),
          },
          {
            key: 'usage',
            label: '用量与费用',
            children: <UsagePanel onOpenScan={onOpenScan} />,
          },
        ]}
      />
      <Modal
        open={modalOpen}
        title={editing ? `编辑模型配置：${editing.name}` : '新建模型配置'}
        okText={editing ? '保存修改' : '创建'}
        cancelText="取消"
        confirmLoading={saving}
        onOk={() => form.submit()}
        onCancel={() => setModalOpen(false)}
        destroyOnHidden
      >
        <Form form={form} layout="vertical" onFinish={() => void save()}>
          <Form.Item
            name="name" label="名称"
            rules={[{ required: true, message: '请输入配置名称' }, { max: 60, message: '名称不超过 60 字' }]}
          >
            <Input placeholder="如：默认审查模型" maxLength={60} />
          </Form.Item>
          <Form.Item
            name="provider" label="供应商"
            rules={[{ required: true, message: '请输入供应商标识' }, { max: 40, message: '不超过 40 字' }]}
          >
            <Input placeholder="如：openai" maxLength={40} />
          </Form.Item>
          <Form.Item name="base_url" label="Base URL（可选）">
            <Input placeholder="留空表示使用服务端默认值" maxLength={500} />
          </Form.Item>
          <Form.Item
            name="model" label="模型标识"
            rules={[{ required: true, message: '请输入模型标识' }, { max: 100, message: '不超过 100 字' }]}
          >
            <Input placeholder="如：gpt-4o-mini" maxLength={100} />
          </Form.Item>
          <div className="ms-skill-form-row">
            <Form.Item
              name="timeout_seconds" label="超时（秒）"
              rules={[{ required: true, message: '请输入超时时间' }]}
              className="ms-skill-form-icon"
            >
              <InputNumber min={1} max={600} style={{ width: '100%' }} />
            </Form.Item>
            <Form.Item name="enabled" label="启用" valuePropName="checked">
              <Switch checkedChildren="启用" unCheckedChildren="停用" />
            </Form.Item>
          </div>
        </Form>
      </Modal>
    </div>
  );
}
