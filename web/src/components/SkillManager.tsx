import { useEffect, useRef, useState } from 'react';
import { Alert, App as AntApp, Button, Empty, Input, Popconfirm, Segmented, Select, Skeleton, Space, Tree } from 'antd';
import type { TreeDataNode } from 'antd';
import { DeleteOutlined, DownloadOutlined, FolderOpenOutlined, PlusOutlined, UploadOutlined } from '@ant-design/icons';
import {
  createSkill, deleteSkill, deleteSkillFile, getSkill, getSkillFile, importSkillPackage,
  listSkills, skillExportUrl, updateSkill, upsertSkillFile, type Skill, type SkillDetail,
} from '../api';
import { presetIcon } from '../presets';
import { AgentMarkdown } from './AgentMarkdown';

const mainFile = 'SKILL.md';
const template = '---\nname: my-skill\ndescription: 请填写技能的用途\n---\n\n# 审查步骤\n\n';

function fileTree(paths: string[]): TreeDataNode[] {
  const root: TreeDataNode[] = [];
  for (const path of paths) {
    let level = root;
    let key = '';
    for (const part of path.split('/')) {
      key = key ? key + '/' + part : part;
      const leaf = key === path;
      const nodeKey = leaf ? key : key + '/';
      let node = level.find(item => item.key === nodeKey);
      if (!node) {
        node = { key: nodeKey, title: part, isLeaf: leaf, selectable: leaf };
        level.push(node);
      }
      if (!leaf) level = node.children ??= [];
    }
  }
  return root;
}

export function SkillManager() {
  const { message, modal } = AntApp.useApp();
  const [skills, setSkills] = useState<Skill[] | null>(null);
  const [error, setError] = useState('');
  const [detail, setDetail] = useState<SkillDetail | null>(null);
  const [opened, setOpened] = useState(false);
  const [busy, setBusy] = useState(false);
  const [path, setPath] = useState(mainFile);
  const [adding, setAdding] = useState(false);
  const [binary, setBinary] = useState(false);
  const [content, setContent] = useState('');
  const [original, setOriginal] = useState('');
  const [tags, setTags] = useState<string[]>([]);
  const [originalTags, setOriginalTags] = useState<string[]>([]);
  const [preview, setPreview] = useState(false);
  const picker = useRef<HTMLInputElement>(null);
  const assetPicker = useRef<HTMLInputElement>(null);

  useEffect(() => {
    listSkills().then(setSkills).catch((err: Error) => setError(err.message));
  }, []);

  function showFile(name: string, value: string, isBinary = false) {
    setPath(name);
    setContent(value);
    setOriginal(value);
    setBinary(isBinary);
    setAdding(false);
    setPreview(false);
  }

  function openPackage(value: SkillDetail | null) {
    setOpened(true);
    setDetail(value);
    const nextTags = value?.tags ?? [];
    setTags(nextTags);
    setOriginalTags(nextTags);
    showFile(mainFile, value?.skill_md ?? template);
  }

  async function perform(action: () => Promise<void>) {
    setBusy(true);
    setError('');
    try { await action(); }
    catch (err) { setError(err instanceof Error ? err.message : '操作失败'); }
    finally { setBusy(false); }
  }

  function navigate(action: () => void) {
    const tagsChanged = tags.join(',') !== originalTags.join(',');
    if (opened && (content !== original || tagsChanged || (adding && path))) {
      modal.confirm({ title: '放弃当前文件未保存的修改？', okText: '放弃修改', cancelText: '继续编辑', onOk: action });
    } else action();
  }

  function remember(value: SkillDetail) {
    setSkills(items => [...(items ?? []).filter(item => item.id !== value.id), value]);
    setDetail(value);
  }

  async function save() {
    if (!detail || (!adding && path === mainFile)) {
      const value = detail ? await updateSkill(detail.id, { skill_md: content, tags })
        : await getSkill(await createSkill({ skill_md: content, tags }));
      remember(value);
      openPackage(value);
    } else {
      if (adding && [mainFile, ...detail.files.map(file => file.path)].some(name => name.toLowerCase() === path.trim().toLowerCase())) {
        throw new Error('此路径已有文件，请选择文件后编辑。');
      }
      const file = await upsertSkillFile(detail.id, path, content, binary);
      remember(await getSkill(detail.id));
      showFile(file.path, file.content, file.binary);
    }
    message.success('文件已保存');
  }

  return <div className="ms-workpage ms-skill-page" role="region" aria-labelledby="ms-skill-page-title" tabIndex={0}>
    <header className="ms-workpage-head"><h2 id="ms-skill-page-title">审查技能</h2>
      <p>使用 SKILL.md 编写审查步骤。脚本和参考资料可随 ZIP 一起导入，审查时只读查阅。</p>
    </header>
    {error && <Alert type="error" showIcon message={error} />}
    <Space>
      <Button type="primary" disabled={busy} icon={<UploadOutlined />} onClick={() => picker.current?.click()}>导入 Markdown 或 ZIP</Button>
      <input ref={picker} hidden type="file" accept=".md,.markdown,.zip" onChange={event => {
        const file = event.target.files?.[0]; event.target.value = '';
        if (file) navigate(() => void perform(async () => {
          const value = await importSkillPackage(file); remember(value); openPackage(value); message.success('技能已导入');
        }));
      }} />
      <Button disabled={busy} icon={<PlusOutlined />} onClick={() => navigate(() => openPackage(null))}>新建技能</Button>
    </Space>
    {!skills && !error && <Skeleton active />}
    {skills?.length === 0 && <Empty description="还没有技能，可以导入 SKILL.md 或技能压缩包。" />}
    <ul className="ms-skill-list">{skills?.map(skill =>
      <li key={skill.id} className="ms-skill-row">
        <span className="ms-skill-icon">{presetIcon(skill.icon_key)}</span>
        <span className="ms-skill-main">
          <strong>{skill.title}</strong>
          <span className="ms-skill-desc">{skill.description}</span>
          {skill.tags.length > 0 && (
            <span className="ms-skill-tags">
              {skill.tags.map(tag => <span key={tag} className="ms-badge ms-mono">{tag}</span>)}
            </span>
          )}
        </span>
        <span>{skill.file_count + 1} 个文件</span>
        <Button disabled={busy} icon={<FolderOpenOutlined />} onClick={() => navigate(() => void perform(async () => openPackage(await getSkill(skill.id))))}>打开</Button>
        <Button href={skillExportUrl(skill.id)} download icon={<DownloadOutlined />}>导出 ZIP</Button>
        <Popconfirm title={'删除技能「' + skill.title + '」及其全部文件？'} okText="删除" cancelText="取消" onConfirm={() => perform(async () => {
          await deleteSkill(skill.id);
          setSkills(items => items!.filter(item => item.id !== skill.id));
          if (detail?.id === skill.id) { setDetail(null); setOpened(false); }
        })}><Button disabled={busy} danger type="text" icon={<DeleteOutlined />} aria-label={'删除技能 ' + skill.title} /></Popconfirm>
      </li>)}</ul>
    {opened && <section className="ms-package-panel">
      <h3>{detail?.title ?? '新建技能'}</h3>
      <div className="ms-package-layout">
        <aside><Tree.DirectoryTree key={detail?.id + ':' + (detail?.files.length ?? 0)} defaultExpandAll disabled={busy}
          treeData={fileTree([mainFile, ...(detail?.files.map(f => f.path) ?? [])])} selectedKeys={adding ? [] : [path]}
          onSelect={(_, { node }) => {
            if (!node.isLeaf || (!adding && node.key === path)) return;
            navigate(() => void perform(async () => {
              if (node.key === mainFile) showFile(mainFile, detail?.skill_md ?? template);
              else if (detail) { const f = await getSkillFile(detail.id, String(node.key)); showFile(f.path, f.content, f.binary); }
            }));
          }} />
          {detail && <Button disabled={busy} type="text" icon={<PlusOutlined />} onClick={() => navigate(() => { showFile('', ''); setAdding(true); })}>新增文件</Button>}
        </aside>
        <div className="ms-package-editor">
          {adding ? <Input aria-label="文件路径" value={path} disabled={busy} placeholder="如 scripts/check.py 或 references/guide.md" onChange={e => setPath(e.target.value)} />
            : <strong>{path}</strong>}
          {!adding && path === mainFile && (
            <div className="ms-skill-tag-editor">
              <span className="ms-skill-draft-label">技术标签：</span>
              <Select
                mode="tags"
                size="small"
                className="ms-skill-draft-tags"
                aria-label="技能技术标签"
                placeholder="输入语言、框架或漏洞标签（如 go、gin、authz）"
                disabled={busy}
                value={tags}
                onChange={vals => setTags(vals.slice(0, 16))}
                tokenSeparators={[',', ' ']}
              />
            </div>
          )}
          {binary ? <p>二进制资源 · {Math.floor(content.length * 3 / 4) - (content.match(/=*$/)?.[0].length ?? 0)} 字节，可替换文件或导出 ZIP 查看。</p> :
            <><Segmented options={['编辑', '预览']} value={preview ? '预览' : '编辑'} onChange={v => setPreview(v === '预览')} />
              {preview ? (/\.(md|markdown)$/i.test(path) ? <AgentMarkdown content={content} /> : <pre>{content}</pre>)
                : <Input.TextArea aria-label="文件内容" spellCheck={false} rows={15} disabled={busy} value={content} onChange={e => setContent(e.target.value)} />}</>}
          <Space wrap>
            <Button type="primary" disabled={!path.trim() || (path === mainFile && !content.trim())} loading={busy} onClick={() => void perform(save)}>保存文件</Button>
            {detail && path !== mainFile && <Button disabled={busy} onClick={() => assetPicker.current?.click()}>从本机选择文件</Button>}
            {!adding && detail && path !== mainFile && <Popconfirm title={'删除 ' + path + '？'} okText="删除" cancelText="取消" onConfirm={() => perform(async () => {
              await deleteSkillFile(detail.id, path); const value = await getSkill(detail.id); remember(value); openPackage(value);
            })}><Button danger disabled={busy}>删除文件</Button></Popconfirm>}
          </Space>
          <input type="file" ref={assetPicker} hidden onChange={e => {
            const file = e.target.files?.[0]; e.target.value = ''; if (!file) return;
            void perform(async () => {
              if (file.size > 2 * 1024 * 1024) throw new Error('附属文件不能超过 2 MiB');
              const dest = path || 'assets/' + file.name;
              const bytes = new Uint8Array(await file.arrayBuffer());
              let value: string;
              let isBinary = false;
              try { value = new TextDecoder('utf-8', { fatal: true, ignoreBOM: true }).decode(bytes); isBinary = value.includes('\0'); }
              catch { isBinary = true; value = ''; }
              if (isBinary) {
                if (!dest.startsWith('assets/')) throw new Error('二进制资源请保存在 assets/ 目录');
                value = btoa(Array.from(bytes, b => String.fromCharCode(b)).join(''));
              }
              setPath(dest); setContent(value); setBinary(isBinary); setPreview(false);
            });
          }} />
        </div>
      </div>
    </section>}
  </div>;
}
