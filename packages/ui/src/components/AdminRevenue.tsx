// 管理后台 → 收入与成本：收入、上游成本、利润、充值与未使用积分，趋势与排行。
import { tr } from '../i18n';
import { useState } from 'react';
import { useAdminNav, useSubPage } from '../lib/adminNav';
import { CostCoverageDialog } from './AdminCostCoverage';
import {
  Banner, count, DataTable, DateRange, KeyValue, Loaded, Money, moneyBrief, PageActions, percent, Section, Segmented, Sheet, StatRow, StatTile, Tabs, TextLink, useData, type Column,
} from './AdminUi';
import { TrendChart } from './AdminCharts';
import { Button } from './Button';

export type Metrics = {
  requests: number; consumedAmount: number; chargedFromBalanceAmount: number; matchedRequests: number; unmatchedRequests: number; matchRate: number | null;
  upstreamCostAmount: number; unmatchedEstimateAmount: number; totalCostAmount: number; grossMarginAmount: number; matchedConsumedAmount: number; matchedGrossMarginAmount: number;
  revenueAmount: number; profitAmount: number; profitMatchedOnlyAmount: number; profitMargin: number | null;
  unsupportedRequests?: number; supportedUnmatchedRequests?: number;
  inputTokens: number; freshInputTokens: number; outputTokens: number; cacheReadTokens: number; cacheWriteTokens: number;
};
type Ratio = { ratio: number; faceAmount: number; paidAmount: number; redemptions: number; redemptionsWithPaid: number; isDefault: boolean; note: string };
type Summary = Metrics & {
  from: string; to: string; currency: string; costBasis: string; ratio: Ratio;
  recharge: { paidAmount: number; creditsRedemptions: number; creditsFaceAmount: number; creditsPaidAmount: number; planRedemptions: number; planRedemptionsWithPaid: number; planPaidAmount: number; orders: { count: number; paidAmount: number; refundAmount: number } };
  issued: { totalAmount: number; redeemAmount: number; planGrantAmount: number; adminAdjustAmount: number };
  liability: { unusedBalanceAmount: number; unusedBalancePaidAmount: number; users: number };
};
type Series = { granularity: string; data: (Metrics & { period: string })[] };
type Row = Metrics & { key: string; label: string; rank: number; share: number };
type Breakdown = { groupBy: string; data: Row[] };

export const nf = (n: number) => n.toLocaleString('en-US');
export const pct = (v: number | null | undefined) => (v == null ? '—' : `${(v * 100).toFixed(v > 0 && v < 0.01 ? 2 : 1)}%`);
export const day = (d: Date) => `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`;
export const ago = (n: number) => { const d = new Date(); d.setDate(d.getDate() - n); return day(d); };

export type RangeValue = { from: string; to: string };
export const lastDays = (n: number): RangeValue => ({ from: ago(n - 1), to: day(new Date()) });
/** 时间范围：常用天数 + 自选日期。各分析页共用 */
export function RangePicker({ value, onChange, days = [7, 30, 90] }: { value: RangeValue; onChange: (v: RangeValue) => void; days?: readonly number[] }) {
  const on = days.find(n => { const r = lastDays(n); return r.from === value.from && r.to === value.to; });
  return (
    <div className="flex flex-wrap items-center gap-2">
      <Segmented label={tr('时间范围')} value={String(on ?? '')} onChange={v => onChange(lastDays(Number(v)))} items={days.map(n => [String(n), tr('近 {0} 天', n)] as const)} />
      <DateRange from={value.from} to={value.to} onChange={v => { if (v.from && v.to) onChange(v); }} />
    </div>
  );
}
export const Signed = ({ v }: { v: number }) => <span className={v < 0 ? 'text-[var(--lx-danger-text)]' : ''}><Money v={v} /></span>;

const GROUPS = [['channel', tr('按渠道')], ['model', tr('按模型')], ['user', tr('按用户')], ['plan', tr('按套餐')], ['line', tr('按线路')]] as const;
const GROUP_NAME: Record<string, string> = { channel: tr('渠道'), model: tr('模型'), user: tr('用户'), plan: tr('套餐'), line: tr('线路') };

export function RevenueAdmin() {
  const [range, setRange] = useState(lastDays(30));
  const [gran, setGran] = useState<'day' | 'month'>('day');
  const [by, setBy] = useSubPage(GROUPS.map(g => g[0]));
  const [help, setHelp] = useState(false);
  const [coverage, setCoverage] = useState(false);
  const nav = useAdminNav();
  const qs = `from=${range.from}&to=${range.to}`;
  const sum = useData<Summary>(`/platform/revenue/summary?${qs}`);
  const ser = useData<Series>(`/platform/revenue/series?${qs}&granularity=${gran}`);
  const bd = useData<Breakdown>(`/platform/revenue/breakdown?${qs}&groupBy=${by}&limit=20`);

  const columns: Column<Row>[] = [
    { key: 'name', header: GROUP_NAME[by], mobile: 'title', cell: r => <span className="block max-w-[260px] truncate" title={r.label}>{r.label}</span> },
    { key: 'rev', header: tr('收入'), align: 'right', cell: r => <Money v={r.revenueAmount} /> },
    { key: 'cost', header: tr('上游成本'), align: 'right', cell: r => <><Money v={r.totalCostAmount} />{r.unmatchedEstimateAmount > 0 && <div className="text-xs text-[var(--lx-text-2)]">{tr('估算 {0}', moneyBrief(r.unmatchedEstimateAmount))}</div>}</> },
    { key: 'profit', header: tr('利润'), align: 'right', cell: r => <Signed v={r.profitAmount} /> },
    { key: 'used', header: tr('消耗额度'), align: 'right', cell: r => <Money v={r.consumedAmount} /> },
    { key: 'share', header: tr('占比'), align: 'right', hideBelow: 'lg', cell: r => percent(r.share) },
    { key: 'req', header: tr('请求'), align: 'right', hideBelow: 'lg', cell: r => count(r.requests) },
    { key: 'match', header: tr('实际花费读取率'), align: 'right', hideBelow: 'xl', cell: r => percent(r.matchRate) },
  ];
  return (
    <>
      <PageActions><Button size="sm" onClick={() => setHelp(true)}>{tr('怎么算的')}</Button></PageActions>
      <RangePicker value={range} onChange={setRange} />
      <Loaded state={sum}>{s => (
        <>
          {s.costBasis === 'upstream' && <Banner tone="warning" title={tr('现在按上游实际花费扣费。')} action={<Button size="sm" onClick={() => nav.goto('settings/billing')}>{tr('去设置')}</Button>}>{tr('用户没有按模型标价付费，利润会明显偏低。')}</Banner>}
          <StatRow>
            <StatTile label={tr('利润')} value={moneyBrief(s.profitAmount)} tone={s.profitAmount < 0 ? 'danger' : undefined} sub={s.profitMargin == null ? tr('还没有收入') : tr('利润率 {0}', percent(s.profitMargin))} />
            <StatTile label={tr('收入')} value={moneyBrief(s.revenueAmount)} sub={s.ratio.isDefault ? tr('没有收款记录，暂按面额计算') : tr('消耗额度 × 实收比例 {0}', percent(s.ratio.ratio))} />
            <StatTile label={tr('上游成本')} value={moneyBrief(s.totalCostAmount)} sub={<>{tr('实际 {0}，估算 {1}', moneyBrief(s.upstreamCostAmount), moneyBrief(s.unmatchedEstimateAmount))}<br /><TextLink className="!text-xs" onClick={() => setCoverage(true)}>{tr('实际花费读取率 {0}', percent(s.matchRate))}</TextLink></>} />
            <StatTile label={tr('消耗额度')} value={moneyBrief(s.consumedAmount)} sub={tr('{0} 次请求，从积分扣 {1}', count(s.requests), moneyBrief(s.chargedFromBalanceAmount))} />
          </StatRow>
        </>
      )}</Loaded>
      <Section>
        <Loaded state={ser} lines={6}>{d => (
          <TrendChart label={tr('收入、成本与利润')} data={d.data} x="period" format={moneyBrief}
            series={[{ key: 'revenueAmount', label: tr('收入') }, { key: 'totalCostAmount', label: tr('上游成本') }, { key: 'profitAmount', label: tr('利润'), kind: 'line' }]}
            actions={<Segmented label={tr('统计粒度')} value={gran} onChange={setGran} items={[['day', tr('按天')], ['month', tr('按月')]]} />} />
        )}</Loaded>
      </Section>
      {sum.data && (
        <div className="grid lg:grid-cols-2 gap-5 items-start">
          <Section title={tr('收款')} description={tr('所选时间内付款的在线订单和兑换的码，已扣除退款。')}>
            <KeyValue items={[
              [tr('合计'), <b key="t"><Money v={sum.data.recharge.paidAmount} /></b>],
              [tr('在线订单'), tr('{0}（{1} 笔，已退 {2}）', moneyBrief(sum.data.recharge.orders.paidAmount), count(sum.data.recharge.orders.count), moneyBrief(sum.data.recharge.orders.refundAmount))],
              [tr('积分码'), tr('{0}（{1} 次，面额 {2}）', moneyBrief(sum.data.recharge.creditsPaidAmount), count(sum.data.recharge.creditsRedemptions), moneyBrief(sum.data.recharge.creditsFaceAmount))],
              [tr('套餐激活码'), tr('{0}（{1} 次）', moneyBrief(sum.data.recharge.planPaidAmount), count(sum.data.recharge.planRedemptions))],
            ]} />
            {sum.data.recharge.planRedemptions > sum.data.recharge.planRedemptionsWithPaid && <p className="text-xs text-[var(--lx-text-2)] mt-2">{tr('有 {0} 次兑换没有填写实际收款，未计入。', count(sum.data.recharge.planRedemptions - sum.data.recharge.planRedemptionsWithPaid))} <TextLink className="!text-xs" onClick={() => nav.goto('codes')}>{tr('去补填')}</TextLink></p>}
          </Section>
          <Section title={tr('用户积分')} description={tr('未使用的积分是平台还要兑现的服务。')}>
            <KeyValue items={[
              [tr('未使用（当前全部）'), <b key="u">{tr('{0}，{1} 个用户', moneyBrief(sum.data.liability.unusedBalanceAmount), count(sum.data.liability.users))}</b>],
              [tr('折合实收'), <Money key="p" v={sum.data.liability.unusedBalancePaidAmount} />],
              [tr('所选时间内发放'), <Money key="i" v={sum.data.issued.totalAmount} />],
              [tr('发放来源'), tr('兑换 {0}，套餐 {1}，管理员 {2}', moneyBrief(sum.data.issued.redeemAmount), moneyBrief(sum.data.issued.planGrantAmount), moneyBrief(sum.data.issued.adminAdjustAmount))],
            ]} />
          </Section>
        </div>
      )}
      <Section flush className="overflow-hidden">
        <Tabs label={tr('排行')} value={by} onChange={setBy} items={GROUPS.map(([id, label]) => ({ id, label }))} />
        <DataTable label={tr('排行')} columns={columns} rows={bd.data?.data} rowKey={r => r.key + r.label} loading={bd.loading} error={bd.err} onRetry={bd.reload} empty={{ title: tr('这段时间没有用量') }} footer={tr('按消耗额度排序，最多 20 条。日期按北京时间计算。')} />
      </Section>
      {coverage && <CostCoverageDialog onClose={() => setCoverage(false)} days={30} />}
      {help && <MethodSheet onClose={() => setHelp(false)} />}
    </>
  );
}

const METHOD: readonly (readonly [string, string])[] = [
  [tr('消耗额度'), tr('所有请求按模型标价计算的金额，包括对话、开放 API、标题、图片和语音。套餐额度内的用量也算。')],
  [tr('上游成本'), tr('优先用上游账单里的实际花费。还没读到，或渠道不支持读取时，用参考成本价乘以 token 估算；没有参考价就按平台标价，偏保守。')],
  [tr('实际花费读取率'), tr('已读到的请求 ÷ 支持读取的请求。不支持读取的渠道和 0 元记录不计入。')],
  [tr('收入'), tr('消耗额度 × 实收比例。实收比例 = 已兑换积分码的实际收款 ÷ 面额，例如 5 元卖 100 元积分就是 5%。套餐内的用量也按这个比例折算，是近似值。')],
  [tr('利润'), tr('收入 − 上游成本（含估算）。')],
  [tr('未使用积分'), tr('现在所有用户还没花的积分，不随时间范围变化。')],
];
const MethodSheet = ({ onClose }: { onClose: () => void }) => (
  <Sheet title={tr('这些数字怎么算')} onClose={onClose}>
    <dl className="flex flex-col gap-4 text-sm">{METHOD.map(([k, v]) => <div key={k}><dt className="font-medium">{k}</dt><dd className="text-[var(--lx-text-2)] leading-relaxed mt-0.5">{v}</dd></div>)}</dl>
  </Sheet>
);
