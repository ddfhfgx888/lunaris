import { randomBytes, timingSafeEqual } from 'node:crypto';
import http from 'node:http';
import type { AddressInfo } from 'node:net';
import type { AgentTokens } from './tokens.ts';
import type { EngineDeps } from './types.ts';

/**
 * 本地转发：只监听 127.0.0.1 的随机端口。Pi 的 baseUrl 指向这里，Pi 只拿到一个一次性的本地密钥；
 * 真实的 lxa- 代理令牌始终只在主进程内存里，由这里加到发往 <服务器>/v1 的请求上，401 时自动刷新重试。
 * 好处：令牌 2 小时到期要刷新，而环境变量在进程启动后改不了；Pi 的 powershell 工具执行的命令也读不到真实令牌。
 * 只放行 POST /v1/chat/completions 和 GET /v1/models，别的一律 404。
 */
const MAX_BODY = 8 * 1024 * 1024;
const PASS_HEADERS = ['content-type', 'cache-control', 'retry-after', 'x-request-id'];

function same(a: string, b: string): boolean {
  const x = Buffer.from(a), y = Buffer.from(b);
  return x.length === y.length && timingSafeEqual(x, y);
}

export class LocalGateway {
  private server: http.Server | null = null;
  private port = 0;
  private keys = new Map<string, string>(); // 本地密钥 → chatId

  constructor(private deps: Pick<EngineDeps, 'origin' | 'fetch' | 'log'>, private tokens: Pick<AgentTokens, 'get' | 'refresh'>) {}

  async start(): Promise<void> {
    if (this.server) return;
    const s = http.createServer((req, res) => { void this.handle(req, res).catch(e => this.fail(res, 502, 'gateway.error', String((e as Error)?.message ?? e))); });
    await new Promise<void>((resolve, reject) => { s.once('error', reject); s.listen(0, '127.0.0.1', () => resolve()); });
    this.server = s;
    this.port = (s.address() as AddressInfo).port;
  }

  async stop(): Promise<void> {
    const s = this.server; this.server = null; this.keys.clear();
    if (s) { s.closeAllConnections?.(); await new Promise<void>(r => s.close(() => r())); }
  }

  /** 给一个会话分配本地密钥；返回 Pi 要用的 baseUrl（含 /v1）和密钥。 */
  register(chatId: string): { baseUrl: string; key: string } {
    for (const [k, v] of this.keys) if (v === chatId) this.keys.delete(k);
    const key = 'lxl-' + randomBytes(24).toString('hex');
    this.keys.set(key, chatId);
    return { baseUrl: `http://127.0.0.1:${this.port}/v1`, key };
  }

  unregister(chatId: string) { for (const [k, v] of this.keys) if (v === chatId) this.keys.delete(k); }

  private chatOf(req: http.IncomingMessage): string | null {
    const m = /^Bearer (.+)$/.exec(String(req.headers.authorization ?? ''));
    if (!m) return null;
    for (const [k, v] of this.keys) if (same(k, m[1])) return v;
    return null;
  }

  private fail(res: http.ServerResponse, status: number, code: string, message: string) {
    if (res.headersSent) { res.destroy(); return; }
    res.writeHead(status, { 'Content-Type': 'application/json' });
    res.end(JSON.stringify({ error: { message, code, type: 'lunaris_gateway' } }));
  }

  private async handle(req: http.IncomingMessage, res: http.ServerResponse) {
    const chatId = this.chatOf(req);
    if (!chatId) return this.fail(res, 401, 'gateway.unauthorized', '无效的本地密钥');
    const path = new URL(req.url ?? '/', 'http://x').pathname;
    const method = req.method ?? 'GET';
    const ok = (method === 'POST' && path === '/v1/chat/completions') || (method === 'GET' && path === '/v1/models');
    if (!ok) return this.fail(res, 404, 'gateway.not_allowed', '只允许 POST /v1/chat/completions 和 GET /v1/models');

    const chunks: Buffer[] = []; let size = 0;
    for await (const c of req) { size += (c as Buffer).length; if (size > MAX_BODY) return this.fail(res, 413, 'gateway.too_large', '请求太大'); chunks.push(c as Buffer); }
    const body = chunks.length ? Buffer.concat(chunks) : undefined;

    const ac = new AbortController();
    res.on('close', () => { if (!res.writableEnded) ac.abort(); }); // Pi 断开 / 被中止：同时中止对上游的请求
    const url = this.deps.origin().replace(/\/+$/, '') + path;
    const send = async (token: string) => this.deps.fetch(url, {
      method, signal: ac.signal, body: body as unknown as BodyInit | undefined,
      headers: { Authorization: `Bearer ${token}`, ...(req.headers['content-type'] ? { 'Content-Type': String(req.headers['content-type']) } : {}), Accept: String(req.headers.accept ?? '*/*') },
    });
    const sleep = (ms: number) => new Promise<void>(resolve => {
      if (ac.signal.aborted) return resolve();
      const t = setTimeout(resolve, ms);
      ac.signal.addEventListener('abort', () => { clearTimeout(t); resolve(); }, { once: true });
    });

    let up: Response;
    let cachedBody: Buffer | null = null;
    try {
      let tok = await this.tokens.get(chatId);
      up = await send(tok);
      if (up.status === 401) {
        await up.body?.cancel().catch(() => {});
        tok = await this.tokens.refresh(chatId);
        up = await send(tok);
      }
      // 并发 Pi 子线程可能触发上游短时在途额度预占（402 in-flight）或限流（429/503）：退避短等后自动重试最多 2 次
      if (method === 'POST' && path === '/v1/chat/completions') {
        for (let attempt = 0; attempt < 2 && !ac.signal.aborted; attempt++) {
          if (up.status !== 402 && up.status !== 429 && up.status !== 503) break;
          const raw = Buffer.from(await up.arrayBuffer().catch(() => new ArrayBuffer(0)));
          cachedBody = raw;
          const txt = raw.toString('utf8');
          if (up.status === 402 && !/in-flight|settle|concurrent/i.test(txt)) break;
          const retryAfter = Number(up.headers.get('retry-after'));
          const delayMs = Number.isFinite(retryAfter) && retryAfter > 0 && retryAfter <= 10
            ? retryAfter * 1000
            : (attempt === 0 ? 2500 : 5000) + Math.floor(Math.random() * 600);
          await sleep(delayMs);
          if (ac.signal.aborted) return;
          cachedBody = null;
          up = await send(tok);
          if (up.status === 401) {
            await up.body?.cancel().catch(() => {});
            tok = await this.tokens.refresh(chatId);
            up = await send(tok);
          }
        }
      }
    } catch (e) {
      if (ac.signal.aborted) return;
      return this.fail(res, 502, 'gateway.upstream', `无法连接 Lunaris 服务器：${(e as Error).message}`);
    }
    const h: Record<string, string> = {};
    for (const k of PASS_HEADERS) { const v = up.headers.get(k); if (v) h[k] = v; }
    res.writeHead(up.status, h);
    if (cachedBody !== null) {
      res.end(cachedBody);
      return;
    }
    if (!up.body) return void res.end();
    const reader = up.body.getReader();
    try {
      for (;;) {
        const { value, done } = await reader.read();
        if (done) break;
        if (!res.write(value)) await new Promise<void>(r => res.once('drain', () => r()));
      }
    } catch { /* 被中止 */ }
    res.end();
  }
}
