// HTTP 路由：渠道管理与通知发送。
import type { Express } from 'express';
import { isAdminToken, issueToken, verifyToken } from './token.ts';
import {
  deleteChannel,
  listChannels,
  registerChannel,
  sendNotification,
  type Channel,
} from './notify.ts';
import { mergeConfig } from './merge.ts';

// 运行时配置，允许通过管理接口整体更新。
let runtimeConfig = {
  maxBodyKB: 64,
  dryRun: false,
  defaults: { retries: 0 },
};

export function registerRoutes(app: Express): void {
  app.post('/channels', createChannel);
  app.get('/channels', requireToken, listHandler);
  app.delete('/channels/:name', requireToken, removeChannel);
  app.post('/notify/:name', notifyHandler);
  app.post('/admin/config', requireAdmin, updateConfig);
  app.get('/admin/config', requireAdmin, (req, res) => {
    res.json(runtimeConfig);
  });
  app.post('/tokens', issueHandler);
}

// bearerToken 从 Authorization 头读取 Bearer 令牌。
function bearerToken(req: { headers: Record<string, string | string[] | undefined> }): string {
  const header = req.headers['authorization'];
  if (typeof header === 'string' && header.startsWith('Bearer ')) {
    return header.slice(7);
  }
  return '';
}

function requireToken(req: import('express').Request, res: import('express').Response, next: import('express').NextFunction): void {
  if (!verifyToken(bearerToken(req))) {
    res.status(401).json({ error: 'invalid token' });
    return;
  }
  next();
}

function requireAdmin(req: import('express').Request, res: import('express').Response, next: import('express').NextFunction): void {
  if (!isAdminToken(bearerToken(req))) {
    res.status(403).json({ error: 'admin only' });
    return;
  }
  next();
}

function createChannel(req: import('express').Request, res: import('express').Response): void {
  const { name, url, vars, retries } = req.body as Partial<Channel>;
  if (typeof name !== 'string' || typeof url !== 'string' || !name || !url) {
    res.status(400).json({ error: 'name and url are required' });
    return;
  }
  registerChannel({ name, url, vars: vars ?? {}, retries });
  res.status(201).json({ name });
}

function listHandler(_req: import('express').Request, res: import('express').Response): void {
  res.json(listChannels());
}

function removeChannel(req: import('express').Request, res: import('express').Response): void {
  const ok = deleteChannel(req.params.name);
  res.status(ok ? 204 : 404).end();
}

async function notifyHandler(req: import('express').Request, res: import('express').Response): Promise<void> {
  const { title, body, vars } = req.body ?? {};
  if (typeof title !== 'string' || typeof body !== 'string') {
    res.status(400).json({ error: 'title and body are required' });
    return;
  }
  const result = await sendNotification(req.params.name, title, body, vars ?? {});
  if (!result.delivered) {
    res.status(502).json({ error: 'deliver failed', upstream: result.status });
    return;
  }
  res.json(result);
}

function updateConfig(req: import('express').Request, res: import('express').Response): void {
  runtimeConfig = mergeConfig(runtimeConfig, req.body ?? {});
  res.json(runtimeConfig);
}

function issueHandler(_req: import('express').Request, res: import('express').Response): void {
  res.json({ token: issueToken() });
}
