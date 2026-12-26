// 设置 → 账户：登录方式（邮箱验证状态、Google 绑定 / 解绑）。
import { tr } from '../i18n';
import { useCallback, useEffect, useState } from 'react';
import { api, ApiError, hostPlatform } from '../lib/api';
import { confirmDialog } from '../lib/dialogs';
import { nativeGoogleLink, nativeOAuthAvailable, startGoogleLink } from '../lib/authExtras';
import { Button } from './Button';
import { fieldCls, fieldStyle } from './ui';

export type Identities = {
  email: string; emailVerified: boolean; hasPassword: boolean; emailEnabled: boolean;
  identities: { provider: string; email: string; createdAt: string; lastLoginAt?: string | null }[];
  providers: Record<string, boolean>;
};

const errText = (e: unknown) => (e instanceof ApiError ? e.message : tr('网络错误，请稍后再试'));

export function useIdentities() {
  const [data, setData] = useState<Identities | null>(null);
  const reload = useCallback(() => { api<Identities>('/me/identities').then(setData).catch(() => setData(null)); }, []);
  useEffect(reload, [reload]);
  return { data, reload };
}

export function LoginMethods({ data, reload }: { data: Identities | null; reload: () => void }) {
  const [code, setCode] = useState('');
  const [sent, setSent] = useState(false);
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null);
  const [busy, setBusy] = useState(false);
  if (!data) return null;
  const run = async (fn: () => Promise<void>) => { setBusy(true); setMsg(null); try { await fn(); } catch (e) { setMsg({ ok: false, text: errText(e) }); } finally { setBusy(false); } };
  const row = 'flex items-center gap-3 py-3 border-b border-[var(--lx-border)] text-[14px]';
  return (
    <div>
      <h3 className="text-[16px] font-semibold mt-7 mb-1">{tr('登录方式')}</h3>
      <div className={row}>
        <div className="flex-1 min-w-0">
          <div>{tr('邮箱 ')}<span className="text-[var(--lx-text-2)]">{data.email}</span></div>
          <div className="text-[13px] text-[var(--lx-text-2)]">{data.emailVerified ? tr('已验证，可以用邮箱验证码登录、找回密码') : tr('未验证：验证后可用验证码登录，也能让同邮箱的第三方账号直接登录')}</div>
        </div>
        {data.emailVerified
          ? <span className="text-[13px] px-2 py-0.5 rounded-md border border-[var(--lx-border)] text-[var(--lx-text-2)]">{tr('已验证')}</span>
          : data.emailEnabled && !sent && <Button size="sm" disabled={busy} onClick={() => run(async () => { await api('/me/email/code', 'POST'); setSent(true); setMsg({ ok: true, text: tr('验证码已发送到你的邮箱，10 分钟内有效') }); })}>{tr('验证邮箱')}</Button>}
      </div>
      {sent && !data.emailVerified && (
        <form className="flex gap-2 py-3 max-w-sm" onSubmit={e => { e.preventDefault(); run(async () => { await api('/me/email/verify', 'POST', { code }); setSent(false); setCode(''); setMsg({ ok: true, text: tr('邮箱已验证') }); reload(); }); }}>
          <input className={fieldCls} style={{ ...fieldStyle, height: 36 }} inputMode="numeric" maxLength={6} placeholder={tr('6 位验证码')} aria-label={tr('邮箱验证码')}
            value={code} onChange={e => setCode(e.target.value.replace(/\D/g, ''))} required />
          <Button size="sm" variant="primary" type="submit" disabled={busy || code.length !== 6} className="h-9">{tr('确认')}</Button>
        </form>
      )}
      {['google','github','wechat','qq'].map(provider => {
        const identity = data.identities.find(i => i.provider === provider);
        return (data.providers[provider] || identity) && (
        <div className={row} key={provider}>
          <div className="flex-1 min-w-0">
            <div>{{google:'Google',github:'GitHub',wechat:tr('微信'),qq:'QQ'}[provider]}</div>
            <div className="text-[13px] text-[var(--lx-text-2)] truncate">{identity ? tr('已绑定 {0}', identity.email) : tr('未绑定')}</div>
          </div>
          {identity
            ? <Button size="sm" disabled={busy} onClick={async () => { if (await confirmDialog({ title: tr('解绑第三方账号'), message: tr('解绑后将不能再用这个第三方账号登录，确定解绑吗？'), confirmText: tr('解绑'), danger: true })) run(async () => { await api('/me/identities/' + provider, 'DELETE'); setMsg({ ok: true, text: tr('已解绑') }); reload(); }); }}>{tr('解绑')}</Button>
            : hostPlatform() === 'web' || nativeOAuthAvailable()
              ? <Button size="sm" disabled={busy} onClick={() => run(async () => {
                  if (!nativeOAuthAvailable()) return startGoogleLink(provider);
                  await nativeGoogleLink(provider); setMsg({ ok: true, text: tr('已在浏览器中打开，完成授权后回到这里刷新即可') });
                })}>{tr('绑定')}</Button>
              : <span className="text-[13px] text-[var(--lx-text-3,var(--lx-text-2))]">{tr('请在网页端绑定')}</span>}
        </div>
      )})}
      {!data.hasPassword && <p className="text-[13px] text-[var(--lx-text-2)] mt-3">{tr('你的账号还没有设置密码（目前通过验证码或 Google 登录）。可以在下方直接设置密码；解绑最后一种第三方登录前需要先设置密码。')}</p>}
      {msg && <div role={msg.ok ? 'status' : 'alert'} className={`text-sm mt-2 ${msg.ok ? 'text-[var(--lx-text-2)]' : 'text-[var(--lx-danger)]'}`}>{msg.text}</div>}
    </div>
  );
}
