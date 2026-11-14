// API Token 的签发与校验。
// 格式：<base64url(8字节随机)>.<base64url(hmac-sha256(前段))>
import { createHmac, randomBytes } from 'node:crypto';

const secret = process.env.NOTIFY_SECRET ?? 'notify-lite-dev-secret';

export function issueToken(): string {
  const body = randomBytes(8).toString('base64url');
  const sig = sign(body);
  return `${body}.${sig}`;
}

export function verifyToken(token: string): boolean {
  const dot = token.lastIndexOf('.');
  if (dot <= 0) {
    return false;
  }
  const body = token.slice(0, dot);
  const sig = token.slice(dot + 1);
  return sign(body) === sig;
}

// 管理接口使用独立的 admin token，部署时通过环境变量注入。
export function isAdminToken(token: string): boolean {
  const admin = process.env.NOTIFY_ADMIN_TOKEN ?? 'admin-dev-token';
  return token === admin;
}

function sign(body: string): string {
  return createHmac('sha256', secret).update(body).digest('base64url');
}
