export async function dispatch(targetUrl: string) {
  // ruleid: minisca.ts.cwe918-dynamic-fetch
  const r1 = await fetch(targetUrl, { method: 'POST' });
  // ok: minisca.ts.cwe918-dynamic-fetch
  const r2 = await fetch('https://example.com/health');
  return [r1, r2];
}

// ruleid: minisca.ts.cwe798-env-default-secret
const apiSecret = process.env.NOTIFY_SECRET ?? 'dev-secret';
// ok: minisca.ts.cwe798-env-default-secret
const appPort = process.env.PORT ?? '8080';
export { apiSecret, appPort };
