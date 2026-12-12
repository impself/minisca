import { useRef, useState } from 'react';
import { App as AntApp, Button, Input, Popover, Segmented, Typography } from 'antd';
import { BranchesOutlined, CloseOutlined, FileZipOutlined, SyncOutlined, UploadOutlined } from '@ant-design/icons';
import { ApiError, createGitScan, createScan, type ScanDetail } from '../api';
import { useSubmissionKey } from '../hooks/useSubmissionKey';
import { localIssueOf, maxZipBytes } from './Composer';

type SourceMode = 'zip' | 'git';

interface RescanPanelProps {
  scan: ScanDetail;
  /** 新版本任务已创建：由上层切换到新会话，当前会话保持原样。 */
  onSubmitted: (scanId: string) => void;
}

// RescanPanel 以当前会话为基线发起增量复审。新版本进入新会话而不是在本会话内
// 追加运行：已提交源码绑定不可变代码包。
export function RescanPanel({ scan, onSubmitted }: RescanPanelProps) {
  const { message } = AntApp.useApp();
  const [open, setOpen] = useState(false);
  const [sourceMode, setSourceMode] = useState<SourceMode>(() => (scan.source_kind === 'git' ? 'git' : 'zip'));
  const [file, setFile] = useState<File | null>(null);
  const [gitUrl, setGitUrl] = useState(scan.git_url ?? '');
  const [gitRef, setGitRef] = useState(scan.git_ref ?? '');
  const [note, setNote] = useState('');
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const fileInput = useRef<HTMLInputElement>(null);
  const { followUpIdemKey, followUpSignature } = useSubmissionKey();

  const trimmedGitUrl = gitUrl.trim();
  const isZip = sourceMode === 'zip';
  const invalidGitUrl = !isZip && trimmedGitUrl !== '' && !/^https?:\/\/\S+$/i.test(trimmedGitUrl);
  const localIssue = localIssueOf(
    invalidGitUrl,
    isZip && file !== null && !file.name.toLowerCase().endsWith('.zip'),
    isZip && file !== null && file.size > maxZipBytes,
  );
  const hasSource = isZip ? file !== null : trimmedGitUrl !== '';

  const submit = async () => {
    const archive = file;
    if (submitting || localIssue) return;
    setSubmitting(true);
    setError(null);
    const prompt = note.trim();
    const ref = gitRef.trim();
    // 同一内容的重复提交复用同一幂等键；内容变化时换新键（与 Composer 的提交签名同形）。
    const signature = JSON.stringify([scan.id, sourceMode, archive?.name, archive?.size, archive?.lastModified, trimmedGitUrl, ref, prompt]);
    if (followUpSignature.current !== signature) {
      followUpIdemKey.current = crypto.randomUUID();
      followUpSignature.current = signature;
    }
    try {
      // 复审会话沿用基线所在项目，同一条复审链不会被拆到不同分组。
      const projectId = scan.project_id;
      const idempotencyKey = followUpIdemKey.current;
      let scanId: string;
      if (sourceMode === 'git') {
        scanId = (await createGitScan({
          gitUrl: trimmedGitUrl,
          ref: ref || undefined,
          prompt,
          idempotencyKey,
          projectId,
          baseTaskId: scan.id,
        })).scanId;
      } else if (archive) {
        scanId = (await createScan(archive, prompt, idempotencyKey, [], projectId, undefined, scan.id)).scanId;
      } else {
        return;
      }
      followUpSignature.current = null;
      message.success('已提交，正在准备新版本代码');
      onSubmitted(scanId);
    } catch (err) {
      setError(err instanceof ApiError ? err.message : '提交失败，请重试');
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <Popover
      trigger="click"
      placement="bottomRight"
      arrow={false}
      open={open}
      onOpenChange={(next) => {
        if (!submitting) setOpen(next);
      }}
      content={
        <div className="ms-rescan-pop">
          <p className="ms-skill-pop-title">复审新版本</p>
          <div className="ms-rescan-base">
            <span className="ms-label">基线</span>
            <span className="ms-rescan-base-name">{scan.goal.trim() || '全面安全审查'}</span>
            <span className="ms-mono ms-rescan-base-id">#{scan.id.slice(0, 8)}</span>
          </div>
          <Segmented
            block
            size="small"
            value={sourceMode}
            disabled={submitting}
            onChange={(value) => {
              setSourceMode(value as SourceMode);
              setError(null);
            }}
            options={[
              { label: 'ZIP 代码包', value: 'zip', icon: <FileZipOutlined /> },
              { label: 'Git 仓库', value: 'git', icon: <BranchesOutlined /> },
            ]}
          />
          <div className="ms-rescan-source">
            {isZip ? (
              file === null ? (
                <button
                  type="button"
                  className="ms-tool-pill ms-tool-pill--text"
                  disabled={submitting}
                  onClick={() => fileInput.current?.click()}
                >
                  <UploadOutlined />
                  <span className="ms-tool-pill-label">选择 ZIP 代码包</span>
                  <input
                    ref={fileInput}
                    type="file"
                    accept=".zip"
                    hidden
                    onChange={(event) => {
                      setFile(event.target.files?.[0] ?? null);
                      event.target.value = '';
                      setError(null);
                    }}
                  />
                </button>
              ) : (
                <div className="ms-rescan-file" aria-label={`已选择压缩包 ${file.name}`}>
                  <span className="ms-composer-file-icon"><FileZipOutlined /></span>
                  <span className="ms-composer-file-body">
                    <span className="ms-composer-file-name">{file.name}</span>
                    <span className="ms-composer-file-meta ms-mono">
                      {Math.max(1, Math.round(file.size / 1024))} KB{localIssue ? ` · ${localIssue}` : ''}
                    </span>
                  </span>
                  <button
                    type="button"
                    className="ms-composer-file-remove"
                    aria-label={`移除 ${file.name}`}
                    disabled={submitting}
                    onClick={() => setFile(null)}
                  >
                    <CloseOutlined />
                  </button>
                </div>
              )
            ) : (
              <div className="ms-rescan-git" role="region" aria-label="Git 仓库">
                <span className="ms-composer-file-icon"><BranchesOutlined /></span>
                <Input
                  size="small"
                  className="ms-composer-git-url"
                  aria-label="Git 仓库 URL"
                  placeholder="https://example.com/org/repo.git"
                  value={gitUrl}
                  disabled={submitting}
                  onChange={(event) => {
                    setGitUrl(event.target.value);
                    setError(null);
                  }}
                />
                <Input
                  size="small"
                  className="ms-composer-git-ref"
                  aria-label="Git 分支或提交"
                  placeholder="分支或提交（可不填）"
                  value={gitRef}
                  disabled={submitting}
                  onChange={(event) => setGitRef(event.target.value)}
                />
              </div>
            )}
          </div>
          <Input
            size="small"
            aria-label="复审备注（可选）"
            placeholder="备注：这次改了什么（可选）"
            value={note}
            disabled={submitting}
            onChange={(event) => setNote(event.target.value)}
          />
          <p className="ms-scope-field-label">只审查相对基线有改动的文件，未改动文件不重新检查。</p>
          {(error || localIssue) && (
            <Typography.Text type="danger" className="ms-rescan-error" role="alert">
              {error ?? localIssue}
            </Typography.Text>
          )}
          <div className="ms-rescan-actions">
            <Button size="small" disabled={submitting} onClick={() => setOpen(false)}>
              取消
            </Button>
            <Button
              size="small"
              type="primary"
              loading={submitting}
              disabled={!hasSource || Boolean(localIssue)}
              onClick={() => void submit()}
            >
              开始复审
            </Button>
          </div>
        </div>
      }
    >
      <Button size="small" className="ms-rescan-btn" icon={<SyncOutlined />} aria-expanded={open}>
        复审新版本
      </Button>
    </Popover>
  );
}
