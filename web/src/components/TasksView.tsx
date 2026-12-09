import { useEffect, useMemo, useState } from 'react';
import { Alert, App as AntApp, Button, Empty, Input, Popconfirm, Select, Skeleton, Tooltip } from 'antd';
import { DeleteOutlined, EyeOutlined, ReloadOutlined, SearchOutlined } from '@ant-design/icons';
import { ApiError, deleteScan, listProjects, listScans, setScanProject, type Project, type ScanItem } from '../api';
import { formatTime, relativeTime } from '../format';
import { taskStatusView } from '../status';
import { StatusChip } from './StatusChip';

// 任务总览表视图（Tasks）：按创建时间倒序展示全部审查会话，列为名称、
// 状态、快照规模、最近运行、创建时间与行内操作。数据全部来自现有
// listScans（只读持久数据）；行内操作跳回审查工作台并选中该会话。
export function TasksView({ onOpenScan, onDeletedScan }: {
  onOpenScan: (scanId: string) => void;
  onDeletedScan?: (scanId: string) => void;
}) {
  const { message } = AntApp.useApp();
  const [scans, setScans] = useState<ScanItem[] | null>(null);
  const [projects, setProjects] = useState<Project[]>([]);
  const [projectError, setProjectError] = useState<string | null>(null);
  const [projectFilter, setProjectFilter] = useState<string | undefined>(undefined);
  const [assignments, setAssignments] = useState<Record<string, string>>({});
  const [assigning, setAssigning] = useState<string | null>(null);
  const [deleting, setDeleting] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [loading, setLoading] = useState(false);
  const [query, setQuery] = useState('');

  const reload = () => {
    setLoading(true);
    listScans(0, '')
      .then((result) => {
        setScans(result.scans);
        setError(null);
      })
      .catch((err: Error) => setError(err instanceof ApiError ? err.message : '任务列表加载失败'))
      .finally(() => setLoading(false));
  };

  useEffect(reload, []);

  useEffect(() => {
    listProjects()
      .then((result) => setProjects(result.projects))
      .catch((err: Error) => setProjectError(err instanceof ApiError ? err.message : '项目列表加载失败'));
  }, []);

  const projectOf = (scan: ScanItem) => assignments[scan.id] ?? scan.project_id ?? '';

  const assign = async (scanId: string, value?: string) => {
    const projectId = value ?? '';
    if (assigning === scanId) return;
    setAssigning(scanId);
    try {
      await setScanProject(scanId, projectId);
      // 写入成功后才更新本地显示，不预先假设服务端已接受。
      setAssignments((current) => ({ ...current, [scanId]: projectId }));
      message.success(projectId ? '已分配项目' : '已清除项目');
    } catch (err) {
      message.error(err instanceof ApiError ? err.message : '项目分配失败');
    } finally {
      setAssigning(null);
    }
  };

  const remove = async (scanId: string) => {
    if (deleting === scanId) return;
    setDeleting(scanId);
    try {
      await deleteScan(scanId);
      setScans((current) => current?.filter((item) => item.id !== scanId) ?? null);
      onDeletedScan?.(scanId);
      message.success('审查会话已删除');
    } catch (err) {
      message.error(err instanceof ApiError ? err.message : '删除失败');
    } finally {
      setDeleting(null);
    }
  };

  const visible = useMemo(() => {
    const q = query.trim().toLowerCase();
    return scans?.filter((item) => {
      const matchesQuery = !q || item.goal.toLowerCase().includes(q) || item.id.toLowerCase().includes(q);
      const matchesProject = !projectFilter
        || (assignments[item.id] ?? item.project_id ?? '') === projectFilter;
      return matchesQuery && matchesProject;
    });
  }, [scans, query, projectFilter, assignments]);

  return (
    <div className="ms-workpage">
      <header className="ms-workpage-head">
        <h2>审查记录</h2>
      </header>
      <div className="ms-tasks-toolbar">
        <Input
          allowClear
          prefix={<SearchOutlined />}
          placeholder="按名称或编号过滤"
          aria-label="按名称或编号过滤任务"
          value={query}
          onChange={(event) => setQuery(event.target.value)}
          className="ms-tasks-search"
        />
        <Select
          allowClear
          placeholder="按项目筛选"
          aria-label="按项目筛选任务"
          className="ms-tasks-search"
          value={projectFilter}
          onChange={setProjectFilter}
          options={projects.map((project) => ({ value: project.id, label: project.name }))}
        />
        <Button icon={<ReloadOutlined />} onClick={reload} loading={loading} aria-label="刷新任务列表">
          刷新
        </Button>
      </div>
      {error && <Alert type="error" showIcon message="任务列表加载失败" description={error} />}
      {projectError && <Alert type="warning" showIcon message="项目列表加载失败" description={projectError} />}
      {!scans && !error && <Skeleton active paragraph={{ rows: 8 }} />}
      {scans && visible && visible.length === 0 && (
        <Empty description={query ? '没有匹配的任务' : '还没有审查任务，去工作台发起第一次审查'} />
      )}
      {visible && visible.length > 0 && (
        <div className="ms-tasks-table-wrap">
          <table className="ms-detail-table ms-tasks-table">
            <thead>
              <tr>
                <th>名称</th>
                <th>状态</th>
                <th>编号</th>
                <th>项目</th>
                <th>创建时间</th>
                <th className="ms-tasks-actions-col">操作</th>
              </tr>
            </thead>
            <tbody>
              {visible.map((scan) => (
                <TasksRow
                  key={scan.id}
                  scan={scan}
                  projectId={projectOf(scan)}
                  projects={projects}
                  assigning={assigning === scan.id}
                  deleting={deleting === scan.id}
                  onAssign={(id, value) => void assign(id, value)}
                  onDelete={(id) => void remove(id)}
                  onOpenScan={onOpenScan}
                />
              ))}
            </tbody>
          </table>
        </div>
      )}
    </div>
  );
}

// TasksRow 单行：点击行打开任务；项目列的选择器阻止冒泡，避免误打开任务。
function TasksRow({
  scan, projectId, projects, assigning, deleting, onAssign, onDelete, onOpenScan,
}: {
  scan: ScanItem;
  projectId: string;
  projects: Project[];
  assigning: boolean;
  deleting: boolean;
  onAssign: (id: string, value?: string) => void;
  onDelete: (id: string) => void;
  onOpenScan: (id: string) => void;
}) {
  const chip = taskStatusView[scan.import_status];
  // 后端拒绝删除进行中或已暂停的会话，按钮与提示保持一致。
  const deleteLocked = scan.import_status === 'importing' || Boolean(scan.running) || Boolean(scan.paused);
  const deleteHint = scan.import_status === 'importing'
    ? '代码准备中，不能删除'
    : '审查进行中或已暂停，不能删除';
  return (
    <tr
      className="ms-tasks-row"
      tabIndex={0}
      aria-label={`打开任务 ${scan.goal || scan.id}`}
      onClick={() => onOpenScan(scan.id)}
      onKeyDown={(event) => {
        if (event.key === 'Enter' || event.key === ' ') {
          event.preventDefault();
          onOpenScan(scan.id);
        }
      }}
    >
      <td className="ms-tasks-name">
        <span className="ms-tasks-title">{scan.goal || '默认全量审查'}</span>
      </td>
      <td><StatusChip view={chip} /></td>
      <td className="ms-mono">{scan.id.slice(0, 8)}</td>
      <td onClick={(event) => event.stopPropagation()}>
        <Select
          size="small"
          allowClear
          placeholder="未指定"
          aria-label={`为 ${scan.goal || scan.id} 分配项目`}
          className="ms-tasks-project-select"
          value={projectId || undefined}
          loading={assigning}
          disabled={assigning}
          options={projects.map((project) => ({ value: project.id, label: project.name }))}
          onChange={(value) => onAssign(scan.id, value)}
        />
      </td>
      <td className="ms-mono" title={formatTime(scan.created_at)}>{relativeTime(scan.created_at)}</td>
      <td className="ms-tasks-actions-col" onClick={(event) => event.stopPropagation()}>
        <Tooltip title="打开任务">
          <Button
            type="text"
            size="small"
            icon={<EyeOutlined />}
            aria-label={`打开 ${scan.goal || scan.id}`}
            onClick={() => onOpenScan(scan.id)}
          />
        </Tooltip>
        <Popconfirm
          title="确认删除该审查会话？"
          description="将永久删除代码包、报告与事件记录，不可撤销。"
          okText="删除"
          okButtonProps={{ danger: true }}
          cancelText="取消"
          disabled={deleteLocked || deleting}
          onConfirm={() => onDelete(scan.id)}
        >
          <Tooltip title={deleteLocked ? deleteHint : '删除会话'}>
            <Button
              type="text"
              size="small"
              danger
              loading={deleting}
              disabled={deleteLocked}
              icon={<DeleteOutlined />}
              aria-label={`删除 ${scan.goal || scan.id}`}
            />
          </Tooltip>
        </Popconfirm>
      </td>
    </tr>
  );
}
