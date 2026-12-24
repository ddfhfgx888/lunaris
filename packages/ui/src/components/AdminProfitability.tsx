// 管理后台 → 盈亏分析：每档套餐、每个用户“收到的钱”对比“实际模型成本”，找出亏损的套餐和用户。
import { tr } from '../i18n';
import { useState } from 'react';
import { useAdminNav } from '../lib/adminNav';
import { downloadCsv } from './AdminOps';
import { lastDays, RangePicker, Signed } from './AdminRevenue';
import {
  Banner, count, DataTable, FilterSelect, KeyValue, Loaded, Money, moneyBrief, PageActions, percent, Section, Sheet, StatRow, StatTile, StatusBadge, TextLink, Toolbar, useData, useDebounced, type Column, type Tone,
} from './AdminUi';
import { TrendChart } from './AdminCharts';
import { Button } from './Button';

type ProfitSummary = {
  paidPlanRevenueAmount: number; estimatedPlanRevenueAmount: number; topupRevenueAmount: number; totalRevenueAmount: number; listConsumedAmount: number; actualModelCostAmount: number;
  netProfitAmount: number; profitMargin: number | null; costRatio: number | null; activeUsers: number; payingUsers: number; lossUsers: number; healthyUsers: number; totalLossAmount: number; requests: number;
};
type PlanProfitRow = {
  planId: string; slug: string; name: string; tier: number; monthlyPriceAmount: number; priceSource: 'plan' | 'price_item' | 'free'; activeUsers: number; payingUsers: number; lossUsers: number;
  paidPlanAmount: number; estimatedPlanAmount: number; topupAmount: number; totalRevenueAmount: number; listConsumedAmount: number; actualCostAmount: number; netProfitAmount: number;
  profitMargin: number | null; costRatio: number | null; avgCostPerUserAmount: number; avgRevPerUserAmount: number; totalLossAmount: number; requests: number;
};
type UserProfitRow = {
  userId: string; email: string; displayName: string; planId: string; planName: string; planTier: number; planMonthlyPriceAmount: number; overlapDays: number;
  paidPlanAmount: number; estimatedPlanAmount: number; topupAmount: number; effectiveRevenueAmount: number; revenueSource: 'paid' | 'plan_ref' | 'mixed' | 'none';
  requests: number; listConsumedAmount: number; actualCostAmount: number; upstreamCostAmount: number; unmatchedEstAmount: number; matchRate: number | null;
  netProfitAmount: number; costRatio: number | null; profitMargin: number | null; isLoss: boolean; lossAmount: number;
};
type ProfitabilityResp = {
  from: string; to: string; currency: string; summary: ProfitSummary; plans: PlanProfitRow[];
  series: { date: string; requests: number; listConsumedAmount: number; actualCostAmount: number; revenueAmount: number; netProfitAmount: number }[];
  users: { total: number; page: number; pageSize: number; data: UserProfitRow[] };
};

const SOURCE: Record<UserProfitRow['revenueSource'], string> = { paid: tr('实际付款'), plan_ref: tr('按月价折算'), mixed: tr('折算加充值'), none: tr('没有收款') };
const SORTS: [string, string][] = [['loss', tr('亏损最多')], ['costRatio', tr('成本占比最高')], ['cost', tr('成本最高')], ['profit', tr('盈利最多')], ['revenue', tr('收入最高')], ['consumed', tr('消耗额度最高')]];
const PAGE = 30;

/** 成本占收入：超过 100% 是亏，80% 以上是接近亏损 */
function health(r: { costRatio: number | null }, cost: number, loss: boolean): readonly [Tone, string] {
  if (loss || (r.costRatio == null && cost > 0)) return ['danger', tr('亏损')];
  if ((r.costRatio ?? 0) >= 0.8) return ['warning', tr('接近亏损')];
  return ['success', tr('盈利')];
}
const Ratio = ({ v, cost }: { v: number | null; cost: number }) => <span className={(v ?? 0) > 1 || (v == null && cost > 0) ? 'text-[var(--lx-danger-text)]' : ''}>{v == null ? (cost > 0 ? tr('没有收入') : '—') : percent(v, 0)}</span>;

export function AdminProfitability({ onGotoPlans }: { onGotoPlans?: () => void }) {
  const nav = useAdminNav();
  const [range, setRange] = useState(lastDays(30));
  const [planId, setPlanId] = useState('');
  const [onlyLoss, setOnlyLoss] = useState('');
  const [sort, setSort] = useState('loss');
  const [q, setQ] = useState('');
  const dq = useDebounced(q.trim());
  const [open, setOpen] = useState<UserProfitRow | null>(null);
  const filter = new URLSearchParams(Object.entries({ from: range.from, to: range.to, sort, planId, onlyLoss, q: dq }).filter(([, v]) => v)).toString();
  const [paged, setPaged] = useState({ key: filter, page: 0 });
  const page = paged.key === filter ? paged.page : 0;
  const state = useData<ProfitabilityResp>(`/platform/revenue/profitability?${filter}&page=${page + 1}&pageSize=${PAGE}`);
  const unpriced = (state.data?.plans ?? []).filter(p => p.tier > 0 && p.monthlyPriceAmount <= 0 && p.activeUsers > 0);

  const planCols: Column<PlanProfitRow>[] = [
    { key: 'name', header: tr('套餐'), mobile: 'title', cell: p => <>{p.name}<div className="text-xs font-normal text-[var(--lx-text-2)]">{p.monthlyPriceAmount > 0 ? tr('{0} / 月，{1}', moneyBrief(p.monthlyPriceAmount), p.priceSource === 'price_item' ? tr('取自价目表') : tr('参考月价')) : tr('没有月价')}</div></> },
    { key: 'users', header: tr('活跃用户'), align: 'right', cell: p => <>{count(p.activeUsers)}{p.lossUsers > 0 && <div className="text-xs text-[var(--lx-danger-text)]">{tr('{0} 人亏损', count(p.lossUsers))}</div>}</> },
    { key: 'rev', header: tr('收入'), align: 'right', cell: p => <Money v={p.totalRevenueAmount} /> },
    { key: 'cost', header: tr('模型成本'), align: 'right', cell: p => <><Money v={p.actualCostAmount} /><div className="text-xs text-[var(--lx-text-2)]">{tr('人均 {0}', moneyBrief(p.avgCostPerUserAmount))}</div></> },
    { key: 'ratio', header: tr('成本占收入'), align: 'right', cell: p => <Ratio v={p.costRatio} cost={p.actualCostAmount} /> },
    { key: 'net', header: tr('盈亏'), align: 'right', cell: p => <Signed v={p.netProfitAmount} /> },
    { key: 'state', header: tr('状态'), mobile: 'badge', cell: p => { const h = health(p, p.actualCostAmount, p.netProfitAmount < 0); return p.requests ? <StatusBadge tone={h[0]}>{h[1]}</StatusBadge> : <span className="text-[var(--lx-text-2)]">{tr('没有用量')}</span>; } },
  ];
  const userCols: Column<UserProfitRow>[] = [
    { key: 'user', header: tr('用户'), mobile: 'title', cell: u => <span className="block max-w-[240px] truncate" title={u.email}>{u.email || u.userId.slice(0, 8)}</span> },
    { key: 'plan', header: tr('套餐'), cell: u => u.planName },
    { key: 'rev', header: tr('收入'), align: 'right', cell: u => <><Money v={u.effectiveRevenueAmount} /><div className="text-xs text-[var(--lx-text-2)]">{SOURCE[u.revenueSource]}</div></> },
    { key: 'cost', header: tr('模型成本'), align: 'right', cell: u => <><Money v={u.actualCostAmount} />{u.unmatchedEstAmount > 0 && <div className="text-xs text-[var(--lx-text-2)]">{tr('估算 {0}', moneyBrief(u.unmatchedEstAmount))}</div>}</> },
    { key: 'ratio', header: tr('成本占收入'), align: 'right', hideBelow: 'lg', cell: u => <Ratio v={u.costRatio} cost={u.actualCostAmount} /> },
    { key: 'net', header: tr('盈亏'), align: 'right', cell: u => <Signed v={u.netProfitAmount} /> },
    { key: 'state', header: tr('状态'), mobile: 'badge', cell: u => { const h = health(u, u.actualCostAmount, u.isLoss); return <StatusBadge tone={h[0]}>{h[1]}</StatusBadge>; } },
  ];
  return (
    <>
      <PageActions><Button size="sm" onClick={() => downloadCsv(`/platform/revenue/profitability/export.csv?${filter}`, `profitability-${range.from}_${range.to}.csv`)}>{tr('导出 CSV')}</Button></PageActions>
      <RangePicker value={range} onChange={setRange} />
      {unpriced.length > 0 && <Banner tone="warning" title={tr('{0} 没有月价。', unpriced.map(p => p.name).join(tr('、')))} action={onGotoPlans && <Button size="sm" onClick={onGotoPlans}>{tr('去填写')}</Button>}>{tr('没有付款记录的订阅会按 0 收入计算，看起来像在亏损。')}</Banner>}
      <Loaded state={state} lines={8}>{d => { const s = d.summary; return <>
        <StatRow>
          <StatTile label={tr('盈亏')} value={moneyBrief(s.netProfitAmount)} tone={s.netProfitAmount < 0 ? 'danger' : undefined} sub={tr('利润率 {0}', percent(s.profitMargin))} />
          <StatTile label={tr('收入')} value={moneyBrief(s.totalRevenueAmount)} sub={[tr('付款 {0}', moneyBrief(s.paidPlanRevenueAmount)), tr('按月价折算 {0}', moneyBrief(s.estimatedPlanRevenueAmount)), s.topupRevenueAmount > 0 && tr('充值 {0}', moneyBrief(s.topupRevenueAmount))].filter(Boolean).join(tr('，'))} />
          <StatTile label={tr('模型成本')} value={moneyBrief(s.actualModelCostAmount)} sub={tr('按标价消耗 {0}，{1} 次请求', moneyBrief(s.listConsumedAmount), count(s.requests))} />
          <StatTile label={tr('亏损用户')} value={count(s.lossUsers)} unit={tr('/ {0} 人活跃', count(s.activeUsers))} tone={s.lossUsers ? 'danger' : undefined} sub={s.lossUsers ? tr('合计亏 {0}', moneyBrief(s.totalLossAmount)) : tr('没有人亏损')} onClick={s.lossUsers ? () => { setOnlyLoss('1'); document.getElementById('profit-users')?.scrollIntoView({ block: 'start' }); } : undefined} />
        </StatRow>
        <Section><TrendChart label={tr('每天的收入和成本')} data={d.series} x="date" format={moneyBrief} series={[{ key: 'revenueAmount', label: tr('收入') }, { key: 'actualCostAmount', label: tr('模型成本') }, { key: 'netProfitAmount', label: tr('盈亏'), kind: 'line' }]} /></Section>
      </>; }}</Loaded>
      {state.data && <>
        <Section flush title={tr('按套餐')} description={tr('点一个套餐，下面只看它的用户。')}>
          <DataTable label={tr('按套餐')} columns={planCols} rows={state.data.plans} rowKey={p => p.planId || p.name} loading={state.loading} rowTone={p => (p.planId && p.planId === planId ? 'info' : undefined)} onRowClick={p => setPlanId(planId === p.planId ? '' : p.planId)} empty={{ title: tr('这段时间没有用量') }} />
        </Section>
        <div id="profit-users" className="scroll-mt-4"><Section flush title={tr('按用户')}>
          <Toolbar search={{ value: q, onChange: setQ, placeholder: tr('搜索邮箱、昵称或套餐') }} onReset={q || planId || onlyLoss ? () => { setQ(''); setPlanId(''); setOnlyLoss(''); } : undefined}>
            <FilterSelect label={tr('套餐')} value={planId} onChange={setPlanId} options={[['', tr('全部')], ...state.data.plans.filter(p => p.planId).map(p => [p.planId, p.name] as const)]} />
            <FilterSelect label={tr('状态')} value={onlyLoss} onChange={setOnlyLoss} options={[['', tr('全部')], ['1', tr('只看亏损')]]} />
            <FilterSelect label={tr('排序')} value={sort} onChange={setSort} options={SORTS} />
          </Toolbar>
          <DataTable label={tr('按用户')} columns={userCols} rows={state.data.users.data} rowKey={u => u.userId} loading={state.loading} onRowClick={setOpen} empty={{ title: onlyLoss ? tr('没有亏损的用户') : tr('没有符合条件的用户') }}
            paging={{ page, pageSize: PAGE, total: state.data.users.total, onPage: p => setPaged({ key: filter, page: p }) }} footer={tr('有付款记录的按实际付款计算，没有的按套餐月价折算到所选天数。日期按北京时间。')} />
        </Section></div>
      </>}
      {open && <Sheet title={open.email || open.userId.slice(0, 8)} subtitle={tr('{0} 至 {1}', range.from, range.to)} onClose={() => setOpen(null)} footer={<Button size="sm" onClick={() => nav.goto(`usage?user=${encodeURIComponent(open.email)}`)}>{tr('看用量明细')}</Button>}>
        <KeyValue items={[
          [tr('盈亏'), <b key="n"><Signed v={open.netProfitAmount} /></b>], [tr('套餐'), open.overlapDays > 0 ? tr('{0}，有效 {1} 天', open.planName, open.overlapDays) : open.planName],
          [tr('收入'), <Money key="r" v={open.effectiveRevenueAmount} />], [tr('其中付款'), <Money key="p" v={open.paidPlanAmount} />], [tr('其中按月价折算'), <Money key="e" v={open.estimatedPlanAmount} />], [tr('其中充值'), <Money key="t" v={open.topupAmount} />],
          [tr('模型成本'), <Money key="c" v={open.actualCostAmount} />], [tr('其中估算'), <Money key="u" v={open.unmatchedEstAmount} />], [tr('按标价消耗'), <Money key="l" v={open.listConsumedAmount} />], [tr('请求'), count(open.requests)],
        ]} />
        {open.isLoss && <p className="text-[13px] text-[var(--lx-text-2)] leading-relaxed">{tr('可以调低套餐限额、提高价格，或给这个用户换套餐。')} <TextLink onClick={() => nav.goto('plans')}>{tr('去套餐')}</TextLink></p>}
      </Sheet>}
    </>
  );
}
