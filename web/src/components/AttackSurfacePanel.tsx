import { Button } from 'antd';
import type { AttackSurfaceEntry, AttackSurfaceInventory, AttackSurfaceLocation } from '../api';
import { entrypointCoverageView } from '../status';
import { StatusChip } from './StatusChip';

const entrypointKindLabels: Record<string, string> = {
  http_route: 'HTTP 路由',
  http_handler: 'HTTP 处理函数',
  http_mount: '路由挂载',
  http_path_prefix: 'HTTP 路径前缀',
  cli_entry: '命令行入口',
  cli_command: '命令行子命令',
};

const incompleteReasonLabels: Record<string, string> = {
  denied_files: '部分文件禁止读取',
  dynamic_registration: '存在动态注册',
  parse_error: '部分源码解析失败',
  truncated: '清单或线索达到上限',
  unsupported_files: '包含未支持的源码',
};

function sourceLocationText({ path, start, end }: AttackSurfaceLocation): string {
  return `${path}:${start}${end === start ? '' : `–${end}`}`;
}

export function entrypointFollowUp(entry: AttackSurfaceEntry): string {
  return `请补充核查入口 ${entry.id}（${sourceLocationText(entry)}）。只读检查注册位置与访问控制，引用相关源码，并说明尚缺的证据。不要执行受审程序或生成攻击载荷。`;
}

export function AttackSurfacePanel({ inventory, onInspect, onPrefillFollowUp }: {
  inventory: AttackSurfaceInventory;
  onInspect: (target: AttackSurfaceLocation) => void;
  onPrefillFollowUp?: (text: string) => void;
}) {
  const summary = inventory.gap_summary;
  return (
    <details className="ms-coverage-details ms-entrypoint-panel">
      <summary className="ms-coverage-details-summary">
        攻击面清单（{inventory.entrypoints.length} 条）
      </summary>
      <div className="ms-detail-panel">
        <p className="ms-entrypoint-summary">
          有结论 {summary.covered} · 已读待核对 {summary.read_unconcluded} · 未读 {summary.unread}
        </p>
        {!inventory.complete && (
          <p className="ms-entrypoint-notice">
            清单不完整：{inventory.incomplete_reasons.map((reason) => incompleteReasonLabels[reason] ?? reason).join('、')}
          </p>
        )}
        {inventory.entrypoints.length === 0 && <p className="ms-entrypoint-summary">本次未识别到静态入口。</p>}
        <ul className="ms-entrypoint-list" aria-label="识别出的入口">
          {inventory.entrypoints.map((entry) => {
            const kind = entrypointKindLabels[entry.kind] ?? entry.kind;
            const route = [entry.method === 'ANY' ? '未限定方法' : entry.method, entry.route].filter(Boolean).join(' ');
            const location = sourceLocationText(entry);
            return (
              <li key={entry.id} className="ms-entrypoint-row">
                <div className="ms-entrypoint-main">
                  <div className="ms-entrypoint-label">
                    <span className="ms-mono">{entry.id}</span>
                    <span>{kind}</span>
                    {entry.role === 'auxiliary' && <span>辅助取证</span>}
                  </div>
                  {route && <code className="ms-mono">{route}</code>}
                  {entry.handler_symbol && <span>处理函数：<code className="ms-mono">{entry.handler_symbol}</code></span>}
                  {entry.auth_hints.length > 0 && <span>鉴权线索：{entry.auth_hints.join('、')}</span>}
                  {entry.param_hints.length > 0 && <span>参数：{entry.param_hints.join('、')}</span>}
                  <Button
                    className="ms-entrypoint-source ms-mono"
                    type="link"
                    size="small"
                    onClick={() => onInspect(entry)}
                    aria-label={`查看 ${entry.id} 源码 ${location}`}
                  >
                    {location}
                  </Button>
                </div>
                <div className="ms-entrypoint-actions">
                  <StatusChip view={entrypointCoverageView[entry.coverage_status]} />
                  {entry.role === 'primary' && entry.coverage_status !== 'covered' && onPrefillFollowUp && (
                    <Button size="small" onClick={() => onPrefillFollowUp(entrypointFollowUp(entry))}
                      aria-label={`补充分析 ${entry.id}`}>
                      补充分析
                    </Button>
                  )}
                </div>
              </li>
            );
          })}
        </ul>
        {inventory.dynamic_notes.length > 0 && (
          <div className="ms-entrypoint-dynamic">
            <p className="ms-entrypoint-summary">动态注册位置</p>
            <ul className="ms-entrypoint-list" aria-label="动态注册位置">
              {inventory.dynamic_notes.map((note, index) => (
                <li key={`${note.path}:${note.start}:${index}`} className="ms-entrypoint-row">
                  <Button type="link" size="small" className="ms-entrypoint-source ms-mono" onClick={() => onInspect(note)}>
                    {sourceLocationText(note)}
                  </Button>
                </li>
              ))}
            </ul>
          </div>
        )}
      </div>
    </details>
  );
}
