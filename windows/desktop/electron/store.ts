import { app, safeStorage } from 'electron';
import { createHash } from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import type { Mode } from './agent/types.ts';
import type { McpServerConfig } from './agent/mcp.ts';
import type { RemoteConfig } from './agent/remote.ts';
import type { Tokens } from './api.ts';

export interface Settings {
  serverUrl: string;
  desktopTools: boolean;
  githubMirror: string;
  updateUrl: string;
  prefs: Record<string, string>;
  /** 已做过“旧本机测试地址 → 线上默认地址”的一次性迁移（见 serverMigrate.ts） */
  serverMigrated?: boolean;
}

export const DEFAULT_SETTINGS: Settings = {
  serverUrl: process.env.LUNARIS_BUILD_SERVER || 'http://127.0.0.1:8080',
  desktopTools: true,
  githubMirror: '',
  updateUrl: '',
  prefs: {},
};

export interface AgentConfig {
  policy: { roots: string[]; modes: Record<string, Mode>; enabled: boolean; remote?: RemoteConfig };
  /** MCP 服务器；env 用 Windows DPAPI 加密后以 Base64 保存 */
  servers: Array<Omit<McpServerConfig, 'env'> & { envKeys: string[]; envProtected?: string }>;
  /** proto=1（旧协议）退回时用的设备 id，按服务器分别保存 */
  deviceIds: Record<string, string>;
  /** 已注册设备的 id 与设备密钥（密钥用 DPAPI 加密），按服务器分别保存 */
  devices?: Record<string, { id: string; secret: string }>;
}

const dataDir = () => app.getPath('userData');
const readJson = <T,>(file: string, fallback: T): T => {
  try { return { ...fallback, ...JSON.parse(fs.readFileSync(file, 'utf8')) }; } catch { return fallback; }
};
const writeJson = (file: string, v: unknown) => {
  fs.mkdirSync(path.dirname(file), { recursive: true });
  // 先写临时文件再替换，避免崩溃时留下半个文件
  const tmp = file + '.tmp';
  fs.writeFileSync(tmp, JSON.stringify(v, null, 2));
  fs.renameSync(tmp, file);
};

export const loadSettings = (): Settings => readJson(path.join(dataDir(), 'settings.json'), DEFAULT_SETTINGS);
export const saveSettings = (s: Settings) => writeJson(path.join(dataDir(), 'settings.json'), s);

export const loadAgentConfig = (): AgentConfig =>
  readJson<AgentConfig>(path.join(dataDir(), 'agent.json'), { policy: { roots: [], modes: {}, enabled: true }, servers: [], deviceIds: {} });
export const saveAgentConfig = (c: AgentConfig) => writeJson(path.join(dataDir(), 'agent.json'), c);

/** 用系统凭据（Windows DPAPI，当前用户）加解密；不可用时退回明文（只会发生在没有系统加密的环境）。 */
export function protect(plain: string): string {
  return safeStorage.isEncryptionAvailable() ? 'e:' + safeStorage.encryptString(plain).toString('base64') : 'p:' + Buffer.from(plain).toString('base64');
}
export function unprotect(value: string): string {
  const raw = Buffer.from(value.slice(2), 'base64');
  return value.startsWith('e:') ? safeStorage.decryptString(raw) : raw.toString('utf8');
}

const tokenFile = (server: string, suffix = '') =>
  path.join(dataDir(), 'tokens', createHash('sha256').update(server).digest('hex').slice(0, 16) + suffix + '.bin');

// 系统加密不可用时，登录令牌只留在内存里（重启后需要重新登录），不把明文写进磁盘
const memory = new Map<string, string>();
function readSecret(f: string): string {
  const m = memory.get(f);
  if (m !== undefined) return m;
  const raw = fs.readFileSync(f, 'utf8'), plain = unprotect(raw);
  if (raw.startsWith('p:')) writeSecret(f, plain); // 旧版本留下的明文：能加密就改成加密，不能就从磁盘删掉
  return plain;
}
function writeSecret(f: string, plain: string) {
  if (!safeStorage.isEncryptionAvailable()) { memory.set(f, plain); fs.rmSync(f, { force: true }); return; }
  memory.delete(f);
  fs.mkdirSync(path.dirname(f), { recursive: true });
  fs.writeFileSync(f, protect(plain));
}
const dropSecret = (f: string) => { memory.delete(f); fs.rmSync(f, { force: true }); };

export function loadTokens(server: string): Tokens | null {
  try { return JSON.parse(readSecret(tokenFile(server))); } catch { return null; }
}
export function saveTokens(server: string, t: Tokens | null) {
  const f = tokenFile(server);
  if (!t) return dropSecret(f);
  writeSecret(f, JSON.stringify(t));
}

/** 其它已保存账号的刷新令牌（用户 ID → 刷新令牌），按服务器分开、加密保存 */
export function loadAccounts(server: string): Record<string, string> {
  try { return JSON.parse(readSecret(tokenFile(server, '-accounts'))) ?? {}; } catch { return {}; }
}
export function saveAccounts(server: string, a: Record<string, string>) {
  const f = tokenFile(server, '-accounts');
  if (!Object.keys(a).length) return dropSecret(f);
  writeSecret(f, JSON.stringify(a));
}
