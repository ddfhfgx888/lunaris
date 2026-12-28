// 管理后台 → 概览：先看有没有要处理的事，再看经营情况。
// 数据来自 GET /platform/revenue/overview（服务端缓存 30 秒）；订单待处理数来自订单列表的 total。
import { lang, tr } from '../i18n';
import { useCallback, useEffect, useState } from 'react';
import { Headphones, RefreshCw, ShieldAlert, Sparkles, Upload, Users } from 'lucide-react';
import { api } from '../lib/api';
import { CostCoverageDialog } from './AdminCostCoverage';
import type { Metrics } from './AdminRevenue';
import { nf } from './AdminRevenue';
import { Banner, compact, count, errText, KeyValue, Loaded, moneyBrief, PageActions, percent, Section, Segmented, StatRow, StatTile, TextLink, When } from './AdminUi';
import { RankList, TrendChart } from './AdminCharts';
import { Button } from './Button';

type P = Metrics & { from: string; to: string; activeUsers: number };
type TopRow = Metrics & { rank: number; share: number; email?: string; userId?: string; model?: string; channelName?: string; channelId?: string };
type Alert = { level: 'info' | 'warn' | 'danger'; code: string; title: string; detail: string; link: string; action?: string };
type Overview = {
  asOf: string; currency: string;
  ratio: { ratio: number; isDefault: boolean; note: string };
  periods: Record<Period, P>;
  series: { date: string; requests: number; consumedAmount: number; totalCostAmount: number; revenueAmount: number; profitAmount: number }[];
  top: { period: string; from: string; to: string; users: TopRow[]; models: TopRow[]; channels: TopRow[] };
  alerts: Alert[];
  users: { total: number; pending: number; new7d: number };
  failures24h: { requests: number; failed: number };
};
type Period = 'today' | '7d' | '30d';
const PERIODS = [['today', tr('今天')], ['7d', tr('近 7 天')], ['30d', tr('近 30 天')]] as const;

/** 需要人工处理的订单：站内订单与外部店铺订单各一项，分别链接到自己的列表 */
const ORDER_ATTENTION: readonly { path: string; to: string; level: Alert['level']; title: (n: string) => string; detail: string }[] = [
  { path: '/platform/payments/orders?review=true&limit=1', to: 'payments/orders?review=true', level: 'danger', title: n => tr('{0} 笔订单需要处理', n), detail: tr('例如已收款但没有发放、退款结果不明。') },
  { path: '/platform/integrations/orders?review=true&pageSize=1', to: 'integrations/orders?review=true', level: 'danger', title: n => tr('{0} 笔外部店铺订单需要处理', n), detail: tr('付款与商品配置对不上，或发放时出了问题。') },
];

export const tok = (n: number | null | undefined) => {
  if (n == null) return '—';
  const a = Math.abs(n);
  if (a >= 1e9) return `${(n / 1e9).toFixed(2)}B`;
  if (a >= 1e6) return `${(n / 1e6).toFixed(2)}M`;
  if (a >= 1e4) return `${(n / 1e3).toFixed(1)}K`;
  return nf(n);
};

/** 服务端的提示只有中文；按代码换成前端文案（可翻译），认不出的原样显示 */
function alertText(a: Alert, d: Overview): { title: string; detail: string } {
  const w = d.periods['7d'];
  switch (a.code) {
    case 'unmatched_high': return { title: tr('部分请求没读到上游实际花费'), detail: tr('近 7 天有 {0} 次请求用估算成本，利润可能不准。', count(w.supportedUnmatchedRequests ?? w.unmatchedRequests)) };
    case 'cost_unsupported': return { title: tr('有渠道不支持读取实际花费'), detail: tr('这些渠道的成本按参考价估算。') };
    case 'profit_negative': return { title: tr('近 7 天亏损 {0}', moneyBrief(Math.abs(w.profitAmount))), detail: tr('收入低于上游成本，可以按渠道和模型查看亏在哪里。') };
    case 'ratio_default': return { title: tr('收入还不准确'), detail: tr('没有填写过实际收款的积分码，收入暂按面额计算。可以在兑换码里补填。') };
    case 'unpriced_models': return { title: tr('有已启用的模型没定价'), detail: tr('单价为 0，用户使用不会扣费。') };
    case 'failure_rate_high': return { title: tr('近 24 小时失败率偏高：{0}', percent(d.failures24h.failed / Math.max(1, d.failures24h.requests))), detail: tr('{0} 次请求中有 {1} 次失败。', count(d.failures24h.requests), count(d.failures24h.failed)) };
    case 'channel_balance_low': {
      const name = /「(.+?)」/.exec(a.title)?.[1] ?? '';
      return { title: a.level === 'danger' ? tr('渠道“{0}”的上游余额已用完', name) : tr('渠道“{0}”的上游余额不多了', name), detail: lang === 'zh-CN' ? a.detail : tr('请尽快充值，否则使用这个渠道的请求会失败。') };
    }
    default: return a;
  }
}

function useOrderAttention() {
  const [rows, setRows] = useState<{ to: string; total: number }[]>([]);
  const [failed, setFailed] = useState(false);
  const load = useCallback(() => {
    Promise.all(ORDER_ATTENTION.map(o => api<{ total: number }>(o.path).then(r => ({ to: o.to, total: r.total }))))
      .then(r => { setRows(r); setFailed(false); }).catch(() => setFailed(true));
  }, []);
  useEffect(load, [load]);
  return { rows, failed, load };
}

export function OverviewAdmin({ goto }: { goto: (tab: string) => void }) {
  const [period, setPeriod] = useState<Period>('7d');
  const [d, setD] = useState<Overview | null>(null);
  const [err, setErr] = useState('');
  const [busy, setBusy] = useState(false);
  const [coverage, setCoverage] = useState(false);
  const orders = useOrderAttention();
  const load = useCallback((fresh = false) => {
    setBusy(true);
    api<Overview>(`/platform/revenue/overview?top=${period}${fresh ? '&fresh=1' : ''}`).then(x => { setD(x); setErr(''); })
      .catch(e => setErr(errText(e, tr('加载失败')))).finally(() => setBusy(false));
  }, [period]);
  useEffect(() => load(), [load]);

  return (
    <>
      <PageActions>
        <TextLink onClick={()=>goto('operator')}>{tr('次属运营')}</TextLink>
        {d && <span className="text-xs text-[var(--lx-text-2)] mr-1">{tr('更新于 ').trim()} <When at={d.asOf} /></span>}
        <Button size="sm" onClick={() => { load(true); orders.load(); }} disabled={busy}><RefreshCw size={14} className={busy ? 'animate-spin' : ''} />{tr('刷新')}</Button>
      </PageActions>
      <Loaded state={{ data: d, err, reload: () => load(true) }} lines={10}>{d => {
        const p = d.periods[period];
        const items: { key: string; level: Alert['level']; title: string; detail: string; go: () => void; text: string }[] = [
          ...ORDER_ATTENTION.flatMap(o => { const n = orders.rows.find(r => r.to === o.to)?.total ?? 0; return n ? [{ key: o.to, level: o.level, title: o.title(count(n)), detail: o.detail, go: () => goto(o.to), text: tr('查看订单') }] : []; }),
          ...(d.users.pending ? [{ key: 'pending', level: 'warn' as const, title: tr('{0} 个用户等待审核', count(d.users.pending)), detail: tr('通过后他们才能开始使用。'), go: () => goto('review'), text: tr('去审核') }] : []),
          ...d.alerts.map((a, i) => ({ key: a.code + i, level: a.level, ...alertText(a, d), go: () => (a.action === 'cost-coverage' ? setCoverage(true) : goto(a.link)), text: tr('查看') })),
        ].sort((a, b) => 'dwi'.indexOf(a.level[0]) - 'dwi'.indexOf(b.level[0]));
        const urgent = items.filter(i => i.level !== 'info'), notes = items.filter(i => i.level === 'info');
        const fail = d.failures24h.requests ? d.failures24h.failed / d.failures24h.requests : null;
        return (
          <>
            <section aria-label={tr('快捷工作台')} className="grid grid-cols-2 sm:grid-cols-3 lg:grid-cols-5 gap-2.5">
              {([
                [tr('风控与权限值'), tr('查看与调整用户分值'), <ShieldAlert key="p" size={16} className="text-[var(--lx-accent)]" />, () => goto('protection')],
                [tr('独立客服工作台'), tr('进入 /app/support-desk'), <Headphones key="s" size={16} className="text-[var(--lx-link)]" />, () => window.open('/app/support-desk', '_blank')],
                [tr('用户管理'), tr('套餐、额度与账号'), <Users key="u" size={16} className="text-[var(--lx-success)]" />, () => goto('users')],
                [tr('次属 AI 运营'), tr('自主运营策略与记录'), <Sparkles key="o" size={16} className="text-[var(--lx-warning)]" />, () => goto('operator')],
                [tr('客户端版本'), tr('三端更新与发布'), <Upload key="r" size={16} className="text-[var(--lx-text-2)]" />, () => goto('releases')],
              ] as const).map(([label, desc, icon, onClick]) => (
                <button
                  key={label}
                  type="button"
                  onClick={onClick}
                  className="group text-left rounded-xl border border-[var(--lx-border)] bg-[var(--lx-surface)] px-3.5 py-3 hover:border-[var(--lx-border-strong)] hover:bg-[var(--lx-hover)] transition-all shadow-[0_1px_2px_rgba(0,0,0,0.03)]"
                >
                  <div className="flex items-center gap-2 text-[13.5px] font-semibold">
                    {icon}
                    <span className="truncate">{label}</span>
                  </div>
                  <div className="text-xs text-[var(--lx-text-2)] mt-1 truncate">{desc}</div>
                </button>
              ))}
            </section>

            <section aria-label={tr('需要处理')} className="flex flex-col gap-2">
              {urgent.length === 0 && <Banner tone="success" title={tr('没有需要处理的问题。')}>{fail != null && tr('近 24 小时 {0} 次请求，失败率 {1}。', count(d.failures24h.requests), percent(fail))}</Banner>}
              {urgent.map(i => <Banner key={i.key} tone={i.level === 'danger' ? 'danger' : 'warning'} title={i.title} action={<Button size="sm" onClick={i.go}>{i.text}</Button>}>{i.detail}</Banner>)}
              {orders.failed && <Banner tone="neutral" title={tr('没能读取待处理订单数。')} action={<TextLink onClick={orders.load}>{tr('重试')}</TextLink>} />}
            </section>

            <div className="flex flex-wrap items-center justify-between gap-3">
              <Segmented label={tr('时间范围')} value={period} onChange={setPeriod} items={PERIODS} />
              <span className="text-xs text-[var(--lx-text-2)] lx-num">{p.from === p.to ? p.from : `${p.from} – ${p.to}`}{tr('（北京时间）')}</span>
            </div>
            <StatRow cols={5}>
              <StatTile label={tr('利润')} value={moneyBrief(p.profitAmount)} tone={p.profitAmount < 0 ? 'danger' : undefined} sub={p.profitMargin == null ? tr('还没有收入') : tr('利润率 {0}', percent(p.profitMargin))} onClick={() => goto('profitability')} />
              <StatTile label={tr('收入')} value={moneyBrief(p.revenueAmount)} sub={d.ratio.isDefault ? tr('暂按面额计算') : tr('按实收比例 {0} 折算', percent(d.ratio.ratio))} onClick={() => goto('revenue')} />
              <StatTile label={tr('上游成本')} value={moneyBrief(p.totalCostAmount)} sub={p.unmatchedEstimateAmount > 0 ? tr('其中 {0} 是估算', moneyBrief(p.unmatchedEstimateAmount)) : tr('全部来自上游账单')} onClick={() => setCoverage(true)} />
              <StatTile label={tr('活跃用户')} value={count(p.activeUsers)} unit={tr('人')} sub={tr('共 {0} 人，近 7 天新增 {1}', count(d.users.total), count(d.users.new7d))} onClick={() => goto('users')} />
              <StatTile label={tr('请求')} value={count(p.requests)} unit={tr('次')} sub={fail == null ? tr('近 24 小时没有请求') : tr('近 24 小时失败 {0}', percent(fail))} tone={undefined} onClick={() => goto('usage')} />
            </StatRow>

            <div className="grid xl:grid-cols-[minmax(0,1.6fr)_minmax(0,1fr)] gap-5">
              <Section><TrendChart label={tr('近 30 天收入、成本与利润')} data={d.series} x="date" format={moneyBrief}
                series={[{ key: 'revenueAmount', label: tr('收入') }, { key: 'totalCostAmount', label: tr('上游成本') }, { key: 'profitAmount', label: tr('利润'), kind: 'line' }]} /></Section>
              <Section><TrendChart label={tr('近 30 天请求')} data={d.series} x="date" series={[{ key: 'requests', label: tr('请求') }]} format={v => tr('{0} 次', count(v))} axisFormat={v => compact(v)} /></Section>
            </div>

            <div className="grid lg:grid-cols-3 gap-5">
              {([[tr('用量最多的用户'), d.top.users, (r: TopRow) => r.email, 'usage'], [tr('用量最多的模型'), d.top.models, (r: TopRow) => r.model, 'usage/models'], [tr('用量最多的渠道'), d.top.channels, (r: TopRow) => r.channelName, 'revenue']] as const).map(([title, rows, name, link]) => (
                <Section key={title} title={title} actions={<TextLink onClick={() => goto(link)}>{tr('全部')}</TextLink>}>
                  <RankList format={moneyBrief} empty={tr('这段时间没有用量')} items={rows.map(r => ({ id: String(r.rank), label: name(r) ?? '—', value: r.consumedAmount, note: <span className={r.profitAmount < 0 ? 'text-[var(--lx-danger-text)]' : ''}>{tr('利润 {0}', moneyBrief(r.profitAmount))}</span> }))} />
                </Section>
              ))}
            </div>

            <Section title={tr('用量构成')} description={tr('消耗额度按模型标价计算；差价 = 消耗额度 − 上游成本。')}>
              <KeyValue cols={2} items={[
                [tr('消耗额度'), moneyBrief(p.consumedAmount)], [tr('其中从积分扣除'), moneyBrief(p.chargedFromBalanceAmount)],
                [tr('差价'), <span key="g" className={p.grossMarginAmount < 0 ? 'text-[var(--lx-danger-text)]' : ''}>{moneyBrief(p.grossMarginAmount)}</span>], [tr('实际花费读取率'), <TextLink key="m" onClick={() => setCoverage(true)}>{percent(p.matchRate)}</TextLink>],
                [tr('输入 token'), <span key="i" title={count(p.inputTokens)}>{tok(p.inputTokens)}</span>], [tr('输出 token'), <span key="o" title={count(p.outputTokens)}>{tok(p.outputTokens)}</span>],
                [tr('缓存读取 token'), <span key="r" title={count(p.cacheReadTokens)}>{tok(p.cacheReadTokens)}{p.inputTokens > 0 && tr('（占输入 {0}）', percent(p.cacheReadTokens / p.inputTokens))}</span>], [tr('缓存写入 token'), <span key="w" title={count(p.cacheWriteTokens)}>{tok(p.cacheWriteTokens)}</span>],
              ]} />
            </Section>
            {notes.map(i => <Banner key={i.key} tone="neutral" title={i.title} action={<TextLink onClick={i.go}>{i.text}</TextLink>}>{i.detail}</Banner>)}
            {coverage && <CostCoverageDialog onClose={() => setCoverage(false)} days={period === 'today' ? 1 : period === '7d' ? 7 : 30} />}
          </>
        );
      }}</Loaded>
    </>
  );
}
