// 管理后台 → 渠道编辑与“同步上游价格”（预览差异 → 勾选 → 应用）。渠道列表见 AdminChannelList。
import { tr } from '../i18n';
import { useEffect, useState } from 'react';
import { api } from '../lib/api';
import { showToast } from '../lib/copy';
import { money, price } from '../lib/money';
import { Banner, CheckRow, confirmAction, count, errText, Field, FieldGrid, FormSection, KeyValue, MiniTable, NumberInput, Select, Sheet, Skeleton, TextInput, When } from './AdminUi';
import { Button } from './Button';
import { cx } from './ui';
import { ApiSelect, ProviderFields, areaCls, cleanCfg, isNative, providerInfo, type CapRule, type ProviderCfg } from './ProviderFields';
import { ProviderPrefsForm, cleanPrefs, type ProviderPrefs } from './AdminOpenRouter';

export type UpstreamBalance = { balanceUSD?: number; usedUSD?: number; totalUSD?: number; balance?: number; used?: number; currency?: string; fetchedAt?: string; source?: string; note?: string };
export type ChannelExtra = { httpReferer?: string; xTitle?: string; provider?: ProviderPrefs | null; cfg?: (ProviderCfg & { caps?: CapRule[] }) | null };
export type SyncResult = { at?: string; ok?: boolean; mode?: string; updated?: number; skipped?: number; costSaved?: number; applyToSellPrice?: boolean; balanceOk?: boolean; pricingError?: string; balanceError?: string };
export type CostSyncResult = { at?: string; source?: string; pending?: number; matched?: number; exact?: number; approx?: number; unmatched?: number; logs?: number; trueUps?: number; costBasis?: string; upstreamAmount?: number; listAmount?: number; trueUpAmount?: number; error?: string };
export type SyncSettings = { autoHours?: number; mode?: 'fill' | 'overwrite'; group?: string; markup?: number; applyToSellPrice?: boolean; lastResult?: SyncResult | null; lastCostResult?: CostSyncResult | null };
export type ChannelModel = { id: string; slug: string; upstreamName: string; enabled: boolean; unpriced?: boolean; capabilities?: string[] };
export type ChannelRow = {
  id: string; name: string; baseUrl: string; keyCount: number; priority: number; weight: number; status: string;
  upstreamType?: 'openai' | 'newapi' | 'oneapi' | 'openrouter'; provider?: string; hasUpstreamToken?: boolean; upstreamUserId?: string; syncSettings?: SyncSettings | null;
  upstreamBalance?: UpstreamBalance | null; lastSyncAt?: string | null; models: ChannelModel[]; extra?: ChannelExtra | null;
};

export const UPSTREAM_TYPES: [string, string][] = [['openai', tr('OpenAI 兼容')], ['newapi', 'New API'], ['oneapi', 'One API'], ['openrouter', 'OpenRouter']];
export const upstreamTypeText = (t?: string) => ({ newapi: 'New API', oneapi: 'One API', openrouter: 'OpenRouter' } as Record<string, string>)[t ?? ''] ?? '';

// ---------- 渠道编辑 ----------

export function ChannelEditor({ channel, onClose, onSaved }: { channel: ChannelRow; onClose: () => void; onSaved: () => void }) {
  const ss = channel.syncSettings ?? {};
  const [f, setF] = useState({
    name: channel.name, baseUrl: channel.baseUrl, priority: String(channel.priority ?? 0), weight: String(channel.weight ?? 1),
    type: channel.upstreamType ?? 'openai', userId: channel.upstreamUserId ?? '', group: ss.group ?? '', markup: String(ss.markup ?? 1), mode: ss.mode ?? 'fill',
    auto: (ss.autoHours ?? 0) > 0, hours: String(ss.autoHours && ss.autoHours > 0 ? ss.autoHours : 24), sell: !!ss.applyToSellPrice,
  });
  const set = (p: Partial<typeof f>) => setF(x => ({ ...x, ...p }));
  const [key, setKey] = useState('');
  const [token, setToken] = useState('');
  const [clearToken, setClearToken] = useState(false);
  const [err, setErr] = useState('');
  const [busy, setBusy] = useState(false);
  const nativeProv = isNative(channel.provider) ? channel.provider : null; // 原生协议渠道：协议不可改（要换协议请新建渠道）
  const [cfg, setCfg] = useState<ProviderCfg>(channel.extra?.cfg ?? {});
  const [caps, setCaps] = useState<CapRule[] | null>(channel.extra?.cfg?.caps ?? []);
  const managed = !nativeProv && f.type !== 'openai';
  const isOR = f.type === 'openrouter';
  const [orx, setOrx] = useState({ referer: channel.extra?.httpReferer ?? '', title: channel.extra?.xTitle ?? '' });
  const [prefs, setPrefs] = useState<ProviderPrefs>(channel.extra?.provider ?? {});
  const snap = JSON.stringify([f, key, token, clearToken, cfg, caps, orx, prefs]);
  const [initial] = useState(snap);
  const markup = Number(f.markup) || 1;
  const markupErr = markup < 0.01 || markup > 100 ? tr('需在 0.01 到 100 之间') : undefined;

  async function save() {
    if (markupErr) { setErr(tr('加价倍率需在 0.01 到 100 之间')); return; }
    if (!caps) { setErr(tr('模型能力覆盖不是有效的 JSON 数组')); return; }
    const hours = f.auto ? Math.min(720, Math.max(1, Math.floor(Number(f.hours) || 24))) : 0;
    setErr(''); setBusy(true);
    try {
      await api(`/platform/channels/${channel.id}`, 'PATCH', {
        name: f.name, baseUrl: f.baseUrl, priority: Number(f.priority) || 0, weight: Math.max(1, Number(f.weight) || 1),
        upstreamType: f.type, upstreamUserId: f.userId.trim(),
        ...(key.trim() ? { keys: [key.trim()] } : {}),
        ...(token.trim() ? { upstreamToken: token.trim() } : clearToken ? { upstreamToken: '' } : {}),
        syncSettings: { autoHours: hours, mode: f.mode, group: isOR ? '' : f.group.trim(), markup, applyToSellPrice: f.sell },
        ...(nativeProv ? { extra: { cfg: cleanCfg(nativeProv, cfg, caps) } } : {}),
        ...(!nativeProv && f.type === 'openai' ? { extra: { cfg: { ...(cfg.api ? { api: cfg.api } : {}), ...(caps.length ? { caps } : {}) } } } : {}),
        ...(isOR ? { extra: { httpReferer: orx.referer.trim(), xTitle: orx.title.trim(), ...(cleanPrefs(prefs) ? { provider: cleanPrefs(prefs) } : {}) } } : {}),
      });
      showToast(tr('渠道已保存'), 'ok'); onSaved(); onClose();
    } catch (x) { setErr(errText(x)); setBusy(false); }
  }
  const keyHelp = tr('保存后不再显示。填写后会替换现有的 {0} 个密钥。', channel.keyCount);
  return (
    <Sheet title={channel.name} subtitle={tr('编辑渠道')} size="xl" onClose={onClose} onSubmit={save} dirty={!busy && snap !== initial}
      footer={<><Button size="sm" variant="ghost" onClick={onClose}>{tr('取消')}</Button><Button size="sm" type="submit" variant="primary" disabled={busy}>{busy ? tr('正在保存…') : tr('保存')}</Button></>}>
      {err && <Banner tone="danger">{err}</Banner>}
      <FormSection title={tr('连接')}>
        <FieldGrid>
          <Field label={tr('名称')} required><TextInput value={f.name} onChange={e => set({ name: e.target.value })} required /></Field>
          <Field label={tr('接口地址')} required={!nativeProv}><TextInput type="url" value={f.baseUrl} onChange={e => set({ baseUrl: e.target.value })} required={!nativeProv} spellCheck={false} /></Field>
        </FieldGrid>
        <Field label={nativeProv ? providerInfo[nativeProv].keyLabel : tr('API 密钥')} help={keyHelp}>
          {nativeProv && providerInfo[nativeProv].multiline
            ? <textarea className={areaCls} rows={3} autoComplete="off" spellCheck={false} value={key} onChange={e => setKey(e.target.value)} placeholder={tr('留空就保持不变')} />
            : <TextInput type="password" autoComplete="new-password" value={key} onChange={e => setKey(e.target.value)} placeholder={tr('留空就保持不变')} />}
        </Field>
        {nativeProv && <ProviderFields provider={nativeProv} cfg={cfg} onChange={setCfg} caps={caps} onCaps={setCaps} />}
        {!nativeProv && f.type === 'openai' && <ApiSelect value={cfg.api} onChange={v => setCfg({ ...cfg, api: v })} />}
      </FormSection>
      <FormSection title={tr('分配')} description={tr('一个模型有多个渠道时，先用优先级大的，同级按权重分配。')}>
        <FieldGrid>
          <Field label={tr('优先级')}><NumberInput value={f.priority} onChange={e => set({ priority: e.target.value })} /></Field>
          <Field label={tr('权重')}><NumberInput min={1} value={f.weight} onChange={e => set({ weight: e.target.value })} /></Field>
        </FieldGrid>
      </FormSection>
      {!nativeProv && <FormSection title={tr('上游服务')} description={tr('选对类型后，可以读取上游的余额、价格和实际花费。')}>
        <FieldGrid>
          <Field label={tr('类型')}><Select value={f.type} onChange={e => set({ type: e.target.value as typeof f.type })} options={UPSTREAM_TYPES} /></Field>
          {managed && !isOR && <Field label={tr('上游用户 ID')} optional help={tr('部分 New API 站点需要。')}><TextInput value={f.userId} onChange={e => set({ userId: e.target.value })} /></Field>}
        </FieldGrid>
        {managed && <Field label={isOR ? tr('OpenRouter 管理密钥') : tr('上游管理令牌')} optional help={isOR ? tr('用来读取账户余额。不填时只能读到这个密钥自己的额度。') : tr('在上游的个人设置里生成，用来读取余额和实际花费。')}>
          <TextInput type="password" autoComplete="new-password" value={token} onChange={e => { setToken(e.target.value); setClearToken(false); }} placeholder={channel.hasUpstreamToken && !clearToken ? tr('已配置，留空就保持不变') : tr('未配置')} />
        </Field>}
        {managed && channel.hasUpstreamToken && <CheckRow label={tr('清除已保存的令牌')} checked={clearToken} onChange={v => { setClearToken(v); if (v) setToken(''); }} />}
        {isOR && <FieldGrid>
          <Field label={tr('应用名称')} optional help={tr('显示在 OpenRouter 的统计里，留空用品牌名称。')}><TextInput value={orx.title} onChange={e => setOrx({ ...orx, title: e.target.value })} /></Field>
          <Field label={tr('站点地址')} optional help={tr('留空用品牌设置里的地址。')}><TextInput type="url" value={orx.referer} onChange={e => setOrx({ ...orx, referer: e.target.value })} placeholder="https://" /></Field>
        </FieldGrid>}
      </FormSection>}
      {isOR && <FormSection title={tr('OpenRouter 上游偏好')} description={tr('模型的路由可以单独覆盖。')}><ProviderPrefsForm value={prefs} onChange={setPrefs} /></FormSection>}
      {managed && <FormSection title={tr('价格同步')} description={tr('上游价格默认只存为参考成本，用来估算利润，不改用户看到的价格。')}>
        <CheckRow label={tr('自动同步价格和余额')} checked={f.auto} onChange={auto => set({ auto })} />
        <FieldGrid>
          {f.auto && <Field label={tr('同步间隔')}><NumberInput unit={tr('小时')} min={1} max={720} value={f.hours} onChange={e => set({ hours: e.target.value })} /></Field>}
          <Field label={tr('加价倍率')} error={markupErr} help={tr('1 就是原价。')}><NumberInput prefix="×" min={0.01} max={100} step="any" value={f.markup} onChange={e => set({ markup: e.target.value })} /></Field>
          {!isOR && <Field label={tr('上游分组')} optional help={tr('按这个分组的倍率换算，留空按 1 倍。')}><TextInput value={f.group} onChange={e => set({ group: e.target.value })} /></Field>}
        </FieldGrid>
        <CheckRow label={tr('同时修改用户的扣费价格')} checked={f.sell} onChange={sell => set({ sell })} help={f.sell ? <span className="text-[var(--lx-warning)]">{tr('用户会按上游价格扣费，不再是官方标价，利润可能明显变少。')}</span> : tr('关闭时用户按模型标价扣费。')} />
        {f.sell && <Field label={tr('修改范围')}><Select value={f.mode} onChange={e => set({ mode: e.target.value as 'fill' | 'overwrite' })} options={[['fill', tr('只填还没定价的模型')], ['overwrite', tr('覆盖所有模型的现价')]]} /></Field>}
      </FormSection>}
    </Sheet>
  );
}

// ---------- 同步上游价格 ----------

type SyncPrice = { inputPerM?: number; outputPerM?: number; cacheReadPerM?: number | null; cacheWritePerM?: number | null; unitPrice?: number } | null;
type ActualPrice = {
  samples: number; days: number; tokens: number; basis: 'ratio' | 'blended'; effectiveRatio?: number | null;
  inputPerM?: number | null; outputPerM?: number | null; cacheReadPerM?: number | null; cacheWritePerM?: number | null;
  blendedPerM: number; publishedBlendedPerM: number; currentBlendedPerM: number; diffPublishedPct: number; diffCurrentPct: number;
  flagged: boolean; usable: boolean; note?: string;
} | null;
type PreviewRow = { model: string; upstreamName: string; current: SyncPrice; upstream: SyncPrice; changed: boolean; note?: string; actual?: ActualPrice; currentCost?: SyncPrice; costChanged?: boolean };
type Preview = { data: PreviewRow[]; groups?: { name: string; ratio: number }[]; group?: string; markup?: number; currency?: string; actualDays?: number; threshold?: number; costBasis?: string };
type ApplyResult = { updated: number; skipped: number; costSaved?: number; applyToSellPrice?: boolean; details?: { model: string; upstreamName: string; status: string; fields?: string[]; reason?: string }[] };

/** 每百万 token 的价格：输入 / 输出一行，缓存一行 */
export function PriceText({ p }: { p: SyncPrice }) {
  if (!p) return <span className="text-[var(--lx-text-2)]">—</span>;
  if ((p.unitPrice ?? 0) > 0 && !p.inputPerM && !p.outputPerM) return <span>{tr('{0} / 张', price(p.unitPrice))}</span>;
  if (!p.inputPerM && !p.outputPerM) return <span className="text-[var(--lx-text-2)]">{tr('未定价')}</span>;
  return (
    <span className="block whitespace-nowrap lx-num" title={tr('缓存读 {0}，缓存写 {1}', p.cacheReadPerM == null ? tr('同输入') : price(p.cacheReadPerM), p.cacheWritePerM == null ? tr('同输入') : price(p.cacheWritePerM))}>
      <span className="block">{tr('输入 {0}', price(p.inputPerM))}</span><span className="block">{tr('输出 {0}', price(p.outputPerM))}</span>
    </span>
  );
}
const pctText = (v: number) => `${v > 0 ? '+' : ''}${(v * 100).toFixed(1)}%`;

// 实际折算价：由最近 N 天已匹配上游日志的记录算出；与公示价差异超过阈值标红。
function ActualText({ a }: { a?: ActualPrice }) {
  if (!a) return <span className="text-[var(--lx-text-2)]">{tr('没有记录')}</span>;
  return (
    <span className="block whitespace-nowrap" title={[tr('{0} 天内 {1} 条记录', a.days, count(a.samples)), a.effectiveRatio != null && tr('有效倍率 ×{0}', a.effectiveRatio), a.note].filter(Boolean).join('\n')}>
      {a.basis === 'ratio' && a.inputPerM != null ? <PriceText p={{ inputPerM: a.inputPerM, outputPerM: a.outputPerM ?? 0, cacheReadPerM: a.cacheReadPerM, cacheWritePerM: a.cacheWritePerM }} /> : tr('综合 {0}', price(a.blendedPerM))}
      <span className={cx('block text-xs', a.flagged ? 'text-[var(--lx-danger-text)] font-medium' : 'text-[var(--lx-text-2)]')}>{tr('比公示价 {0}', pctText(a.diffPublishedPct))}</span>
    </span>
  );
}

export function SyncDialog({ channel, onClose, onDone }: { channel: ChannelRow; onClose: () => void; onDone: () => void }) {
  const ss = channel.syncSettings ?? {};
  const [group, setGroup] = useState(ss.group ?? '');
  const [markup, setMarkup] = useState(String(ss.markup ?? 1));
  const [mode, setMode] = useState<'fill' | 'overwrite'>(ss.mode ?? 'fill');
  const [sell, setSell] = useState(!!ss.applyToSellPrice);
  const [pv, setPv] = useState<Preview | null>(null);
  const [sel, setSel] = useState<Set<string>>(new Set());
  const [loading, setLoading] = useState(false);
  const [busy, setBusy] = useState('');
  const [err, setErr] = useState('');
  const [onlyChanged, setOnlyChanged] = useState(true);
  const [actualDays, setActualDays] = useState('7');
  const [threshold, setThreshold] = useState('10');
  const [useActual, setUseActual] = useState(false);
  const [skipped, setSkipped] = useState<ApplyResult['details']>([]);
  const last = ss.lastResult, lastCost = ss.lastCostResult;
  const days = Math.min(90, Math.max(1, Math.round(Number(actualDays)) || 7));

  async function load() {
    setLoading(true); setErr('');
    try {
      const qs = new URLSearchParams({ markup: String(Number(markup) || 1), actualDays: String(days), threshold: String(Math.max(0, Number(threshold) || 10) / 100), ...(group.trim() ? { group: group.trim() } : {}), ...(useActual ? { useActual: '1' } : {}) });
      const r = await api<Preview>(`/platform/channels/${channel.id}/upstream/pricing/preview?${qs}`, 'POST');
      setPv(r); setSel(new Set(r.data.filter(x => (sell ? x.changed : x.costChanged) && x.upstream && !x.note).map(x => x.upstreamName)));
    } catch (e) { setPv(null); setErr(errText(e)); } finally { setLoading(false); }
  }
  useEffect(() => { const t = setTimeout(load, pv ? 500 : 0); return () => clearTimeout(t); /* eslint-disable-next-line react-hooks/exhaustive-deps */ }, [group, markup, actualDays, threshold, useActual]);

  const changedOf = (x: PreviewRow) => (sell ? x.changed : !!x.costChanged);
  const selectable = (x: PreviewRow) => changedOf(x) && !!x.upstream && !x.note;
  const all = (pv?.data ?? []).filter(selectable);
  const rows = (pv?.data ?? []).filter(x => !onlyChanged || changedOf(x) || x.note);
  const toggle = (n: string) => setSel(s => { const x = new Set(s); if (x.has(n)) x.delete(n); else x.add(n); return x; });
  async function apply() {
    if (sell && !(await confirmAction({ action: tr('修改扣费价格'), target: tr('{0} 个模型', sel.size), effects: [mode === 'overwrite' ? tr('用上游价格替换现价，用户之后按新价格扣费。') : tr('只填还没定价的模型，用户使用后开始扣费。')] }))) return;
    setBusy('apply'); setErr('');
    try {
      const r = await api<ApplyResult>(`/platform/channels/${channel.id}/upstream/pricing/apply`, 'POST', { mode, applyToSellPrice: sell, models: [...sel], group: group.trim(), markup: Number(markup) || 1, ...(useActual ? { useActual: true, actualDays: days } : {}) });
      showToast(sell ? tr('已更新 {0} 个模型的价格', r.updated) : tr('已保存 {0} 个参考成本', r.costSaved ?? 0), 'ok');
      setSkipped((r.details ?? []).filter(d => d.status !== 'cost_saved' && d.status !== 'updated')); onDone(); await load();
    } catch (e) { setErr(errText(e)); } finally { setBusy(''); }
  }
  async function syncCosts() {
    setBusy('cost'); setErr('');
    try {
      const r = await api<CostSyncResult>(`/platform/channels/${channel.id}/upstream/costs/sync`, 'POST');
      showToast(tr('读取了 {0} 条上游账单，对上 {1} 条，没对上 {2} 条', r.logs ?? 0, r.matched ?? 0, r.unmatched ?? 0), 'ok'); onDone(); await load();
    } catch (e) { setErr(errText(e)); } finally { setBusy(''); }
  }
  return (
    <Sheet title={tr('同步上游价格')} subtitle={channel.name} size="xl" onClose={onClose}
      footer={<><span className="mr-auto text-[13px] text-[var(--lx-text-2)]">{pv && tr('已选 {0} / {1}', sel.size, all.length)}</span><Button size="sm" variant="ghost" onClick={onClose}>{tr('关闭')}</Button>
        <Button size="sm" variant="primary" disabled={!sel.size || !!busy || loading} onClick={apply}>{busy === 'apply' ? tr('正在保存…') : sell ? tr('修改 {0} 个模型的价格', sel.size) : tr('保存 {0} 个参考成本', sel.size)}</Button></>}>
      {err && <Banner tone="danger">{err}</Banner>}
      <KeyValue items={[
        !!last?.at && [tr('上次同步'), <span key="l"><When at={last.at} />{last.ok === false ? <span className="text-[var(--lx-danger-text)]">{tr('，失败')}{last.pricingError && `：${last.pricingError}`}</span> : tr('，更新 {0} 个，跳过 {1} 个', last.updated ?? 0, last.skipped ?? 0)}</span>],
        !!lastCost?.at && [tr('上次读取账单'), <span key="c"><When at={lastCost.at} />{lastCost.error ? <span className="text-[var(--lx-danger-text)]">{tr('，失败')}：{lastCost.error}</span> : tr('，对上 {0} 条，没对上 {1} 条', lastCost.matched ?? 0, lastCost.unmatched ?? 0)}{!!lastCost.trueUpAmount && tr('，补正 {0}', money(lastCost.trueUpAmount))}</span>],
      ]} />
      <FormSection title={tr('换算')}>
        <FieldGrid>
          {channel.upstreamType !== 'openrouter' && <Field label={tr('上游分组')}>{pv?.groups?.length
            ? <Select value={group} onChange={e => setGroup(e.target.value)} options={[['', tr('不指定（×1）')], ...pv.groups.map(g => [g.name, `${g.name}（×${g.ratio}）`] as const), ...(group && !pv.groups.some(g => g.name === group) ? [[group, group] as const] : [])]} />
            : <TextInput value={group} onChange={e => setGroup(e.target.value)} placeholder={tr('留空按 1 倍')} />}</Field>}
          <Field label={tr('加价倍率')}><NumberInput prefix="×" min={0.01} max={100} step="any" value={markup} onChange={e => setMarkup(e.target.value)} /></Field>
          <Field label={tr('实际价统计')} help={tr('用已读到的上游账单算出真实单价。')}><NumberInput unit={tr('天')} min={1} max={90} value={actualDays} onChange={e => setActualDays(e.target.value)} /></Field>
          <Field label={tr('差多少标红')}><NumberInput unit="%" min={0} step="any" value={threshold} onChange={e => setThreshold(e.target.value)} /></Field>
        </FieldGrid>
        <CheckRow label={tr('优先用实际价')} help={tr('记录太少的模型仍用公示价。')} checked={useActual} onChange={setUseActual} />
        <div><Button size="sm" onClick={syncCosts} disabled={!!busy}>{busy === 'cost' ? tr('正在读取…') : tr('现在读取上游账单')}</Button></div>
      </FormSection>
      <FormSection title={tr('保存到哪里')}>
        <CheckRow label={tr('同时修改用户的扣费价格')} help={tr('不选时只存为参考成本，用来估算利润。')} checked={sell} onChange={v => { setSell(v); setSel(new Set((pv?.data ?? []).filter(x => (v ? x.changed : x.costChanged) && x.upstream && !x.note).map(x => x.upstreamName))); }} />
        {sell && <Field label={tr('修改范围')}><Select value={mode} onChange={e => setMode(e.target.value as 'fill' | 'overwrite')} options={[['fill', tr('只填还没定价的模型')], ['overwrite', tr('覆盖所有模型的现价')]]} /></Field>}
      </FormSection>
      <FormSection title={tr('价格对比')} description={tr('单位：每百万 token。鼠标停在价格上可以看缓存价。')}>
        {!!skipped?.length && <Banner tone="warning" title={tr('跳过了 {0} 个：', skipped.length)} onClose={() => setSkipped([])}>{skipped.slice(0, 5).map(d => d.reason ? tr('{0}（{1}）', d.model, d.reason) : d.model).join(tr('、'))}</Banner>}
        <CheckRow label={tr('只看有变化的')} checked={onlyChanged} onChange={setOnlyChanged} />
        {!pv && !err && <Skeleton className="h-32 w-full" />}
        {pv && <div className={cx(loading && 'opacity-60')}><MiniTable label={tr('价格对比')} empty={pv.data.length === 0 ? tr('这个渠道还没有模型') : tr('价格都是最新的')}
          head={[<input key="all" type="checkbox" className="accent-[var(--lx-accent)]" aria-label={tr('全选')} checked={!!sel.size && sel.size === all.length} onChange={e => setSel(e.target.checked ? new Set(all.map(x => x.upstreamName)) : new Set())} />, tr('模型'), tr('用户价格'), tr('上游公示价'), tr('已存成本'), tr('实际价')]}
          rows={rows.map(x => [
            <input key="c" type="checkbox" className="accent-[var(--lx-accent)]" disabled={!selectable(x)} aria-label={tr('选择 {0}', x.model)} checked={sel.has(x.upstreamName)} onChange={() => toggle(x.upstreamName)} />,
            <span key="m">{x.model}<span className="block text-xs text-[var(--lx-text-2)]">{x.note ?? (changedOf(x) ? tr('有变化') : tr('没有变化'))}</span></span>,
            <PriceText key="p" p={x.current} />, <PriceText key="u" p={x.upstream} />, <PriceText key="s" p={x.currentCost ?? null} />, <ActualText key="a" a={x.actual} />,
          ])} /></div>}
      </FormSection>
    </Sheet>
  );
}
