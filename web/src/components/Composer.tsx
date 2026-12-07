import { type ComponentRef, useEffect, useRef, useState, type DragEvent, type KeyboardEvent } from 'react';
import { App as AntApp, Checkbox, Input, Popover, Select, Tooltip, Typography } from 'antd';
import {
  AimOutlined,
  ArrowUpOutlined,
  BranchesOutlined,
  CloseOutlined,
  DiffOutlined,
  FileZipOutlined,
  PauseOutlined,
  ThunderboltOutlined,
  UploadOutlined,
} from '@ant-design/icons';
import { ApiError, createGitScan, createScan, type ScanItem, type Skill } from '../api';
import { appendPromptTemplate, type PromptTemplate } from '../promptTemplates';
import { ModelSwitcher } from './ModelSwitcher';
import { PromptTemplatePicker } from './PromptTemplatePicker';
import { ComposerCharCount, ComposerShortcutHint, ComposerStopButton } from './ComposerControls';
import { presetIcon } from '../presets';
import type { SendKey } from './SettingsPanel';

const maxZipBytes = 100 * 1024 * 1024;

function localIssueOf(invalidGitUrl: boolean, invalidType: boolean, oversize: boolean): string | null {
  if (invalidGitUrl) return 'Git 仓库地址仅支持 http:// 或 https://';
  if (invalidType) return '只支持 ZIP 压缩包';
  if (oversize) return '文件超过 100 MiB 上限';
  return null;
}

function bottomHintOf(baseTaskId: string, hasSourceScope: boolean, allowAttachment: boolean, sourceMode: 'zip' | 'git'): string {
  if (baseTaskId) return '已启用增量复审：自动聚焦变更文件，未变更文件可作为辅助上下文只读';
  if (hasSourceScope) return '已设置目录范围，提交源码快照时生效';
  if (!allowAttachment) return '';
  return sourceMode === 'git' ? '受控 HTTP/HTTPS 只读拉取（不执行仓库脚本，不设调用或轮次上限）' : '支持 .zip（100 MiB 以内），不设调用或轮次上限';
}

function composerPlaceholder(allowAttachment: boolean, sourceMode: 'zip' | 'git', queueMode: boolean): string {
  if (allowAttachment) return sourceMode === 'git' ? '填写审查重点（可选），发送后拉取受控只读快照并开始审查…' : '输入审查重点，或拖入 ZIP 代码包 / 切换 Git 仓库开始分析…';
  if (queueMode) return '当前正在审查，输入内容将加入待发送队列（本轮结束后自动执行）…';
  return '输入补充审查重点（例如：重点查某个接口或确认已有防护）…';
}

interface ComposerProps {
  skills: Skill[];
  promptTemplates: PromptTemplate[];
  selectedSkillIds: string[];
  onSkillChange: (ids: string[]) => void;
  prompt: string;
  onPromptChange: (value: string) => void;
  onSubmitted: (scanId: string) => void;
  /** 会话内的后续提交：以文本为补充重点发起一次新的审查；carryContext 为真时带入上一轮发现。 */
  onFollowUp?: (focus: string, skillIds: string[], carryContext?: boolean) => Promise<void>;
  /** 会话内已有已完成的前序运行时，范围弹层提供「带入上一轮发现」开关。 */
  carryAvailable?: boolean;
  /** 可选增量复审基线会话列表（已就绪快照）。 */
  baseScans?: ScanItem[];
  onAttachmentChange?: (hasFile: boolean) => void;
  /** 范围草稿（分析对象/禁止读取/增量基线）出现或清空时通知上层：样例快捷入口不支持自定义范围，需据此禁用。 */
  onScopeDraftChange?: (hasScope: boolean) => void;
  allowAttachment?: boolean;
  /** 非空时禁用发送并展示原因（如审查进行中）。 */
  blockedReason?: string;
  locked?: boolean;
  sendKey: SendKey;
  /** 新会话挂入的项目编号；个人范围时不带。 */
  scopeProjectId?: string;
  /** 合一工作台：无附件的纯文本发送创建通用对话；失败时 reject。 */
  onTextSubmit?: (text: string) => Promise<void>;
  /** 外部递增此计数时自动聚焦输入框（如点击未决项「补充审查」）。 */
  focusSignal?: number;
  /** 从待发送队列填回编辑时，恢复原条目的「带入上一轮发现」选项。 */
  restoreOptions?: { seq: number; carryContext?: boolean } | null;
  /** 当前审查运行中时进入排队模式：发送改为加入待发送队列。 */
  queueMode?: boolean;
  /** 停止或取消当前正在运行的审查。 */
  onStopRunning?: () => void;
  stoppingRunning?: boolean;
  stopLabel?: string;
  stopTooltip?: string;
  /** 暂停当前正在运行的审查：进度保留，之后可继续审查。 */
  onPauseRunning?: () => void;
  pausingRunning?: boolean;
  pauseTooltip?: string;
}

export function Composer({
  skills,
  promptTemplates,
  selectedSkillIds,
  onSkillChange,
  prompt,
  onPromptChange,
  onSubmitted,
  onFollowUp,
  carryAvailable = false,
  baseScans = [],
  onAttachmentChange,
  onScopeDraftChange,
  allowAttachment = true,
  blockedReason,
  locked = false,
  sendKey,
  scopeProjectId,
  onTextSubmit,
  focusSignal = 0,
  restoreOptions = null,
  queueMode = false,
  onStopRunning,
  stoppingRunning = false,
  stopLabel = '停止',
  stopTooltip = '立即停止当前审查',
  onPauseRunning,
  pausingRunning = false,
  pauseTooltip = '当前轮次结束后暂停并保存进度，之后可继续审查',
}: ComposerProps) {
  const { message } = AntApp.useApp();
  const [sourceMode, setSourceMode] = useState<'zip' | 'git'>('zip');
  const [file, setFile] = useState<File | null>(null);
  const [gitUrl, setGitUrl] = useState('');
  const [gitRef, setGitRef] = useState('');
  const [baseTaskId, setBaseTaskId] = useState<string>('');
  const [submitting, setSubmitting] = useState(false);
  const [dragging, setDragging] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [analyzePaths, setAnalyzePaths] = useState('');
  const [denyReadPaths, setDenyReadPaths] = useState('');
  const [carryContext, setCarryContext] = useState(false);
  const fileInput = useRef<HTMLInputElement>(null);
  const textareaRef = useRef<ComponentRef<typeof Input.TextArea>>(null);

  const idemKey = useRef(crypto.randomUUID());
  const lastSignature = useRef<string | null>(null);

  useEffect(() => {
    if (focusSignal > 0) {
      textareaRef.current?.focus();
    }
  }, [focusSignal]);

  useEffect(() => {
    if (!restoreOptions || restoreOptions.seq <= 0) return;
    if (restoreOptions.carryContext !== undefined) {
      setCarryContext(restoreOptions.carryContext);
    }
  }, [restoreOptions]);

  const hasSourceScope = Boolean(analyzePaths.trim() || denyReadPaths.trim() || baseTaskId);
  useEffect(() => {
    onScopeDraftChange?.(hasSourceScope);
  }, [hasSourceScope, onScopeDraftChange]);

  const trimmedGitUrl = gitUrl.trim();
  const invalidGitUrl = sourceMode === 'git' && trimmedGitUrl !== '' && !/^https?:\/\/\S+$/i.test(trimmedGitUrl);
  const invalidType = sourceMode === 'zip' && file !== null && !file.name.toLowerCase().endsWith('.zip');
  const oversize = sourceMode === 'zip' && file !== null && file.size > maxZipBytes;
  const localIssue = localIssueOf(invalidGitUrl, invalidType, oversize);
  const hasCodeSource = sourceMode === 'git' ? trimmedGitUrl !== '' : file !== null;
  const blocked = Boolean(blockedReason) || locked;
  const sendDisabled = submitting || localIssue !== null || blocked
    || (allowAttachment
      ? (!hasCodeSource && (sourceMode === 'git' || hasSourceScope || !onTextSubmit || !prompt.trim()))
      : !prompt.trim());
  const bottomHint = blockedReason ?? bottomHintOf(baseTaskId, hasSourceScope, allowAttachment, sourceMode);

  const selectedSkills = skills.filter((s) => selectedSkillIds.includes(s.id));
  const selectedBaseScan = baseScans.find((s) => s.id === baseTaskId);

  const chooseFile = (selected: File | null) => {
    setSourceMode('zip');
    setFile(selected);
    onAttachmentChange?.(selected !== null);
    setError(null);
  };

  const toggleGitMode = () => {
    if (sourceMode === 'git') {
      setSourceMode('zip');
      onAttachmentChange?.(file !== null);
    } else {
      setSourceMode('git');
      setFile(null);
      onAttachmentChange?.(trimmedGitUrl !== '');
    }
    setError(null);
  };

  // 同一内容的重复提交复用同一幂等键；内容变化时换新键（与 ChatWorkspace 的提交签名同形）。
  const rotateIdempotencyKey = (signature: string) => {
    if (lastSignature.current !== signature) {
      idemKey.current = crypto.randomUUID();
      lastSignature.current = signature;
    }
  };

  const submitFollowUp = async () => {
    const focus = prompt.trim();
    if (!focus || !onFollowUp) return;
    setSubmitting(true);
    setError(null);
    try {
      await onFollowUp(focus, selectedSkillIds, carryAvailable && carryContext);
      onPromptChange('');
    } catch (err) {
      setError(err instanceof ApiError ? err.message : '发起审查失败，请重试');
    } finally {
      setSubmitting(false);
    }
  };

  const submitText = async () => {
    const text = prompt.trim();
    if (!text || !onTextSubmit) return;
    setSubmitting(true);
    setError(null);
    try {
      await onTextSubmit(text);
      onPromptChange('');
    } catch (err) {
      setError(err instanceof Error && err.message ? err.message : '发送失败，请重试');
    } finally {
      setSubmitting(false);
    }
  };

  const submitSource = async () => {
    const toPaths = (value: string) => value.split('\n').map((path) => path.trim()).filter(Boolean);

    if (sourceMode === 'git') {
      setSubmitting(true);
      setError(null);
      rotateIdempotencyKey(JSON.stringify(['git', trimmedGitUrl, gitRef.trim(), prompt, selectedSkillIds, analyzePaths, denyReadPaths, baseTaskId]));
      try {
        const result = await createGitScan({
          gitUrl: trimmedGitUrl,
          ref: gitRef.trim() || undefined,
          prompt,
          idempotencyKey: idemKey.current,
          skillIds: selectedSkillIds,
          projectId: scopeProjectId,
          baseTaskId: baseTaskId || undefined,
          sourceScope: {
            analyze: toPaths(analyzePaths),
            denyRead: toPaths(denyReadPaths),
          },
        });
        message.success('Git 仓库快照已导入');
        setGitUrl('');
        setGitRef('');
        setBaseTaskId('');
        setAnalyzePaths('');
        setDenyReadPaths('');
        setSourceMode('zip');
        onAttachmentChange?.(false);
        onPromptChange('');
        lastSignature.current = null;
        onSubmitted(result.scanId);
      } catch (err) {
        setError(err instanceof ApiError ? err.message : 'Git 仓库导入失败，请重试');
      } finally {
        setSubmitting(false);
      }
      return;
    }

    const zip = file;
    // 无附件的纯文本发送：附件驱动的模式二分——直接开始通用对话。
    if (!zip) {
      await submitText();
      return;
    }
    setSubmitting(true);
    setError(null);
    rotateIdempotencyKey(JSON.stringify([zip.name, zip.size, zip.lastModified, prompt, selectedSkillIds, analyzePaths, denyReadPaths, baseTaskId]));
    try {
      const result = await createScan(
        zip,
        prompt,
        idemKey.current,
        selectedSkillIds,
        scopeProjectId,
        {
          analyze: toPaths(analyzePaths),
          denyRead: toPaths(denyReadPaths),
        },
        baseTaskId || undefined,
      );
      message.success('已提交，源码导入中');
      setFile(null);
      setBaseTaskId('');
      setAnalyzePaths('');
      setDenyReadPaths('');
      onAttachmentChange?.(false);
      onPromptChange('');
      lastSignature.current = null;
      onSubmitted(result.scanId);
    } catch (err) {
      setError(err instanceof ApiError ? err.message : '提交失败，请重试');
    } finally {
      setSubmitting(false);
    }
  };

  const submit = async () => {
    if (sendDisabled) return;
    if (!allowAttachment) {
      await submitFollowUp();
      return;
    }
    await submitSource();
  };

  const handleKeyDown = (event: KeyboardEvent<HTMLTextAreaElement>) => {
    if (event.key !== 'Enter' || event.nativeEvent.isComposing) return;
    const shouldSend = sendKey === 'enter'
      ? !event.shiftKey && !event.ctrlKey && !event.metaKey
      : event.ctrlKey || event.metaKey;
    if (shouldSend) {
      event.preventDefault();
      void submit();
    }
  };

  const handleDrop = (event: DragEvent<HTMLDivElement>) => {
    if (!allowAttachment) return;
    event.preventDefault();
    setDragging(false);
    chooseFile(event.dataTransfer.files[0] ?? null);
  };

  return (
    <div
      className={`ms-composer${dragging ? ' ms-composer--dragging' : ''}${queueMode ? ' ms-composer--busy' : ''}`}
      onDragEnter={(event) => {
        if (!allowAttachment) return;
        event.preventDefault();
        setDragging(true);
      }}
      onDragOver={(event) => {
        if (allowAttachment) event.preventDefault();
      }}
      onDragLeave={(event) => {
        if (event.currentTarget === event.target) setDragging(false);
      }}
      onDrop={handleDrop}
    >
      {allowAttachment && sourceMode === 'git' && (
        <div className="ms-composer-git" role="region" aria-label="Git 仓库导入">
          <span className="ms-composer-file-icon"><BranchesOutlined /></span>
          <Input
            size="small"
            className="ms-composer-git-url"
            aria-label="Git 仓库 URL"
            placeholder="https://example.com/org/repo.git（仅支持受控 HTTP/HTTPS）"
            value={gitUrl}
            disabled={submitting || blocked}
            onChange={(event) => {
              const v = event.target.value;
              setGitUrl(v);
              onAttachmentChange?.(v.trim() !== '');
              setError(null);
            }}
          />
          <Input
            size="small"
            className="ms-composer-git-ref"
            aria-label="Git 分支或提交"
            placeholder="分支/Tag/Commit（默认 HEAD）"
            value={gitRef}
            disabled={submitting || blocked}
            onChange={(event) => setGitRef(event.target.value)}
          />
          <button
            type="button"
            className="ms-composer-file-remove"
            aria-label="关闭 Git 仓库输入"
            onClick={toggleGitMode}
          >
            <CloseOutlined />
          </button>
        </div>
      )}
      {sourceMode === 'zip' && file !== null && (
        <div className="ms-composer-file" aria-label={`已选择压缩包 ${file.name}`}>
          <span className="ms-composer-file-icon"><FileZipOutlined /></span>
          <span className="ms-composer-file-body">
            <span className="ms-composer-file-name">{file.name}</span>
            <span className="ms-composer-file-meta ms-mono">
              {Math.max(1, Math.round(file.size / 1024))} KB
              {localIssue ? ` · ${localIssue}` : ''}
            </span>
          </span>
          <button
            type="button"
            className="ms-composer-file-remove"
            aria-label={`移除 ${file.name}`}
            onClick={() => chooseFile(null)}
          >
            <CloseOutlined />
          </button>
        </div>
      )}
      {allowAttachment && selectedBaseScan && (
        <div className="ms-composer-skills" aria-label="已选增量复审基线">
          <span className="ms-composer-skill-pill">
            <DiffOutlined />
            <span>增量基线：{selectedBaseScan.goal || '默认审查'} (#{selectedBaseScan.id.slice(0, 8)})</span>
            {!blocked && (
              <button
                type="button"
                aria-label="清除增量复审基线"
                onClick={() => setBaseTaskId('')}
              >
                <CloseOutlined />
              </button>
            )}
          </span>
        </div>
      )}
      {selectedSkills.length > 0 && (
        <div className="ms-composer-skills" aria-label="已选用的审查技能">
          {selectedSkills.map((skill) => (
            <Tooltip
              key={skill.id}
              title={skill.description || `${skill.title}${skill.file_count > 0 ? `（含 ${skill.file_count} 个附属文件）` : ''}`}
            >
              <span className="ms-composer-skill-pill">
                {presetIcon(skill.icon_key)}
                <span>{skill.title}</span>
                {!blocked && (
                  <button
                    type="button"
                    aria-label={`移除技能 ${skill.title}`}
                    onClick={() => onSkillChange(selectedSkillIds.filter((id) => id !== skill.id))}
                  >
                    <CloseOutlined />
                  </button>
                )}
              </span>
            </Tooltip>
          ))}
        </div>
      )}
      <Input.TextArea
        ref={textareaRef}
        value={prompt}
        onChange={(event) => onPromptChange(event.target.value)}
        onKeyDown={handleKeyDown}
        disabled={submitting || blocked}
        autoSize={{ minRows: 2, maxRows: 8 }}
        variant="borderless"
        placeholder={composerPlaceholder(allowAttachment, sourceMode, queueMode)}
        aria-label="审查需求输入框"
        className="ms-composer-area"
      />
      <div className="ms-composer-toolbar">
        {allowAttachment && (
          <>
            <Tooltip title="选择 .zip 代码包" placement="top">
              <button
                type="button"
                className="ms-tool-pill ms-tool-pill--text"
                aria-label="上传 ZIP"
                onClick={() => fileInput.current?.click()}
              >
                <UploadOutlined />
                <span className="ms-tool-pill-label">上传 ZIP</span>
                <input
                  ref={fileInput}
                  type="file"
                  accept=".zip"
                  hidden
                  onChange={(event) => {
                    chooseFile(event.target.files?.[0] ?? null);
                    event.target.value = '';
                  }}
                />
              </button>
            </Tooltip>
            <Tooltip title="通过受控 HTTP/HTTPS 地址导入 Git 仓库只读快照" placement="top">
              <button
                type="button"
                className={`ms-tool-pill ms-tool-pill--text${sourceMode === 'git' ? ' is-active' : ''}`}
                aria-label="导入 Git 仓库"
                aria-pressed={sourceMode === 'git'}
                disabled={blocked}
                onClick={toggleGitMode}
              >
                <BranchesOutlined />
                <span className="ms-tool-pill-label">Git 仓库</span>
              </button>
            </Tooltip>
          </>
        )}
        <Popover
          trigger="click"
          placement="topLeft"
          arrow={false}
          content={
            <div className="ms-scope-pop">
              <p className="ms-skill-pop-title">审查范围</p>
              {allowAttachment && (
                <>
                  {baseScans.length > 0 && (
                    <>
                      <label className="ms-scope-field-label" htmlFor="ms-base-task">增量复审基线（可选）</label>
                      <Select
                        id="ms-base-task"
                        size="small"
                        allowClear
                        placeholder="选择已有就绪会话（仅审查变更文件）"
                        value={baseTaskId || undefined}
                        onChange={(val) => setBaseTaskId(val ?? '')}
                        style={{ width: '100%', marginBottom: 8 }}
                        options={baseScans.map((s) => ({
                          value: s.id,
                          label: `${(s.goal || '默认审查').slice(0, 26)} (#${s.id.slice(0, 8)}${s.git_commit ? ` · ${s.git_commit.slice(0, 7)}` : ''})`,
                        }))}
                      />
                    </>
                  )}
                  <label className="ms-scope-field-label" htmlFor="ms-analyze-paths">重点分析路径</label>
                  <Input.TextArea
                    id="ms-analyze-paths"
                    aria-label="重点分析路径"
                    placeholder="每行一个相对路径（留空则分析全部，增量模式自动取变更文件）"
                    rows={2}
                    value={analyzePaths}
                    onChange={(event) => setAnalyzePaths(event.target.value)}
                  />
                  <label className="ms-scope-field-label" htmlFor="ms-deny-paths">排除读取路径</label>
                  <Input.TextArea
                    id="ms-deny-paths"
                    aria-label="排除读取路径"
                    placeholder="每行一个禁止读取的目录或文件"
                    rows={2}
                    value={denyReadPaths}
                    onChange={(event) => setDenyReadPaths(event.target.value)}
                  />
                </>
              )}
              {carryAvailable && (
                <div className="ms-budget-pop-section">
                  <Checkbox
                    checked={carryContext}
                    disabled={blocked}
                    onChange={(event) => setCarryContext(event.target.checked)}
                  >
                    带入上一轮发现
                  </Checkbox>
                  <p className="ms-scope-field-label">上一轮的候选与待核查事项作为本轮调查线索，不提供给独立复核</p>
                </div>
              )}
            </div>
          }
        >
          <button
            type="button"
            className="ms-tool-pill ms-tool-pill--text"
            aria-label="设置审查范围"
            disabled={blocked}
          >
            <AimOutlined />
            <span className="ms-tool-pill-label">范围{baseTaskId ? ' · 增量' : ''}</span>
            {((carryAvailable && carryContext) || hasSourceScope) && <span className="ms-tool-pill-flag" aria-hidden="true" />}
          </button>
        </Popover>
        <Popover
          trigger="click"
          placement="topLeft"
          arrow={false}
          content={
            <div className="ms-skill-pop">
              <p className="ms-skill-pop-title">审查技能（最多 3 个）</p>
              <Checkbox.Group
                value={selectedSkillIds}
                onChange={(values) => onSkillChange(values.map(String).slice(0, 3))}
                className="ms-skill-pop-group"
                disabled={blocked}
              >
                {skills.map((skill) => (
                  <Checkbox key={skill.id} value={skill.id} className="ms-skill-pop-item">
                    <span className="ms-skill-pop-name">{presetIcon(skill.icon_key)} {skill.title}</span>
                    <span className="ms-skill-pop-desc">{skill.description}</span>
                  </Checkbox>
                ))}
              </Checkbox.Group>
            </div>
          }
        >
          <button type="button" className="ms-tool-pill ms-tool-pill--text" aria-label="选用审查技能" disabled={blocked}>
            <ThunderboltOutlined />
            <span className="ms-tool-pill-label">技能{selectedSkillIds.length > 0 ? ` ${selectedSkillIds.length}/3` : ''}</span>
          </button>
        </Popover>
        <PromptTemplatePicker templates={promptTemplates} disabled={submitting || blocked} onInsert={(text) => {
          onPromptChange(appendPromptTemplate(prompt, text));
          textareaRef.current?.focus();
        }} />
        <ModelSwitcher />
        <span className="ms-composer-spacer" />
        {prompt.length > 0 && <ComposerCharCount count={prompt.length} />}
        {onPauseRunning && (
          <Tooltip title={pauseTooltip} placement="top">
            <button
              type="button"
              className="ms-composer-stop ms-composer-pause"
              aria-label="暂停当前审查"
              disabled={pausingRunning}
              onClick={onPauseRunning}
            >
              <PauseOutlined />
              <span>{pausingRunning ? '暂停中…' : '暂停'}</span>
            </button>
          </Tooltip>
        )}
        {onStopRunning && (
          <ComposerStopButton
            label={stopLabel}
            busyLabel={`${stopLabel}中…`}
            tooltip={stopTooltip}
            ariaLabel={`${stopLabel}当前审查`}
            disabled={stoppingRunning}
            onClick={onStopRunning}
          />
        )}
        <Tooltip title={sendDisabled ? '输入消息、选择 ZIP 或填写 Git 仓库' : (queueMode ? '加入待发送队列' : '发送')} placement="top">
          <button
            type="button"
            className="ms-composer-send"
            aria-label={queueMode ? '加入待发送队列' : '发送'}
            disabled={sendDisabled}
            onClick={() => void submit()}
          >
            {submitting ? <span className="ms-composer-send-loading" /> : <ArrowUpOutlined />}
          </button>
        </Tooltip>
      </div>
      {(localIssue || error) && (
        <Typography.Text type="danger" className="ms-composer-error" role="alert">
          {error ?? localIssue}
        </Typography.Text>
      )}
      <ComposerShortcutHint sendKey={sendKey} hint={bottomHint} />
    </div>
  );
}
