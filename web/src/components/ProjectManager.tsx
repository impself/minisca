import { useEffect, useState } from 'react';
import { Alert, App as AntApp, Button, Form, Input, Modal, Popconfirm, Space, Table } from 'antd';
import type { TableProps } from 'antd';
import { DeleteOutlined, EditOutlined, PlusOutlined, ReloadOutlined } from '@ant-design/icons';
import {
  ApiError,
  createProject,
  deleteProject,
  listProjects,
  updateProject,
  type Project,
} from '../api';
import { formatTime } from '../format';

interface FormValues {
  name: string;
  description?: string;
}

// 项目管理视图：服务端项目的增删改。列表搜索直接走 /api/projects?q，
// 不缓存跨视图的旧数据，其他页面通过同一接口读取最新项目。
export function ProjectManager() {
  const { message } = AntApp.useApp();
  const [projects, setProjects] = useState<Project[] | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [query, setQuery] = useState('');
  const [modalOpen, setModalOpen] = useState(false);
  const [editing, setEditing] = useState<Project | null>(null);
  const [saving, setSaving] = useState(false);
  const [form] = Form.useForm<FormValues>();

  const reload = (search = query) => {
    listProjects(search)
      .then((result) => {
        const q = search.trim().toLowerCase();
        const visible = q
          ? result.projects.filter((project) => project.name.toLowerCase().includes(q)
            || project.description.toLowerCase().includes(q))
          : result.projects;
        setProjects(visible);
        setError(null);
      })
      .catch((err: Error) => setError(err instanceof ApiError ? err.message : '项目列表加载失败'));
  };

  useEffect(() => {
    reload('');
    // 首屏只加载一次；搜索与提交后的刷新由对应操作触发。
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const openCreate = () => {
    setEditing(null);
    form.resetFields();
    form.setFieldsValue({ name: '', description: '' });
    setModalOpen(true);
  };

  const openEdit = (project: Project) => {
    setEditing(project);
    form.setFieldsValue({ name: project.name, description: project.description });
    setModalOpen(true);
  };

  const save = async () => {
    const values = await form.validateFields();
    const body = {
      name: values.name.trim(),
      description: values.description?.trim() ?? '',
    };
    setSaving(true);
    try {
      if (editing) {
        await updateProject(editing.id, body);
        message.success('项目已更新');
      } else {
        await createProject(body);
        message.success('项目已创建');
      }
      setModalOpen(false);
      reload();
    } catch (err) {
      message.error(err instanceof ApiError ? err.message : '保存失败，请重试');
    } finally {
      setSaving(false);
    }
  };

  const remove = async (project: Project) => {
    try {
      await deleteProject(project.id);
      message.success('项目已删除');
      reload();
    } catch (err) {
      message.error(err instanceof ApiError ? err.message : '删除失败，请重试');
    }
  };

  const columns: TableProps<Project>['columns'] = [
    { title: '名称', dataIndex: 'name', key: 'name', width: 220 },
    {
      title: '说明', dataIndex: 'description', key: 'description', ellipsis: true,
      render: (value: string) => value || '—',
    },
    {
      title: '创建时间', dataIndex: 'created_at', key: 'created_at', width: 190,
      render: (value: string) => formatTime(value),
    },
    {
      title: '更新时间', dataIndex: 'updated_at', key: 'updated_at', width: 190,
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
            title={`删除项目「${record.name}」？`}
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
        <h2>项目</h2>
        <p>创建并管理用于归类代码审查的项目。</p>
      </header>
      <div className="ms-tasks-toolbar">
        <Input.Search
          allowClear
          placeholder="按名称或说明搜索"
          aria-label="按名称或说明搜索项目"
          className="ms-tasks-search"
          value={query}
          onChange={(event) => setQuery(event.target.value)}
          onSearch={(value) => reload(value)}
        />
        <Button icon={<ReloadOutlined />} onClick={() => reload()} aria-label="刷新项目列表">
          刷新
        </Button>
        <Button type="primary" icon={<PlusOutlined />} onClick={openCreate}>
          新建项目
        </Button>
      </div>
      {error && <Alert type="error" showIcon message="项目列表加载失败" description={error} />}
      <Table<Project>
        rowKey="id"
        columns={columns}
        dataSource={projects ?? []}
        loading={projects === null}
        pagination={false}
        size="small"
      />
      <Modal
        open={modalOpen}
        title={editing ? `编辑项目：${editing.name}` : '新建项目'}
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
            rules={[{ required: true, message: '请输入项目名称' }, { max: 60, message: '名称不超过 60 字' }]}
          >
            <Input placeholder="如：支付服务源码审查" maxLength={60} />
          </Form.Item>
          <Form.Item
            name="description" label="说明"
            rules={[{ max: 200, message: '说明不超过 200 字' }]}
          >
            <Input.TextArea placeholder="项目用途或范围（可选）" rows={3} maxLength={200} showCount />
          </Form.Item>
        </Form>
      </Modal>
    </div>
  );
}
