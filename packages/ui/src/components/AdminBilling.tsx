// 管理后台 → 计费对账：平台计费金额、与上游实际花费的差异、上游余额；以及“设置 → 计费”。
import { tr } from '../i18n';
import { useState } from 'react';
import { RefreshCw } from 'lucide-react';
import { api } from '../lib/api';
import { setBilling } from '../lib/money';
import { useAdminNav, useSubPage } from '../lib/adminNav';
import {
  Banner, CheckRow, count, DataTable, errText, Field, FieldGrid, FormSection, Loaded, Money, moneyBrief, NumberInput, percent, runAction, SaveBar, Section, Segmented, Select,
  StatRow, StatTile, Tabs, TextInput, Toolbar, useData, useDraft, When, type Column,
} from './AdminUi';
import { TrendChart } from './AdminCharts';
import { downloadCsv } from './AdminOps';
import { Button } from './Button';
import type { UpstreamBalance } from './AdminChannels';

type ByChannel = { channelId: string | null; name: string; amount: number; requests: number };
type Upstream = { channelId: string; name: string; upstreamType?: string; snapshot?: UpstreamBalance | null; localCostAmount: number; reconcile?: Reconcile | null };
type Overview = {
  days: number; currency: string; totalAmount: number; totalRequests: number; userBalanceAmount: number;
  daily: { date: string; amount: number; requests: number }[];
  byChannel: ByChannel[]; costBasis?: string; upstreamBalances: Upstream[];
};
// 与上游对账：用上游日志里每次调用的实际花费，对比本平台记的金额
type Reconcile = {
  totalRequests: number; matchedRequests: number; exactRequests: number; approxRequests: number; matchRate: number;
  upstreamCostAmount: number; billedAmount: number; listEstimateAmount: number; diffAmount: number; estimateErrorPct: number; trueUpAmount: number;
};
type Rank = { rank: number; userId?: string; email?: string; model?: string; requests: number; inputTokens: number; outputTokens: number; cachedInputTokens: number; cacheHitRate: number; costAmount: number; share: number };
type Ranking = { by: string; days: number; totalAmount: number; totalRequests: number; data: Rank[] };

const RANGES = [['7', tr('近 7 天')], ['30', tr('近 30 天')], ['90', tr('近 90 天')]] as const;
type Range = (typeof RANGES)[number][0];
const typeText: Record<string, string> = { openai: tr('OpenAI 兼容'), newapi: 'New API', oneapi: 'One API', openrouter: 'OpenRouter' };
const signed = (v: number) => `${v > 0 ? '+' : ''}${moneyBrief(v)}`;

export function BillingAdmin() {
  const [days, setDays] = useState<Range>('30');
  const [tab, setTab] = useSubPage(['reconcile', 'balance', 'channels', 'ranking'] as const);
  const nav = useAdminNav();
  const state = useData<Overview>(`/platform/billing/overview?days=${days}`);

  const reconcile: Column<Upstream>[] = [
    { key: 'name', header: tr('渠道'), mobile: 'title', cell: u => <><span className="font-medium">{u.name}</span><div className="text-xs font-normal text-[var(--lx-text-2)]">{typeText[u.upstreamType ?? 'openai'] ?? u.upstreamType}</div></> },
    { key: 'billed', header: tr('平台计费'), align: 'right', cell: u => <Money v={u.reconcile?.billedAmount} /> },
    { key: 'cost', header: tr('上游实际花费'), align: 'right', cell: u => <Money v={u.reconcile?.upstreamCostAmount} /> },
    { key: 'diff', header: tr('差额'), align: 'right', cell: u => u.reconcile ? <span className={u.reconcile.diffAmount < 0 ? 'text-[var(--lx-danger-text)]' : ''} title={tr('平台计费 − 上游实际花费')}>{signed(u.reconcile.diffAmount)}</span> : '—' },
    { key: 'match', header: tr('匹配率'), align: 'right', cell: u => u.reconcile ? <>{percent(u.reconcile.matchRate)}<div className="text-xs text-[var(--lx-text-2)]">{count(u.reconcile.matchedRequests)} / {count(u.reconcile.totalRequests)}</div></> : '—' },
    { key: 'err', header: tr('标价估算误差'), align: 'right', hideBelow: 'xl', cell: u => { const r = u.reconcile; return r && r.upstreamCostAmount > 0 ? <span className={Math.abs(r.estimateErrorPct) > 0.1 ? 'text-[var(--lx-danger-text)]' : ''}>{r.estimateErrorPct > 0 ? '+' : ''}{percent(r.estimateErrorPct)}</span> : '—'; } },
    { key: 'fix', header: tr('已补正'), align: 'right', hideBelow: 'xl', cell: u => <Money v={u.reconcile?.trueUpAmount} /> },
  ];
  const balance: Column<Upstream>[] = [
    { key: 'name', header: tr('渠道'), mobile: 'title', cell: u => <span className="font-medium">{u.name}</span> },
    { key: 'left', header: tr('上游余额'), align: 'right', cell: u => <Money v={u.snapshot?.balance} /> },
    { key: 'used', header: tr('上游累计已用'), align: 'right', cell: u => <Money v={u.snapshot?.used} /> },
    { key: 'local', header: tr('平台记账'), align: 'right', cell: u => <Money v={u.localCostAmount} /> },
    { key: 'at', header: tr('余额更新于'), cell: u => u.snapshot ? <When at={u.snapshot.fetchedAt} /> : <span className="text-[var(--lx-text-2)]">{tr('还没获取')}</span> },
  ];
  const channels: Column<ByChannel>[] = [
    { key: 'name', header: tr('渠道'), mobile: 'title', cell: c => <span className="font-medium">{c.name}</span> },
    { key: 'req', header: tr('请求'), align: 'right', cell: c => count(c.requests) },
    { key: 'amount', header: tr('计费金额'), align: 'right', cell: c => <Money v={c.amount} /> },
    { key: 'share', header: tr('占比'), align: 'right', cell: c => (state.data && state.data.totalAmount > 0 ? percent(c.amount / state.data.totalAmount) : '—') },
  ];
  const d = state.data;
  return (
    <>
      <Segmented label={tr('时间范围')} value={days} onChange={setDays} items={RANGES} />
      <Loaded state={state}>{d => (
        <>
          <StatRow>
            <StatTile label={tr('平台计费金额')} value={moneyBrief(d.totalAmount)} sub={tr('日均 {0}', moneyBrief(d.totalAmount / Math.max(1, d.days)))} />
            <StatTile label={tr('请求')} value={count(d.totalRequests)} unit={tr('次')} />
            <StatTile label={tr('用户积分余额合计')} value={moneyBrief(d.userBalanceAmount)} sub={tr('用户还能花的额外用量积分')} />
            <StatTile label={tr('计费口径')} value={d.costBasis === 'upstream' ? tr('上游花费') : tr('平台标价')} onClick={() => nav.goto('settings/billing')} sub={tr('在“设置”中修改')} />
          </StatRow>
          <Section><TrendChart label={tr('每日计费金额')} data={d.daily} x="date" series={[{ key: 'amount', label: tr('计费金额') }]} format={moneyBrief} /></Section>
        </>
      )}</Loaded>
      <Section flush className="overflow-hidden">
        <Tabs label={tr('对账明细')} value={tab} onChange={setTab} items={[{ id: 'reconcile', label: tr('与上游对账') }, { id: 'balance', label: tr('上游余额') }, { id: 'channels', label: tr('按渠道') }, { id: 'ranking', label: tr('按用户或模型') }]} />
        {tab === 'reconcile' && <DataTable label={tr('与上游对账')} columns={reconcile} rows={d?.upstreamBalances} rowKey={u => u.channelId} loading={state.loading} error={state.err} onRetry={state.reload}
          empty={{ title: tr('没有可对账的渠道'), hint: tr('在“渠道与模型”里为渠道设置上游类型后，才能读到实际花费。') }}
          footer={tr('只统计能在上游日志里找到的请求。差额为负表示收的比花的少。匹配率 = 已匹配请求 ÷ 记录了渠道的请求。')} />}
        {tab === 'balance' && <DataTable label={tr('上游余额')} columns={balance} rows={d?.upstreamBalances} rowKey={u => u.channelId} loading={state.loading} error={state.err} onRetry={state.reload}
          empty={{ title: tr('还没有上游余额'), hint: tr('在“渠道与模型”里刷新渠道余额后，会显示在这里。'), action: <Button size="sm" onClick={() => nav.goto('models')}>{tr('去渠道与模型')}</Button> }}
          footer={tr('上游已用是累计值，平台记账只含所选时间范围，两者不能直接相减。')} />}
        {tab === 'channels' && <DataTable label={tr('按渠道')} columns={channels} rows={d?.byChannel} rowKey={c => c.channelId ?? c.name} loading={state.loading} error={state.err} onRetry={state.reload}
          empty={{ title: tr('这段时间没有用量') }} footer={tr('按模型当前的默认渠道归类。')} />}
        {tab === 'ranking' && <RankingTable days={days} />}
      </Section>
    </>
  );
}

function RankingTable({ days }: { days: Range }) {
  const [by, setBy] = useState<'user' | 'model'>('user');
  const { data, err, loading, reload } = useData<Ranking>(`/platform/usage/ranking?days=${days}&by=${by}&limit=50`);
  const columns: Column<Rank>[] = [
    { key: 'who', header: by === 'user' ? tr('用户') : tr('模型'), mobile: 'title', cell: r => <><span className="inline-block w-7 text-[var(--lx-text-2)] lx-num">{r.rank}</span>{by === 'user' ? (r.email || r.userId) : r.model}</> },
    { key: 'cost', header: tr('计费金额'), align: 'right', cell: r => <Money v={r.costAmount} /> },
    { key: 'share', header: tr('占比'), align: 'right', cell: r => percent(r.share) },
    { key: 'req', header: tr('请求'), align: 'right', cell: r => count(r.requests) },
    { key: 'in', header: tr('输入 token'), align: 'right', hideBelow: 'lg', cell: r => count(r.inputTokens) },
    { key: 'out', header: tr('输出 token'), align: 'right', hideBelow: 'lg', cell: r => count(r.outputTokens) },
    { key: 'hit', header: tr('缓存命中'), align: 'right', hideBelow: 'xl', cell: r => percent(r.cacheHitRate) },
  ];
  return (
    <>
      <Toolbar actions={<Button size="sm" onClick={() => downloadCsv(`/platform/usage/export?days=${days}`, 'usage.csv')}>{tr('导出明细 CSV')}</Button>}
        summary={data && tr('合计 {0}，{1} 次请求', moneyBrief(data.totalAmount), count(data.totalRequests))}>
        <Segmented label={tr('排行维度')} value={by} onChange={setBy} items={[['user', tr('按用户')], ['model', tr('按模型')]]} />
      </Toolbar>
      <DataTable label={tr('用量排行')} columns={columns} rows={data?.data} rowKey={r => r.rank} loading={loading} error={err} onRetry={reload} empty={{ title: tr('这段时间没有用量') }} footer={tr('最多显示前 50 名。')} />
    </>
  );
}

// ---------- 设置 → 计费 ----------

type BillingCfg = { currency?: string; symbol?: string; creditValue?: number; usdRate?: number; costBasis?: 'list' | 'upstream'; usdRateMode?: 'fixed' | 'auto'; disabled?: boolean };
type Fx = { mode: 'fixed' | 'auto'; fixedRate: number; effectiveRate: number; effectiveSource: 'fixed' | 'auto'; currency: string; rate?: number | null; source?: string | null; fetchedAt?: string | null; ok?: boolean | null; error?: string | null; lastAttemptAt?: string | null };

/** 当前生效的汇率、来源与更新时间 */
function FxStatus({ version }: { version: string }) {
  const { data: fx, reload } = useData<Fx>(`/platform/billing/fx?v=${encodeURIComponent(version)}`);
  const [busy, setBusy] = useState(false);
  if (!fx) return null;
  const refresh = async () => { setBusy(true); if (await runAction(() => api('/platform/billing/fx/refresh', 'POST'), tr('汇率已更新'))) reload(); setBusy(false); };
  const bad = fx.mode === 'auto' && (fx.ok === false || fx.currency !== 'CNY');
  return (
    <Banner tone={bad ? 'warning' : 'neutral'} title={tr('当前使用：1 美元 = {0} {1}', fx.effectiveRate, fx.currency)}
      action={<Button size="sm" onClick={refresh} disabled={busy}><RefreshCw size={14} />{busy ? tr('正在获取…') : tr('立即更新')}</Button>}>
      {fx.effectiveSource === 'auto' ? <>{tr('实时汇率，更新于 ')}<When at={fx.fetchedAt} /></>
        : fx.mode !== 'auto' ? tr('固定汇率')
        : fx.currency !== 'CNY' ? tr('实时汇率只支持人民币，当前币种使用固定汇率。') : tr('没取到实时汇率，暂时使用固定汇率。')}
      {fx.mode === 'auto' && fx.ok === false && fx.error && <div className="text-xs break-words">{fx.error}</div>}
    </Banner>
  );
}

export function BillingSettingsCard({ cfg, onSaved }: { cfg?: BillingCfg; onSaved: () => void }) {
  const d = useDraft({
    enabled: !cfg?.disabled, currency: cfg?.currency ?? 'CNY', symbol: cfg?.symbol ?? '¥', creditValue: String(cfg?.creditValue ?? 0.01), usdRate: String(cfg?.usdRate ?? 7),
    costBasis: cfg?.costBasis === 'upstream' ? 'upstream' : 'list', usdRateMode: cfg?.usdRateMode === 'fixed' ? 'fixed' : 'auto',
  });
  const [err, setErr] = useState('');
  const [saving, setSaving] = useState(false);
  const f = d.v!;
  const creditValue = Number(f.creditValue), usdRate = Number(f.usdRate);
  const bad = {
    currency: /^[A-Z]{3,6}$/.test(f.currency) ? '' : tr('填 3 到 6 位大写字母，如 CNY、USD'),
    symbol: f.symbol && [...f.symbol].length <= 4 ? '' : tr('填 1 到 4 个字符'),
    creditValue: creditValue >= 0.000001 && creditValue <= 1000 ? '' : tr('需在 0.000001 到 1000 之间'),
    usdRate: usdRate >= 0.0001 && usdRate <= 1000000 ? '' : tr('需在 0.0001 到 1000000 之间'),
  };
  async function save() {
    if (Object.values(bad).some(Boolean)) { setErr(tr('有填写不正确的项，请先修改。')); return; }
    setErr(''); setSaving(true);
    try {
      await api('/platform/settings/billing', 'PUT', { currency: f.currency, symbol: f.symbol, creditValue, usdRate, costBasis: f.costBasis, usdRateMode: f.usdRateMode, disabled: !f.enabled });
      setBilling({ symbol: f.symbol, currency: f.currency, enabled: f.enabled });
      d.commit(); onSaved();
    } catch (e) { setErr(errText(e, tr('保存失败'))); } finally { setSaving(false); }
  }
  return (
    <form onSubmit={e => { e.preventDefault(); void save(); }} className="flex flex-col gap-5">
      <Section>
        <FormSection title={tr('套餐与计费')}>
          <CheckRow label={tr('启用套餐与计费')} help={tr('关闭后，用户不受额度限制，也不扣费；用量照常记录。')} checked={f.enabled} onChange={enabled => d.set({ enabled })} />
        </FormSection>
        <FormSection title={tr('币种')} description={tr('只改变显示方式，不会换算已有的金额。修改前请先想好。')}>
          <FieldGrid>
            <Field label={tr('币种代码')} error={bad.currency}><TextInput value={f.currency} maxLength={6} onChange={e => d.set({ currency: e.target.value.toUpperCase() })} /></Field>
            <Field label={tr('货币符号')} error={bad.symbol} help={tr('示例：{0}1.50 / 百万 token', f.symbol)}><TextInput value={f.symbol} maxLength={4} onChange={e => d.set({ symbol: e.target.value })} /></Field>
          </FieldGrid>
        </FormSection>
        <FormSection title={tr('美元汇率')} description={tr('用来把美元报价换成本币。模型单价存的是本币，汇率变化不会自动改售价；要更新售价，请在“渠道与模型”里按官方价更新。')}>
          <FieldGrid>
            <Field label={tr('汇率来源')}><Select value={f.usdRateMode} onChange={e => d.set({ usdRateMode: e.target.value as 'auto' | 'fixed' })} options={[['auto', tr('实时汇率，每天更新')], ['fixed', tr('固定汇率')]]} /></Field>
            <Field label={tr('固定汇率')} error={bad.usdRate} help={f.usdRateMode === 'auto' ? tr('取不到实时汇率时使用。') : undefined}><NumberInput prefix="$1 =" className="[&_input]:!pl-12" unit={f.currency} step="any" value={f.usdRate} onChange={e => d.set({ usdRate: e.target.value })} /></Field>
          </FieldGrid>
          <FxStatus version={JSON.stringify(cfg ?? {})} />
        </FormSection>
        <FormSection title={tr('按什么扣费')} description={tr('无论选哪种，每次调用的上游实际花费都会记录，用于盈亏分析。')}>
          <Field label={tr('计费口径')}><Select value={f.costBasis} onChange={e => d.set({ costBasis: e.target.value as 'list' | 'upstream' })} options={[['list', tr('平台标价（推荐）')], ['upstream', tr('上游实际花费')]]} /></Field>
          {f.costBasis === 'upstream' && <Banner tone="warning" title={tr('会改变利润。')}>{tr('用户只付上游成本，不再按模型标价扣费，利润通常会大幅下降。请求时先按标价预扣，约 10 分钟内读到实际花费后补收或退还差额；读不到的保持预扣金额。')}</Banner>}
        </FormSection>
        <FormSection title={tr('旧版积分换算')} description={tr('只给仍在读取旧“积分”字段的程序使用，不影响金额。')}>
          <Field label={tr('1 个旧积分等于')} error={bad.creditValue}><NumberInput unit={f.currency} step="any" value={f.creditValue} onChange={e => d.set({ creditValue: e.target.value })} /></Field>
        </FormSection>
      </Section>
      <SaveBar dirty={d.dirty} saving={saving} error={err} onReset={() => { setErr(''); d.reset(); }} />
    </form>
  );
}
