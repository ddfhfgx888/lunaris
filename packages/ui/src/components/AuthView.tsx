import { openHelp } from '../lib/help';
import { LanguageSelect } from './LanguageSelect';
import { tr } from '../i18n';
import { useEffect, useRef, useState } from 'react';
import { ArrowRight, KeyRound, Mail, ShieldAlert, ShieldCheck } from 'lucide-react';
import { api, ApiError, setTokens, type Tokens } from '../lib/api';
import { nativeGoogleLogin, nativeOAuthAvailable, startGoogleLogin, takeResetHash, type AuthBoot } from '../lib/authExtras';
import { Button } from './Button';
import { clearInviteRef, readInviteRef } from '../lib/inviteRef';
import { InviteCodeField } from './InviteFriends';
import { Turnstile, type TurnstileHandle } from './Turnstile';
import { cx, fieldCls, fieldStyle } from './ui';

export { fieldCls, fieldStyle };

/** Lunaris 品牌标志（暖瓷几何 L 与陶土月轮）；管理员配置了自己的 Logo 时用配置的 */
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
    <Button type="button" className="shrink-0 h-11 px-3.5 min-w-[112px]" disabled={disabled || busy || left > 0}
      onClick={async () => { setBusy(true); try { const n = await onSend(); if (typeof n === 'number') setLeft(n); } finally { setBusy(false); } }}>
      {left > 0 ? tr('{0} 秒后重发', left) : tr('获取验证码')}
    </Button>
  );
}

type Mode = 'login' | 'register' | 'forgot';
type Step = 'email' | 'challenge';

type IdentifyResp = {
  action: 'login' | 'register';
  email: string;
  methods: ('password' | 'code')[];
  primaryMethod: 'password' | 'code';
  requireEmailCode: boolean;
  requireTotp: boolean;
  riskLevel: 'low' | 'elevated' | 'high';
  riskHint: string;
  inviteRequired: boolean;
};

export function AuthView({ brand, logoUrl, tagline, registration, needsSetup, invite, auth, initialError, initialEmail, footer, onDone }: {
  brand: string; logoUrl?: string | null; tagline?: string | null; registration: string; needsSetup: boolean; invite?: string;
  auth?: AuthBoot;
  initialError?: string;
  initialEmail?: string;
  footer?: React.ReactNode;
  onDone: () => void;
}) {
  const [resetEmail] = useState(() => takeResetHash());
  const [inviteCode, setInviteCode] = useState(() => readInviteRef());
  const [step, setStep] = useState<Step>(resetEmail || needsSetup ? 'challenge' : 'email');
  const [mode, setMode] = useState<Mode>(resetEmail ? 'forgot' : needsSetup || invite || inviteCode ? 'register' : 'login');
  const [method, setMethod] = useState<'password' | 'code'>('password');
  const [email, setEmail] = useState(resetEmail ?? initialEmail ?? '');
  const [password, setPassword] = useState('');
  const [password2, setPassword2] = useState('');
  const [code, setCode] = useState('');
  const [requireEmailCode, setRequireEmailCode] = useState(false);
  const [totpRequired, setTotpRequired] = useState(false);
  const [totpCode, setTotpCode] = useState('');
  const [riskLevel, setRiskLevel] = useState<'low' | 'elevated' | 'high'>('low');
  const [riskHint, setRiskHint] = useState('');
  const [codeSent, setCodeSent] = useState(!!resetEmail);
  const [err, setErr] = useState(initialError ?? '');
  const [note, setNote] = useState('');
  const [busy, setBusy] = useState(false);
  const [ts, setTs] = useState('');
  const tsRef = useRef<TurnstileHandle>(null);

  const emailOn = !!auth?.emailEnabled;
  const siteKey = auth?.turnstile?.enabled ? auth.turnstile.siteKey : undefined;
  const needCodeOnRegister = mode === 'register' && (!!auth?.requireEmailVerification || requireEmailCode) && !needsSetup;
  const useCode = mode === 'forgot' || needCodeOnRegister || (mode === 'login' && (method === 'code' || requireEmailCode) && emailOn);
  const tsMissing = !!siteKey && !ts;
  const tsBody = () => (siteKey ? { cfTurnstileToken: ts } : {});
  const tsUsed = () => { if (siteKey) tsRef.current?.reset(); };

  function resetToEmail() {
    setStep('email');
    setErr('');
    setNote('');
    setPassword('');
    setPassword2('');
    setCode('');
    setTotpRequired(false);
    setTotpCode('');
    setRequireEmailCode(false);
    setRiskLevel('low');
    setRiskHint('');
    setCodeSent(false);
  }

  function switchMode(m: Mode) {
    setMode(m);
    setErr('');
    setNote('');
    setCode('');
    setTotpRequired(false);
    setTotpCode('');
    setCodeSent(false);
    setPassword('');
    setPassword2('');
    if (m === 'forgot') setStep('challenge');
  }

  async function identifyEmail(e: React.FormEvent) {
    e.preventDefault();
    const cleaned = email.trim().toLowerCase();
    if (!cleaned || !cleaned.includes('@')) {
      setErr(tr('请输入有效的邮箱地址'));
      return;
    }
    setBusy(true);
    setErr('');
    setNote('');
    try {
      const res = await api<IdentifyResp>('/auth/identify', 'POST', { email: cleaned });
      setEmail(res.email || cleaned);
      const nextMode: Mode = needsSetup || invite || inviteCode ? 'register' : (res.action === 'register' && registration !== 'closed' ? 'register' : 'login');
      setMode(nextMode);
      setMethod(res.primaryMethod === 'code' && emailOn ? 'code' : 'password');
      setRequireEmailCode(!!res.requireEmailCode);
      setTotpRequired(!!res.requireTotp && nextMode === 'login');
      setRiskLevel(res.riskLevel || 'low');
      setRiskHint(res.riskHint || '');
      setStep('challenge');
    } catch (x) {
      setErr(errText(x));
    } finally {
      setBusy(false);
    }
  }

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

  async function submitChallenge(e: React.FormEvent) {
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
      if (mode === 'login' && method === 'code' && emailOn && !requireEmailCode) {
        t = await api('/auth/login/email', 'POST', { email, code });
      } else if (mode === 'login') {
        try {
          t = await api('/auth/login', 'POST', {
            email,
            password,
            ...(requireEmailCode && code.trim() ? { emailCode: code.trim() } : {}),
            ...(totpRequired && totpCode.trim() ? { totpCode: totpCode.trim() } : {}),
            ...tsBody(),
          });
        } catch (loginErr) {
          if (loginErr instanceof ApiError && loginErr.code === 'auth.email_code_required') {
            setRequireEmailCode(true);
            setRiskLevel('high');
            setRiskHint(loginErr.message || tr('风控策略要求额外完成邮箱验证码验证'));
            return;
          }
          if (loginErr instanceof ApiError && loginErr.code === 'auth.totp_required') {
            setTotpRequired(true);
            setNote(tr('该账号已开启两步验证，请输入身份验证器中的 6 位动态验证码或备用恢复码。'));
            return;
          }
          throw loginErr;
        } finally { tsUsed(); }
      } else {
        try {
          t = await api('/auth/register', 'POST', {
            email,
            password,
            ...(invite ? { inviteToken: invite } : {}),
            ...(inviteCode.trim() && !needsSetup ? { inviteCode: inviteCode.trim() } : {}),
            ...(needCodeOnRegister ? { emailCode: code } : {}),
            ...tsBody(),
          });
        } finally { tsUsed(); }
      }
      if (mode === 'register') clearInviteRef();
      if (!t?.accessToken) { setNote(t?.message ?? tr('注册成功，等待管理员审核')); return; }
      setTokens(t); onDone();
    } catch (x) {
      setErr(errText(x));
    } finally { setBusy(false); }
  }

  const oauthProviders = Object.entries(auth?.oauth ?? {}).filter(([, p]) => p.enabled);
  const heading =
    step === 'email'
      ? (needsSetup ? tr('创建管理员账号') : tr('欢迎来到 {0}', brand))
      : mode === 'forgot'
        ? tr('重置密码')
        : mode === 'register'
          ? (needsSetup ? tr('创建管理员账号') : tr('创建您的账号'))
          : tr('验证您的身份');

  const subtitle =
    step === 'email'
      ? (tagline || tr('输入您的邮箱地址，系统将自动识别账号与安全验证方式'))
      : mode === 'forgot'
        ? tr('通过邮箱验证码重设密码')
        : mode === 'register'
          ? (needsSetup ? tr('首次使用：第一个账号将成为平台管理员') : registration === 'invite_only' && !invite ? tr('当前仅支持凭邀请码注册') : tr('设置登录密码以完成注册'))
          : (requireEmailCode || totpRequired ? tr('按当前账号安全风控策略完成验证') : tr('请输入密码以继续'));

  const inputCls = cx(fieldCls, 'h-11 rounded-xl px-3.5 text-[14.5px]');
  const subtleLink = 'text-xs text-[var(--lx-text-2)] hover:text-[var(--lx-text)] underline-offset-4 hover:underline transition-colors';

  return (
    <div className="min-h-full flex flex-col bg-[var(--lx-bg)] lx-safe-top lx-safe-bottom">
      {/* 顶栏：右上角精致地球仪语言浮层 */}
      <header className="w-full px-5 sm:px-8 pt-4 flex items-center justify-between">
        <Brand name={brand} logoUrl={logoUrl} size="sm" />
        <LanguageSelect scope="app" align="right" />
      </header>

      {/* 主体居中卡片 */}
      <main className="flex-1 grid place-items-center px-4 py-8">
        <div className="w-full max-w-[408px] flex flex-col items-center">
          <div className="w-full rounded-[24px] border border-[var(--lx-border)] bg-[var(--lx-surface)] p-7 sm:p-8 shadow-[0_12px_40px_rgba(28,25,23,0.05)]">
            <div className="flex flex-col items-center text-center mb-6">
              <div className="mb-3">
                {logoUrl ? <img src={logoUrl} alt="" className="h-11 w-11 rounded-2xl object-contain" /> : <LunarisMark className="h-11 w-11" />}
              </div>
              <h1 className="lx-serif text-[26px] leading-tight text-[var(--lx-text)] m-0">{heading}</h1>
              <p className="text-[13.5px] text-[var(--lx-text-2)] mt-1.5 mb-0 leading-relaxed">{subtitle}</p>
            </div>

            {step === 'email' ? (
              <form onSubmit={identifyEmail} className="flex flex-col gap-3.5">
                {oauthProviders.length > 0 && !needsSetup && (
                  <>
                    <div className="flex flex-col gap-2">
                      {oauthProviders.map(([provider]) => (
                        <Button
                          key={provider}
                          type="button"
                          className="h-11 rounded-xl w-full justify-center font-medium"
                          disabled={busy}
                          onClick={() => {
                            if (!nativeOAuthAvailable()) return startGoogleLogin(provider);
                            setBusy(true); setErr(''); setNote('');
                            nativeGoogleLogin(provider).then(t => { setTokens(t); onDone(); }).catch(x => setErr(errText(x))).finally(() => setBusy(false));
                          }}
                        >
                          {provider === 'google' && <GoogleIcon />}
                          {tr('使用 {0} 继续', ({ google: 'Google', github: 'GitHub', qq: 'QQ', wechat: tr('微信') } as Record<string, string>)[provider] ?? provider)}
                        </Button>
                      ))}
                    </div>
                    <div className="flex items-center gap-3 text-[11.5px] text-[var(--lx-text-3)] my-0.5">
                      <span className="h-px flex-1 bg-[var(--lx-border)]" />
                      <span>{tr('或使用邮箱继续')}</span>
                      <span className="h-px flex-1 bg-[var(--lx-border)]" />
                    </div>
                  </>
                )}

                <label className="flex flex-col gap-1.5">
                  <span className="text-xs font-medium text-[var(--lx-text-2)]">{tr('电子邮箱')}</span>
                  <input
                    className={inputCls}
                    type="email"
                    placeholder="name@example.com"
                    autoComplete="email"
                    aria-label={tr('邮箱')}
                    value={email}
                    onChange={e => setEmail(e.target.value)}
                    autoFocus
                    required
                  />
                </label>

                {err && <div className="text-xs text-[var(--lx-danger)] bg-[color-mix(in_srgb,var(--lx-danger)_8%,transparent)] px-3 py-2 rounded-xl" role="alert">{err}</div>}
                {note && <div className="text-xs text-[var(--lx-text-2)] bg-[var(--lx-card)] px-3 py-2 rounded-xl" role="status">{note}</div>}

                <Button variant="primary" type="submit" className="h-11 rounded-xl w-full mt-1 font-medium" disabled={busy || !email.trim()}>
                  <span>{busy ? tr('正在检查安全策略…') : tr('继续')}</span>
                  {!busy && <ArrowRight size={15} />}
                </Button>
              </form>
            ) : (
              <form onSubmit={submitChallenge} className="flex flex-col gap-3.5">
                {/* 已输入的邮箱胶囊，支持一键返回修改 */}
                <div className="flex items-center justify-between gap-2 px-3.5 h-10 rounded-xl bg-[var(--lx-card)] border border-[var(--lx-border)] text-[13.5px]">
                  <span className="inline-flex items-center gap-2 min-w-0 text-[var(--lx-text)]">
                    <Mail size={14} className="text-[var(--lx-text-3)] shrink-0" />
                    <span className="truncate font-medium">{email}</span>
                  </span>
                  {!needsSetup && (
                    <button type="button" onClick={resetToEmail} className="text-xs font-medium text-[var(--lx-accent)] hover:underline shrink-0">
                      {tr('更改')}
                    </button>
                  )}
                </div>

                {/* 风控自适应提示条 */}
                {(riskHint || riskLevel !== 'low') && mode === 'login' && (
                  <div className={cx(
                    'flex items-start gap-2 px-3 py-2 rounded-xl text-xs border leading-relaxed',
                    riskLevel === 'high'
                      ? 'bg-[#FEF3C7]/70 dark:bg-[#78350F]/25 border-[#F59E0B]/40 text-[#92400E] dark:text-[#FCD34D]'
                      : 'bg-[var(--lx-card)] border-[var(--lx-border)] text-[var(--lx-text-2)]',
                  )}>
                    {riskLevel === 'high' ? <ShieldAlert size={14} className="shrink-0 mt-0.5" /> : <ShieldCheck size={14} className="shrink-0 mt-0.5 text-[var(--lx-accent)]" />}
                    <span>{riskHint || tr('已按账号风控状态动态启用加强验证')}</span>
                  </div>
                )}

                {needsSetup && (
                  <input className={inputCls} type="email" placeholder={tr('管理员邮箱')} autoComplete="email" value={email} onChange={e => setEmail(e.target.value)} required />
                )}

                {/* 密码输入（纯验证码登录时隐藏） */}
                {(mode !== 'login' || method === 'password' || requireEmailCode || !emailOn) && (mode !== 'forgot' || codeSent) && (
                  <label className="flex flex-col gap-1.5">
                    <span className="text-xs font-medium text-[var(--lx-text-2)]">{mode === 'forgot' ? tr('新密码') : tr('密码')}</span>
                    <input
                      className={inputCls}
                      type="password"
                      placeholder={mode === 'forgot' ? tr('至少 8 位新密码') : tr('输入密码（至少 8 位）')}
                      aria-label={mode === 'forgot' ? tr('新密码') : tr('密码')}
                      autoComplete={mode === 'login' ? 'current-password' : 'new-password'}
                      minLength={8}
                      value={password}
                      onChange={e => setPassword(e.target.value)}
                      autoFocus={mode !== 'forgot' && !useCode}
                      required
                    />
                  </label>
                )}

                {mode === 'forgot' && codeSent && (
                  <input className={inputCls} type="password" placeholder={tr('确认新密码')} aria-label={tr('确认新密码')} autoComplete="new-password" minLength={8}
                    value={password2} onChange={e => setPassword2(e.target.value)} required />
                )}

                {/* 邮箱验证码（由风控、注册策略、忘记密码或用户切换触发） */}
                {useCode && (
                  <div className="flex flex-col gap-1.5">
                    <span className="text-xs font-medium text-[var(--lx-text-2)]">{tr('邮箱验证码')}</span>
                    <div className="flex gap-2">
                      <input
                        className={cx(inputCls, 'font-mono tracking-widest')}
                        inputMode="numeric"
                        autoComplete="one-time-code"
                        placeholder={tr('6 位验证码')}
                        aria-label={tr('邮箱验证码')}
                        maxLength={6}
                        pattern="\d{6}"
                        value={code}
                        onChange={e => setCode(e.target.value.replace(/\D/g, ''))}
                        required={codeSent || mode !== 'forgot'}
                      />
                      <CodeButton disabled={!email || tsMissing} onSend={sendCode} />
                    </div>
                  </div>
                )}

                {/* 两步验证 TOTP（由风控/账号 2FA 设置触发） */}
                {mode === 'login' && totpRequired && (
                  <label className="flex flex-col gap-1.5">
                    <span className="text-xs font-medium text-[var(--lx-text-2)] inline-flex items-center gap-1.5">
                      <KeyRound size={12} className="text-[var(--lx-accent)]" />{tr('两步验证（2FA / 备用恢复码）')}
                    </span>
                    <input
                      className={cx(inputCls, 'font-mono tracking-widest')}
                      autoComplete="one-time-code"
                      placeholder={tr('6 位动态验证码或 8 位备用恢复码')}
                      aria-label={tr('两步验证码')}
                      value={totpCode}
                      onChange={e => setTotpCode(e.target.value)}
                      required
                    />
                  </label>
                )}

                {mode === 'register' && !needsSetup && <InviteCodeField value={inviteCode} onChange={setInviteCode} required={registration === 'invite_only' && !invite} />}

                {siteKey && <Turnstile provider={auth?.turnstile?.provider} ref={tsRef} siteKey={siteKey} onToken={setTs} onError={setErr} />}

                {err && <div className="text-xs text-[var(--lx-danger)] bg-[color-mix(in_srgb,var(--lx-danger)_8%,transparent)] px-3 py-2 rounded-xl" role="alert">{err}</div>}
                {note && <div className="text-xs text-[var(--lx-text-2)] bg-[var(--lx-card)] px-3 py-2 rounded-xl" role="status">{note}</div>}

                {(mode !== 'forgot' || codeSent) && (
                  <Button
                    variant="primary"
                    type="submit"
                    className="h-11 rounded-xl w-full mt-1 font-medium"
                    disabled={busy || ((mode === 'register' || (mode === 'login' && (method === 'password' || !emailOn))) && tsMissing)}
                  >
                    {busy ? tr('验证中…') : mode === 'forgot' ? tr('重置密码') : mode === 'login' ? tr('登录') : tr('创建账号')}
                  </Button>
                )}

                {/* 辅助切换操作 */}
                <div className="flex flex-wrap items-center justify-between gap-2 pt-2 border-t border-[var(--lx-border)]">
                  {mode === 'login' && emailOn && !requireEmailCode && (
                    <button type="button" className={subtleLink} onClick={() => { setMethod(m => m === 'password' ? 'code' : 'password'); setErr(''); setNote(''); }}>
                      {method === 'password' ? tr('改用邮箱验证码登录') : tr('改用密码登录')}
                    </button>
                  )}
                  {mode === 'login' && auth?.passwordResetEnabled && (
                    <button type="button" className={subtleLink} onClick={() => switchMode('forgot')}>{tr('忘记密码？')}</button>
                  )}
                  {mode === 'login' && registration !== 'closed' && !needsSetup && (
                    <button type="button" className={subtleLink} onClick={() => switchMode('register')}>{tr('注册新账号')}</button>
                  )}
                  {(mode === 'register' || mode === 'forgot') && !needsSetup && (
                    <button type="button" className={subtleLink} onClick={() => switchMode('login')}>{tr('已有账号？返回登录')}</button>
                  )}
                </div>
              </form>
            )}
          </div>

          {footer && <div className="mt-4 w-full flex flex-col items-center">{footer}</div>}

          <div className="flex items-center justify-center gap-4 text-xs text-[var(--lx-text-3)] mt-6">
            <a className="hover:text-[var(--lx-text)] transition-colors" href="/terms/" target="_blank" rel="noreferrer">{tr('用户协议')}</a>
            <span>·</span>
            <a className="hover:text-[var(--lx-text)] transition-colors" href="/privacy/" target="_blank" rel="noreferrer">{tr('隐私政策')}</a>
            <span>·</span>
            <button type="button" className="hover:text-[var(--lx-text)] transition-colors" onClick={() => openHelp()}>{tr('帮助')}</button>
          </div>
        </div>
      </main>
    </div>
  );
}
