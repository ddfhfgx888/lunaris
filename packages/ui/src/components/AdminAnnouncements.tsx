// 管理后台 → 公告：在网页版、桌面端和 Android 显示的通知。列表 + 抽屉里新建 / 编辑，内容由若干区块组成，可随时预览。
import { tr } from '../i18n';
import { useState } from 'react';
import { ArrowDown, ArrowUp, Eye, Pencil, Plus, Power, Trash2, X } from 'lucide-react';
import { api } from '../lib/api';
import { AnnouncementRichBody, type Announcement, type AnnouncementBlock, type AnnouncementBlockItem } from './AnnouncementCenter';
import {
  CheckRow, confirmAction, DataTable, errText, Field, FieldGrid, FilterSelect, FormSection, fromLocalInput, PageActions, RowMenu, runAction, Section, Select, Sheet, StatusBadge, Tag, TextArea, TextInput, TextLink, toLocalInput, Toolbar, useData, useTextFilter, When, type Column, type Option, type Tone,
} from './AdminUi';
import { PickChips } from './AdminOpenRouter';
import { Button } from './Button';
import { IconButton, Modal } from './ui';

type Row = Announcement & { enabled: boolean; status: string; planIds: string[]; createdAt: string };
type ModelItem = { slug: string; displayName: string; enabled: boolean };
type Draft = { title: string; summary: string; kind: Announcement['kind']; displayMode: Announcement['displayMode']; platforms: string[]; pinned: boolean; dismissible: boolean; enabled: boolean; startsAt: string; endsAt: string; blocks: AnnouncementBlock[] };

const PLATFORMS: Option[] = [['web', tr('网页版')], ['windows', 'Windows'], ['macos', 'macOS'], ['android', 'Android']];
const KINDS: Option[] = [['notice', tr('通知')], ['update', tr('更新')], ['promo', tr('优惠')], ['maintenance', tr('维护')]];
const MODES: Option[] = [['banner', tr('顶部横幅')], ['modal', tr('弹窗')], ['both', tr('横幅，首次另弹窗')]];
const STATUS: Record<string, readonly [Tone, string]> = { active: ['success', tr('显示中')], scheduled: ['info', tr('未开始')], expired: ['neutral', tr('已结束')], disabled: ['neutral', tr('已下线')] };
const BLOCKS: Record<AnnouncementBlock['type'], string> = { markdown: tr('正文'), image: tr('图片'), highlights: tr('要点'), models: tr('模型'), action: tr('按钮') };
const SETTINGS: Option[] = [['billing', tr('套餐与账单')], ['usage', tr('用量')], ['downloads', tr('下载客户端')], ['personalization', tr('个性化')], ['connectors', tr('连接器')], ['plugins', tr('插件')], ['skills', tr('技能')]];
const nameOf = (o: readonly Option[], v: string) => o.find(x => x[0] === v)?.[1] ?? v;

const draftOf = (a?: Row): Draft => ({
  title: a?.title ?? '', summary: a?.summary ?? '', kind: a?.kind ?? 'notice', displayMode: a?.displayMode ?? 'banner', platforms: a?.platforms ?? [], pinned: a?.pinned ?? false, dismissible: a?.dismissible ?? true,
  enabled: a?.enabled ?? true, startsAt: toLocalInput(a?.startsAt), endsAt: toLocalInput(a?.endsAt), blocks: a?.blocks ?? [{ type: 'markdown', text: '' }],
});

export function AnnouncementsAdmin() {
  const { data, err, loading, reload } = useData<{ data: Row[] }>('/platform/announcements');
  const models = useData<{ data: ModelItem[] }>('/platform/models');
  const [q, setQ] = useState('');
  const [status, setStatus] = useState('');
  const [edit, setEdit] = useState<{ row?: Row } | null>(null);
  const [preview, setPreview] = useState<Announcement | null>(null);
  const rows = useTextFilter(data?.data.filter(a => !status || a.status === status), q, a => [a.title, a.summary]);

  async function toggle(a: Row) {
    if (a.enabled && !(await confirmAction({ action: tr('下线公告'), target: a.title, effects: [tr('用户端不再显示这条公告，之后可以重新上线。')], danger: false }))) return;
    if (await runAction(() => api(`/platform/announcements/${a.id}`, 'PATCH', { enabled: !a.enabled }), a.enabled ? tr('已下线') : tr('已上线'))) reload();
  }
  async function remove(a: Row) {
    if (!(await confirmAction({ action: tr('删除公告'), target: a.title, effects: [tr('用户端立即不再显示，删除后无法恢复。')] }))) return;
    if (await runAction(() => api(`/platform/announcements/${a.id}`, 'DELETE'), tr('已删除'))) reload();
  }
  const columns: Column<Row>[] = [
    { key: 'title', header: tr('公告'), mobile: 'title', cell: a => <><span className="inline-flex items-center gap-2">{a.title}{a.pinned && <Tag>{tr('置顶')}</Tag>}</span>{a.summary && <span className="block text-xs font-normal text-[var(--lx-text-2)] truncate max-w-[360px]">{a.summary}</span>}</> },
    { key: 'kind', header: tr('类型'), hideBelow: 'lg', cell: a => nameOf(KINDS, a.kind) },
    { key: 'mode', header: tr('显示方式'), hideBelow: 'xl', cell: a => nameOf(MODES, a.displayMode) },
    { key: 'plat', header: tr('客户端'), cell: a => (a.platforms?.length ? a.platforms.map(p => nameOf(PLATFORMS, p)).join(tr('、')) : tr('全部')) },
    { key: 'time', header: tr('显示时间'), cell: a => (!a.startsAt && !a.endsAt ? tr('一直显示') : <>{a.startsAt ? <When at={a.startsAt} /> : tr('现在')} – {a.endsAt ? <When at={a.endsAt} /> : tr('不限')}</>) },
    { key: 'status', header: tr('状态'), mobile: 'badge', cell: a => { const s = STATUS[a.status] ?? ['neutral', a.status]; return <StatusBadge tone={s[0]}>{s[1]}</StatusBadge>; } },
  ];
  return (
    <>
      <PageActions><Button size="sm" variant="primary" onClick={() => setEdit({})}><Plus size={15} />{tr('新建公告')}</Button></PageActions>
      <Section flush>
        <Toolbar search={{ value: q, onChange: setQ, placeholder: tr('搜索标题或摘要') }} onReset={q || status ? () => { setQ(''); setStatus(''); } : undefined}>
          <FilterSelect label={tr('状态')} value={status} onChange={setStatus} options={[['', tr('全部')], ...Object.entries(STATUS).map(([k, v]) => [k, v[1]] as const)]} />
        </Toolbar>
        <DataTable label={tr('公告')} columns={columns} rows={rows} rowKey={a => a.id} loading={loading} error={err} onRetry={reload} onRowClick={a => setEdit({ row: a })}
          empty={data?.data.length ? { title: tr('没有符合条件的公告') } : { title: tr('还没有公告'), hint: tr('公告会显示在用户端顶部或弹窗里，可以设定时间和客户端。') }}
          rowActions={a => <RowMenu items={[
            { label: tr('编辑'), icon: <Pencil size={15} />, onClick: () => setEdit({ row: a }) }, { label: tr('预览'), icon: <Eye size={15} />, onClick: () => setPreview(a) },
            { label: a.enabled ? tr('下线') : tr('上线'), icon: <Power size={15} />, onClick: () => void toggle(a) }, { label: tr('删除'), icon: <Trash2 size={15} />, danger: true, onClick: () => void remove(a) },
          ]} />} />
      </Section>
      {edit && <Editor row={edit.row} models={(models.data?.data ?? []).filter(m => m.enabled)} onClose={() => setEdit(null)} onSaved={() => { setEdit(null); reload(); }} onPreview={setPreview} />}
      {preview && <Modal title={preview.title} onClose={() => setPreview(null)} wide><AnnouncementRichBody ann={preview} onDone={() => setPreview(null)} /></Modal>}
    </>
  );
}

function Editor({ row, models, onClose, onSaved, onPreview }: { row?: Row; models: ModelItem[]; onClose: () => void; onSaved: () => void; onPreview: (a: Announcement) => void }) {
  const [base] = useState(() => draftOf(row));
  const [f, setF] = useState(base);
  const [err, setErr] = useState('');
  const [busy, setBusy] = useState(false);
  const set = (p: Partial<Draft>) => setF(x => ({ ...x, ...p }));
  const badRange = !!f.startsAt && !!f.endsAt && f.endsAt <= f.startsAt;
  const body = () => ({ ...f, title: f.title.trim(), summary: f.summary.trim(), startsAt: fromLocalInput(f.startsAt), endsAt: fromLocalInput(f.endsAt) });
  const setBlock = (i: number, b: AnnouncementBlock) => set({ blocks: f.blocks.map((x, j) => (j === i ? b : x)) });
  const move = (i: number, d: number) => { const a = [...f.blocks]; [a[i], a[i + d]] = [a[i + d], a[i]]; set({ blocks: a }); };
  const add = (type: AnnouncementBlock['type']) => set({ blocks: [...f.blocks, type === 'markdown' ? { type, text: '' } : type === 'image' ? { type, url: '', caption: '' } : type === 'highlights' ? { type, items: [{ label: '', value: '' }] } : type === 'models' ? { type, items: [{ slug: '', label: '', badge: '', note: '' }] } : { type, label: '', actionType: 'open_url', target: '' }] });

  async function save() {
    if (badRange) return;
    setBusy(true); setErr('');
    try { await api(row ? `/platform/announcements/${row.id}` : '/platform/announcements', row ? 'PATCH' : 'POST', body()); onSaved(); } catch (e) { setErr(errText(e, tr('保存失败'))); } finally { setBusy(false); }
  }
  return (
    <Sheet title={row ? tr('编辑公告') : tr('新建公告')} size="xl" onClose={onClose} dirty={!busy && JSON.stringify(f) !== JSON.stringify(base)} onSubmit={() => void save()}
      footer={<>{err && <span role="alert" className="flex-1 text-sm text-[var(--lx-danger-text)]">{err}</span>}<Button variant="quiet" onClick={() => onPreview({ ...body(), id: 'preview', title: f.title || tr('没有标题') })}><Eye size={15} />{tr('预览')}</Button><Button variant="ghost" onClick={onClose}>{tr('取消')}</Button><Button type="submit" variant="primary" disabled={busy}>{busy ? tr('正在保存…') : row ? tr('保存') : f.enabled ? tr('发布') : tr('存为下线')}</Button></>}>
      <div>
        <FormSection title={tr('基本信息')}>
          <Field label={tr('标题')} required><TextInput value={f.title} onChange={e => set({ title: e.target.value })} required maxLength={140} /></Field>
          <Field label={tr('摘要')} help={tr('横幅上标题后面的一句话。')} optional><TextInput value={f.summary} onChange={e => set({ summary: e.target.value })} /></Field>
          <FieldGrid>
            <Field label={tr('类型')}><Select value={f.kind} onChange={e => set({ kind: e.target.value as Draft['kind'] })} options={KINDS} /></Field>
            <Field label={tr('显示方式')}><Select value={f.displayMode} onChange={e => set({ displayMode: e.target.value as Draft['displayMode'] })} options={MODES} /></Field>
          </FieldGrid>
        </FormSection>
        <FormSection title={tr('内容')} description={tr('打开公告后看到的内容，按顺序显示。')}>
          {f.blocks.map((b, i) => (
            <fieldset key={i} className="border border-[var(--lx-border)] rounded-xl p-4 flex flex-col gap-3 min-w-0">
              <div className="flex items-center gap-1"><span className="text-[13px] font-medium flex-1">{BLOCKS[b.type]}</span>
                <IconButton label={tr('上移')} disabled={i === 0} onClick={() => move(i, -1)}><ArrowUp size={15} /></IconButton><IconButton label={tr('下移')} disabled={i === f.blocks.length - 1} onClick={() => move(i, 1)}><ArrowDown size={15} /></IconButton>
                <IconButton label={tr('移除这一块')} onClick={() => set({ blocks: f.blocks.filter((_, j) => j !== i) })}><Trash2 size={15} /></IconButton></div>
              <BlockFields b={b} models={models} onChange={n => setBlock(i, n)} />
            </fieldset>
          ))}
          <div className="flex flex-wrap items-center gap-2"><span className="text-[13px] text-[var(--lx-text-2)]">{tr('添加')}</span>{(Object.keys(BLOCKS) as AnnouncementBlock['type'][]).map(t => <Button key={t} size="sm" disabled={f.blocks.length >= 20} onClick={() => add(t)}><Plus size={14} />{BLOCKS[t]}</Button>)}</div>
        </FormSection>
        <FormSection title={tr('谁能看到')}>
          <Field label={tr('客户端')} help={tr('都不选就是全部客户端。')}><PickChips label={tr('客户端')} options={PLATFORMS} value={f.platforms} onChange={platforms => set({ platforms })} /></Field>
          <FieldGrid>
            <Field label={tr('开始时间')} help={tr('不填就是立即开始。')} optional><TextInput type="datetime-local" value={f.startsAt} onChange={e => set({ startsAt: e.target.value })} /></Field>
            <Field label={tr('结束时间')} help={tr('不填就一直显示。')} error={badRange && tr('结束时间要晚于开始时间')} optional><TextInput type="datetime-local" value={f.endsAt} onChange={e => set({ endsAt: e.target.value })} /></Field>
          </FieldGrid>
          <CheckRow label={tr('置顶')} help={tr('有多条公告时排在前面。')} checked={f.pinned} onChange={pinned => set({ pinned })} />
          <CheckRow label={tr('用户可以关闭')} checked={f.dismissible} onChange={dismissible => set({ dismissible })} />
          <CheckRow label={tr('上线')} help={tr('关掉后只保存，用户看不到。')} checked={f.enabled} onChange={enabled => set({ enabled })} />
        </FormSection>
      </div>
    </Sheet>
  );
}

function BlockFields({ b, models, onChange }: { b: AnnouncementBlock; models: ModelItem[]; onChange: (b: AnnouncementBlock) => void }) {
  const items = b.items ?? [];
  const setItem = (i: number, p: Partial<AnnouncementBlockItem>) => onChange({ ...b, items: items.map((x, j) => (j === i ? { ...x, ...p } : x)) });
  const drop = (i: number) => <IconButton label={tr('移除')} onClick={() => onChange({ ...b, items: items.filter((_, j) => j !== i) })}><X size={15} /></IconButton>;
  const modelOptions = (cur?: string): Option[] => [['', tr('选择模型')], ...(cur && !models.some(m => m.slug === cur) ? [[cur, cur] as const] : []), ...models.map(m => [m.slug, m.displayName] as const)];
  if (b.type === 'markdown') return <TextArea aria-label={tr('正文')} rows={4} value={b.text ?? ''} onChange={e => onChange({ ...b, text: e.target.value })} placeholder={tr('支持 Markdown，例如 **加粗** 和链接')} />;
  if (b.type === 'image') return <FieldGrid><Field label={tr('图片地址')}><TextInput value={b.url ?? ''} onChange={e => onChange({ ...b, url: e.target.value })} placeholder="https://…" /></Field><Field label={tr('图片说明')} optional><TextInput value={b.caption ?? ''} onChange={e => onChange({ ...b, caption: e.target.value })} /></Field></FieldGrid>;
  if (b.type === 'highlights') return <>
    {items.map((it, i) => <div key={i} className="flex items-center gap-2"><TextInput aria-label={tr('名称')} value={it.label ?? ''} onChange={e => setItem(i, { label: e.target.value })} placeholder={tr('名称')} /><TextInput aria-label={tr('内容')} value={it.value ?? ''} onChange={e => setItem(i, { value: e.target.value })} placeholder={tr('内容')} />{drop(i)}</div>)}
    <TextLink className="self-start" onClick={() => onChange({ ...b, items: [...items, { label: '', value: '' }] })}>{tr('再加一条')}</TextLink>
  </>;
  if (b.type === 'models') return <>
    {items.map((it, i) => <div key={i} className="flex items-start gap-2"><div className="flex-1 grid sm:grid-cols-3 gap-2 min-w-0">
      <Select aria-label={tr('模型')} value={it.slug ?? ''} onChange={e => setItem(i, { slug: e.target.value, label: models.find(m => m.slug === e.target.value)?.displayName ?? e.target.value })} options={modelOptions(it.slug)} />
      <TextInput aria-label={tr('角标')} value={it.badge ?? ''} onChange={e => setItem(i, { badge: e.target.value })} placeholder={tr('角标，可不填')} /><TextInput aria-label={tr('说明')} value={it.note ?? ''} onChange={e => setItem(i, { note: e.target.value })} placeholder={tr('一句说明，可不填')} /></div>{drop(i)}</div>)}
    <TextLink className="self-start" onClick={() => onChange({ ...b, items: [...items, { slug: '', label: '', badge: '', note: '' }] })}>{tr('再加一个模型')}</TextLink>
  </>;
  const type = b.actionType ?? 'select_model';
  return <FieldGrid cols={3}>
    <Field label={tr('按钮文字')}><TextInput value={b.label ?? ''} onChange={e => onChange({ ...b, label: e.target.value })} /></Field>
    <Field label={tr('点击后')}><Select value={type} onChange={e => onChange({ ...b, actionType: e.target.value as NonNullable<AnnouncementBlock['actionType']>, target: '' })} options={[['open_url', tr('打开链接')], ['select_model', tr('切换到模型')], ['open_settings', tr('打开设置')]]} /></Field>
    {type === 'open_url' ? <Field label={tr('链接')}><TextInput value={b.target ?? ''} onChange={e => onChange({ ...b, target: e.target.value })} placeholder="https://…" /></Field>
      : type === 'select_model' ? <Field label={tr('模型')}><Select value={b.target ?? ''} onChange={e => onChange({ ...b, target: e.target.value })} options={modelOptions(b.target)} /></Field>
        : <Field label={tr('设置页')}><Select value={b.target ?? ''} onChange={e => onChange({ ...b, target: e.target.value })} options={[['', tr('选择一页')], ...(b.target && !SETTINGS.some(s => s[0] === b.target) ? [[b.target, b.target] as const] : []), ...SETTINGS]} /></Field>}
  </FieldGrid>;
}
