import { tr } from '../i18n.ts';
import WebSocket from 'ws';
import type { LocalAgent } from './agent.ts';
import { deviceSig, type RemoteOrigin } from './remote.ts';
import type { CallPolicy, ToolCall } from './types.ts';

export type ConnState = 'off' | 'connecting' | 'online' | 'retrying';

/** 已注册设备的凭据（设备密钥只在注册时由服务端下发一次，由主进程用 DPAPI 保存）。 */
export interface DeviceCreds { id: string; secret: string }

export interface ConnOptions {
  server: string;
  token: () => Promise<string | null>;
  agent: LocalAgent;
  deviceName: string;
  appVersion: string;
  creds: { load(): DeviceCreds | undefined; save(c: DeviceCreds): void; clear(): void };
  /** 握手和之后任何变化时上报的设备状态（全量） */
  state: () => unknown;
  /** proto=1（旧协议）退回时用的设备 id */
  legacyId?: string;
  onLegacyId?: (id: string) => void;
}

const HELLO_TIMEOUT = 10_000;

/**
 * 桌面端 WebSocket（协议见仓库 api/ws.md 与 api/CHANGES.md 第 50 节）：
 * proto=2：令牌只放 Authorization 头；首次注册拿到设备密钥，之后每次连接用 HMAC 挑战证明身份；
 * 注册本机工具、接收 tool.call（含远程来源）、回传 tool.result。
 * 断线后指数退避重连，重连前先取新的访问令牌。被解绑 / 被别处顶掉这类“不该自动重连”的情况会停下并说明原因。
 */
export class AgentConnection {
  state: ConnState = 'off';
  registered = 0;
  lastError = '';
  deviceId: string | undefined;
  /** 当前使用的协议：2 = 设备注册与签名；1 = 只做本机自用（设备数量超限时退回） */
  proto: 1 | 2 = 2;
  /** 本连接专用的“本机证明”，随聊天请求发给服务端，证明请求来自这台电脑自己；只在内存里，重连后换新 */
  localToken: string | undefined;
  /** 不该自动重连的原因（被解绑、被别处顶掉……）；用户点“重新连接”才会清掉 */
  halted: string | undefined;
  onChange: () => void = () => {};

  private ws: WebSocket | undefined;
  private authed = false;
  private stopped = true;
  private abort = new AbortController();
  private wake: (() => void) | undefined;
  private authFails = 0;
  private forceLegacy = false;
  private calls = new Map<string, { ac: AbortController; remote: boolean }>();

  constructor(private o: ConnOptions) { this.deviceId = o.creds.load()?.id ?? o.legacyId; }

  static wsUrl(server: string, o: { device: string; platform?: string; version: string; proto: 1 | 2; deviceId?: string }): string {
    const u = new URL('/api/v1/ws', server);
    u.protocol = u.protocol === 'https:' ? 'wss:' : 'ws:';
    if (o.proto === 2) {
      u.searchParams.set('proto', '2');
      u.searchParams.set('platform', o.platform ?? 'windows');
      u.searchParams.set('version', o.version);
    } else if (o.deviceId) u.searchParams.set('deviceId', o.deviceId);
    u.searchParams.set('device', o.device);
    return u.toString();
  }

  start() {
    if (!this.stopped) return;
    this.stopped = false;
    this.halted = undefined;
    this.authFails = 0;
    this.abort = new AbortController();
    void this.loop();
  }

  async stop() {
    this.stopped = true;
    this.abort.abort();
    this.ws?.close();
    this.wake?.();
    this.set('off');
  }

  /** 工具列表变化（MCP 启停、权限修改）后重新声明。 */
  register() {
    if (this.ws?.readyState !== WebSocket.OPEN || !this.ready) return;
    const tools = this.o.agent.specs().map(s => ({ name: s.name, description: s.description, inputSchema: s.inputSchema }));
    this.ws.send(JSON.stringify({ type: 'tools.register', tools }));
  }

  /** 远程开关 / 远程目录 / 上限变化后，把设备状态全量上报给服务端。 */
  reportState() {
    if (this.proto !== 2 || !this.authed || this.ws?.readyState !== WebSocket.OPEN) return;
    this.ws.send(JSON.stringify({ type: 'state', state: this.o.state() }));
  }

  /** 取消所有在途的远程调用（“停止远程控制”）。 */
  cancelRemote() {
    for (const c of this.calls.values()) if (c.remote) c.ac.abort();
  }

  /** proto=2 要等 auth.ok 才算就绪；proto=1 连上就可以注册工具。 */
  private get ready() { return this.proto === 1 || this.authed; }

  private set(s: ConnState) {
    if (this.state === s) return;
    this.state = s;
    this.onChange();
  }

  private halt(reason: string) {
    this.halted = reason;
    this.lastError = reason;
  }

  private async loop() {
    let delay = 1000;
    while (!this.stopped && !this.halted) {
      this.set('connecting');
      let immediate = false;
      try {
        const token = await this.o.token();
        if (!token) throw new Error(tr('未登录'));
        const wasLegacy = this.forceLegacy;
        await this.session(token);
        delay = 1000;
        immediate = this.forceLegacy && !wasLegacy; // 刚决定退回 proto=1：马上重连
      } catch (e) {
        this.lastError = e instanceof Error ? e.message : String(e);
      }
      if (this.stopped || this.halted) break;
      this.set('retrying');
      if (immediate) continue;
      await new Promise<void>(r => { this.wake = r; setTimeout(r, delay); });
      delay = Math.min(delay * 2, 60_000);
    }
    this.set('off');
  }

  private session(token: string): Promise<void> {
    this.proto = this.forceLegacy ? 1 : 2;
    this.authed = false;
    this.localToken = undefined;
    return new Promise((resolve, reject) => {
      const creds = this.o.creds.load();
      const headers: Record<string, string> = { Authorization: `Bearer ${token}` };
      if (this.proto === 2 && creds) headers['X-Device-Id'] = creds.id;
      const platform = process.platform === 'darwin' ? 'macos' : process.platform === 'linux' ? 'linux' : 'windows';
      const url = AgentConnection.wsUrl(this.o.server, { device: this.o.deviceName, platform, version: this.o.appVersion, proto: this.proto, deviceId: this.o.legacyId });
      const ws = new WebSocket(url, { headers });
      this.ws = ws;
      let opened = false;
      let hello: ReturnType<typeof setTimeout> | undefined;
      ws.on('open', () => {
        opened = true;
        if (this.proto === 1) { this.lastError = ''; this.set('online'); this.register(); return; }
        // proto=2：等 hello → 回 auth → 收到 auth.ok 才算在线
        hello = setTimeout(() => { this.lastError = tr('服务器没有按时响应握手'); ws.close(); }, HELLO_TIMEOUT);
      });
      ws.on('message', data => { clearTimeout(hello); this.handle(ws, data.toString()); });
      ws.on('error', e => { if (!opened) reject(e); });
      ws.on('unexpected-response', (_req, res) => reject(new Error(tr('服务器拒绝连接（HTTP {0}）', res.statusCode))));
      ws.on('close', () => {
        clearTimeout(hello);
        this.ws = undefined;
        this.registered = 0;
        this.authed = false;
        this.localToken = undefined;
        // 断线：在途的调用都不再有意义
        for (const c of this.calls.values()) c.ac.abort();
        this.calls.clear();
        if (opened) resolve();
        else reject(new Error(this.lastError || tr('连接关闭')));
      });
    });
  }

  private onHello(ws: WebSocket, m: { deviceId?: string; nonce?: string; deviceSecret?: string }) {
    const id = m.deviceId ?? '';
    let secret = m.deviceSecret;
    if (secret) {
      // 首次注册：密钥只下发这一次。保存失败就当作没注册（本次连接照常用，下次不带 deviceId 重新注册）
      try { this.o.creds.save({ id, secret }); } catch { this.o.creds.clear(); }
    } else {
      const c = this.o.creds.load();
      if (c && c.id === id) secret = c.secret;
    }
    if (!secret || !m.nonce || !id) {
      // 服务端认得这个 id 但本地没有密钥（凭据丢了）：清掉，下次重新注册
      this.o.creds.clear();
      this.authFails++;
      this.lastError = tr('本机没有这台设备的密钥，正在重新注册');
      ws.close();
      return;
    }
    this.deviceId = id;
    ws.send(JSON.stringify({ type: 'auth', sig: deviceSig(secret, m.nonce, id), state: this.o.state() }));
  }

  private onServerError(ws: WebSocket, code: string | undefined, text: string | undefined) {
    const say = text || code || tr('服务器返回错误');
    switch (code) {
      case 'device.revoked':
        this.o.creds.clear(); this.deviceId = undefined;
        this.halt(tr('这台电脑已在其它设备上被解绑。需要重新连接，请在这里点“重新连接”。'));
        break;
      case 'device.auth_failed':
        this.o.creds.clear();
        if (++this.authFails >= 2) this.halt(tr('设备认证连续失败，已停止重试。请点“重新连接”重新注册这台电脑。'));
        else this.lastError = tr('设备认证失败，正在重新注册');
        break;
      case 'device.limit_reached':
        this.forceLegacy = true;
        this.lastError = tr('已注册的电脑数量达到上限，当前只能本机自用。请到“设置 → 设备”解绑旧电脑后点“重新连接”。');
        break;
      case 'device.replaced':
        this.halt(tr('这台电脑在别处重新连接了，这里已断开。需要的话点“重新连接”。'));
        break;
      case 'auth.invalid_token':
        this.lastError = tr('登录状态已失效，正在重新登录');
        break;
      default:
        this.lastError = say;
    }
    ws.close();
  }

  private handle(ws: WebSocket, text: string) {
    let m: {
      type?: string; deviceId?: string; output?: string; id?: string; tool?: string; args?: Record<string, unknown>;
      nonce?: string; deviceSecret?: string; localToken?: string; code?: string; error?: string; name?: string;
      origin?: RemoteOrigin; policy?: CallPolicy; deadline?: number;
    };
    try { m = JSON.parse(text); } catch { return; }
    switch (m.type) {
      case 'hello':
        if (this.proto === 2) this.onHello(ws, m);
        else if (m.deviceId && m.deviceId !== this.o.legacyId) { this.deviceId = m.deviceId; this.o.onLegacyId?.(m.deviceId); }
        break;
      case 'auth.ok':
        this.authed = true;
        this.authFails = 0;
        this.localToken = m.localToken;
        if (m.deviceId) this.deviceId = m.deviceId;
        this.lastError = '';
        this.set('online');
        this.register();
        break;
      case 'error':
        this.onServerError(ws, m.code, m.error);
        break;
      case 'tools.registered':
        this.registered = Number.parseInt(m.output ?? '0', 10) || 0;
        this.onChange();
        break;
      case 'tool.cancel':
        if (m.id) this.calls.get(m.id)?.ac.abort();
        break;
      case 'tool.call': {
        if (!this.ready) break;
        const call: ToolCall = { id: m.id ?? '', tool: m.tool ?? '', args: m.args ?? {}, origin: m.origin, policy: m.policy, deadline: m.deadline };
        const ac = new AbortController();
        this.abort.signal.addEventListener('abort', () => ac.abort(), { once: true });
        this.calls.set(call.id, { ac, remote: !!m.origin?.remote });
        // 可能同时有多个调用（等待确认时不阻塞接收），各自回结果
        void this.o.agent.execute(call, ac.signal).then(o => {
          const res: Record<string, unknown> = { type: 'tool.result', id: call.id, ok: o.ok };
          res[o.ok ? 'output' : 'error'] = o.text;
          if (ws.readyState === WebSocket.OPEN) ws.send(JSON.stringify(res));
        }).finally(() => this.calls.delete(call.id));
        break;
      }
    }
  }
}

