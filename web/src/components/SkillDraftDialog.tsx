import { useEffect, useState } from 'react';
import { Alert, App as AntApp, Input, Modal, Segmented, Select, Skeleton } from 'antd';
import { ApiError, createSkill, generateSkillDraft, type SkillDraft } from '../api';
import { AgentMarkdown } from './AgentMarkdown';

// SkillDraftDialog 基于固定安全模板生成通用 SKILL.md 草稿，不调用模型且不提供润色按钮；
// 用户编辑后通过既有 POST /api/skills 主动保存。
export function SkillDraftDialog({
  open,
  scanId,
  runId,
  findingIndex,
  onClose,
  onSaved,
}: {
  open: boolean;
  scanId: string;
  runId: string;
  findingIndex: number | null;
  onClose: () => void;
  onSaved?: (skillId: string) => void;
}) {
  const { message } = AntApp.useApp();
  const [loading, setLoading] = useState(false);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [draft, setDraft] = useState<SkillDraft | null>(null);
  const [skillMD, setSkillMD] = useState('');
  const [tags, setTags] = useState<string[]>([]);
  const [preview, setPreview] = useState(false);

  useEffect(() => {
    if (!open || findingIndex === null) {
      setDraft(null);
      setError(null);
      setPreview(false);
      return;
    }
    let cancelled = false;
    setLoading(true);
    setError(null);
    setDraft(null);
    generateSkillDraft(scanId, runId, findingIndex)
      .then((res) => {
        if (cancelled) return;
        setDraft(res);
        setSkillMD(res.skill_md);
        setTags(res.tags);
      })
      .catch((err: Error) => {
        if (!cancelled) {
          setError(err instanceof ApiError ? err.message : '技能草稿生成失败');
        }
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [open, scanId, runId, findingIndex]);

  const handleSave = async () => {
    if (!draft || !skillMD.trim()) return;
    setSaving(true);
    setError(null);
    try {
      const id = await createSkill({
        skill_md: skillMD,
        tags,
        source_run_id: draft.source_run_id,
      });
      message.success('审查技能已保存');
      onSaved?.(id);
      onClose();
    } catch (err) {
      setError(err instanceof ApiError ? err.message : '保存技能失败');
    } finally {
      setSaving(false);
    }
  };

  return (
    <Modal
      open={open}
      title="沉淀为审查技能草稿"
      width={720}
      okText="保存为审查技能"
      cancelText="取消"
      onCancel={onClose}
      onOk={() => void handleSave()}
      okButtonProps={{
        disabled: loading || !draft || !skillMD.trim(),
        loading: saving,
      }}
      destroyOnHidden
    >
      <div className="ms-skill-draft-modal">
        <Alert
          type="info"
          showIcon
          message="基于固定漏洞模板组装（零模型调用），未复制报告标题、项目路径、源码片段、PoC 或业务规则。编辑后点击保存即可加入技能库。"
        />
        {error && <Alert type="error" showIcon message={error} />}
        {loading && <Skeleton active paragraph={{ rows: 8 }} />}
        {!loading && draft && (
          <>
            <div className="ms-skill-draft-meta">
              <span className="ms-badge">{draft.category_label}</span>
              <span className="ms-skill-draft-label">技术标签：</span>
              <Select
                mode="tags"
                size="small"
                className="ms-skill-draft-tags"
                aria-label="技能技术标签"
                placeholder="输入语言、框架或漏洞标签后回车"
                value={tags}
                onChange={(vals) => setTags(vals.slice(0, 16))}
                tokenSeparators={[',', ' ']}
              />
            </div>
            <div className="ms-skill-draft-toolbar">
              <Segmented
                size="small"
                options={['编辑', '预览']}
                value={preview ? '预览' : '编辑'}
                onChange={(v) => setPreview(v === '预览')}
              />
            </div>
            {preview ? (
              <div className="ms-skill-draft-preview">
                <AgentMarkdown content={skillMD} />
              </div>
            ) : (
              <Input.TextArea
                aria-label="SKILL.md 草稿正文"
                spellCheck={false}
                rows={14}
                disabled={saving}
                value={skillMD}
                onChange={(e) => setSkillMD(e.target.value)}
              />
            )}
          </>
        )}
      </div>
    </Modal>
  );
}
