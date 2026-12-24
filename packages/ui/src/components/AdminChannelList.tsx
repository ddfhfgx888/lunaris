// 管理后台 → 渠道与模型 → 渠道：列表、拉取并导入模型、测试连接。
import { tr } from '../i18n';
import { useEffect, useState } from 'react';
import { api } from '../lib/api';
import { showToast } from '../lib/copy';
import { price } from '../lib/money';
import { Banner, confirmAction, count, DataTable, errText, Field, KeyValue, Money, RowMenu, runAction, Section, Sheet, SheetSection, Skeleton, StatusBadge, Tag, TextInput, TextLink, TierTag, When, type Column } from './AdminUi';
import { ChannelEditor, SyncDialog, UPSTREAM_TYPES, upstreamTypeText, type ChannelRow } from './AdminChannels';
import type { Preset, PriceSuggestion } from './AdminModelEditor';
import { OpenRouterBrowser } from './AdminOpenRouter';
import { Button } from './Button';
import { providerLabel } from './ProviderFields';
import { cx } from './ui';

// ---------- 拉取并导入 ----------

type Fetched = { upstreamName: string; alreadyImported: boolean; preset: Preset; priceSuggestion?: PriceSuggestion };

export function FetchDialog({ channel, onClose, onDone }: { channel: { id: string; name: string }; onClose: () => void; onDone: () => void }) {
  const [list, setList] = useState<Fetched[] | null>(null);
  const [err, setErr] = useState('');
  const [sel, setSel] = useState<Set<string>>(new Set());
  const [q, setQ] = useState('');
  const [busy, setBusy] = useState(false);
  const [note, setNote] = useState('');
  const [manual, setManual] = useState('');
  const load = () => api<{ data: Fetched[] }>(`/platform/channels/${channel.id}/fetch-models`, 'POST').then(r => { setList(r.data); setErr(''); }).catch(e => setErr(errText(e)));
  useEffect(() => { void load(); /* eslint-disable-next-line react-hooks/exhaustive-deps */ }, [channel.id]);
  const shown = (list ?? []).filter(m => !q || m.upstreamName.toLowerCase().includes(q.toLowerCase()));
  const toggle = (n: string) => setSel(s => { const x = new Set(s); if (x.has(n)) x.delete(n); else x.add(n); return x; });
  const names = manual.split(/[\s,，]+/).filter(Boolean);
  async function run(pick: string[], byHand = false) {
    setBusy(true); setNote('');
    try {
      const r = await api<{ created: { needsPricing?: boolean; enabled?: boolean }[]; skipped: { upstreamName: string; reason: string }[] }>(`/platform/channels/${channel.id}/import-models`, 'POST', { models: pick.map(upstreamName => ({ upstreamName })) });
      const off = r.created.filter(m => m.needsPricing && m.enabled === false).length;
      showToast(tr('已添加 {0} 个模型', r.created.length), 'ok');
      setNote([off && tr('{0} 个模型还没有价格，暂时停用。填好价格后再启用。', off), r.skipped.length && tr('跳过 {0} 个：{1}', r.skipped.length, r.skipped.map(s => s.upstreamName).slice(0, 5).join(tr('、')))].filter(Boolean).join(' '));
      onDone(); if (byHand) setManual(''); else setSel(new Set());
      if (list) void load();
    } catch (e) { showToast(errText(e), 'err'); } finally { setBusy(false); }
  }
  return (
    <Sheet title={tr('导入模型')} subtitle={channel.name} size="xl" onClose={onClose} dirty={sel.size > 0}
      footer={<><span className="mr-auto text-[13px] text-[var(--lx-text-2)]">{list && tr('已选 {0}，共 {1} 个', sel.size, list.length)}</span><Button size="sm" variant="ghost" onClick={onClose}>{tr('关闭')}</Button><Button size="sm" variant="primary" disabled={!sel.size || busy} onClick={() => run([...sel])}>{busy ? tr('正在导入…') : tr('导入 {0} 个', sel.size)}</Button></>}>
      {note && <Banner tone="warning" onClose={() => setNote('')}>{note}</Banner>}
      {err && <Banner tone="danger" title={tr('读不到上游的模型列表。')} action={<Button size="sm" onClick={load}>{tr('重试')}</Button>}>{err}</Banner>}
      {!list && !err && <Skeleton className="h-40 w-full" />}
      {list && <>
        <div className="flex items-center gap-3">
          <TextInput placeholder={tr('搜索模型')} value={q} onChange={e => setQ(e.target.value)} aria-label={tr('搜索模型')} />
          <TextLink className="whitespace-nowrap" onClick={() => setSel(new Set(shown.filter(m => !m.alreadyImported).map(m => m.upstreamName)))}>{tr('全选')}</TextLink>
        </div>
        <ul className="border border-[var(--lx-border)] rounded-xl divide-y divide-[var(--lx-border)]">
          {shown.map(m => (
            <li key={m.upstreamName}><label className={cx('flex items-start gap-3 px-3 py-2.5 text-sm', !m.alreadyImported && 'cursor-pointer hover:bg-[var(--lx-hover)]')}>
              <input type="checkbox" className="mt-1 accent-[var(--lx-accent)]" disabled={m.alreadyImported} checked={m.alreadyImported || sel.has(m.upstreamName)} onChange={() => toggle(m.upstreamName)} />
              <span className="flex-1 min-w-0"><span className="block truncate font-mono text-[13px]">{m.upstreamName}</span>
                {!m.alreadyImported && <span className="block text-xs text-[var(--lx-text-2)]">{!m.preset ? tr('没有预设，导入后需要手动填写参数') : [m.preset.contextWindow && tr('上下文 {0}K', Math.round(m.preset.contextWindow / 1000)), m.preset.reasoning && tr('推理'), m.priceSuggestion?.priceInputPerM != null && tr('参考价：输入 {0}，输出 {1}', price(m.priceSuggestion.priceInputPerM), price(m.priceSuggestion.priceOutputPerM))].filter(Boolean).join(tr('，'))}</span>}
              </span>
              {m.alreadyImported ? <Tag>{tr('已导入')}</Tag> : m.preset?.minTier && <TierTag tier={m.preset.minTier} />}
            </label></li>
          ))}
          {shown.length === 0 && <li className="p-6 text-center text-sm text-[var(--lx-text-2)]">{tr('没有匹配的模型')}</li>}
        </ul>
      </>}
      {(list || err) && <SheetSection title={tr('手动添加')}>
        <form className="flex items-end gap-2" onSubmit={e => { e.preventDefault(); void run(names, true); }}>
          <Field className="flex-1" label={tr('上游模型名')} help={tr('多个用逗号分隔。Azure 填部署名。')}><TextInput value={manual} onChange={e => setManual(e.target.value)} autoComplete="off" spellCheck={false} /></Field>
          <Button size="sm" type="submit" className="!h-9 mb-[22px]" disabled={!names.length || busy}>{tr('添加')}</Button>
        </form>
      </SheetSection>}
    </Sheet>
  );
}

// ---------- 测试连接 ----------

type TestResult = { ok: boolean; latencyMs: number; reply?: string; error?: string; dropped?: string[] };
function TestSheet({ channel, onClose }: { channel: ChannelRow; onClose: () => void }) {
  const [model, setModel] = useState(channel.models[0]?.upstreamName ?? '');
  const [busy, setBusy] = useState(false);
  const [r, setR] = useState<TestResult | null>(null);
  async function run() {
    setBusy(true); setR(null);
    try { setR(await api<TestResult>(`/platform/channels/${channel.id}/test`, 'POST', { model: model.trim() })); } catch (e) { setR({ ok: false, latencyMs: 0, error: errText(e) }); } finally { setBusy(false); }
  }
  return (
    <Sheet title={tr('测试渠道')} subtitle={channel.name} onClose={onClose} onSubmit={run}
      footer={<><Button size="sm" variant="ghost" onClick={onClose}>{tr('关闭')}</Button><Button size="sm" variant="primary" type="submit" disabled={busy || !model.trim()}>{busy ? tr('正在测试…') : tr('发送测试')}</Button></>}>
      <Field label={tr('上游模型名')} required help={tr('会发送一条很短的真实请求，可能产生极少的费用。')}>
        <TextInput list="channel-test-models" value={model} onChange={e => setModel(e.target.value)} spellCheck={false} /></Field>
      <datalist id="channel-test-models">{channel.models.map(m => <option key={m.id} value={m.upstreamName} />)}</datalist>
      {r && <>
        <Banner tone={r.ok ? 'success' : 'danger'} title={r.ok ? tr('连接正常。') : tr('测试失败。')}>{r.error}</Banner>
        <KeyValue items={[!!r.latencyMs && [tr('用时'), tr('{0} 毫秒', count(r.latencyMs))], !!r.reply && [tr('回复'), r.reply], !!r.dropped?.length && [tr('省略的参数'), r.dropped.join(tr('、'))]]} />
      </>}
    </Sheet>
  );
}

// ---------- 列表 ----------

const BALANCE_SRC: Record<string, string> = { openrouter_key: tr('这个密钥的额度，不是账户余额') };

export function ChannelList({ rows, loading, err, reload, onAdd }: { rows?: ChannelRow[]; loading: boolean; err: string; reload: () => void; onAdd: () => void }) {
  const [open, setOpen] = useState<{ kind: 'edit' | 'fetch' | 'or' | 'sync' | 'test'; c: ChannelRow } | null>(null);
  const close = () => setOpen(null);
  const act = async (fn: () => Promise<unknown>, ok: string) => { if (await runAction(fn, ok)) reload(); };
  const columns: Column<ChannelRow>[] = [
    { key: 'name', header: tr('渠道'), mobile: 'title', cell: c => <>{c.name}<div className="text-xs text-[var(--lx-text-2)] max-w-[280px] truncate" title={c.baseUrl}>{[providerLabel(c.provider) || upstreamTypeText(c.upstreamType) || UPSTREAM_TYPES[0][1], c.baseUrl.replace(/^https?:\/\//, '')].filter(Boolean).join(' · ')}</div></> },
    { key: 'models', header: tr('模型'), align: 'right', cell: c => <>{tr('{0} 个', c.models.length)}<div className="text-xs text-[var(--lx-text-2)]">{tr('启用 {0}', c.models.filter(m => m.enabled).length)}</div></> },
    { key: 'bal', header: tr('上游余额'), align: 'right', cell: c => { const b = c.upstreamBalance; return b?.balance == null ? <span className="text-[var(--lx-text-2)]">{c.upstreamType && c.upstreamType !== 'openai' ? tr('还没读取') : tr('不支持')}</span> : <span title={BALANCE_SRC[b.source ?? '']}><Money v={b.balance} /><span className="block text-xs text-[var(--lx-text-2)]"><When at={b.fetchedAt} /></span></span>; } },
    { key: 'sync', header: tr('价格同步'), hideBelow: 'xl', cell: c => { const l = c.syncSettings?.lastResult; return !l?.at ? '—' : l.ok === false ? <span className="text-[var(--lx-danger-text)]" title={l.pricingError}>{tr('上次失败')}</span> : <When at={l.at} />; } },
    { key: 'prio', header: tr('优先级 / 权重'), align: 'right', hideBelow: 'lg', cell: c => `${c.priority} / ${c.weight}` },
    { key: 'keys', header: tr('密钥'), align: 'right', hideBelow: '2xl', cell: c => tr('{0} 个', c.keyCount) },
    { key: 'state', header: tr('状态'), mobile: 'badge', cell: c => <StatusBadge tone={c.status === 'active' ? 'success' : 'neutral'}>{c.status === 'active' ? tr('启用') : tr('停用')}</StatusBadge> },
  ];
  return (
    <>
      <Section flush>
        <DataTable label={tr('渠道')} columns={columns} rows={rows} rowKey={c => c.id} loading={loading} error={err} onRetry={reload} onRowClick={c => setOpen({ kind: 'edit', c })}
          empty={{ title: tr('还没有渠道'), hint: tr('渠道是提供模型的上游服务。添加后就能导入它的模型。'), action: <Button size="sm" variant="primary" onClick={onAdd}>{tr('添加渠道')}</Button> }}
          rowActions={c => {
            const syncable = !!c.upstreamType && c.upstreamType !== 'openai', on = c.status === 'active';
            return <RowMenu items={[
              { label: tr('编辑'), onClick: () => setOpen({ kind: 'edit', c }) },
              { label: tr('导入模型'), onClick: () => setOpen({ kind: c.upstreamType === 'openrouter' ? 'or' : 'fetch', c }) },
              c.upstreamType === 'openrouter' && { label: tr('按名称添加模型'), onClick: () => setOpen({ kind: 'fetch', c }) },
              { label: tr('测试连接'), onClick: () => setOpen({ kind: 'test', c }) },
              syncable && { label: tr('刷新余额'), onClick: () => act(() => api(`/platform/channels/${c.id}/upstream/balance`, 'POST'), tr('余额已刷新')) },
              syncable && { label: tr('同步上游价格'), onClick: () => setOpen({ kind: 'sync', c }) },
              !on && { label: tr('启用'), onClick: () => act(() => api(`/platform/channels/${c.id}`, 'PATCH', { status: 'active' }), tr('渠道已启用')) },
              on && { label: tr('停用'), danger: true, onClick: async () => { if (await confirmAction({ action: tr('停用渠道'), target: c.name, effects: [tr('立即不再使用这个渠道。只有它提供的模型会变得不可用（共 {0} 个模型用到它）。', c.models.length), tr('可以随时重新启用。')] })) await act(() => api(`/platform/channels/${c.id}`, 'PATCH', { status: 'disabled' }), tr('渠道已停用')); } },
              { label: tr('删除'), danger: true, onClick: async () => { if (await confirmAction({ action: tr('删除渠道'), target: c.name, effects: [tr('只由它提供的模型会一起删除，无法恢复（共 {0} 个模型用到它）。', c.models.length), tr('还有其它渠道的模型会保留。'), tr('用量记录保留。')] })) await act(() => api(`/platform/channels/${c.id}`, 'DELETE'), tr('渠道已删除')); } },
            ]} />;
          }} />
      </Section>
      {open?.kind === 'edit' && <ChannelEditor channel={open.c} onClose={close} onSaved={reload} />}
      {open?.kind === 'sync' && <SyncDialog channel={open.c} onClose={close} onDone={reload} />}
      {open?.kind === 'fetch' && <FetchDialog channel={open.c} onClose={close} onDone={reload} />}
      {open?.kind === 'or' && <OpenRouterBrowser channel={open.c} onClose={close} onDone={reload} />}
      {open?.kind === 'test' && <TestSheet channel={open.c} onClose={close} />}
    </>
  );
}
