// 管理后台 → 用户增长：增长与付费、注册漏斗与留存、消耗拆分、任务质量，以及用户画像抽屉。接口见 api/CHANGES.md 客户运营一节（/platform/ops/*）。
import { tr } from '../i18n';
import { useState } from 'react';
import { useSubPage } from '../lib/adminNav';
import { downloadCsv } from './AdminOps';
import { USER_STATUS } from './AdminSubs';
import { lastDays, pct, RangePicker, Signed, type Metrics } from './AdminRevenue';
import { tok } from './AdminOverview';
import {
  Banner, count, DataTable, FilterSelect, KeyValue, Loaded, MiniTable, Money, moneyBrief, percent, Section, Segmented, Sheet, SheetSection, StatRow, StatTile, StatusBadge, Tabs, TextLink, useData, When, type Column,
} from './AdminUi';
import { chartColor } from './AdminCharts';
import { Button } from './Button';

type Stage = { key: string; label: string; count: number; rate: number | null; overallRate?: number | null; medianHours?: number | null; medianDays?: number | null; invitedCount?: number; inviteRate?: number | null; within24h?: number };
type SourceRow = { source: string; registered: number; activated: number; paid: number; activationRate: number | null; paidRate: number | null; medianHoursToFirstUse: number | null; medianDaysToPay: number | null };
type Cohort = { cohort: string; users: number; activeDay0: number; d1: number | null; d7: number | null; d30: number | null };
type OpsMetrics = Metrics & { users: number; done: number; error: number; stopped: number; successRate: number | null; perUserConsumedAmount: number | null };
type BRow = OpsMetrics & { key: string; label: string; splitKey?: string; splitLabel?: string; share: number; tokenShare: number };
type Breakdown = { total: OpsMetrics; data: BRow[] };
type QRow = { key: string; label: string; requests: number; done: number; error: number; stopped: number; limited: number; successRate: number | null; latencyP50Ms: number | null; latencyP95Ms: number | null; toolCalls: number; toolErrors: number; toolSuccessRate: number | null };
type Quality = { data: QRow[]; total: QRow; code: { done: number; failed: number; interrupted: number; completionRate: number | null }; threads: Record<string, number>; note: string };
type Overview = {
  cards: Record<string, number | null>; paid: OpsMetrics; free: OpsMetrics; note: string;
  plans: { plan: string; users: number; requests: number; consumedAmount: number; costAmount: number; revenueAmount: number; avgConsumedAmount: number | null; avgCostAmount: number | null; avgTokens: number | null }[];
  topCostUsers: { userId: string; email: string; requests: number; consumedAmount: number; costAmount: number; profitAmount: number; paid: boolean }[];
  topCostModels: { model: string; requests: number; users: number; consumedAmount: number; costAmount: number; profitAmount: number }[];
};
type Dist = OpsMetrics & { key: string; label: string; share: number };
type Profile = {
  user: { id: string; email: string; displayName: string; status: string; createdAt: string; plan: string };
  source: { label: string; inviteCode: string | null; channel: string | null; inviterEmail: string | null; note: string | null };
  lifecycle: { firstUseAt: string | null; firstPaidAt: string | null; lastActiveAt: string | null; activeDays: number; paid: boolean; cashAmount: number; invitees: number; inviteesPaid: number };
  summary: OpsMetrics & { limited: number }; clients: Dist[]; scenes: Dist[]; models: Dist[];
  payments: { at: string; type: string; batch: string; faceAmount: number; paidAmount: number | null; plan: string }[];
};

/** 固定顺序取前 5 种图表色，其余归入灰色“其他” */
const segColor = (i: number) => (i < 5 ? chartColor(i) : 'var(--lx-border-strong)');
const ms = (v: number | null) => (v == null ? '—' : v >= 1000 ? tr('{0} 秒', (v / 1000).toFixed(1)) : tr('{0} 毫秒', Math.round(v)));
const Csv = ({ path, name }: { path: string; name: string }) => <Button size="sm" onClick={() => downloadCsv(path, name)}>{tr('导出 CSV')}</Button>;

export function CustomerOpsAdmin() {
  const [view, setView] = useSubPage(['growth', 'funnel', 'mix', 'quality'] as const);
  const [range, setRange] = useState(lastDays(30));
  const [profile, setProfile] = useState<string | null>(null);
  const qs = `from=${range.from}&to=${range.to}`;
  return (
    <>
      <Tabs label={tr('用户增长')} value={view} onChange={setView} items={[{ id: 'growth', label: tr('增长与付费') }, { id: 'funnel', label: tr('转化与留存') }, { id: 'mix', label: tr('用在哪里') }, { id: 'quality', label: tr('回复质量') }]} />
      <RangePicker value={range} onChange={setRange} />
      {view === 'growth' && <Growth qs={qs} onUser={setProfile} />}
      {view === 'funnel' && <Conversion qs={qs} />}
      {view === 'mix' && <Mix qs={qs} />}
      {view === 'quality' && <QualityView qs={qs} />}
      {profile && <CustomerProfileDrawer userId={profile} qs={qs} onClose={() => setProfile(null)} />}
    </>
  );
}

// ---------- 增长与付费 ----------

function Growth({ qs, onUser }: { qs: string; onUser: (id: string) => void }) {
  const state = useData<Overview>(`/platform/ops/overview?${qs}`);
  return (
    <Loaded state={state} lines={10}>{data => {
      const c = data.cards, n = (k: string) => count(Number(c[k] ?? 0)), m = (k: string) => moneyBrief(c[k]);
      return <>
        <StatRow>
          <StatTile label={tr('新注册')} value={n('newUsers')} sub={tr('{0} 来自邀请，累计 {1} 人', percent(c.inviteShare), n('totalUsers'))} />
          <StatTile label={tr('新用户开始使用')} value={percent(c.activationRate)} sub={tr('{0} 人发过消息', n('newActivatedUsers'))} />
          <StatTile label={tr('活跃用户')} value={n('activeUsers')} sub={tr('其中免费用户 {0}', n('freeUsers'))} />
          <StatTile label={tr('付费用户')} value={n('payingUsersInRange')} sub={tr('累计付过费的 {0} 人（{1}）', n('paidUsersEver'), percent(c.paidRate))} />
          <StatTile label={tr('每个活跃用户收入')} value={m('arpuAmount')} sub={tr('只算付费用户是 {0}', m('arppuAmount'))} />
          <StatTile label={tr('每个用户累计收入')} value={m('ltvAmount')} sub={tr('只算付费用户是 {0}', m('payingLtvAmount'))} />
          <StatTile label={tr('毛利率')} value={percent(c.grossMarginRate)} tone={Number(c.grossMarginRate ?? 0) < 0 ? 'danger' : undefined} sub={tr('收入 {0}，成本 {1}', m('revenueAmount'), m('totalCostAmount'))} />
          <StatTile label={tr('免费用户的成本')} value={m('freeCostAmount')} sub={tr('占全部成本 {0}', percent(c.freeCostShare))} />
        </StatRow>
        <Section title={tr('各套餐的人均用量')}>
          <MiniTable label={tr('各套餐的人均用量')} empty={tr('这段时间没有用量')} head={[tr('套餐'), { text: tr('用户'), right: true }, { text: tr('人均消耗额度'), right: true }, { text: tr('人均成本'), right: true }, { text: tr('人均 token'), right: true }, { text: tr('收入'), right: true }]}
            rows={data.plans.map(p => [p.plan, count(p.users), <Money key="a" v={p.avgConsumedAmount} />, <Money key="b" v={p.avgCostAmount} />, tok(p.avgTokens ?? 0), <Money key="c" v={p.revenueAmount} />])} />
        </Section>
        <div className="grid lg:grid-cols-2 gap-5 items-start">
          <Section title={tr('成本最高的用户')}>
            <MiniTable label={tr('成本最高的用户')} empty={tr('这段时间没有用量')} head={[tr('用户'), { text: tr('请求'), right: true }, { text: tr('成本'), right: true }, { text: tr('利润'), right: true }]}
              rows={data.topCostUsers.map(u => [<span key="u"><TextLink className="text-left break-all" onClick={() => onUser(u.userId)}>{u.email}</TextLink>{!u.paid && <span className="block text-xs text-[var(--lx-text-2)]">{tr('没有付过费')}</span>}</span>, count(u.requests), <Money key="c" v={u.costAmount} />, <Signed key="p" v={u.profitAmount} />])} />
          </Section>
          <Section title={tr('成本最高的模型')}>
            <MiniTable label={tr('成本最高的模型')} empty={tr('这段时间没有用量')} head={[tr('模型'), { text: tr('用户'), right: true }, { text: tr('请求'), right: true }, { text: tr('成本'), right: true }, { text: tr('利润'), right: true }]}
              rows={data.topCostModels.map(x => [x.model, count(x.users), count(x.requests), <Money key="c" v={x.costAmount} />, <Signed key="p" v={x.profitAmount} />])} />
          </Section>
        </div>
      </>;
    }}</Loaded>
  );
}

// ---------- 转化与留存 ----------

const SOURCES: [string, string][] = [['all', tr('全部')], ['organic', tr('自己注册')], ['invited', tr('用邀请码')], ['personal', tr('用户邀请')], ['admin', tr('管理员邀请码')]];
const STAGE: Record<string, string> = { visits: tr('打开邀请链接'), registered: tr('注册'), activated: tr('开始使用'), paid: tr('付费') };

function Conversion({ qs }: { qs: string }) {
  const [source, setSource] = useState('all');
  const [gran, setGran] = useState<'day' | 'week'>('week');
  const fp = `/platform/ops/funnel?${qs}&source=${source}`, rp = `/platform/ops/retention?${qs}&source=${source}&granularity=${gran}`;
  const f = useData<{ stages: Stage[]; bySource: SourceRow[] }>(fp);
  const r = useData<{ cohorts: Cohort[]; total: Cohort; note: string }>(rp);
  const detail = (s: Stage) => s.key === 'visits' ? tr('按校验邀请码的次数算') : s.key === 'registered' ? tr('其中 {0} 人用了邀请码', count(s.invitedCount ?? 0))
    : s.key === 'activated' ? tr('注册的 {0}{1}', percent(s.rate), s.medianHours == null ? '' : tr('，通常要 {0} 小时', s.medianHours)) : s.key === 'paid' ? tr('注册的 {0}{1}', percent(s.overallRate), s.medianDays == null ? '' : tr('，通常要 {0} 天', s.medianDays)) : '';
  const cell = (v: number | null) => <span className="inline-block min-w-[58px] px-2 py-0.5 rounded" style={v == null ? undefined : { background: `color-mix(in srgb, var(--lx-chart-1) ${Math.round(v * 45)}%, transparent)` }}>{v == null ? <span title={tr('还没到时间')}>—</span> : pct(v)}</span>;
  return (
    <>
      <div><FilterSelect label={tr('注册来源')} value={source} onChange={setSource} options={SOURCES} /></div>
      <Section title={tr('从注册到付费')} actions={<Csv path={`${fp}&format=csv`} name="funnel.csv" />}>
        <Loaded state={f}>{d => { const max = Math.max(1, ...d.stages.map(s => s.count)); return <>
          <ol className="flex flex-col gap-3">{d.stages.map(s => (
            <li key={s.key} className="grid grid-cols-[110px_minmax(0,1fr)_auto] max-sm:grid-cols-[1fr_auto] items-center gap-x-4 gap-y-1 text-sm">
              <span>{STAGE[s.key] ?? s.label}</span>
              <span aria-hidden className="h-5 max-sm:col-span-2 max-sm:order-3 rounded bg-[var(--lx-hover)] overflow-hidden"><span className="block h-full rounded" style={{ width: `${(s.count / max) * 100}%`, minWidth: s.count ? 3 : 0, background: 'var(--lx-chart-1)' }} /></span>
              <span className="text-right sm:w-[250px] lx-num"><b className="font-semibold">{count(s.count)}</b><span className="block text-xs text-[var(--lx-text-2)]">{detail(s)}</span></span>
            </li>
          ))}</ol>
          <div className="mt-6"><MiniTable label={tr('按注册来源')} empty={tr('这段时间没有新注册')} head={[tr('注册来源'), { text: tr('注册'), right: true }, { text: tr('开始使用'), right: true }, { text: tr('付费'), right: true }, { text: tr('多久开始使用'), right: true }, { text: tr('多久付费'), right: true }]}
            rows={d.bySource.map(x => [x.source, count(x.registered), tr('{0}（{1}）', count(x.activated), percent(x.activationRate)), tr('{0}（{1}）', count(x.paid), percent(x.paidRate)), x.medianHoursToFirstUse == null ? '—' : tr('{0} 小时', x.medianHoursToFirstUse), x.medianDaysToPay == null ? '—' : tr('{0} 天', x.medianDaysToPay)])} /></div>
        </>; }}</Loaded>
      </Section>
      <Section title={tr('注册后还在用的比例')} description={tr('同一批注册的人，过 1、7、30 天还在用的比例。')} actions={<><Segmented label={tr('分组')} value={gran} onChange={setGran} items={[['day', tr('按天')], ['week', tr('按周')]]} /><Csv path={`${rp}&format=csv`} name="retention.csv" /></>}>
        <Loaded state={r}>{d => <MiniTable label={tr('留存')} empty={tr('这段时间没有新注册')} head={[gran === 'day' ? tr('注册日期') : tr('注册周（周一）'), { text: tr('注册'), right: true }, { text: tr('当天使用'), right: true }, { text: tr('1 天后'), right: true }, { text: tr('7 天后'), right: true }, { text: tr('30 天后'), right: true }]}
          rows={d.cohorts.length ? [{ ...d.total, cohort: tr('合计') }, ...d.cohorts].map(c => [c.cohort, count(c.users), count(c.activeDay0), cell(c.d1), cell(c.d7), cell(c.d30)]) : []} />}</Loaded>
      </Section>
    </>
  );
}

// ---------- 用在哪里 ----------

const DIMS: [string, string][] = [['client', tr('客户端')], ['scene', tr('用途')], ['model', tr('模型')], ['plan', tr('套餐')]];
type Measure = 'consumedAmount' | 'tokens' | 'totalCostAmount' | 'requests';

function Mix({ qs }: { qs: string }) {
  const [by, setBy] = useState('client');
  const [split, setSplit] = useState('scene');
  const [measure, setMeasure] = useState<Measure>('consumedAmount');
  const sp = split === by ? '' : split;
  const path = `/platform/ops/breakdown?${qs}&by=${by}${sp ? `&split=${sp}` : ''}`;
  const state = useData<Breakdown>(`${path}&limit=300`);
  const flat = useData<Breakdown>(`/platform/ops/breakdown?${qs}&by=${by}&limit=50`);
  const val = (r: OpsMetrics) => (measure === 'tokens' ? r.inputTokens + r.outputTokens : (r[measure] as number));
  const fmtV = (v: number) => (measure === 'tokens' ? tok(v) : measure === 'requests' ? count(v) : moneyBrief(v));
  const byName = DIMS.find(d => d[0] === by)![1];
  const columns: Column<BRow>[] = [
    { key: 'name', header: byName, mobile: 'title', cell: r => tr(r.label) },
    { key: 'users', header: tr('用户'), align: 'right', cell: r => count(r.users) },
    { key: 'req', header: tr('请求'), align: 'right', cell: r => count(r.requests) },
    { key: 'ok', header: tr('成功率'), align: 'right', hideBelow: 'lg', cell: r => percent(r.successRate) },
    { key: 'tok', header: tr('输入 / 输出'), align: 'right', hideBelow: 'xl', cell: r => `${tok(r.inputTokens)} / ${tok(r.outputTokens)}` },
    { key: 'used', header: tr('消耗额度'), align: 'right', cell: r => <Money v={r.consumedAmount} /> },
    { key: 'share', header: tr('占比'), align: 'right', hideBelow: 'lg', cell: r => percent(r.share) },
    { key: 'cost', header: tr('成本'), align: 'right', cell: r => <Money v={r.totalCostAmount} /> },
    { key: 'profit', header: tr('利润'), align: 'right', cell: r => <Signed v={r.profitAmount} /> },
  ];
  return (
    <>
      <Section title={tr('消耗分布')} actions={<Csv path={`${path}&limit=500&format=csv`} name={`breakdown-${by}.csv`} />}>
        <div className="flex flex-wrap gap-2 mb-5">
          <FilterSelect label={tr('每行')} value={by} onChange={setBy} options={DIMS} />
          <FilterSelect label={tr('颜色')} value={sp} onChange={setSplit} options={[['', tr('不拆分')], ...DIMS.filter(d => d[0] !== by)]} />
          <FilterSelect label={tr('数值')} value={measure} onChange={v => setMeasure(v as Measure)} options={[['consumedAmount', tr('消耗额度')], ['totalCostAmount', tr('成本')], ['requests', tr('请求数')], ['tokens', tr('token 数')]]} />
        </div>
        <Loaded state={state}>{d => <StackBars rows={d.data} val={val} fmtV={fmtV} />}</Loaded>
      </Section>
      <Section flush title={tr('明细')}><DataTable label={tr('明细')} columns={columns} rows={flat.data?.data} rowKey={r => r.key} loading={flat.loading} error={flat.err} onRetry={flat.reload} empty={{ title: tr('这段时间没有用量') }} /></Section>
    </>
  );
}

function StackBars({ rows, val, fmtV }: { rows: BRow[]; val: (r: OpsMetrics) => number; fmtV: (v: number) => string }) {
  const segTotal = new Map<string, { label: string; v: number }>();
  for (const r of rows) { const k = r.splitKey ?? ''; const s = segTotal.get(k) ?? { label: r.splitLabel ?? '', v: 0 }; s.v += val(r); segTotal.set(k, s); }
  const segs = [...segTotal].sort((a, b) => b[1].v - a[1].v);
  const top = segs.slice(0, 5).map(s => s[0]), rest = segs.length > 5;
  const bars = new Map<string, { label: string; v: number[]; total: number }>();
  for (const r of rows) {
    const b = bars.get(r.key) ?? { label: tr(r.label), v: Array(6).fill(0) as number[], total: 0 };
    const i = top.indexOf(r.splitKey ?? ''); b.v[i < 0 ? 5 : i] += val(r); b.total += val(r); bars.set(r.key, b);
  }
  const list = [...bars.entries()].sort((a, b) => b[1].total - a[1].total).slice(0, 12), max = Math.max(1e-9, ...list.map(b => b[1].total));
  const names = [...top.map(k => tr(segTotal.get(k)!.label || '—')), ...(rest ? [tr('其他')] : [])];
  if (!list.length || max <= 1e-9) return <Banner tone="neutral">{tr('这段时间没有用量')}</Banner>;
  return (
    <>
      {names.length > 1 && <div className="flex flex-wrap gap-x-4 gap-y-1 mb-4 text-xs text-[var(--lx-text-2)]">{names.map((n, i) => <span key={n + i} className="inline-flex items-center gap-1.5"><i aria-hidden className="w-2.5 h-2.5 rounded-[3px]" style={{ background: segColor(i) }} />{n}</span>)}</div>}
      <ul className="flex flex-col gap-2.5">{list.map(([k, b]) => (
        <li key={k} className="grid grid-cols-[130px_minmax(0,1fr)_84px] max-sm:grid-cols-[1fr_auto] items-center gap-x-3 gap-y-1 text-[13px]">
          <span className="truncate" title={b.label}>{b.label}</span>
          <span className="h-5 flex gap-[2px] max-sm:order-3 max-sm:col-span-2">{b.v.map((v, i) => v > 0 && <span key={i} title={`${b.label} · ${names[i]}: ${fmtV(v)}`} className="h-full rounded-[3px] min-w-[2px] hover:opacity-80" style={{ width: `${(v / max) * 100}%`, background: segColor(i) }} />)}</span>
          <span className="text-right lx-num">{fmtV(b.total)}</span>
        </li>
      ))}</ul>
    </>
  );
}

// ---------- 回复质量 ----------

const THREAD: Record<string, string> = { running: tr('进行中'), idle: tr('空闲'), waiting: tr('等待'), resolved: tr('已完成') };

function QualityView({ qs }: { qs: string }) {
  const [by, setBy] = useState<'model' | 'scene' | 'client'>('model');
  const path = `/platform/ops/quality?${qs}&by=${by}`;
  const state = useData<Quality>(path);
  const columns: Column<QRow>[] = [
    { key: 'name', header: by === 'model' ? tr('模型') : by === 'scene' ? tr('用途') : tr('客户端'), mobile: 'title', cell: r => tr(r.label) },
    { key: 'ok', header: tr('成功率'), align: 'right', cell: r => <span className={r.successRate != null && r.successRate < 0.9 ? 'text-[var(--lx-danger-text)]' : ''}>{percent(r.successRate)}</span> },
    { key: 'req', header: tr('请求'), align: 'right', cell: r => count(r.requests) },
    { key: 'err', header: tr('出错'), align: 'right', cell: r => count(r.error) },
    { key: 'stop', header: tr('用户停止'), align: 'right', hideBelow: 'lg', cell: r => count(r.stopped) },
    { key: 'lim', header: tr('额度用完'), align: 'right', hideBelow: 'lg', cell: r => count(r.limited) },
    { key: 'p50', header: tr('一般耗时'), align: 'right', cell: r => ms(r.latencyP50Ms) },
    { key: 'p95', header: tr('最慢 5%'), align: 'right', cell: r => ms(r.latencyP95Ms) },
    { key: 'tool', header: tr('工具成功率'), align: 'right', hideBelow: 'xl', cell: r => (r.toolCalls ? <span title={tr('{0} 次调用', count(r.toolCalls))}>{percent(r.toolSuccessRate)}</span> : '—') },
  ];
  return (
    <>
      <Loaded state={state} lines={3}>{d => <StatRow>
        <StatTile label={tr('成功率')} value={percent(d.total.successRate)} sub={tr('{0} 次出错', count(d.total.error))} />
        <StatTile label={tr('一般耗时')} value={ms(d.total.latencyP50Ms)} sub={tr('最慢的 5% 超过 {0}', ms(d.total.latencyP95Ms))} />
        <StatTile label={tr('工具成功率')} value={percent(d.total.toolSuccessRate)} sub={tr('{0} 次调用', count(d.total.toolCalls))} />
        <StatTile label={tr('Code 会话完成率')} value={percent(d.code.completionRate)} sub={[tr('失败 {0}，中断 {1}', count(d.code.failed), count(d.code.interrupted)), ...Object.entries(d.threads).map(([k, v]) => tr('子任务{0} {1}', THREAD[k] ?? k, count(v)))].join(tr('，'))} />
      </StatRow>}</Loaded>
      <Section flush title={tr('明细')} actions={<><Segmented label={tr('分组')} value={by} onChange={setBy} items={[['model', tr('按模型')], ['scene', tr('按用途')], ['client', tr('按客户端')]]} /><Csv path={`${path}&format=csv`} name={`quality-${by}.csv`} /></>}>
        <DataTable label={tr('回复质量')} columns={columns} rows={state.data?.data} rowKey={r => r.key} loading={state.loading} error={state.err} onRetry={state.reload} empty={{ title: tr('这段时间没有请求') }} footer={tr('一般耗时是一半请求能在这个时间内完成。用户停止和额度用完不算出错。')} />
      </Section>
    </>
  );
}

// ---------- 用户画像 ----------

const DistTable = ({ title, rows }: { title: string; rows: Dist[] }) => (
  <SheetSection title={title}>
    {rows.length > 1 && <div aria-hidden className="h-2 flex gap-[2px] mb-3">{rows.map((r, i) => <span key={r.key} className="h-full rounded-[2px] min-w-[2px]" style={{ width: `${r.share * 100}%`, background: segColor(i) }} />)}</div>}
    <MiniTable label={title} empty={tr('这段时间没有用量')} head={[title, { text: tr('占比'), right: true }, { text: tr('请求'), right: true }, { text: tr('成功率'), right: true }, { text: 'token', right: true }, { text: tr('消耗额度'), right: true }, { text: tr('利润'), right: true }]}
      rows={rows.map((r, i) => [<span key="l" className="inline-flex items-center gap-2">{rows.length > 1 && <i aria-hidden className="w-2 h-2 rounded-full shrink-0" style={{ background: segColor(i) }} />}{tr(r.label)}</span>, percent(r.share), count(r.requests), percent(r.successRate), tok(r.inputTokens + r.outputTokens), <Money key="u" v={r.consumedAmount} />, <Signed key="p" v={r.profitAmount} />])} />
  </SheetSection>
);

export function CustomerProfileDrawer({ userId, qs, onClose }: { userId: string; qs: string; onClose: () => void }) {
  const state = useData<Profile>(`/platform/ops/users/${userId}/profile?${qs}`);
  const p = new URLSearchParams(qs), u = state.data?.user, st = u && USER_STATUS[u.status];
  return (
    <Sheet title={u?.email ?? tr('用户画像')} subtitle={u && tr('{0}，用量为 {1} 至 {2}', u.plan, p.get('from') ?? '', p.get('to') ?? '')} badge={st && <StatusBadge tone={st[0]}>{st[1]}</StatusBadge>} size="xl" onClose={onClose}>
      <Loaded state={state} lines={10}>{d => { const s = d.summary, l = d.lifecycle; return <>
        <StatRow>
          <StatTile label={tr('消耗额度')} value={moneyBrief(s.consumedAmount)} sub={tr('输入 {0}，输出 {1} token', tok(s.inputTokens), tok(s.outputTokens))} />
          <StatTile label={tr('成本')} value={moneyBrief(s.totalCostAmount)} sub={tr('收入 {0}', moneyBrief(s.revenueAmount))} />
          <StatTile label={tr('利润')} value={moneyBrief(s.profitAmount)} tone={s.profitAmount < 0 ? 'danger' : undefined} sub={tr('利润率 {0}', percent(s.profitMargin))} />
          <StatTile label={tr('请求')} value={count(s.requests)} sub={tr('成功率 {0}，额度用完 {1} 次', percent(s.successRate), count(s.limited))} />
        </StatRow>
        <SheetSection title={tr('来源与经历')}><KeyValue cols={2} items={[
          [tr('注册来源'), d.source.channel ? tr('{0}，{1}', tr(d.source.label), d.source.channel) : tr(d.source.label)], [tr('注册时间'), <When key="r" at={d.user.createdAt} />],
          !!d.source.inviteCode && [tr('邀请码'), d.source.inviteCode], !!d.source.inviterEmail && [tr('邀请人'), d.source.inviterEmail],
          [tr('第一次使用'), <When key="f" at={l.firstUseAt} />], [tr('最近使用'), <When key="a" at={l.lastActiveAt} />], [tr('用过的天数'), tr('{0} 天', count(l.activeDays))],
          [tr('累计付款'), l.paid ? moneyBrief(l.cashAmount) : tr('没有付过费')], !!l.firstPaidAt && [tr('第一次付费'), <When key="p" at={l.firstPaidAt} />], [tr('邀请的人'), l.invitees ? tr('{0} 人，{1} 人付费', count(l.invitees), count(l.inviteesPaid)) : tr('没有')],
        ]} /></SheetSection>
        <DistTable title={tr('客户端')} rows={d.clients} /><DistTable title={tr('用途')} rows={d.scenes} /><DistTable title={tr('模型')} rows={d.models} />
        <SheetSection title={tr('付费记录')}><MiniTable label={tr('付费记录')} empty={tr('没有付费记录')} head={[tr('时间'), tr('内容'), tr('批次'), { text: tr('面额'), right: true }, { text: tr('实收'), right: true }]}
          rows={d.payments.map(x => [<When key="t" at={x.at} />, x.type === 'credits' ? tr('积分码') : x.type === 'plan' ? tr('套餐码：{0}', x.plan) : x.type, x.batch || '—', x.type === 'credits' ? <Money key="f" v={x.faceAmount} /> : '—', x.paidAmount == null ? tr('没有填写') : <Money key="m" v={x.paidAmount} />])} /></SheetSection>
      </>; }}</Loaded>
    </Sheet>
  );
}
