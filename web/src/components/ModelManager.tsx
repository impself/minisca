import { useEffect, useState } from 'react';
import {
  Alert, App as AntApp, Button, Checkbox, Form, Input, InputNumber, Modal, Popconfirm, Space, Switch, Table, Tabs, Tag, Tooltip,
} from 'antd';
import type { FormInstance, TableProps } from 'antd';
import {
  ApiOutlined, CheckCircleOutlined, DeleteOutlined, EditOutlined, PlusOutlined, ReloadOutlined,
} from '@ant-design/icons';
import {
  ApiError,
  activateModelProfile,
  createModelProfile,
  deleteModelProfile,
  listModelProfiles,
  testModelConnection,
  updateModelProfile,
  type ModelProfile,
  type ModelProfileInput,
  type TestModelConnectionResult,
} from '../api';
import { formatTime } from '../format';
import { useMutation } from '../hooks/useMutation';
import type { StatusView } from '../status';
import { StatusChip } from './StatusChip';
import { UsagePanel } from './UsagePanel';

interface FormValues {
  name: string;
  provider: string;
  base_url?: string;
  model: string;
  api_key?: string;
  clear_api_key?: boolean;
  timeout_seconds: number;
  enabled: boolean;
  is_active: boolean;
}

const activeView: StatusView = { label: '当前生效', tone: 'ok' };
const enabledView: StatusView = { label: '已启用', tone: 'info' };
const disabledView: StatusView = { label: '已停用', tone: 'muted' };

// profileColumns 输出模型配置表的列定义；操作回调由组件传入，
// 行内的 loading 判断依赖 activatingId / testingRowId 的当前值。
function profileColumns(handlers: {
  activatingId: string | null;
  testingRowId: string | null;
  onActivate: (profile: ModelProfile) => void;
  onTest: (profile: ModelProfile) => void;
  onEdit: (profile: ModelProfile) => void;
  onRemove: (profile: ModelProfile) => void;
}): TableProps<ModelProfile>['columns'] {
  return [
    {
      title: '名称',
      dataIndex: 'name',
      key: 'name',
      width: 180,
      render: (value: string, record) => (
        <Space size={6}>
          <span>{value}</span>
          {record.is_active && <Tag color="green">生效中</Tag>}
        </Space>
      ),
    },
    { title: '供应商', dataIndex: 'provider', key: 'provider', width: 110 },
    { title: '模型', dataIndex: 'model', key: 'model', ellipsis: true },
    {
      title: 'Base URL',
      dataIndex: 'base_url',
      key: 'base_url',
      ellipsis: true,
      render: (value: string) => value || '服务端默认',
    },
    {
      title: 'API Key',
      key: 'api_key',
      width: 150,
      render: (_, record) => (
        <span className="ms-mono">
          {record.has_api_key ? (record.api_key_masked || '已配置') : '服务端环境'}
        </span>
      ),
    },
    {
      title: '状态',
      key: 'status',
      width: 100,
      render: (_, record) => (
        <StatusChip view={record.is_active ? activeView : (record.enabled ? enabledView : disabledView)} />
      ),
    },
    {
      title: '创建时间',
      dataIndex: 'created_at',
      key: 'created_at',
      width: 165,
      render: (value: string) => formatTime(value),
    },
    {
      title: '操作',
      key: 'actions',
      width: 230,
      render: (_, record) => (
        <Space size={4}>
          {record.is_active ? (
            <Button type="link" size="small" disabled icon={<CheckCircleOutlined />}>
              已生效
            </Button>
          ) : (
            <Button
              type="link"
              size="small"
              loading={handlers.activatingId === record.id}
              onClick={() => void handlers.onActivate(record)}
            >
              设为生效
            </Button>
          )}
          <Tooltip title="测试模型连接">
            <Button
              type="text"
              size="small"
              icon={<ApiOutlined />}
              loading={handlers.testingRowId === record.id}
              aria-label={`测试连接 ${record.name}`}
              onClick={() => void handlers.onTest(record)}
            >
              测试
            </Button>
          </Tooltip>
          <Button
            type="text"
            size="small"
            icon={<EditOutlined />}
            aria-label={`编辑 ${record.name}`}
            onClick={() => handlers.onEdit(record)}
          />
          <Popconfirm
            title={`删除模型配置「${record.name}」？`}
            okText="删除"
            cancelText="取消"
            onConfirm={() => void handlers.onRemove(record)}
          >
            <Button type="text" size="small" danger icon={<DeleteOutlined />} aria-label={`删除 ${record.name}`} />
          </Popconfirm>
        </Space>
      ),
    },
  ];
}

// 模型与用量管理：支持维护多套模型 API 配置、切换生效配置与连通性测试；密钥仅服务端保存并脱敏展示。
export function ModelManager({ onOpenScan }: { onOpenScan?: (scanId: string, runId?: string) => void } = {}) {
  const { message } = AntApp.useApp();
  const [profiles, setProfiles] = useState<ModelProfile[] | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [modalOpen, setModalOpen] = useState(false);
  const [editing, setEditing] = useState<ModelProfile | null>(null);
  const [testingModal, setTestingModal] = useState(false);
  const [modalTestResult, setModalTestResult] = useState<TestModelConnectionResult | null>(null);
  const [testingRowId, setTestingRowId] = useState<string | null>(null);
  const [form] = Form.useForm<FormValues>();
  const saveMutation = useMutation();
  const saving = saveMutation.pendingKey !== null;
  const activateMutation = useMutation();

  const reload = () => {
    listModelProfiles()
      .then((result) => {
        setProfiles(result);
        setError(null);
      })
      .catch((err: Error) => setError(err instanceof ApiError ? err.message : '模型配置加载失败'));
  };

  useEffect(reload, []);

  const activeProfile = profiles?.find((p) => p.is_active) ?? null;

  const openCreate = () => {
    setEditing(null);
    setModalTestResult(null);
    form.resetFields();
    form.setFieldsValue({
      name: '',
      provider: 'openai',
      base_url: '',
      model: '',
      api_key: '',
      clear_api_key: false,
      timeout_seconds: 0,
      enabled: true,
      is_active: (profiles?.length ?? 0) === 0,
    });
    setModalOpen(true);
  };

  const openEdit = (profile: ModelProfile) => {
    setEditing(profile);
    setModalTestResult(null);
    form.resetFields();
    form.setFieldsValue({
      name: profile.name,
      provider: profile.provider,
      base_url: profile.base_url,
      model: profile.model,
      api_key: '',
      clear_api_key: false,
      timeout_seconds: profile.timeout_seconds,
      enabled: profile.enabled,
      is_active: profile.is_active,
    });
    setModalOpen(true);
  };

  const save = async () => {
    const values = await form.validateFields();
    const apiKey = values.api_key?.trim() ?? '';
    const body: ModelProfileInput = {
      name: values.name.trim(),
      provider: values.provider.trim(),
      base_url: values.base_url?.trim() ?? '',
      model: values.model.trim(),
      timeout_seconds: values.timeout_seconds,
      enabled: values.enabled,
      is_active: values.enabled && values.is_active,
    };
    if (values.clear_api_key) {
      body.clear_api_key = true;
    } else if (apiKey) {
      body.api_key = apiKey;
    }
    await saveMutation.run({
      action: () => (editing ? updateModelProfile(editing.id, body) : createModelProfile(body)),
      success: editing ? '模型配置已更新' : '模型配置已创建',
      failure: '保存失败，请重试',
      onSuccess: () => {
        setModalOpen(false);
        void reload();
      },
    });
  };

  const testInModal = async () => {
    const values = form.getFieldsValue();
    setTestingModal(true);
    setModalTestResult(null);
    try {
      const res = await testModelConnection({
        profile_id: editing?.id,
        provider: values.provider?.trim(),
        base_url: values.base_url?.trim(),
        model: values.model?.trim(),
        api_key: values.clear_api_key ? undefined : values.api_key?.trim(),
        timeout_seconds: values.timeout_seconds,
      });
      setModalTestResult(res);
    } catch (err) {
      setModalTestResult({
        ok: false,
        latency_ms: 0,
        error: err instanceof ApiError ? err.message : '测试请求失败',
      });
    } finally {
      setTestingModal(false);
    }
  };

  const testRow = async (profile: ModelProfile) => {
    setTestingRowId(profile.id);
    try {
      const res = await testModelConnection({ profile_id: profile.id });
      if (res.ok) {
        message.success(`连接成功：${res.model || profile.model}（${res.latency_ms} ms）`);
      } else {
        message.error(`连接失败：${res.error || '未知错误'}`);
      }
    } catch (err) {
      message.error(err instanceof ApiError ? err.message : '测试连接失败');
    } finally {
      setTestingRowId(null);
    }
  };

  const activate = (profile: ModelProfile) => activateMutation.run({
    key: profile.id,
    action: () => activateModelProfile(profile.id),
    success: `已切换生效模型配置：${profile.name}`,
    failure: '切换生效失败',
    onSuccess: () => {
      void reload();
    },
  });

  const remove = async (profile: ModelProfile) => {
    try {
      await deleteModelProfile(profile.id);
      message.success('模型配置已删除');
      reload();
    } catch (err) {
      message.error(err instanceof ApiError ? err.message : '删除失败，请重试');
    }
  };

  const columns = profileColumns({
    activatingId: activateMutation.pendingKey,
    testingRowId,
    onActivate: activate,
    onTest: testRow,
    onEdit: openEdit,
    onRemove: remove,
  });

  return (
    <div className="ms-workpage">
      <header className="ms-workpage-head">
        <div>
          <h2>模型与用量</h2>
          <p>管理多套模型 API 配置并切换生效项，集中查看调用次数、Token 消耗与异常记录。</p>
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
                  type={activeProfile ? 'success' : 'info'}
                  showIcon
                  message={activeProfile
                    ? `当前生效配置：${activeProfile.name}（${activeProfile.provider} / ${activeProfile.model}）`
                    : '当前使用服务端默认环境配置'}
                  description={activeProfile
                    ? '新建审查任务与续审将优先使用该配置；API Key 仅保存在服务端并脱敏展示，不会明文回传。'
                    : '可新建多套 API 配置并点击「设为生效」随时切换；若某配置未填写 API Key，将沿用服务端环境变量。'}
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
        onCancel={() => setModalOpen(false)}
        destroyOnHidden
        footer={[
          <Button
            key="test"
            icon={<ApiOutlined />}
            loading={testingModal}
            onClick={() => void testInModal()}
            style={{ float: 'left' }}
          >
            测试模型连接
          </Button>,
          <Button key="cancel" onClick={() => setModalOpen(false)}>
            取消
          </Button>,
          <Button key="submit" type="primary" loading={saving} onClick={() => form.submit()}>
            {editing ? '保存修改' : '创建'}
          </Button>,
        ]}
      >
        <ProfileForm
          form={form}
          editing={editing}
          testResult={modalTestResult}
          onFinish={() => void save()}
        />
      </Modal>
    </div>
  );
}

// ProfileForm 是模型配置弹窗里的表单本体；editing 决定密钥相关提示，
// testResult 展示弹窗内连通性测试结果。
function ProfileForm({ form, editing, testResult, onFinish }: {
  form: FormInstance<FormValues>;
  editing: ModelProfile | null;
  testResult: TestModelConnectionResult | null;
  onFinish: () => void;
}) {
  return (
    <Form form={form} layout="vertical" onFinish={onFinish}>
      <Form.Item
        name="name"
        label="名称"
        rules={[{ required: true, message: '请输入配置名称' }, { max: 60, message: '名称不超过 60 字' }]}
      >
        <Input placeholder="如：DeepSeek 审查主力" maxLength={60} />
      </Form.Item>
      <Form.Item
        name="provider"
        label="供应商"
        rules={[{ required: true, message: '请输入供应商标识' }, { max: 40, message: '不超过 40 字' }]}
      >
        <Input placeholder="如：openai / deepseek / qwen" maxLength={40} />
      </Form.Item>
      <Form.Item name="base_url" label="API Base URL（可选）">
        <Input placeholder="如：https://api.openai.com/v1（留空使用服务端默认值）" maxLength={500} />
      </Form.Item>
      <Form.Item
        name="model"
        label="模型标识"
        rules={[{ required: true, message: '请输入模型标识' }, { max: 100, message: '不超过 100 字' }]}
      >
        <Input placeholder="如：deepseek-reasoner / gpt-4o-mini" maxLength={100} />
      </Form.Item>
      <Form.Item
        name="api_key"
        label="API Key（可选）"
        extra={editing?.has_api_key
          ? `当前已保存密钥（${editing.api_key_masked || '已配置'}），留空则保持不变。`
          : '仅保存在服务端数据库且不回传明文；留空则沿用服务端环境变量。'}
      >
        <Input.Password
          placeholder={editing?.has_api_key ? '留空保持已保存的 API Key 不变' : 'sk-...（留空沿用服务端环境变量）'}
          maxLength={512}
          autoComplete="new-password"
        />
      </Form.Item>
      {editing?.has_api_key && (
        <Form.Item name="clear_api_key" valuePropName="checked" style={{ marginTop: -8 }}>
          <Checkbox>清除已保存的 API Key（改用服务端环境变量）</Checkbox>
        </Form.Item>
      )}
      <div className="ms-skill-form-row">
        <Form.Item
          name="timeout_seconds"
          label="超时（秒，0 为不限）"
          rules={[{ required: true, message: '请输入超时时间（0 表示不限）' }]}
          className="ms-skill-form-icon"
        >
          <InputNumber min={0} max={600} style={{ width: '100%' }} />
        </Form.Item>
        <Form.Item name="enabled" label="启用" valuePropName="checked">
          <Switch checkedChildren="启用" unCheckedChildren="停用" />
        </Form.Item>
        <Form.Item name="is_active" label="立即生效" valuePropName="checked">
          <Switch checkedChildren="生效" unCheckedChildren="备用" />
        </Form.Item>
      </div>
      {testResult && (
        <Alert
          type={testResult.ok ? 'success' : 'error'}
          showIcon
          message={testResult.ok
            ? `连接成功（${testResult.latency_ms} ms · ${testResult.model || '模型已响应'}）`
            : `连接失败${testResult.latency_ms > 0 ? `（${testResult.latency_ms} ms）` : ''}`}
          description={testResult.ok
            ? (testResult.reply_preview ? `模型回复：${testResult.reply_preview}` : '接口鉴权与对话响应均正常。')
            : testResult.error}
        />
      )}
    </Form>
  );
}
