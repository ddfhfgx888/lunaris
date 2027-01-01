import { setUiLang, tr } from './i18n.ts';
import { app, BrowserWindow, clipboard, dialog, ipcMain, Menu, nativeImage, nativeTheme, net, Notification, protocol, session, shell, type IpcMainEvent, type IpcMainInvokeEvent, type MenuItemConstructorOptions } from 'electron';
import { randomBytes } from 'node:crypto';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { LocalAgent, PI_CODE_SPEC } from './agent/agent.ts';
import { AgentConnection } from './agent/connection.ts';
import { McpHost, forgetModes, parseMcpServers, setRuntimeDir, type McpServerConfig } from './agent/mcp.ts';
import { modeFor } from './agent/policy.ts';
import { installRuntime, runtimeStatus } from './agent/runtimes.ts';
import { syncSkills } from './skills.ts';
import { readLocalImportFolder, readLocalImportSource, scanLocalImportSources, type LocalImportSource } from './importer.ts';
import { closeReader, readPublicPage } from './reader.ts';
import { closeBrowserControl, controlBrowser, runComputerUse } from './browserControl.ts';
import { BUILTIN, setBrowserController, setComputerController, setOpenExternal, setPageReader } from './agent/tools.ts';
import type { ConfirmAnswer, ConfirmRequest, ToolCall, ToolSpec } from './agent/types.ts';
import { Api, type FetchSink } from './api.ts';
import { runAutomation } from './automation.ts';
import { Updater } from './updater.ts';
import { nativeGoogleLogin } from './oauth.ts';
import { deepLinkFromArgv, inviteFromDeepLink } from './deeplink.ts';
import type { AgentState, AppSettings, ConfirmPayload, Mode } from './bridge.ts';
import { APP_CSP, callerOf, isAppUrl, fetchOutside, isTrustedSender, newPageKey, PAGE_HEADER, Previews } from './pageGuard.ts';
import { DEFAULT_SETTINGS, loadAccounts, loadAgentConfig, loadSettings, loadTokens, protect, saveAccounts, saveTokens, saveAgentConfig, saveSettings, unprotect, type AgentConfig } from './store.ts';
import { migrateServer } from './serverMigrate.ts';
import { isInside } from './agent/policy.ts';
import { PiEngine } from './pi/engine.ts';
import type { PiRuntime } from './pi/types.ts';
import { OpenCodeEngine } from './opencode/engine.ts';
import { defaultRemote, deviceState, effectiveRemoteRoots, isDeviceUuid, type RemoteConfig } from './agent/remote.ts';

app.setName('Lunaris');
// 验收 / 调试：用独立的数据目录，不碰正在使用的那份
if (process.env.LUNARIS_USER_DATA) app.setPath('userData', process.env.LUNARIS_USER_DATA);
if (!app.requestSingleInstanceLock()) app.quit();

let win: BrowserWindow | null = null;
// 协议链接 lunaris://invite/<邀请码>：已登录就只前置窗口；未登录则打开注册页并预填邀请码（窗口还没建好时先记着）
let pendingInvite: string | null = null;
function applyInvite(code: string) {
  if (!win) { pendingInvite = code; return; }
  if (win.isMinimized()) win.restore();
  win.focus();
  if (api?.signedIn) { new Notification({ title: 'Lunaris', body: tr('你已登录，邀请码只在注册新账号时使用。') }).show(); return; }
  void win.loadURL((serverOrigin() || DEFAULT_SETTINGS.serverUrl) + '/?ref=' + encodeURIComponent(code));
}
function handleDeepLink(raw: string | null) { const c = raw && inviteFromDeepLink(raw); if (c) applyInvite(c); }
handleDeepLink(deepLinkFromArgv(process.argv));
// 设置要在窗口创建前读到：界面页面的来源就是服务器地址（见 registerOrigin）
let settings: AppSettings = loadSettings();
if (migrateServer(settings as typeof settings & { serverMigrated?: boolean }, app.isPackaged, DEFAULT_SETTINGS.serverUrl)) saveSettings(settings as never);
if (process.env.LUNARIS_SERVER) settings.serverUrl = process.env.LUNARIS_SERVER;
const serverOrigin = () => { try { return new URL(settings.serverUrl).origin; } catch { return ''; } };
/** 主界面的来源 */
const appOrigin = () => serverOrigin() || new URL(DEFAULT_SETTINGS.serverUrl).origin;
const pageKey = newPageKey();
const previews = new Previews();
// 服务器是 http 且不是本机时，浏览器不把它当“安全来源”，剪贴板和麦克风会不可用；对这个地址放行（只对用户自己填的服务器）
if (serverOrigin().startsWith('http:')) app.commandLine.appendSwitch('unsafely-treat-insecure-origin-as-secure', serverOrigin());
/** 界面的多账号列表（packages/ui/src/lib/accounts.ts）；里面只有代号，没有真实令牌 */
const ACCOUNTS_KEY = 'lunaris.accounts';
let agentCfg: AgentConfig;
let api: Api;
const mcp = new McpHost();
let agent: LocalAgent;
let conn: AgentConnection | null = null;
const isMac = process.platform === 'darwin';
const defaultUpdateFeed = () => {
  const origin = serverOrigin();
  if (!origin) return '';
  if (isMac) return `${origin}/api/v1/updates/macos${process.arch === 'x64' ? '?channel=intel' : ''}`;
  return `${origin}/api/v1/updates/windows`;
};
const updater = new Updater(
  () => process.env.LUNARIS_UPDATE_URL || settings.updateUrl || defaultUpdateFeed(),
  () => win,
  s => send('updater:state', s),
  async () => {
    saveSettings(settings);
    pi?.killAll();
    await Promise.race([
      Promise.allSettled([mcp.dispose(), conn?.stop(), pi?.shutdown()]),
      new Promise(r => setTimeout(r, 1200)),
    ]);
  },
);

const send = (channel: string, payload?: unknown) => {
  if (win && !win.isDestroyed()) win.webContents.send(channel, payload);
};

// ---------- 窗口 ----------
const initialColors = () => (nativeTheme.shouldUseDarkColors ? { bg: '#262624', symbol: '#ecebe6' } : { bg: '#ffffff', symbol: '#1a1a1a' });

function createWindow() {
  const c = initialColors();
  win = new BrowserWindow({
    width: 1280, height: 840, minWidth: 760, minHeight: 520,
    show: false, backgroundColor: c.bg, title: 'Lunaris',
    icon: path.join(__dirname, '..', 'public', 'icon.png'),
    ...(isMac
      ? { titleBarStyle: 'hiddenInset' as const, trafficLightPosition: { x: 14, y: 12 } }
      : { titleBarStyle: 'hidden' as const, titleBarOverlay: { color: c.bg, symbolColor: c.symbol, height: 40 } }),
    webPreferences: { preload: path.join(__dirname, 'preload.cjs'), contextIsolation: true, sandbox: true, nodeIntegration: false, spellcheck: false },
  });
  if (!process.env.LUNARIS_HIDDEN) win.once('ready-to-show', () => win?.show()); // 自动化测试时不弹窗口
  win.on('closed', () => { closeReader(); win = null; });
  // 任何外链都交给系统浏览器，应用内不导航
  win.webContents.setWindowOpenHandler(({ url }) => { if (/^https?:/i.test(url)) void shell.openExternal(url); return { action: 'deny' }; });
  win.webContents.on('will-navigate', (e, url) => {
    if (isAppUrl(url, appOrigin())) return;
    e.preventDefault();
    if (/^https?:/i.test(url)) void shell.openExternal(url);
  });
  // 页面里的框架（作品预览等）不能跳到主界面的来源
  win.webContents.on('will-frame-navigate', e => {
    if (e.isMainFrame) return;
    try { if (new URL(e.url).origin === appOrigin()) e.preventDefault(); } catch { e.preventDefault(); }
  });
  // 右键菜单：Electron 默认没有，选中的文字右键点不出“复制”。选中文字 / 输入框 / 链接各给一个常用菜单
  win.webContents.on('context-menu', (_e, p) => {
    const items: MenuItemConstructorOptions[] = [];
    const can = p.editFlags;
    if (p.isEditable) items.push({ label: tr('剪切'), role: 'cut', enabled: can.canCut }, { label: tr('复制'), role: 'copy', enabled: can.canCopy }, { label: tr('粘贴'), role: 'paste', enabled: can.canPaste }, { type: 'separator' }, { label: tr('全选'), role: 'selectAll', enabled: can.canSelectAll });
    else if (p.selectionText.trim()) items.push({ label: tr('复制'), role: 'copy' }, { label: tr('全选'), role: 'selectAll' });
    if (p.linkURL) { if (items.length) items.push({ type: 'separator' }); items.push({ label: tr('复制链接地址'), click: () => clipboard.writeText(p.linkURL) }); }
    if (items.length) Menu.buildFromTemplate(items).popup({ window: win! });
  });
  // 页面的来源就是服务器地址：和网页版一样，界面里的 location.origin、相对路径 /api/v1 都是对的
  void win.loadURL((serverOrigin() || DEFAULT_SETTINGS.serverUrl) + '/');
}

const NULL_BODY = new Set([101, 204, 205, 304]);
const MIME_BY_EXT: Record<string, string> = { '.html': 'text/html; charset=utf-8', '.js': 'text/javascript; charset=utf-8', '.css': 'text/css; charset=utf-8', '.png': 'image/png', '.svg': 'image/svg+xml', '.woff2': 'font/woff2', '.woff': 'font/woff', '.json': 'application/json', '.ico': 'image/x-icon' };

/**
 * 拦截发往“服务器地址”的 http(s) 请求：
 *  - /api/v1/*  → 主界面发来的（带页面密钥，见 pageGuard.ts）交给主进程的后端代理：令牌加密保存和刷新、系统代理、不受 CORS 限制；
 *                 其它框架发来的一律不带登录身份，只能取公开图片
 *  - 其他路径   → 用本地打包好的界面文件回应（单页应用，未知路径回到 index.html）
 * 发往其他地址的请求原样放行；本机和内网地址补上浏览器的跨域规则（见 fetchOutside）。
 */
function registerOrigin() {
  const dist = path.join(__dirname, '..', 'dist');
  const handler = async (req: Request): Promise<Response> => {
    const url = new URL(req.url);
    const preview = previews.respond(url);
    if (preview) return preview;
    const direct = (r: Request) => net.fetch(r, { bypassCustomProtocolHandlers: true });
    if (url.origin !== serverOrigin()) return fetchOutside(req, direct);
    if (url.pathname.startsWith('/api/v1/') || url.pathname === '/api/v1') return proxyApi(req, url);
    // 开放 API（/v1）和更新文件（/downloads/）直接交给真实服务器
    if (url.pathname.startsWith('/api/') || url.pathname.startsWith('/v1/') || url.pathname.startsWith('/downloads/')) return fetchOutside(req, direct, true);
    let decodedPath: string;
    try { decodedPath = decodeURIComponent(url.pathname); } catch { return new Response('bad request', { status: 400 }); }
    const rel = decodedPath.replace(/^\/+/, '') || 'index.html';
    const distResolved = path.resolve(dist);
    let file = path.resolve(distResolved, rel);
    if (file !== distResolved && !file.startsWith(distResolved + path.sep)) return new Response('forbidden', { status: 403 });
    if (!fs.existsSync(file) || fs.statSync(file).isDirectory()) file = path.join(distResolved, 'index.html');
    const type = MIME_BY_EXT[path.extname(file).toLowerCase()] ?? 'application/octet-stream';
    return new Response(fs.readFileSync(file), { headers: { 'content-type': type, ...(type.startsWith('text/html') ? { 'content-security-policy': APP_CSP } : {}) } });
  };
  protocol.handle('http', handler);
  protocol.handle('https', handler);
}

async function proxyApi(req: Request, url: URL): Promise<Response> {
  const caller = callerOf(req.method, req.headers.get(PAGE_HEADER), pageKey);
  if (caller === 'deny') return new Response(JSON.stringify({ code: 'forbidden', message: 'forbidden' }), { status: 403, headers: { 'content-type': 'application/json' } });
  const headers: Record<string, string> = {};
  req.headers.forEach((v, k) => { headers[k] = v; });
  const body = req.method === 'GET' || req.method === 'HEAD' ? undefined : new Uint8Array(await req.arrayBuffer());
  const abort = new AbortController();
  req.signal.addEventListener('abort', () => abort.abort());
  return new Promise<Response>(resolve => {
    let ctl: ReadableStreamDefaultController<Uint8Array> | undefined;
    let started = false;
    const stream = new ReadableStream<Uint8Array>({ start(c) { ctl = c; }, cancel() { abort.abort(); } });
    const safe = (f: () => void) => { try { f(); } catch { /* 页面已经取消读取 */ } };
    const sink: FetchSink = {
      head: (status, h) => { started = true; resolve(new Response(NULL_BODY.has(status) ? null : stream, { status, headers: h })); },
      chunk: d => safe(() => ctl?.enqueue(d)),
      end: () => safe(() => ctl?.close()),
    };
    const apiPath = url.pathname.slice('/api/v1'.length);
    // 高级编码（Pi）的本机会话在这台电脑上运行：发消息、确认、建会话（记住文件夹）这三个请求在这里处理，其余照常转发
    const send = async () => {
      if (caller === 'media') return api.proxyPublicMedia({ method: req.method, path: apiPath + url.search, headers }, sink, abort.signal);
      const r = await piIntercept(req.method, apiPath, body, sink, abort.signal);
      if (!r.handled) await api.proxy({ method: req.method, path: apiPath + url.search, headers, body }, r.sink ?? sink, abort.signal, rewriteChatBody, proofHeaders);
    };
    send()
      .catch(e => {
        if (started) safe(() => ctl?.error(e));
        else resolve(new Response(JSON.stringify({ code: 'network', message: tr('网络错误：{0}', (e as Error).message) }), { status: 502, headers: { 'content-type': 'application/json' } }));
      });
  });
}

// ---------- 高级编码（Pi + OpenCode）----------
let pi: PiEngine | null = null;
let opencode: OpenCodeEngine | null = null;

function openCodeBinaryPath(): string | null {
  const exe = process.platform === 'win32' ? 'lunaris.exe' : 'lunaris';
  const candidates = [
    app.isPackaged ? path.join(process.resourcesPath, 'bin', exe) : path.join(app.getAppPath(), 'bin', (process.platform === 'win32' ? 'win' : process.platform === 'darwin' ? 'mac' : process.platform) + '-' + process.arch, exe),
    path.join(os.homedir(), '.local', 'bin', exe),
    path.join(process.env.LOCALAPPDATA || path.join(os.homedir(), 'AppData', 'Local'), 'Lunaris', 'bin', exe),
  ];
  for (const p of candidates) {
    if (fs.existsSync(p) && fs.existsSync(path.join(path.dirname(p), process.platform === 'win32' ? 'lunaris-opencode.exe' : 'lunaris-opencode'))) return p;
  }
  return null;
}

/** Pi 运行时：随安装包附带在 resources/agent；开发时在 windows/desktop/agent（npm ci 装好）。缺任何一块就是不可用。 */
function piRuntime(): PiRuntime | null {
  const dir = app.isPackaged ? path.join(process.resourcesPath, 'agent') : path.join(app.getAppPath(), 'agent');
  const cli = path.join(dir, 'node_modules', '@earendil-works', 'pi-coding-agent', 'dist', 'bundle', 'cli.js');
  const guard = app.isPackaged ? path.join(dir, 'lunaris-guard.ts') : path.join(app.getAppPath(), '..', '..', 'infra', 'sandbox', 'pi', 'lunaris-guard.ts');
  const launcher = path.join(dir, 'launch.mjs');
  if (![cli, guard, launcher].every(f => fs.existsSync(f))) return null;
  return { exec: process.execPath, execIsElectron: true, launcher, cli, guard };
}

const jsonBody = (body: Uint8Array | undefined): any => { try { return body ? JSON.parse(new TextDecoder().decode(body)) : null; } catch { return null; } };

/**
 * 返回 handled=true 表示请求已经由本机处理完（响应已经写进 sink）；否则照常转发（可带一个包装过的 sink，用来在响应里记下新建会话的 id）。
 *  - POST /chats/{id}/messages：本机 Pi 会话 → 在本机运行 Pi，按服务端 SSE 的同名事件流回界面（服务端对这类会话会返回 409）
 *  - POST /chats/{id}/approvals：回答 Pi 的权限确认
 *  - POST /chats：建本机 Pi 会话时记住用户选的文件夹（服务端不保存本机路径）
 */
async function piIntercept(method: string, p: string, body: Uint8Array | undefined, sink: FetchSink, signal: AbortSignal): Promise<{ handled: boolean; sink?: FetchSink }> {
  if ((!pi && !opencode) || method !== 'POST') return { handled: false };
  const msg = /^\/chats\/([^/?]+)\/messages$/.exec(p);
  if (msg) {
    const chatId = decodeURIComponent(msg[1]);
    if (opencode && await opencode.localOpenCode(chatId)) {
      const b = jsonBody(body) ?? {};
      await opencode.handleMessage(chatId, { text: b.text, model: b.model, effort: b.effort, parentId: b.parentId, root: b.root }, sink, signal);
      return { handled: true };
    }
    if (pi && await pi.localPi(chatId)) {
      const b = jsonBody(body) ?? {};
      await pi.handleMessage(chatId, { text: b.text, model: b.model, effort: b.effort, parentId: b.parentId, root: b.root }, sink, signal);
      return { handled: true };
    }
    return { handled: false };
  }
  const ap = /^\/chats\/([^/?]+)\/approvals$/.exec(p);
  if (ap) {
    const b = jsonBody(body);
    const chatId = decodeURIComponent(ap[1]);
    if (b && typeof b.callId === 'string') {
      if (opencode && await opencode.answer(chatId, b.callId, !!b.allow)) {
        sink.head(204, {}); sink.end();
        return { handled: true };
      }
      if (pi && pi.answer(chatId, b.callId, !!b.allow)) {
        sink.head(204, {}); sink.end();
        return { handled: true };
      }
    }
    return { handled: false };
  }
  if (p === '/chats') {
    const b = jsonBody(body);
    const c = b?.code;
    if ((c?.engine === 'pi' || c?.engine === 'opencode') && c.environment === 'local' && typeof c.dir === 'string' && c.dir) {
      const dir = path.resolve(c.dir);
      const isOc = c.engine === 'opencode';
      let status = 0; const parts: Uint8Array[] = [];
      return { handled: false, sink: {
        head: (s, h) => { status = s; sink.head(s, h); },
        chunk: d => { parts.push(d); sink.chunk(d); },
        end: () => {
          sink.end();
          if (status === 200 || status === 201) {
            try {
              const id = JSON.parse(Buffer.concat(parts).toString('utf8')).id;
              if (id) {
                if (isOc) opencode?.rememberDir(String(id), dir);
                else pi?.rememberDir(String(id), dir);
              }
            } catch { /* 响应不是 JSON */ }
          }
        },
      } };
    }
  }
  return { handled: false };
}

// ---------- 本地 Agent ----------
const pendingConfirms = new Map<string, (a: ConfirmAnswer) => void>();

function confirmViaRenderer(call: ToolCall, spec: ToolSpec, req: ConfirmRequest, signal: AbortSignal): Promise<ConfirmAnswer> {
  return new Promise(resolve => {
    if (!win || win.isDestroyed()) return resolve('deny');
    const id = randomBytes(6).toString('hex');
    const done = (a: ConfirmAnswer) => { pendingConfirms.delete(id); resolve(a); };
    pendingConfirms.set(id, done);
    signal.addEventListener('abort', () => done('deny'), { once: true });
    const payload: ConfirmPayload = {
      id, tool: call.tool, label: tr(spec.label || spec.name), title: req.title, detail: req.detail,
      kind: req.kind, alwaysAsk: !!req.alwaysAsk, riskReason: req.riskReason, alwaysLabel: req.alwaysLabel,
    };
    send('agent:confirm', payload);
    if (!win.isFocused()) win.flashFrame(true);
  });
}

const secretEnv = (s: AgentConfig['servers'][number]): Record<string, string> => {
  if (!s.envProtected) return {};
  try { return JSON.parse(unprotect(s.envProtected)); } catch { return {}; }
};
const toMcpConfig = (s: AgentConfig['servers'][number]): McpServerConfig => ({ name: s.name, command: s.command, args: s.args, cwd: s.cwd, enabled: s.enabled, env: secretEnv(s) });
const fromMcpConfig = (c: McpServerConfig): AgentConfig['servers'][number] => ({
  name: c.name, command: c.command, args: c.args, cwd: c.cwd, enabled: c.enabled,
  envKeys: Object.keys(c.env), envProtected: Object.keys(c.env).length ? protect(JSON.stringify(c.env)) : undefined,
});

function agentState(): AgentState {
  const policy = agentCfg.policy;
  const builtinSpecs = [...BUILTIN.map(t => t.spec), ...(pi?.available ? [PI_CODE_SPEC] : [])];
  const tools = builtinSpecs.map(spec => ({ name: spec.name, label: tr(spec.label), description: tr(spec.description), mode: modeFor(policy, spec), mutating: spec.mutating }));
  const servers = agentCfg.servers.map(s => ({
    name: s.name, command: s.command, args: s.args, cwd: s.cwd, enabled: s.enabled, envKeys: s.envKeys,
    running: mcp.isRunning(s.name), error: mcp.errorOf(s.name),
    tools: mcp.toolsOf(s.name).map(t => ({
      name: t.exposedName, toolName: t.toolName, description: t.description,
      mode: policy.modes[t.exposedName] ?? ('ask' as Mode),
    })),
  }));
  return {
    runtimes: runtimeStatus(), enabled: policy.enabled, connection: conn?.state ?? 'off', registered: conn?.registered ?? 0, deviceId: conn?.deviceId,
    deviceName: os.hostname(), error: conn?.lastError || undefined, roots: policy.roots, tools, servers, log: agent.entries.slice(-100).reverse(),
    proto: conn?.proto ?? 2, halted: conn?.halted,
    remote: {
      enabled: !!policy.remote?.enabled, maxMode: policy.remote?.maxMode ?? 'ask',
      // 只列出现在仍然授权的目录；取消授权后远程目录跟着失效
      roots: effectiveRemoteRoots({ enabled: true, roots: policy.remote?.roots ?? [], maxMode: 'ask' }, policy.roots),
      active: agent.remoteClients,
    },
  };
}

let stateTimer: NodeJS.Timeout | undefined;
const publishAgent = () => {
  clearTimeout(stateTimer);
  stateTimer = setTimeout(() => send('agent:state', agentState()), 50);
};

let skillSyncing: Promise<string> | null = null;
/** 把已启用的技能同步到 %APPDATA%\Lunaris\skills；返回给人看的一句话结果 */
function runSkillSync(): Promise<string> {
  skillSyncing ??= (async () => {
    try {
      if (!api.signedIn) return tr('请先登录');
      const r = await syncSkills({ get: (p, h) => api.get(p, h), dir: path.join(app.getPath('userData'), 'skills') });
      const parts = [r.installed && tr('新增 {0}', r.installed), r.updated && tr('更新 {0}', r.updated), r.removed && tr('移除 {0}', r.removed), tr('未变 {0}', r.unchanged)].filter(Boolean);
      return tr('已同步：{0}{1}', parts.join('，'), r.failed.length ? tr('；失败 {0} 个（{1}）', r.failed.length, r.failed.join('；')) : '');
    } catch (e) { return tr('同步失败：{0}', (e as Error).message); }
    finally { skillSyncing = null; }
  })();
  return skillSyncing;
}

async function startAgent() {
  await stopAgent();
  if (!api.signedIn) return;
  const server = settings.serverUrl;
  conn = new AgentConnection({
    server, token: () => api.freshAccessToken(), agent, deviceName: os.hostname(), appVersion: app.getVersion(),
    // 设备 id 与设备密钥按服务器分别保存，密钥用 DPAPI 加密；旧版本留下的 12 位 id 不是 uuid，不会被当成已注册设备
    creds: {
      load: () => {
        const d = agentCfg.devices?.[server];
        if (!d || !isDeviceUuid(d.id)) return undefined;
        try { return { id: d.id, secret: unprotect(d.secret) }; } catch { return undefined; }
      },
      save: c => { (agentCfg.devices ??= {})[server] = { id: c.id, secret: protect(c.secret) }; saveAgentConfig(agentCfg); },
      clear: () => { if (agentCfg.devices?.[server]) { delete agentCfg.devices[server]; saveAgentConfig(agentCfg); } },
    },
    state: () => deviceState(agentCfg.policy.remote, agentCfg.policy.roots, app.getVersion()),
    legacyId: agentCfg.deviceIds[server],
    onLegacyId: id => { agentCfg.deviceIds[server] = id; saveAgentConfig(agentCfg); publishAgent(); },
  });
  conn.onChange = publishAgent;
  if (agentCfg.policy.enabled) conn.start();
  for (const s of agentCfg.servers.filter(x => x.enabled && !mcp.isRunning(x.name)))
    mcp.start(toMcpConfig(s)).catch(() => {});
  publishAgent();
}

async function stopAgent() {
  const c = conn;
  conn = null;
  await c?.stop();
  publishAgent();
}

/** 任务栏上的小圆点：有远程调用在执行时亮橙色 */
function remoteIcon() {
  const n = 16, buf = Buffer.alloc(n * n * 4);
  for (let y = 0; y < n; y++) for (let x = 0; x < n; x++) {
    const inside = (x - 7.5) ** 2 + (y - 7.5) ** 2 <= 7 ** 2, o = (y * n + x) * 4;
    if (inside) { buf[o] = 0x1f; buf[o + 1] = 0x7a; buf[o + 2] = 0xf0; buf[o + 3] = 0xff; } // BGRA：橙色
  }
  return nativeImage.createFromBitmap(buf, { width: n, height: n });
}
let remoteWasActive = false;
function updateRemoteIndicator() {
  const clients = agent.remoteClients, active = clients.length > 0;
  if (win && !win.isDestroyed()) {
    if (process.platform === 'win32') win.setOverlayIcon(active ? remoteIcon() : null, active ? tr('正在被远程读取') : '');
    else if (isMac) app.dock?.setBadge(active ? '●' : '');
  }
  if (active && !remoteWasActive) {
    new Notification({ title: 'Lunaris', body: tr('{0} 正在远程读取这台电脑（可在窗口顶部点“停止”）', clients.join('、')) }).show();
    if (win && !win.isDestroyed()) win.flashFrame(true);
  }
  remoteWasActive = active;
}

const reRegister = () => { conn?.register(); conn?.reportState(); publishAgent(); };

/** 弹出文件夹选择框并授权（授权整个磁盘要二次确认）。返回选中的文件夹，取消或拒绝时为 null。 */
async function addRootInteractive(): Promise<string | null> {
  const r = await dialog.showOpenDialog(win!, { properties: ['openDirectory'], title: tr('选择允许 AI 访问的文件夹') });
  if (r.canceled) return null;
  const full = path.resolve(r.filePaths[0]);
  if (path.parse(full).root.toLowerCase() === full.toLowerCase()) {
    const c = await dialog.showMessageBox(win!, { type: 'warning', message: tr('授权整个磁盘？'), detail: tr('你选择了 {0}，AI 将能访问整个磁盘。建议只授权具体的项目文件夹。', full), buttons: [tr('取消'), tr('仍然授权')], defaultId: 0, cancelId: 0 });
    if (c.response !== 1) return null;
  }
  if (!agentCfg.policy.roots.some(x => x.toLowerCase() === full.toLowerCase())) agentCfg.policy.roots.push(full);
  saveAgentConfig(agentCfg);
  reRegister();
  return full;
}

/** AI 第一次要操作文件或运行命令、但还没授权任何文件夹：说明原因，请用户选一个（同一时刻只弹一个）。 */
let askingRoot: Promise<void> | null = null;
function askForRoot(): Promise<void> {
  askingRoot ??= (async () => {
    if (!win || win.isDestroyed()) return;
    win.show(); win.focus();
    const c = await dialog.showMessageBox(win, { type: 'question', title: tr('AI 请求操作这台电脑'), message: tr('AI 想在这台电脑上读写文件或运行命令'), detail: tr('请先选择一个允许它访问的文件夹。它只能在这个文件夹里读写、运行命令，每一步写入或执行前仍会问你。'), buttons: [tr('选择文件夹…'), tr('拒绝')], defaultId: 0, cancelId: 1 });
    if (c.response === 0) await addRootInteractive();
  })().finally(() => { askingRoot = null; });
  return askingRoot;
}

/** 聊天请求：本机工具开着且 Agent 在线时，告诉服务端把工具调用发给这台电脑。 */
function rewriteChatBody(text: string): string {
  if (!settings.desktopTools || conn?.state !== 'online' || !conn.registered) return text;
  try {
    const body = JSON.parse(text);
    // 界面选了另一台电脑（远程）：原样放行，不加 desktop:true，也不覆盖请求里的 deviceId
    if (typeof body.deviceId === 'string' && body.deviceId && body.deviceId !== conn.deviceId) return text;
    return JSON.stringify({ ...body, desktop: true, deviceId: conn.deviceId, ...(conn.localToken ? { deviceProof: conn.localToken } : {}) });
  } catch { return text; }
}

/** 证明“这个请求来自这台电脑自己的客户端”：本连接专用的 localToken，随每个发往服务器的请求带上（Code 本机会话也靠它）。 */
const proofHeaders = (): Record<string, string> => (conn?.state === 'online' && conn.localToken ? { 'X-Device-Proof': conn.localToken } : {});

// 从终端启动、终端先关掉时，写日志会得到 EPIPE；不处理就会弹“主进程出错”
for (const s of [process.stdout, process.stderr]) s?.on?.('error', () => {});

// ---------- IPC ----------
let saveTimer: NodeJS.Timeout | undefined;
const saveSoon = () => { clearTimeout(saveTimer); saveTimer = setTimeout(() => saveSettings(settings), 200); };

// 只接受主窗口顶层框架的调用：预览框架、被导航走的页面都不行
const trusted = (e: IpcMainEvent | IpcMainInvokeEvent) => isTrustedSender(e, win && !win.isDestroyed() ? win.webContents : null, appOrigin());
const ipc = {
  handle: (channel: string, fn: (e: IpcMainInvokeEvent, ...args: any[]) => unknown) =>
    ipcMain.handle(channel, (e, ...args) => { if (!trusted(e)) throw new Error('forbidden'); return fn(e, ...args); }),
  on: (channel: string, fn: (e: IpcMainEvent, ...args: any[]) => void) =>
    ipcMain.on(channel, (e, ...args) => { if (trusted(e)) fn(e, ...args); }),
};

function registerIpc() {
  ipc.handle('app:info', () => ({ version: app.getVersion(), platform: process.platform, hostname: os.hostname() }));
  ipc.handle('app:boot', () => ({ settings, signedIn: api.signedIn, userId: api.userId, pageKey }));
  ipc.handle('preview:put', (_e, html: string) => previews.put(String(html)));

  ipc.handle('settings:update', async (_e, patch: Partial<AppSettings>) => {
    const serverChanged = patch.serverUrl !== undefined && patch.serverUrl.trim().replace(/\/+$/, '') !== settings.serverUrl;
    if (patch.serverUrl !== undefined) patch.serverUrl = patch.serverUrl.trim().replace(/\/+$/, '');
    delete patch.prefs;
    settings = { ...settings, ...patch };
    saveSettings(settings);
    if (serverChanged) {
      // 页面来源跟着服务器地址走，换地址需要重启应用才能完整生效
      await stopAgent();
      app.relaunch();
      app.exit(0);
    }
    return settings;
  });
  ipc.on('prefs:set', (_e, key: string, value: string) => { settings.prefs[String(key)] = String(value); saveSoon();
    if (key === 'ui.lang') { setUiLang(String(value), app.getPreferredSystemLanguages?.().length ? app.getPreferredSystemLanguages() : [app.getLocale()]); if (isMac) setMacMenu(); }
  });
  ipc.on('prefs:remove', (_e, key: string) => { delete settings.prefs[String(key)]; saveSoon(); });

  ipc.handle('auth:clear', () => api.clear());
  ipc.handle('oauth:google', (_, provider: string) => nativeGoogleLogin({ provider: ['github','wechat','qq'].includes(provider) ? provider : 'google', origin: serverOrigin() || DEFAULT_SETTINGS.serverUrl, openExternal: url => shell.openExternal(url) }));

  ipc.handle('shell:open-external', async (_e, url: string) => {
    if (/^(https?:|mailto:)/i.test(url)) await shell.openExternal(url);
  });

  ipc.on('win:set-overlay', (_e, color: string, symbol: string) => {
    if (!/^#[0-9a-f]{6}$/i.test(color) || !/^#[0-9a-f]{6}$/i.test(symbol)) return;
    win?.setBackgroundColor(color);
    if (!isMac) win?.setTitleBarOverlay({ color, symbolColor: symbol });
  });


  // 应用菜单：和 Claude / ChatGPT 桌面端一样，左上角一个菜单按钮弹出系统菜单
  ipc.on('menu:app', (_e, x: number, y: number) => {
    const template: MenuItemConstructorOptions[] = [
      { label: tr('文件'), submenu: [
        { label: tr('本地 Agent 与连接器…'), accelerator: 'Ctrl+Shift+,', click: () => send('shell:open', 'agent') },
        { label: tr('服务器地址…'), click: () => send('shell:open', 'server') },
        { type: 'separator' },
        { label: tr('退出'), role: 'quit' },
      ] },
      { label: tr('编辑'), submenu: [
        { label: tr('撤销'), role: 'undo' }, { label: tr('重做'), role: 'redo' }, { type: 'separator' },
        { label: tr('剪切'), role: 'cut' }, { label: tr('复制'), role: 'copy' }, { label: tr('粘贴'), role: 'paste' }, { label: tr('全选'), role: 'selectAll' },
      ] },
      { label: tr('视图'), submenu: [
        { label: tr('重新加载'), role: 'reload' }, { label: tr('强制重新加载'), role: 'forceReload' }, { type: 'separator' },
        { label: tr('实际大小'), role: 'resetZoom' }, { label: tr('放大'), role: 'zoomIn' }, { label: tr('缩小'), role: 'zoomOut' }, { type: 'separator' },
        { label: tr('全屏'), role: 'togglefullscreen' }, { type: 'separator' }, { label: tr('开发者工具'), role: 'toggleDevTools' },
      ] },
      { label: tr('帮助'), submenu: [
        { label: tr('检查更新…'), click: () => void updater.check(true) },
        { type: 'separator' },
        { label: tr('关于 Lunaris（{0}）', app.getVersion()), click: () => void dialog.showMessageBox(win!, { type: 'info', title: tr('关于 Lunaris'), message: 'Lunaris', detail: tr('版本 {0}\nElectron {1} · Chromium {2}\n\n高级编码：Powered by Pi (MIT)', app.getVersion(), process.versions.electron, process.versions.chrome), buttons: [tr('好'), tr('开源许可…')], defaultId: 0, cancelId: 0 }).then(r => { if (r.response === 1) { const lic = path.join(app.isPackaged ? path.join(process.resourcesPath, 'agent') : path.join(app.getAppPath(), 'agent'), 'LICENSE-pi.txt'); if (fs.existsSync(lic)) void shell.openPath(lic); } }) },
      ] },
    ];
    Menu.buildFromTemplate(template).popup({ window: win ?? undefined, x: Math.round(x), y: Math.round(y) });
  });

  // 本地 Agent
  ipc.handle('agent:get', () => agentState());
  ipc.handle('agent:set-enabled', async (_e, on: boolean) => {
    agentCfg.policy.enabled = on;
    saveAgentConfig(agentCfg);
    if (on) await startAgent(); else await stopAgent();
  });
  ipc.handle('agent:add-root', async () => { await addRootInteractive(); });
  ipc.handle('agent:pick-folder', () => addRootInteractive());
  ipc.handle('import:scan', () => scanLocalImportSources());
  ipc.handle('import:read-source', (_e, sourceId: LocalImportSource['id']) => readLocalImportSource(sourceId));
  ipc.handle('import:pick-folder', async () => {
    const r = await dialog.showOpenDialog(win!, { properties: ['openDirectory'], title: tr('选择包含对话或项目的本地目录') });
    if (r.canceled || !r.filePaths[0]) return null;
    return readLocalImportFolder(r.filePaths[0]);
  });
  ipc.handle('updater:get', () => updater.getState());
  ipc.handle('updater:check', (_e, manual?: boolean) => updater.check(!!manual));
  ipc.handle('updater:install', () => updater.install());
  ipc.handle('agent:remove-root', (_e, root: string) => {
    agentCfg.policy.roots = agentCfg.policy.roots.filter(r => r !== root);
    saveAgentConfig(agentCfg);
    reRegister();
  });
  // 远程控制设置：开关、允许远程访问的目录（必须是已授权目录的子集）、远程上限
  ipc.handle('agent:set-remote', (_e, patch: Partial<RemoteConfig>) => {
    const r = (agentCfg.policy.remote ??= defaultRemote());
    if (typeof patch.enabled === 'boolean') r.enabled = patch.enabled;
    if (Array.isArray(patch.roots)) r.roots = patch.roots.filter(x => typeof x === 'string' && agentCfg.policy.roots.includes(x));
    if (patch.maxMode === 'plan' || patch.maxMode === 'ask' || patch.maxMode === 'auto') r.maxMode = patch.maxMode;
    saveAgentConfig(agentCfg);
    if (!r.enabled) conn?.cancelRemote();
    conn?.reportState();
    publishAgent();
  });
  // 顶部横条 / 托盘的“停止”：关掉远程控制并取消在途的远程调用
  ipc.handle('agent:stop-remote', () => {
    const r = (agentCfg.policy.remote ??= defaultRemote());
    r.enabled = false;
    saveAgentConfig(agentCfg);
    conn?.cancelRemote();
    conn?.reportState();
    publishAgent();
  });
  // 被解绑 / 被别处顶掉后不会自动重连，用户点“重新连接”
  ipc.handle('agent:reconnect', () => startAgent());
  ipc.handle('agent:set-mode', (_e, tool: string, mode: Mode) => {
    agentCfg.policy.modes[tool] = mode;
    saveAgentConfig(agentCfg);
    reRegister();
  });
  // 添加本机 MCP 就是在这台电脑上长期运行一条命令：由主进程弹窗确认，网页内容即使被注入脚本也代替不了用户点击
  const confirmMcp = async (list: Pick<McpServerConfig, 'name' | 'command' | 'args' | 'env'>[]): Promise<boolean> => {
    const fresh = list.filter(c => {
      const old = agentCfg.servers.find(s => s.name === c.name);
      return !old || old.command !== c.command || JSON.stringify(old.args) !== JSON.stringify(c.args) || Object.keys(c.env).length > 0;
    });
    if (!fresh.length) return true;
    const detail = fresh.map(c => `${c.name}: ${[c.command, ...c.args].join(' ')}${Object.keys(c.env).length ? `\n  env: ${Object.keys(c.env).join(', ')}` : ''}`).join('\n\n');
    const opts = { type: 'warning' as const, title: tr('添加本机 MCP 服务器'), message: tr('允许在这台电脑上运行下面的命令吗？'), detail: tr('只添加你信任的来源。') + '\n\n' + detail.slice(0, 4000), buttons: [tr('取消'), tr('允许并启动')], defaultId: 0, cancelId: 0, noLink: true };
    const r = win && !win.isDestroyed() ? await dialog.showMessageBox(win, opts) : await dialog.showMessageBox(opts);
    return r.response === 1;
  };
  ipc.handle('agent:mcp-add', async (_e, input: { json?: string; form?: { name: string; command: string; args: string[]; env: Record<string, string>; replacing?: string } }) => {
    const before = [...agentCfg.servers];
    let configs: McpServerConfig[] = [];
    let skipped: string[] = [];
    if (input.json?.trim()) {
      ({ servers: configs, skipped } = parseMcpServers(input.json));
      if (!(await confirmMcp(configs))) return { skipped: [], errors: [tr('已取消，没有添加')] };
    } else if (input.form) {
      const f = input.form;
      if (!f.name.trim() || !f.command.trim()) throw new Error(tr('名称和命令必填'));
      if (!(await confirmMcp([{ name: f.name.trim(), command: f.command.trim(), args: f.args, env: f.env }]))) return { skipped: [], errors: [tr('已取消，没有添加')] };
      let env = f.env;
      // 编辑时没有重新填写环境变量，就保留原来的
      const old = agentCfg.servers.find(s => s.name === (f.replacing ?? f.name));
      if (f.replacing && f.replacing !== f.name.trim()) forgetModes(f.replacing, agentCfg.policy.modes);
      if (Object.keys(env).length === 0 && old) env = secretEnv(old);
      configs = [{ name: f.name.trim(), command: f.command.trim(), args: f.args, env, enabled: true }];
      if (f.replacing && f.replacing !== f.name) await mcp.stop(f.replacing);
      if (f.replacing) agentCfg.servers = agentCfg.servers.filter(s => s.name !== f.replacing);
    }
    const errors: string[] = [];
    for (const c of configs) {
      // 同名但命令不同就是另一个服务器：以前的“总是允许”不能沿用
      const prev = before.find(s => s.name === c.name);
      if (!prev || prev.command !== c.command || JSON.stringify(prev.args) !== JSON.stringify(c.args)) forgetModes(c.name, agentCfg.policy.modes);
      agentCfg.servers = agentCfg.servers.filter(s => s.name !== c.name);
      agentCfg.servers.push(fromMcpConfig(c));
      saveAgentConfig(agentCfg);
      try { await mcp.start(c); } catch (e) { errors.push((e as Error).message); }
    }
    reRegister();
    return { skipped, errors };
  });
  ipc.handle('agent:install-cli', () => opencode ? opencode.installCliToPath() : { ok: false, message: tr('OpenCode 引擎未初始化') });
  ipc.handle('agent:mcp-remove', async (_e, name: string) => {
    forgetModes(name, agentCfg.policy.modes);
    agentCfg.servers = agentCfg.servers.filter(s => s.name !== name);
    saveAgentConfig(agentCfg);
    await mcp.stop(name);
    reRegister();
  });
  const startServer = async (name: string): Promise<string | null> => {
    const s = agentCfg.servers.find(x => x.name === name);
    if (!s) return null;
    try { await mcp.start(toMcpConfig(s)); return null; } catch (e) { return (e as Error).message; }
  };
  ipc.handle('agent:mcp-toggle', async (_e, name: string, on: boolean) => {
    const s = agentCfg.servers.find(x => x.name === name);
    if (!s) return null;
    s.enabled = on;
    saveAgentConfig(agentCfg);
    const err = on ? await startServer(name) : (await mcp.stop(name), null);
    reRegister();
    return err;
  });
  ipc.handle('agent:mcp-restart', async (_e, name: string) => { const err = await startServer(name); reRegister(); return err; });
  ipc.handle('agent:install-runtime', async (_e, id: 'bun' | 'uv'): Promise<string | null> => {
    if (id !== 'bun' && id !== 'uv') return tr('未知的运行时');
    try {
      await installRuntime(id, { fetch: (u, init) => net.fetch(u, { ...init, bypassCustomProtocolHandlers: true }), mirror: settings.githubMirror, onProgress: text => send('agent:runtime-progress', { id, text }) });
      publishAgent();
      return null;
    } catch (e) { return (e as Error).message; }
  });
  ipc.handle('skills:sync', () => runSkillSync());
  ipc.on('agent:confirm-answer', (_e, id: string, answer: ConfirmAnswer) => pendingConfirms.get(id)?.(answer));
}

// ---------- 启动 ----------
app.on('second-instance', (_e, argv) => { if (win) { if (win.isMinimized()) win.restore(); win.focus(); } handleDeepLink(deepLinkFromArgv(argv)); });
app.on('open-url', (e, url) => { e.preventDefault(); handleDeepLink(url); });
app.on('activate', () => { if (!win) createWindow(); else win.focus(); });
app.on('window-all-closed', () => { if (!isMac) app.quit(); });
let quitAfterPi = false;
app.on('before-quit', e => {
  closeBrowserControl();
  saveSettings(settings); void mcp.dispose(); void conn?.stop();
  if (quitAfterPi || (!pi?.active && !opencode?.active)) { pi?.killAll(); opencode?.killAll(); return; }
  // 高级编码：先同步结束所有 Pi / OpenCode 进程树，再等撤销代理令牌的请求发完（最多 3 秒），否则令牌会一直有效到过期
  e.preventDefault();
  quitAfterPi = true;
  pi?.killAll();
  opencode?.killAll();
  void Promise.race([Promise.all([pi?.shutdown(), opencode?.shutdown()]), new Promise(r => setTimeout(r, 3000))]).finally(() => app.quit());
});

app.whenReady().then(() => {
  setUiLang(settings.prefs['ui.lang'], app.getPreferredSystemLanguages?.().length ? app.getPreferredSystemLanguages() : [app.getLocale()]); // 界面里选的语言，否则跟随系统
  agentCfg = loadAgentConfig();
  agentCfg.policy.remote ??= defaultRemote(); // 旧的配置文件没有远程设置：默认关
  if (process.env.LUNARIS_THEME === 'dark' || process.env.LUNARIS_THEME === 'light') nativeTheme.themeSource = process.env.LUNARIS_THEME;
  setRuntimeDir(path.join(app.getPath('userData'), 'runtimes'));
  setPageReader(readPublicPage);
  setBrowserController(controlBrowser);
  setComputerController(runComputerUse);
  setOpenExternal(url => shell.openExternal(url));
  Api.client = `${isMac ? 'Lunaris-macOS' : 'Lunaris-Windows'}/${app.getVersion()}`;
  api = new Api(() => settings.serverUrl, {
    fetch: (url, init) => net.fetch(url, { ...init, bypassCustomProtocolHandlers: true } as RequestInit & { bypassCustomProtocolHandlers: boolean }),
    loadTokens, saveTokens, loadAccounts, saveAccounts,
    isListed: id => { try { return JSON.parse(settings.prefs[ACCOUNTS_KEY] ?? 'null')?.accounts?.some((a: { userId?: string }) => a?.userId === id) ?? false; } catch { return false; } },
  });
  if (settings.prefs[ACCOUNTS_KEY]) { settings.prefs[ACCOUNTS_KEY] = api.adoptAccounts(settings.prefs[ACCOUNTS_KEY]); saveSettings(settings); }
  pi = new PiEngine({
    origin: () => settings.serverUrl.replace(/\/+$/, ''),
    authed: (method, p, body) => api.request(method, p, body),
    fetch: (url, init) => net.fetch(url, { ...init, bypassCustomProtocolHandlers: true } as RequestInit & { bypassCustomProtocolHandlers: boolean }),
    runtime: piRuntime,
    dataDir: () => path.join(app.getPath('userData'), 'agent'),
    deviceId: () => conn?.deviceId,
    clientName: `Lunaris Desktop ${app.getVersion()}`,
    isRootAuthorized: dir => agentCfg.policy.roots.some(r => isInside([r], dir)),
    log: (...a) => console.error('[pi]', ...a),
  });
  opencode = new OpenCodeEngine({
    origin: () => settings.serverUrl.replace(/\/+$/, ''),
    authed: (method, p, body) => api.request(method, p, body),
    fetch: (url, init) => net.fetch(url, { ...init, bypassCustomProtocolHandlers: true } as RequestInit & { bypassCustomProtocolHandlers: boolean }),
    binaryPath: openCodeBinaryPath,
    dataDir: () => path.join(app.getPath('userData'), 'agent'),
    deviceId: () => conn?.deviceId,
    clientName: `Lunaris Desktop ${app.getVersion()}`,
    isRootAuthorized: dir => agentCfg.policy.roots.some(r => isInside([r], dir)),
    log: (...a) => console.error('[opencode]', ...a),
  });
  api.onSignedOut = () => { send('auth:signed-out'); void stopAgent(); void pi?.shutdown({ revoke: false }); void opencode?.shutdown({ revoke: false }); };
  api.onLogin = () => { void startAgent(); void runSkillSync(); };
  api.onLogout = () => { void stopAgent(); void pi?.shutdown({ revoke: false }); void opencode?.shutdown({ revoke: false }); };
  agent = new LocalAgent(agentCfg.policy, mcp, confirmViaRenderer);
  if (pi.available) {
    agent.piExecutor = (req, sig) => pi!.runSubtask(req, sig);
  }
  agent.onLog = publishAgent;
  agent.ensureRoot = askForRoot;
  agent.onRemoteChange = () => { publishAgent(); updateRemoteIndicator(); };
  agent.onPolicyChanged = () => { saveAgentConfig(agentCfg); reRegister(); };
  mcp.onChange = publishAgent;
  // 下载（导出数据、记忆、用量 CSV 等）：直接存进“下载”文件夹，重名自动加序号，完成后通知，点通知打开所在位置
  session.defaultSession.on('will-download', (_e, item) => {
    const dir = app.getPath('downloads');
    const base = item.getFilename().replace(/[<>:"/\|?*]/g, '_') || 'download';
    const ext = path.extname(base);
    let target = path.join(dir, base);
    for (let n = 2; fs.existsSync(target); n++) target = path.join(dir, `${path.basename(base, ext)} (${n})${ext}`);
    item.setSavePath(target);
    item.once('done', (_ev, state) => {
      if (state !== 'completed') return;
      const n = new Notification({ title: tr('已下载'), body: target });
      n.on('click', () => shell.showItemInFolder(target));
      n.show();
    });
  });
  registerOrigin();
  updater.start();
  // 权限：只允许主界面自己用麦克风（听写）和剪贴板；摄像头、定位、通知等一律拒绝，预览框架什么都不给
  const allow = (permission: string, details?: { mediaTypes?: string[] }) =>
    permission === 'clipboard-sanitized-write' || permission === 'clipboard-read' || permission === 'fullscreen' ||
    (permission === 'media' && (details?.mediaTypes ?? []).every(t => t === 'audio'));
  session.defaultSession.setPermissionRequestHandler((_wc, permission, cb, details) => cb(details.isMainFrame && allow(permission, details as { mediaTypes?: string[] })));
  session.defaultSession.setPermissionCheckHandler((_wc, permission, _origin, details) => details.isMainFrame && allow(permission, details as { mediaTypes?: string[] }));
  registerIpc();
  if (isMac) setMacMenu();
  if (app.isPackaged) app.setAsDefaultProtocolClient('lunaris');
  createWindow();
  if (pendingInvite) { const c = pendingInvite; pendingInvite = null; applyInvite(c); }
  if (process.env.LUNARIS_DEBUG_BREAK_TOKEN) api.debugBreakAccessToken();
  if (api.signedIn) void startAgent();
  if (process.env.LUNARIS_AUTOMATION && win) void runAutomation(win, process.env.LUNARIS_AUTOMATION, () => app.quit());
});

function setMacMenu() {
    const aboutDetail = tr('版本 {0}\nElectron {1} · Chromium {2}\n\n高级编码：Powered by Pi (MIT)', app.getVersion(), process.versions.electron, process.versions.chrome);
    Menu.setApplicationMenu(Menu.buildFromTemplate([
      {
        label: 'Lunaris',
        submenu: [
          { label: tr('关于 Lunaris（{0}）', app.getVersion()), click: () => void dialog.showMessageBox(win!, { type: 'info', title: tr('关于 Lunaris'), message: 'Lunaris', detail: aboutDetail, buttons: [tr('好')] }) },
          { label: tr('检查更新…'), click: () => void updater.check(true) },
          { type: 'separator' },
          { label: tr('本地 Agent 与连接器…'), accelerator: 'CommandOrControl+Shift+,', click: () => send('shell:open', 'agent') },
          { label: tr('服务器地址…'), click: () => send('shell:open', 'server') },
          { type: 'separator' },
          { role: 'hide', label: tr('隐藏 Lunaris') },
          { role: 'hideOthers', label: tr('隐藏其他') },
          { role: 'unhide', label: tr('全部显示') },
          { type: 'separator' },
          { role: 'quit', label: tr('退出 Lunaris') },
        ],
      },
      {
        label: tr('编辑'),
        submenu: [
          { role: 'undo', label: tr('撤销') }, { role: 'redo', label: tr('重做') }, { type: 'separator' },
          { role: 'cut', label: tr('剪切') }, { role: 'copy', label: tr('复制') }, { role: 'paste', label: tr('粘贴') },
          { role: 'pasteAndMatchStyle', label: tr('粘贴并匹配样式') }, { role: 'selectAll', label: tr('全选') },
        ],
      },
      {
        label: tr('视图'),
        submenu: [
          { role: 'reload', label: tr('重新加载') }, { role: 'forceReload', label: tr('强制重新加载') }, { type: 'separator' },
          { role: 'resetZoom', label: tr('实际大小') }, { role: 'zoomIn', label: tr('放大') }, { role: 'zoomOut', label: tr('缩小') }, { type: 'separator' },
          { role: 'togglefullscreen', label: tr('切换全屏') }, { type: 'separator' }, { role: 'toggleDevTools', label: tr('开发者工具') },
        ],
      },
      {
        label: tr('窗口'),
        submenu: [
          { role: 'minimize', label: tr('最小化') }, { role: 'zoom', label: tr('缩放') }, { type: 'separator' }, { role: 'close', label: tr('关闭窗口') },
        ],
      },
    ]));
}
