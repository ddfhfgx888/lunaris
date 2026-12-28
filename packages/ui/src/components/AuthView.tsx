import { openHelp } from '../lib/help';
import { LanguageSelect } from './LanguageSelect';
import { tr } from '../i18n';
import { useEffect, useRef, useState } from 'react';
import { api, ApiError, setTokens, type Tokens } from '../lib/api';
import { nativeGoogleLogin, nativeOAuthAvailable, startGoogleLogin, takeResetHash, type AuthBoot } from '../lib/authExtras';
import { Button } from './Button';
import { clearInviteRef, readInviteRef } from '../lib/inviteRef';
import { InviteCodeField } from './InviteFriends';
import { Turnstile, type TurnstileHandle } from './Turnstile';
import { cx, fieldCls, fieldStyle } from './ui';

export { fieldCls, fieldStyle };

/** Lunaris 品牌标志（方案 A · 暖瓷几何 L 与陶土月轮）；管理员配置了自己的 Logo 时用配置的 */
export function LunarisMark({ className = 'h-8 w-8' }: { className?: string }) {
  return (
    <svg viewBox="0 0 1024 1024" className={className} aria-hidden="true">
      <defs>
        <clipPath id="lx-mark-c"><rect x="16" y="16" width="992" height="992" rx="224" /></clipPath>
      </defs>
      <g clipPath="url(#lx-mark-c)">
        <rect x="16" y="16" width="992" height="992" fill="#FAF8F4" />
        <path d="M 296 256 H 404 V 490 A 174 174 0 0 0 578 664 H 726 V 768 H 296 Z" fill="#1C1917" />
        <circle cx="578" cy="490" r="148" fill="#C95E38" />
      </g>
      <rect x="20" y="20" width="984" height="984" rx="220" fill="none" stroke="#E5E0D6" strokeWidth="10" />
    </svg>
  );
}

export function Brand({ name, logoUrl, size = 'lg', textOnly }: { name: string; logoUrl?: string | null; size?: 'sm' | 'lg'; textOnly?: boolean }) {
  return (
    <span className="inline-flex items-center gap-2.5">
      {textOnly ? null : logoUrl
        ? <img src={logoUrl} alt="" className={cx('object-contain rounded', size === 'lg' ? 'h-8 w-8' : 'h-6 w-6')} />
        : <LunarisMark className={size === 'lg' ? 'h-8 w-8' : 'h-6 w-6'} />}
      <span className={`lx-serif ${size === 'lg' ? 'text-2xl' : 'text-xl'}`}>{name}</span>
    </span>
  );
}

const errText = (x: unknown) => (x instanceof ApiError || x instanceof Error && x.message ? (x as Error).message : tr('网络错误'));

function GoogleIcon() {
  return (
    <svg viewBox="0 0 48 48" className="h-[18px] w-[18px]" aria-hidden="true">
      <path fill="#FFC107" d="M43.6 20.5H42V20H24v8h11.3C33.7 32.7 29.2 36 24 36c-6.6 0-12-5.4-12-12s5.4-12 12-12c3.1 0 5.9 1.2 8 3.1l5.7-5.7C34.1 6.1 29.3 4 24 4 12.9 4 4 12.9 4 24s8.9 20 20 20 20-8.9 20-20c0-1.3-.1-2.4-.4-3.5z" />
      <path fill="#FF3D00" d="M6.3 14.7l6.6 4.8C14.7 15.1 19 12 24 12c3.1 0 5.9 1.2 8 3.1l5.7-5.7C34.1 6.1 29.3 4 24 4 16.3 4 9.7 8.3 6.3 14.7z" />
      <path fill="#4CAF50" d="M24 44c5.2 0 9.9-2 13.4-5.2l-6.2-5.2C29.2 35.1 26.7 36 24 36c-5.2 0-9.6-3.3-11.3-8l-6.5 5C9.5 39.6 16.2 44 24 44z" />
      <path fill="#1976D2" d="M43.6 20.5H42V20H24v8h11.3c-.8 2.2-2.2 4.2-4.1 5.6l6.2 5.2C37 39.2 44 34 44 24c0-1.3-.1-2.4-.4-3.5z" />
    </svg>
  );
}

/** 60 秒倒计时的“获取验证码”按钮 */
function CodeButton({ disabled, onSend }: { disabled?: boolean; onSend: () => Promise<number | void> }) {
  const [left, setLeft] = useState(0);
  const [busy, setBusy] = useState(false);
  useEffect(() => {
    if (left <= 0) return;
    const t = setTimeout(() => setLeft(l => l - 1), 1000);
    return () => clearTimeout(t);
  }, [left]);
  return (
    <Button type="button" className="shrink-0 h-10 w-[112px]" disabled={disabled || busy || left > 0}
      onClick={async () => { setBusy(true); try { const n = await onSend(); if (typeof n === 'number') setLeft(n); } finally { setBusy(false); } }}>
      {left > 0 ? tr('{0} 秒后重发', left) : tr('获取验证码')}
    </Button>
  );
}

type Mode = 'login' | 'register' | 'forgot';

export function AuthView({ brand, logoUrl, tagline, registration, needsSetup, invite, auth, initialError, initialEmail, footer, onDone }: {
  brand: string; logoUrl?: string | null; tagline?: string | null; registration: string; needsSetup: boolean; invite?: string;
  /** bootstrap 里的登录方式信息（邮件、Google、Turnstile） */
  auth?: AuthBoot;
  /** 进入页面时要显示的错误（如 Google 登录失败回跳） */
  initialError?: string;
  /** 预填邮箱（重新登录已过期的已保存账号） */
  initialEmail?: string;
  /** 表单下方的附加内容（本机保存的其它账号、添加账号时的“返回”） */
  footer?: React.ReactNode;
  onDone: () => void;
}) {
  const [resetEmail] = useState(() => takeResetHash());
  // 注册邀请码：/invite/<code> 或 ?ref=<code> 预填（见 lib/inviteRef.ts）
  const [inviteCode, setInviteCode] = useState(() => readInviteRef());
  const [mode, setMode] = useState<Mode>(resetEmail ? 'forgot' : needsSetup || invite || inviteCode ? 'register' : 'login');
  const [method, setMethod] = useState<'password' | 'code'>('password');
  const [email, setEmail] = useState(resetEmail ?? initialEmail ?? '');
  const [password, setPassword] = useState('');
  const [password2, setPassword2] = useState('');
  const [code, setCode] = useState('');
  const [totpRequired, setTotpRequired] = useState(false);
  const [totpCode, setTotpCode] = useState('');
  const [codeSent, setCodeSent] = useState(!!resetEmail);
  const [err, setErr] = useState(initialError ?? '');
  const [note, setNote] = useState('');
  const [busy, setBusy] = useState(false);
  const [ts, setTs] = useState('');
  const tsRef = useRef<TurnstileHandle>(null);

  const emailOn = !!auth?.emailEnabled;
  const siteKey = auth?.turnstile?.enabled ? auth.turnstile.siteKey : undefined;
  const needCodeOnRegister = mode === 'register' && !!auth?.requireEmailVerification && !needsSetup;
  const useCode = mode === 'forgot' || needCodeOnRegister || (mode === 'login' && method === 'code' && emailOn);
  // Turnstile 只保护：密码登录、注册、发验证码、忘记密码（发码）
  const tsMissing = !!siteKey && !ts;
  const tsBody = () => (siteKey ? { cfTurnstileToken: ts } : {});
  const tsUsed = () => { if (siteKey) tsRef.current?.reset(); };

  function switchMode(m: Mode) { setMode(m); setErr(''); setNote(''); setCode(''); setTotpRequired(false); setTotpCode(''); setCodeSent(false); setPassword(''); setPassword2(''); }

  async function sendCode(): Promise<number | void> {
    setErr(''); setNote('');
    if (!email.trim()) { setErr(tr('请先填写邮箱')); return; }
    const purpose = mode === 'forgot' ? 'reset' : mode === 'register' ? 'register' : 'login';
    try {
      const r = await api<{ resendAfter: number; expiresIn: number }>(mode === 'forgot' ? '/auth/password/forgot' : '/auth/email/code', 'POST', { email, purpose, ...tsBody() });
      setCodeSent(true);
      setNote(mode === 'forgot' ? tr('如果该邮箱已注册，重置验证码已发送，10 分钟内有效。') : tr('验证码已发送（如未收到请检查垃圾邮件），10 分钟内有效。'));
      return r.resendAfter || 60;
    } catch (x) {
      setErr(errText(x));
      if (x instanceof ApiError && x.status === 429) return 60;
    } finally { tsUsed(); }
  }

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    setBusy(true); setErr(''); setNote('');
    try {
      if (mode === 'forgot') {
        if (password.length < 8) throw new ApiError(400, 'x', tr('新密码至少 8 位'));
        if (password !== password2) throw new ApiError(400, 'x', tr('两次输入的新密码不一致'));
        await api('/auth/password/reset', 'POST', { email, code, newPassword: password });
        switchMode('login'); setMethod('password');
        setNote(tr('密码已重置，所有设备已退出登录，请用新密码登录。'));
        return;
      }
      let t: Tokens & { message?: string };
      if (mode === 'login' && method === 'code' && emailOn) {
        t = await api('/auth/login/email', 'POST', { email, code });
      } else if (mode === 'login') {
        try {
          t = await api('/auth/login', 'POST', { email, password, ...(totpRequired && totpCode.trim() ? { totpCode: totpCode.trim() } : {}), ...tsBody() });
        } catch (loginErr) {
          if (loginErr instanceof ApiError && loginErr.code === 'auth.totp_required') {
            setTotpRequired(true);
            setNote(tr('该账号已开启两步验证，请输入身份验证器中的 6 位动态验证码或备用恢复码。'));
            return;
          }
          throw loginErr;
        } finally { tsUsed(); }
      } else {
        try {
          t = await api('/auth/register', 'POST', { email, password, ...(invite ? { inviteToken: invite } : {}), ...(inviteCode.trim() && !needsSetup ? { inviteCode: inviteCode.trim() } : {}), ...(needCodeOnRegister ? { emailCode: code } : {}), ...tsBody() });
        } finally { tsUsed(); }
      }
      if (mode === 'register') clearInviteRef();
      if (!t?.accessToken) { setNote(t?.message ?? tr('注册成功，等待管理员审核')); return; } // 202 待审核
      setTokens(t); onDone();
    } catch (x) {
      setErr(errText(x));
    } finally { setBusy(false); }
  }

  const title = mode === 'forgot' ? tr('重置密码') : mode === 'login' ? tr('欢迎回来') : needsSetup ? tr('创建管理员账号') : tr('创建账号');
  const sub = mode === 'forgot' ? tr('我们会向你的邮箱发送验证码') : needsSetup ? tr('首次使用：第一个账号将成为平台管理员。') : invite && mode === 'register' ? tr('你收到了加入团队的邀请，注册后会自动加入。') : mode === 'login' ? tr('登录以继续') : registration === 'invite_only' && !invite ? tr('当前仅支持凭邀请码注册') : tr('填写邮箱和密码');
  const linkCls = 'text-sm text-[var(--lx-text-2)] hover:text-[var(--lx-text)] underline underline-offset-4';

  return (
    <div className="min-h-full grid place-items-center p-6 bg-[var(--lx-bg)]">
      <div className="w-full flex flex-col items-center">
      <form onSubmit={submit} className="w-full max-w-sm flex flex-col gap-4">
        <div className="flex flex-col items-center gap-1.5 mb-3">
          <Brand name={brand} logoUrl={logoUrl} />
          {tagline && <p className="text-xs text-[var(--lx-text-3)] text-center">{tagline}</p>}
        </div>
        <h1 className="lx-serif text-3xl text-center">{title}</h1>
        <p className="text-sm text-[var(--lx-text-2)] text-center -mt-2">{sub}</p>

        {mode === 'login' && emailOn && (
          <div className="inline-flex self-center p-0.5 rounded-lg bg-[var(--lx-hover)]" role="radiogroup" aria-label={tr('登录方式')}>
            {([['password', tr('密码登录')], ['code', tr('验证码登录')]] as const).map(([k, label]) => (
              <button key={k} type="button" role="radio" aria-checked={method === k} onClick={() => { setMethod(k); setErr(''); setNote(''); }}
                className={cx('px-3 h-8 text-[14px] rounded-md', method === k ? 'bg-[var(--lx-surface)] shadow-sm' : 'text-[var(--lx-text-2)]')}>{label}</button>
            ))}
          </div>
        )}

        <input className={fieldCls} type="email" placeholder={tr('邮箱')} autoComplete="email" aria-label={tr('邮箱')}
          value={email} onChange={e => setEmail(e.target.value)} required />

        {useCode && (
          <div className="flex gap-2">
            <input className={fieldCls} inputMode="numeric" autoComplete="one-time-code" placeholder={tr('6 位验证码')} aria-label={tr('邮箱验证码')}
              maxLength={6} pattern="\d{6}" value={code} onChange={e => setCode(e.target.value.replace(/\D/g, ''))} required={codeSent || mode !== 'forgot'} />
            <CodeButton disabled={!email || tsMissing} onSend={sendCode} />
          </div>
        )}

        {(mode !== 'login' || method === 'password' || !emailOn) && (mode !== 'forgot' || codeSent) && (
          <input className={fieldCls} type="password" placeholder={mode === 'forgot' ? tr('新密码（至少 8 位）') : tr('密码（至少 8 位）')} aria-label={mode === 'forgot' ? tr('新密码') : tr('密码')}
            autoComplete={mode === 'login' ? 'current-password' : 'new-password'} minLength={8}
            value={password} onChange={e => setPassword(e.target.value)} required />
        )}
        {mode === 'forgot' && codeSent && (
          <input className={fieldCls} type="password" placeholder={tr('确认新密码')} aria-label={tr('确认新密码')} autoComplete="new-password" minLength={8}
            value={password2} onChange={e => setPassword2(e.target.value)} required />
        )}

        {mode === 'login' && method === 'password' && totpRequired && (
          <div className="flex flex-col gap-2">
            <input className={fieldCls} autoComplete="one-time-code" placeholder={tr('6 位动态验证码或 8 位备用恢复码')} aria-label={tr('两步验证码')}
              value={totpCode} onChange={e => setTotpCode(e.target.value)} autoFocus required />
            <button type="button" className="text-xs text-left text-[var(--lx-text-2)] hover:text-[var(--lx-text)] underline underline-offset-2"
              onClick={() => { setTotpRequired(false); setTotpCode(''); setErr(''); setNote(''); }}>{tr('返回重新输入账号密码')}</button>
          </div>
        )}

        {mode === 'register' && !needsSetup && <InviteCodeField value={inviteCode} onChange={setInviteCode} required={registration === 'invite_only' && !invite} />}

        {siteKey && <Turnstile provider={auth?.turnstile?.provider} ref={tsRef} siteKey={siteKey} onToken={setTs} onError={setErr} />}

        {err && <div className="text-sm text-[var(--lx-danger)]" role="alert">{err}</div>}
        {note && <div className="text-sm text-[var(--lx-text-2)]" role="status">{note}</div>}

        {(mode !== 'forgot' || codeSent) && (
          <Button variant="primary" type="submit" className="h-11"
            disabled={busy || ((mode === 'register' || (mode === 'login' && (method === 'password' || !emailOn))) && tsMissing)}>
            {mode === 'forgot' ? tr('重置密码') : mode === 'login' ? tr('登录') : tr('注册')}
          </Button>
        )}

        {mode !== 'forgot' && Object.values(auth?.oauth ?? {}).some(p => p.enabled) && !needsSetup && (
          <>
            <div className="flex items-center gap-3 text-xs text-[var(--lx-text-3,var(--lx-text-2))]"><span className="h-px flex-1 bg-[var(--lx-border)]" />{tr('或')}<span className="h-px flex-1 bg-[var(--lx-border)]" /></div>
            {Object.entries(auth?.oauth ?? {}).map(([provider,p]) => p.enabled && <Button key={provider} type="button" className="h-11" disabled={busy} onClick={() => {
              if (!nativeOAuthAvailable()) return startGoogleLogin(provider);
              setBusy(true); setErr(''); setNote('');
              nativeGoogleLogin(provider).then(t => { setTokens(t); onDone(); }).catch(x => setErr(errText(x))).finally(() => setBusy(false));
            }}>{provider === 'google' && <GoogleIcon />}{tr('使用 {0} 登录', ({google:'Google',github:'GitHub',qq:'QQ',wechat:tr('微信')} as Record<string,string>)[provider] ?? provider)}</Button>)}
          </>
        )}

        {mode === 'forgot' ? (
          <button type="button" className={linkCls} onClick={() => switchMode('login')}>{tr('返回登录')}</button>
        ) : !needsSetup && (registration !== 'closed' || invite) && (
          <button type="button" className={linkCls} onClick={() => switchMode(mode === 'login' ? 'register' : 'login')}>
            {mode === 'login' ? tr('没有账号？注册') : tr('已有账号？登录')}
          </button>
        )}
        {mode === 'login' && !needsSetup && (auth?.passwordResetEnabled
          ? <button type="button" className="text-xs text-center text-[var(--lx-text-3,var(--lx-text-2))] hover:text-[var(--lx-text)]" onClick={() => switchMode('forgot')}>{tr('忘记密码？')}</button>
          : <p className="text-xs text-center text-[var(--lx-text-3,var(--lx-text-2))]">{tr('忘记密码？请联系管理员重置')}</p>)}
      </form>
      <LanguageSelect className="mt-4 text-xs bg-transparent text-[var(--lx-text-2)] rounded-md px-1 py-0.5" />
      <div className="flex gap-4 text-xs justify-center text-[var(--lx-text-2)]">{[['/terms/',tr('用户协议')],['/privacy/',tr('隐私政策')],['/help/',tr('帮助')]].map(([path,title])=><button type="button" key={path} onClick={()=>openHelp(path)}>{title}</button>)}</div>
      {footer}
      </div>
    </div>
  );
}
