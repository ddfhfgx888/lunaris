import { tr } from '../i18n.ts';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { PolicyError, type Mode, type Policy, type ToolSpec } from './types.ts';

const win = process.platform === 'win32';
const norm = (p: string) => (win ? p.toLowerCase() : p);

export function modeFor(policy: Policy, spec: ToolSpec): Mode {
  return policy.modes[spec.name] ?? (spec.mutating ? 'ask' : 'allow');
}

/** 展开 ~ / ~/... 为当前用户主目录。 */
export function expandHome(raw: string): string {
  const s = raw.trim();
  if (s === '~') return os.homedir();
  if (s.startsWith('~/') || s.startsWith('~\\')) return path.join(os.homedir(), s.slice(2));
  return s;
}

export function isInside(roots: string[], full: string): boolean {
  const f = norm(path.resolve(full));
  return roots.some(r => {
    const root = norm(path.resolve(r)).replace(/[\\/]+$/, '');
    return f === root || f.startsWith(root + path.sep);
  });
}

/** 沿路径向上找到第一个存在的祖先，取其真实路径（解开符号链接 / 联接点），再接上剩余部分。 */
function realish(full: string): string {
  const rest: string[] = [];
  let cur = full;
  for (;;) {
    try {
      const real = fs.realpathSync.native(cur);
      return path.join(real, ...rest.reverse());
    } catch {
      const parent = path.dirname(cur);
      if (parent === cur) return full;
      rest.push(path.basename(cur));
      cur = parent;
    }
  }
}

const SENSITIVE_FILE_RE = /(?:^|[\\/])(id_rsa|id_ed25519|id_ecdsa|authorized_keys|known_hosts|shadow|master\.key|credentials|keychain|.*\.pem|.*\.p12|.*\.pfx|.*\.jks|.*\.keystore)$/i;

/**
 * 判断路径是否属于高危系统目录或敏感凭据位置。
 * 返回中文原因表示高危（即使在 Turbo 模式下也必须弹窗确认），返回 null 表示常规非高危路径。
 */
export function isHighRiskPath(target: string): string | null {
  const full = path.resolve(expandHome(target));
  const check = (p: string): string | null => {
    const n = norm(p).replace(/[\\/]+$/, '');
    const parsedRoot = norm(path.parse(p).root).replace(/[\\/]+$/, '');
    if (n === parsedRoot) return tr('磁盘根目录属于高危路径');

    const home = os.homedir();
    const sensitiveDirs: Array<[string, string]> = [
      [path.join(home, '.ssh'), tr('SSH 密钥目录 (~/.ssh) 属于敏感凭据路径')],
      [path.join(home, '.gnupg'), tr('GPG 密钥目录 (~/.gnupg) 属于敏感凭据路径')],
      [path.join(home, '.aws'), tr('AWS 凭据目录 (~/.aws) 属于敏感凭据路径')],
      [path.join(home, '.kube'), tr('Kubernetes 配置目录 (~/.kube) 属于敏感凭据路径')],
      [path.join(home, '.docker'), tr('Docker 凭据目录 (~/.docker) 属于敏感凭据路径')],
      [path.join(home, '.lunaris-signing'), tr('签名密钥目录属于敏感凭据路径')],
    ];
    if (win) {
      const sysRoot = process.env.SystemRoot || 'C:\\Windows';
      sensitiveDirs.push(
        [sysRoot, tr('Windows 系统目录属于高危路径')],
        ['C:\\Program Files', tr('系统程序目录属于高危路径')],
        ['C:\\Program Files (x86)', tr('系统程序目录属于高危路径')],
        ['C:\\ProgramData', tr('系统数据目录属于高危路径')],
        [path.join(home, 'AppData', 'Local', 'Microsoft', 'Credentials'), tr('系统凭据目录属于敏感路径')],
        [path.join(home, 'AppData', 'Roaming', 'Microsoft', 'Protect'), tr('系统密钥目录属于敏感路径')],
      );
    } else {
      sensitiveDirs.push(
        ['/System', tr('macOS 系统目录 (/System) 属于高危路径')],
        ['/Library', tr('系统级库目录 (/Library) 属于高危路径')],
        ['/usr', tr('系统程序目录 (/usr) 属于高危路径')],
        ['/bin', tr('系统二进制目录 (/bin) 属于高危路径')],
        ['/sbin', tr('系统管理二进制目录 (/sbin) 属于高危路径')],
        ['/etc', tr('系统配置目录 (/etc) 属于高危路径')],
        ['/private/etc', tr('系统配置目录 (/private/etc) 属于高危路径')],
        ['/var', tr('系统运行目录 (/var) 属于高危路径')],
        ['/private/var', tr('系统运行目录 (/private/var) 属于高危路径')],
        ['/dev', tr('设备目录 (/dev) 属于高危路径')],
        ['/proc', tr('内核进程目录 (/proc) 属于高危路径')],
        ['/sys', tr('内核系统目录 (/sys) 属于高危路径')],
        [path.join(home, 'Library', 'Keychains'), tr('系统钥匙串目录属于敏感凭据路径')],
      );
    }
    for (const [dir, reason] of sensitiveDirs) {
      const dn = norm(path.resolve(dir)).replace(/[\\/]+$/, '');
      if (n === dn || n.startsWith(dn + path.sep)) return reason;
    }
    if (SENSITIVE_FILE_RE.test(p)) return tr('该文件疑似密钥或系统敏感凭据');
    return null;
  };
  return check(full) ?? check(realish(full));
}

export interface ResolvePathOpts {
  /** Turbo 模式：允许访问任意非高危路径（高危路径仍由调用方弹确认） */
  turbo?: boolean;
  /** 本次会话通过 request_access 临时获批的目录 */
  extraRoots?: string[];
}

/**
 * 把参数里的路径解析为绝对路径。支持 ~ 展开；相对路径以第一个授权目录（Turbo 下退回主目录）为基准。
 * 非 Turbo 模式下越界、或经符号链接指向授权目录外的，抛出 PolicyError。
 */
export function resolvePath(policy: Policy, p?: string, opts?: ResolvePathOpts): string {
  const allRoots = [...policy.roots, ...(opts?.extraRoots ?? [])];
  const raw = p && p.trim() ? expandHome(p) : '';
  if (opts?.turbo) {
    const base = allRoots[0] ? path.resolve(allRoots[0]) : os.homedir();
    return raw ? path.resolve(base, raw) : base;
  }
  if (allRoots.length === 0) {
    throw new PolicyError(tr('尚未授权任何目录。你可以调用 local__request_access 主动向用户申报需要的文件夹与操作，或请用户在「本地 Agent」里添加目录'));
  }
  const base = allRoots[0];
  const full = path.resolve(base, raw || '.');
  if (!isInside(allRoots, full)) {
    throw new PolicyError(tr('路径不在授权目录内：{0}（可调用 local__request_access 主动向用户申报该路径）', full));
  }
  const real = realish(full);
  const realRoots = allRoots.map(r => realish(path.resolve(r)));
  if (!isInside(realRoots, real)) {
    throw new PolicyError(tr('路径经链接指向授权目录外：{0}', full));
  }
  return full;
}
