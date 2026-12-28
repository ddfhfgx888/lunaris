// 独立全屏订阅页（仿 ChatGPT / Claude 订阅页设计）：个人/团队切换、月付/年付切换、套餐卡片对比、在线购买、支付方式与自动续费管理、兑换码与常见问题。
import { lang, locale, tr } from '../i18n';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { ArrowLeft, Check, CreditCard, Gift, ShieldCheck, Sparkles } from 'lucide-react';
import { api, ApiError, getHost } from '../lib/api';
import { billingOn, money } from '../lib/money';
import { usePlan, useRefreshPlan } from '../lib/plan';
import { openTeamSettings, useApi } from '../lib/team';
import { isReducedMotion } from '../lib/overlay';
import { Button } from './Button';
import { PurchaseSection } from './PurchasePanel';
import { cx, fieldCls, fieldStyle } from './ui';

type SitePlan = {
  slug: string;
  audience?: 'personal' | 'team';
  name: Record<'zh' | 'en', string>;
  badge?: Record<'zh' | 'en', string>;
  tagline: Record<'zh' | 'en', string>;
  highlight?: boolean;
  priceKind: 'free' | 'amount' | 'contact';
  prices: { period: string; amount: number; symbol: string; currency?: string }[];
  perSeat?: boolean;
  features?: Record<'zh' | 'en', string[]>;
  cta?: { action?: string; url?: string; label?: Record<'zh' | 'en', string> };
};

type RecurringInfo = {
  enabled: boolean;
  portal: boolean;
  status: string;
  cancelAtEnd: boolean;
  paidUntil?: string;
  offers: { name: string; price: string }[];
};

const failMsg = (e: unknown) => (e instanceof ApiError ? e.message : tr('操作失败'));

export function PaymentMethodsCard({ onOpenSubscription }: { onOpenSubscription?: () => void }) {
  const { data: rec } = useApi<RecurringInfo>('/billing/recurring');
  const { data: store } = useApi<{ available: boolean; methods: string[] }>('/payments/store');
  const { plan } = usePlan();
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState('');

  async function openPortal(price?: string) {
    setBusy(true); setErr('');
    try {
      const r = await api<{ url: string }>('/billing/recurring', 'POST', { portal: !price, price });
      getHost().openExternal(r.url);
    } catch (e) {
      setErr(failMsg(e));
    } finally {
      setBusy(false);
    }
  }

  const methodNames: Record<string, string> = {
    alipay: tr('支付宝'),
    wxpay: tr('微信支付'),
    paypal: 'PayPal',
    card: tr('银行卡 / Stripe'),
  };
  const configuredMethods = [
    ...(store?.available ? (store.methods ?? []) : []),
    ...(rec?.enabled ? ['card'] : []),
  ];

  const statusText = rec?.enabled
    ? rec.portal
      ? rec.cancelAtEnd
        ? tr('已绑定自动续费方式，已安排在本周期结束后停止续订')
        : rec.status === 'active'
          ? tr('已开启自动续订，可随时在账单门户更换银行卡或取消续订')
          : rec.status === 'canceled'
            ? tr('自动续订已取消，现有套餐权益持续有效至到期时间')
            : tr('请前往账单门户核对当前绑定的付款方式')
      : plan?.endsAt
        ? tr('当前套餐到期后可绑定银行卡开启自动续订，也支持单次续费。')
        : tr('支持在 Stripe 安全门户绑定银行卡并开启自动续订，随时可一键取消。')
    : store?.available
      ? tr('当前站点已开启在线快捷支付（{0}），下单后自动到账。', configuredMethods.map(m => methodNames[m] ?? m).join(' / '))
      : tr('当前站点暂未开启在线自动扣款通道，可使用兑换码续费或联系管理员。');

  return (
    <div className="rounded-2xl border border-[var(--lx-border)] bg-[var(--lx-card)] p-4 sm:p-5">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-2">
          <CreditCard size={18} className="text-[var(--lx-accent)]" />
          <h3 className="text-[15.5px] font-semibold">{tr('支付方式与自动续费')}</h3>
        </div>
        <div className="flex flex-wrap gap-1.5">
          {configuredMethods.length > 0 ? configuredMethods.map(m => (
            <span key={m} className="px-2 py-0.5 rounded-full text-[11.5px] border border-[var(--lx-border-strong)] bg-[var(--lx-surface)] text-[var(--lx-text-2)]">
              {methodNames[m] ?? m}
            </span>
          )) : (
            <span className="px-2 py-0.5 rounded-full text-[11.5px] bg-[var(--lx-hover)] text-[var(--lx-text-2)]">{tr('兑换码通道')}</span>
          )}
        </div>
      </div>
      <p className="mt-2 text-[13px] text-[var(--lx-text-2)] leading-relaxed">{statusText}</p>
      <div className="mt-3 flex flex-wrap gap-2">
        {rec?.enabled && rec.portal && (
          <Button size="sm" variant="primary" disabled={busy} onClick={() => void openPortal()}>
            {tr('管理绑定卡与取消续订')}
          </Button>
        )}
        {rec?.enabled && !plan?.endsAt && ['', 'expired', 'pending', 'incomplete_expired', 'canceled'].includes(rec.status) && rec.offers.map(o => (
          <Button key={o.price} size="sm" variant="primary" disabled={busy} onClick={() => void openPortal(o.price)}>
            {tr('绑定并自动续订 {0}', o.name)}
          </Button>
        ))}
        {onOpenSubscription && (
          <Button size="sm" onClick={onOpenSubscription}>{tr('前往订阅与购买页')}</Button>
        )}
      </div>
      {err && <div role="alert" className="mt-2 text-xs text-[var(--lx-danger)]">{err}</div>}
    </div>
  );
}

export function SubscriptionPage({ onBack, onChanged, focus }: {
  onBack: () => void;
  onChanged: () => void;
  focus?: 'buy' | 'redeem';
}) {
  const { plan } = usePlan();
  const refreshPlan = useRefreshPlan();
  const [plans, setPlans] = useState<SitePlan[]>([]);
  const [audience, setAudience] = useState<'personal' | 'team'>('personal');
  const [period, setPeriod] = useState<'month' | 'year'>('month');
  const [code, setCode] = useState('');
  const [gifts, setGifts] = useState<{ kind: string; amount: number; code: string; expires: string }[]>([]);
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null);
  const [redeeming, setRedeeming] = useState(false);
  const redeemRef = useRef<HTMLInputElement>(null);
  const buyRef = useRef<HTMLDivElement>(null);

  const l = lang === 'zh-CN' ? 'zh' : 'en';
  const txt = (o?: Record<'zh' | 'en', string>) => o?.[l] || o?.zh || o?.en || '';
  const listOf = (o?: Record<'zh' | 'en', string[]>) => (o?.[l]?.length ? o[l] : o?.zh?.length ? o.zh : o?.en) ?? [];

  const load = useCallback(() => {
    api<{ plans: SitePlan[] }>('/site/plans').then(r => setPlans(r.plans ?? [])).catch(() => {});
    api<{ gifts: typeof gifts }>('/me/gifts').then(r => setGifts(r.gifts ?? [])).catch(() => {});
  }, []);

  useEffect(() => { load(); }, [load]);

  const scrollRedeem = useCallback(() => {
    redeemRef.current?.scrollIntoView({ behavior: isReducedMotion() ? 'auto' : 'smooth', block: 'center' });
    setTimeout(() => redeemRef.current?.focus({ preventScroll: true }), isReducedMotion() ? 40 : 320);
  }, []);

  const scrollBuy = useCallback(() => {
    buyRef.current?.scrollIntoView({ behavior: isReducedMotion() ? 'auto' : 'smooth', block: 'start' });
  }, []);

  useEffect(() => {
    if (focus === 'redeem') {
      const id = setTimeout(scrollRedeem, 120);
      return () => clearTimeout(id);
    }
  }, [focus, scrollRedeem]);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => { if (e.key === 'Escape') onBack(); };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [onBack]);

  const hasTeam = useMemo(() => plans.some(p => p.audience === 'team'), [plans]);
  const visiblePlans = useMemo(() => {
    const filtered = plans.filter(p => (audience === 'team' ? p.audience === 'team' : p.audience !== 'team'));
    const hasYear = filtered.some(p => p.prices.some(x => x.period === 'year'));
    if (!hasYear && period === 'year') return filtered;
    return filtered;
  }, [plans, audience, period]);

  const hasYearly = useMemo(
    () => plans.filter(p => (audience === 'team' ? p.audience === 'team' : p.audience !== 'team')).some(p => p.prices.some(x => x.period === 'year')),
    [plans, audience],
  );

  async function redeem(e: React.FormEvent) {
    e.preventDefault();
    if (!code.trim()) return;
    setRedeeming(true); setMsg(null);
    try {
      const r = await api<any>('/redeem', 'POST', { code: code.trim() });
      const kind = r.kind ?? r.type;
      setMsg({
        ok: true,
        text: r.effect || (kind === 'credits'
          ? tr('已到账 {0} 额外用量积分', money(r.amount ?? r.credits))
          : kind === 'reset'
            ? tr('已重置 5 小时与 7 天配额窗口')
            : tr('已开通套餐「{0}」，到期 {1}', r.plan, new Date(r.endsAt).toLocaleDateString(locale))),
      });
      setCode('');
      refreshPlan();
      onChanged();
      load();
    } catch (x) {
      setMsg({ ok: false, text: failMsg(x) });
    } finally {
      setRedeeming(false);
    }
  }

  if (!billingOn()) return null;

  return (
    <div className="fixed inset-0 z-40 overflow-y-auto bg-[var(--lx-bg)] text-[var(--lx-text)]">
      <header className="sticky top-0 z-10 border-b border-[var(--lx-border)] bg-[var(--lx-bg)]/90 backdrop-blur-md">
        <div className="mx-auto flex h-14 max-w-6xl items-center justify-between px-4 sm:px-6">
          <button
            type="button"
            onClick={onBack}
            className="inline-flex items-center gap-2 rounded-lg px-2.5 py-1.5 text-sm text-[var(--lx-text-2)] hover:bg-[var(--lx-hover)] hover:text-[var(--lx-text)]"
          >
            <ArrowLeft size={16} />
            {tr('返回对话')}
          </button>
          <div className="flex items-center gap-2 text-xs text-[var(--lx-text-2)]">
            {plan?.name && (
              <span className="rounded-full border border-[var(--lx-border-strong)] bg-[var(--lx-surface)] px-2.5 py-1">
                {tr('当前方案：{0}', plan.name)}
                {plan.endsAt ? ` · ${tr('{0} 到期', new Date(plan.endsAt).toLocaleDateString(locale))}` : ''}
              </span>
            )}
            <Button size="sm" variant="quiet" onClick={scrollRedeem}>
              <Gift size={14} className="mr-1" />
              {tr('使用兑换码')}
            </Button>
          </div>
        </div>
      </header>

      <main className="mx-auto max-w-6xl px-4 py-10 sm:px-6 sm:py-14">
        <div className="text-center max-w-2xl mx-auto">
          <div className="inline-flex items-center gap-1.5 rounded-full border border-[var(--lx-border)] bg-[var(--lx-card)] px-3 py-1 text-xs text-[var(--lx-text-2)] mb-4">
            <Sparkles size={13} className="text-[var(--lx-accent)]" />
            {tr('升级订阅 · 解锁更高额度与旗舰模型')}
          </div>
          <h1 className="lx-serif text-3xl sm:text-5xl tracking-tight">{tr('选择适合你的方案')}</h1>
          <p className="mt-3 text-sm sm:text-base text-[var(--lx-text-2)]">
            {tr('网页版、Windows、macOS 与 Android 共享同一订阅权益与滚动窗口配额，随时可升级或使用兑换码。')}
          </p>

          {(hasTeam || hasYearly) && (
            <div className="mt-6 flex flex-wrap items-center justify-center gap-3">
              {hasTeam && (
                <div className="inline-flex rounded-full bg-[var(--lx-hover)] p-1" role="tablist" aria-label={tr('方案类型')}>
                  {([['personal', tr('个人方案')], ['team', tr('团队方案')]] as const).map(([k, label]) => (
                    <button
                      key={k}
                      type="button"
                      role="tab"
                      aria-selected={audience === k}
                      onClick={() => setAudience(k)}
                      className={cx('rounded-full px-4 py-1.5 text-sm font-medium transition-colors', audience === k ? 'bg-[var(--lx-surface)] text-[var(--lx-text)] shadow-sm' : 'text-[var(--lx-text-2)]')}
                    >
                      {label}
                    </button>
                  ))}
                </div>
              )}
              {hasYearly && (
                <div className="inline-flex rounded-full bg-[var(--lx-hover)] p-1" role="tablist" aria-label={tr('计费周期')}>
                  {([['month', tr('按月付')], ['year', tr('按年付')]] as const).map(([k, label]) => (
                    <button
                      key={k}
                      type="button"
                      role="tab"
                      aria-selected={period === k}
                      onClick={() => setPeriod(k)}
                      className={cx('rounded-full px-4 py-1.5 text-sm font-medium transition-colors', period === k ? 'bg-[var(--lx-surface)] text-[var(--lx-text)] shadow-sm' : 'text-[var(--lx-text-2)]')}
                    >
                      {label}
                    </button>
                  ))}
                </div>
              )}
            </div>
          )}
        </div>

        {/* 套餐对比卡片 */}
        {visiblePlans.length > 0 && (
          <section className={cx('mt-10 grid gap-5', visiblePlans.length <= 2 ? 'md:grid-cols-2 max-w-4xl mx-auto' : visiblePlans.length === 3 ? 'md:grid-cols-3' : 'md:grid-cols-2 lg:grid-cols-4')}>
            {visiblePlans.map((p, idx) => {
              const isCurrent = !!plan && !plan.team && (p.slug ? plan.slug === p.slug : plan.name === p.name.zh);
              const priceObj = p.prices.find(x => x.period === period) ?? p.prices[0];
              const priceMain = p.priceKind === 'free'
                ? tr('免费')
                : priceObj
                  ? money(priceObj.amount, { sym: priceObj.symbol })
                  : tr('咨询价格');
              const priceSuffix = p.priceKind === 'amount' && priceObj
                ? ` / ${p.perSeat ? tr('席位 / ') : ''}${priceObj.period === 'year' ? tr('年') : tr('月')}`
                : '';
              const feats = listOf(p.features);
              return (
                <article
                  key={p.slug || idx}
                  className={cx(
                    'flex flex-col rounded-2xl border p-6 transition-shadow',
                    p.highlight
                      ? 'border-[var(--lx-accent)] bg-[var(--lx-surface)] shadow-md ring-1 ring-[var(--lx-accent)]/25'
                      : 'border-[var(--lx-border)] bg-[var(--lx-card)]',
                  )}
                >
                  <div className="flex items-center justify-between gap-2">
                    <h2 className="text-xl font-semibold">{txt(p.name)}</h2>
                    {isCurrent ? (
                      <span className="rounded-full bg-[var(--lx-accent)] px-2.5 py-0.5 text-[11px] font-medium text-[var(--lx-accent-fg)]">{tr('当前方案')}</span>
                    ) : txt(p.badge) ? (
                      <span className="rounded-full bg-[var(--lx-hover)] px-2.5 py-0.5 text-[11px] font-medium text-[var(--lx-text-2)]">{txt(p.badge)}</span>
                    ) : null}
                  </div>
                  <p className="mt-1.5 text-sm text-[var(--lx-text-2)] min-h-[40px]">{txt(p.tagline)}</p>
                  <div className="mt-4 flex items-baseline gap-1">
                    <span className="lx-serif text-3xl font-medium">{priceMain}</span>
                    {priceSuffix && <span className="text-xs text-[var(--lx-text-2)]">{priceSuffix}</span>}
                  </div>
                  <div className="mt-5">
                    {p.audience === 'team' ? (
                      <Button variant={p.highlight ? 'primary' : 'quiet'} className="w-full" onClick={() => { onBack(); openTeamSettings('billing'); }}>
                        {tr('前往团队账单开通')}
                      </Button>
                    ) : isCurrent ? (
                      <Button className="w-full" onClick={scrollBuy}>{tr('续费或加购额度')}</Button>
                    ) : (
                      <Button variant={p.highlight ? 'primary' : 'quiet'} className="w-full" onClick={scrollBuy}>
                        {p.priceKind === 'free' ? tr('默认基础方案') : tr('立即升级 {0}', txt(p.name))}
                      </Button>
                    )}
                  </div>
                  {feats.length > 0 && (
                    <ul className="mt-6 flex-1 space-y-2.5 border-t border-[var(--lx-border)] pt-5 text-[13.5px]">
                      {feats.map((item, fi) => (
                        <li key={fi} className="flex items-start gap-2 text-[var(--lx-text-2)]">
                          <Check size={15} className="mt-0.5 shrink-0 text-[var(--lx-accent)]" />
                          <span>{item}</span>
                        </li>
                      ))}
                    </ul>
                  )}
                </article>
              );
            })}
          </section>
        )}

        {/* 在线购买与我的订单 */}
        <section ref={buyRef} className="mt-12 rounded-2xl border border-[var(--lx-border)] bg-[var(--lx-surface)] p-5 sm:p-6">
          <div className="flex items-center justify-between gap-2 mb-1">
            <h2 className="text-lg font-semibold">{tr('在线开通、续费与加购')}</h2>
            <span className="inline-flex items-center gap-1 text-xs text-[var(--lx-text-2)]">
              <ShieldCheck size={14} className="text-emerald-600 dark:text-emerald-400" />
              {tr('支付完成后自动实时到账')}
            </span>
          </div>
          <PurchaseSection onPaid={() => { refreshPlan(); onChanged(); load(); }} onRedeem={scrollRedeem} />
        </section>

        {/* 支付方式与自动续费 */}
        <section className="mt-6">
          <PaymentMethodsCard />
        </section>

        {/* 兑换码 */}
        <section className="mt-6 rounded-2xl border border-[var(--lx-border)] bg-[var(--lx-card)] p-5 sm:p-6">
          <h2 className="text-lg font-semibold flex items-center gap-2">
            <Gift size={18} className="text-[var(--lx-accent)]" />
            {tr('使用兑换码开通或充值')}
          </h2>
          <p className="mt-1 text-sm text-[var(--lx-text-2)]">
            {tr('支持套餐激活码、额外用量积分码与配额重置卡，兑换后即时生效。')}
          </p>
          {gifts.length > 0 && (
            <div className="mt-3 flex flex-wrap gap-2">
              {gifts.map(g => (
                <button
                  key={g.code}
                  type="button"
                  onClick={() => setCode(g.code)}
                  className="rounded-lg border border-[var(--lx-accent)]/40 bg-[var(--lx-accent)]/10 px-3 py-1.5 text-xs text-[var(--lx-text)] hover:bg-[var(--lx-accent)]/15"
                >
                  {g.kind === 'credits' ? tr('专属赠礼 · {0} 积分', money(g.amount)) : tr('专属额度重置卡')} · {tr('点击填入')}
                </button>
              ))}
            </div>
          )}
          <form onSubmit={redeem} className="mt-3 flex flex-wrap gap-2 max-w-lg">
            <input
              ref={redeemRef}
              value={code}
              onChange={e => setCode(e.target.value)}
              placeholder={tr('输入兑换码')}
              aria-label={tr('兑换码')}
              required
              className={cx(fieldCls, 'flex-1 min-w-[200px]')}
              style={{ ...fieldStyle, height: 40 }}
            />
            <Button type="submit" variant="primary" disabled={redeeming}>
              {redeeming ? tr('兑换中…') : tr('立即兑换')}
            </Button>
          </form>
          {msg && <div role="status" className={cx('mt-2 text-sm', msg.ok ? 'text-emerald-600 dark:text-emerald-400' : 'text-[var(--lx-danger)]')}>{msg.text}</div>}
        </section>

        {/* 订阅常见说明 */}
        <section className="mt-10 grid gap-4 sm:grid-cols-3 text-sm">
          <div className="rounded-xl border border-[var(--lx-border)] p-4">
            <div className="font-medium">{tr('滚动窗口配额')}</div>
            <p className="mt-1 text-xs text-[var(--lx-text-2)] leading-relaxed">{tr('按最近 5 小时与 7 天双窗口统计并随时间平滑恢复，剩余比例透明可见。')}</p>
          </div>
          <div className="rounded-xl border border-[var(--lx-border)] p-4">
            <div className="font-medium">{tr('多端权益同步')}</div>
            <p className="mt-1 text-xs text-[var(--lx-text-2)] leading-relaxed">{tr('同一账号在网页版、Windows、macOS 与 Android 立即同步新套餐与额外用量积分。')}</p>
          </div>
          <div className="rounded-xl border border-[var(--lx-border)] p-4">
            <div className="font-medium">{tr('到期无损保留')}</div>
            <p className="mt-1 text-xs text-[var(--lx-text-2)] leading-relaxed">{tr('套餐到期后自动回落至默认档位，所有历史对话、项目与文件均完整保留。')}</p>
          </div>
        </section>
      </main>
    </div>
  );
}
