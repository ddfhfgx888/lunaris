// 管理后台 → 订单与支付：订单、价目表、支付渠道（易支付）、购买须知与下单限制。
// 商户密钥只写不读：输入框留空 = 不修改，保存后只显示“已设置”。所有写操作后端都会写审计。
import { locale, tr } from '../i18n';
import { useState, type ReactNode } from 'react';
import { ArrowDown, ArrowUp, Plus } from 'lucide-react';
import { api } from '../lib/api';
import { currencySymbol, money } from '../lib/money';
import { useAdminNav, useSubPage } from '../lib/adminNav';
import {
  Banner, CheckRow, confirmAction, Copyable, count, DangerRow, DangerZone, DataTable, DateRange, EmptyState, errText, Field, FieldGrid, FilterSelect, FormSection, KeyValue, Loaded, NumberInput, PageActions, RowMenu, runAction, SaveBar, Section, Select,
  Sheet, SheetSection, Skeleton, StatusBadge, Tabs, Tag, TextArea, TextInput, TextLink, Timeline, Toolbar, useData, useDebounced, useDraft, When, type Column, type Option, type Tone,
} from './AdminUi';
import { showToast } from '../lib/copy';
import { canRefund, OrderAlerts, RefundDialog, RefundHistory } from './AdminRefund';
import { Button } from './Button';
import { IconButton } from './ui';

export const ORDER_STATUS: Record<string, string> = { pending: tr('待支付'), paid: tr('已支付'), closed: tr('已关闭'), refunding: tr('退款中'), refunded: tr('已退款'), failed: tr('已收款，未发放') };
export const ITEM_KIND: Record<string, string> = { plan_subscription: tr('套餐'), credits_pack: tr('积分包'), reset_card: tr('重置卡') };
const ORDER_KIND: Record<string, string> = { ...ITEM_KIND, team_plan: tr('团队套餐') };
const ORDER_ACTION: Record<string, string> = { new: tr('开通'), renew: tr('续费'), add_seats: tr('增加席位') };
export const PAY_METHOD: Record<string, string> = { alipay: tr('支付宝'), wxpay: tr('微信支付') };
const STATUS_TONE: Record<string, Tone> = { pending: 'info', paid: 'success', closed: 'neutral', refunding: 'warning', refunded: 'neutral', failed: 'danger' };
const yuan = (s?: string | number | null) => (s == null || s === '' ? '—' : `¥${(typeof s === 'number' ? s / 100 : Number(s)).toLocaleString(locale, { minimumFractionDigits: 2, maximumFractionDigits: 2 })}`);
const all = (m: Record<string, string>): Option[] => [['', tr('全部')], ...Object.entries(m)];

export function PaymentsAdmin() {
  const [sub, setSub] = useSubPage(['orders', 'items', 'channels', 'settings'] as const);
  return (
    <>
      <Tabs label={tr('订单与支付')} value={sub} onChange={setSub} items={[{ id: 'orders', label: tr('订单') }, { id: 'items', label: tr('价目表') }, { id: 'channels', label: tr('支付渠道') }, { id: 'settings', label: tr('购买须知与限制') }]} />
      {sub === 'orders' && <OrdersAdmin />}
      {sub === 'items' && <ItemsAdmin />}
      {sub === 'channels' && <ChannelsAdmin />}
      {sub === 'settings' && <PaySettingsAdmin />}
    </>
  );
}

// ---------- 订单 ----------

const PAGE = 50;

function OrdersAdmin() {
  const nav = useAdminNav();
  const [f, setF] = useState({ status: nav.location.params.status ?? '', method: '', kind: '', from: '', to: '', todo: nav.location.params.review === 'true' ? 'review' : nav.location.params.refund === 'partial' ? 'partial' : '' });
  const [q, setQ] = useState(nav.location.params.q ?? '');
  const dq = useDebounced(q.trim());
  const [page, setPage] = useState(0);
  const upd = (p: Partial<typeof f>) => { setF(x => ({ ...x, ...p })); setPage(0); };
  const qs = new URLSearchParams(Object.entries({ status: f.status, method: f.method, kind: f.kind, from: f.from, to: f.to, review: f.todo === 'review' ? 'true' : '', refund: f.todo === 'partial' ? 'partial' : '', q: dq, limit: String(PAGE), offset: String(page * PAGE) }).filter(([, v]) => v !== '')).toString();
  const { data, err, loading, reload } = useData<{ data: any[]; total: number; netPaid: string }>(`/platform/payments/orders?${qs}`);
  const [open, setOpen] = useState<string | null>(null);
  const filtered = !!q || Object.values(f).some(Boolean);
  const columns: Column<any>[] = [
    { key: 'item', header: tr('商品'), mobile: 'title', cell: o => <>{o.itemName}<div className="text-xs font-normal text-[var(--lx-text-2)] font-mono">{o.outTradeNo}</div></> },
    { key: 'user', header: tr('用户'), cell: o => o.userEmail || '—' },
    { key: 'kind', header: tr('类型'), hideBelow: 'xl', cell: o => ORDER_KIND[o.kind] ?? o.kind },
    { key: 'amount', header: tr('金额'), align: 'right', cell: o => <>{yuan(o.amount)}{o.refundCents > 0 && <div className="text-xs text-[var(--lx-text-2)]">{tr('已退 {0}', yuan(o.refundCents))}</div>}</> },
    { key: 'method', header: tr('支付方式'), hideBelow: 'lg', cell: o => PAY_METHOD[o.method] ?? o.method },
    { key: 'status', header: tr('状态'), mobile: 'badge', cell: o => <OrderStatus o={o} /> },
    { key: 'created', header: tr('下单时间'), cell: o => <When at={o.createdAt} /> },
    { key: 'paid', header: tr('付款时间'), hideBelow: 'xl', cell: o => <When at={o.paidAt} /> },
  ];
  return (
    <>
      <Section flush>
        <Toolbar search={{ value: q, onChange: v => { setQ(v); setPage(0); }, placeholder: tr('搜索订单号或邮箱') }} onReset={filtered ? () => { setQ(''); upd({ status: '', method: '', kind: '', from: '', to: '', todo: '' }); } : undefined}
          summary={data && tr('{0} 笔订单，扣除退款后实收 {1}', count(data.total), yuan(data.netPaid))}>
          <FilterSelect label={tr('处理')} value={f.todo} onChange={todo => upd({ todo })} options={[['', tr('全部')], ['review', tr('需要处理')], ['partial', tr('部分退款')]]} />
          <FilterSelect label={tr('状态')} value={f.status} onChange={status => upd({ status })} options={all(ORDER_STATUS)} />
          <FilterSelect label={tr('类型')} value={f.kind} onChange={kind => upd({ kind })} options={all(ORDER_KIND)} />
          <FilterSelect label={tr('支付方式')} value={f.method} onChange={method => upd({ method })} options={all(PAY_METHOD)} />
          <DateRange from={f.from} to={f.to} onChange={upd} />
        </Toolbar>
        <DataTable label={tr('订单')} columns={columns} rows={data?.data} rowKey={o => o.id} loading={loading} error={err} onRetry={reload} onRowClick={o => setOpen(o.id)}
          rowTone={o => (o.status === 'failed' ? 'danger' : o.reviewReason || o.refundUnconfirmed || o.status === 'refunding' ? 'warning' : undefined)}
          empty={filtered ? { title: tr('没有符合条件的订单') } : { title: tr('还没有订单'), hint: tr('用户在购买页下单后会显示在这里。') }}
          paging={{ page, pageSize: PAGE, total: data?.total, onPage: setPage }} />
      </Section>
      {open && <OrderDetail key={open} id={open} onClose={() => setOpen(null)} onChanged={reload} />}
    </>
  );
}

const OrderStatus = ({ o }: { o: any }) => (
  <span className="inline-flex flex-wrap items-center gap-1.5"><StatusBadge tone={STATUS_TONE[o.status]}>{o.refundUnconfirmed ? tr('退款待核对') : ORDER_STATUS[o.status] ?? o.status}</StatusBadge>{o.refundState === 'partial' && <Tag>{tr('部分退款')}</Tag>}{o.reviewReason && <Tag title={o.reviewReason}>{tr('需要处理')}</Tag>}{o.late && <Tag title={tr('订单关闭或过期后才收到付款')}>{tr('迟到付款')}</Tag>}</span>
);

const EV_SOURCE: Record<string, string> = { create: tr('下单'), notify: tr('网关回调'), query: tr('手动查单'), reconcile: tr('自动对账'), admin: tr('管理员'), refund: tr('退款') };
const EV_RESULT: Record<string, [string, Tone]> = {
  created: [tr('已向网关下单'), 'neutral'], create_failed: [tr('网关下单失败'), 'danger'], applied: [tr('已收款并发放'), 'success'], late_paid: [tr('迟到付款，已发放'), 'warning'],
  fulfill_failed: [tr('已收款，发放失败'), 'danger'], fulfilled: [tr('已补发'), 'success'], duplicate: [tr('重复通知，已忽略'), 'neutral'], not_paid: [tr('网关显示未支付'), 'neutral'], query_error: [tr('查单失败'), 'warning'],
  query_unconfirmed: [tr('查单没有确认付款'), 'warning'], status_ignored: [tr('通知不是付款成功，已忽略'), 'neutral'], amount_mismatch: [tr('金额不一致，没有发放'), 'danger'], trade_conflict: [tr('可能重复付款，请核对'), 'danger'],
  bad_sign: [tr('签名错误，已拒绝'), 'danger'], ip_denied: [tr('来源 IP 不在白名单，已拒绝'), 'danger'], pid_mismatch: [tr('商户号不一致，已拒绝'), 'danger'], unknown_channel: [tr('找不到支付渠道'), 'danger'], unknown_order: [tr('找不到订单'), 'danger'],
  refunded: [tr('已退款'), 'success'], refund_failed: [tr('网关拒绝退款'), 'danger'], refund_unconfirmed: [tr('退款结果不明'), 'warning'], refund_canceled: [tr('已取消退款'), 'neutral'], reviewed: [tr('已标记为处理完'), 'neutral'],
};

function OrderDetail({ id, onClose, onChanged }: { id: string; onClose: () => void; onChanged: () => void }) {
  const state = useData<any>(`/platform/payments/orders/${id}`);
  const o = state.data;
  const [msg, setMsg] = useState<{ tone: Tone; text: string } | null>(null);
  const [busy, setBusy] = useState(false);
  const [refund, setRefund] = useState(false);
  const act = async (fn: () => Promise<any>, ok: (r: any) => string) => {
    setBusy(true); setMsg(null);
    let good = true;
    try { setMsg({ tone: 'success', text: ok(await fn()) }); } catch (e) { good = false; setMsg({ tone: 'danger', text: errText(e) }); } finally { setBusy(false); state.reload(); onChanged(); }
    return good;
  };
  const sync = () => act(() => api(`/platform/payments/orders/${id}/sync`, 'POST'), r => r.message ?? (r.gateway ? (r.gateway.found ? (r.gateway.paid ? tr('网关显示已支付 {0}', yuan(r.gateway.money)) : tr('网关显示未支付')) : tr('网关查不到这笔订单')) : tr('已查询')));
  return (
    <Sheet title={o?.itemName ?? tr('订单')} subtitle={o && <Copyable text={o.outTradeNo} />} badge={o && <OrderStatus o={o} />} size="lg" onClose={onClose}
      footer={o && <Button size="sm" disabled={busy} onClick={sync}>{tr('向网关查单')}</Button>}>
      {msg && <div key={msg.text} ref={el => el?.scrollIntoView({ block: 'nearest' })}><Banner tone={msg.tone} onClose={() => setMsg(null)}>{msg.text}</Banner></div>}
      <Loaded state={state} lines={8}>{() => <>
        <OrderAlerts o={o} act={act} busy={busy} />
        {o.status === 'failed' && !o.refundUnconfirmed && <Banner tone="danger" title={tr('已收到付款，但没有发放。')} action={<Button size="sm" disabled={busy} onClick={async () => { if (await confirmAction({ action: tr('补发'), target: tr('订单 {0}', o.outTradeNo), effects: [tr('先向网关查单，确认已付款后才发放。')], danger: false })) await act(() => api(`/platform/payments/orders/${id}/fulfill`, 'POST'), () => tr('已补发')); }}>{tr('补发')}</Button>}>{o.failReason}</Banner>}
        <KeyValue items={[
          [tr('用户'), o.userEmail || o.userId || '—'],
          [tr('内容'), [ORDER_KIND[o.kind] ?? o.kind, o.planName && tr('{0} {1} 天', o.planName, o.planDays), o.kind === 'team_plan' && tr('{0} {1} 席', ORDER_ACTION[o.action] ?? o.action, o.seats), !!o.faceAmount && tr('面额 {0}', money(o.faceAmount)), !!o.bonusAmount && tr('赠送 {0}', money(o.bonusAmount))].filter(Boolean).join(tr('，'))],
          [tr('应付'), yuan(o.amount)],
          o.paid != null && [tr('实收'), yuan(o.paid)],
          o.refundCents > 0 && [tr('已退款'), <>{yuan(o.refundCents)}{o.refundReason && <span className="text-[var(--lx-text-2)]">{tr('，')}{o.refundReason}</span>}</>],
          o.effect && [tr('发放结果'), o.effect],
          o.failReason && o.status !== 'failed' && [tr('说明'), o.failReason],
          [tr('支付方式'), [PAY_METHOD[o.method] ?? o.method, o.device, o.client].filter(Boolean).join(tr('，'))],
          [tr('下单时间'), <When key="c" at={o.createdAt} />],
          o.paidAt ? [tr('付款时间'), <When key="p" at={o.paidAt} />] : o.closedAt ? [tr('关闭时间'), <When key="x" at={o.closedAt} />] : [tr('过期时间'), <When key="e" at={o.expiresAt} />],
          o.gatewayTradeNo && [tr('网关单号'), <Copyable key="g" text={o.gatewayTradeNo} />],
          o.apiTradeNo && [tr('支付平台单号'), <Copyable key="a" text={o.apiTradeNo} />],
          o.clientIp && [tr('下单 IP'), <span key="i" className="font-mono">{o.clientIp}</span>],
        ]} />
        <RefundHistory o={o} />
        <SheetSection title={tr('处理记录')}>
          {o.events?.length ? <Timeline items={o.events.map((ev: any) => {
            const [text, tone] = EV_RESULT[ev.result] ?? [ev.result, 'neutral'];
            return { id: ev.id, at: ev.createdAt, tone, title: text, detail: <>{[EV_SOURCE[ev.source] ?? ev.source, ev.ip].filter(Boolean).join(tr('，'))}{ev.payload && Object.keys(ev.payload).length > 0 && <details className="mt-0.5"><summary className="cursor-pointer w-fit">{tr('原始数据')}</summary><pre className="mt-1 p-2 rounded-md text-[var(--lx-text)] bg-[var(--lx-hover)] font-mono text-[11.5px] whitespace-pre-wrap break-all">{JSON.stringify(ev.payload, null, 1)}</pre></details>}</> };
          })} /> : <p className="text-[13px] text-[var(--lx-text-2)]">{tr('还没有记录')}</p>}
        </SheetSection>
        {(['pending', 'closed'].includes(o.status) || canRefund(o)) && <DangerZone>
          {['pending', 'closed'].includes(o.status) && <DangerRow title={tr('补单')} help={tr('用户已付款但这里没有到账时使用。会先向网关查单，确认已付款才发放。')} action={<Button size="sm" disabled={busy} onClick={async () => { if (await confirmAction({ action: tr('补单'), target: tr('订单 {0}', o.outTradeNo), effects: [tr('网关确认已付款后，立即发放给用户。')], danger: false })) await act(() => api(`/platform/payments/orders/${id}/fulfill`, 'POST'), () => tr('已补单并发放')); }}>{tr('补单')}</Button>} />}
          {o.status === 'pending' && <DangerRow title={tr('关闭订单')} help={tr('之后如果仍收到付款，会照常发放。')} action={<Button size="sm" disabled={busy} className="!text-[var(--lx-danger-text)]" onClick={async () => { if (await confirmAction({ action: tr('关闭订单'), target: tr('订单 {0}', o.outTradeNo), effects: [tr('用户不能再用这笔订单付款，需要重新下单。')] })) await act(() => api(`/platform/payments/orders/${id}/close`, 'POST'), () => tr('订单已关闭')); }}>{tr('关闭订单')}</Button>} />}
          {canRefund(o) && <DangerRow title={tr('退款')} help={tr('可以退全部或一部分，还可以退 {0}。', `¥${o.refundPreview.refundable}`)} action={<Button size="sm" disabled={busy} className="!text-[var(--lx-danger-text)]" onClick={() => setRefund(true)}>{tr('退款…')}</Button>} />}
        </DangerZone>}
      </>}</Loaded>
      {refund && o && <RefundDialog o={o} onClose={() => setRefund(false)} onSettled={r => { setRefund(false); setMsg({ tone: r.ok ? 'success' : 'danger', text: r.text }); state.reload(); onChanged(); }} />}
    </Sheet>
  );
}

// ---------- 价目表 ----------

const emptyItem = { id: '', kind: 'credits_pack', name: '', description: '', planId: '', planDays: '30', faceAmount: '', bonusAmount: '', price: '', listPrice: '', firstPrice: '', perUserLimit: '0', stock: '', resetMaxPer7d: '0', enabled: true, sort: '0' };

function ItemsAdmin() {
  const { data, err, loading, reload } = useData<{ data: any[] }>('/platform/payments/items');
  const plans = useData<{ data: any[] }>('/platform/plans');
  const [edit, setEdit] = useState<typeof emptyItem | null>(null);
  const toForm = (x: any) => ({ id: x.id, kind: x.kind, name: x.name, description: x.description, planId: x.planId ?? '', planDays: String(x.planDays || 30),
    faceAmount: x.faceAmount ? String(x.faceAmount) : '', bonusAmount: x.bonusAmount ? String(x.bonusAmount) : '', price: x.price,
    listPrice: x.listPriceCents != null ? (x.listPriceCents / 100).toFixed(2) : '', firstPrice: x.firstPriceCents != null ? (x.firstPriceCents / 100).toFixed(2) : '',
    perUserLimit: String(x.perUserLimit), stock: x.stock == null ? '' : String(x.stock), resetMaxPer7d: String(x.resetMaxPer7d), enabled: x.enabled, sort: String(x.sort) });
  const act = async (fn: () => Promise<unknown>, ok?: string) => { if (await runAction(fn, ok)) reload(); };
  const rows = data?.data;
  const move = (x: any, d: number) => {
    const list = [...(rows ?? [])], i = list.findIndex(y => y.id === x.id), j = i + d;
    [list[i], list[j]] = [list[j], list[i]];
    void act(() => api('/platform/payments/items/order', 'PUT', { ids: list.map(y => y.id) }));
  };
  const samples = () => act(async () => { const r = await api<{ note: string }>('/platform/payments/items/samples', 'POST'); showToast(r.note, 'ok'); });
  const columns: Column<any>[] = [
    { key: 'name', header: tr('商品'), mobile: 'title', wrap: true, cell: x => <><span className="inline-flex items-center gap-1.5">{x.name}{x.isSample && <Tag title={tr('示例的售价只是占位，改价后才能上架')}>{tr('示例，待改价')}</Tag>}</span>{x.description && <div className="text-xs font-normal text-[var(--lx-text-2)] max-w-[280px]">{x.description}</div>}</> },
    { key: 'kind', header: tr('类型'), cell: x => ITEM_KIND[x.kind] ?? x.kind },
    { key: 'effect', header: tr('用户得到'), wrap: true, hideBelow: 'lg', cell: x => x.effect },
    { key: 'price', header: tr('售价'), align: 'right', cell: x => <>{yuan(x.price)}{x.listPriceCents != null && <s className="block text-xs text-[var(--lx-text-2)]">{yuan(x.listPriceCents)}</s>}{x.firstPriceCents != null && <span className="block text-xs text-[var(--lx-text-2)]">{tr('首单 {0}', yuan(x.firstPriceCents))}</span>}</> },
    { key: 'limit', header: tr('限购'), hideBelow: 'xl', cell: x => <>{x.perUserLimit ? tr('每人 {0} 次', x.perUserLimit) : tr('不限')}{x.kind === 'reset_card' && !!x.resetMaxPer7d && <span className="block text-xs text-[var(--lx-text-2)]">{tr('每 7 天 {0} 张', x.resetMaxPer7d)}</span>}</> },
    { key: 'stock', header: tr('库存'), align: 'right', hideBelow: 'xl', cell: x => (x.stock == null ? tr('不限') : count(x.stock)) },
    { key: 'sold', header: tr('已售'), align: 'right', cell: x => count(x.soldCount) },
    { key: 'on', header: tr('状态'), mobile: 'badge', cell: x => <StatusBadge tone={x.enabled ? 'success' : 'neutral'}>{x.enabled ? tr('在售') : tr('已下架')}</StatusBadge> },
  ];
  return (
    <>
      <PageActions><Button size="sm" variant="primary" onClick={() => setEdit({ ...emptyItem })}><Plus size={15} />{tr('新建商品')}</Button></PageActions>
      <Section flush title={tr('价目表')} description={tr('用户购买页按这个顺序显示。售价是人民币，积分按平台币种（{0}）计算。', currencySymbol())} actions={!!rows?.length && <Button size="sm" onClick={samples}>{tr('加入示例商品')}</Button>}>
        <DataTable label={tr('价目表')} columns={columns} rows={rows} rowKey={x => x.id} loading={loading} error={err} onRetry={reload} onRowClick={x => setEdit(toForm(x))}
          empty={{ title: tr('还没有商品'), hint: tr('用户的购买页现在是空的。可以新建，也可以先加入示例再改价。'), action: <><Button size="sm" onClick={() => setEdit({ ...emptyItem })}>{tr('新建商品')}</Button><Button size="sm" onClick={samples}>{tr('加入示例商品')}</Button></> }}
          rowActions={x => { const i = rows!.indexOf(x); return <span className="inline-flex items-center">
            <IconButton label={tr('上移')} disabled={i === 0} onClick={() => move(x, -1)}><ArrowUp size={15} /></IconButton><IconButton label={tr('下移')} disabled={i === rows!.length - 1} onClick={() => move(x, 1)}><ArrowDown size={15} /></IconButton>
            <RowMenu items={[
              { label: tr('编辑'), onClick: () => setEdit(toForm(x)) },
              x.enabled ? { label: tr('下架'), danger: true, onClick: async () => { if (await confirmAction({ action: tr('下架商品'), target: x.name, effects: [tr('用户立即看不到它。已有订单不受影响，可以随时重新上架。')] })) await act(() => api(`/platform/payments/items/${x.id}`, 'PATCH', { enabled: false }), tr('已下架')); } }
                : { label: tr('上架'), onClick: () => void act(() => api(`/platform/payments/items/${x.id}`, 'PATCH', { enabled: true }), tr('已上架')) },
              { label: tr('删除'), danger: true, onClick: async () => { if (await confirmAction({ action: tr('删除商品'), target: x.name, effects: [tr('无法恢复。已有订单会保留下单时的内容。')] })) await act(() => api(`/platform/payments/items/${x.id}`, 'DELETE'), tr('商品已删除')); } },
            ]} /></span>; }} />
      </Section>
      {edit && <ItemEditor key={edit.id || 'new'} f={edit} plans={plans.data?.data ?? []} onClose={() => setEdit(null)} onSaved={reload} />}
    </>
  );
}

function ItemEditor({ f: init, plans, onClose, onSaved }: { f: typeof emptyItem; plans: any[]; onClose: () => void; onSaved: () => void }) {
  const [f, setF] = useState(init);
  const [err, setErr] = useState('');
  const [busy, setBusy] = useState(false);
  const set = (p: Partial<typeof f>) => setF(x => ({ ...x, ...p }));
  const save = async () => {
    setErr(''); setBusy(true);
    const body: Record<string, unknown> = { name: f.name, description: f.description, price: f.price.trim(), listPrice: f.listPrice.trim(), firstPrice: f.firstPrice.trim(),
      perUserLimit: Number(f.perUserLimit) || 0, stock: f.stock.trim() === '' ? null : Number(f.stock), enabled: f.enabled, sort: Number(f.sort) || 0,
      bonusAmount: Number(f.bonusAmount) || 0 };
    if (!f.id) body.kind = f.kind;
    if (f.kind === 'plan_subscription') Object.assign(body, { planId: f.planId, planDays: Number(f.planDays) || 0 });
    if (f.kind === 'credits_pack') body.faceAmount = Number(f.faceAmount) || 0;
    if (f.kind === 'reset_card') body.resetMaxPer7d = Number(f.resetMaxPer7d) || 0;
    try { await api(f.id ? `/platform/payments/items/${f.id}` : '/platform/payments/items', f.id ? 'PATCH' : 'POST', body); showToast(tr('商品已保存'), 'ok'); onSaved(); onClose(); } catch (x) { setErr(errText(x, tr('保存失败'))); setBusy(false); }
  };
  const sym = currencySymbol();
  return (
    <Sheet title={f.id ? init.name : tr('新建商品')} subtitle={f.id ? ITEM_KIND[f.kind] : undefined} size="lg" onClose={onClose} onSubmit={save} dirty={!busy && JSON.stringify(f) !== JSON.stringify(init)}
      footer={<><Button size="sm" variant="ghost" onClick={onClose}>{tr('取消')}</Button><Button size="sm" variant="primary" type="submit" disabled={busy}>{busy ? tr('正在保存…') : tr('保存')}</Button></>}>
      {err && <Banner tone="danger">{err}</Banner>}
      <SheetSection title={tr('商品')}><div className="flex flex-col gap-4">
        {!f.id && <Field label={tr('类型')} help={tr('建好后不能改。')}><Select value={f.kind} onChange={e => set({ kind: e.target.value })} options={Object.entries(ITEM_KIND)} /></Field>}
        <Field label={tr('名称')} required help={tr('用户能看到，也会显示在支付页面上。')}><TextInput value={f.name} onChange={e => set({ name: e.target.value })} required maxLength={60} /></Field>
        <Field label={tr('描述')} optional><TextArea rows={2} value={f.description} onChange={e => set({ description: e.target.value })} maxLength={500} /></Field>
      </div></SheetSection>
      <SheetSection title={tr('用户得到')}><FieldGrid>
        {f.kind === 'plan_subscription' && <>
          <Field label={tr('套餐')} required><Select value={f.planId} onChange={e => set({ planId: e.target.value })} required options={[['', tr('选择套餐')], ...plans.filter(p => p.audience !== 'team').sort((a, b) => (a.tier ?? 0) - (b.tier ?? 0)).map(p => [p.id, p.name] as const)]} /></Field>
          <Field label={tr('时长')} required><NumberInput unit={tr('天')} min={1} max={3660} value={f.planDays} onChange={e => set({ planDays: e.target.value })} required /></Field>
        </>}
        {f.kind === 'credits_pack' && <Field label={tr('积分面额')} required><NumberInput prefix={sym} min={0} step="any" value={f.faceAmount} onChange={e => set({ faceAmount: e.target.value })} required /></Field>}
        {f.kind !== 'reset_card' && <Field label={tr('另外赠送积分')} optional><NumberInput prefix={sym} min={0} step="any" value={f.bonusAmount} onChange={e => set({ bonusAmount: e.target.value })} /></Field>}
        {f.kind === 'reset_card' && <Field label={tr('每人每 7 天最多买')} help={tr('0 就是不限。')}><NumberInput unit={tr('张')} min={0} value={f.resetMaxPer7d} onChange={e => set({ resetMaxPer7d: e.target.value })} /></Field>}
      </FieldGrid></SheetSection>
      <SheetSection title={tr('价格')}><FieldGrid cols={3}>
        <Field label={tr('售价')} required><NumberInput prefix="¥" min={0} step="0.01" value={f.price} onChange={e => set({ price: e.target.value })} required /></Field>
        <Field label={tr('划线价')} optional><NumberInput prefix="¥" min={0} step="0.01" value={f.listPrice} onChange={e => set({ listPrice: e.target.value })} /></Field>
        <Field label={tr('首单价')} optional><NumberInput prefix="¥" min={0} step="0.01" value={f.firstPrice} onChange={e => set({ firstPrice: e.target.value })} /></Field>
      </FieldGrid></SheetSection>
      <SheetSection title={tr('销售')}><div className="flex flex-col gap-4">
        <FieldGrid>
          <Field label={tr('每人限购')} help={tr('0 就是不限。')}><NumberInput unit={tr('次')} min={0} value={f.perUserLimit} onChange={e => set({ perUserLimit: e.target.value })} /></Field>
          <Field label={tr('库存')} help={tr('留空就是不限。')}><NumberInput min={0} value={f.stock} onChange={e => set({ stock: e.target.value })} /></Field>
        </FieldGrid>
        <CheckRow label={tr('上架')} help={tr('用户能在购买页看到并购买。')} checked={f.enabled} onChange={enabled => set({ enabled })} />
      </div></SheetSection>
    </Sheet>
  );
}

// ---------- 支付渠道 ----------

function ChannelsAdmin() {
  const { data, err, loading, reload } = useData<{ data: any[]; notifyUrl: string }>('/platform/payments/channels');
  const [open, setOpen] = useState<string | null>(null);
  const list = data?.data;
  const cur = list?.find(c => c.id === open);
  const add = async () => {
    let id = '';
    if (await runAction(async () => { id = (await api<{ id: string }>('/platform/payments/channels', 'POST', { name: list?.length ? tr('易支付 {0}', list.length + 1) : tr('易支付') })).id; }, tr('渠道已添加，填好后再启用'))) { reload(); setOpen(id); }
  };
  const columns: Column<any>[] = [
    { key: 'name', header: tr('渠道'), mobile: 'title', cell: c => <>{c.name}{c.gatewayUrl && <div className="text-xs font-normal text-[var(--lx-text-2)] font-mono">{c.gatewayUrl}</div>}</> },
    { key: 'methods', header: tr('支付方式'), cell: c => (c.methods?.length ? c.methods.map((m: string) => PAY_METHOD[m] ?? m).join(tr('、')) : '—') },
    { key: 'key', header: tr('商户密钥'), cell: c => (c.keySet ? tr('已设置') : <StatusBadge tone="warning">{tr('未设置')}</StatusBadge>) },
    { key: 'refund', header: tr('网关退款'), hideBelow: 'lg', cell: c => (c.refundApi ? tr('可用') : tr('没有开启')) },
    { key: 'on', header: tr('状态'), mobile: 'badge', cell: c => <StatusBadge tone={c.enabled ? 'success' : 'neutral'}>{c.enabled ? tr('启用') : tr('停用')}</StatusBadge> },
  ];
  return (
    <>
      <PageActions><Button size="sm" variant="primary" disabled={!data} onClick={add}><Plus size={15} />{tr('添加渠道')}</Button></PageActions>
      <Section flush title={tr('易支付渠道')} description={tr('启用的渠道和支付方式会出现在用户的购买页。')}>
        <DataTable label={tr('支付渠道')} columns={columns} rows={list} rowKey={c => c.id} loading={loading} error={err} onRetry={reload} onRowClick={c => setOpen(c.id)}
          empty={{ title: tr('还没有支付渠道'), hint: tr('在易支付商户后台取得网关地址、商户号和密钥，再到这里添加。'), action: <Button size="sm" onClick={add}>{tr('添加渠道')}</Button> }} />
      </Section>
      {data?.notifyUrl && <Section title={tr('回调地址')} description={tr('易支付后台需要填写回调地址时用它。')}><Copyable text={data.notifyUrl} /></Section>}
      {cur && <ChannelSheet key={cur.id} c={cur} onClose={() => setOpen(null)} onChanged={reload} />}
    </>
  );
}

/** 易支付商户查询返回的字段 */
const MERCHANT: Record<string, string> = { pid: tr('商户号'), money: tr('余额'), orders: tr('订单总数'), order_today: tr('今天订单'), order_lastday: tr('昨天订单') };

function ChannelSheet({ c, onClose, onChanged }: { c: any; onClose: () => void; onChanged: () => void }) {
  const from = (x: any) => ({ name: x.name as string, gatewayUrl: x.gatewayUrl as string, pid: x.pid as string, methods: (x.methods ?? []) as string[], enabled: !!x.enabled, payMode: x.payMode as string, protocol: x.protocol as string,
    verifyByQuery: !!x.verifyByQuery, refundApi: !!x.refundApi, refundOk: (x.refundOk || 'auto') as string, notifyIpAllow: (x.notifyIpAllow ?? []).join('\n') as string, feeNote: (x.feeNote ?? '') as string, sort: String(x.sort) });
  const [init, setInit] = useState(() => from(c));
  const [f, setF] = useState(init);
  const [key, setKey] = useState('');
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null);
  const [busy, setBusy] = useState('');
  const set = (p: Partial<typeof f>) => setF(x => ({ ...x, ...p }));
  const dirty = !!key || JSON.stringify(f) !== JSON.stringify(init);
  const save = async () => {
    setBusy('save'); setMsg(null);
    try {
      await api(`/platform/payments/channels/${c.id}`, 'PATCH', { ...f, sort: Number(f.sort) || 0, notifyIpAllow: f.notifyIpAllow.split(/[\s,]+/).filter(Boolean), ...(key ? { key } : {}) });
      setKey(''); setInit(f); setMsg({ ok: true, text: tr('已保存') }); onChanged();
    } catch (e) { setMsg({ ok: false, text: errText(e, tr('保存失败')) }); } finally { setBusy(''); }
  };
  const test = async () => {
    setBusy('test'); setMsg(null);
    try {
      const r = await api<{ ok: boolean; message: string; merchant?: Record<string, string> }>(`/platform/payments/channels/${c.id}/test`, 'POST');
      setMsg({ ok: r.ok, text: [r.message, ...Object.entries(r.merchant ?? {}).filter(([k]) => MERCHANT[k]).map(([k, v]) => `${MERCHANT[k]} ${v}`)].filter(Boolean).join(tr('，')) });
    } catch (e) { setMsg({ ok: false, text: errText(e) }); } finally { setBusy(''); }
  };
  return (
    <Sheet title={c.name} badge={<StatusBadge tone={c.enabled ? 'success' : 'neutral'}>{c.enabled ? tr('启用') : tr('停用')}</StatusBadge>} size="lg" onClose={onClose} onSubmit={save} dirty={dirty}
      footer={<><Button size="sm" className="mr-auto" disabled={!!busy || !c.keySet || dirty} title={dirty ? tr('先保存再测试') : undefined} onClick={test}>{busy === 'test' ? tr('正在测试…') : tr('测试连接')}</Button><Button size="sm" variant="ghost" onClick={onClose}>{tr('关闭')}</Button><Button size="sm" type="submit" variant="primary" disabled={!!busy || !dirty}>{busy === 'save' ? tr('正在保存…') : tr('保存')}</Button></>}>
      {msg && <Banner tone={msg.ok ? 'success' : 'danger'} onClose={() => setMsg(null)}>{msg.text}</Banner>}
      <SheetSection title={tr('连接')}><div className="flex flex-col gap-4">
        <Field label={tr('名称')} required><TextInput value={f.name} onChange={e => set({ name: e.target.value })} required /></Field>
        <Field label={tr('网关地址')} help={tr('以 https:// 开头，不带 submit.php。')}><TextInput value={f.gatewayUrl} onChange={e => set({ gatewayUrl: e.target.value })} placeholder="https://pay.example.com" /></Field>
        <FieldGrid>
          <Field label={tr('商户号（pid）')}><TextInput value={f.pid} onChange={e => set({ pid: e.target.value })} autoComplete="off" /></Field>
          <Field label={tr('商户密钥（key）')} help={c.keySet ? tr('已设置，留空就不改。') : tr('加密保存，保存后不再显示。')}><TextInput type="password" value={key} onChange={e => setKey(e.target.value)} autoComplete="new-password" /></Field>
          <Field label={tr('协议')}><Select value={f.protocol} onChange={e => set({ protocol: e.target.value })}><option value="v1">{tr('V1（MD5 签名）')}</option>{f.protocol !== 'v1' && <option value={f.protocol}>{f.protocol}</option>}</Select></Field>
          <Field label={tr('下单方式')}><Select value={f.payMode} onChange={e => set({ payMode: e.target.value })} options={[['mapi', tr('接口下单，显示二维码（mapi.php）')], ['submit', tr('跳转到网关页面（submit.php）')]]} /></Field>
        </FieldGrid>
      </div></SheetSection>
      <SheetSection title={tr('用户可用')}><div className="flex flex-col gap-3">
        <CheckRow label={tr('启用这个渠道')} checked={f.enabled} onChange={enabled => set({ enabled })} />
        <div className="flex flex-wrap gap-x-6 gap-y-2">{Object.entries(PAY_METHOD).map(([k, n]) => <CheckRow key={k} label={n} checked={f.methods.includes(k)} onChange={on => set({ methods: on ? [...f.methods, k] : f.methods.filter(x => x !== k) })} />)}</div>
        <Field label={tr('手续费备注')} optional><TextInput value={f.feeNote} onChange={e => set({ feeNote: e.target.value })} /></Field>
      </div></SheetSection>
      <SheetSection title={tr('安全与退款')}><div className="flex flex-col gap-4">
        <CheckRow label={tr('收到回调后再查单确认')} help={tr('推荐开启，能防止伪造的付款通知。网关不支持查单时才关闭。')} checked={f.verifyByQuery} onChange={verifyByQuery => set({ verifyByQuery })} />
        <CheckRow label={tr('允许通过网关退款')} help={tr('需要先在易支付商户后台开通退款权限。有些通道只能按原金额全额退款。')} checked={f.refundApi} onChange={refundApi => set({ refundApi })} />
        {f.refundApi && <Field label={tr('退款成功时网关返回的 code')} help={tr('不同站点的写法不一样，请看你所用站点的接口文档；不确定就选自动。')}><Select value={f.refundOk} onChange={e => set({ refundOk: e.target.value })} options={[['auto', tr('自动判断（看不明白时标记为结果未确认）')], ['0', tr('0（部分彩虹易支付站点）')], ['1', tr('1（多数站点的文档）')]]} /></Field>}
        <Field label={tr('回调来源 IP 白名单')} optional help={tr('每行一个 IP 或网段。留空就不限制来源，仍会检查签名。')}><TextArea rows={2} className="font-mono" value={f.notifyIpAllow} onChange={e => set({ notifyIpAllow: e.target.value })} /></Field>
      </div></SheetSection>
      <DangerZone><DangerRow title={tr('删除渠道')} help={tr('有订单的渠道不能删除，只能停用。')} action={<Button size="sm" className="!text-[var(--lx-danger-text)]" disabled={!!busy} onClick={async () => { if (await confirmAction({ action: tr('删除渠道'), target: c.name, effects: [tr('保存的密钥一起删除，无法恢复。')] }) && await runAction(() => api(`/platform/payments/channels/${c.id}`, 'DELETE'), tr('渠道已删除'))) { onClose(); onChanged(); } }}>{tr('删除')}</Button>} /></DangerZone>
    </Sheet>
  );
}

// ---------- 购买须知与限制 ----------

function PaySettingsAdmin() {
  const state = useData<any>('/platform/payments/settings');
  const x = state.data;
  const d = useDraft<Record<'notice' | 'publicBaseUrl' | 'orderExpireMinutes' | 'perMinute' | 'perDay' | 'maxPending', string>>(x && { notice: x.notice, publicBaseUrl: x.publicBaseUrl, orderExpireMinutes: String(x.orderExpireMinutes), perMinute: String(x.perMinute), perDay: String(x.perDay), maxPending: String(x.maxPending) });
  const [saving, setSaving] = useState(false);
  const [err, setErr] = useState('');
  const save = async () => {
    const f = d.v!; setSaving(true); setErr('');
    try {
      await api('/platform/payments/settings', 'PUT', { ...f, orderExpireMinutes: Number(f.orderExpireMinutes), perMinute: Number(f.perMinute), perDay: Number(f.perDay), maxPending: Number(f.maxPending) });
      showToast(tr('已保存'), 'ok'); d.commit(); state.reload();
    } catch (e) { setErr(errText(e, tr('保存失败'))); } finally { setSaving(false); }
  };
  const n = (k: 'orderExpireMinutes' | 'perMinute' | 'perDay' | 'maxPending', label: string, unit: string, min: number, max: number): ReactNode => (
    <Field label={label} help={tr('{0} 到 {1}', min, max)}><NumberInput unit={unit} min={min} max={max} required value={d.v![k]} onChange={e => d.set({ [k]: e.target.value })} /></Field>
  );
  return (
    <form className="flex flex-col gap-5" onSubmit={e => { e.preventDefault(); void save(); }}>
      <Section>
        <Loaded state={state} lines={8}>{() => d.v && <>
          <FormSection title={tr('购买须知')} description={tr('显示在用户的购买页，写清退款政策和发票说明。')}>
            <Field label={tr('内容')}><TextArea rows={6} value={d.v.notice} onChange={e => d.set({ notice: e.target.value })} /></Field>
            {d.v.notice !== x.defaultNotice && <div><TextLink onClick={() => d.set({ notice: x.defaultNotice })}>{tr('换回默认内容')}</TextLink></div>}
          </FormSection>
          <FormSection title={tr('下单限制')} description={tr('防止重复下单和恶意刷单。')}>
            <FieldGrid>{n('orderExpireMinutes', tr('未付款订单保留'), tr('分钟'), 5, 1440)}{n('maxPending', tr('每人同时未付款'), tr('笔'), 1, 20)}{n('perMinute', tr('每人每分钟下单'), tr('次'), 1, 60)}{n('perDay', tr('每人每天下单'), tr('次'), 1, 1000)}</FieldGrid>
          </FormSection>
          <FormSection title={tr('站点地址')} description={tr('支付网关用它通知付款结果，必须能从公网访问。')}>
            <Field label={tr('地址')} optional help={tr('留空就用品牌设置里的站点地址。')}><TextInput value={d.v.publicBaseUrl} onChange={e => d.set({ publicBaseUrl: e.target.value })} placeholder="https://chat.example.com" /></Field>
            <div className="text-[13px]"><div className="text-[var(--lx-text-2)] mb-0.5">{tr('现在的回调地址')}</div><Copyable text={x.notifyUrl} /></div>
          </FormSection>
        </>}</Loaded>
      </Section>
      <SaveBar dirty={d.dirty} saving={saving} error={err} onReset={d.reset} />
    </form>
  );
}
