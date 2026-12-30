import { tr } from '../i18n';
import { safeHttpUrl } from '../lib/safeUrl';
import { useCallback, useEffect, useRef, useState } from 'react';
import { Check, Search, ShieldAlert } from 'lucide-react';
import { api, ApiError, getHost } from '../lib/api';
import { Button } from './Button';
import { Modal, cx, fieldCls, fieldStyle } from './ui';

/** 技能 / 连接器市场：浏览内置与管理员加入的目录，一键安装。技能在服务端按固定 commit 从 GitHub 拉取并走与上传相同的校验与扫描。 */

export type MarketKind = 'skill' | 'mcp';
type Field = { key: string; label?: string; description?: string; placeholder?: string; required?: boolean; secret?: boolean };
type Header = { name: string; label?: string; description?: string; template?: string; required?: boolean; secret?: boolean };
export type CatalogItem = {
  id: string; kind: MarketKind | 'persona' | 'assistant'; name: string; description: string; category: string; tags: string[]; author: string; homepage: string;
  license: string; licenseNote?: string; licenseUnknown?: boolean; origin: 'builtin' | 'custom'; hidden?: boolean;
  source: { repo: string; path: string; ref: string; url: string };
  installType: string; installable: boolean; unsupportedReason?: string;
  install?: { type: string; transport?: string; url?: string; auth?: string; params?: Field[]; headers?: Header[]; command?: string; args?: string[]; env?: Field[]; requires?: string[] };
  installed: boolean; installedId?: string; installedScope?: string;
};
type Facet = { id: string; name?: string; count: number };
type ListResp = { data: CatalogItem[]; total: number; page: number; pageSize: number; facets: { categories: Facet[]; sources: Facet[]; licenses: Facet[] } };

const PAGE = 24;
const noteCls = 'text-[12.5px] text-[var(--lx-text-2)]';

export function openLink(url: string) { getHost().openExternal(url); }

export function LicenseBadge({ item }: { item: Pick<CatalogItem, 'license' | 'licenseNote' | 'licenseUnknown'> }) {
  const hosted = item.license === 'LicenseRef-hosted-service';
  const unknown = item.licenseUnknown || item.license === 'unknown';
  return (
    <span title={item.licenseNote || (hosted ? tr('托管服务：这里只保存连接地址，使用须遵守服务方条款') : unknown ? tr('许可证未识别，使用前请自行核对') : tr('许可证 {0}', item.license))}
      className={cx('inline-flex items-center gap-1 h-5 px-1.5 rounded text-[11.5px] border', unknown ? 'border-[var(--lx-warning)] text-[var(--lx-warning)]' : 'border-[var(--lx-border)] text-[var(--lx-text-2)]')}>
      {unknown && <ShieldAlert size={11} />}{hosted ? tr('托管服务') : unknown ? tr('许可证未知') : item.license}
    </span>
  );
}

export function Market({ kind, isAdmin = false, onChanged }: { kind: MarketKind; isAdmin?: boolean; onChanged?: () => void }) {
  const [q, setQ] = useState('');
  const [dq, setDq] = useState('');
  const [cat, setCat] = useState('');
  const [lic, setLic] = useState('');
  const [page, setPage] = useState(1);
  const [items, setItems] = useState<CatalogItem[]>([]);
  const [total, setTotal] = useState(0);
  const [facets, setFacets] = useState<ListResp['facets'] | null>(null);
  const [loading, setLoading] = useState(false);
  const [err, setErr] = useState('');
  const [notes, setNotes] = useState<Record<string, { ok: boolean; text: string }>>({});
  const [busy, setBusy] = useState('');
  const [form, setForm] = useState<CatalogItem | null>(null);
  const [scope, setScope] = useState<'user' | 'platform'>('user');
  const seq = useRef(0);

  useEffect(() => { const t = setTimeout(() => setDq(q.trim()), 250); return () => clearTimeout(t); }, [q]);
  useEffect(() => { setPage(1); }, [dq, cat, lic, kind]);
  useEffect(() => { setCat(''); setLic(''); setQ(''); setNotes({}); }, [kind]);

  useEffect(() => {
    const my = ++seq.current;
    setLoading(true); setErr('');
    const p = new URLSearchParams({ page: String(page), pageSize: String(PAGE) });
    if (dq) p.set('q', dq);
    if (cat) p.set('category', cat);
    if (lic) p.set('license', lic);
    api<ListResp>(`/catalog/${kind === 'skill' ? 'skills' : 'mcp'}?${p}`).then(r => {
      if (my !== seq.current) return;
      setItems(prev => page === 1 ? r.data : [...prev, ...r.data]);
      setTotal(r.total); setFacets(r.facets);
    }).catch(e => { if (my === seq.current) setErr(e instanceof ApiError ? e.message : tr('加载失败')); })
      .finally(() => { if (my === seq.current) setLoading(false); });
  }, [kind, dq, cat, lic, page]);

  const markInstalled = useCallback((id: string, sc: string, instId?: string) => {
    setItems(list => list.map(i => i.id === id ? { ...i, installed: true, installedScope: sc, installedId: instId } : i));
  }, []);

  async function installSkill(it: CatalogItem) {
    setBusy(it.id); setNotes(n => ({ ...n, [it.id]: { ok: true, text: tr('正在从 GitHub 拉取并扫描…') } }));
    try {
      const r = await api<{ id: string; scope: string; scan: { status: string; findings: string[] }; skipped?: string[] }>(`/catalog/skills/${it.id}/install`, 'POST', { scope });
      const bits = [tr('已安装并启用')];
      if (r.scan?.findings?.length) bits.push(tr('安全扫描提示 {0} 条：{1}', r.scan.findings.length, r.scan.findings.slice(0, 2).join(tr('；'))));
      if (r.skipped?.length) bits.push(tr('{0} 个二进制 / 超大文件未安装', r.skipped.length));
      setNotes(n => ({ ...n, [it.id]: { ok: true, text: bits.join(tr('。')) } }));
      markInstalled(it.id, r.scope, r.id); onChanged?.();
    } catch (x) {
      setNotes(n => ({ ...n, [it.id]: { ok: false, text: x instanceof ApiError ? x.message : tr('安装失败') } }));
    } finally { setBusy(''); }
  }

  const cats = facets?.categories ?? [];
  const lics = facets?.licenses ?? [];
  return (
    <div className="flex flex-col gap-3 min-w-0">
      <div className="flex flex-wrap gap-2 items-center">
        <div className="relative flex-1 min-w-[180px]">
          <Search size={15} className="absolute left-3 top-1/2 -translate-y-1/2 text-[var(--lx-text-2)]" />
          <input value={q} onChange={e => setQ(e.target.value)} placeholder={kind === 'skill' ? tr('搜索技能：名称、说明、标签') : tr('搜索连接器：名称、说明、标签')} aria-label={tr('搜索市场')} className={cx(fieldCls, 'h-9 pl-9')} style={fieldStyle} />
        </div>
        <select value={lic} onChange={e => setLic(e.target.value)} aria-label={tr('按许可证筛选')} className="h-9 px-2 rounded-lg border border-[var(--lx-border)] bg-[var(--lx-surface)] text-[13.5px] cursor-pointer max-w-full">
          <option value="">{tr('全部许可证')}</option>
          {lics.map(l => <option key={l.id} value={l.id}>{l.id === 'LicenseRef-hosted-service' ? tr('托管服务') : l.id === 'unknown' ? tr('未知') : l.id}{tr('（')}{l.count}{tr('）')}</option>)}
        </select>
        {isAdmin && kind === 'skill' && (
          <select value={scope} onChange={e => setScope(e.target.value as 'user' | 'platform')} aria-label={tr('安装到')} className="h-9 px-2 rounded-lg border border-[var(--lx-border)] bg-[var(--lx-surface)] text-[13.5px] cursor-pointer max-w-full">
            <option value="user">{tr('安装到：个人')}</option>
            <option value="platform">{tr('安装到：平台（所有人可启用）')}</option>
          </select>
        )}
      </div>
      <div className="flex gap-2 overflow-x-auto pb-1 -mx-1 px-1" role="tablist" aria-label={tr('分类')}>
        {[{ id: '', name: tr('全部'), count: (facets?.categories ?? []).reduce((s, c) => s + c.count, 0) }, ...cats].map(c => (
          <button key={c.id} type="button" role="tab" aria-selected={cat === c.id} onClick={() => setCat(c.id)}
            className={cx('shrink-0 h-8 px-3 rounded-full text-[13.5px] border whitespace-nowrap', cat === c.id ? 'bg-[var(--lx-text)] text-[var(--lx-bg)] border-transparent' : 'border-[var(--lx-border)] hover:bg-[var(--lx-hover)]')}>
            {c.name}<span className="opacity-60 ml-1">{c.count}</span>
          </button>
        ))}
      </div>
      {err && <div className="text-sm text-[var(--lx-danger)]">{err}</div>}
      {!err && !loading && items.length === 0 && <div className="text-sm text-[var(--lx-text-2)] py-6 text-center">{tr('没有符合条件的条目')}{dq ? tr('，换个关键词试试') : ''}{tr('。')}</div>}
      <div className="grid gap-3 grid-cols-1 min-[620px]:grid-cols-2">
        {items.map(it => (
          <Card key={it.id} it={it} busy={busy === it.id} note={notes[it.id]}
            onInstall={() => it.kind === 'skill' ? installSkill(it) : setForm(it)} />
        ))}
      </div>
      {items.length < total && (
        <div className="flex justify-center py-2"><Button onClick={() => setPage(p => p + 1)} disabled={loading}>{loading ? tr('加载中…') : tr('加载更多（{0}/{1}）', items.length, total)}</Button></div>
      )}
      {loading && items.length === 0 && <div className="text-sm text-[var(--lx-text-2)] py-6 text-center">{tr('加载中…')}</div>}
      <p className={cx(noteCls, 'pt-1')}>
        {kind === 'skill' ? tr('技能内容在安装时从 GitHub 按固定版本拉取，并经过与手动上传相同的校验与安全扫描。') : tr('连接器的密钥只提交给服务器并加密保存，安装后不会再显示。需要在本机运行命令或 OAuth 登录的服务暂不支持直接安装。')}
      </p>
      {form && <McpInstallModal item={form} onClose={() => setForm(null)} onDone={(sc, id, warn) => {
        markInstalled(form.id, sc, id);
        setNotes(n => ({ ...n, [form.id]: { ok: !warn, text: warn || tr('已添加连接器') } }));
        setForm(null); onChanged?.();
      }} />}
    </div>
  );
}

function reqText(r: string) { return r === 'uv' ? 'uv' : r === 'node' ? 'Node.js' : r === 'docker' ? 'Docker' : r; }

function Card({ it, busy, note, onInstall }: { it: CatalogItem; busy: boolean; note?: { ok: boolean; text: string }; onInstall: () => void }) {
  const cmd = it.install?.type === 'command' ? [it.install.command, ...(it.install.args ?? [])].join(' ') : '';
  return (
    <div className="flex flex-col gap-2 p-4 rounded-xl border border-[var(--lx-border)] bg-[var(--lx-surface)] min-w-0">
      <div className="flex items-start gap-2 min-w-0">
        <div className="flex-1 min-w-0">
          <div className="text-[15px] font-medium break-words">{it.name}</div>
          <div className="text-[12.5px] text-[var(--lx-text-2)] truncate">{it.author}{it.source.repo ? ' · ' : ''}{it.source.repo && (
            safeHttpUrl(it.source.url)
              ? <a href={safeHttpUrl(it.source.url)} onClick={e => { e.preventDefault(); openLink(safeHttpUrl(it.source.url)); }} className="hover:underline">{it.source.repo}</a>
              : <span>{it.source.repo}</span>)}</div>
        </div>
        <LicenseBadge item={it} />
      </div>
      <p className="text-[13.5px] text-[var(--lx-text-2)] line-clamp-3 break-words">{it.description}</p>
      {it.tags.length > 0 && <div className="flex flex-wrap gap-1">{it.tags.slice(0, 4).map(t => <span key={t} className="px-1.5 h-5 inline-flex items-center rounded bg-[var(--lx-hover)] text-[11.5px] text-[var(--lx-text-2)]">{t}</span>)}</div>}
      {cmd && <code className="block text-[12px] font-mono px-2 py-1.5 rounded bg-[var(--lx-hover)] break-all whitespace-pre-wrap">{cmd}</code>}
      {it.install?.type === 'command' && it.install.requires?.length ? <div className={noteCls}>{tr('需要本机 / 沙箱：')}{it.install.requires.map(reqText).join(tr('、'))}</div> : null}
      {!it.installable && it.unsupportedReason && <div className={noteCls}>{it.unsupportedReason}</div>}
      <div className="flex items-center gap-2 mt-auto pt-1">
        <div className={cx('flex-1 min-w-0 text-[12.5px]', note?.ok === false ? 'text-[var(--lx-danger)]' : 'text-[var(--lx-text-2)]')} role={note ? 'status' : undefined}>{note?.text}</div>
        {it.installed
          ? <span className="inline-flex items-center gap-1 text-[13px] text-[var(--lx-success)] shrink-0"><Check size={14} />{tr('已安装')}</span>
          : <Button size="sm" variant="primary" className="shrink-0" disabled={busy || !it.installable} onClick={onInstall} title={it.installable ? undefined : it.unsupportedReason}>
            {busy ? tr('安装中…') : it.installable ? tr('安装') : tr('暂不支持')}
          </Button>}
      </div>
    </div>
  );
}

/** 远程 MCP 安装表单：URL 里的占位参数与需要的密钥。密钥用密码框，只提交，不回显、不留存在列表里。 */
function McpInstallModal({ item, onClose, onDone }: { item: CatalogItem; onClose: () => void; onDone: (scope: string, id: string, warning?: string) => void }) {
  const inst: NonNullable<CatalogItem["install"]> = item.install ?? { type: "remote" };
  const [name, setName] = useState(item.id.slice(0, 32).replace(/[-_]+$/, ''));
  const [params, setParams] = useState<Record<string, string>>({});
  const [headers, setHeaders] = useState<Record<string, string>>({});
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState('');
  let host = '';
  try { host = new URL((inst.url ?? '').replace(/[{}]/g, 'x')).host; } catch { /* 忽略 */ }
  async function submit(e: React.FormEvent) {
    e.preventDefault(); setErr(''); setBusy(true);
    try {
      const h: Record<string, string> = {};
      for (const [k, v] of Object.entries(headers)) if (v.trim()) h[k] = v.trim();
      const r = await api<{ id: string; scope: string; warning?: string }>(`/catalog/mcp/${item.id}/install`, 'POST', { name: name.trim(), params, headers: h });
      setHeaders({});
      onDone(r.scope, r.id, r.warning);
    } catch (x) { setErr(x instanceof ApiError ? x.message : tr('安装失败')); } finally { setBusy(false); }
  }
  const lbl = 'flex flex-col gap-1 text-[13px] text-[var(--lx-text-2)]';
  return (
    <Modal title={tr('添加连接器：{0}', item.name)} onClose={onClose}>
      <form onSubmit={submit} className="flex flex-col gap-3" autoComplete="off">
        <p className="text-[13.5px] text-[var(--lx-text-2)]">{tr('将连接到 ')}<span className="font-mono">{host}</span>{tr('。')}{inst.auth === 'none' ? tr('该服务不需要密钥。') : inst.auth === 'optional-token' ? tr('密钥可选，不填则匿名使用。') : tr('需要提供访问凭据，保存后不会再显示。')}</p>
        <label className={lbl}>{tr('连接器名称')}<input className={fieldCls} style={fieldStyle} value={name} onChange={e => setName(e.target.value)} maxLength={32} pattern="[A-Za-z0-9][A-Za-z0-9_\-]{0,31}" required />
        </label>
        {(inst.params ?? []).map(p => (
          <label key={p.key} className={lbl}>{p.label || p.key}{p.required ? ' *' : ''}
            <input className={fieldCls} style={fieldStyle} value={params[p.key] ?? ''} onChange={e => setParams({ ...params, [p.key]: e.target.value })} placeholder={p.placeholder} required={p.required} />
            {p.description && <span className="text-[12px]">{p.description}</span>}
          </label>
        ))}
        {(inst.headers ?? []).map(h => (
          <label key={h.name} className={lbl}>{h.label || h.name}{h.required ? ' *' : ''}
            <input className={fieldCls} style={fieldStyle} type={h.secret ? 'password' : 'text'} autoComplete="new-password" spellCheck={false}
              value={headers[h.name] ?? ''} onChange={e => setHeaders({ ...headers, [h.name]: e.target.value })} required={h.required} />
            {h.description && <span className="text-[12px]">{h.description}</span>}
          </label>
        ))}
        {err && <div className="text-sm text-[var(--lx-danger)]" role="alert">{err}</div>}
        <div className="flex items-center gap-2 justify-end">
          <Button onClick={onClose}>{tr('取消')}</Button>
          <Button type="submit" variant="primary" disabled={busy}>{busy ? tr('连接中…') : tr('添加并连接')}</Button>
        </div>
      </form>
    </Modal>
  );
}
