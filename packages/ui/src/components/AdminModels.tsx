// 管理后台 → 渠道与模型：模型列表、渠道、默认与展示、预设与价格。编辑模型见 AdminModelEditor，渠道见 AdminChannelList。
import { tr } from '../i18n';
import { useMemo, useState } from 'react';
import { Plus } from 'lucide-react';
import { api } from '../lib/api';
import { showToast } from '../lib/copy';
import { price } from '../lib/money';
import { useAdminNav, useSubPage } from '../lib/adminNav';
import {
  Banner, confirmAction, count, DangerRow, DataTable, errText, Field, FieldGrid, FilterSelect, KeyValue, Loaded, PageActions, RowMenu, runAction, SaveRow, Section, Select, StatusBadge, SwitchRow, Tabs, Tag, TextLink, TierTag, Toolbar,
  useData, useDraft, useTextFilter, When, type Column,
} from './AdminUi';
import { ChannelList } from './AdminChannelList';
import type { ChannelRow } from './AdminChannels';
import { useVideoEnabled } from './AdminGenerations';
import { HybridDialog } from './AdminHybrid';
import { CAPS, ModelEditor, priceKind, type FullModel, type Preset, type PriceSuggestion, type Route } from './AdminModelEditor';
import { ModelPickerDialog } from './AdminModelPicker';
import { OfficialPriceDialog } from './AdminOfficialPrice';
import { purposeText } from './AdminOpenRouter';
import { Button } from './Button';

export type { PriceSuggestion } from './AdminModelEditor';
type Named = { id: string; name: string };
const NOT_CHAT = ['transcription', 'tts', 'image_gen', 'video_gen'];

// ---------- 模型列表 ----------

const isFree = (m: FullModel) => { const k = priceKind(m.capabilities); return k === 'call' ? !m.pricePerCall : k === 'chat' ? !m.priceInputPerM && !m.priceOutputPerM : !m.media?.unitPrice; };
function PriceCell({ m }: { m: FullModel }) {
  const k = priceKind(m.capabilities);
  if (isFree(m)) return <StatusBadge tone="warning" title={tr('价格是 0，用户使用不会扣费')}>{tr('未定价')}</StatusBadge>;
  if (k === 'image') return <>{tr('{0} / 张', price(m.media?.unitPrice))}</>;
  if (k === 'video') return <>{tr('{0} / 秒', price(m.media?.unitPrice))}</>;
  if (k === 'call') return <>{tr('{0} / 次', price(m.pricePerCall))}</>;
  return <span className="block" title={tr('缓存读 {0}，缓存写 {1}', m.priceCacheReadPerM == null ? tr('同输入') : price(m.priceCacheReadPerM), m.priceCacheWritePerM == null ? tr('同输入') : price(m.priceCacheWritePerM))}><span className="block">{tr('输入 {0}', price(m.priceInputPerM))}</span><span className="block">{tr('输出 {0}', price(m.priceOutputPerM))}</span></span>;
}

function RoutesCell({ routes }: { routes: Route[] }) {
  const on = routes.filter(r => r.enabled);
  if (!on.length) return <StatusBadge tone="danger">{tr('没有可用路由')}</StatusBadge>;
  return <span title={routes.map(r => `${r.channelName ?? '—'}：${purposeText(r.purposes)}${r.enabled ? '' : tr('（已停用）')}`).join('\n')}>{on[0].channelName ?? '—'}{on.length > 1 && <span className="text-[var(--lx-text-2)]">{tr('，另有 {0} 条', on.length - 1)}</span>}
    {on.some(r => r.purposes?.length) && <span className="block text-xs text-[var(--lx-text-2)]">{tr('按用途分流')}</span>}</span>;
}

function ModelList({ state, channels, onEdit, onPrices, refresh }: { state: { data: { data: FullModel[] } | null; err: string; loading: boolean }; channels: Named[]; onEdit: (id: string) => void; onPrices: () => void; refresh: () => void }) {
  const videoOn = useVideoEnabled();
  const nav = useAdminNav();
  const [q, setQ] = useState('');
  const [chan, setChan] = useState('');
  const [cap, setCap] = useState('');
  const [status, setStatus] = useState(nav.location.params.status ?? '');
  const all = state.data?.data;
  const filtered = useMemo(() => all?.filter(m => (!chan || m.routes.some(r => r.channelId === chan)) && (!cap || (cap === 'chat' ? priceKind(m.capabilities) === 'chat' : m.capabilities.includes(cap)))
    && (!status || (status === 'on' ? m.enabled : status === 'off' ? !m.enabled : isFree(m)))), [all, chan, cap, status]);
  const rows = useTextFilter(filtered, q, m => [m.slug, m.displayName, ...m.routes.map(r => r.upstreamName)]);
  const unpriced = all?.filter(m => m.enabled && isFree(m)).length ?? 0;
  const patch = async (m: FullModel, enabled: boolean) => { if (await runAction(() => api(`/platform/models/${m.id}`, 'PATCH', { enabled }), enabled ? tr('模型已启用') : tr('模型已停用'))) refresh(); };
  const columns: Column<FullModel>[] = [
    { key: 'name', header: tr('模型'), mobile: 'title', cell: m => <><span className="inline-flex items-center gap-1.5">{m.displayName}{m.minTier && m.minTier !== 'free' && <TierTag tier={m.minTier} />}{m.imageTierEffective === 'advanced' && <Tag>{tr('高级图片')}</Tag>}</span><div className="text-xs text-[var(--lx-text-2)] font-mono max-w-[260px] truncate" title={m.slug}>{m.slug}</div></> },
    { key: 'routes', header: tr('渠道'), cell: m => <RoutesCell routes={m.routes} /> },
    { key: 'caps', header: tr('能力'), hideBelow: 'xl', wrap: true, cell: m => <span className="text-[var(--lx-text-2)]">{CAPS.filter(c => m.capabilities.includes(c[0])).map(c => c[1]).join(tr('、')) || '—'}</span> },
    { key: 'ctx', header: tr('上下文'), align: 'right', hideBelow: 'lg', cell: m => (m.contextWindow ? `${Math.round(m.contextWindow / 1000)}K` : '—') },
    { key: 'price', header: tr('用户价格'), align: 'right', cell: m => <PriceCell m={m} /> },
    { key: 'state', header: tr('状态'), mobile: 'badge', cell: m => <StatusBadge tone={m.enabled ? 'success' : 'neutral'}>{m.enabled ? tr('启用') : tr('停用')}</StatusBadge> },
  ];
  return (
    <>
      {unpriced > 0 && <Banner tone="warning" title={tr('{0} 个启用的模型没有价格。', unpriced)} action={<Button size="sm" onClick={onPrices}>{tr('按官方价填写')}</Button>}>{tr('用户使用它们不会扣费。')}</Banner>}
      <Section flush>
        <Toolbar search={{ value: q, onChange: setQ, placeholder: tr('搜索模型') }} summary={rows && tr('{0} 个模型', count(rows.length))} onReset={q || chan || cap || status ? () => { setQ(''); setChan(''); setCap(''); setStatus(''); } : undefined}>
          <FilterSelect label={tr('渠道')} value={chan} onChange={setChan} options={[['', tr('全部')], ...channels.map(c => [c.id, c.name] as const)]} />
          <FilterSelect label={tr('类型')} value={cap} onChange={setCap} options={[['', tr('全部')], ['chat', tr('对话')], ...CAPS.filter(c => NOT_CHAT.includes(c[0]) && (videoOn || c[0] !== 'video_gen'))]} />
          <FilterSelect label={tr('状态')} value={status} onChange={setStatus} options={[['', tr('全部')], ['on', tr('启用')], ['off', tr('停用')], ['unpriced', tr('未定价')]]} />
        </Toolbar>
        <DataTable label={tr('模型')} columns={columns} rows={rows} rowKey={m => m.id} loading={state.loading} error={state.err} onRetry={refresh} onRowClick={m => onEdit(m.id)}
          empty={all?.length ? { title: tr('没有符合条件的模型') } : { title: tr('还没有模型'), hint: tr('先添加渠道，再从渠道导入模型。'), action: <Button size="sm" onClick={() => nav.goto('models/channels')}>{tr('去渠道')}</Button> }}
          rowActions={m => <RowMenu items={[
            { label: tr('编辑'), onClick: () => onEdit(m.id) },
            { label: m.enabled ? tr('停用') : tr('启用'), danger: m.enabled, onClick: async () => { if (!m.enabled || await confirmAction({ action: tr('停用模型'), target: m.displayName, effects: [tr('用户立即不能再选它，可以随时重新启用。')] })) await patch(m, !m.enabled); } },
            { label: tr('删除'), danger: true, onClick: async () => { if (await confirmAction({ action: tr('删除模型'), target: m.displayName, effects: [tr('价格、路由和参数一起删除，无法恢复。'), tr('只是暂时不用时，请选停用。')] }) && await runAction(() => api(`/platform/models/${m.id}`, 'DELETE'), tr('模型已删除'))) refresh(); } },
          ]} />}
          footer={tr('价格为每百万 token。')} />
      </Section>
    </>
  );
}

// ---------- 默认与展示 ----------

const DEF: [string, string, string?, string?][] = [
  ['chat', tr('对话')], ['title', tr('起标题'), undefined, tr('不指定时，用第一条消息的开头当标题。')], ['summary', tr('回顾与摘要')], ['research', tr('研究')], ['subagent', tr('项目子任务')],
  ['transcribe', tr('听写'), 'transcription'], ['speech', tr('朗读'), 'tts'], ['image', tr('生成图片'), 'image_gen'], ['video', tr('生成视频'), 'video_gen'],
];

export function DefaultModels({ models }: { models: FullModel[] }) {
  const videoOn = useVideoEnabled();
  const state = useData<{ defaults?: Record<string, string> }>('/platform/settings');
  const d = useDraft<Record<string, string>>(state.data ? Object.fromEntries(DEF.map(([k]) => [k, state.data!.defaults?.[k] ?? ''])) : null);
  const [saving, setSaving] = useState(false);
  async function save() {
    setSaving(true);
    if (await runAction(() => api('/platform/settings/defaults', 'PUT', { ...Object.fromEntries(Object.entries(state.data?.defaults ?? {}).filter(([k]) => !(k in d.v!))), ...Object.fromEntries(Object.entries(d.v!).filter(([, x]) => x)) }), tr('已保存'))) d.commit();
    setSaving(false);
  }
  return (
    <Section title={tr('默认模型')} description={tr('用户自己的选择优先，其次是套餐里的设置，最后才用这里的。')}>
      <Loaded state={state} lines={6}>{() => d.v && (
        <form className="flex flex-col gap-4" onSubmit={e => { e.preventDefault(); void save(); }}>
          <FieldGrid cols={3}>{DEF.filter(x => videoOn || x[0] !== 'video').map(([k, label, cap, help]) => {
            const opts = models.filter(m => m.enabled && (cap ? m.capabilities.includes(cap) : !NOT_CHAT.some(c => m.capabilities.includes(c))));
            const cur = d.v![k];
            return <Field key={k} label={label} help={help}><Select value={cur} onChange={e => d.set({ [k]: e.target.value })} options={[['', tr('自动')], ...opts.map(m => [m.slug, m.displayName] as const), ...(cur && !opts.some(m => m.slug === cur) ? [[cur, tr('{0}（不可用）', cur)] as const] : [])]} /></Field>;
          })}</FieldGrid>
          <TitleTest model={d.v.title} />
          <SaveRow dirty={d.dirty} saving={saving} onReset={d.reset} />
        </form>
      )}</Loaded>
    </Section>
  );
}

/** 试着起一次标题：POST /platform/diagnostics/title */
function TitleTest({ model }: { model: string }) {
  const [busy, setBusy] = useState(false);
  const [res, setRes] = useState<{ ok: boolean; title?: string; reason?: string; model?: string; channelName?: string; latencyMs?: number } | null>(null);
  async function test() {
    setBusy(true); setRes(null);
    try { setRes(await api('/platform/diagnostics/title', 'POST', model ? { model } : {})); } catch (e) { setRes({ ok: false, reason: errText(e) }); } finally { setBusy(false); }
  }
  return (
    <div className="flex flex-col gap-2 items-start">
      <TextLink disabled={busy} onClick={test}>{busy ? tr('正在测试…') : tr('测试起标题')}</TextLink>
      {res && <Banner tone={res.ok ? 'success' : 'danger'} title={res.ok ? tr('起的标题：{0}', res.title) : tr('起标题失败。')} onClose={() => setRes(null)}>{res.reason}{' '}{[res.model, res.channelName, res.latencyMs != null && tr('{0} 秒', (res.latencyMs / 1000).toFixed(1))].filter(Boolean).join(tr('，'))}</Banner>}
    </div>
  );
}

function AutoEffort() {
  const state = useData<{ auto_effort?: { enabled?: boolean; sensitivity?: string } }>('/platform/settings');
  const save = async (p: object) => { const c = state.data?.auto_effort; if (await runAction(() => api('/platform/settings/auto_effort', 'PUT', { enabled: c?.enabled !== false, sensitivity: c?.sensitivity ?? 'balanced', ...p }), tr('已保存'))) state.reload(); };
  return (
    <Section title={tr('自动选思考强度')}>
      <Loaded state={state} lines={2}>{d => <div className="flex flex-col gap-4">
        <SwitchRow label={tr('提供“自动”档')} help={tr('用户选“自动”时，简单问题少想，代码、数学和长材料多想。按规则判断，不额外花 token。')} checked={d.auto_effort?.enabled !== false} onChange={enabled => save({ enabled })} />
        {d.auto_effort?.enabled !== false && <Field className="max-w-xs" label={tr('倾向')}><Select value={d.auto_effort?.sensitivity ?? 'balanced'} onChange={e => save({ sensitivity: e.target.value })} options={[['low', tr('更省')], ['balanced', tr('均衡')], ['high', tr('多想一些')]]} /></Field>}
      </div>}</Loaded>
    </Section>
  );
}

// ---------- 预设与价格 ----------

type PresetInfo = { rules?: number; total?: number; updatedAt?: string; overlay?: { active: boolean; updatedAt?: string } };

/** 逐个模型查预设并写回；mode：fill 只补空、overwrite 全部替换、reasoning 只更新思考档位 */
async function syncPresets(mode: 'fill' | 'overwrite' | 'reasoning', onStep: (i: number, n: number) => void) {
  const all = (await api<{ data: FullModel[] }>('/platform/models')).data;
  let changed = 0, nomatch = 0, failed = 0;
  const over = mode === 'overwrite';
  for (const [i, m] of all.entries()) {
    onStep(i + 1, all.length);
    const r = await api<{ matched: boolean; preset: Preset; priceSuggestion?: PriceSuggestion }>(`/platform/model-presets?name=${encodeURIComponent(m.routes[0]?.upstreamName || m.slug)}`).catch(() => null);
    const p = r?.preset;
    if (!r?.matched || !p || (mode === 'reasoning' && !p.reasoning)) { nomatch++; continue; }
    const body: Record<string, unknown> = {};
    if (p.reasoning && (mode !== 'fill' || !m.reasoning?.levels?.length)) body.reasoning = p.reasoning;
    if (mode !== 'reasoning') {
      if (p.contextWindow && (over || !m.contextWindow)) body.contextWindow = p.contextWindow;
      if (p.maxOutput && (over || !m.maxOutput)) body.maxOutput = p.maxOutput;
      if (p.thinkingVisibility && (over || m.thinkingVisibility === 'none') && p.thinkingVisibility !== m.thinkingVisibility) body.thinkingVisibility = p.thinkingVisibility;
      if (p.capabilities?.length) { const caps = over ? p.capabilities : [...new Set([...m.capabilities, ...p.capabilities])]; if (caps.length !== m.capabilities.length || over) body.capabilities = caps; }
      if (p.inputModalities?.length && (over || !m.inputModalities?.length)) body.inputModalities = p.inputModalities;
      const sg = r.priceSuggestion ?? p.priceSuggestion;
      if (sg?.priceInputPerM != null && priceKind(m.capabilities) === 'chat') {
        if (over || (!m.priceInputPerM && !m.priceOutputPerM)) { body.priceInputPerM = sg.priceInputPerM; body.priceOutputPerM = sg.priceOutputPerM ?? 0; }
        if (sg.priceCacheReadPerM != null && (over || m.priceCacheReadPerM == null)) body.priceCacheReadPerM = sg.priceCacheReadPerM;
        if (sg.priceCacheWritePerM != null && (over || m.priceCacheWritePerM == null)) body.priceCacheWritePerM = sg.priceCacheWritePerM;
      }
    }
    if (!Object.keys(body).length) continue;
    try { await api(`/platform/models/${m.id}`, 'PATCH', body); changed++; } catch { failed++; }
  }
  return { changed, nomatch, failed };
}

function Library({ onPrices, refresh }: { onPrices: () => void; refresh: () => void }) {
  const info = useData<PresetInfo>('/platform/model-presets');
  const [busy, setBusy] = useState('');
  const [note, setNote] = useState<{ bad: boolean; text: string } | null>(null);
  async function sync(mode: 'fill' | 'overwrite' | 'reasoning') {
    const text = { fill: null, overwrite: { action: tr('用预设覆盖'), target: tr('所有匹配的模型'), effects: [tr('上下文、最大输出、能力、思考档位和价格都会被替换，手动改过的值会丢失。'), tr('路由不变。')] }, reasoning: { action: tr('更新思考档位'), target: tr('所有匹配的模型'), effects: [tr('手动改过的思考档位会被替换，价格和路由不变。')], danger: false } }[mode];
    if (text && !(await confirmAction(text))) return;
    setNote(null); setBusy(tr('正在处理…'));
    try {
      const r = await syncPresets(mode, (i, n) => setBusy(tr('正在处理 {0} / {1}…', i, n)));
      setNote({ bad: r.failed > 0, text: [tr('更新了 {0} 个模型', r.changed), r.nomatch && tr('{0} 个没有预设', r.nomatch), r.failed && tr('{0} 个保存失败', r.failed)].filter(Boolean).join(tr('，')) }); refresh();
    } catch (e) { setNote({ bad: true, text: errText(e) }); } finally { setBusy(''); }
  }
  async function online() {
    setNote(null); setBusy(tr('正在更新…'));
    try {
      const r = await api<{ sources: { name: string; ok: boolean; count: number }[]; updated: number; total: number }>('/platform/model-presets/refresh', 'POST');
      const bad = r.sources.filter(x => !x.ok);
      setNote({ bad: bad.length > 0, text: tr('更新了 {0} / {1} 条预设', r.updated, r.total) + (bad.length ? tr('，这些来源失败：{0}', bad.map(x => x.name).join(tr('、'))) : '') }); info.reload();
    } catch (e) { setNote({ bad: true, text: errText(e) }); } finally { setBusy(''); }
  }
  const dis = !!busy;
  return (
    <>
      {busy && <Banner tone="info">{busy}</Banner>}
      {note && <Banner tone={note.bad ? 'warning' : 'success'} onClose={() => setNote(null)}>{note.text}</Banner>}
      <Section title={tr('官方价格')}>
        <DangerRow title={tr('按官方价填写')} help={tr('用模型厂商的官方标价填写或覆盖用户价格。先预览，再应用。')} action={<Button size="sm" onClick={onPrices}>{tr('预览价格')}</Button>} />
      </Section>
      <Section title={tr('模型预设库')} description={tr('按模型名提供上下文、能力、思考档位和参考价。导入模型时自动套用，已有的模型不会自动改。')}>
        <Loaded state={info} lines={2}>{d => <KeyValue items={[
          [tr('预设数量'), tr('{0} 条', count(d.rules))], [tr('内置数据'), <When key="a" at={d.updatedAt} dateOnly />],
          [tr('联网更新'), d.overlay?.active ? <span key="b"><When at={d.overlay.updatedAt} />{' '}<TextLink disabled={dis} onClick={async () => { if (await runAction(() => api('/platform/model-presets/overlay', 'DELETE'), tr('已恢复内置数据'))) info.reload(); }}>{tr('恢复内置数据')}</TextLink></span> : tr('没有更新过')],
        ]} />}</Loaded>
        <div className="flex flex-col divide-y divide-[var(--lx-border)] [&>*]:py-3 mt-4 border-t border-[var(--lx-border)] -mb-3">
          <DangerRow title={tr('更新预设库')} help={tr('从网上获取最新的模型资料和参考价，不改已有模型。')} action={<Button size="sm" disabled={dis} onClick={online}>{tr('更新')}</Button>} />
          <DangerRow title={tr('补全已有模型')} help={tr('只填写空着的项，不改已有的值。')} action={<Button size="sm" disabled={dis} onClick={() => sync('fill')}>{tr('补全')}</Button>} />
          <DangerRow title={tr('只更新思考档位')} help={tr('价格、上下文和路由不变。')} action={<Button size="sm" disabled={dis} onClick={() => sync('reasoning')}>{tr('更新')}</Button>} />
          <DangerRow title={tr('用预设覆盖已有模型')} help={tr('手动改过的值会丢失。')} action={<Button size="sm" className="!text-[var(--lx-danger-text)]" disabled={dis} onClick={() => sync('overwrite')}>{tr('覆盖')}</Button>} />
        </div>
      </Section>
    </>
  );
}

// ---------- 页面 ----------

export function Models({ onAddChannel }: { onAddChannel: () => void }) {
  const [sub, setSub] = useSubPage(['list', 'channels', 'defaults', 'library'] as const);
  const chans = useData<{ data: ChannelRow[] }>('/platform/channels');
  const full = useData<{ data: FullModel[] }>('/platform/models');
  const plans = useData<{ data: Named[] }>('/platform/plans');
  const [editId, setEditId] = useState<string | null>(null);
  const [open, setOpen] = useState<'price' | 'picker' | 'hybrid' | null>(null);
  const refresh = () => { chans.reload(); full.reload(); };
  const channels = (chans.data?.data ?? []).map(c => ({ id: c.id, name: c.name, upstreamType: c.upstreamType as string | undefined }));
  const models = full.data?.data ?? [];
  const editing = editId ? models.find(m => m.id === editId) : undefined;
  return (
    <>
      <PageActions><Button size="sm" variant="primary" onClick={onAddChannel}><Plus size={15} />{tr('添加渠道')}</Button></PageActions>
      <Tabs label={tr('渠道与模型')} value={sub} onChange={setSub} items={[{ id: 'list', label: tr('模型'), count: full.data?.data.length }, { id: 'channels', label: tr('渠道'), count: chans.data?.data.length }, { id: 'defaults', label: tr('默认与展示') }, { id: 'library', label: tr('预设与价格') }]} />
      {sub === 'list' && <ModelList state={full} channels={channels} onEdit={setEditId} onPrices={() => setOpen('price')} refresh={refresh} />}
      {sub === 'channels' && <ChannelList rows={chans.data?.data} loading={chans.loading} err={chans.err} reload={refresh} onAdd={onAddChannel} />}
      {sub === 'defaults' && <>
        <DefaultModels models={models} />
        <Section title={tr('模型选择器')}>
          <div className="flex flex-col divide-y divide-[var(--lx-border)] [&>*]:py-3 -my-3">
            <DangerRow title={tr('常用模型和顺序')} help={tr('用户打开选择器时先看到哪些模型。')} action={<Button size="sm" onClick={() => setOpen('picker')}>{tr('编辑')}</Button>} />
            <DangerRow title={tr('混合模式')} help={tr('在选择器里多一个选项，按每条消息的任务自动挑模型。')} action={<Button size="sm" disabled={!full.data} onClick={() => setOpen('hybrid')}>{tr('编辑')}</Button>} />
          </div>
        </Section>
        <AutoEffort />
      </>}
      {sub === 'library' && <Library onPrices={() => setOpen('price')} refresh={refresh} />}
      {editing && <ModelEditor key={editing.id} model={editing} channels={channels} plans={plans.data?.data ?? []} onClose={() => setEditId(null)} onSaved={refresh} />}
      {open === 'price' && <OfficialPriceDialog onClose={() => setOpen(null)} onDone={refresh} />}
      {open === 'picker' && <ModelPickerDialog onClose={() => setOpen(null)} onSaved={refresh} />}
      {open === 'hybrid' && <HybridDialog models={models} onClose={() => setOpen(null)} />}
    </>
  );
}
