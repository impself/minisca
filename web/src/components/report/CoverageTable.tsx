import type { CoverageFile } from '../../api';
import { formatRanges } from '../../format';
import { coverageRoleLabel, coverageStatusView } from '../../status';
import { StatusChip } from '../StatusChip';

// CoverageTable 逐文件覆盖状态表。
export function CoverageTable({ files }: { files: CoverageFile[] }) {
  return (
    <details className="ms-coverage-details">
      <summary className="ms-coverage-details-summary">
        逐文件阅读记录（{files.length} 个文件）
      </summary>
      <div className="ms-detail-panel">
        <table className="ms-detail-table">
          <thead>
            <tr><th>文件</th><th>用途</th><th>状态</th><th>已读区间</th><th>行数</th></tr>
          </thead>
          <tbody>
            {files.map((file) => {
              const state = coverageStatusView(file);
              return (
                <tr key={file.path}>
                  <td className="ms-mono ms-detail-ellipsis" title={file.path}>{file.path}</td>
                  <td>{coverageRoleLabel[file.role] ?? file.role}</td>
                  <td><StatusChip view={state} /></td>
                  <td className="ms-mono">{formatRanges(file.ranges) || '—'}</td>
                  <td className="ms-mono">{file.total_lines > 0 ? `${file.read_lines}/${file.total_lines}` : '—'}</td>
                </tr>
              );
            })}
          </tbody>
        </table>
      </div>
    </details>
  );
}
