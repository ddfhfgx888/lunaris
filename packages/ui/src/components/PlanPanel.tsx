// 套餐 / 用量展示：5 小时与 7 天两条滚动窗口进度、图片额度、额外用量积分与开关、限额提示。
// 数据来自 GET /me/plan（见 api/CHANGES.md 第 37 节），由 App 通过 PlanCtx 提供。
import { lang, locale, tr } from '../i18n';
import { useEffect, useState } from 'react';
import { api, ApiError } from '../lib/api';
import { billingOn, money } from '../lib/money';
import { isTopPlan, openUpgrade, usePlan, useRefreshPlan, type ImageWindow, type LimitWindow, type PlanInfo } from '../lib/plan';
import { Button } from './Button';
import { Switch, cx } from './ui';

const hm = (d: Date) => d.toLocaleTimeString(locale, { hour12: false, hour: '2-digit', minute: '2-digit' });

/** 恢复时间：今天 / 明天 + 时分，更远的带日期 */
export function fmtAt(iso?: string | null): string {
  if (!iso) return '';
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return '';
  const day = (x: Date) => new Date(x.getFullYear(), x.getMonth(), x.getDate()).getTime();
  const diff = Math.round((day(d) - day(new Date())) / 86_400_000);
  if (diff === 0) return tr('今天 {0}', hm(d));
  if (diff === 1) return tr('明天 {0}', hm(d));
  return tr('{0} 月 {1} 日 {2}', d.getMonth() + 1, d.getDate(), hm(d));
}

/** 距离某时刻还有多久（“约 2 小时 10 分钟后”） */
export function fmtIn(iso?: string | null): string {
  if (!iso) return '';
  const ms = new Date(iso).getTime() - Date.now();
  if (!Number.isFinite(ms)) return '';
  if (ms <= 60_000) return tr('马上');
  const m = Math.round(ms / 60_000);
  if (m < 60) return tr('约 {0} 分钟后', m);
  const h = Math.floor(m / 60);
  if (h < 48) return tr('约 {0} 小时{1}后', h, m % 60 ? tr(' {0} 分钟', m % 60) : '');
  return tr('约 {0} 天后', Math.round(h / 24));
}

const barColor = (p: number) => (p >= 0.9 ? 'var(--lx-danger)' : p >= 0.7 ? 'var(--lx-warning)' : 'var(--lx-accent)');

/** 一条窗口配额进度：长条百分比（剩余比例）+ 双段「原有 / 翻倍」视觉分段 + 恢复时间提示（用户侧不暴露具体金额） */
export function WindowBar({ label, w, sub }: { label: string; w: LimitWindow; sub?: string }) {
  const pct = w.unlimited ? 0 : Math.min(1, Math.max(0, w.percent));
  const usedPct = w.exceeded ? 100 : Math.min(99, Math.floor(pct * 100));
  const remPct = Math.max(0, 100 - usedPct);
  const bonus = w.bonusAmount ?? 0;
  const base = Math.max(0, w.limitAmount - bonus);
  const inferredBoostPct = bonus > 0 && base > 0 ? Math.round((bonus / base) * 100) : 0;
  const boostPct = w.boostPercent && w.boostPercent > 0 ? w.boostPercent : inferredBoostPct;
  const hasBoost = !w.unlimited && boostPct > 0;
  const baseShare = hasBoost ? (100 / (100 + boostPct)) * 100 : 100;
  const bonusShare = hasBoost ? 100 - baseShare : 0;
  const multLabel = ((100 + boostPct) / 100).toFixed(boostPct % 100 === 0 ? 0 : 1);
  // 剩余条按「先消耗基础段，再消耗翻倍加成段」拆分展示，让用户一眼看清基础与翻倍两段剩余容量
  const usedInBase = Math.min(pct * 100, baseShare);
  const usedInBonus = Math.max(0, pct * 100 - baseShare);
  const baseRemWidth = Math.max(0, baseShare - usedInBase);
  const bonusRemWidth = Math.max(0, bonusShare - usedInBonus);
  return (
    <div>
      <div className="flex flex-wrap items-center gap-2 text-[14px]">
        <span className="font-medium">{label}</span>
        {sub && <span className="text-[var(--lx-text-2)] text-[12.5px]">{sub}</span>}
        {hasBoost && (
          <span className="inline-flex items-center gap-1 px-2 h-5 rounded-full text-[11px] font-semibold bg-emerald-500/15 text-emerald-700 dark:text-emerald-300 border border-emerald-500/30">
            {boostPct === 100 ? tr('2× 限时翻倍') : tr('{0}× 临时加成 (+{1}%)', multLabel, boostPct)}
          </span>
        )}
        <span className={cx('ml-auto tabular-nums font-semibold', w.exceeded ? 'text-[var(--lx-danger)]' : 'text-[var(--lx-text)]')}>
          {w.unlimited ? tr('不限额') : w.exceeded ? tr('剩余 0%') : tr('剩余 {0}%', remPct)}
        </span>
      </div>
      {!w.unlimited && (
        <div
          className="relative mt-2 h-3 rounded-full bg-[var(--lx-hover)] overflow-hidden flex items-stretch"
          role="progressbar"
          aria-label={tr('{0}配额', label)}
          aria-valuemin={0}
          aria-valuemax={100}
          aria-valuenow={remPct}
        >
          {/* 原有基础段 */}
          <div className="relative h-full bg-[var(--lx-hover)] overflow-hidden" style={{ width: `${baseShare}%` }}>
            <div
              className="h-full transition-all duration-300 ease-[var(--lx-ease-out)]"
              style={{
                width: baseShare > 0 ? `${Math.min(100, (baseRemWidth / baseShare) * 100)}%` : '0%',
                background: barColor(pct),
              }}
            />
          </div>
          {/* 分隔缝 + 临时翻倍/加成段 */}
          {hasBoost && (
            <>
              <div className="w-[2px] shrink-0 bg-[var(--lx-surface)] z-10" />
              <div className="relative h-full bg-emerald-500/15 overflow-hidden" style={{ width: `${bonusShare}%` }}>
                <div
                  className="h-full transition-all duration-300 ease-[var(--lx-ease-out)] bg-gradient-to-r from-emerald-500 to-teal-400"
                  style={{
                    width: bonusShare > 0 ? `${Math.min(100, (bonusRemWidth / bonusShare) * 100)}%` : '0%',
                  }}
                />
              </div>
            </>
          )}
        </div>
      )}
      {hasBoost && (
        <div className="mt-1.5 flex flex-wrap items-center gap-x-3 gap-y-1 text-[11.5px] text-[var(--lx-text-2)]">
          <span className="inline-flex items-center gap-1.5">
            <span className="h-2 w-2 rounded-full" style={{ background: barColor(pct) }} />
            {tr('原有基础')}
          </span>
          <span className="inline-flex items-center gap-1.5 text-emerald-700 dark:text-emerald-300 font-medium">
            <span className="h-2 w-2 rounded-full bg-emerald-500" />
            {boostPct === 100 ? tr('翻倍加成 (+100%)') : tr('临时加成 (+{0}%)', boostPct)}
          </span>
          {w.bonusUntil && <span className="ml-auto text-[var(--lx-text-3)]">{tr('{0} 到期', fmtAt(w.bonusUntil))}</span>}
        </div>
      )}
      <div className="mt-1.5 flex flex-wrap items-center gap-2 text-[12px] text-[var(--lx-text-2)]">
        {!w.unlimited && (
          <span className="tabular-nums shrink-0 whitespace-nowrap">
            {w.exceeded ? <span className="text-[var(--lx-danger)] font-medium">{tr('已用完')}</span> : tr('已用 {0}%', usedPct)}
          </span>
        )}
        <span className="ml-auto text-right">
          {w.resetAt ? tr('重置提示：{0} 恢复（{1}）', fmtAt(w.resetAt), fmtIn(w.resetAt)) : tr('当前窗口满额可用')}
        </span>
      </div>
    </div>
  );
}

function ImageRow({ label, win, name }: { label: string; win?: ImageWindow; name: string }) {
  if (!win) return null;
  let text: React.ReactNode;
  if (win.unavailable) text = <span className="text-[var(--lx-text-3)]">{tr('当前套餐不含')}</span>;
  else if (win.unlimited) text = <span>{tr('不限（已用 ')}{win.used}{tr(' 张）')}</span>;
  else text = <span className={cx('tabular-nums', (win.remaining ?? 0) <= 0 && 'text-[var(--lx-danger)]')}>{tr('剩余 ')}{win.remaining ?? Math.max(0, win.limit - win.used)} / {win.limit}{tr(' 张')}{win.resetAt && win.used > 0 ? <span className="text-[var(--lx-text-3)]"> · {fmtAt(win.resetAt)}{tr(' 起恢复')}</span> : null}</span>;
  return <div className="flex gap-3 py-1.5 text-[14px]"><span className="w-24 text-[var(--lx-text-2)]">{name}</span><span className="w-20">{label}</span><span className="flex-1 text-right">{text}</span></div>;
}

/** 允许使用额外用量的开关（PUT /me/preferences allowExtraUsage） */
export function ExtraUsageSwitch({ enabled, onDone }: { enabled: boolean; onDone?: () => void }) {
  const refresh = useRefreshPlan();
  const [on, setOn] = useState(enabled);
  const [err, setErr] = useState('');
  return (
    <div>
      <label className="inline-flex items-center gap-2 text-[14px]">
        <Switch label={tr('允许使用额外用量')} checked={on} onChange={async v => {
          setOn(v); setErr('');
          try { await api('/me/preferences', 'PUT', { allowExtraUsage: v }); refresh(); onDone?.(); } catch (e) { setOn(!v); setErr(e instanceof ApiError ? e.message : tr('设置失败')); }
        }} />{tr('允许使用额外用量')}</label>
      {err && <div className="text-xs text-[var(--lx-danger)] mt-1" role="alert">{err}</div>}
    </div>
  );
}

/** 设置里的“套餐 / 用量”面板 */
function RenewalReminder() {
 const [enabled,setEnabled]=useState<boolean>();
 const [err,setErr]=useState('');
 useEffect(()=>{api<{preferences?:{renewalReminder?:boolean}}>('/me').then(m=>setEnabled(m.preferences?.renewalReminder!==false)).catch(()=>setErr(tr('读取失败')))},[]);
 return <div className="mt-3 text-sm">
 {enabled!==undefined && <label className="flex items-center gap-2">
 <Switch checked={enabled} label={tr('到期邮件提醒')} onChange={async v=>{
 setErr(''); setEnabled(undefined);
 try{await api('/me/preferences','PUT',{renewalReminder:v});setEnabled(v)}catch{setEnabled(!v);setErr(tr('保存失败'))}
 }}/>{tr('到期邮件提醒')}</label>}
 <p className="mt-1 text-xs">{tr('站点开启通知后，到期前 3 天内向已验证邮箱发送一次提醒。')}</p>
 {err&&<span role="alert">{err}</span>}</div>
}

export function PlanPanel() {
  const { plan } = usePlan();
  const refresh = useRefreshPlan();
  const expires = plan?.windows?.fiveHour?.bonusUntil || plan?.windows?.sevenDay?.bonusUntil;
  useEffect(() => {
    if (!expires) return;
    const end = Date.parse(expires);
    if (!Number.isFinite(end)) return;
    let id: ReturnType<typeof setTimeout>;
    function schedule() {
      const delay = end - Date.now();
      if (delay <= 0) refresh();
      else id=setTimeout(schedule,Math.min(delay+500,86400000));
    }
    schedule();
    return () => clearTimeout(id);
  },[expires,refresh]);
  if (!billingOn()) return null;
  if (!plan) return <div className="p-4 rounded-xl bg-[var(--lx-card)] text-sm text-[var(--lx-text-2)]">{tr('正在读取套餐…')}</div>;
  const box = 'p-4 rounded-xl bg-[var(--lx-card)]';
  const team = plan.team;
  if (team?.locked) return <div className={cx(box, 'text-sm text-[var(--lx-text-2)]')}>{tr('团队套餐未生效')}</div>;
  const img = plan.images;
  const hasImg = !!img && [img.basic, img.advanced].some(s => s && (s.perDay || s.per7d));
  const regionLabel = !plan.usageRegion || plan.usageRegion === 'global' ? tr('全球节点 · 全端通用') : tr('{0} 区域 · 全端通用', plan.usageRegion);
  return (
    <div className="flex flex-col gap-3">
      <div className={box}>
        <div className="flex items-center gap-2">
          <div className="lx-serif text-2xl">{plan.name || tr('无套餐')}</div>
          {plan.slug && !team && <span className="px-1.5 h-[18px] grid place-items-center text-[11px] leading-none rounded-md border border-[var(--lx-border-strong)] uppercase">{plan.slug}</span>}
          {plan.tier !== undefined && !team && <span className="text-xs text-[var(--lx-text-2)]">{tr('档位 ')}{plan.tier}</span>}
        </div>
        {!team && plan.endsAt && <div className="mt-2 text-sm text-[var(--lx-text-2)]">{tr('当前订阅到期时间为 {0}', new Date(plan.endsAt).toLocaleString(locale))}
          <p className="mt-1 text-xs">{tr('单次购买到期后回到默认套餐。自动续订状态请在账单页查看。')}</p>
          <button type="button" className="mt-2 font-medium underline underline-offset-4" onClick={()=>openUpgrade('buy')}>{tr('续费或更换套餐')}</button><RenewalReminder/></div>}
        {team && <div className="text-[13px] text-[var(--lx-text-2)] mt-1">{team.quotaMode === 'shared' ? tr('全队共用额度，{0} 个席位合计', team.seats) : tr('每位成员一份额度，和个人空间分开计算')}</div>}
        {plan.limited === false && !team && <div className="text-[13px] text-[var(--lx-text-2)] mt-1">{tr('当前套餐采用弹性配额模式，无固定滚动窗口限制。')}</div>}
        {plan.limited !== false && (
          <div className="mt-4 flex flex-col gap-4">
            {plan.windows?.fiveHour && <WindowBar label={tr('5 小时配额')} w={plan.windows.fiveHour} sub={tr('5 小时滚动窗口')} />}
            {plan.windows?.sevenDay && <WindowBar label={tr('7 天配额（1W）')} w={plan.windows.sevenDay} sub={tr('7 天滚动窗口')} />}
            {!plan.windows?.fiveHour && !plan.windows?.sevenDay && <div className="text-sm text-[var(--lx-text-2)]">{tr('暂时读不到窗口配额。')}</div>}
            <div className="pt-3 border-t border-[var(--lx-border)] flex flex-wrap items-center justify-between gap-2 text-[12px] text-[var(--lx-text-2)]">
              <span>{tr('使用区域：{0}（Web / 桌面 / 手机 / CLI）', regionLabel)}</span>
              <span className="text-[var(--lx-text-3)]">
                {plan.limitsResetAt ? tr('上次人工重置：{0}', fmtAt(plan.limitsResetAt)) : tr('配额随滚动时间窗口自动恢复')}
              </span>
            </div>
          </div>
        )}
      </div>

      {team?.memberWindows && (
        <div className={cx(box, 'flex flex-col gap-4')}>
          <WindowBar label={tr('我的 5 小时上限')} w={team.memberWindows.fiveHour} />
          <WindowBar label={tr('我的 7 天上限')} w={team.memberWindows.sevenDay} />
        </div>
      )}

      {hasImg && (
        <div className={box}>
          <div className="text-[15px] font-medium mb-1">{tr('图片额度')}</div>
          <div className="divide-y divide-[var(--lx-border)]">
            <ImageRow name={tr('基础图片')} label={tr('每天')} win={img?.basic?.perDay} />
            <ImageRow name={tr('基础图片')} label={tr('每 7 天')} win={img?.basic?.per7d} />
            <ImageRow name={tr('高级图片')} label={tr('每天')} win={img?.advanced?.perDay} />
            <ImageRow name={tr('高级图片')} label={tr('每 7 天')} win={img?.advanced?.per7d} />
          </div>
        </div>
      )}

      {team ? (
        <div className={cx(box, 'text-[14px]')}>
          <div className="font-medium">{tr('团队额度保护')}</div>
          <div className="mt-1 text-[13px] text-[var(--lx-text-2)]">{!team.extraEnabled ? tr('团队未开启套餐外弹性额度。套餐窗口配额用完后需等待自动恢复，不会动用你的个人权益。')
            : tr('团队已开启套餐外弹性额度保护。仅在套餐窗口用完后启用，不会动用你的个人权益。')}</div>
        </div>
      ) : (plan.limited !== false && (
        <div className={box}>
          <div className="flex items-start gap-4">
            <div className="flex-1 min-w-0">
              <div className="text-[14px] font-medium">{tr('额外用量保护')}</div>
              <div className="text-[13px] text-[var(--lx-text-2)] mt-1">{tr('开启后，仅在 5 小时或 7 天窗口配额暂时用完时无缝衔接使用已兑换的额外额度，窗口内正常对话不消耗。')}</div>
            </div>
            <div className="shrink-0 pt-0.5"><ExtraUsageSwitch key={String(plan.extraUsage?.enabled)} enabled={!!plan.extraUsage?.enabled} /></div>
          </div>
        </div>
      ))}
    </div>
  );
}

// ---------- 套餐对比（套餐与账单顶部） ----------

type PublicPlan = { slug: string; audience?: 'personal' | 'team'; name: Record<'zh' | 'en', string>; tagline: Record<'zh' | 'en', string>; priceKind: 'free' | 'amount' | 'contact'; prices: { period: string; amount: number; symbol: string }[]; perSeat?: boolean };

/** 与官网套餐页同一份数据（GET /site/plans），后台改了这里也跟着变；没有公开套餐时不显示 */
export function PlanCompare() {
  const { plan } = usePlan();
  const [list, setList] = useState<PublicPlan[]>([]);
  useEffect(() => {
    let live = true;
    api<{ plans: PublicPlan[] }>('/site/plans').then(r => { if (live) setList(r.plans.filter(p => p.audience !== 'team')); }).catch(() => {});
    return () => { live = false; };
  }, []);
  const l = lang === 'zh-CN' ? 'zh' : 'en';
  if (!list.length) return null;
  const priceOf = (p: PublicPlan) => {
    if (p.priceKind === 'free') return tr('免费');
    const m = p.prices[0];
    if (p.priceKind === 'contact' || !m) return tr('价格请咨询管理员');
    const v = money(m.amount, { sym: m.symbol });
    return (m.period === 'year' ? tr('{0}/年', v) : tr('{0}/月', v)) + (p.perSeat ? tr('（每席位）') : '');
  };
  return (
    <div>
      <div className="grid gap-2.5 grid-cols-2 sm:grid-cols-3">
        {list.map((t, i) => {
          const here = !!plan && (t.slug ? plan.slug === t.slug : plan.name === t.name.zh);
          return (
            <div key={t.slug || i} className={cx('p-3 rounded-xl border min-w-0', here ? 'border-[var(--lx-accent)] bg-[var(--lx-card)]' : 'border-[var(--lx-border)]')} aria-current={here ? 'true' : undefined}>
              <div className="flex items-center gap-1.5">
                <span className="text-[15px] font-medium min-w-0 break-words">{t.name[l]}</span>
                {here && <span className="ml-auto shrink-0 px-1.5 h-[18px] grid place-items-center text-[11px] leading-none rounded-md bg-[var(--lx-accent)] text-[var(--lx-accent-fg)]">{tr('当前')}</span>}
              </div>
              <div className="text-[12.5px] text-[var(--lx-text-2)] mt-1 leading-snug">{t.tagline[l]}</div>
              <div className="text-[12px] text-[var(--lx-text-3)] mt-1">{priceOf(t)}</div>
            </div>
          );
        })}
      </div>
      <p className="text-[12px] text-[var(--lx-text-3)] mt-2">{tr('具体额度、价格与可用模型以管理员设置和下方价目为准；同时有多个套餐时按最高档计算，到期后回到默认档位。')}</p>
    </div>
  );
}

/** “升级套餐”按钮（最高档显示“购买额度”）：派发 openUpgrade，由 ChatView 打开 设置 → 套餐与账单 → 购买 */
export function UpgradeButton({ size = 'sm', variant = 'primary', className = '' }: { size?: 'sm' | 'md'; variant?: 'primary' | 'quiet' | 'ghost'; className?: string }) {
  const { plan } = usePlan();
  if (!billingOn()) return null;
  if (plan?.team) return null; // 团队里由所有者管理套餐，入口在限额提示和团队设置
  return <Button size={size} variant={variant} className={className} onClick={() => openUpgrade('buy')}>{isTopPlan(plan) ? tr('购买额度') : tr('升级套餐')}</Button>;
}

// ---------- 限额提示（对话区） ----------

export const PLAN_LIMIT_CODES = ['plan.limit_5h', 'plan.limit_7d', 'plan.image_quota', 'model.not_in_plan'];
export const isPlanLimit = (e: unknown): e is ApiError => e instanceof ApiError && PLAN_LIMIT_CODES.includes(e.code);

/** 把 429/403 的限额错误整理成可展示的内容 */
export function describeLimit(e: ApiError, plan: PlanInfo | null) {
  const d = e.data ?? {};
  const resetAt: string | undefined = d.resetAt;
  const when = resetAt ? `${fmtAt(resetAt)}${tr('（')}${fmtIn(resetAt)}${tr('）')}` : '';
  const extraOn = d.extraUsageEnabled ?? plan?.extraUsage?.enabled ?? false;
  const credits: number = d.extraCreditsAmount ?? plan?.extraUsage?.creditsAmount ?? plan?.extraCreditsAmount ?? 0;
  if (e.code === 'plan.limit_5h' || e.code === 'plan.limit_7d') {
    const w = e.code === 'plan.limit_5h' ? tr('5 小时') : tr('7 天');
    if (d.scope === 'team') {
      const shared = d.quotaMode === 'shared' && !d.memberShare;
      const at = when ? tr('，预计{0}起逐步恢复', when) : '';
      const why = d.reason === 'credit_empty' ? tr('团队额度也已用完，请联系所有者充值，或等待恢复。') : d.reason === 'member_cap' ? tr('你本月可用的团队额度已到上限，请联系所有者调整，或等待恢复。') : tr('团队没有开启套餐外使用，请等待恢复，或联系所有者开启团队额度。');
      return { title: shared ? tr('全队{0}额度已用完{1}。', w, at) : tr('你在这个团队的{0}额度已用完{1}。', w, at), body: why + tr('不会动用你的个人余额。'), canEnable: false, redeem: false };
    }
    const head = tr('{0}配额已用完（100%）{1}。', w, when ? tr('，预计{0}起逐步恢复', when) : '');
    if (extraOn && credits > 0) return { title: head, body: tr('你已开启额外用量，但可用额外额度不足以继续，可以兑换额度码或升级套餐。'), canEnable: false, redeem: true };
    if (!extraOn && credits > 0) return { title: head, body: tr('你还有可用的额外用量权益，开启“允许使用额外用量”后可以继续使用。'), canEnable: true, redeem: false };
    return { title: head, body: tr('你可以等待自动恢复，也可以升级套餐、使用重置卡或兑换码。'), canEnable: false, redeem: true };
  }
  if (e.code === 'plan.image_quota') {
    const tier = d.tier === 'advanced' ? tr('高级') : tr('基础');
    if (d.limit === -1 || e.status === 403) return { title: tr('当前套餐不包含{0}图片生成。', tier), body: tr('升级套餐后可用。'), canEnable: false, redeem: !plan?.team };
    const win = d.window === '7d' ? tr('7 天') : tr('每天');
    return { title: tr('{0}图片额度已用完（{1}：{2} / {3} 张）{4}。', tier, win, d.used ?? '?', d.limit ?? '?', when ? tr('，预计{0}起恢复', when) : ''), body: tr('图片额度不能用额外用量积分抵扣；可以等待恢复，或升级套餐。重置卡也不会重置图片额度。'), canEnable: false, redeem: false };
  }
  // model.not_in_plan
  const need = d.needPlan?.name ?? '';
  return { title: d.locked ? tr('当前套餐不包含这个模型{0}。', need ? tr('，升级到 {0} 后可用', need) : '') : e.message, body: d.locked ? tr('已为你刷新模型列表，请换一个模型，或升级套餐。') : '', canEnable: false, redeem: false };
}

export function LimitNotice({ error, onOpenSettings, onDismiss, className = '' }: { error: ApiError; onOpenSettings: (tab: string) => void; onDismiss: () => void; className?: string }) {
  const { plan } = usePlan();
  const refresh = useRefreshPlan();
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState('');
  const x = describeLimit(error, plan);
  async function enable() {
    setBusy(true); setErr('');
    try { await api('/me/preferences', 'PUT', { allowExtraUsage: true }); refresh(); onDismiss(); } catch (e) { setErr(e instanceof ApiError ? e.message : tr('开启失败')); } finally { setBusy(false); }
  }
  return (
    <div role="alert" className={cx('rounded-xl border border-[var(--lx-border-strong)] bg-[var(--lx-card)] px-4 py-3 text-sm', className)}>
      <div className="font-medium text-[var(--lx-danger)]">{x.title}</div>
      {x.body && <div className="text-[var(--lx-text-2)] mt-1">{x.body}</div>}
      <div className="flex flex-wrap gap-2 mt-2.5">
        {x.canEnable && <Button size="sm" variant="primary" disabled={busy} onClick={enable}>{busy ? tr('开启中…') : tr('开启额外用量')}</Button>}
        <UpgradeButton variant={x.canEnable ? 'quiet' : 'primary'} />
        {x.redeem && <Button size="sm" onClick={() => onOpenSettings('billing:redeem')}>{tr('使用兑换码')}</Button>}
        <Button size="sm" variant="ghost" onClick={() => onOpenSettings('usage')}>{tr('查看用量')}</Button>
        <Button size="sm" variant="ghost" onClick={onDismiss}>{tr('知道了')}</Button>
      </div>
      {err && <div className="text-xs text-[var(--lx-danger)] mt-1">{err}</div>}
    </div>
  );
}
