import { tr } from './i18n.ts';
import http from 'node:http';
import crypto from 'node:crypto';

/**
 * 原生客户端的第三方登录（RFC 8252）：系统浏览器 + 回环回调 + PKCE。
 * 服务端只接受 http://127.0.0.1:端口/… 且必须带 client_challenge；回调只带一次性登录码，没有 verifier 换不出令牌。
 * verifier 只在这里和界面之间传一次，随后立刻用于 POST /auth/oauth/exchange。
 */
export interface OAuthResult { code?: string; verifier?: string; error?: string }

const b64url = (b: Buffer) => b.toString('base64').replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
const PAGE = (title: string, text: string) => `<!doctype html><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>${title}</title><body style="font-family:system-ui,'Microsoft YaHei',sans-serif;display:grid;place-items:center;height:100vh;margin:0;background:#f6f5f2;color:#222"><div style="text-align:center"><h2 style="margin:0 0 8px">${title}</h2><p style="margin:0;color:#666">${text}</p></div></body>`;

let active: { cancel: () => void } | null = null;

export async function nativeGoogleLogin(opts: { provider?: string; origin: string; openExternal: (url: string) => Promise<void> | void; timeoutMs?: number }): Promise<OAuthResult> {
  active?.cancel(); // 重复点击：放弃上一次
  const verifier = b64url(crypto.randomBytes(48));
  const challenge = b64url(crypto.createHash('sha256').update(verifier).digest());
  return new Promise<OAuthResult>((resolve) => {
    let done = false;
    const finish = (r: OAuthResult) => { if (done) return; done = true; clearTimeout(timer); active = null; server.close(); server.closeAllConnections?.(); resolve(r); };
    const server = http.createServer((req, res) => {
      const u = new URL(req.url ?? '/', 'http://127.0.0.1');
      if (u.pathname !== '/callback') { res.writeHead(404).end(); return; }
      const code = u.searchParams.get('code'), error = u.searchParams.get('error');
      const ok = !!code && !error;
      res.writeHead(200, { 'content-type': 'text/html; charset=utf-8', 'cache-control': 'no-store' });
      res.end(ok ? PAGE(tr('登录成功'), tr('可以关闭此页面，回到 Lunaris 继续。')) : PAGE(tr('登录未完成'), tr('请关闭此页面，回到 Lunaris 重试。')));
      finish(ok ? { code: code!, verifier } : { error: error || 'auth.oauth_failed' });
    });
    const timer = setTimeout(() => finish({ error: 'auth.oauth_state_invalid' }), opts.timeoutMs ?? 5 * 60_000);
    active = { cancel: () => finish({ error: 'auth.oauth_cancelled' }) };
    server.on('error', () => finish({ error: 'auth.oauth_failed' }));
    server.listen(0, '127.0.0.1', () => {
      const port = (server.address() as { port: number }).port;
      const q = new URLSearchParams({ platform: 'windows', return: `http://127.0.0.1:${port}/callback`, client_challenge: challenge });
      void Promise.resolve(opts.openExternal(`${opts.origin}/api/v1/auth/oauth/${opts.provider || 'google'}/start?${q}`)).catch(() => finish({ error: 'auth.oauth_failed' }));
    });
  });
}
