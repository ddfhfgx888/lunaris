// 邀请好友（设置页）与注册页的邀请码输入。接口见 api/CHANGES.md 客户运营一节：GET /me/invite、GET /invites/{code}。
import { locale, tr } from '../i18n';
import { useEffect, useState } from 'react';
import { api, ApiError } from '../lib/api';
import { copyText } from '../lib/copy';
import { billingOn, money } from '../lib/money';
import { inviteLink } from '../lib/inviteRef';
import { Button } from './Button';
import { fieldCls, fieldStyle } from './ui';

type MyInvite = {
  enabled: boolean; code?: string; path?: string;
  rules: { inviteeAmount: number; inviterAmount: number; inviterTrigger: 'first_use' | 'first_paid'; inviterMaxRewards: number; delayHours: number };
  stats: { registered: number; used: number; paid: number; pendingRewards: number; rewardAmount: number };
  invitees: { email: string; registeredAt: string; used: boolean; paid: boolean; rewardStatus: string; rewardAmount: number }[];
};
type PublicInvite = { valid: boolean; reason?: string; kind?: string; inviter?: string; bonusAmount?: number; trialDays?: number; trialPlan?: string };

const STATUS: Record<string, string> = { none: '—', pending: tr('待发放'), granted: tr('已发放'), skipped: tr('不符合条件'), capped: tr('已达上限') };

export function InviteFriendsPanel() {
  const [d, setD] = useState<MyInvite | null>(null);
  const [siteUrl, setSiteUrl] = useState<string | undefined>();
  const [err, setErr] = useState('');
  const [copied, setCopied] = useState('');
  useEffect(() => {
    api<MyInvite>('/me/invite').then(setD).catch(e => setErr(e instanceof ApiError ? e.message : tr('加载失败')));
    // 客户端（非 http 页面）里没有网页地址：用平台设置的站点地址拼邀请链接
    api<{ brand?: { siteUrl?: string } }>('/bootstrap').then(b => setSiteUrl(b.brand?.siteUrl || undefined)).catch(() => {});
  }, []);
  if (err) return <div className="text-sm text-[var(--lx-danger)]" role="alert">{err}</div>;
  if (!d) return <div className="text-sm text-[var(--lx-text-2)]">{tr('加载中…')}</div>;
  if (!d.enabled || !d.code) return <div className="text-sm text-[var(--lx-text-2)]">{tr('邀请功能暂未开放。')}</div>;
  const link = inviteLink(d.code, siteUrl);
  const copy = async (text: string, what: string) => { if (await copyText(text)) { setCopied(what); setTimeout(() => setCopied(''), 1500); } };
  const r = d.rules;
  const paid = billingOn(); // 计费关闭时没有付费与奖励
  const trigger = r.inviterTrigger === 'first_paid' ? tr('首次付费') : tr('首次使用');
  const stat = (label: string, v: string) => (
    <div className="p-3 rounded-lg border border-[var(--lx-border)]"><div className="text-xs text-[var(--lx-text-2)]">{label}</div><div className="text-lg font-semibold">{v}</div></div>
  );
  return (
    <div className="flex flex-col gap-5">
      <div className="text-sm text-[var(--lx-text-2)] leading-6">{tr('把邀请链接或邀请码发给朋友，对方注册时填写即可。')}{r.inviteeAmount > 0 && <>{tr(' 好友注册即得 ')}<b className="text-[var(--lx-text)]">{money(r.inviteeAmount)}</b>{tr(' 额外用量额度。')}</>}
        {r.inviterAmount > 0 && <>{tr(' 好友')}{trigger}{tr('后你得 ')}<b className="text-[var(--lx-text)]">{money(r.inviterAmount)}</b>{r.delayHours > 0 ? tr('（约 {0} 小时后到账）', r.delayHours) : ''}{r.inviterMaxRewards > 0 ? tr('，最多 {0} 次', r.inviterMaxRewards) : ''}{tr('。')}</>}
      </div>
      <div className="flex flex-col gap-2">
        <label className="text-xs text-[var(--lx-text-2)]">{tr('我的邀请码')}</label>
        <div className="flex gap-2 items-center">
          <code className="text-lg font-semibold tracking-widest px-3 h-10 flex items-center rounded-lg border border-[var(--lx-border)]">{d.code}</code>
          <Button size="sm" onClick={() => copy(d.code!, 'code')}>{copied === 'code' ? tr('已复制') : tr('复制邀请码')}</Button>
        </div>
        <label className="text-xs text-[var(--lx-text-2)] mt-2">{tr('邀请链接')}</label>
        <div className="flex gap-2 items-center min-w-0">
          <input readOnly value={link} className={`${fieldCls} flex-1 min-w-0`} style={{ ...fieldStyle, height: 38 }} aria-label={tr('邀请链接')} onFocus={e => e.currentTarget.select()} />
          <Button size="sm" variant="primary" onClick={() => copy(link, 'link')}>{copied === 'link' ? tr('已复制') : tr('复制链接')}</Button>
        </div>
      </div>
      <div className="grid grid-cols-2 sm:grid-cols-4 gap-2">
        {stat(tr('已注册'), String(d.stats.registered))}{stat(tr('已使用'), String(d.stats.used))}{paid && <>{stat(tr('已付费'), String(d.stats.paid))}{stat(tr('获得奖励'), money(d.stats.rewardAmount))}</>}
      </div>
      {paid && d.stats.pendingRewards > 0 && <div className="text-xs text-[var(--lx-text-2)]">{d.stats.pendingRewards}{tr(' 个奖励待发放（好友')}{trigger}{tr('后发放）。')}</div>}
      {d.invitees.length > 0 && (
        <div className="overflow-x-auto">
          <table className="w-full text-sm min-w-[460px]">
            <thead><tr className="text-xs text-[var(--lx-text-2)] text-left"><th className="py-1.5 font-medium">{tr('好友')}</th><th className="font-medium">{tr('注册时间')}</th><th className="font-medium">{tr('已使用')}</th>{paid && <><th className="font-medium">{tr('已付费')}</th><th className="font-medium">{tr('我的奖励')}</th></>}</tr></thead>
            <tbody>{d.invitees.map((x, i) => (
              <tr key={i} className="border-t border-[var(--lx-border)]"><td className="py-2">{x.email}</td><td>{new Date(x.registeredAt).toLocaleDateString(locale)}</td>
                <td>{x.used ? tr('是') : tr('否')}</td>{paid && <><td>{x.paid ? tr('是') : tr('否')}</td><td>{x.rewardStatus === 'granted' ? money(x.rewardAmount) : STATUS[x.rewardStatus] ?? x.rewardStatus}</td></>}</tr>
            ))}</tbody>
          </table>
        </div>
      )}
    </div>
  );
}

/** 注册页的邀请码输入：预填链接里的码，输入后校验并显示邀请人与赠送额度。required 为“仅邀请码注册”。 */
export function InviteCodeField({ value, onChange, required }: { value: string; onChange: (v: string) => void; required: boolean }) {
  const [info, setInfo] = useState<PublicInvite | null>(null);
  useEffect(() => {
    const c = value.trim();
    if (c.length < 4) { setInfo(null); return; }
    let live = true;
    const t = setTimeout(() => {
      api<PublicInvite>(`/invites/${encodeURIComponent(c)}`).then(x => { if (live) setInfo(x); }).catch(() => { if (live) setInfo(null); });
    }, 350);
    return () => { live = false; clearTimeout(t); };
  }, [value]);
  return (
    <div className="flex flex-col gap-1">
      <input className={fieldCls} placeholder={required ? tr('邀请码（必填）') : tr('邀请码（选填）')} aria-label={tr('邀请码')} autoComplete="off"
        value={value} onChange={e => onChange(e.target.value.toUpperCase())} required={required} />
      {info && (info.valid
        ? <div className="text-xs text-[var(--lx-text-2)]">{info.inviter ? tr('{0} 邀请你加入', info.inviter) : tr('邀请码有效')}
            {info.bonusAmount ? tr('，注册即得 {0} 额外用量额度', money(info.bonusAmount)) : ''}{info.trialDays ? tr('，赠送 {0} 试用 {1} 天', info.trialPlan, info.trialDays) : ''}</div>
        : <div className="text-xs text-[var(--lx-danger)]">{info.reason || tr('邀请码不可用')}</div>)}
    </div>
  );
}
