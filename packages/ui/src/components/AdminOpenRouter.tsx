// 管理后台 → 路由用途与 OpenRouter：上游偏好表单、浏览 OpenRouter 模型、两个渠道分工、用途判断设置。
import { tr } from '../i18n';
import { useEffect, useMemo, useState } from 'react';
import { ChevronDown } from 'lucide-react';
import { api } from '../lib/api';
import { useInputDraft } from '../lib/inputDraft';
import { showToast } from '../lib/copy';
import { price } from '../lib/money';
import {
  Banner, CheckRow, confirmAction, errText, Field, FieldGrid, FilterSelect, FormSection, Loaded, MiniTable, NumberInput, Pagination, SaveRow, Select, Sheet, Skeleton, Tag, TextInput, TextLink, Toolbar,
  useData, useDebounced, useDraft,
} from './AdminUi';
import { Button } from './Button';
import { cx } from './ui';

// ---------- 用途 ----------

export const PURPOSES: [string, string][] = [['chat', tr('日常对话')], ['code', tr('Code 与长任务')], ['auxiliary', tr('辅助调用')]];
export const purposeText = (ps?: string[]) => (!ps || ps.length === 0 ? tr('全部用途') : ps.map(p => PURPOSES.find(x => x[0] === p)?.[1] ?? p).join(tr('、')));

/** 可多选的一组小按钮；选中的带勾，不只靠颜色区分 */
export function PickChips({ label, options, value, onChange, mono }: { label: string; options: readonly (readonly [string, string])[]; value: string[]; onChange: (v: string[]) => void; mono?: boolean }) {
  return (
    <span className="inline-flex flex-wrap gap-1.5" role="group" aria-label={label}>
      {options.map(([k, t]) => {
        const on = value.includes(k);
        return <button key={k} type="button" aria-pressed={on} onClick={() => onChange(on ? value.filter(x => x !== k) : [...value, k])}
          className={cx('px-2.5 h-7 max-md:h-9 rounded-md text-xs border whitespace-nowrap transition-colors', mono && 'font-mono', on ? 'bg-[var(--lx-selected)] border-[var(--lx-text-2)] font-medium' : 'border-[var(--lx-border-strong)] text-[var(--lx-text-2)] hover:bg-[var(--lx-hover)]')}>{on && '✓ '}{t}</button>;
      })}
    </span>
  );
}
export const PurposeChips = ({ value, onChange }: { value: string[]; onChange: (v: string[]) => void }) => <PickChips label={tr('用途')} options={PURPOSES} value={value} onChange={onChange} />;

const listOf = (s: string) => s.split(/[,，\n]+/).map(x => x.trim()).filter(Boolean);
/** 逗号分隔的列表：保留用户输入的原文，避免边输入边被重排；载入或撤销后跟着外面的值走 */
export function ListInput({ value, onChange, parse = listOf, ...p }: Omit<React.ComponentProps<typeof TextInput>, 'value' | 'onChange'> & { value: readonly (string | number)[]; onChange: (v: string[]) => void; parse?: (s: string) => string[] }) {
  const [text, setText] = useInputDraft<readonly (string | number)[]>(value, v => onChange(v.map(String)), parse, v => v.join(', '));
  return <TextInput {...p} value={text} onChange={e => setText(e.target.value)} />;
}

// ---------- 上游偏好 ----------

export type ProviderPrefs = {
  order?: string[]; only?: string[]; ignore?: string[]; allow_fallbacks?: boolean; require_parameters?: boolean;
  data_collection?: 'allow' | 'deny'; zdr?: boolean; quantizations?: string[]; sort?: 'price' | 'throughput' | 'latency';
  max_price?: { prompt?: number; completion?: number };
};
export const QUANTS = ['int4', 'int8', 'fp4', 'mxfp4', 'nvfp4', 'fp6', 'fp8', 'mxfp8', 'fp16', 'bf16', 'fp32', 'unknown'];
// 按精度从低到高排序，用于“最低量化精度”
const QUANT_ORDER = ['int4', 'fp4', 'mxfp4', 'nvfp4', 'fp6', 'int8', 'fp8', 'mxfp8', 'fp16', 'bf16', 'fp32'];

/** 去掉空字段，空对象返回 null（= 不设置） */
export function cleanPrefs(p: ProviderPrefs | null | undefined): ProviderPrefs | null {
  if (!p) return null;
  const o: ProviderPrefs = {};
  if (p.order?.length) o.order = p.order;
  if (p.only?.length) o.only = p.only;
  if (p.ignore?.length) o.ignore = p.ignore;
  if (p.allow_fallbacks != null) o.allow_fallbacks = p.allow_fallbacks;
  if (p.require_parameters != null) o.require_parameters = p.require_parameters;
  if (p.data_collection) o.data_collection = p.data_collection;
  if (p.zdr != null) o.zdr = p.zdr;
  if (p.quantizations?.length) o.quantizations = p.quantizations;
  if (p.sort) o.sort = p.sort;
  if (p.max_price && (p.max_price.prompt != null || p.max_price.completion != null)) o.max_price = p.max_price;
  return Object.keys(o).length ? o : null;
}

const SORT = { price: tr('价格最低'), throughput: tr('输出最快'), latency: tr('响应最快') };
export const prefsSummary = (p?: ProviderPrefs | null) => {
  const c = cleanPrefs(p);
  if (!c) return '';
  return [
    c.sort && SORT[c.sort], c.only && tr('只用 {0}', c.only.join('/')), c.ignore && tr('不用 {0}', c.ignore.join('/')), c.quantizations && tr('量化 {0}', c.quantizations.join('/')),
    c.allow_fallbacks === false && tr('不换上游'), c.data_collection === 'deny' && tr('不留存数据'), c.zdr && 'ZDR', c.require_parameters && tr('须支持全部参数'),
  ].filter(Boolean).join(tr('，'));
};

const tri = (v: boolean | undefined) => (v == null ? '' : v ? 'yes' : 'no');
const untri = (v: string) => (v === '' ? undefined : v === 'yes');

/** 上游偏好表单：所有项可留空（= 不限制，沿用渠道级或 OpenRouter 默认） */
export function ProviderPrefsForm({ value, onChange, inherit }: { value: ProviderPrefs; onChange: (v: ProviderPrefs) => void; inherit?: string }) {
  const set = (patch: Partial<ProviderPrefs>) => onChange({ ...value, ...patch });
  return (
    <div className="flex flex-col gap-4">
      {inherit && <p className="text-xs text-[var(--lx-text-2)]">{tr('没填的项沿用{0}。', inherit)}</p>}
      <FieldGrid>
        <Field label={tr('优先选择')}><Select value={value.sort ?? ''} onChange={e => set({ sort: (e.target.value || undefined) as ProviderPrefs['sort'] })} options={[['', tr('默认')], ['price', SORT.price], ['throughput', SORT.throughput], ['latency', SORT.latency]]} /></Field>
        <Field label={tr('首选上游不可用时')}><Select value={tri(value.allow_fallbacks)} onChange={e => set({ allow_fallbacks: untri(e.target.value) })} options={[['', tr('默认（换其它上游）')], ['yes', tr('换其它上游')], ['no', tr('直接失败')]]} /></Field>
        <Field label={tr('只用这些上游')} optional help={tr('用逗号分隔，例如 Anthropic, Google。')}><ListInput value={value.only ?? []} onChange={only => set({ only })} /></Field>
        <Field label={tr('不用这些上游')} optional><ListInput value={value.ignore ?? []} onChange={ignore => set({ ignore })} /></Field>
        <Field label={tr('数据留存')}><Select value={value.data_collection ?? ''} onChange={e => set({ data_collection: (e.target.value || undefined) as ProviderPrefs['data_collection'] })} options={[['', tr('默认（允许）')], ['allow', tr('允许上游留存')], ['deny', tr('只用不留存数据的上游')]]} /></Field>
        <Field label={tr('参数支持')}><Select value={tri(value.require_parameters)} onChange={e => set({ require_parameters: untri(e.target.value) })} options={[['', tr('默认')], ['yes', tr('必须支持请求里的全部参数')], ['no', tr('不要求')]]} /></Field>
      </FieldGrid>
      <div>
        <div className="text-[13px] font-medium mb-1.5">{tr('允许的量化精度')}</div>
        <PickChips mono label={tr('允许的量化精度')} options={QUANTS.map(k => [k, k] as const)} value={value.quantizations ?? []} onChange={quantizations => set({ quantizations })} />
        <p className="text-xs text-[var(--lx-text-2)] mt-1.5">{tr('都不选就是不限。')}</p>
      </div>
      <CheckRow label={tr('只用零数据保留（ZDR）的上游')} checked={!!value.zdr} onChange={v => set({ zdr: v || undefined })} />
    </div>
  );
}

// ---------- 浏览 OpenRouter 模型 ----------

type OrPrice = { inputPerM: number | null; outputPerM: number | null; cacheReadPerM: number | null; cacheWritePerM: number | null; variable?: boolean };
type OrItem = {
  id: string; vendor: string; baseName: string; variant: string; variants: string[]; name: string; suggestedSlug: string;
  contextLength: number; maxOutput: number; inputModalities: string[]; pricing: OrPrice; params: Record<string, boolean>; reasoning: boolean; imported: boolean; importedAs?: string;
};
type OrList = { data: OrItem[]; total: number; page: number; pageSize: number; vendors: { name: string; count: number }[]; variants: { name: string; count: number }[]; cached: boolean };
type OrEndpoint = { provider: string; tag: string; quantization: string; contextLength: number | null; maxOutput: number | null; pricing: OrPrice; uptime30m: number | null; params: Record<string, boolean> };
type OrEndpoints = { id: string; name: string; endpoints: OrEndpoint[]; quantizations: string[]; providers: string[] };

const VARIANT_TEXT: Record<string, string> = { free: tr('免费'), thinking: tr('思考（已弃用）'), nitro: tr('吞吐优先'), floor: tr('价格优先'), online: tr('联网（已弃用）'), extended: tr('长上下文（已弃用）'), exacto: tr('质量优先'), batch: tr('批处理') };
const ctxText = (n: number) => (n ? (n >= 1_000_000 ? `${(n / 1_000_000).toFixed(n % 1_000_000 ? 1 : 0)}M` : `${Math.round(n / 1000)}K`) : '—');
const priceLine = (p: OrPrice) => (p.variable ? tr('价格不固定') : p.inputPerM == null ? tr('没有价格') : tr('输入 {0}，输出 {1}', price(p.inputPerM), price(p.outputPerM)));

function EndpointsPanel({ channelId, item, prefs, onPrefs }: { channelId: string; item: OrItem; prefs: ProviderPrefs; onPrefs: (p: ProviderPrefs) => void }) {
  const [d, setD] = useState<OrEndpoints | null>(null);
  const [err, setErr] = useState('');
  const [minQ, setMinQ] = useState('');
  useEffect(() => {
    setD(null); setErr('');
    const [vendor, ...rest] = item.id.split('/');
    api<OrEndpoints>(`/platform/channels/${channelId}/openrouter/models/${encodeURIComponent(vendor)}/${encodeURIComponent(rest.join('/'))}/endpoints`).then(setD).catch(e => setErr(errText(e)));
  }, [channelId, item.id]);
  const only = prefs.only ?? [], ignore = prefs.ignore ?? [];
  const mark = (p: string, kind: string) => onPrefs({ ...prefs, only: kind === 'only' ? [...only.filter(x => x !== p), p] : only.filter(x => x !== p), ignore: kind === 'ignore' ? [...ignore.filter(x => x !== p), p] : ignore.filter(x => x !== p) });
  const applyMinQ = (v: string) => { setMinQ(v); onPrefs({ ...prefs, quantizations: v ? QUANT_ORDER.slice(QUANT_ORDER.indexOf(v)) : undefined }); };
  return (
    <div className="mt-3 pl-7 max-sm:pl-0">
      {err && <Banner tone="danger">{err}</Banner>}
      {!d && !err && <Skeleton className="h-16 w-full" />}
      {d && <>
        <MiniTable label={tr('上游')} head={[tr('上游'), tr('量化'), tr('价格（每百万 token）'), { text: tr('上下文'), right: true }, { text: tr('近 30 分钟可用率'), right: true }, tr('使用')]} rows={d.endpoints.map(ep => [
          ep.provider, <span key="q" className="font-mono text-xs">{ep.quantization}</span>, priceLine(ep.pricing), ctxText(ep.contextLength ?? 0), ep.uptime30m == null ? '—' : `${ep.uptime30m}%`,
          <Select key="s" className="!h-8 !w-28" aria-label={tr('{0} 的用法', ep.provider)} value={only.includes(ep.provider) ? 'only' : ignore.includes(ep.provider) ? 'ignore' : ''} onChange={e => mark(ep.provider, e.target.value)} options={[['', tr('不限制')], ['only', tr('只用')], ['ignore', tr('不用')]]} />,
        ])} />
        <div className="mt-3"><FilterSelect label={tr('最低量化精度')} value={minQ} onChange={applyMinQ} options={[['', tr('不限制')], ...QUANT_ORDER.map(q => [q, tr('{0} 及以上', q)] as const)]} /></div>
      </>}
    </div>
  );
}

export function OpenRouterBrowser({ channel, onClose, onDone }: { channel: { id: string; name: string }; onClose: () => void; onDone: () => void }) {
  const [q, setQ] = useState('');
  const [vendor, setVendor] = useState('');
  const [variant, setVariant] = useState('');
  const [page, setPage] = useState(0);
  const query = useDebounced(q.trim());
  const pageSize = 40;
  const qs = new URLSearchParams({ page: String(page + 1), pageSize: String(pageSize), ...(query ? { q: query } : {}), ...(vendor ? { vendor } : {}), ...(variant ? { variant } : {}) });
  const path = `/platform/channels/${channel.id}/openrouter/models?${qs}`;
  const state = useData<OrList>(path);
  const data = state.data;
  const [sel, setSel] = useState<Map<string, OrItem>>(new Map());
  const [open, setOpen] = useState<string | null>(null);
  const [routePrefs, setRoutePrefs] = useState<Record<string, ProviderPrefs>>({});
  const [purposes, setPurposes] = useState<string[]>([]);
  const [busy, setBusy] = useState(false);
  const [skipped, setSkipped] = useState<{ upstreamName: string; reason: string }[]>([]);
  const toggle = (it: OrItem) => setSel(s => { const x = new Map(s); if (x.has(it.id)) x.delete(it.id); else x.set(it.id, it); return x; });
  const filter = (fn: () => void) => { fn(); setPage(0); };

  async function add() {
    setBusy(true); setSkipped([]);
    try {
      const models = [...sel.values()].map(it => ({ upstreamName: it.id, ...(purposes.length ? { purposes } : {}), ...(cleanPrefs(routePrefs[it.id]) ? { provider: cleanPrefs(routePrefs[it.id]) } : {}) }));
      const r = await api<{ created: { slug: string }[]; skipped: { upstreamName: string; reason: string }[] }>(`/platform/channels/${channel.id}/import-models`, 'POST', { models });
      showToast(tr('已添加 {0} 个模型', r.created.length), 'ok'); setSkipped(r.skipped); setSel(new Map()); onDone(); state.reload();
    } catch (e) { showToast(errText(e), 'err'); } finally { setBusy(false); }
  }
  async function refresh() { try { await api(`${path}&refresh=1`); state.reload(); } catch (e) { showToast(errText(e), 'err'); } }

  return (
    <Sheet title={tr('添加 OpenRouter 模型')} subtitle={channel.name} size="xl" onClose={onClose} dirty={sel.size > 0}
      footer={<><span className="mr-auto flex flex-wrap items-center gap-2 text-[13px]">{tr('用于')}<PurposeChips value={purposes} onChange={setPurposes} />{!purposes.length && <span className="text-[var(--lx-text-2)]">{tr('全部用途')}</span>}</span>
        <Button size="sm" variant="primary" disabled={!sel.size || busy} onClick={add}>{busy ? tr('正在添加…') : tr('添加 {0} 个模型', sel.size)}</Button></>}>
      <Toolbar search={{ value: q, onChange: v => filter(() => setQ(v)), placeholder: tr('搜索模型') }} actions={<Button size="sm" onClick={refresh}>{tr('更新列表')}</Button>}>
        <FilterSelect label={tr('厂商')} value={vendor} onChange={v => filter(() => setVendor(v))} options={[['', tr('全部')], ...(data?.vendors ?? []).map(v => [v.name, `${v.name} (${v.count})`] as const)]} />
        <FilterSelect label={tr('变体')} value={variant} onChange={v => filter(() => setVariant(v))} options={[['', tr('全部')], ['none', tr('不带变体')], ...(data?.variants ?? []).map(v => [v.name, VARIANT_TEXT[v.name] ?? v.name] as const)]} />
      </Toolbar>
      {skipped.length > 0 && <Banner tone="warning" title={tr('跳过了 {0} 个：', skipped.length)} onClose={() => setSkipped([])}>{skipped.slice(0, 5).map(s => tr('{0}（{1}）', s.upstreamName, s.reason)).join(tr('、'))}</Banner>}
      <Loaded state={state} lines={8}>{d => d.data.length === 0 ? <p className="text-sm text-[var(--lx-text-2)] py-6 text-center">{tr('没有匹配的模型')}</p> : (
        <ul className="border border-[var(--lx-border)] rounded-xl divide-y divide-[var(--lx-border)]">{d.data.map(it => (
          <li key={it.id} className="px-3 py-2.5 text-sm">
            <div className="flex items-start gap-3">
              <input type="checkbox" className="mt-1 accent-[var(--lx-accent)]" disabled={it.imported} checked={sel.has(it.id) || it.imported} onChange={() => toggle(it)} aria-label={tr('选择 {0}', it.id)} />
              <button type="button" className="flex-1 min-w-0 text-left" onClick={() => setOpen(open === it.id ? null : it.id)} aria-expanded={open === it.id}>
                <span className="flex flex-wrap items-center gap-2"><span className="font-medium">{it.name}</span>{it.variant && <Tag>{VARIANT_TEXT[it.variant] ?? it.variant}</Tag>}{it.reasoning && <Tag>{tr('推理')}</Tag>}{it.imported && <Tag>{tr('已添加')}</Tag>}</span>
                <span className="block text-xs text-[var(--lx-text-2)]"><span className="font-mono">{it.id}</span>{tr('，上下文 {0}', ctxText(it.contextLength))}</span>
                <span className="block text-xs text-[var(--lx-text-2)] lx-num">{priceLine(it.pricing)}{it.pricing.inputPerM != null && tr('（每百万 token）')}</span>
                {cleanPrefs(routePrefs[it.id]) && <span className="block text-xs">{prefsSummary(routePrefs[it.id])}</span>}
              </button>
              <ChevronDown aria-hidden size={16} className={cx('mt-1 shrink-0 text-[var(--lx-text-2)] transition-transform', open === it.id && 'rotate-180')} />
            </div>
            {open === it.id && <EndpointsPanel channelId={channel.id} item={it} prefs={routePrefs[it.id] ?? {}} onPrefs={p => { setRoutePrefs(r => ({ ...r, [it.id]: p })); if (!it.imported && !sel.has(it.id)) toggle(it); }} />}
          </li>
        ))}</ul>
      )}</Loaded>
      {data && <Pagination page={page} pageSize={pageSize} total={data.total} onPage={setPage} />}
      <p className="text-xs text-[var(--lx-text-2)] leading-relaxed">{tr('用户看到的名称会去掉厂商前缀，重名时加序号。已有同名模型想再加一条 OpenRouter 路由时，请到“路由 → 按用途分流”设置，不要重复添加。')}</p>
    </Sheet>
  );
}

// ---------- 两个渠道分工 ----------

type SplitSide = { action: 'create' | 'update' | 'unchanged' | 'kept_manual' | 'missing'; upstreamName?: string; reason?: string; purposes: string[] };
type SplitResp = {
  dryRun: boolean; items: { modelId: string; slug: string; chat: SplitSide; code: SplitSide }[]; summary: Record<string, number>;
  missing: { slug: string; side: string; channelName: string }[]; notFound: string[];
  chatChannel: { name: string; upstreamModels: number; warning?: string }; codeChannel: { name: string; upstreamModels: number; warning?: string };
  lines?: { id: string; name: string; label: string; action: string; role: string }[];
};
const ACTION_TEXT: Record<string, string> = { create: tr('新建'), update: tr('更新'), unchanged: tr('不变'), kept_manual: tr('保留手动路由'), missing: tr('渠道里没有') };
const LINE_ACTION: Record<string, string> = { created: tr('已新建'), reused: tr('已复用'), would_create: tr('会新建'), would_reuse: tr('会复用') };
const splitText = (s: Record<string, number>) => Object.keys(ACTION_TEXT).filter(k => s[k]).map(k => `${ACTION_TEXT[k]} ${s[k]}`).join(tr('，')) || tr('没有变化');
const SplitCell = ({ s }: { s: SplitSide }) => <span title={s.reason}>{s.upstreamName ?? '—'}<span className={cx('block text-xs', s.action === 'missing' ? 'text-[var(--lx-danger-text)]' : 'text-[var(--lx-text-2)]')}>{ACTION_TEXT[s.action]}</span></span>;

export function AutoSplitDialog({ channels, models, onClose, onDone }: { channels: { id: string; name: string; upstreamType?: string }[]; models: { id: string; slug: string; displayName: string; capabilities: string[] }[]; onClose: () => void; onDone: () => void }) {
  const chatModels = useMemo(() => models.filter(m => !['transcription', 'tts', 'image_gen', 'video_gen', 'embedding', 'rerank'].some(c => m.capabilities.includes(c))), [models]);
  const [chat, setChat] = useState(channels.find(c => c.upstreamType === 'openrouter')?.id ?? '');
  const [code, setCode] = useState(channels.find(c => c.upstreamType !== 'openrouter')?.id ?? '');
  const [sel, setSel] = useState<Set<string>>(new Set(chatModels.map(m => m.slug)));
  const [q, setQ] = useState('');
  const [res, setRes] = useState<SplitResp | null>(null);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState('');
  const [createLines, setCreateLines] = useState(false);
  const change = (fn: () => void) => { fn(); setRes(null); };
  async function run(dryRun: boolean) {
    if (!dryRun && !(await confirmAction({ action: tr('应用分工'), target: tr('{0} 个模型', sel.size), danger: false, effects: [splitText(res?.summary ?? {}), tr('立即影响之后的请求。手动添加的路由不变。')] }))) return;
    setBusy(true); setErr('');
    try {
      const r = await api<SplitResp>('/platform/routing/auto-split', 'POST', { chatChannelId: chat, codeChannelId: code, models: [...sel], dryRun, createLines });
      setRes(r);
      if (!dryRun) { showToast(tr('已应用：{0}', splitText(r.summary)), 'ok'); onDone(); }
    } catch (e) { setErr(errText(e)); } finally { setBusy(false); }
  }
  const shown = chatModels.filter(m => !q || (m.slug + m.displayName).toLowerCase().includes(q.toLowerCase()));
  const ready = !!chat && !!code && chat !== code && sel.size > 0 && !busy;
  const chanOpts = [['', tr('选择渠道')] as const, ...channels.map(c => [c.id, c.name] as const)];
  return (
    <Sheet title={tr('两个渠道分工')} subtitle={tr('按模型名在两个渠道里各找对应的模型，自动建立路由。可以重复执行。')} size="xl" onClose={onClose}
      footer={<><Button size="sm" variant="ghost" className="mr-auto" onClick={onClose}>{tr('关闭')}</Button><Button size="sm" onClick={() => run(true)} disabled={!ready}>{tr('预览')}</Button><Button size="sm" variant="primary" onClick={() => run(false)} disabled={!ready || !res?.dryRun} title={res ? undefined : tr('先预览，再应用')}>{tr('应用')}</Button></>}>
      {err && <Banner tone="danger">{err}</Banner>}
      <FormSection title={tr('渠道')}>
        <FieldGrid>
          <Field label={tr('日常渠道')} required help={tr('用于日常对话和辅助调用，选响应快的。')} error={chat && chat === code ? tr('两个渠道不能相同') : undefined}><Select value={chat} onChange={e => change(() => setChat(e.target.value))} options={chanOpts} /></Field>
          <Field label={tr('长任务渠道')} required help={tr('用于 Code 与长任务，选便宜的。')}><Select value={code} onChange={e => change(() => setCode(e.target.value))} options={chanOpts} /></Field>
        </FieldGrid>
        <CheckRow label={tr('同时建两条线路：“快速”和“经济”')} help={tr('用户之后可以自己选走哪个渠道。新线路默认只有管理员能选，要到“线路与分组”里打开。')} checked={createLines} onChange={v => change(() => setCreateLines(v))} />
      </FormSection>
      <FormSection title={tr('模型')} description={tr('已选 {0} / {1}', sel.size, chatModels.length)}>
        <div className="flex items-center gap-3"><TextInput placeholder={tr('搜索模型')} aria-label={tr('搜索模型')} value={q} onChange={e => setQ(e.target.value)} />
          <TextLink className="whitespace-nowrap" onClick={() => change(() => setSel(new Set(chatModels.map(m => m.slug))))}>{tr('全选')}</TextLink><TextLink className="whitespace-nowrap" onClick={() => change(() => setSel(new Set()))}>{tr('清空')}</TextLink></div>
        <div className="max-h-56 overflow-y-auto border border-[var(--lx-border)] rounded-lg divide-y divide-[var(--lx-border)]">{shown.map(m => (
          <label key={m.id} className="flex items-center gap-3 px-3 min-h-9 text-sm cursor-pointer hover:bg-[var(--lx-hover)]"><input type="checkbox" className="accent-[var(--lx-accent)]" checked={sel.has(m.slug)} onChange={() => change(() => setSel(s => { const x = new Set(s); if (x.has(m.slug)) x.delete(m.slug); else x.add(m.slug); return x; }))} />
            <span className="flex-1 truncate">{m.displayName}</span><span className="text-xs text-[var(--lx-text-2)] font-mono truncate">{m.slug}</span></label>
        ))}</div>
      </FormSection>
      {res && <FormSection title={res.dryRun ? tr('预览') : tr('应用结果')} description={splitText(res.summary)}>
        {[res.chatChannel, res.codeChannel].map(c => c.warning && <Banner key={c.name} tone="warning" title={c.name}>{c.warning}</Banner>)}
        {res.notFound.length > 0 && <Banner tone="warning" title={tr('不存在的模型：')}>{res.notFound.join(tr('、'))}</Banner>}
        {(res.lines ?? []).map(l => <p key={l.role} className="text-sm">{tr('线路“{0}”：{1}', l.label, LINE_ACTION[l.action] ?? l.action)}</p>)}
        <MiniTable label={tr('预览')} head={[tr('模型'), tr('日常：{0}', res.chatChannel.name), tr('长任务：{0}', res.codeChannel.name)]} rows={res.items.map(it => [it.slug, <SplitCell key="a" s={it.chat} />, <SplitCell key="b" s={it.code} />])} />
      </FormSection>}
    </Sheet>
  );
}

// ---------- 路由用途设置 ----------

type RPCfg = { enabled?: boolean; codeTokenThreshold?: number; codeToolRounds?: number; crossPurposeFallback?: boolean };

export function RoutingPurposeCard() {
  const state = useData<{ routing_purpose?: RPCfg }>('/platform/settings');
  const c = state.data?.routing_purpose;
  const d = useDraft(state.data ? { enabled: c?.enabled !== false, threshold: String(c?.codeTokenThreshold ?? 30000), rounds: String(c?.codeToolRounds ?? 3), cross: c?.crossPurposeFallback !== false } : null);
  const [saving, setSaving] = useState(false);
  const t = Number(d.v?.threshold), r = Number(d.v?.rounds);
  const tErr = t >= 1000 && t <= 2000000 ? undefined : tr('需在 1000 到 2000000 之间'), rErr = r >= 1 && r <= 50 ? undefined : tr('需在 1 到 50 之间');
  async function save() {
    if (tErr || rErr) return;
    setSaving(true);
    try { await api('/platform/settings/routing_purpose', 'PUT', { enabled: d.v!.enabled, codeTokenThreshold: Math.round(t), codeToolRounds: Math.round(r), crossPurposeFallback: d.v!.cross }); showToast(tr('已保存'), 'ok'); d.commit(); }
    catch (e) { showToast(errText(e), 'err'); } finally { setSaving(false); }
  }
  return (
    <Loaded state={state}>{() => d.v && (
      <form className="flex flex-col gap-4 max-w-2xl" onSubmit={e => { e.preventDefault(); void save(); }}>
        <CheckRow label={tr('按用途选路由')} help={tr('关闭后，所有请求都忽略路由上标的用途。')} checked={d.v.enabled} onChange={enabled => d.set({ enabled })} />
        {d.v.enabled && <>
          <FieldGrid>
            <Field label={tr('输入达到多少算长任务')} error={tErr}><NumberInput unit="token" min={1000} max={2000000} value={d.v.threshold} onChange={e => d.set({ threshold: e.target.value })} /></Field>
            <Field label={tr('连续用几轮工具算长任务')} error={rErr}><NumberInput unit={tr('轮')} min={1} max={50} value={d.v.rounds} onChange={e => d.set({ rounds: e.target.value })} /></Field>
          </FieldGrid>
          <CheckRow label={tr('对应用途的路由都失败时，再试其它路由')} checked={d.v.cross} onChange={cross => d.set({ cross })} />
        </>}
        <SaveRow dirty={d.dirty} saving={saving} onReset={d.reset} />
      </form>
    )}</Loaded>
  );
}
