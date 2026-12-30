import { tr } from '../i18n.ts';
import { execFile } from 'node:child_process';
import { createHash, randomBytes } from 'node:crypto';
import fs from 'node:fs';
import fsp from 'node:fs/promises';
import path from 'node:path';
import { findOnPath, runtimeDir } from './mcp.ts';

export type RuntimeId = 'bun' | 'uv';

export interface RuntimeStatus {
  /** 本机有 npx（Node.js）或托管的 bun，能启动 npx 类 MCP 服务器 */
  npx: boolean;
  /** 本机有 uvx（uv）或托管的 uv，能启动 uvx 类 MCP 服务器 */
  uvx: boolean;
  bun: 'system' | 'managed' | 'none';
  uv: 'system' | 'managed' | 'none';
}

const managed = (exe: string) => (runtimeDir && fs.existsSync(path.join(runtimeDir, exe)) ? path.join(runtimeDir, exe) : undefined);

const isWin = () => process.platform === 'win32';
const binName = (name: string) => (isWin() ? `${name}.exe` : name);

export function runtimeStatus(): RuntimeStatus {
  const bun = findOnPath('bun') ? 'system' : managed(binName('bun')) ? 'managed' : 'none';
  const uv = findOnPath('uv') ? 'system' : managed(binName('uv')) ? 'managed' : 'none';
  return { npx: !!findOnPath('npx') || bun !== 'none', uvx: !!findOnPath('uvx') || uv !== 'none', bun, uv };
}

const arch = () => (process.arch === 'arm64' ? 'arm64' : 'x64');

/** 下载地址：官方 GitHub 发布页；mirror 非空时仅接受 HTTPS 镜像前缀（防止 HTTP 中间人篡改二进制与校验和）。 */
export function runtimeUrls(id: RuntimeId, mirror = '') {
  const cleanMirror = mirror.trim().replace(/\/+$/, '');
  const safeMirror = /^https:\/\//i.test(cleanMirror) ? cleanMirror : '';
  const base = (u: string) => (safeMirror ? u.replace('https://github.com', safeMirror) : u);
  if (process.platform === 'darwin') {
    if (id === 'bun') {
      const file = `bun-darwin-${arch() === 'arm64' ? 'aarch64' : 'x64'}.zip`;
      return { file, zip: base(`https://github.com/oven-sh/bun/releases/latest/download/${file}`), sums: base('https://github.com/oven-sh/bun/releases/latest/download/SHASUMS256.txt') };
    }
    const file = `uv-${arch() === 'arm64' ? 'aarch64' : 'x86_64'}-apple-darwin.tar.gz`;
    return { file, zip: base(`https://github.com/astral-sh/uv/releases/latest/download/${file}`), sums: base(`https://github.com/astral-sh/uv/releases/latest/download/${file}.sha256`) };
  }
  if (id === 'bun') {
    const file = `bun-windows-${arch() === 'arm64' ? 'aarch64' : 'x64'}.zip`;
    return { file, zip: base(`https://github.com/oven-sh/bun/releases/latest/download/${file}`), sums: base('https://github.com/oven-sh/bun/releases/latest/download/SHASUMS256.txt') };
  }
  const file = `uv-${arch() === 'arm64' ? 'aarch64' : 'x86_64'}-pc-windows-msvc.zip`;
  return { file, zip: base(`https://github.com/astral-sh/uv/releases/latest/download/${file}`), sums: base(`https://github.com/astral-sh/uv/releases/latest/download/${file}.sha256`) };
}

/** 从校验文件里取出指定文件的 SHA-256（兼容 “哈希  文件名” 多行格式和只有哈希的单行格式）。 */
export function parseChecksum(text: string, file: string): string | null {
  for (const line of text.split(/\r?\n/)) {
    const m = /^([0-9a-fA-F]{64})(?:\s+\*?(.+))?$/.exec(line.trim());
    if (m && (!m[2] || path.basename(m[2].trim()) === file)) return m[1].toLowerCase();
  }
  return null;
}

type Fetch = (url: string, init?: { signal?: AbortSignal }) => Promise<Response>;

function expand(archive: string, dest: string): Promise<void> {
  return new Promise((resolve, reject) => {
    if (process.platform === 'win32') {
      execFile('powershell.exe', ['-NoLogo', '-NoProfile', '-NonInteractive', '-Command', `Expand-Archive -LiteralPath '${archive.replace(/'/g, "''")}' -DestinationPath '${dest.replace(/'/g, "''")}' -Force`],
        { windowsHide: true, timeout: 120_000 }, err => (err ? reject(new Error(tr('解压失败：{0}', err.message))) : resolve()));
      return;
    }
    fs.mkdirSync(dest, { recursive: true });
    if (archive.endsWith('.tar.gz') || archive.endsWith('.tgz')) {
      execFile('tar', ['-xzf', archive, '-C', dest], { timeout: 120_000 }, err => (err ? reject(new Error(tr('解压失败：{0}', err.message))) : resolve()));
    } else {
      execFile('unzip', ['-o', archive, '-d', dest], { timeout: 120_000 }, err => (err ? reject(new Error(tr('解压失败：{0}', err.message))) : resolve()));
    }
  });
}

function findFile(dir: string, name: string): string | null {
  for (const e of fs.readdirSync(dir, { withFileTypes: true })) {
    const p = path.join(dir, e.name);
    if (e.isFile() && e.name.toLowerCase() === name) return p;
    if (e.isDirectory()) { const f = findFile(p, name); if (f) return f; }
  }
  return null;
}

/**
 * 下载并安装托管的 bun / uv 到运行时目录。先校验 SHA-256（校验文件取不到或对不上就中止），再解压，最后原子地放到位。
 * 安装后 npx 缺失时会自动改用 `bun x`，uvx 缺失时改用 `uv tool run`。
 */
export async function installRuntime(id: RuntimeId, opts: { fetch: Fetch; mirror?: string; signal?: AbortSignal; onProgress?: (text: string) => void }): Promise<string> {
  if (!runtimeDir) throw new Error(tr('运行时目录未设置'));
  const say = opts.onProgress ?? (() => {});
  const { file, zip, sums } = runtimeUrls(id, opts.mirror);
  await fsp.mkdir(runtimeDir, { recursive: true });
  const work = path.join(runtimeDir, `.tmp-${randomBytes(4).toString('hex')}`);
  await fsp.mkdir(work, { recursive: true });
  try {
    say(tr('正在获取校验信息…'));
    const sumRes = await opts.fetch(sums, { signal: opts.signal });
    if (!sumRes.ok) throw new Error(tr('获取校验文件失败（HTTP {0}）', sumRes.status));
    const expected = parseChecksum(await sumRes.text(), file);
    if (!expected) throw new Error(tr('校验文件里找不到对应的哈希，已中止'));

    say(tr('正在下载 {0}…', file));
    const res = await opts.fetch(zip, { signal: opts.signal });
    if (!res.ok || !res.body) throw new Error(tr('下载失败（HTTP {0}）', res.status));
    const total = Number(res.headers.get('content-length') ?? 0);
    const zipPath = path.join(work, file);
    const hash = createHash('sha256');
    const out = fs.createWriteStream(zipPath);
    let got = 0, lastSay = 0;
    const reader = res.body.getReader();
    for (;;) {
      const { value, done } = await reader.read();
      if (done) break;
      hash.update(value);
      if (!out.write(value)) await new Promise<void>(r => out.once('drain', () => r()));
      got += value.length;
      if (Date.now() - lastSay > 400) { lastSay = Date.now(); say(tr('正在下载 {0}… {1}{2} MB', file, (got / 1048576).toFixed(1), total ? ` / ${(total / 1048576).toFixed(1)}` : '')); }
    }
    await new Promise<void>((r, j) => out.end((e?: Error | null) => (e ? j(e) : r())));
    if (hash.digest('hex') !== expected) throw new Error(tr('下载内容的 SHA-256 校验不通过，已丢弃'));

    say(tr('校验通过，正在解压…'));
    const unpacked = path.join(work, 'x');
    await expand(zipPath, unpacked);
    const exes = id === 'bun' ? [binName('bun')] : [binName('uv'), binName('uvx')];
    for (const exe of exes) {
      const src = findFile(unpacked, exe);
      if (!src) throw new Error(tr('压缩包里没有 {0}', exe));
      const dst = path.join(runtimeDir, exe);
      await fsp.copyFile(src, dst + '.new');
      if (!isWin()) await fsp.chmod(dst + '.new', 0o755);
      await fsp.rename(dst + '.new', dst);
    }
    say(tr('已安装'));
    return path.join(runtimeDir, exes[0]);
  } finally {
    await fsp.rm(work, { recursive: true, force: true }).catch(() => {});
  }
}
