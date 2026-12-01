import { type ComponentRef, useEffect, useRef, useState, type DragEvent, type KeyboardEvent } from 'react';
import { App as AntApp, Checkbox, Input, Popover, Tooltip, Typography } from 'antd';
import {
  AimOutlined,
  ArrowUpOutlined,
  CloseOutlined,
  FileZipOutlined,
  PauseOutlined,
  ThunderboltOutlined,
  UploadOutlined,
} from '@ant-design/icons';
import { ApiError, createScan, type RunBudgetOption, type Skill } from '../api';
import { ModelSwitcher } from './ModelSwitcher';
import { presetIcon } from '../presets';
import type { SendKey } from './SettingsPanel';

const maxZipBytes = 100 * 1024 * 1024;
const budgetCallsStorageKey = 'ms-budget-max-calls';
const budgetTokensStorageKey = 'ms-budget-max-tokens-v2';

function readSavedBudget(key: string, fallback: string): string {
  try {
    const val = localStorage.getItem(key);
    return val === null ? fallback : val;
  } catch {
    return fallback;
  }
}

function parseBudgetInt(raw: string, max: number): number {
  const n = Number.parseInt(raw.trim(), 10);
  if (!Number.isFinite(n) || n <= 0) return 0;
  return Math.min(max, n);
}

const scopeTemplates = [
  {
    key: 'focus-auth',
    label: '重点查认证与越权',
    desc: '检查登录认证、会话校验和权限控制',
    snippet: '重点检查身份认证、权限校验与越权访问风险。',
  },
  {
    key: 'trace-sink',
    label: '追踪跨文件数据流',
    desc: '从入口参数追踪到文件、命令或数据库调用',
    snippet: '重点追踪外部输入到文件、命令或数据库操作的跨文件调用链与现有防护。',
  },
];

interface ComposerProps {
  skills: Skill[];
  selectedSkillIds: string[];
  onSkillChange: (ids: string[]) => void;
  prompt: string;
  onPromptChange: (value: string) => void;
  onSubmitted: (scanId: string) => void;
  /** 会话内的后续提交：以文本为补充重点发起一次新的审查；carryContext 为真时带入上一轮发现。 */
  onFollowUp?: (focus: string, skillIds: string[], budget?: RunBudgetOption, carryContext?: boolean) => Promise<void>;
  /** 会话内已有已完成的前序运行时，范围弹层提供「带入上一轮发现」开关。 */
  carryAvailable?: boolean;
  onAttachmentChange?: (hasFile: boolean) => void;
  /** 范围草稿（分析对象/禁止读取）出现或清空时通知上层：样例快捷入口不支持自定义范围，需据此禁用。 */
  onScopeDraftChange?: (hasScope: boolean) => void;
  /** 预算额度变化时通知上层：样例快捷入口与 ZIP 提交使用同一预算。 */
  onBudgetChange?: (budget: RunBudgetOption) => void;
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
  /** 从待发送队列填回编辑时，恢复原条目的预算上限与「带入上一轮发现」选项。 */
  restoreOptions?: { seq: number; budget?: RunBudgetOption; carryContext?: boolean } | null;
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
  selectedSkillIds,
  onSkillChange,
  prompt,
  onPromptChange,
  onSubmitted,
  onFollowUp,
  carryAvailable = false,
  onAttachmentChange,
  onScopeDraftChange,
  onBudgetChange,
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
  const [file, setFile] = useState<File | null>(null);
  const [submitting, setSubmitting] = useState(false);
  const [dragging, setDragging] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [scopePopOpen, setScopePopOpen] = useState(false);
  const [analyzePaths, setAnalyzePaths] = useState('');
  const [denyReadPaths, setDenyReadPaths] = useState('');
  const [maxCallsRaw, setMaxCallsRaw] = useState(() => readSavedBudget(budgetCallsStorageKey, '12'));
  const [maxTokensRaw, setMaxTokensRaw] = useState(() => readSavedBudget(budgetTokensStorageKey, ''));
  const [carryContext, setCarryContext] = useState(false);
  const fileInput = useRef<HTMLInputElement>(null);
  const textareaRef = useRef<ComponentRef<typeof Input.TextArea>>(null);

  useEffect(() => {
    try {
      localStorage.setItem(budgetCallsStorageKey, maxCallsRaw);
      localStorage.setItem(budgetTokensStorageKey, maxTokensRaw);
    } catch {
      // 隐私模式下忽略 localStorage 写入失败。
    }
  }, [maxCallsRaw, maxTokensRaw]);

  const budgetOption: RunBudgetOption = {
    maxCalls: parseBudgetInt(maxCallsRaw, 500),
    maxTokens: parseBudgetInt(maxTokensRaw, 10_000_000),
  };
  const hasBudgetCap = Boolean((budgetOption.maxCalls ?? 0) > 0 || (budgetOption.maxTokens ?? 0) > 0);

  // 幂等键与提交内容绑定：相同内容重试复用原键（网络未知结果可取回原任务），
  // 失败后修改 ZIP 或需求再发送属于新的明确提交，使用新键，避免 409 死锁。
  const idemKey = useRef(crypto.randomUUID());
  const lastSignature = useRef<string | null>(null);

  useEffect(() => {
    if (focusSignal > 0) {
      textareaRef.current?.focus();
    }
  }, [focusSignal]);

  useEffect(() => {
    if (!restoreOptions || restoreOptions.seq <= 0) return;
    if (restoreOptions.budget !== undefined) {
      const calls = restoreOptions.budget.maxCalls ?? 0;
      const tokens = restoreOptions.budget.maxTokens ?? 0;
      setMaxCallsRaw(calls > 0 ? String(calls) : '0');
      setMaxTokensRaw(tokens > 0 ? String(tokens) : '0');
    }
    if (restoreOptions.carryContext !== undefined) {
      setCarryContext(restoreOptions.carryContext);
    }
  }, [restoreOptions]);

  const hasSourceScope = Boolean(analyzePaths.trim() || denyReadPaths.trim());
  useEffect(() => {
    onScopeDraftChange?.(hasSourceScope);
  }, [hasSourceScope, onScopeDraftChange]);

  const budgetCalls = budgetOption.maxCalls ?? 0;
  const budgetTokens = budgetOption.maxTokens ?? 0;
  useEffect(() => {
    onBudgetChange?.(budgetOption);
    // 仅在额度数值变化时通知，避免对象每次渲染都触发上层保存。
  }, [budgetCalls, budgetTokens, onBudgetChange]);

  const invalidType = file !== null && !file.name.toLowerCase().endsWith('.zip');
  const oversize = file !== null && file.size > maxZipBytes;
  const localIssue = invalidType ? '只支持 ZIP 压缩包' : oversize ? '文件超过 100 MiB 上限' : null;
  const blocked = Boolean(blockedReason) || locked;
  const sendDisabled = submitting || localIssue !== null || blocked
    || (allowAttachment ? (!file && (hasSourceScope || !onTextSubmit || !prompt.trim())) : !prompt.trim());
  const bottomHint = blockedReason ?? (hasSourceScope ? '已设置目录范围，上传 ZIP 时生效'
    : allowAttachment ? '支持 .zip（100 MiB 以内），默认审查全部代码' : '');

  const selectedSkills = skills.filter((s) => selectedSkillIds.includes(s.id));

  const chooseFile = (selected: File | null) => {
    setFile(selected);
    onAttachmentChange?.(selected !== null);
    setError(null);
  };

  const insertScopeTemplate = (snippet: string) => {
    const trimmed = prompt.trimEnd();
    const next = trimmed ? `${trimmed}\n${snippet}` : snippet;
    onPromptChange(next);
    setScopePopOpen(false);
    textareaRef.current?.focus();
  };

  const submit = async () => {
    if (sendDisabled) return;
    if (!allowAttachment) {
      const focus = prompt.trim();
      if (!focus || !onFollowUp) return;
      setSubmitting(true);
      setError(null);
      try {
        await onFollowUp(focus, selectedSkillIds, budgetOption, carryAvailable && carryContext);
        onPromptChange('');
      } catch (err) {
        setError(err instanceof ApiError ? err.message : '发起审查失败，请重试');
      } finally {
        setSubmitting(false);
      }
      return;
    }
    const zip = file;
    // 无附件的纯文本发送：附件驱动的模式二分——直接开始通用对话。
    if (!zip) {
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
      return;
    }
    setSubmitting(true);
    setError(null);
    const signature = JSON.stringify([zip.name, zip.size, zip.lastModified, prompt, selectedSkillIds, analyzePaths, denyReadPaths, budgetCalls, budgetTokens]);
    if (lastSignature.current !== signature) {
      idemKey.current = crypto.randomUUID();
      lastSignature.current = signature;
    }
    try {
      const toPaths = (value: string) => value.split('\n').map((path) => path.trim()).filter(Boolean);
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
        budgetOption,
      );
      message.success('已提交，源码导入中');
      setFile(null);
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
      {file !== null && (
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
        placeholder={allowAttachment
          ? '输入审查重点，或拖入 ZIP 代码包开始分析…'
          : queueMode
            ? '当前正在审查，输入内容将加入待发送队列（本轮结束后自动执行）…'
            : '输入补充审查重点（例如：重点查某个接口或确认已有防护）…'}
        aria-label="审查需求输入框"
        className="ms-composer-area"
      />
      <div className="ms-composer-toolbar">
        {allowAttachment && (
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
        )}
        <Popover
          trigger="click"
          placement="topLeft"
          arrow={false}
          open={scopePopOpen}
          onOpenChange={setScopePopOpen}
          content={
            <div className="ms-scope-pop">
              <p className="ms-skill-pop-title">审查范围与重点</p>
              {allowAttachment && (
                <>
                  <label className="ms-scope-field-label" htmlFor="ms-analyze-paths">重点分析路径</label>
                  <Input.TextArea
                    id="ms-analyze-paths"
                    aria-label="重点分析路径"
                    placeholder="每行一个相对路径（留空则分析全部）"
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
              <div className="ms-budget-pop-section">
                <p className="ms-scope-field-label">单次预算提醒（超限暂停询问，留空或 0 不限）</p>
                <div className="ms-budget-grid">
                  <label className="ms-budget-field">
                    <span>调用上限</span>
                    <Input
                      type="number"
                      min={0}
                      max={500}
                      size="small"
                      placeholder="不限"
                      value={maxCallsRaw}
                      onChange={(event) => setMaxCallsRaw(event.target.value)}
                    />
                  </label>
                  <label className="ms-budget-field">
                    <span>Token 上限</span>
                    <Input
                      type="number"
                      min={0}
                      max={10000000}
                      step={10000}
                      size="small"
                      placeholder="不限"
                      value={maxTokensRaw}
                      onChange={(event) => setMaxTokensRaw(event.target.value)}
                    />
                  </label>
                </div>
              </div>
              <div className="ms-scope-pop-list">
                {scopeTemplates.map((tpl) => (
                  <button
                    key={tpl.key}
                    type="button"
                    className="ms-scope-pop-item"
                    onClick={() => insertScopeTemplate(tpl.snippet)}
                  >
                    <span className="ms-skill-pop-name">{tpl.label}</span>
                    <span className="ms-skill-pop-desc">{tpl.desc}</span>
                  </button>
                ))}
              </div>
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
            <span className="ms-tool-pill-label">范围{hasBudgetCap ? ` · ${budgetOption.maxCalls || '∞'}次` : ''}</span>
            {carryAvailable && carryContext && <span className="ms-tool-pill-flag" aria-hidden="true" />}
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
        <ModelSwitcher />
        <span className="ms-composer-spacer" />
        {prompt.length > 0 && (
          <span className="ms-char-count ms-mono" aria-label={`已输入 ${prompt.length} 字`}>{prompt.length} 字</span>
        )}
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
          <Tooltip title={stopTooltip} placement="top">
            <button
              type="button"
              className="ms-composer-stop"
              aria-label={`${stopLabel}当前审查`}
              disabled={stoppingRunning}
              onClick={onStopRunning}
            >
              <span className="ms-composer-stop-sq" aria-hidden="true" />
              <span>{stoppingRunning ? `${stopLabel}中…` : stopLabel}</span>
            </button>
          </Tooltip>
        )}
        <Tooltip title={sendDisabled ? '输入消息或选择 ZIP' : (queueMode ? '加入待发送队列' : '发送')} placement="top">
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
      <div className="ms-composer-bottom">
        {sendKey === 'enter' ? 'Enter 发送 · Shift + Enter 换行' : 'Ctrl / ⌘ + Enter 发送 · Enter 换行'}
        {bottomHint ? ` · ${bottomHint}` : ''}
      </div>
    </div>
  );
}
