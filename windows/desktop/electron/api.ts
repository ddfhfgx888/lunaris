import { tr } from './i18n.ts';

export interface Tokens { accessToken: string; refreshToken: string }

/** 主进程提供的外部能力（测试里换成假的） */
export interface ApiDeps {
  /** 直接访问服务器：必须绕过自定义协议处理，否则会被 registerOrigin 拦回来，形成死循环 */
  fetch(url: string, init: RequestInit): Promise<Response>;
  loadTokens(server: string): Tokens | null;
  saveTokens(server: string, t: Tokens | null): void;
  /** 其它已保存账号的刷新令牌（用户 ID → 刷新令牌），和当前账号的令牌一样加密保存 */
  loadAccounts(server: string): Record<string, string>;
  saveAccounts(server: string, a: Record<string, string>): void;
  /** 界面的账号列表里有没有这个账号：有则切走 / 登出后保留它的刷新令牌，没有则吊销 */
  isListed(userId: string): boolean;
}

/** 路径是 /api/v1 之后的部分（含查询串）；body 是请求体的原始字节（表单上传的 multipart 边界在 content-type 头里原样保留）。 */
export interface FetchRequest { method: string; path: string; headers: Record<string, string>; body?: Uint8Array }

export interface FetchSink {
  head(status: number, headers: Record<string, string>): void;
  chunk(data: Uint8Array): void;
  end(): void;
}

const hasAccess = (v: unknown): v is Tokens => !!v && typeof v === 'object' && typeof (v as Tokens).accessToken === 'string' && typeof (v as Tokens).refreshToken === 'string';

// ---------- 交给界面的占位令牌 ----------
// 真实令牌只留在主进程。界面拿到的“访问令牌”只有用户 ID（区分本机账号用），“刷新令牌”是指向某个账号的代号，离开主进程没有任何用处。
const HANDLE = 'desktop:';
export const pageTokens = (userId: string): Tokens => ({
  accessToken: `desktop.${Buffer.from(JSON.stringify({ uid: userId })).toString('base64url')}.-`,
  refreshToken: HANDLE + userId,
});
export function tokenUserId(accessToken: string): string {
  try { return String(JSON.parse(Buffer.from(accessToken.split('.')[1], 'base64url').toString('utf8')).uid ?? ''); } catch { return ''; }
}

const json = (sink: FetchSink, status: number, data: unknown) => {
  sink.head(status, { 'content-type': 'application/json' });
  sink.chunk(new TextEncoder().encode(JSON.stringify(data)));
  sink.end();
};
const parse = (b: Uint8Array | undefined): any => { try { return b ? JSON.parse(new TextDecoder().decode(b)) : null; } catch { return null; } };

/**
 * 主进程里的后端代理：界面包（@lunaris/ui）的所有 API 请求都经这里转发。
 * 令牌由这里唯一保管（系统凭据加密保存）并负责刷新；界面里的令牌只是占位。这样刷新令牌不会被两边同时轮换。
 * 请求不受 CORS 限制，并遵循系统代理设置。调用方要先确认请求来自主界面（见 pageGuard.ts）。
 */
export class Api {
  /** 随请求上报的客户端名（运营统计用）：Lunaris-Windows/<版本> */
  static client = 'Lunaris-Windows';
  private tokens: Tokens | null = null;
  private accounts: Record<string, string> = {};
  private loadedFor = '';
  private refreshing: Promise<boolean> | null = null;
  onSignedOut: () => void = () => {};
  /** 登录、注册、切换组织、切换账号拿到新令牌时触发 */
  onLogin: () => void = () => {};
  onLogout: () => void = () => {};

  constructor(private server: () => string, private deps: ApiDeps) {}

  private get base() { return this.server().replace(/\/+$/, '') + '/api/v1'; }

  private ensure() {
    const s = this.server();
    if (this.loadedFor !== s) { this.loadedFor = s; this.tokens = this.deps.loadTokens(s); this.accounts = this.deps.loadAccounts(s); }
  }

  get signedIn(): boolean { this.ensure(); return this.tokens !== null; }
  /** 当前账号的用户 ID；没登录为空 */
  get userId(): string { this.ensure(); return this.tokens ? tokenUserId(this.tokens.accessToken) : ''; }

  private setTokens(t: Tokens | null) {
    this.ensure();
    this.tokens = t;
    this.deps.saveTokens(this.server(), t);
  }
  private setAccount(userId: string, refreshToken: string | null) {
    if (!userId || (refreshToken === null && !(userId in this.accounts))) return;
    if (refreshToken === null) delete this.accounts[userId]; else this.accounts[userId] = refreshToken;
    this.deps.saveAccounts(this.server(), this.accounts);
  }

  /** 登录 / 切换到某个账号；原来的账号还在列表里就留着它的刷新令牌 */
  private become(t: Tokens) {
    const old = this.tokens, oldId = this.userId, id = tokenUserId(t.accessToken);
    if (old && oldId !== id) { this.onLogout(); this.park(old, oldId); }
    this.setAccount(id, null);
    this.setTokens(t);
    this.onLogin();
  }
  private park(t: Tokens, userId: string) {
    if (userId && this.deps.isListed(userId)) this.setAccount(userId, t.refreshToken);
    else void this.revoke(t.refreshToken);
  }
  private async revoke(refreshToken: string) {
    await this.deps.fetch(this.base + '/auth/logout', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ refreshToken }) }).catch(() => {});
  }

  /**
   * 旧版本把其它账号的刷新令牌明文写在界面偏好（settings.json）里：移进加密存储，列表里换成代号。
   * 顺便清掉列表里已经没有的账号。返回应写回偏好的内容。
   */
  adoptAccounts(list: string): string {
    this.ensure();
    let data: any;
    try { data = JSON.parse(list); } catch { return list; }
    if (!data || !Array.isArray(data.accounts)) return list;
    const listed = new Set<string>();
    for (const a of data.accounts) {
      if (!a || typeof a.userId !== 'string') continue;
      listed.add(a.userId);
      const rt = typeof a.refreshToken === 'string' ? a.refreshToken : '';
      if (rt.startsWith(HANDLE)) continue;
      if (rt.length > 8 && a.userId !== this.userId && !(a.userId in this.accounts)) this.accounts[a.userId] = rt;
      a.refreshToken = HANDLE + a.userId;
    }
    for (const id of Object.keys(this.accounts)) if (!listed.has(id)) delete this.accounts[id];
    this.deps.saveAccounts(this.server(), this.accounts);
    return JSON.stringify(data);
  }

  /** 调试用：把访问令牌弄坏，用来验证“401 自动刷新”（环境变量 LUNARIS_DEBUG_BREAK_TOKEN） */
  debugBreakAccessToken() {
    this.ensure();
    if (this.tokens) this.tokens = { ...this.tokens, accessToken: `broken.${this.tokens.accessToken.split('.')[1] ?? ''}.value` };
  }

  /** 界面清掉了当前登录（退出、添加账号）：还在账号列表里的留着刷新令牌以便切回来，否则在服务器上吊销。 */
  async clear() {
    this.ensure();
    const t = this.tokens, id = this.userId;
    if (!t) return;
    this.setTokens(null);
    this.onLogout();
    this.park(t, id);
  }

  /** 给 WebSocket 握手用：先发一个轻量请求触发刷新，再取当前令牌。 */
  async freshAccessToken(): Promise<string | null> {
    this.ensure();
    if (!this.tokens) return null;
    const res = await this.send('GET', '/me', undefined, {}, true).catch(() => null);
    await res?.body?.cancel().catch(() => {});
    return this.tokens?.accessToken ?? null;
  }

  /** 主进程自己发的带登录态请求（JSON 体，返回状态码和解析后的 JSON；高级编码的令牌签发、结果写回用） */
  async request(method: string, path: string, body?: unknown): Promise<{ status: number; json: any }> {
    const res = await this.send(method, path, body === undefined ? undefined : JSON.stringify(body), body === undefined ? {} : { 'Content-Type': 'application/json' }, true);
    const text = await res.text();
    let json: unknown = null;
    try { json = JSON.parse(text); } catch { /* 不是 JSON（例如 204） */ }
    return { status: res.status, json };
  }

  /** 主进程自己发的带登录态 GET（技能同步用） */
  get(path: string, headers: Record<string, string> = {}): Promise<Response> { return this.send('GET', path, undefined, headers, true); }

  private async send(method: string, path: string, body: BodyInit | undefined, headers: Record<string, string>, auth: boolean, signal?: AbortSignal): Promise<Response> {
    this.ensure();
    const sent = this.tokens, sentId = this.userId;
    const h = { ...headers };
    if (auth && sent) h.Authorization = `Bearer ${sent.accessToken}`;
    let res = await this.deps.fetch(this.base + path, { method, headers: h, body, signal });
    // 期间切换了账号就不重试，免得上一个账号的请求以新账号身份执行
    if (res.status === 401 && auth && sent && (await this.refresh(sent)) && this.tokens && this.userId === sentId) {
      await res.body?.cancel().catch(() => {});
      h.Authorization = `Bearer ${this.tokens.accessToken}`;
      res = await this.deps.fetch(this.base + path, { method, headers: h, body, signal });
    }
    return res;
  }

  /** 多个请求同时 401 时只刷新一次；令牌已被别人换过则直接用新的。 */
  private refresh(stale: Tokens): Promise<boolean> {
    this.refreshing ??= (async () => {
      try {
        if (!this.tokens) return false;
        if (this.tokens !== stale && this.tokens.refreshToken !== stale.refreshToken) return true;
        const res = await this.exchange(stale.refreshToken);
        if (this.tokens?.refreshToken !== stale.refreshToken) return this.tokens !== null; // 等待期间退出或换了账号
        if ('status' in res) {
          // 只有服务器明确拒绝才算登录失效；5xx、限流时保留令牌，免得服务器重启一次就把人登出
          if (res.status === 401 || res.status === 403) { this.setTokens(null); this.onSignedOut(); }
          return false;
        }
        this.setTokens(res);
        return true;
      } catch { return false; } // 网络问题不等于登录失效，保留令牌
      finally { this.refreshing = null; }
    })();
    return this.refreshing;
  }

  private async exchange(refreshToken: string): Promise<Tokens | { status: number }> {
    const res = await this.deps.fetch(this.base + '/auth/refresh', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ refreshToken }) });
    if (!res.ok) { await res.body?.cancel().catch(() => {}); return { status: res.status }; }
    const t = await res.json();
    return hasAccess(t) ? { accessToken: t.accessToken, refreshToken: t.refreshToken } : { status: 502 };
  }

  /** 界面要求刷新：带的是代号。当前账号 → 刷新；其它已保存账号 → 换出它的令牌并切换过去。 */
  private async pageRefresh(given: unknown, sink: FetchSink) {
    const expired = () => json(sink, 401, { code: 'auth.invalid_token', message: tr('登录已过期，请重新登录') });
    const offline = () => json(sink, 503, { code: 'network', message: tr('网络错误，稍后再试') });
    const id = typeof given === 'string' && given.startsWith(HANDLE) ? given.slice(HANDLE.length) : '';
    if (!id || id === this.userId) {
      if (!this.tokens) return expired();
      if (await this.refresh(this.tokens)) return json(sink, 200, pageTokens(this.userId));
      return this.tokens ? offline() : expired();
    }
    const saved = this.accounts[id];
    if (!saved) return expired();
    let res: Tokens | { status: number };
    try { res = await this.exchange(saved); } catch { return offline(); }
    if ('status' in res) {
      if (res.status !== 401 && res.status !== 403) return offline();
      this.setAccount(id, null);
      return expired();
    }
    this.become(res);
    return json(sink, 200, pageTokens(this.userId));
  }

  /** 界面要求退出某个账号：代号换成真实刷新令牌再通知服务器 */
  private async pageLogout(given: unknown, sink: FetchSink) {
    const id = typeof given === 'string' && given.startsWith(HANDLE) ? given.slice(HANDLE.length) : '';
    let rt: string | undefined;
    if (this.tokens && (!id || id === this.userId)) {
      rt = this.tokens.refreshToken;
      this.setTokens(null);
      this.onLogout();
    } else if (id) {
      rt = this.accounts[id];
      this.setAccount(id, null);
    }
    if (rt) await this.revoke(rt);
    sink.head(204, {});
    sink.end();
  }

  /** 转发主界面发来的请求，把响应头和响应体分段交给 sink。 */
  async proxy(req: FetchRequest, sink: FetchSink, signal: AbortSignal, rewriteChatBody?: (body: string) => string, extraHeaders?: () => Record<string, string>) {
    this.ensure();
    const path = req.path, route = path.split('?')[0], post = req.method === 'POST';
    if (post && route === '/auth/refresh') return this.pageRefresh(parse(req.body)?.refreshToken, sink);
    if (post && route === '/auth/logout') return this.pageLogout(parse(req.body)?.refreshToken, sink);

    // 登录、注册、首次设置、发验证码、找回密码是公开接口，不带旧令牌
    const isPublicAuth = /^\/(auth\/(login|register|login\/email|oauth\/exchange|email\/code|password\/forgot|password\/reset)|setup\/.+)$/.test(route);
    let body: BodyInit | undefined;
    const headers: Record<string, string> = { 'X-Lunaris-Platform': 'windows', 'X-Lunaris-Client': Api.client };
    for (const [k, v] of Object.entries(req.headers)) {
      const key = k.toLowerCase();
      if (['authorization', 'cookie', 'host', 'content-length', 'origin', 'referer', 'x-lunaris-platform', 'x-lunaris-client', 'x-lunaris-page', 'x-device-proof'].includes(key)) continue;
      headers[k] = v;
    }
    // 本机证明（X-Device-Proof）只由主进程加：界面里的脚本拿不到，也伪造不了
    if (extraHeaders) Object.assign(headers, extraHeaders());
    if (req.body) {
      const isSwitchOrg = post && route === '/auth/switch-org' && this.tokens;
      const isChatSend = !!rewriteChatBody && post && /^\/chats\/[^/]+\/messages$/.test(route);
      if (isSwitchOrg || isChatSend) {
        // 这两类请求的 JSON 体需要改写：切换组织换成主进程保管的刷新令牌；发消息时按开关带上本机工具
        let text = new TextDecoder().decode(req.body);
        if (isSwitchOrg) { try { text = JSON.stringify({ ...JSON.parse(text), refreshToken: this.tokens!.refreshToken }); } catch { /* 原样 */ } }
        if (isChatSend) text = rewriteChatBody!(text);
        body = text;
      } else body = req.body as BodyInit;
    }

    const res = await this.send(req.method, path, body, headers, !isPublicAuth, signal);
    const outHeaders: Record<string, string> = {};
    res.headers.forEach((v, k) => { if (['content-type', 'retry-after', 'cache-control'].includes(k)) outHeaders[k] = v; });

    // 会发新令牌的接口（登录、注册、首次设置、切换组织、改密……）：记下真实令牌，界面只拿到占位值。
    // 改密会让旧令牌立刻失效，主进程不更新的话重启后就掉线
    if (res.ok && post && /^\/(auth\/.+|setup\/.+|me\/password)$/.test(route)) {
      let out = await res.text();
      try {
        const data = JSON.parse(out);
        if (hasAccess(data)) { this.become({ accessToken: data.accessToken, refreshToken: data.refreshToken }); out = JSON.stringify({ ...data, ...pageTokens(this.userId) }); }
      } catch { /* 不是 JSON，或不是令牌（例如待审核） */ }
      const empty = res.status === 204;
      sink.head(res.status, outHeaders);
      if (!empty) sink.chunk(new TextEncoder().encode(out));
      return sink.end();
    }

    await pipe(res, sink, outHeaders);
  }

  /**
   * 页面里没带页面密钥的 GET（<img src="/api/v1/avatars/…"> 之类）：以匿名身份转发，并且只放行图片、音视频。
   * 作品预览等其它框架发来的请求也走这里，读不到任何登录后的数据。
   */
  async proxyPublicMedia(req: FetchRequest, sink: FetchSink, signal: AbortSignal) {
    const res = await this.deps.fetch(this.base + req.path, { method: 'GET', headers: { 'X-Lunaris-Client': Api.client }, signal, credentials: 'omit' });
    const type = res.headers.get('content-type') ?? '';
    if (!/^(image|audio|video)\//i.test(type)) {
      await res.body?.cancel().catch(() => {});
      return json(sink, 403, { code: 'forbidden', message: 'forbidden' });
    }
    const h: Record<string, string> = { 'content-type': type };
    const cache = res.headers.get('cache-control');
    if (cache) h['cache-control'] = cache;
    await pipe(res, sink, h);
  }
}

async function pipe(res: Response, sink: FetchSink, headers: Record<string, string>) {
  sink.head(res.status, headers);
  if (res.body) {
    const reader = res.body.getReader();
    for (;;) {
      const { value, done } = await reader.read();
      if (done) break;
      sink.chunk(value);
    }
  }
  sink.end();
}