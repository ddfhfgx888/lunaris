// 团队的套餐与席位（选购、续期、加席位、兑换码）和额度设置（每人一份 / 全队共用、团队额度、成员上限、用量合计）。
import { locale, tr } from '../i18n';
import { useCallback, useEffect, useRef, useState } from 'react';
import { Check, Minus, Plus, ShieldCheck } from 'lucide-react';
import { api } from '../lib/api';
import { showToast } from '../lib/copy';
import { promptDialog } from '../lib/dialogs';
import { currencySymbol, money } from '../lib/money';
import { useRefreshPlan, type LimitWindow } from '../lib/plan';
import { roleText } from '../lib/roles';
import { cents, daysLeft, PERIOD_SOURCE, teamErr, useApi, type TeamBillingState, type TeamPeriod, type TeamPlan } from '../lib/team';
import { Button } from './Button';
import { WindowBar } from './PlanPanel';
import { fetchStore, isNarrow, METHOD_NAME, PayDialog, type PayOrder } from './PurchasePanel';
import { openSupport } from './SupportWidget';
import { Meter, RowList, Segment, panel, type Column } from './TeamUi';
import { Avatar, Modal, Switch, cx, fieldCls } from './ui';

type Action = 'new' | 'renew' | 'add_seats';
type Quote = { title: string; amountCents: number; unitPriceCents: number; seats: number; periodStart: string; periodEnd: string; purchasable: boolean };

export const day = (iso?: string | null) => (iso ? new Date(iso).toLocaleDateString(locale, { year: 'numeric', month: 'short', day: 'numeric' }) : '—');
const perSeat = (p: TeamPlan) => (p.billingPeriod === 'year' ? tr('每席每年') : tr('每席每月'));

function SeatStepper({ value, min, max, onChange, label }: { value: number; min: number; max: number; onChange: (n: number) => void; label: string }) {
  const [text, setText] = useState(String(value));
  useEffect(() => setText(String(value)), [value]);
  const put = (n: number) => onChange(Math.min(max, Math.max(min, Math.round(n) || min)));
  const btn = 'grid place-items-center h-10 w-10 shrink-0 hover:bg-[var(--lx-hover)] disabled:opacity-40 disabled:pointer-events-none';
  return (
    <div className="inline-flex items-center rounded-lg border border-[var(--lx-border-strong)] overflow-hidden" role="group" aria-label={label}>
      <button type="button" className={btn} aria-label={tr('减少')} disabled={value <= min} onClick={() => put(value - 1)}><Minus size={15} /></button>
      <input inputMode="numeric" aria-label={label} className="w-14 h-10 text-center bg-transparent outline-none text-[15px] font-medium lx-num" value={text}
        onChange={e => { const t = e.target.value.replace(/\D/g, ''); setText(t); const n = Number(t); if (n >= min && n <= max) onChange(n); }} onBlur={() => { put(Number(text)); setText(String(Math.min(max, Math.max(min, Number(text) || min)))); }} />
      <button type="button" className={btn} aria-label={tr('增加')} disabled={value >= max} onClick={() => put(value + 1)}><Plus size={15} /></button>
    </div>
  );
}

/** 套餐列表 + 席位 + 实时总价 + 购买。在线支付没有开放时，购买按钮改为说明其他开通方式 */
export function PlanChooser({ action, billing, teamId, onDone, onRedeem }: { action: Action; billing: TeamBillingState; teamId: string; onDone: () => void; onRedeem: () => void }) {
  const { data, err } = useApi<{ data: TeamPlan[]; purchasable: boolean }>('/team/plans');
  const add = action === 'add_seats';
  const plans = (data?.data ?? []).filter(p => !add || p.id === billing.plan?.id);
  const [planId, setPlanId] = useState(billing.plan?.id ?? '');
  const plan = plans.find(p => p.id === planId) ?? plans[0];
  const min = add ? 1 : Math.max(plan?.seatMin ?? 1, billing.seats.used);
  const max = Math.max(min, add ? (plan?.seatMax ?? 1) - billing.seats.total : plan?.seatMax ?? 1);
  const full = add && !!plan && plan.seatMax <= billing.seats.total;
  const [picked, setPicked] = useState(() => (add ? 1 : billing.nextSeats ?? (billing.seats.total || billing.seats.used + billing.seats.pending)));
  const seats = Math.min(max, Math.max(min, picked));
  const [quote, setQuote] = useState<Quote | null>(null);
  const [quoteErr, setQuoteErr] = useState('');
  const [methods, setMethods] = useState<string[]>([]);
  const [busy, setBusy] = useState('');
  const [order, setOrder] = useState<PayOrder | null>(null);
  const [help, setHelp] = useState(false);
  const refreshPlan = useRefreshPlan();
  const id = plan?.id;
  const priced = !!plan && plan.seatPriceCents > 0;

  useEffect(() => { fetchStore().then(s => setMethods(s?.methods ?? [])); }, []);
  useEffect(() => {
    setQuote(null); setQuoteErr('');
    if (!id || !priced || full) return;
    let live = true;
    const t = setTimeout(() => {
      api<Quote>('/team/quote', 'POST', { planId: id, action, seats }).then(q => { if (live) setQuote(q); }).catch(e => { if (live) setQuoteErr(teamErr(e)); });
    }, 200);
    return () => { live = false; clearTimeout(t); };
  }, [id, action, seats, priced, full]);

  const canPay = !!quote?.purchasable && methods.length > 0;
  async function buy(method: string) {
    setBusy(method);
    try {
      // 付完款跳回时借用直达地址，回到这个团队的套餐页并继续查这笔订单
      const returnTo = location.protocol.startsWith('http') ? `${location.pathname}?view=team-plan&team=${teamId}` : undefined;
      setOrder(await api<PayOrder>('/payments/orders', 'POST', { kind: 'team_plan', planId: id, teamId, action, seats, method, device: isNarrow() ? 'mobile' : 'pc', ...(returnTo ? { returnTo } : {}) }));
    } catch (e) { showToast(teamErr(e), 'err'); } finally { setBusy(''); }
  }

  if (err) return <div role="alert" className="text-sm text-[var(--lx-danger)]">{err}</div>;
  if (!data) return <div className="text-sm text-[var(--lx-text-2)]">{tr('正在读取套餐…')}</div>;
  if (!plans.length) return <div className={cx(panel, 'p-4 text-[14px] text-[var(--lx-text-2)]')}>{tr('平台还没有设置团队套餐，请联系平台管理员。')}</div>;
  if (full) return <div className={cx(panel, 'p-4 text-[14px] text-[var(--lx-text-2)]')}>{tr('席位已达该套餐上限（{0} 席）。', plan!.seatMax)}</div>;
  return (
    <div className="flex flex-col gap-4">
      {!add && (
        <div className={cx('grid gap-3', plans.length > 1 && 'sm:grid-cols-2')} role="radiogroup" aria-label={tr('选择套餐')}>
          {plans.map(p => {
            const on = p.id === plan?.id;
            return (
              <button key={p.id} type="button" role="radio" aria-checked={on} onClick={() => setPlanId(p.id)}
                className={cx('text-left p-4 rounded-xl border bg-[var(--lx-surface)] transition-colors duration-150', on ? 'border-[var(--lx-accent)] shadow-[0_0_0_1px_var(--lx-accent)]' : 'border-[var(--lx-border)] hover:border-[var(--lx-border-strong)]')}>
                <span className="flex items-center gap-2"><span className="text-[16px] font-semibold flex-1 min-w-0 truncate">{p.name}</span>{on && <Check size={17} className="text-[var(--lx-accent)]" />}</span>
                <span className="block mt-1 text-[14px]">{p.seatPriceCents > 0 ? <><span className="lx-serif text-[22px] lx-num">{cents(p.seatPriceCents)}</span> <span className="text-[var(--lx-text-2)] text-[13px]">{perSeat(p)}</span></> : <span className="text-[var(--lx-text-2)]">{tr('价格请咨询平台管理员')}</span>}</span>
                <span className="block mt-1 text-[13px] text-[var(--lx-text-2)]">{tr('{0}–{1} 个席位，每席都有独立的用量额度', p.seatMin, p.seatMax)}</span>
              </button>
            );
          })}
        </div>
      )}
      {priced ? (
        <div className={cx(panel, 'p-4 flex flex-wrap items-center gap-x-6 gap-y-4')}>
          <div>
            <div className="text-[13px] text-[var(--lx-text-2)] mb-1.5">{add ? tr('增加几个席位') : tr('席位数')}</div>
            <SeatStepper value={seats} min={min} max={max} onChange={setPicked} label={add ? tr('增加几个席位') : tr('席位数')} />
          </div>
          <div className="flex-1 min-w-[180px]" aria-live="polite">
            {quote ? <>
              <div className="text-[13px] text-[var(--lx-text-2)]">{tr('合计')}</div>
              <div className="lx-serif text-[28px] leading-tight lx-num">{cents(quote.amountCents)}</div>
              <div className="text-[13px] text-[var(--lx-text-2)]">{add ? tr('按剩余时间计算，用到 {0}', day(quote.periodEnd)) : tr('{0} 至 {1}', day(quote.periodStart), day(quote.periodEnd))}</div>
            </> : <div className={cx('text-[13px]', quoteErr ? 'text-[var(--lx-danger)]' : 'text-[var(--lx-text-2)]')}>{quoteErr || tr('正在计算…')}</div>}
          </div>
          <div className="flex flex-wrap gap-2 max-sm:w-full">
            {canPay ? methods.map((m, i) => <Button key={m} variant={i ? 'quiet' : 'primary'} disabled={!!busy} onClick={() => buy(m)}>{busy === m ? tr('正在下单…') : METHOD_NAME[m] ?? m}</Button>)
              : <Button variant="primary" className="max-sm:w-full" disabled={!quote} onClick={() => setHelp(true)}>{add ? tr('增加席位') : action === 'renew' ? tr('续期') : tr('开通套餐')}</Button>}
          </div>
        </div>
      ) : (
        <div className={cx(panel, 'p-4 flex flex-wrap items-center gap-3')}>
          <span className="flex-1 min-w-[200px] text-[14px] text-[var(--lx-text-2)]">{tr('这个套餐不在线出售，可以用兑换码开通，或请平台管理员直接开通。')}</span>
          <Button onClick={onRedeem}>{tr('使用兑换码')}</Button>
        </div>
      )}
      {help && quote && (
        <Modal title={tr('在线支付还没有开放')} onClose={() => setHelp(false)}>
          <p className="mt-0 text-[14px] text-[var(--lx-text-2)]">{tr('你选的是「{0}」，合计 {1}。现在可以用兑换码开通，也可以联系平台管理员直接开通。', quote.title, cents(quote.amountCents))}</p>
          <div className="flex flex-wrap justify-end gap-2 mt-5">
            <Button onClick={() => { setHelp(false); openSupport({ category: 'billing', source: 'billing', prefill: tr('我想为团队开通「{0}」，请协助处理。', quote.title) }); }}>{tr('联系管理员')}</Button>
            <Button variant="primary" onClick={() => { setHelp(false); onRedeem(); }}>{tr('使用兑换码')}</Button>
          </div>
        </Modal>
      )}
      {/* 付款成功后先留在窗口里说明结果；关掉时才刷新，否则套餐一生效这个组件就被换掉了 */}
      {order && <PayDialog order={order} onClose={() => { setOrder(null); onDone(); }} onPaid={refreshPlan} />}
    </div>
  );
}

export function TeamRedeem({ teamId, onDone, inputRef }: { teamId: string; onDone: () => void; inputRef?: React.RefObject<HTMLInputElement | null> }) {
  const [code, setCode] = useState('');
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null);
  const [busy, setBusy] = useState(false);
  return (
    <form onSubmit={async e => {
      e.preventDefault(); setBusy(true); setMsg(null);
      try {
        const r = await api<{ effect?: string }>('/redeem', 'POST', { code: code.trim(), orgId: teamId });
        setMsg({ ok: true, text: r.effect || tr('兑换成功') }); setCode(''); onDone();
      } catch (x) { setMsg({ ok: false, text: teamErr(x) }); } finally { setBusy(false); }
    }}>
      <div className="flex gap-2">
        <input ref={inputRef} className={cx(fieldCls, 'flex-1 min-w-0 max-w-sm')} value={code} onChange={e => setCode(e.target.value)} placeholder={tr('输入团队套餐码或额度码')} aria-label={tr('兑换码')} />
        <Button type="submit" className="shrink-0" disabled={busy || !code.trim()}>{tr('兑换')}</Button>
      </div>
      {msg && <div role={msg.ok ? 'status' : 'alert'} className={cx('mt-2 text-[13px]', msg.ok ? 'text-[var(--lx-success)]' : 'text-[var(--lx-danger)]')}>{msg.text}</div>}
    </form>
  );
}

const Title = ({ children, hint }: { children: React.ReactNode; hint?: string }) => (
  <div className="mb-3"><h2 className="text-[16px] font-semibold m-0">{children}</h2>{hint && <p className="m-0 mt-0.5 text-[13px] text-[var(--lx-text-2)]">{hint}</p>}</div>
);
const Fact = ({ label, value, sub }: { label: string; value: React.ReactNode; sub?: string }) => (
  <div className="min-w-0"><div className="text-[13px] text-[var(--lx-text-2)]">{label}</div><div className="text-[20px] font-semibold lx-num mt-0.5 truncate">{value}</div>{sub && <div className="text-[12.5px] text-[var(--lx-text-3)]">{sub}</div>}</div>
);

type TeamOrder = PayOrder & { action: Action; seats: number; buyer: string; mine: boolean; periodStart?: string | null; periodEnd?: string | null };
const ACTION_NAME: Record<Action, string> = { new: tr('开通套餐'), renew: tr('续期'), add_seats: tr('增加席位') };
const live = (o: PayOrder) => o.status === 'pending' && !o.underReview && new Date(o.expiresAt) > new Date();
function orderState(o: TeamOrder): [string, string] {
  if (o.underReview) return [tr('管理员核对中'), 'text-[var(--lx-warning)]'];
  const refunded = o.refundCents ? tr('（已退 {0}）', cents(o.refundCents)) : '';
  switch (o.status) {
    case 'pending': return live(o) ? [tr('待支付'), ''] : [tr('已过期'), 'text-[var(--lx-text-3)]'];
    case 'paid': return [tr('已支付') + refunded, 'text-[var(--lx-success)]'];
    case 'refunding': return [tr('退款中'), ''];
    case 'refunded': return [tr('已退款'), ''];
    default: return [tr('已关闭'), 'text-[var(--lx-text-3)]'];
  }
}

/** 团队的购买记录；自己还没付的订单可以继续付款 */
function TeamOrders({ orders, onPay }: { orders: TeamOrder[]; onPay: (o: PayOrder) => void }) {
  const cols: Column<TeamOrder>[] = [
    { title: tr('内容'), cell: o => <span className="block min-w-0"><span className="block font-medium">{ACTION_NAME[o.action] ?? o.itemName}{tr(' · {0} 个席位', o.seats)}</span><span className="block font-mono text-[11.5px] text-[var(--lx-text-3)] break-all">{o.outTradeNo}</span></span> },
    { title: tr('金额'), cell: o => <span className="lx-num">{cents(o.amountCents)}</span> },
    { title: tr('付款方式'), cell: o => METHOD_NAME[o.method] ?? o.method },
    { title: tr('下单人'), cell: o => o.buyer || '—' },
    { title: tr('下单时间'), cell: o => new Date(o.createdAt).toLocaleString(locale, { hour12: false, dateStyle: 'medium', timeStyle: 'short' }) },
    { title: tr('状态'), cell: o => { const [t, c] = orderState(o); return <span className={c}>{t}{o.underReview && <span className="block text-[12px] text-[var(--lx-text-2)]">{tr('请不要再次付款')}</span>}</span>; } },
  ];
  return <RowList columns={cols} rows={orders} rowKey={o => o.id} actions={orders.some(o => o.mine && live(o)) ? o => o.mine && live(o) && <button type="button" className="text-[13px] underline-offset-4 hover:underline whitespace-nowrap" onClick={() => onPay(o)}>{tr('继续支付')}</button> : undefined} />;
}

/** 团队设置 → 套餐与账单 */
export function TeamBillingPage({ teamId, onChanged }: { teamId: string; onChanged?: () => void }) {
  const { data: b, err, reload } = useApi<TeamBillingState>('/team/billing');
  const [action, setAction] = useState<Action | null>(null);
  const codeRef = useRef<HTMLInputElement>(null);
  const orders = useApi<{ data: TeamOrder[] }>(b?.canManage ? '/team/orders' : null);
  const [paying, setPaying] = useState<PayOrder | null>(null);
  const reloadOrders = orders.reload;
  const changed = () => { void reload(); void reloadOrders(); onChanged?.(); };
  useEffect(() => { // 从支付页跳回（?payOrder=<id>）：继续查这笔订单
    const qs = new URLSearchParams(location.search), id = qs.get('payOrder');
    if (!id) return;
    qs.delete('payOrder');
    const s = qs.toString();
    history.replaceState(null, '', location.pathname + (s ? `?${s}` : '') + location.hash);
    api<PayOrder>(`/payments/orders/${encodeURIComponent(id)}`).then(setPaying).catch(() => {});
  }, []);
  useEffect(() => { // 从支付 App 或别的标签页回来时重新读取
    const back = () => { if (document.visibilityState === 'visible') { void reload(); void reloadOrders(); } };
    document.addEventListener('visibilitychange', back);
    return () => document.removeEventListener('visibilitychange', back);
  }, [reload, reloadOrders]);
  if (!b) return err ? <div role="alert" className="text-sm text-[var(--lx-danger)]">{err}</div> : null;
  const per = b.period, fresh = !per || per.free;
  const shown = action ?? (fresh ? 'new' : null);
  const goRedeem = () => { codeRef.current?.scrollIntoView({ block: 'center' }); codeRef.current?.focus({ preventScroll: true }); };
  const cols: Column<TeamPeriod>[] = [
    { title: tr('套餐'), cell: r => <span className={cx('font-medium', r.canceledAt && 'line-through text-[var(--lx-text-3)]')}>{r.plan}</span> },
    { title: tr('席位'), cell: r => r.seats },
    { title: tr('时间'), cell: r => tr('{0} 至 {1}', day(r.startsAt), day(r.endsAt)) },
    { title: tr('来源'), cell: r => PERIOD_SOURCE[r.source] ?? r.source },
    { title: tr('状态'), cell: r => (r.canceledAt ? tr('已撤销') : new Date(r.endsAt) < new Date() ? tr('已结束') : new Date(r.startsAt) > new Date() ? tr('未开始') : tr('生效中')) },
  ];
  return (
    <div className="flex flex-col gap-7">
      <section className={cx(panel, 'p-5')}>
        {per ? (
          <>
            <div className="grid grid-cols-2 md:grid-cols-4 gap-5">
              <Fact label={tr('当前套餐')} value={b.plan?.name ?? '—'} sub={per.free ? PERIOD_SOURCE[per.source] : undefined} />
              <Fact label={tr('到期时间')} value={day(per.paidThrough)} sub={tr('还有 {0} 天', daysLeft(per.paidThrough))} />
              <Fact label={tr('席位')} value={`${b.seats.used} / ${b.seats.total}`} sub={b.seats.pending ? tr('{0} 个邀请待接受', b.seats.pending) : tr('还有 {0} 个空席位', b.seats.available ?? 0)} />
              {b.creditAmount !== undefined && <Fact label={tr('团队额度余额')} value={money(b.creditAmount)} sub={b.extraEnabled ? tr('套餐额度用完后使用') : tr('未开启使用')} />}
            </div>
            <div className="mt-4"><Meter value={b.seats.total ? b.seats.used / b.seats.total : 0} label={tr('席位占用')} /></div>
          </>
        ) : (
          <>
            <div className="text-[16px] font-semibold">{tr('团队套餐未生效')}</div>
            <p className="m-0 mt-1 text-[14px] text-[var(--lx-text-2)]">{tr('开通后，成员可以共享对话、项目、助手和知识库。套餐属于团队，不影响任何人的个人套餐。')}</p>
          </>
        )}
        {b.canManage && !fresh && (
          <div className="mt-5 flex flex-wrap gap-2">
            <Button variant={shown === 'renew' ? 'primary' : 'quiet'} onClick={() => setAction(shown === 'renew' ? null : 'renew')}>{tr('续期')}</Button>
            <Button variant={shown === 'add_seats' ? 'primary' : 'quiet'} onClick={() => setAction(shown === 'add_seats' ? null : 'add_seats')}>{tr('增加席位')}</Button>
          </div>
        )}
        {!b.canManage && <p className="m-0 mt-4 text-[13px] text-[var(--lx-text-2)]">{tr('只有团队所有者可以管理套餐与席位。需要开通、续期或增加席位，请联系所有者。')}</p>}
      </section>

      {b.canManage && shown && (
        <section>
          <Title hint={shown === 'renew' ? tr('接在当前套餐之后，席位数从新的一期开始生效。') : shown === 'add_seats' ? tr('马上可用，按到期前的剩余时间收费。') : undefined}>
            {shown === 'renew' ? tr('续期') : shown === 'add_seats' ? tr('增加席位') : tr('选择套餐与席位')}
          </Title>
          <PlanChooser key={shown} action={shown} billing={b} teamId={teamId} onDone={() => { setAction(null); changed(); }} onRedeem={goRedeem} />
        </section>
      )}

      {b.canManage && (
        <section>
          <Title hint={tr('团队套餐码会开通或续期这个团队；额度码会充入团队额度。')}>{tr('兑换码')}</Title>
          <TeamRedeem teamId={teamId} onDone={changed} inputRef={codeRef} />
        </section>
      )}

      {b.canManage && !fresh && <NextSeats b={b} onSaved={changed} />}

      {!!orders.data?.data.length && (
        <section><Title>{tr('购买记录')}</Title><div className={cx(panel, 'px-5 py-3')}><TeamOrders orders={orders.data.data} onPay={setPaying} /></div></section>
      )}
      {paying && <PayDialog key={paying.id} order={paying} onClose={() => { setPaying(null); changed(); }} onPaid={changed} />}

      {!!b.periods?.length && (
        <section><Title>{tr('套餐记录')}</Title><div className={cx(panel, 'px-5 py-3')}><RowList columns={cols} rows={b.periods} rowKey={r => r.id} /></div></section>
      )}
    </div>
  );
}

function NextSeats({ b, onSaved }: { b: TeamBillingState; onSaved: () => void }) {
  const lo = Math.max(b.plan?.seatMin ?? 1, b.seats.used);
  const [n, setN] = useState(b.nextSeats ?? Math.max(lo, b.seats.total));
  const save = async (v: number | null) => {
    try { await api('/team/billing', 'PATCH', { nextSeats: v }); showToast(tr('已保存')); onSaved(); } catch (e) { showToast(teamErr(e), 'err'); }
  };
  return (
    <section>
      <Title hint={tr('席位减少只从下一期开始，不能少于当前成员数。续期时会默认用这个数量。')}>{tr('下一期的席位')}</Title>
      <div className="flex flex-wrap items-center gap-3">
        <SeatStepper value={n} min={lo} max={Math.max(lo, b.plan?.seatMax ?? 200)} onChange={setN} label={tr('下一期的席位')} />
        <Button onClick={() => save(n)} disabled={n === b.nextSeats}>{tr('保存')}</Button>
        {b.nextSeats != null && <Button variant="ghost" onClick={() => { setN(Math.max(lo, b.seats.total)); void save(null); }}>{tr('恢复为当前席位数')}</Button>}
      </div>
    </section>
  );
}

// ---------- 用量与额度 ----------

type UsageMember = {
  userId: string; email: string; displayName: string; status: string; role: string; fiveHour: LimitWindow; sevenDay: LimitWindow;
  monthCostAmount: number; monthRequests: number; creditUsedMonthAmount: number; creditCapAmount: number | null; customCap: boolean;
};
type UsageData = { windows: { fiveHour: LimitWindow; sevenDay: LimitWindow }; quotaMode: 'member' | 'shared'; seats: number; members: UsageMember[]; locked: boolean; privacy: string };
const pct = (w: LimitWindow) => (w.unlimited ? tr('不限额') : `${Math.round(Math.min(1, w.percent) * 100)}%`);

export function PrivacyNote({ text }: { text?: string }) {
  return <p className="m-0 flex items-start gap-2 text-[13px] text-[var(--lx-text-2)]"><ShieldCheck size={16} className="shrink-0 mt-0.5" />{text || tr('只统计用量数字，管理员看不到成员的私人对话')}</p>;
}

/** 团队设置 → 用量与额度：全队窗口、额度方式、团队额度、成员上限 */
export function TeamQuotaPage() {
  const usage = useApi<UsageData>('/team/usage');
  const bill = useApi<TeamBillingState>('/team/billing');
  const [saving, setSaving] = useState(false);
  const [share, setShare] = useState('');
  const [cap, setCap] = useState('');
  const b = bill.data;
  useEffect(() => { if (b) { setShare(b.sharedMemberPercent ? String(b.sharedMemberPercent) : ''); setCap(b.defaultMemberCapAmount != null ? String(b.defaultMemberCapAmount) : ''); } }, [b]);
  const setBilling = bill.setData, reloadUsage = usage.reload;
  const save = useCallback(async (body: Record<string, unknown>) => {
    setSaving(true);
    try { setBilling(await api<TeamBillingState>('/team/billing', 'PATCH', body)); showToast(tr('已保存，马上生效')); void reloadUsage(); }
    catch (e) { showToast(teamErr(e), 'err'); } finally { setSaving(false); }
  }, [setBilling, reloadUsage]);
  const u = usage.data;
  if (usage.err) return <div role="alert" className="text-sm text-[var(--lx-danger)]">{usage.err}</div>;
  if (!u || !b) return null;
  const canEdit = b.canManage && !b.billingDisabled;

  async function editCap(m: UsageMember) {
    const v = await promptDialog({
      title: tr('{0} 的团队额度月上限', m.displayName || m.email), message: tr('留空表示使用团队默认上限；填 0 表示不能使用团队额度。'),
      defaultValue: m.customCap && m.creditCapAmount != null ? String(m.creditCapAmount) : '', placeholder: tr('例如 50'), confirmText: tr('保存'),
    });
    if (v === null) return;
    const n = v.trim() === '' ? null : Number(v);
    if (n !== null && !(n >= 0)) { showToast(tr('请输入不小于 0 的数字'), 'err'); return; }
    try { await api(`/team/members/${m.userId}/cap`, 'PATCH', { capAmount: n }); showToast(tr('已保存')); void usage.reload(); } catch (e) { showToast(teamErr(e), 'err'); }
  }

  const cols: Column<UsageMember>[] = [
    { title: tr('成员'), cell: m => (
      <span className="inline-flex items-center gap-2.5 min-w-0 max-w-full"><Avatar name={m.displayName || m.email} size={26} />
        <span className="min-w-0"><span className="block font-medium truncate">{m.displayName || m.email.split('@')[0]}{m.status !== 'active' && <span className="ml-1.5 text-[12px] font-normal text-[var(--lx-text-3)]">{tr('已停用')}</span>}</span><span className="block text-[12.5px] text-[var(--lx-text-3)] truncate">{m.email} · {roleText(m.role)}</span></span></span>) },
    ...(!b.billingDisabled ? [
      { title: tr('5 小时'), cell: (m: UsageMember) => <span className={cx('lx-num', m.fiveHour.exceeded && 'text-[var(--lx-danger)]')}>{pct(m.fiveHour)}</span> },
      { title: tr('7 天'), cell: (m: UsageMember) => <span className={cx('lx-num', m.sevenDay.exceeded && 'text-[var(--lx-danger)]')}>{pct(m.sevenDay)}</span> },
    ] : []),
    { title: tr('本月请求'), cell: m => <span className="lx-num">{m.monthRequests}</span> },
    ...(!b.billingDisabled ? [
      { title: tr('本月用量'), cell: (m: UsageMember) => <span className="lx-num">{money(m.monthCostAmount)}</span> },
      { title: tr('团队额度（已用 / 上限）'), cell: (m: UsageMember) => <span className="lx-num">{money(m.creditUsedMonthAmount)} / {m.creditCapAmount == null ? tr('不限') : money(m.creditCapAmount)}{m.customCap && <span className="ml-1.5 text-[12px] text-[var(--lx-text-3)]">{tr('单独设置')}</span>}</span> },
    ] : []),
  ];

  const numField = (label: string, value: string, set: (v: string) => void, onSave: () => void, changed: boolean, hint: string, suffix: string) => (
    <form className="flex flex-col gap-1.5" onSubmit={e => { e.preventDefault(); onSave(); }}>
      <label className="text-[14px] font-medium" htmlFor={`lx-${label}`}>{label}</label>
      <div className="flex items-center gap-2">
        <input id={`lx-${label}`} type="number" min={0} step="any" className={cx(fieldCls, '!w-32')} value={value} placeholder={tr('不限')} onChange={e => set(e.target.value)} disabled={!canEdit} />
        <span className="text-[13px] text-[var(--lx-text-2)]">{suffix}</span>
        {changed && canEdit && <Button size="sm" type="submit" disabled={saving}>{tr('保存')}</Button>}
      </div>
      <span className="text-[13px] text-[var(--lx-text-2)]">{hint}</span>
    </form>
  );

  return (
    <div className="flex flex-col gap-7">
      {!b.billingDisabled && !b.locked && (
        <section className={cx(panel, 'p-5 flex flex-col gap-4')}>
          <WindowBar label={tr('全队 5 小时')} w={u.windows.fiveHour} sub={tr('{0} 个席位合计', u.seats)} />
          <WindowBar label={tr('全队 7 天')} w={u.windows.sevenDay} sub={tr('{0} 个席位合计', u.seats)} />
        </section>
      )}
      {!b.billingDisabled && (
        <section>
          <Title hint={tr('修改马上生效，已有用量继续计算。')}>{tr('额度怎么分')}</Title>
          <div className="grid gap-3 md:grid-cols-2" role="radiogroup" aria-label={tr('额度怎么分')}>
            {([['member', tr('每人一份'), tr('每位成员都有自己的 5 小时和 7 天额度，互不影响。')], ['shared', tr('全队共用'), tr('把所有席位的额度合在一起，用得多的人可以多用。')]] as const).map(([k, t, d]) => {
              const on = b.quotaMode === k;
              return (
                <button key={k} type="button" role="radio" aria-checked={on} disabled={!canEdit || saving} onClick={() => { if (!on) void save({ quotaMode: k }); }}
                  className={cx('text-left p-4 rounded-xl border bg-[var(--lx-surface)] transition-colors disabled:cursor-default', on ? 'border-[var(--lx-accent)] shadow-[0_0_0_1px_var(--lx-accent)]' : 'border-[var(--lx-border)] enabled:hover:border-[var(--lx-border-strong)]')}>
                  <span className="flex items-center gap-2 text-[15px] font-medium">{t}{on && <Check size={16} className="text-[var(--lx-accent)]" />}</span>
                  <span className="block mt-1 text-[13px] text-[var(--lx-text-2)]">{d}</span>
                </button>
              );
            })}
          </div>
          {b.quotaMode === 'shared' && (
            <div className="mt-4">{numField(tr('单个成员最多可用'), share, setShare, () => save({ sharedMemberPercent: share.trim() ? Math.round(Number(share)) : null }), share !== (b.sharedMemberPercent ? String(b.sharedMemberPercent) : ''), tr('留空表示不限制，任何人都可以用完全队额度。'), tr('% 全队额度'))}</div>
          )}
        </section>
      )}
      {!b.billingDisabled && b.creditAmount !== undefined && (
        <section>
          <Title hint={tr('套餐额度用完后才会使用。不会动用任何成员的个人余额。')}>{tr('团队额度')}</Title>
          <div className={cx(panel, 'p-5 flex flex-col gap-5')}>
            <div className="flex flex-wrap items-center gap-x-8 gap-y-3">
              <Fact label={tr('余额')} value={money(b.creditAmount)} />
              <Fact label={tr('本月已用')} value={money(b.creditUsedMonthAmount ?? 0)} sub={tr('{0} 重新计算', day(b.creditResetAt))} />
            </div>
            <label className="flex items-center gap-3 text-[14px]">
              <Switch checked={b.extraEnabled} label={tr('套餐额度用完后使用团队额度')} onChange={v => { if (canEdit && !saving) void save({ extraEnabled: v }); }} />
              <span className="flex-1">{tr('套餐额度用完后使用团队额度')}</span>
            </label>
            {numField(tr('每位成员每月最多使用'), cap, setCap, () => save({ defaultMemberCapAmount: cap.trim() ? Number(cap) : null }), cap !== (b.defaultMemberCapAmount != null ? String(b.defaultMemberCapAmount) : ''), tr('留空表示不限制。可以在下面给某个成员单独设置。'), currencySymbol())}
          </div>
        </section>
      )}
      <section>
        <Title>{tr('成员用量')}</Title>
        <div className="mb-3"><PrivacyNote text={u.privacy} /></div>
        <div className={cx(panel, 'px-5 py-3')}>
          <RowList columns={cols} rows={u.members} rowKey={m => m.userId}
            actions={canEdit ? m => <button type="button" className="text-[13px] text-[var(--lx-text-2)] hover:text-[var(--lx-text)] underline-offset-4 hover:underline whitespace-nowrap" onClick={() => editCap(m)}>{tr('设上限')}</button> : undefined} />
        </div>
      </section>
    </div>
  );
}

export { Title as SectionTitle, Segment };
