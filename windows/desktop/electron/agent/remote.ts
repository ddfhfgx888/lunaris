import { createHash, createHmac } from 'node:crypto';
import path from 'node:path';

// 远程控制（协议见仓库 api/CHANGES.md 第 50 节）：本文件只放不依赖 Electron 的纯逻辑，方便单测。

/** 阶段 1 远程只放行只读工具。 */
export const REMOTE_READ_TOOLS: ReadonlySet<string> = new Set(['fs_list', 'fs_read']);

export type RemoteMode = 'plan' | 'ask' | 'auto';

export interface RemoteConfig {
  /** “允许从其他设备远程控制这台电脑”开关，默认开（产品决定）；但远程目录默认一个不勾，不勾选之前别的设备读不到任何东西 */
  enabled: boolean;
  /** 允许远程访问的目录（必须是已授权目录的子集）；默认一个不勾 */
  roots: string[];
  /** 电脑端允许的最高远程档，默认 ask；阶段 1 实际只有只读 */
  maxMode: RemoteMode;
}

export const defaultRemote = (): RemoteConfig => ({ enabled: true, roots: [], maxMode: 'ask' });

export interface RemoteOrigin { remote?: boolean; client?: string; clientName?: string; chatId?: string; userText?: string }

/** sig = hex(HMAC-SHA256(SHA-256(deviceSecret), nonce + deviceId))；nonce 用 hello 里的 base64 原文。 */
export function deviceSig(secret: string, nonce: string, deviceId: string): string {
  const key = createHash('sha256').update(secret, 'utf8').digest();
  return createHmac('sha256', key).update(nonce + deviceId, 'utf8').digest('hex');
}

const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;
/** 旧版本保存的 12 位设备 id 不是 uuid，proto=2 不能用。 */
export const isDeviceUuid = (s: string | undefined): s is string => !!s && UUID.test(s);

const win = process.platform === 'win32';
const norm = (p: string) => (win ? p.toLowerCase() : p);

/** 远程目录 = 勾选过的目录 ∩ 现在仍然授权的目录（本机取消授权后立即失效）。 */
export function effectiveRemoteRoots(remote: RemoteConfig | undefined, localRoots: string[]): string[] {
  if (!remote?.enabled) return [];
  const local = new Set(localRoots.map(r => norm(path.resolve(r))));
  return remote.roots.filter(r => local.has(norm(path.resolve(r))));
}

/** 目录 id：由路径稳定生成，只有 id 与显示名会发给服务端（不传完整路径）。 */
export const rootId = (full: string) => 'r' + createHash('sha256').update(norm(path.resolve(full))).digest('hex').slice(0, 8);
export function rootLabel(full: string): string {
  const p = path.resolve(full);
  const base = path.basename(p);
  return base || p.replace(/[\/]+$/, '');
}

/** 连接握手 / 变化时上报给服务端的设备状态（全量）。 */
export function deviceState(remote: RemoteConfig | undefined, localRoots: string[], appVersion: string) {
  const roots = effectiveRemoteRoots(remote, localRoots).slice(0, 50).map(r => ({ id: rootId(r), label: rootLabel(r) }));
  const maxMode: RemoteMode = remote?.maxMode === 'auto' || remote?.maxMode === 'plan' ? remote.maxMode : 'ask';
  return { remoteEnabled: !!remote?.enabled, remoteMode: maxMode, roots, appVersion };
}

/** 记住最近见过的调用 id，拒绝重复（服务端的 id 是 128 位随机，重复就是重放）。 */
export class SeenIds {
  private ids = new Set<string>();
  constructor(private max = 2000) {}
  /** 第一次见返回 true；重复返回 false */
  add(id: string): boolean {
    if (this.ids.has(id)) return false;
    this.ids.add(id);
    if (this.ids.size > this.max) this.ids.delete(this.ids.values().next().value as string);
    return true;
  }
}

/** 远程结果里不带本机的完整路径：把目录的绝对路径换成它的显示名（服务端和模型只该知道显示名）。 */
export function hideRoots(text: string, roots: string[]): string {
  let out = text;
  // 先换长的，避免短目录是长目录前缀时换错
  for (const r of [...roots].map(x => path.resolve(x)).sort((a, b) => b.length - a.length)) {
    const label = rootLabel(r), needle = norm(r), hay = norm(out);
    let res = '', i = 0;
    for (;;) {
      const at = hay.indexOf(needle, i);
      if (at < 0) { res += out.slice(i); break; }
      res += out.slice(i, at) + label;
      i = at + needle.length;
    }
    out = res;
  }
  return out;
}
