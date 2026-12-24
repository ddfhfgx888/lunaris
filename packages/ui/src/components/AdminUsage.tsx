// 管理后台 → 用量明细：按用户汇总（搜索 / 排序 / 分页 / 导出）、用户用量抽屉、按模型、渠道 × 模型。
// 口径同“收入与成本”：成本 = 上游实际花费 + 未读到部分的估算；利润率 = 利润 ÷ 收入（没有收入显示“—”）。渠道名与上游模型名只在管理端出现。
import { tr } from '../i18n';
import { useState } from 'react';
import { useAdminNav, useSubPage } from '../lib/adminNav';
import { lastDays, pct, RangePicker, Signed, type Metrics, type RangeValue } from './AdminRevenue';
import { tok } from './AdminOverview';
import { downloadCsv } from './AdminOps';
import {
  Banner, count, DataTable, FilterSelect, KeyValue, Loaded, MiniTable, Money, moneyBrief, PageActions, percent, Section, Segmented, Sheet, SheetSection, StatRow, StatTile, StatusBadge, Tabs, Toolbar, useData, useDebounced, When, type Column,
} from './AdminUi';
import { TrendChart } from './AdminCharts';
import { Button } from './Button';
import { CustomerProfileDrawer } from './AdminCustomerOps';

type Ratio = { ratio: number; isDefault: boolean; note: string };
type UserRow = Metrics & { userId: string; email: string; displayName: string; plan: string; rank: number; share: number };
type UsersResp = { page: number; pageSize: number; total: number; ratio: Ratio; totals: Metrics; data: UserRow[] };
type Item = Metrics & { channelId: string; channelName: string; upstreamModel: string; model: string; share: number };
type Recent = { id: number; createdAt: string; model: string; channelName: string; upstreamModel: string; inputTokens: number; outputTokens: number; cacheReadTokens: number; cacheWriteTokens: number; costAmount: number; upstreamCostAmount: number | null; status: string; source: string };
type Detail = {
  user: { id: string; email: string; displayName: string; status: string; plan: string }; total: Metrics; ratio: Ratio;
  items: Item[]; series: (Metrics & { period: string })[]; recent: Recent[];
};
type ModelRow = Metrics & { model: string; rank: number; share: number; channels: (Metrics & { channelName: string; channelId: string; upstreamModel: string; share: number })[] };
type MatrixResp = {
  channels: (Metrics & { channelId: string; channelName: string; otherModels?: Metrics })[]; models: { model: string; consumedAmount: number; share: number }[];
  cells: (Metrics & { channelId: string; model: string })[]; total: Metrics;
};

const Margin = ({ v }: { v: number | null }) => <span className={v != null && v < 0 ? 'text-[var(--lx-danger-text)]' : ''}>{percent(v)}</span>;
const Cost = ({ m }: { m: Metrics }) => <><Money v={m.totalCostAmount} />{m.unmatchedRequests > 0 && <div className="text-xs text-[var(--lx-text-2)]" title={tr('{0} 次请求还没读到上游实际花费，成本按估算', count(m.unmatchedRequests))}>{tr('估算 {0}', moneyBrief(m.unmatchedEstimateAmount))}</div>}</>;
const Tokens = ({ m }: { m: Metrics }) => (
  <span title={[tr('输入 {0}', count(m.freshInputTokens)), tr('缓存读 {0}', count(m.cacheReadTokens)), tr('缓存写 {0}', count(m.cacheWriteTokens)), tr('输出 {0}', count(m.outputTokens))].join('\n')}>{tok(m.inputTokens)} / {tok(m.outputTokens)}</span>
);
const note = (r?: Ratio) => r && tr('输入 / 输出为 token 数，输入含缓存。收入 = 消耗额度 × 实收比例 {0}{1}，利润 = 收入 − 成本。日期按北京时间。', pct(r.ratio), r.isDefault ? tr('（还没有收款记录，暂按面额）') : '');

export function UsageStatsAdmin() {
  const [view, setView] = useSubPage(['users', 'models', 'matrix'] as const);
  const [range, setRange] = useState(lastDays(30));
  return (
    <>
      <Tabs label={tr('用量明细')} value={view} onChange={setView} items={[{ id: 'users', label: tr('按用户') }, { id: 'models', label: tr('按模型') }, { id: 'matrix', label: tr('渠道 × 模型') }]} />
      <RangePicker value={range} onChange={setRange} days={[1, 7, 30, 90]} />
      {view === 'users' && <UsersView range={range} />}
      {view === 'models' && <ModelsView range={range} />}
      {view === 'matrix' && <MatrixView range={range} />}
    </>
  );
}

// ---------- 按用户 ----------

const SORTS: [string, string][] = [['consumed', tr('消耗额度')], ['cost', tr('成本')], ['profit', tr('利润')], ['margin', tr('利润率')], ['requests', tr('请求数')], ['input', tr('输入 token')], ['output', tr('输出 token')], ['email', tr('邮箱')]];

function UsersView({ range }: { range: RangeValue }) {
  const nav = useAdminNav();
  const [q, setQ] = useState(nav.location.params.user ?? '');
  const dq = useDebounced(q.trim());
  const [sort, setSort] = useState('consumed');
  const [order, setOrder] = useState<'asc' | 'desc'>('desc');
  const qs = `from=${range.from}&to=${range.to}`;
  const filter = `${qs}&sort=${sort}&order=${order}&q=${encodeURIComponent(dq)}`;
  const [paged, setPaged] = useState({ key: filter, page: 0 }); // 条件一变就回到第一页
  const page = paged.key === filter ? paged.page : 0;
  const [open, setOpen] = useState<UserRow | null>(null);
  const { data, err, loading, reload } = useData<UsersResp>(`/platform/revenue/users?${filter}&page=${page + 1}&pageSize=50`);
  const t = data?.totals;
  const columns: Column<UserRow>[] = [
    { key: 'user', header: tr('用户'), mobile: 'title', cell: r => <><span className="block max-w-[240px] truncate" title={r.email}>{r.email}</span>{r.displayName && <span className="block text-xs font-normal text-[var(--lx-text-2)] max-w-[240px] truncate">{r.displayName}</span>}</> },
    { key: 'plan', header: tr('套餐'), cell: r => r.plan },
    { key: 'req', header: tr('请求'), align: 'right', cell: r => count(r.requests) },
    { key: 'tok', header: tr('输入 / 输出'), align: 'right', hideBelow: 'lg', cell: r => <Tokens m={r} /> },
    { key: 'used', header: tr('消耗额度'), align: 'right', cell: r => <Money v={r.consumedAmount} /> },
    { key: 'cost', header: tr('成本'), align: 'right', cell: r => <Cost m={r} /> },
    { key: 'profit', header: tr('利润'), align: 'right', cell: r => <Signed v={r.profitAmount} /> },
    { key: 'margin', header: tr('利润率'), align: 'right', hideBelow: 'lg', cell: r => <Margin v={r.profitMargin} /> },
  ];
  return (
    <>
      <PageActions><Button size="sm" onClick={() => downloadCsv(`/platform/revenue/users/export.csv?${filter}`, `usage-${range.from}_${range.to}.csv`)}>{tr('导出 CSV')}</Button></PageActions>
      {t && <StatRow><StatTile label={tr('请求')} value={count(t.requests)} sub={tr('{0} 个用户', count(data!.total))} /><StatTile label={tr('消耗额度')} value={moneyBrief(t.consumedAmount)} sub={tr('输入 {0}，输出 {1} token', tok(t.inputTokens), tok(t.outputTokens))} /><StatTile label={tr('成本')} value={moneyBrief(t.totalCostAmount)} sub={t.unmatchedEstimateAmount > 0 ? tr('其中估算 {0}', moneyBrief(t.unmatchedEstimateAmount)) : undefined} /><StatTile label={tr('利润')} value={moneyBrief(t.profitAmount)} tone={t.profitAmount < 0 ? 'danger' : undefined} sub={tr('利润率 {0}', percent(t.profitMargin))} /></StatRow>}
      <Section flush>
        <Toolbar search={{ value: q, onChange: setQ, placeholder: tr('搜索邮箱或昵称') }} onReset={q ? () => setQ('') : undefined}>
          <FilterSelect label={tr('排序')} value={sort} onChange={v => { setSort(v); setOrder(v === 'email' ? 'asc' : 'desc'); }} options={SORTS} />
          <FilterSelect label={tr('顺序')} value={order} onChange={v => setOrder(v as 'asc' | 'desc')} options={sort === 'email' ? [['asc', 'A–Z'], ['desc', 'Z–A']] : [['desc', tr('从高到低')], ['asc', tr('从低到高')]]} />
        </Toolbar>
        <DataTable label={tr('按用户')} columns={columns} rows={data?.data} rowKey={r => r.userId} loading={loading} error={err} onRetry={reload} onRowClick={setOpen}
          empty={{ title: q ? tr('没有符合条件的用户') : tr('这段时间没有用量') }} paging={{ page, pageSize: 50, total: data?.total, onPage: p => setPaged({ key: filter, page: p }) }} footer={note(data?.ratio)} />
      </Section>
      {open && <UserSheet u={open} range={range} onClose={() => setOpen(null)} />}
    </>
  );
}

const REQ_STATUS: Record<string, readonly ['success' | 'danger' | 'neutral', string]> = { done: ['success', tr('完成')], error: ['danger', tr('出错')], stopped: ['neutral', tr('用户停止')] };

function UserSheet({ u, range, onClose }: { u: UserRow; range: RangeValue; onClose: () => void }) {
  const qs = `from=${range.from}&to=${range.to}`;
  const state = useData<Detail>(`/platform/revenue/users/${u.userId}/breakdown?${qs}&recent=20`);
  const [profile, setProfile] = useState(false);
  return (
    <Sheet title={u.email} subtitle={tr('{0}，{1} 至 {2}', u.plan, range.from, range.to)} size="xl" onClose={onClose} footer={<Button size="sm" onClick={() => setProfile(true)}>{tr('用户画像')}</Button>}>
      <Loaded state={state} lines={10}>{d => { const t = d.total; return <>
        <StatRow><StatTile label={tr('请求')} value={count(t.requests)} /><StatTile label={tr('消耗额度')} value={moneyBrief(t.consumedAmount)} /><StatTile label={tr('成本')} value={moneyBrief(t.totalCostAmount)} /><StatTile label={tr('利润')} value={moneyBrief(t.profitAmount)} tone={t.profitAmount < 0 ? 'danger' : undefined} sub={tr('利润率 {0}', percent(t.profitMargin))} /></StatRow>
        <TrendChart label={tr('每天用量')} data={d.series} x="period" format={moneyBrief} height={180} series={[{ key: 'consumedAmount', label: tr('消耗额度') }, { key: 'totalCostAmount', label: tr('成本') }, { key: 'profitAmount', label: tr('利润'), kind: 'line' }]} />
        <SheetSection title={tr('用了哪些模型')}>
          <MiniTable label={tr('用了哪些模型')} empty={tr('这段时间没有用量')} head={[tr('模型'), tr('渠道'), { text: tr('请求'), right: true }, { text: tr('输入 / 输出'), right: true }, { text: tr('消耗额度'), right: true }, { text: tr('成本'), right: true }, { text: tr('利润'), right: true }]}
            rows={d.items.map(r => [r.model, <span key="c">{r.channelName}{r.upstreamModel && r.upstreamModel !== r.model && <span className="block text-xs text-[var(--lx-text-2)] break-all">{r.upstreamModel}</span>}</span>, count(r.requests), <Tokens key="t" m={r} />, <Money key="u" v={r.consumedAmount} />, <Cost key="x" m={r} />, <Signed key="p" v={r.profitAmount} />])} />
        </SheetSection>
        {d.recent.length > 0 && <SheetSection title={tr('最近 {0} 次请求', d.recent.length)}>
          <MiniTable label={tr('最近的请求')} head={[tr('时间'), tr('模型'), tr('渠道'), { text: tr('输入 / 输出'), right: true }, { text: tr('消耗额度'), right: true }, { text: tr('成本'), right: true }, tr('状态')]}
            rows={d.recent.map(r => { const st = REQ_STATUS[r.status] ?? ['neutral', r.status]; return [<When key="w" at={r.createdAt} />, <span key="m">{r.model}{r.source && <span className="block text-xs text-[var(--lx-text-2)]">{r.source === 'agent' ? tr('代理') : 'API'}</span>}</span>, r.channelName || '—',
              <span key="t" title={tr('缓存读 {0}，缓存写 {1}', count(r.cacheReadTokens), count(r.cacheWriteTokens))}>{count(r.inputTokens)} / {count(r.outputTokens)}</span>, <Money key="u" v={r.costAmount} />, r.upstreamCostAmount == null ? <span key="x" className="text-[var(--lx-text-2)]">{tr('没读到')}</span> : <Money key="x" v={r.upstreamCostAmount} />, <StatusBadge key="s" tone={st[0]}>{st[1]}</StatusBadge>]; })} />
        </SheetSection>}
      </>; }}</Loaded>
      {profile && <CustomerProfileDrawer userId={u.userId} qs={qs} onClose={() => setProfile(false)} />}
    </Sheet>
  );
}

// ---------- 按模型 ----------

function ModelsView({ range }: { range: RangeValue }) {
  const [q, setQ] = useState('');
  const dq = useDebounced(q.trim());
  const [open, setOpen] = useState<ModelRow | null>(null);
  const { data, err, loading, reload } = useData<{ total: Metrics; data: ModelRow[]; ratio: Ratio }>(`/platform/revenue/models?from=${range.from}&to=${range.to}&q=${encodeURIComponent(dq)}`);
  const columns: Column<ModelRow>[] = [
    { key: 'model', header: tr('模型'), mobile: 'title', cell: r => <>{r.model}<div className="text-xs font-normal text-[var(--lx-text-2)]">{r.channels.length === 1 ? r.channels[0].channelName : tr('{0} 个渠道', r.channels.length)}</div></> },
    { key: 'req', header: tr('请求'), align: 'right', cell: r => count(r.requests) },
    { key: 'tok', header: tr('输入 / 输出'), align: 'right', hideBelow: 'lg', cell: r => <Tokens m={r} /> },
    { key: 'used', header: tr('消耗额度'), align: 'right', cell: r => <Money v={r.consumedAmount} /> },
    { key: 'share', header: tr('占比'), align: 'right', hideBelow: 'lg', cell: r => percent(r.share) },
    { key: 'cost', header: tr('成本'), align: 'right', cell: r => <Cost m={r} /> },
    { key: 'profit', header: tr('利润'), align: 'right', cell: r => <Signed v={r.profitAmount} /> },
    { key: 'margin', header: tr('利润率'), align: 'right', hideBelow: 'lg', cell: r => <Margin v={r.profitMargin} /> },
  ];
  return (
    <Section flush>
      <Toolbar search={{ value: q, onChange: setQ, placeholder: tr('搜索模型') }} />
      <DataTable label={tr('按模型')} columns={columns} rows={data?.data} rowKey={r => r.model} loading={loading} error={err} onRetry={reload} onRowClick={setOpen} empty={{ title: tr('这段时间没有用量') }} footer={note(data?.ratio)} />
      {open && <Sheet title={open.model} subtitle={tr('{0} 至 {1}', range.from, range.to)} size="lg" onClose={() => setOpen(null)}>
        <KeyValue cols={2} items={[[tr('输入（未命中缓存）'), count(open.freshInputTokens)], [tr('输出'), count(open.outputTokens)], [tr('缓存读'), count(open.cacheReadTokens)], [tr('缓存写'), count(open.cacheWriteTokens)]]} />
        <SheetSection title={tr('经过哪些渠道')}><MiniTable label={tr('经过哪些渠道')} head={[tr('渠道'), { text: tr('请求'), right: true }, { text: tr('占比'), right: true }, { text: tr('消耗额度'), right: true }, { text: tr('成本'), right: true }, { text: tr('利润'), right: true }]}
          rows={open.channels.map(c => [<span key="n">{c.channelName}{c.upstreamModel && <span className="block text-xs text-[var(--lx-text-2)] break-all">{c.upstreamModel}</span>}</span>, count(c.requests), percent(c.share), <Money key="u" v={c.consumedAmount} />, <Cost key="c" m={c} />, <Signed key="p" v={c.profitAmount} />])} /></SheetSection>
      </Sheet>}
    </Section>
  );
}

// ---------- 渠道 × 模型 ----------

function MatrixView({ range }: { range: RangeValue }) {
  const [metric, setMetric] = useState<'consumed' | 'profit' | 'margin'>('consumed');
  const state = useData<MatrixResp & { ratio: Ratio }>(`/platform/revenue/matrix?from=${range.from}&to=${range.to}&limit=20`);
  const show = (m?: Metrics) => {
    if (!m) return <span className="text-[var(--lx-text-2)]" aria-label={tr('没有用量')}>–</span>;
    return metric === 'consumed' ? <span title={tr('{0} 次请求', count(m.requests))}><Money v={m.consumedAmount} /></span> : metric === 'profit' ? <Signed v={m.profitAmount} /> : <Margin v={m.profitMargin} />;
  };
  return (
    <Section flush title={tr('每个渠道跑了哪些模型')} description={tr('列出消耗最高的 20 个模型，其余合并。底色越深，消耗越多。')} actions={<Segmented label={tr('显示')} value={metric} onChange={setMetric} items={[['consumed', tr('消耗额度')], ['profit', tr('利润')], ['margin', tr('利润率')]]} />}>
      <div className="px-5 max-md:px-4 pb-4"><Loaded state={state} lines={6}>{d => {
        if (!d.channels.length) return <Banner tone="neutral">{tr('这段时间没有用量')}</Banner>;
        const other = d.channels.some(c => c.otherModels), max = Math.max(1e-6, ...d.cells.map(c => c.consumedAmount));
        const th = 'px-2.5 h-9 text-xs font-medium text-[var(--lx-text-2)] text-right whitespace-nowrap', td = 'px-2.5 h-10 text-right lx-num whitespace-nowrap border-t border-[var(--lx-border)]', stick = 'sticky left-0 bg-[var(--lx-surface)] !text-left';
        return <div className="overflow-x-auto" tabIndex={0} role="region" aria-label={tr('渠道 × 模型')}><table className="text-[13px] border-separate border-spacing-0">
          <thead><tr><th scope="col" className={`${th} ${stick} !pl-0`}>{tr('渠道')}</th><th scope="col" className={th}>{tr('合计')}</th>{d.models.map(m => <th key={m.model} scope="col" className={th}><span className="inline-block max-w-[130px] truncate align-bottom" title={m.model}>{m.model}</span></th>)}{other && <th scope="col" className={th}>{tr('其他模型')}</th>}</tr></thead>
          <tbody>{d.channels.map(c => <tr key={c.channelId + c.channelName}><th scope="row" className={`${td} ${stick} !pl-0 font-medium`}>{c.channelName}</th><td className={`${td} font-medium`}>{show(c)}</td>
            {d.models.map(m => { const x = d.cells.find(y => y.channelId === c.channelId && y.model === m.model); return <td key={m.model} className={td} style={x && { background: `color-mix(in srgb, var(--lx-chart-1) ${Math.round((x.consumedAmount / max) * 30)}%, transparent)` }}>{show(x)}</td>; })}
            {other && <td className={td}>{show(c.otherModels)}</td>}</tr>)}</tbody>
        </table></div>;
      }}</Loaded></div>
    </Section>
  );
}
