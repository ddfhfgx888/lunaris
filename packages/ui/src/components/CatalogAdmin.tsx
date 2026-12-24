// 管理后台 → 插件与市场 → 市场目录：用户只能安装目录里已有的条目；管理员从 GitHub 扫描加入、隐藏或删除，也可以自己写人格和助手。
import { tr } from '../i18n';
import { useState } from 'react';
import { Eye, EyeOff, Plus, Trash2 } from 'lucide-react';
import { api } from '../lib/api';
import {
  Banner, CheckRow, confirmAction, DataTable, errText, Field, FieldGrid, FilterSelect, PageActions, RowMenu, runAction, Section, Select, Sheet, SheetSection, StatusBadge, Tag, TextArea, TextInput, Toolbar, useData, useTextFilter, type Column, type Option,
} from './AdminUi';
import { LicenseBadge, type CatalogItem } from './Market';
import { PersonaAdd } from './PersonaAdd';
import { Button } from './Button';

type Cand = { item: CatalogItem; inCatalog: boolean; valid: boolean; error?: string; warnings: string[]; licenseOk: boolean; licenseSource?: string; installable: boolean; unsupportedReason?: string; files?: number; bytes?: number };
type ScanResp = { repo: string; ref: string; commit: string; license: string; licenseUnknown: boolean; candidates: Cand[]; truncated: boolean };

const CATEGORIES: Option[] = [['docs', tr('文档处理')], ['dev', tr('开发')], ['data', tr('数据分析')], ['design', tr('设计')], ['writing', tr('写作')], ['research', tr('研究')], ['productivity', tr('效率工具')], ['browser', tr('浏览器与自动化')], ['search', tr('搜索')], ['other', tr('其他')]];
const KINDS: Option[] = [['skill', tr('技能')], ['mcp', tr('连接器')], ['persona', tr('人格')], ['assistant', tr('助手')]];
const kindName = (k: string) => KINDS.find(x => x[0] === k)?.[1] ?? k;
const PAGE = 30;

export function CatalogAdmin() {
  const [kind, setKind] = useState('');
  const [q, setQ] = useState('');
  const [paged, setPaged] = useState({ key: '', page: 0 });
  const [sheet, setSheet] = useState<'' | 'scan' | 'persona'>('');
  const { data, err, loading, reload } = useData<{ data: CatalogItem[]; total: number }>(`/platform/catalog${kind ? `?kind=${kind}` : ''}`);
  const rows = useTextFilter(data?.data, q, i => [i.name, i.id, i.author, i.source?.repo]);
  const key = `${kind}|${q}`, page = paged.key === key ? paged.page : 0;

  async function hide(i: CatalogItem) {
    if (!i.hidden && !(await confirmAction({ action: tr('隐藏'), target: i.name, effects: [tr('用户在市场里看不到，已经安装的可以继续用。')], danger: false }))) return;
    if (await runAction(() => api(`/platform/catalog/items/${i.id}`, 'PATCH', { hidden: !i.hidden }), i.hidden ? tr('已重新显示') : tr('已隐藏'))) reload();
  }
  async function remove(i: CatalogItem) {
    if (!(await confirmAction({ action: tr('从目录删除'), target: i.name, effects: [tr('用户不能再安装，已经安装的可以继续用。')] }))) return;
    if (await runAction(() => api(`/platform/catalog/items/${i.id}`, 'DELETE'), tr('已删除'))) reload();
  }
  const columns: Column<CatalogItem>[] = [
    { key: 'name', header: tr('名称'), mobile: 'title', cell: i => <><span className="inline-flex items-center gap-2 max-w-[320px]"><span className="truncate">{i.name}</span>{i.origin === 'custom' && <Tag>{tr('自己加的')}</Tag>}</span><span className="block text-xs font-normal text-[var(--lx-text-2)] truncate max-w-[320px]">{i.id}</span></> },
    { key: 'kind', header: tr('类型'), cell: i => kindName(i.kind) },
    { key: 'src', header: tr('来源'), hideBelow: 'lg', cell: i => <span className="block max-w-[240px] truncate">{i.kind === 'persona' || i.kind === 'assistant' ? i.author : i.source?.repo || tr('在线服务')}</span> },
    { key: 'lic', header: tr('许可证'), hideBelow: 'xl', cell: i => <LicenseBadge item={i} /> },
    { key: 'st', header: tr('状态'), mobile: 'badge', cell: i => (i.hidden ? <StatusBadge>{tr('已隐藏')}</StatusBadge> : <StatusBadge tone="success">{tr('显示')}</StatusBadge>) },
  ];
  return (
    <>
      <PageActions><Button size="sm" onClick={() => setSheet('persona')}><Plus size={15} />{tr('写人格或助手')}</Button><Button size="sm" variant="primary" onClick={() => setSheet('scan')}><Plus size={15} />{tr('从 GitHub 添加')}</Button></PageActions>
      <Section flush>
        <Toolbar search={{ value: q, onChange: setQ, placeholder: tr('搜索名称或来源') }} onReset={q || kind ? () => { setQ(''); setKind(''); } : undefined}><FilterSelect label={tr('类型')} value={kind} onChange={setKind} options={[['', tr('全部')], ...KINDS]} /></Toolbar>
        <DataTable label={tr('市场目录')} columns={columns} rows={rows?.slice(page * PAGE, (page + 1) * PAGE)} rowKey={i => i.id} loading={loading} error={err} onRetry={reload} paging={{ page, pageSize: PAGE, total: rows?.length, onPage: p => setPaged({ key, page: p }) }}
          empty={{ title: q || kind ? tr('没有符合条件的条目') : tr('目录是空的') }} footer={tr('用户只能安装目录里的内容。技能在安装时按固定版本从 GitHub 下载。')}
          rowActions={i => <RowMenu items={[{ label: i.hidden ? tr('重新显示') : tr('隐藏'), icon: i.hidden ? <Eye size={15} /> : <EyeOff size={15} />, onClick: () => void hide(i) }, i.origin === 'custom' && { label: tr('从目录删除'), icon: <Trash2 size={15} />, danger: true, onClick: () => void remove(i) }]} />} />
      </Section>
      {sheet === 'scan' && <Scan onClose={() => setSheet('')} onAdded={reload} />}
      {sheet === 'persona' && <PersonaAdd onClose={() => setSheet('')} onAdded={() => { setSheet(''); reload(); }} />}
    </>
  );
}

function Scan({ onClose, onAdded }: { onClose: () => void; onAdded: () => void }) {
  const [f, setF] = useState({ repo: '', ref: '', path: '', kind: '' });
  const [busy, setBusy] = useState<'' | 'scan' | 'add'>('');
  const [err, setErr] = useState('');
  const [res, setRes] = useState<ScanResp | null>(null);
  const [cands, setCands] = useState<Cand[]>([]);
  const [picked, setPicked] = useState<string[]>([]);
  const [ack, setAck] = useState(false);
  const [done, setDone] = useState<{ added: number; errors: { id: string; error: string }[] } | null>(null);
  const chosen = cands.filter(c => picked.includes(c.item.id)), needAck = chosen.some(c => c.item.license === 'unknown');
  const edit = (id: string, p: Partial<CatalogItem>) => setCands(cs => cs.map(c => (c.item.id === id ? { ...c, item: { ...c.item, ...p } } : c)));

  async function scan() {
    setBusy('scan'); setErr(''); setRes(null); setCands([]); setPicked([]); setAck(false); setDone(null);
    try { const r = await api<ScanResp>('/platform/catalog/github/scan', 'POST', { repo: f.repo.trim(), ref: f.ref.trim() || undefined, path: f.path.trim() || undefined, kind: f.kind || undefined }); setRes(r); setCands(r.candidates); } catch (e) { setErr(errText(e, tr('没能读取仓库'))); } finally { setBusy(''); }
  }
  async function add() {
    setBusy('add'); setErr('');
    try {
      const r = await api<{ added: string[]; errors: { id: string; error: string }[] }>('/platform/catalog/items', 'POST', { items: chosen.map(c => c.item), acceptUnknownLicense: needAck && ack });
      setDone({ added: r.added.length, errors: r.errors }); setCands(cs => cs.map(c => (r.added.includes(c.item.id) ? { ...c, inCatalog: true } : c))); setPicked([]); if (r.added.length) onAdded();
    } catch (e) { setErr(errText(e, tr('没能加入目录'))); } finally { setBusy(''); }
  }
  return (
    <Sheet title={tr('从 GitHub 添加')} subtitle={tr('读取仓库里的技能和连接器，再选择要加入的。')} size="xl" onClose={onClose} dirty={picked.length > 0}
      footer={cands.length > 0 && <>{needAck && <span className="flex-1 min-w-[240px]"><CheckRow label={tr('我核对过，许可证未知的条目可以使用和分发')} checked={ack} onChange={setAck} /></span>}<Button variant="primary" disabled={!!busy || !chosen.length || (needAck && !ack)} onClick={() => void add()}>{busy === 'add' ? tr('正在加入…') : tr('加入 {0} 项', chosen.length)}</Button></>}>
      <form className="flex flex-col gap-4" onSubmit={e => { e.preventDefault(); void scan(); }}>
        <Field label={tr('仓库')} required><TextInput value={f.repo} onChange={e => setF({ ...f, repo: e.target.value })} required placeholder="owner/repo" /></Field>
        <FieldGrid cols={3}>
          <Field label={tr('分支或标签')} optional><TextInput value={f.ref} onChange={e => setF({ ...f, ref: e.target.value })} /></Field>
          <Field label={tr('子目录')} optional><TextInput value={f.path} onChange={e => setF({ ...f, path: e.target.value })} /></Field>
          <Field label={tr('找什么')}><Select value={f.kind} onChange={e => setF({ ...f, kind: e.target.value })} options={[['', tr('技能和连接器')], ['skill', tr('只找技能')], ['mcp', tr('只找连接器')]]} /></Field>
        </FieldGrid>
        <div className="flex flex-wrap items-center gap-3"><Button type="submit" variant={cands.length ? 'quiet' : 'primary'} disabled={!!busy}>{busy === 'scan' ? tr('正在读取…') : tr('读取仓库')}</Button><span className="text-xs text-[var(--lx-text-2)]">{tr('GitHub 限制访问次数时，可以在服务器上设置 GITHUB_TOKEN。')}</span></div>
      </form>
      {err && <Banner tone="danger" title={err} />}
      {done && <Banner tone={done.errors.length ? 'warning' : 'success'} title={tr('已加入 {0} 项。', done.added)}>{done.errors.map(e => <span key={e.id} className="block">{e.id}: {e.error}</span>)}</Banner>}
      {res && res.licenseUnknown && <Banner tone="warning" title={tr('GitHub 没有认出这个仓库的许可证。')}>{tr('加入前请自己核对是否允许使用和分发。')}</Banner>}
      {res && !cands.length && <Banner tone="neutral" title={tr('没有找到可以加入的内容。')}>{tr('技能目录里要有 SKILL.md，连接器要有 server.json 或在 README 里写明 mcpServers。')}</Banner>}
      {res && cands.length > 0 && <SheetSection title={tr('找到 {0} 项', cands.length)} actions={<span className="text-xs text-[var(--lx-text-2)] inline-flex items-center gap-2">{res.repo} @ {res.commit.slice(0, 7)} <LicenseBadge item={{ license: res.license, licenseUnknown: res.licenseUnknown }} /></span>}>
        {res.truncated && <p className="text-xs text-[var(--lx-text-2)] mb-2">{tr('内容太多，只列出前一部分。可以填子目录缩小范围。')}</p>}
        <ul className="divide-y divide-[var(--lx-border)] border-y border-[var(--lx-border)]">{cands.map(c => {
          const id = c.item.id, on = picked.includes(id);
          return <li key={id} className="py-3 flex flex-col gap-3">
            <CheckRow disabled={!c.valid || c.inCatalog} checked={on} onChange={v => setPicked(p => (v ? [...p, id] : p.filter(x => x !== id)))}
              label={<span className="inline-flex flex-wrap items-center gap-2"><span className="font-medium break-all">{c.item.name || id}</span><Tag>{kindName(c.item.kind)}</Tag><LicenseBadge item={c.item} />{c.inCatalog && <Tag>{tr('已在目录里')}</Tag>}{c.item.kind === 'mcp' && !c.installable && <Tag>{tr('只能查看，不能直接安装')}</Tag>}</span>}
              help={<>{!on && <span className="block">{c.item.description}</span>}<span className="block break-all">{c.item.source.path || c.item.source.repo}{c.files ? tr('，{0} 个文件，{1} KB', c.files, ((c.bytes ?? 0) / 1024).toFixed(0)) : ''}</span></>} />
            {on && <div className="pl-[26px] grid sm:grid-cols-[minmax(0,1fr)_180px] gap-3"><Field label={tr('说明')}><TextArea rows={2} value={c.item.description} onChange={e => edit(id, { description: e.target.value })} /></Field><Field label={tr('分类')}><Select value={c.item.category} onChange={e => edit(id, { category: e.target.value })} options={CATEGORIES} /></Field></div>}
            {(c.error || c.warnings.length > 0) && <div className="pl-[26px] text-xs">{c.error && <div className="text-[var(--lx-danger)]">{c.error}</div>}{c.warnings.map(w => <div key={w} className="text-[var(--lx-warning)]">{w}</div>)}</div>}
          </li>;
        })}</ul>
      </SheetSection>}
    </Sheet>
  );
}
