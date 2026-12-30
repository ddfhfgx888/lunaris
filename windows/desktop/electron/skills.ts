import { tr } from './i18n.ts';
import fs from 'node:fs';
import path from 'node:path';
import zlib from 'node:zlib';

export interface ZipEntry { name: string; data: Buffer }

const MAX_ENTRIES = 2000;
const MAX_TOTAL = 64 * 1024 * 1024;

/** 读取 zip（只支持存储和 deflate）。拒绝带 .. 或绝对路径的条目，限制条目数和解压后总大小。 */
export function readZip(buf: Buffer): ZipEntry[] {
  let eocd = -1;
  for (let i = buf.length - 22; i >= Math.max(0, buf.length - 22 - 65535); i--) if (buf.readUInt32LE(i) === 0x06054b50) { eocd = i; break; }
  if (eocd < 0) throw new Error(tr('不是有效的 zip 文件'));
  const count = buf.readUInt16LE(eocd + 10);
  let p = buf.readUInt32LE(eocd + 16);
  if (count > MAX_ENTRIES) throw new Error(tr('技能包文件太多'));
  const out: ZipEntry[] = [];
  let total = 0;
  for (let n = 0; n < count; n++) {
    if (p + 46 > buf.length || buf.readUInt32LE(p) !== 0x02014b50) throw new Error(tr('zip 目录损坏'));
    const flags = buf.readUInt16LE(p + 8), method = buf.readUInt16LE(p + 10);
    const comp = buf.readUInt32LE(p + 20), size = buf.readUInt32LE(p + 24);
    const nl = buf.readUInt16LE(p + 28), el = buf.readUInt16LE(p + 30), cl = buf.readUInt16LE(p + 32);
    const local = buf.readUInt32LE(p + 42);
    const name = buf.toString('utf8', p + 46, p + 46 + nl);
    p += 46 + nl + el + cl;
    if (flags & 1) throw new Error(tr('不支持加密的技能包'));
    const parts = name.split(/[\\/]/);
    if (name.startsWith('/') || name.startsWith('\\') || /^[a-zA-Z]:/.test(name) || parts.includes('..')) throw new Error(tr('技能包含有不安全的路径：{0}', name));
    if (name.endsWith('/')) continue; // 目录
    total += size;
    if (total > MAX_TOTAL) throw new Error(tr('技能包解压后太大'));
    if (local + 30 > buf.length || buf.readUInt32LE(local) !== 0x04034b50) throw new Error(tr('zip 数据损坏'));
    const start = local + 30 + buf.readUInt16LE(local + 26) + buf.readUInt16LE(local + 28);
    const raw = buf.subarray(start, start + comp);
    const data = method === 0 ? Buffer.from(raw) : method === 8 ? zlib.inflateRawSync(raw, { maxOutputLength: MAX_TOTAL }) : null;
    if (!data) throw new Error(tr('不支持的压缩方式 {0}', method));
    if (data.length !== size) throw new Error(tr('{0} 大小对不上', name));
    out.push({ name: parts.filter(Boolean).join('/'), data });
  }
  return out;
}

/** 如果所有文件都在同一层目录下（SKILL.md 在这层里），去掉这一层。 */
export function normalizeEntries(entries: ZipEntry[]): ZipEntry[] {
  if (entries.some(e => e.name === 'SKILL.md')) return entries;
  const tops = new Set(entries.map(e => e.name.split('/')[0]));
  if (tops.size === 1) {
    const top = [...tops][0] + '/';
    if (entries.some(e => e.name === top + 'SKILL.md')) return entries.map(e => ({ ...e, name: e.name.slice(top.length) }));
  }
  throw new Error(tr('技能包里没有 SKILL.md'));
}

const safeDirName = (s: string) => s.replace(/[<>:"/\\|?*\u0000-\u001f]/g, '_').replace(/^\.+/, '_').slice(0, 80) || 'skill';

interface RemoteSkill { id: string; name: string; enabled: boolean; version?: number }
interface Record_ { dir: string; version: number; etag: string }
type State = Record<string, Record_>;

export interface SyncDeps {
  /** 带登录态请求 /api/v1 下的路径 */
  get: (path: string, headers?: Record<string, string>) => Promise<Response>;
  /** 本机技能目录，每个技能一个子目录 */
  dir: string;
}
export interface SyncResult { installed: number; updated: number; removed: number; unchanged: number; failed: string[] }

/** 把已启用的技能同步到本机：新增/更新的下载解压，不再启用的删除（只删我们自己同步下来的）。 */
export async function syncSkills(deps: SyncDeps): Promise<SyncResult> {
  const res: SyncResult = { installed: 0, updated: 0, removed: 0, unchanged: 0, failed: [] };
  fs.mkdirSync(deps.dir, { recursive: true });
  const stateFile = path.join(deps.dir, '.lunaris-sync.json');
  let state: State = {};
  try { state = JSON.parse(fs.readFileSync(stateFile, 'utf8')) as State; } catch { /* 第一次 */ }

  const list = await deps.get('/skills');
  if (!list.ok) throw new Error(tr('读取技能列表失败（{0}）', list.status));
  const remote = ((await list.json()) as { data: RemoteSkill[] }).data.filter(s => s.enabled);
  const wanted = new Set(remote.map(s => s.id));

  const used = new Set(Object.entries(state).filter(([id]) => wanted.has(id)).map(([, r]) => r.dir));
  for (const s of remote) {
    const prev = state[s.id];
    try {
      const headers: Record<string, string> = {};
      if (prev && fs.existsSync(path.join(deps.dir, prev.dir)) && (s.version === undefined || s.version === prev.version)) headers['If-None-Match'] = prev.etag;
      const r = await deps.get(`/skills/${encodeURIComponent(s.id)}/download`, headers);
      if (r.status === 304) { res.unchanged++; if (prev && s.version !== undefined) prev.version = s.version; continue; }
      if (!r.ok) throw new Error(tr('下载失败（{0}）', r.status));
      const entries = normalizeEntries(readZip(Buffer.from(await r.arrayBuffer())));
      let name = prev?.dir ?? safeDirName(s.name);
      if (!prev) { let n = 2; const base = name; while (used.has(name) || fs.existsSync(path.join(deps.dir, name))) name = `${base}-${n++}`; }
      used.add(name);
      const tmp = path.join(deps.dir, `.tmp-${process.pid}-${Date.now()}`);
      fs.rmSync(tmp, { recursive: true, force: true });
      for (const e of entries) {
        const f = path.join(tmp, ...e.name.split('/'));
        if (!path.resolve(f).startsWith(path.resolve(tmp) + path.sep)) throw new Error(tr('不安全的路径：{0}', e.name));
        fs.mkdirSync(path.dirname(f), { recursive: true });
        fs.writeFileSync(f, e.data);
      }
      const target = path.join(deps.dir, name);
      fs.rmSync(target, { recursive: true, force: true });
      fs.renameSync(tmp, target);
      state[s.id] = { dir: name, version: s.version ?? 0, etag: r.headers.get('ETag') ?? '' };
      if (prev) res.updated++; else res.installed++;
    } catch (e) {
      res.failed.push(`${s.name}：${e instanceof Error ? e.message : String(e)}`);
    }
  }
  for (const [id, rec] of Object.entries(state)) {
    if (wanted.has(id)) continue;
    fs.rmSync(path.join(deps.dir, rec.dir), { recursive: true, force: true });
    delete state[id];
    res.removed++;
  }
  fs.writeFileSync(stateFile, JSON.stringify(state, null, 1));
  return res;
}
