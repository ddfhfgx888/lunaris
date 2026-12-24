// 订单详情里的退款与待处理：提醒、结果不明时的核对、退款记录、退款窗口（可退金额、已用积分、建议金额）。
import { useState } from 'react';
import { tr } from '../i18n';
import { api, ApiError } from '../lib/api';
import { money } from '../lib/money';
import { Banner, CheckRow, confirmAction, errText, Field, KeyValue, NumberInput, SheetSection, StatusBadge, TextInput, Timeline, type Tone } from './AdminUi';
import { Button } from './Button';
import { Modal } from './ui';

type Preview = {
  refundableCents: number; refundable: string; grantedAmount: number; reclaimedAmount: number; balanceAmount: number; unusedAmount: number; usedAmount: number;
  suggested: string; suggestedCents: number; totalDays?: number; remainingDays?: number;
};
type RefundRow = {
  id: string; seq: number; refundNo: string; amount: string; reason: string; via: 'gateway' | 'manual'; status: 'pending' | 'unconfirmed' | 'succeeded' | 'failed';
  endPlan: boolean; reclaimedAmount: number; shortfallAmount: number; error: string; createdAt: string;
};
const REFUND_STATUS: Record<RefundRow['status'], [string, Tone]> = {
  pending: [tr('等待网关回复'), 'warning'], unconfirmed: [tr('结果未确认'), 'warning'], succeeded: [tr('已退款'), 'success'], failed: [tr('没有退成'), 'danger'],
};
const refundUrl = (o: any) => `/platform/payments/orders/${o.id}/refund`;

/** 能不能发起新的退款：已收款、还有剩余金额、没有结果不明的退款 */
export const canRefund = (o: any) => ['paid', 'failed'].includes(o.status) && !o.refundUnconfirmed && ((o.refundPreview as Preview | undefined)?.refundableCents ?? 0) > 0;

type Act = (fn: () => Promise<any>, ok: (r: any) => string) => Promise<boolean>;

/** 顶部提醒：需要人工处理的原因、结果不明的退款 */
export function OrderAlerts({ o, act, busy }: { o: any; act: Act; busy: boolean }) {
  const [note, setNote] = useState('');
  const resolve = async (resolution: 'done' | 'not_refunded' | 'resend', action: string, effect: string) => {
    if (await confirmAction({ action, target: tr('订单 {0}，{1}', o.outTradeNo, `¥${o.refundTry}`), effects: [effect], danger: resolution === 'resend' })) await act(() => api(refundUrl(o), 'POST', { resolution }), () => tr('已处理'));
  };
  return (
    <>
      {o.reviewReason && (
        <Banner tone="warning" title={tr('需要处理')}>
          <span className="block">{o.reviewReason}</span>
          <form className="flex flex-wrap items-end gap-2 mt-3" onSubmit={async e => { e.preventDefault(); if (await act(() => api(`/platform/payments/orders/${o.id}/review`, 'POST', { note: note.trim() }), () => tr('已标记为处理完'))) setNote(''); }}>
            <Field label={tr('处理说明')} required className="flex-1 min-w-[200px]"><TextInput value={note} maxLength={200} onChange={e => setNote(e.target.value)} /></Field>
            <Button type="submit" disabled={busy || !note.trim()}>{tr('标记为处理完')}</Button>
          </form>
        </Banner>
      )}
      {o.refundUnconfirmed && (
        <Banner tone="warning" title={tr('{0} 的退款结果不明。', `¥${o.refundTry}`)}>
          {tr('请先到支付网关后台查看这笔订单有没有退款，再选择下面的一项。不确定时不要重发，否则可能退两次。')}
          <span className="flex flex-wrap gap-2 mt-3">
            <Button size="sm" disabled={busy} onClick={() => resolve('done', tr('标记为已退款'), o.kind === 'team_plan' ? tr('只记账，不再请求网关；这笔订单全部退完时会撤回它开通的席位') : tr('只在这里记账并收回权益，不再联系网关。'))}>{tr('网关已退款')}</Button>
            <Button size="sm" disabled={busy} onClick={() => resolve('not_refunded', tr('取消这次退款'), tr('订单恢复为退款前的状态，之后可以重新退款'))}>{tr('网关没有退款，取消')}</Button>
            <Button size="sm" disabled={busy} onClick={() => resolve('resend', tr('重新发送退款'), tr('会再次请求网关退款。如果上次其实已经退成，买家可能收到两次'))}>{tr('网关没有退款，重新发送')}</Button>
          </span>
        </Banner>
      )}
    </>
  );
}

export function RefundHistory({ o }: { o: any }) {
  const refunds = (o.refunds ?? []) as RefundRow[];
  if (!refunds.length) return null;
  return (
    <SheetSection title={tr('退款记录')}>
      <Timeline items={refunds.map(r => ({
        id: r.id, at: r.createdAt, tone: REFUND_STATUS[r.status]?.[1] ?? 'neutral',
        title: <span className="inline-flex flex-wrap items-center gap-2">¥{r.amount}<StatusBadge tone={REFUND_STATUS[r.status]?.[1]}>{REFUND_STATUS[r.status]?.[0] ?? r.status}</StatusBadge></span>,
        detail: <>
          {[r.reason, r.via === 'gateway' ? tr('通过网关退款') : tr('只记账'), r.reclaimedAmount > 0 && tr('收回积分 {0}', money(r.reclaimedAmount)), r.shortfallAmount > 0 && tr('收不回来 {0}', money(r.shortfallAmount)), r.endPlan && tr('已结束套餐')].filter(Boolean).join(tr('，'))}
          {r.error && <div className="text-[var(--lx-danger-text)]">{r.error}</div>}
          <div className="font-mono text-[11.5px] break-all">{r.refundNo}</div>
        </>,
      }))} />
    </SheetSection>
  );
}

/** 退款窗口：先给出可退、建议金额和已用积分；影响直接写在窗口里，按钮上写明金额 */
export function RefundDialog({ o, onClose, onSettled }: { o: any; onClose: () => void; onSettled: (r: { ok: boolean; text: string }) => void }) {
  const pv = o.refundPreview as Preview;
  const isPlan = o.kind === 'plan_subscription', isTeam = o.kind === 'team_plan';
  const [amount, setAmount] = useState(pv.suggestedCents > 0 ? pv.suggested : '');
  const [reason, setReason] = useState('');
  const [via, setVia] = useState<'' | 'gateway' | 'manual'>('');
  const [endPlan, setEndPlan] = useState(false);
  const [busy, setBusy] = useState(false);
  const max = pv.refundableCents / 100;
  const value = amount.trim() === '' ? max : Number(amount);
  const bad = !(value > 0) || value > max + 1e-9 ? tr('请填 0.01 到 {0}', pv.refundable) : /\.\d{3,}/.test(amount) ? tr('最多两位小数') : '';
  const text = `¥${value.toFixed(2)}`;
  const full = Math.round(value * 100) === pv.refundableCents;

  async function submit() {
    if (bad || !via || !reason.trim()) return;
    const body = { amount: amount.trim(), reason: reason.trim(), viaGateway: via === 'gateway', endPlan: isPlan && endPlan };
    const send = (extra = {}) => api(refundUrl(o), 'POST', { ...body, ...extra });
    setBusy(true);
    try {
      try { await send(); } catch (e) {
        if (!(e instanceof ApiError && e.code === 'pay.refund_used_credits')) throw e;
        const go = await confirmAction({
          action: tr('仍然退款 {0}', text), target: tr('订单 {0}', o.outTradeNo),
          effects: [tr('用户已经用掉 {0} 积分，按这个金额退款会有一部分收不回来', money(pv.usedAmount)), tr('按没用掉的部分计算，建议退 ¥{0}', pv.suggested)],
        });
        if (!go) { setBusy(false); return; }
        await send({ acceptShortfall: true });
      }
      onSettled({ ok: true, text: tr('已退款 {0}', text) });
    } catch (e) { onSettled({ ok: false, text: errText(e) }); }
  }

  return (
    <Modal title={tr('退款')} onClose={onClose}>
      <form className="flex flex-col gap-5" onSubmit={e => { e.preventDefault(); void submit(); }}>
        <p className="text-[13px] text-[var(--lx-text-2)] -mt-1">{o.itemName}{tr('，')}{o.userEmail || o.outTradeNo}</p>
        <KeyValue cols={2} items={[
          [tr('还可以退'), `¥${pv.refundable}`],
          [tr('建议退款'), `¥${pv.suggested}`],
          pv.grantedAmount > 0 && [tr('发放的积分'), money(pv.grantedAmount)],
          pv.grantedAmount > 0 && [tr('已用掉的积分'), money(pv.usedAmount)],
          pv.reclaimedAmount > 0 && [tr('已收回的积分'), money(pv.reclaimedAmount)],
          pv.totalDays != null && [tr('套餐剩余'), tr('{0} / {1} 天', pv.remainingDays ?? 0, pv.totalDays)],
        ]} />
        <Field label={tr('退款金额')} error={bad} help={tr('留空就退全部剩余金额。没退完的部分以后还可以再退。')}><NumberInput prefix="¥" min={0.01} max={max} step="0.01" value={amount} placeholder={pv.refundable} onChange={e => setAmount(e.target.value)} autoFocus /></Field>
        <Field label={tr('退款原因')} required><TextInput value={reason} maxLength={200} required onChange={e => setReason(e.target.value)} /></Field>
        <fieldset className="flex flex-col gap-2.5"><legend className="text-[13px] font-medium mb-2">{tr('怎么退')}</legend>
          {([['gateway', tr('通过支付网关退回'), tr('现在就请求网关退款。渠道要先开启退款接口，有些通道只能全额退款。')], ['manual', tr('我已经在别处退了'), tr('只在这里记账并收回权益，不会退钱给用户。')]] as const).map(([v, l, h]) => (
            <label key={v} className="flex items-start gap-2.5 text-sm cursor-pointer"><input type="radio" name="via" required className="mt-[3px] accent-[var(--lx-accent)]" checked={via === v} onChange={() => setVia(v)} /><span>{l}<span className="block text-xs text-[var(--lx-text-2)] mt-0.5">{h}</span></span></label>
          ))}
        </fieldset>
        {isPlan && !full && <CheckRow checked={endPlan} onChange={setEndPlan} label={tr('同时结束这笔订单开通的套餐')} help={tr('不勾选时，部分退款不改动套餐和到期日。其它订单买的天数不受影响。')} />}
        <Banner tone="neutral">{[
          isPlan && (full || endPlan ? tr('这笔订单开通的套餐会立即结束。') : tr('套餐和到期日不变。')),
          isTeam && (full ? tr('这笔订单开通的 {0} 个团队席位会被撤回。成员不会被移除，但超出席位时不能再加人', o.seats ?? 0) : tr('这是部分退款，团队的席位和到期时间不变')) + tr('。'),
          pv.grantedAmount > 0 && tr('积分按退款比例收回，最多扣到 0。'),
          o.kind === 'reset_card' && tr('重置卡买完立即生效，没有可以收回的部分。'),
        ].filter(Boolean).join(' ') || tr('没有需要收回的内容。')}</Banner>
        <div className="flex justify-end gap-2"><Button size="sm" variant="ghost" onClick={onClose}>{tr('取消')}</Button><Button size="sm" type="submit" variant="danger" disabled={busy || !!bad || !via || !reason.trim()}>{busy ? tr('正在退款…') : via === 'manual' ? tr('记为已退款 {0}', text) : tr('退款 {0}', text)}</Button></div>
      </form>
    </Modal>
  );
}
