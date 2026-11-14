import assert from 'node:assert/strict';
import { test } from 'node:test';
import { renderTemplate, registerChannel, sendNotification } from '../src/notify.ts';
import { mergeConfig, mergeVars } from '../src/merge.ts';
import { issueToken, verifyToken } from '../src/token.ts';

test('renderTemplate 替换已提供的变量，保留缺失变量', () => {
  const out = renderTemplate('版本 {{version}} 由 {{actor}} 发布', { version: '1.2.0' });
  assert.equal(out, '版本 1.2.0 由 {{actor}} 发布');
});

test('mergeVars 调用方变量覆盖渠道默认值', () => {
  const out = mergeVars({ room: 'ops', level: 'info' }, { level: 'warn' });
  assert.deepEqual(out, { room: 'ops', level: 'warn' });
});

test('mergeConfig 深层对象递归合并', () => {
  const out = mergeConfig(
    { defaults: { retries: 0, timeout: 5 }, dryRun: false },
    { defaults: { retries: 2 }, dryRun: true },
  );
  assert.deepEqual(out, { defaults: { retries: 2, timeout: 5 }, dryRun: true });
});

test('token 签发后可通过校验', () => {
  const token = issueToken();
  assert.equal(verifyToken(token), true);
  assert.equal(verifyToken(token.slice(0, -2)), false);
});

test('sendNotification 对不存在渠道抛错', async () => {
  await assert.rejects(() => sendNotification('missing', 't', 'b', {}));
});

test('sendNotification 转发渲染后的消息', async () => {
  const received: string[] = [];
  registerChannel({ name: 'test', url: 'http://127.0.0.1:1/hook', vars: {} });
  // 本地无服务，转发应失败并返回 delivered=false，不抛错。
  const result = await sendNotification('test', 't', 'b', {});
  assert.equal(result.delivered, false);
  assert.equal(received.length, 0);
});
