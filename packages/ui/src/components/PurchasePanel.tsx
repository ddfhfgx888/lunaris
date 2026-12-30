// 设置 → 套餐与账单 → 购买（侧边栏“升级套餐”、账户菜单、限额提示都直达这里）：价目（套餐订阅 / 积分包 / 重置卡）、选择支付宝或微信、下单后显示二维码（桌面宽度）或跳转按钮（手机宽度），
// 每 2 秒轮询订单状态，成功后刷新套餐与余额；下方是我的订单与购买须知。接口见 api/CHANGES.md 第 71 节。
import { locale, tr } from '../i18n';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { api, ApiError } from '../lib/api';
import { useRefreshPlan } from '../lib/plan';
import { qrSvg } from '../lib/qrcode';
import { safePaymentUrl } from '../lib/safeUrl';
import { Button } from './Button';
import { openSupport } from './SupportWidget';
import { Modal, cx } from './ui';

type StoreItem = {
  id: string; kind: 'plan_subscription' | 'credits_pack' | 'reset_card'; name: string; description: string; effect: string; price: string; priceCents: number;
  pay: string; payCents: number; saleEnds?:string; personalDiscount?:boolean; firstOrder: boolean; listPriceCents: number | null; limitReached: boolean; soldOut: boolean; perUserLimit: number;
  planName?: string; planDays?: number; faceAmount?: number; bonusAmount?: number;
};
type Store = { available: boolean; methods: string[]; items: StoreItem[]; notice: string; orderExpireMinutes: number };
export type PayOrder = {
  id: string; outTradeNo: string; status: string; method: string; kind: string; itemName: string; amount: string; amountCents: number; expiresAt: string; createdAt: string;
  paidAt?: string | null; payUrl?: string; qrcode?: string; urlscheme?: string; effect?: string; message?: string; late?: boolean; refundCents?: number; mode?: string;
  /** 可能已经收到钱，正等管理员核对：停止等待，不要让用户再付 */
  underReview?: boolean;
};

const KIND_TITLE: Record<string, string> = { plan_subscription: tr('套餐订阅'), credits_pack: tr('额外用量积分包'), reset_card: tr('用量重置卡') };
export const METHOD_NAME: Record<string, string> = { alipay: tr('支付宝'), wxpay: tr('微信支付') };
const STATUS_NAME: Record<string, string> = { pending: tr('待支付'), paid: tr('已支付'), closed: tr('已关闭'), refunding: tr('退款中'), refunded: tr('已退款'), failed: tr('处理中') };
const failMsg = (e: unknown) => (e instanceof ApiError ? e.message : e instanceof TypeError ? tr('网络错误，请稍后再试') : tr('操作失败'));
export const isNarrow = () => typeof window !== 'undefined' && window.matchMedia?.('(max-width: 767px)').matches;

// GET /payments/store 缓存 60 秒：侧边栏、账户菜单据此决定显示“升级套餐”还是“购买暂未开放，可用兑换码”。请求失败按“未开放”处理，不报错。
let storeCache: { at: number; p: Promise<Store | null> } | null = null;
export function fetchStore(force = false): Promise<Store | null> {
  if (force || !storeCache || Date.now() - storeCache.at > 60_000) storeCache = { at: Date.now(), p: api<Store>('/payments/store').catch(() => null) };
  return storeCache.p;
}
/** 在线购买是否已开放：null = 还在读取；false = 支付渠道未配置 / 未启用 / 没有可买的商品 */
export function usePayAvailable(): boolean | null {
  const [v, setV] = useState<boolean | null>(null);
  useEffect(() => { let on = true; fetchStore().then(s => { if (on) setV(!!s?.available); }); return () => { on = false; }; }, []);
  return v;
}
export const PAY_OFF_TEXT = tr('购买暂未开放，可使用兑换码');

/** onRedeem：购买未开放时“使用兑换码”按钮，滚到兑换码输入框 */
export function PurchaseSection({ onPaid, onRedeem }: { onPaid: () => void; onRedeem?: () => void }) {
  const [store, setStore] = useState<Store | null | undefined>(undefined);
  const [orders, setOrders] = useState<PayOrder[]>([]);
  const [err, setErr] = useState('');
  const [active, setActive] = useState<PayOrder | null>(null);
  const [busy, setBusy] = useState('');
  const refreshPlan = useRefreshPlan();
  const load = useCallback(() => {
    fetchStore(true).then(setStore);
    api<{ data: PayOrder[] }>('/payments/orders').then(r => setOrders(r.data)).catch(() => {});
  }, []);
  useEffect(load, [load]);
  // 从支付 App 或别的标签页回来时重新读取订单，避免还显示待支付
  useEffect(() => {
    const back = () => { if (document.visibilityState === 'visible') load(); };
    document.addEventListener('visibilitychange', back);
    return () => document.removeEventListener('visibilitychange', back);
  }, [load]);
  // 从支付页跳回（?payOrder=<id>）：继续轮询这笔订单
  useEffect(() => {
    if (typeof location === 'undefined') return;
    const qs = new URLSearchParams(location.search);
    const id = qs.get('payOrder');
    if (!id) return;
    qs.delete('payOrder');
    const s = qs.toString();
    history.replaceState(null, '', location.pathname + (s ? `?${s}` : '') + location.hash);
    api<PayOrder>(`/payments/orders/${encodeURIComponent(id)}`).then(setActive).catch(() => {});
  }, []);

  async function buy(item: StoreItem, method: string) {
    setErr(''); setBusy(item.id + method);
    try {
      const returnTo = typeof location !== 'undefined' && location.protocol.startsWith('http') ? location.pathname + location.search : undefined;
      const o = await api<PayOrder>('/payments/orders', 'POST', { itemId: item.id, method, device: isNarrow() ? 'mobile' : 'pc', ...(returnTo ? { returnTo } : {}) });
      setActive(o); load();
    } catch (e) { setErr(failMsg(e)); } finally { setBusy(''); }
  }

  const groups = useMemo(() => {
    const g: Record<string, StoreItem[]> = {};
    for (const it of store?.items ?? []) (g[it.kind] ??= []).push(it);
    return Object.entries(g);
  }, [store]);
  if (store === undefined) return <div className="mt-3 text-[13px] text-[var(--lx-text-2)]">{tr('正在读取可购买的套餐…')}</div>;
  const open = !!store?.available;

  return (
    <div className="mt-3">
      {!open && (
        <div className="p-4 rounded-xl border border-dashed border-[var(--lx-border-strong)] flex flex-wrap items-center gap-3" role="status">
          <div className="flex-1 min-w-[200px]">
            <div className="text-[15px] font-medium">{PAY_OFF_TEXT}</div>
            <div className="text-[13px] text-[var(--lx-text-2)] mt-0.5">{tr('在线支付（支付宝 / 微信）即将开放。现在可以用兑换码开通套餐、充值额外用量积分或重置用量窗口；兑换码由管理员发放。')}</div>
          </div>
          {onRedeem && <Button variant="primary" size="sm" onClick={onRedeem}>{tr('使用兑换码')}</Button>}
        </div>
      )}
      {open && groups.map(([kind, items]) => (
        <div key={kind} className="mt-3">
          <div className="text-[13px] text-[var(--lx-text-2)] mb-2">{KIND_TITLE[kind] ?? kind}</div>
          <div className="grid gap-3 sm:grid-cols-2">
            {items.map(it => {
              const off = it.limitReached || it.soldOut;
              return (
                <div key={it.id} className="p-4 rounded-xl bg-[var(--lx-card)] flex flex-col gap-2">
                  <div className="flex items-start gap-2">
                    <div className="flex-1 min-w-0">
                      <div className="text-[15px] font-medium">{it.name}</div>
                      <div className="text-[13px] text-[var(--lx-text-2)] mt-0.5">{it.effect}</div>
                      {it.description && <div className="text-[12px] text-[var(--lx-text-3)] mt-0.5">{it.description}</div>}
                    </div>
                    <div className="text-right shrink-0">
                      <div className="lx-serif text-xl">¥{it.pay}</div>
                      {it.saleEnds?<div className="text-xs text-[var(--lx-accent)]">{tr('限时特价至 {0}',new Date(it.saleEnds).toLocaleString())}</div>:(it.personalDiscount||it.firstOrder) && <div className="text-[11px] text-[var(--lx-accent)]">{it.personalDiscount?tr('专属优惠'):tr('首单价')}</div>}
                      {(it.saleEnds || it.personalDiscount || it.firstOrder || it.listPriceCents != null) && <div className="text-[11px] text-[var(--lx-text-3)] line-through">¥{it.saleEnds||it.personalDiscount||it.firstOrder ? it.price : ((it.listPriceCents ?? 0) / 100).toFixed(2)}</div>}
                    </div>
                  </div>
                  {off ? <div className="text-[12px] text-[var(--lx-text-2)]">{it.soldOut ? tr('已售罄') : tr('已达到每人限购（{0} 次）', it.perUserLimit)}</div> : (
                    <div className="flex flex-wrap gap-2">
                      {store!.methods.map(m => (
                        <Button key={m} size="sm" variant={m === store!.methods[0] ? 'primary' : 'quiet'} disabled={!!busy} onClick={() => buy(it, m)}>
                          {busy === it.id + m ? tr('正在下单…') : METHOD_NAME[m] ?? m}
                        </Button>
                      ))}
                    </div>
                  )}
                </div>
              );
            })}
          </div>
        </div>
      ))}
      {err && <div className="text-sm text-[var(--lx-danger)] mt-2">{err}</div>}
      {open && store?.notice && (
        <div className="mt-3 text-[12px] text-[var(--lx-text-2)] whitespace-pre-line p-3 rounded-lg border border-[var(--lx-border)]"><span className="font-medium">{tr('购买须知')}</span>{'\n'}{store.notice}</div>
      )}
      {orders.length > 0 && <>
        <h3 className="text-[16px] font-semibold mt-7 mb-1">{tr('我的订单')}</h3>
        <div>
          {orders.map(o => (
            <div key={o.id} className="text-sm py-2 border-t border-[var(--lx-border)] flex flex-wrap items-center gap-x-3 gap-y-1">
              <span className="flex-1 min-w-[160px]">{o.itemName} · ¥{o.amount} · {METHOD_NAME[o.method] ?? o.method}</span>
              <span className={cx('text-[13px]', o.status === 'paid' ? 'text-[var(--lx-success)]' : 'text-[var(--lx-text-2)]')}>{o.underReview ? tr('核对中') : STATUS_NAME[o.status] ?? o.status}{o.refundCents ? tr('（已退 ¥{0}）', (o.refundCents / 100).toFixed(2)) : ''}</span>
              <span className="text-[12px] text-[var(--lx-text-3)] whitespace-nowrap">{new Date(o.createdAt).toLocaleString(locale, { hour12: false, month: 'numeric', day: 'numeric', hour: '2-digit', minute: '2-digit' })}</span>
              {o.status === 'pending' && !o.underReview && new Date(o.expiresAt) > new Date() && <button type="button" className="text-[13px] underline-offset-4 hover:underline" onClick={() => setActive(o)}>{tr('继续支付')}</button>}
              <span className="w-full text-[11px] text-[var(--lx-text-3)] font-mono">{o.outTradeNo}</span>
            </div>
          ))}
        </div>
      </>}
      {active && <PayDialog order={active} onClose={() => { setActive(null); load(); }} onPaid={() => { load(); refreshPlan(); onPaid(); }} />}
    </div>
  );
}

export function PayDialog({ order: init, onClose, onPaid }: { order: PayOrder; onClose: () => void; onPaid: () => void }) {
  const [o, setO] = useState(init);
  const [now, setNow] = useState(Date.now());
  const paidOnce = useRef(false);
  const narrow = isNarrow();
  const review = !!o.underReview;
  // 轮询：待支付时每 2 秒一次（服务端会节流地主动查单）；管理员核对期间放慢到 15 秒
  useEffect(() => {
    if (o.status !== 'pending' && !review) return;
    const t = setInterval(() => {
      setNow(Date.now());
      api<PayOrder>(`/payments/orders/${o.id}`).then(n => setO(prev => ({ ...prev, ...n }))).catch(() => {});
    }, review ? 15_000 : 2000);
    return () => clearInterval(t);
  }, [o.id, o.status, review]);
  useEffect(() => {
    if (o.status === 'paid' && !paidOnce.current) { paidOnce.current = true; onPaid(); }
  }, [o.status, onPaid]);
  const left = Math.max(0, Math.floor((new Date(o.expiresAt).getTime() - now) / 1000));
  const expired = o.status === 'pending' && left === 0;
  const qrText = o.qrcode || (!narrow ? o.payUrl : '');
  const svg = useMemo(() => { try { return qrText ? qrSvg(qrText, 220) : ''; } catch { return ''; } }, [qrText]);
  const appLink = o.urlscheme || o.payUrl;
  const methodName = METHOD_NAME[o.method] ?? o.method;
  const [err, setErr] = useState('');
  // 取消没成功时订单仍可付款：保留窗口并说明，不能当作已取消
  const cancel = async () => {
    setErr('');
    try { await api(`/payments/orders/${o.id}/cancel`, 'POST'); onClose(); } catch (e) {
      setErr(tr('取消没有成功：{0}', failMsg(e)));
      api<PayOrder>(`/payments/orders/${o.id}`).then(n => setO(p => ({ ...p, ...n }))).catch(() => {});
    }
  };
  return (
    <Modal title={tr('{0}付款', methodName)} onClose={onClose}>
      <div className="flex flex-col items-center text-center gap-3">
        <div className="text-sm text-[var(--lx-text-2)]">{o.itemName}</div>
        <div className="lx-serif text-3xl">¥{o.amount}</div>
        {review && <>
          <div role="status" className="text-[15px] font-medium">{tr('付款正在核对')}</div>
          <div className="text-sm text-[var(--lx-text-2)]">{tr('管理员正在核对这笔付款，请不要再次付款。处理完后，订单状态会自动更新。')}</div>
          <div className="flex gap-2">
            <Button size="sm" variant="primary" onClick={onClose}>{tr('知道了')}</Button>
            <Button size="sm" onClick={() => { onClose(); openSupport({ category: 'billing', source: 'billing', prefill: tr('请帮我核对一下订单 {0} 的支付状态。', o.outTradeNo) }); }}>{tr('联系客服核对订单')}</Button>
          </div>
        </>}
        {!review && o.status === 'pending' && !expired && <>
          {!narrow && svg && <>
            <div className="p-2 bg-white rounded-lg" aria-label={tr('付款二维码')} dangerouslySetInnerHTML={{ __html: svg }} />
            <div className="text-[13px] text-[var(--lx-text-2)]">{tr('请用')}{o.method === 'wxpay' ? tr('微信') : tr('支付宝')}{tr('扫一扫完成付款')}</div>
          </>}
          {(narrow || !svg) && safePaymentUrl(appLink) && (
            <a href={safePaymentUrl(appLink)} target={o.urlscheme ? undefined : '_blank'} rel="noreferrer"
              className="inline-flex items-center justify-center h-10 px-5 rounded-lg bg-[var(--lx-text)] text-[var(--lx-bg)] text-sm font-medium">
              {narrow ? tr('打开{0}付款', o.method === 'wxpay' ? tr('微信') : tr('支付宝')) : tr('前往支付页面')}
            </a>
          )}
          {!narrow && svg && safePaymentUrl(o.payUrl) && o.payUrl !== qrText && <a href={safePaymentUrl(o.payUrl)} target="_blank" rel="noreferrer" className="text-[13px] underline-offset-4 hover:underline text-[var(--lx-text-2)]">{tr('在浏览器中打开支付页面')}</a>}
          {narrow && o.method === 'alipay' && /MicroMessenger/i.test(navigator.userAgent) && <div className="text-[12px] text-[var(--lx-warning)]">{tr('微信内无法打开支付宝，请在浏览器中打开本页面。')}</div>}
          <div className="text-[12px] text-[var(--lx-text-3)]">{tr('剩余 ')}{Math.floor(left / 60)}:{String(left % 60).padStart(2, '0')}{tr(' · 付款后自动到账，请勿关闭本窗口')}</div>
          <div className="flex gap-2">
            <Button size="sm" onClick={() => api<PayOrder>(`/payments/orders/${o.id}`).then(n => setO(p => ({ ...p, ...n }))).catch(() => {})}>{tr('我已付款，刷新状态')}</Button>
            <Button size="sm" variant="ghost" onClick={cancel}>{tr('取消订单')}</Button>
          </div>
          {err && <div role="alert" className="text-[13px] text-[var(--lx-danger)]">{err}</div>}
        </>}
        {o.status === 'paid' && <>
          <div className="text-[15px] text-[var(--lx-success)] font-medium">{tr('支付成功')}</div>
          <div className="text-sm">{o.effect || tr('已到账')}</div>
          <Button variant="primary" onClick={onClose}>{tr('完成')}</Button>
        </>}
        {!review && (expired || o.status === 'closed') && <>
          <div className="text-sm text-[var(--lx-text-2)]">{o.message || tr('订单已关闭或已过期。如果你已经付款，系统会在核对后自动到账；也可以联系客服并附上订单号核对。')}</div>
          <div className="flex gap-2">
            <Button size="sm" variant="primary" onClick={() => { onClose(); openSupport({ category: 'billing', source: 'billing', prefill: tr('请帮我核对一下订单 {0} 的支付状态。', o.outTradeNo) }); }}>{tr('联系客服核对订单')}</Button>
            <Button size="sm" onClick={onClose}>{tr('关闭')}</Button>
          </div>
        </>}
        {!review && o.status === 'failed' && <>
          <div className="text-sm text-[var(--lx-warning)]">{o.message}</div>
          <Button size="sm" onClick={() => { onClose(); openSupport({ category: 'billing', source: 'billing', prefill: tr('我的订单 {0} 支付后发放异常，请协助处理。', o.outTradeNo) }); }}>{tr('联系客服处理')}</Button>
        </>}
        {['refunding', 'refunded'].includes(o.status) && <div className="text-sm text-[var(--lx-text-2)]">{tr('该订单')}{STATUS_NAME[o.status]}{tr('。')}</div>}
        <div className="text-[11px] text-[var(--lx-text-3)] font-mono">{tr('订单号 ')}{o.outTradeNo}</div>
        {o.status === 'paid' && <div className="text-[12px] text-[var(--lx-text-3)]">{tr('余额与套餐已刷新')}{o.effect ? '' : tr('，当前额外用量积分见上方')}</div>}
      </div>
    </Modal>
  );
}

/** 账单记录里“购买”流水的文字 */
export const purchaseLedgerText: Record<string, string> = { purchase: tr('购买'), refund: tr('退款回收') };
