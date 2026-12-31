import { lang } from '../i18n';
import { tr } from '../i18n';
import { createLoadGuard, sharedTokens } from './loadGuard';
// API 客户端：令牌存取与服务器地址由宿主（网页、桌面壳）通过 configureHost 注入；401 时自动用刷新令牌换新。

export type Tokens = { accessToken: string; refreshToken: string };

export type HostUpdaterState = {
  status: 'idle' | 'checking' | 'available' | 'downloading' | 'downloaded' | 'installing' | 'up_to_date' | 'error' | 'disabled';
  currentVersion: string;
  latestVersion?: string;
  percent?: number;
  notes?: string;
  error?: string;
};

export type HostUpdater = {
  get: () => Promise<HostUpdaterState>;
  check: (manual?: boolean) => Promise<HostUpdaterState>;
  install: () => Promise<void>;
  onState: (cb: (s: HostUpdaterState) => void) => () => void;
};

/** 宿主提供的能力。网页用默认值即可；Electron/Tauri 等桌面壳按需覆盖。 */
export type HostConfig = {
  /** 平台标识，随登录请求上报给服务端（设备管理里显示） */
  platform: 'web' | 'windows' | 'macos' | 'android';
  /** API 根地址。网页同源部署用默认的 '/api/v1'；桌面壳用 'https://你的域名/api/v1' */
  apiBase: string;
  /** 键值存储（令牌、界面偏好）。默认 localStorage，桌面壳可换成系统凭据库 */
  storage: { get(key: string): string | null; set(key: string, value: string): void; remove(key: string): void };
  /** 打开外部链接。默认新标签页，桌面壳换成系统浏览器 */
  openExternal: (url: string) => void;
  /** 选择本机文件夹（仅桌面壳提供）；Code 的“本机目录”据此显示“选择文件夹…”按钮 */
  pickFolder?: () => Promise<string | null>;
  /** 原生客户端的第三方登录（系统浏览器 + 回环回调 + PKCE，RFC 8252）；提供后登录页才显示 Google 按钮。返回一次性登录码与 verifier，或错误码 */
  nativeOAuth?: (provider: string) => Promise<{ code?: string; verifier?: string; error?: string }>;
  /** 桌面客户端内置更新器（检查更新、下载进度、一键重启安装） */
  updater?: HostUpdater;
  /** 桌面壳提供：把作品内容放到一个独立来源的地址上预览；没有时用 srcDoc */
  previewUrl?: (html: string) => Promise<string>;
};

const safeLocal = {
  get: (k: string) => { try { return localStorage.getItem(k); } catch { return null; } },
  set: (k: string, v: string) => { try { localStorage.setItem(k, v); } catch { /* 隐私模式 */ } },
  remove: (k: string) => { try { localStorage.removeItem(k); } catch { /* 隐私模式 */ } },
};

let host: HostConfig = {
  platform: 'web',
  apiBase: '/api/v1',
  storage: safeLocal,
  openExternal: url => { window.open(url, '_blank', 'noopener,noreferrer'); },
};

export const hostPlatform = () => host.platform;
export const isDesktopPlatform = () => host.platform === 'windows' || host.platform === 'macos';

export function configureHost(h: Partial<HostConfig>) {
  host = { ...host, ...h, apiBase: (h.apiBase ?? host.apiBase).replace(/\/$/, '') };
  loaded = false; // 存储可能换了，重新读取令牌
}
export const getHost = () => host;
/** 拼出完整的 API 地址（用于 <img src>、下载链接等需要直接给浏览器的场合） */
export const apiUrl = (path: string) => host.apiBase + path;
/** 服务端返回的资源地址（如 avatarUrl = "/api/v1/avatars/…"）转成浏览器可直接用的地址：
 *  按宿主的 apiBase 拼接，桌面壳（apiBase 是完整域名）里不能直接用相对路径，否则会指向壳自己的源 */
export const resolveApiUrl = (u: string) => (/^(https?:|blob:|data:)/.test(u) ? u : u.startsWith('/api/v1/') ? apiUrl(u.slice('/api/v1'.length)) : u);

const KEY = 'lunaris.tokens';
/** 多账号列表（见 lib/accounts.ts），和令牌放在同一个存储里 */
export const ACCOUNTS_KEY = 'lunaris.accounts';
/** “在此设备记住账号”：'0' = 关闭（网页端令牌与账号列表只存 sessionStorage，关闭标签页即失效）。本身存宿主持久存储 */
const REMEMBER_KEY = 'lunaris.rememberAccounts';
const safeSession = {
  get: (k: string) => { try { return sessionStorage.getItem(k); } catch { return null; } },
  set: (k: string, v: string) => { try { sessionStorage.setItem(k, v); } catch { /* 隐私模式 */ } },
  remove: (k: string) => { try { sessionStorage.removeItem(k); } catch { /* 隐私模式 */ } },
};
/** 只有网页端提供开关：桌面壳的宿主存储是系统凭据库，始终记住 */
export const rememberDevice = () => host.platform !== 'web' || host.storage.get(REMEMBER_KEY) !== '0';
/** 令牌与账号列表所在的存储 */
export const secretStore = () => (rememberDevice() ? host.storage : safeSession);
/** 切换“记住账号”：把令牌与账号列表搬到对应的存储，旧位置清掉 */
export function setRememberDevice(on: boolean) {
  if (host.platform !== 'web' || on === rememberDevice()) return;
  const from = secretStore();
  const to = on ? host.storage : safeSession;
  for (const k of [KEY, ACCOUNTS_KEY]) {
    const v = from.get(k);
    if (v !== null) to.set(k, v);
    from.remove(k);
  }
  host.storage.set(REMEMBER_KEY, on ? '1' : '0');
}

let tokens: Tokens | null = null;
let loaded = false;
function load() {
  if (loaded) return;
  loaded = true;
  try { tokens = JSON.parse(secretStore().get(KEY) ?? 'null'); } catch { tokens = null; }
}

type TokenListener = (t: Tokens | null) => void;
const tokenListeners = new Set<TokenListener>();
/** 令牌变化（登录、刷新轮换、切换组织、改密、退出）时通知；多账号存储据此同步当前账号的刷新令牌 */
export function onTokens(fn: TokenListener) { tokenListeners.add(fn); return () => { tokenListeners.delete(fn); }; }
let expiredHandler: (() => void) | null = null;
/** 当前会话刷新失败（刷新令牌过期 / 被吊销）时调用，在令牌清空之前 */
export function onSessionExpired(fn: (() => void) | null) { expiredHandler = fn; }

export function setTokens(t: Tokens | null) {
  load();
  tokens = t;
  if (t) secretStore().set(KEY, JSON.stringify(t)); else secretStore().remove(KEY);
  tokenListeners.forEach(fn => { try { fn(t); } catch { /* 监听方出错不影响登录 */ } });
}
export const hasTokens = () => { load(); return tokens !== null; };
export const getAccessToken = () => { load(); return tokens?.accessToken ?? ''; };
export const getRefreshToken = () => { load(); return tokens?.refreshToken ?? ''; };
export const authHeader = (): Record<string, string> => { load(); return tokens ? { Authorization: `Bearer ${tokens.accessToken}` } : {}; };

/** 从访问令牌（JWT）里取用户 ID（不校验签名，只用来区分本机保存的账号） */
export function tokenUserId(accessToken: string): string {
  try {
    const b = accessToken.split('.')[1].replace(/-/g, '+').replace(/_/g, '/');
    return String(JSON.parse(atob(b + '==='.slice((b.length + 3) % 4))).uid ?? '');
  } catch { return ''; }
}

const clientHeader = () =>
  host.platform === 'windows' ? 'Lunaris-Windows'
    : host.platform === 'macos' ? 'Lunaris-macOS'
      : host.platform === 'android' ? 'Lunaris-Android'
        : 'Lunaris-Web';

/** 用某个账号的刷新令牌换一对新令牌（切换账号用）。不改动当前令牌；失败抛 ApiError（401 = 登录已过期） */
export async function exchangeRefresh(refreshToken: string): Promise<Tokens> {
  const r = await fetch(apiUrl('/auth/refresh'), { method: 'POST', headers: { 'Content-Type': 'application/json', 'X-Lunaris-Platform': host.platform, 'X-Lunaris-Client': clientHeader() }, body: JSON.stringify({ refreshToken }) });
  const data = await r.json().catch(() => ({}));
  if (!r.ok) throw new ApiError(r.status, data.code ?? 'error', data.message ?? tr('请求失败'), data);
  return data as Tokens;
}
/** 吊销刷新令牌（退出某个账号）。尽力而为：网络失败也照常移除本地会话 */
export async function revokeRefresh(refreshToken: string) {
  if (!refreshToken) return;
  try { await fetch(apiUrl('/auth/logout'), { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ refreshToken }) }); } catch { /* 离线 */ }
}

/** 按账号区分的偏好键：里面是该账号自己的资源（连接器 ID、代码仓库 / 目录），切换账号后不能沿用 */
const ACCOUNT_PREF_KEYS = new Set(['mcp', 'code']);
let prefScope = '';
/** 当前账号（用户 ID）；由 App 在读到 /me 后设置 */
export function setPrefScope(userId: string) { prefScope = userId; }
const prefKey = (k: string) => (prefScope && (ACCOUNT_PREF_KEYS.has(k) || ['voiceGuide','liveRig','rigName','customRig'].includes(k) || k.startsWith('voice/')) ? `lx.u.${prefScope}.${k}` : 'lx.' + k);

/** 界面偏好等小数据的存取，走宿主存储 */
export const prefs = {
  get: (k: string, d = '') => host.storage.get(prefKey(k)) ?? d,
  set: (k: string, v: string) => host.storage.set(prefKey(k), v),
};

export async function switchOrg(orgId: string) {
  load();
  const t = await api<Tokens>('/auth/switch-org', 'POST', { refreshToken: tokens?.refreshToken, orgId });
  setTokens(t);
}

export class ApiError extends Error {
  /** data 是响应体原文（429 plan.limit_* 里的 resetAt、usedAmount 等字段在这里） */
  constructor(public status: number, public code: string, message: string, public data: Record<string, any> = {}) {
    super(message);
    if (code === 'team.plan_required') lockedListeners.forEach(fn => fn());
  }
}
const lockedListeners = new Set<() => void>();
/** 团队没有生效中的套餐、写操作被拒绝时通知；界面据此只弹一个统一的提示 */
export function onTeamLocked(fn: () => void) { lockedListeners.add(fn); return () => { lockedListeners.delete(fn); }; }

const readStored = (): Tokens | null => { try { return JSON.parse(secretStore().get(KEY) ?? 'null'); } catch { return null; } };
const claimsOf = (accessToken: string): { uid?: string; org?: string; exp?: number } => {
  try {
    const b = accessToken.split('.')[1].replace(/-/g, '+').replace(/_/g, '/');
    return JSON.parse(atob(b + '==='.slice((b.length + 3) % 4)));
  } catch { return {}; }
};
/** 别的标签页已经换过令牌时直接用新的，返回 true */
function adoptShared(): boolean {
  if (!tokens) return false;
  const stored = readStored();
  const what = sharedTokens(tokens, stored, claimsOf);
  if (what === 'refresh') return false;
  setTokens(stored);
  if (what === 'reload') location.reload(); // 组织变了：界面上还是旧组织的内容，重新加载
  return true;
}

async function refresh(): Promise<boolean> {
  load();
  if (!tokens) return false;
  // 换来的访问令牌如果也已过期，就用换来的刷新令牌继续往下刷新
  if (adoptShared() && (claimsOf(tokens.accessToken).exp ?? 0) * 1000 > Date.now()) return true;
  const mine = tokens;
  const r = await fetch(apiUrl('/auth/refresh'), {
    method: 'POST',
    headers: {
      'Content-Type': 'application/json',
      'X-Lunaris-Platform': host.platform,
      'X-Lunaris-Client': clientHeader(),
      'Accept-Language': lang,
    },
    body: JSON.stringify({ refreshToken: tokens.refreshToken }),
  });
  if (!r.ok) {
    // 只在服务端明确拒绝（刷新令牌过期 / 被吊销）时清掉会话；断网、5xx 不清，免得一次网络抖动就被登出
    if (r.status !== 401 && r.status !== 403) return false;
    if (tokens !== mine) return false; // 等待期间已经换了账号或退出
    if (adoptShared()) return true; // 同一时刻别的标签页先换了
    expiredHandler?.();
    setTokens(null); return false;
  }
  const next = await r.json();
  if (tokens !== mine) return false;
  setTokens(next);
  return true;
}
// 并发的 401 只刷新一次：刷新令牌是轮换的，同时用旧令牌刷新两次，第二次必然失败并把用户登出
// 多个标签页之间用浏览器的锁排队，轮到自己时先看令牌是否已被换过（没有锁的环境靠 refresh 里的两次检查）
const lockedRefresh = (): Promise<boolean> => {
  const locks = host.platform === 'web' ? globalThis.navigator?.locks : undefined;
  return locks ? locks.request('lunaris.refresh', () => refresh()) as Promise<boolean> : refresh();
};
let refreshing: Promise<boolean> | null = null;
function refreshOnce(): Promise<boolean> {
  if (!refreshing) refreshing = lockedRefresh().catch(() => false).finally(() => { refreshing = null; });
  return refreshing;
}

/** 带鉴权的 fetch（含 401 自动刷新）；表单上传、下载等需要原始 Response 时使用 */
export async function apiRaw(path: string, init: RequestInit = {}, retry = true): Promise<Response> {
  load();
  const headers = new Headers(init.headers);
  if (typeof init.body === 'string') headers.set('Content-Type', 'application/json');
  headers.set('X-Lunaris-Platform', host.platform);
  headers.set('X-Lunaris-Client', clientHeader());
  headers.set('Accept-Language', lang);
  const sent = tokens;
  if (sent) headers.set('Authorization', `Bearer ${sent.accessToken}`);
  const r = await fetch(apiUrl(path), { ...init, headers });
  if (r.status === 401 && retry && sent) {
    // 请求发出后令牌已换过（别处刷新过 / 切换了账号）：直接用新令牌重试，不再刷新
    // 换成了另一个账号则不重试，免得上一个账号的请求以新账号身份执行
    if (tokens && tokens !== sent) return tokenUserId(tokens.accessToken) === tokenUserId(sent.accessToken) ? apiRaw(path, init, false) : r;
    if (tokens && (await refreshOnce())) return apiRaw(path, init, false);
  }
  return r;
}

const settingsGuard = createLoadGuard();
/** 表单要保存的内容没有完整读到时的提示 */
export const notLoadedText = () => tr('现有设置没有加载成功，为避免覆盖成默认值，没有保存。请重新打开这个页面再试');

export async function api<T = unknown>(path: string, method = 'GET', body?: unknown): Promise<T> {
  if (path === '/platform/settings' && method === 'GET') return settingsGuard.track(() => request<T>(path, method, body));
  if (method === 'PUT' && path.startsWith('/platform/settings/') && settingsGuard.blocked()) throw new ApiError(0, 'settings.not_loaded', notLoadedText());
  return request<T>(path, method, body);
}

async function request<T>(path: string, method: string, body?: unknown): Promise<T> {
  const payload = body === undefined ? undefined : body instanceof FormData ? body : JSON.stringify(body);
  const r = await apiRaw(path, { method, body: payload });
  if (r.status === 204) return undefined as T;
  const data = await r.json().catch(() => ({}));
  if (!r.ok) throw new ApiError(r.status, data.code ?? 'error', data.message ?? tr('请求失败'), data);
  return data as T;
}

/** 上传表单（文件）。返回解析后的 JSON，失败抛 ApiError */
export async function apiUpload<T = any>(path: string, form: FormData): Promise<T> {
  const r = await apiRaw(path, { method: 'POST', body: form });
  const data = await r.json().catch(() => ({}));
  if (!r.ok) throw new ApiError(r.status, data.code ?? 'error', data.message ?? tr('上传失败'), data);
  return data as T;
}

export type StreamEvent = { event: string; data: any };

// POST 并解析 SSE。signal 用于“停止生成”。兼容 \r\n、多行 data、EOF 末帧冲洗与非 JSON 容错。
export async function stream(path: string, body: unknown, onEvent: (e: StreamEvent) => void, signal: AbortSignal) {
  const r = await apiRaw(path, { method: 'POST', body: JSON.stringify(body), signal });
  if (!r.ok) {
    const d = await r.json().catch(() => ({}));
    throw new ApiError(r.status, d.code ?? 'error', d.message ?? tr('请求失败'), d);
  }
  const reader = r.body!.getReader();
  const dec = new TextDecoder();
  let buf = '';
  const flushBlock = (block: string) => {
    let event = 'message';
    const dataLines: string[] = [];
    for (const rawLine of block.split('\n')) {
      const line = rawLine.endsWith('\r') ? rawLine.slice(0, -1) : rawLine;
      if (line.startsWith('event:')) event = line.slice(6).trim();
      else if (line.startsWith('data:')) dataLines.push(line.slice(5).trimStart());
    }
    const data = dataLines.join('\n').trim();
    if (!data) return;
    try {
      onEvent({ event, data: JSON.parse(data) });
    } catch {
      // 忽略代理保活或畸形非 JSON 帧，避免中断整条流
    }
  };
  try {
    for (;;) {
      const { value, done } = await reader.read();
      if (done) {
        buf += dec.decode();
        buf = buf.replace(/\r\n/g, '\n');
        if (buf.trim()) flushBlock(buf);
        break;
      }
      buf += dec.decode(value, { stream: true }).replace(/\r\n/g, '\n');
      let i: number;
      while ((i = buf.indexOf('\n\n')) >= 0) {
        const block = buf.slice(0, i);
        buf = buf.slice(i + 2);
        flushBlock(block);
      }
    }
  } finally {
    try { reader.releaseLock(); } catch { /* ignore */ }
  }
}
