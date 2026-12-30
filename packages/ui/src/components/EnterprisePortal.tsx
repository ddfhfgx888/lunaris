// 企业内部统一门户（/app/admin、/app/staff、/app/support-desk）：
//   - 完全独立于普通用户 AI 服务（/app/）的第二套系统
//   - 统一内部账号登录体系：平台管理员（admin）、运营专员（ops）与客服坐席（support）共用一套门户入口
//   - 平台管理员一次登录即可在顶部栏无缝切换「管理后台」与「客服工作台」
import { applyLangScope, tr } from '../i18n';
import { useCallback, useEffect, useState } from 'react';
import { ExternalLink, Headphones, KeyRound, Loader2, LogOut, ShieldCheck } from 'lucide-react';
import { api, ApiError, apiUrl, hasTokens, setTokens, type Tokens } from '../lib/api';
import { showToast } from '../lib/copy';
import { Admin } from './Admin';
import type { BrandConfig } from './AdminBrand';
import { OpsPanel } from './AdminProtection';
import { Brand } from './AuthView';
import { Button } from './Button';
import { LanguageSelect } from './LanguageSelect';
import { SetupView } from './SetupView';
import { SupportDesk, getDeskToken, setDeskToken } from './SupportDesk';
import { cx, fieldCls, fieldStyle } from './ui';

type PortalRole = 'admin' | 'ops' | 'support';
type PortalTab = 'admin' | 'support';

type PortalLoginResp = {
  role: PortalRole;
  account: string;
  displayName?: string;
  adminTokens?: Tokens;
  supportToken?: string;
};

export function EnterprisePortal({
  brand,
  logoUrl,
  initialMode = 'admin',
  onBrandUpdated,
}: {
  brand: string;
  logoUrl?: string | null;
  initialMode?: PortalTab;
  onBrandUpdated?: (b: BrandConfig) => void;
}) {
  const [booting, setBooting] = useState(true);
  const [role, setRole] = useState<PortalRole | null>(null);
  const [account, setAccount] = useState('');
  const [tab, setTab] = useState<PortalTab>(initialMode);
  const [adminTab, setAdminTab] = useState<string | undefined>();
  const [setupModel, setSetupModel] = useState(false);
  const [switchingSupport, setSwitchingSupport] = useState(false);

  // 登录表单状态
  const [acctInput, setAcctInput] = useState('');
  const [password, setPassword] = useState('');
  const [totpRequired, setTotpRequired] = useState(false);
  const [totpCode, setTotpCode] = useState('');
  const [loginBusy, setLoginBusy] = useState(false);
  const [loginErr, setLoginErr] = useState('');

  useEffect(() => {
    applyLangScope('admin');
  }, []);

  const ensureAdminSupportToken = useCallback(async () => {
    if (getDeskToken()) return true;
    try {
      const res = await api<{ accessToken: string }>('/portal/support-token', 'POST', {});
      if (res?.accessToken) {
        setDeskToken(res.accessToken);
        return true;
      }
    } catch {
      return false;
    }
    return false;
  }, []);

  const restoreSession = useCallback(async () => {
    setBooting(true);
    try {
      // 1. 优先恢复平台管理员 / 运营专员会话
      if (hasTokens()) {
        try {
          const me = await api<{ id: string; email: string; displayName?: string; platformRole?: string }>('/me');
          if (me.platformRole === 'admin' || me.platformRole === 'ops') {
            setRole(me.platformRole);
            setAccount(me.displayName?.trim() || me.email);
            if (me.platformRole === 'admin') {
              // 后台静默同步关联客服令牌，使管理员可一键切换客服工作台
              await ensureAdminSupportToken();
              // 首次安装刚完成且尚未配置模型时，引导添加第一个模型渠道
              try {
                const mr = await api<{ data: unknown[] }>('/models?includeLocked=1');
                if (initialMode === 'admin' && (!mr.data || mr.data.length === 0)) {
                  setSetupModel(true);
                }
              } catch { /* ignore */ }
              setTab(initialMode === 'support' ? 'support' : 'admin');
            } else {
              setTab(initialMode === 'support' && getDeskToken() ? 'support' : 'admin');
            }
            return;
          }
        } catch {
          // 令牌失效或非企业账号，继续检查独立客服令牌
        }
      }
      // 2. 恢复纯客服坐席会话
      const deskTok = getDeskToken();
      if (deskTok) {
        const res = await fetch(apiUrl('/support-desk/me'), {
          headers: { Accept: 'application/json', Authorization: `Bearer ${deskTok}` },
        });
        if (res.ok) {
          const data = await res.json().catch(() => ({}));
          setRole('support');
          setAccount(data?.agent?.displayName || data?.agent?.username || tr('客服坐席'));
          setTab('support');
          return;
        }
        setDeskToken(null);
      }
      setRole(null);
    } finally {
      setBooting(false);
    }
  }, [ensureAdminSupportToken, initialMode]);

  useEffect(() => {
    void restoreSession();
  }, [restoreSession]);

  const logout = useCallback(async () => {
    const deskTok = getDeskToken();
    if (deskTok) {
      try {
        await fetch(apiUrl('/support-desk/me/status'), {
          method: 'PATCH',
          headers: { 'Content-Type': 'application/json', Authorization: `Bearer ${deskTok}` },
          body: JSON.stringify({ online: false }),
        });
      } catch { /* ignore */ }
    }
    setDeskToken(null);
    setTokens(null);
    setRole(null);
    setAccount('');
    setSetupModel(false);
    setTotpRequired(false);
    setTotpCode('');
    setPassword('');
    setLoginErr('');
  }, []);

  const switchToSupport = useCallback(async () => {
    if (role === 'admin' && !getDeskToken()) {
      setSwitchingSupport(true);
      const ok = await ensureAdminSupportToken();
      setSwitchingSupport(false);
      if (!ok) {
        showToast(tr('初始化客服工作台会话失败，请重试'), 'err');
        return;
      }
    }
    setSetupModel(false);
    setTab('support');
    if (location.pathname !== '/app/support-desk') {
      history.replaceState(null, '', '/app/support-desk');
    }
  }, [ensureAdminSupportToken, role]);

  const switchToAdmin = useCallback(() => {
    setSetupModel(false);
    setTab('admin');
    if (location.pathname !== '/app/admin') {
      history.replaceState(null, '', '/app/admin');
    }
  }, []);

  const submitLogin = async (e: React.FormEvent) => {
    e.preventDefault();
    setLoginBusy(true);
    setLoginErr('');
    try {
      const res = await api<PortalLoginResp>('/portal/auth/login', 'POST', {
        account: acctInput.trim(),
        password,
        ...(totpRequired && totpCode.trim() ? { totpCode: totpCode.trim() } : {}),
      });
      if (res.adminTokens) {
        setTokens(res.adminTokens);
      } else {
        setTokens(null);
      }
      if (res.supportToken) {
        setDeskToken(res.supportToken);
      } else {
        setDeskToken(null);
      }
      setRole(res.role);
      setAccount(res.displayName?.trim() || res.account);
      setPassword('');
      setTotpRequired(false);
      setTotpCode('');
      if (res.role === 'support') {
        setTab('support');
        history.replaceState(null, '', '/app/support-desk');
      } else {
        const target: PortalTab = initialMode === 'support' && res.supportToken ? 'support' : 'admin';
        setTab(target);
        history.replaceState(null, '', target === 'support' ? '/app/support-desk' : '/app/admin');
      }
    } catch (err) {
      if (err instanceof ApiError && err.code === 'auth.totp_required') {
        setTotpRequired(true);
        setLoginErr(err.message);
      } else {
        setLoginErr(err instanceof ApiError ? err.message : tr('登录失败，请检查网络与账号信息'));
      }
    } finally {
      setLoginBusy(false);
    }
  };

  if (booting) {
    return (
      <div className="h-full grid place-items-center bg-[var(--lx-bg)] text-[var(--lx-text-2)] text-sm">
        <span className="inline-flex items-center gap-2"><Loader2 size={16} className="animate-spin" />{tr('正在加载企业内部系统…')}</span>
      </div>
    );
  }

  if (!role) {
    return (
      <div className="h-full overflow-y-auto bg-[var(--lx-bg)]">
        <div className="min-h-full grid place-items-center p-6">
          <div className="w-full max-w-[400px] flex flex-col gap-5">
            <div className="flex items-center justify-between gap-2">
              <Brand name={brand} logoUrl={logoUrl} size="lg" />
              <LanguageSelect scope="admin" className="text-xs bg-transparent text-[var(--lx-text-2)] rounded-md px-1.5 py-1" />
            </div>

            <form
              onSubmit={submitLogin}
              className="rounded-2xl border border-[var(--lx-border)] bg-[var(--lx-surface)] p-6 flex flex-col gap-4 shadow-[0_1px_3px_rgba(0,0,0,0.04)]"
            >
              <div className="flex flex-col gap-1">
                <div className="inline-flex items-center gap-1.5 self-start px-2 py-0.5 rounded-full text-[11px] font-medium bg-[color-mix(in_srgb,var(--lx-accent)_12%,transparent)] text-[var(--lx-accent)]">
                  <ShieldCheck size={12} />
                  {tr('企业内部统一系统')}
                </div>
                <h1 className="lx-serif text-[22px] leading-snug mt-1">{tr('管理后台与客服工作台')}</h1>
                <p className="text-xs text-[var(--lx-text-2)] leading-relaxed">
                  {tr('平台管理员、运营专员与客服坐席共用本入口登录。管理员登录后可一键切换管理后台与客服工作台。')}
                </p>
              </div>

              <label className="flex flex-col gap-1.5 text-xs text-[var(--lx-text-2)]">
                <span>{tr('企业内部账号')}</span>
                <input
                  className={fieldCls}
                  style={fieldStyle}
                  placeholder={tr('管理员邮箱 / 客服用户名')}
                  value={acctInput}
                  onChange={e => setAcctInput(e.target.value)}
                  autoComplete="username"
                  autoFocus
                  required
                />
              </label>

              <label className="flex flex-col gap-1.5 text-xs text-[var(--lx-text-2)]">
                <span>{tr('密码')}</span>
                <input
                  type="password"
                  className={fieldCls}
                  style={fieldStyle}
                  value={password}
                  onChange={e => setPassword(e.target.value)}
                  autoComplete="current-password"
                  required
                />
              </label>

              {totpRequired && (
                <label className="flex flex-col gap-1.5 text-xs text-[var(--lx-text-2)]">
                  <span className="inline-flex items-center gap-1"><KeyRound size={12} />{tr('两步验证码（2FA）')}</span>
                  <input
                    className={fieldCls}
                    style={fieldStyle}
                    placeholder={tr('6 位动态码或备用恢复码')}
                    value={totpCode}
                    onChange={e => setTotpCode(e.target.value)}
                    autoComplete="one-time-code"
                    required
                  />
                </label>
              )}

              {loginErr && (
                <div className="text-xs text-[var(--lx-danger)] bg-[color-mix(in_srgb,var(--lx-danger)_8%,transparent)] border border-[color-mix(in_srgb,var(--lx-danger)_24%,transparent)] rounded-lg px-3 py-2" role="alert">
                  {loginErr}
                </div>
              )}

              <Button type="submit" variant="primary" className="h-10 mt-1" disabled={loginBusy}>
                {loginBusy ? tr('正在验证身份…') : tr('登录企业门户')}
              </Button>
            </form>

            <div className="flex items-center justify-between text-xs text-[var(--lx-text-3)] px-1">
              <span>{tr('普通用户请访问用户端')}</span>
              <a href="/app/" className="inline-flex items-center gap-1 text-[var(--lx-text-2)] hover:text-[var(--lx-text)]">
                {tr('打开用户端')}
                <ExternalLink size={12} />
              </a>
            </div>
          </div>
        </div>
      </div>
    );
  }

  const roleLabel = role === 'admin' ? tr('平台管理员') : role === 'ops' ? tr('运营专员') : tr('客服坐席');

  return (
    <div className="h-full flex flex-col bg-[var(--lx-bg)] overflow-hidden">
      {/* 统一企业门户顶栏：管理员可一键切换管理后台 / 客服工作台 */}
      <header className="h-11 px-3.5 border-b border-[var(--lx-border)] bg-[var(--lx-sidebar)] flex items-center gap-3 shrink-0 z-20">
        <div className="flex items-center gap-2 min-w-0">
          <Brand name={brand} logoUrl={logoUrl} size="sm" textOnly={!logoUrl} />
          <span className="max-sm:hidden px-2 py-0.5 rounded-full text-[11px] font-medium border border-[var(--lx-border)] bg-[var(--lx-surface)] text-[var(--lx-text-2)]">
            {tr('企业内部系统')}
          </span>
        </div>

        <nav className="inline-flex items-center p-0.5 rounded-lg bg-[var(--lx-hover)] gap-0.5" aria-label={tr('企业工作台切换')}>
          {(role === 'admin' || role === 'ops') && (
            <button
              type="button"
              onClick={switchToAdmin}
              className={cx(
                'inline-flex items-center gap-1.5 h-7 px-2.5 rounded-md text-xs font-medium transition-colors',
                tab === 'admin'
                  ? 'bg-[var(--lx-surface)] text-[var(--lx-text)] shadow-[0_0_0_1px_var(--lx-border-strong)]'
                  : 'text-[var(--lx-text-2)] hover:text-[var(--lx-text)]',
              )}
            >
              <ShieldCheck size={13.5} />
              <span>{role === 'admin' ? tr('管理后台') : tr('运营面板')}</span>
            </button>
          )}
          {(role === 'admin' || role === 'support' || (role === 'ops' && !!getDeskToken())) && (
            <button
              type="button"
              disabled={switchingSupport}
              onClick={() => void switchToSupport()}
              className={cx(
                'inline-flex items-center gap-1.5 h-7 px-2.5 rounded-md text-xs font-medium transition-colors',
                tab === 'support'
                  ? 'bg-[var(--lx-surface)] text-[var(--lx-text)] shadow-[0_0_0_1px_var(--lx-border-strong)]'
                  : 'text-[var(--lx-text-2)] hover:text-[var(--lx-text)]',
              )}
            >
              <Headphones size={13.5} />
              <span>{tr('客服工作台')}</span>
            </button>
          )}
        </nav>

        <div className="flex-1" />

        <div className="flex items-center gap-2 text-xs text-[var(--lx-text-2)] min-w-0">
          <span className="max-md:hidden truncate max-w-[180px]" title={account}>{account}</span>
          <span className="max-sm:hidden px-1.5 py-0.5 rounded bg-[var(--lx-hover)] text-[11px] text-[var(--lx-text-2)] shrink-0">
            {roleLabel}
          </span>
          <a
            href="/app/"
            target="_blank"
            rel="noopener noreferrer"
            className="inline-flex items-center gap-1 h-7 px-2 rounded-md text-xs text-[var(--lx-text-2)] hover:bg-[var(--lx-hover)] hover:text-[var(--lx-text)] shrink-0"
          >
            <span className="max-sm:hidden">{tr('用户端')}</span>
            <ExternalLink size={12.5} />
          </a>
          <button
            type="button"
            onClick={() => void logout()}
            title={tr('退出企业门户')}
            className="inline-flex items-center gap-1 h-7 px-2 rounded-md text-xs text-[var(--lx-text-2)] hover:text-[var(--lx-danger)] hover:bg-[var(--lx-hover)] shrink-0"
          >
            <LogOut size={13.5} />
            <span className="max-sm:hidden">{tr('退出')}</span>
          </button>
        </div>
      </header>

      <div className="flex-1 min-h-0 overflow-hidden">
        {setupModel && role === 'admin' ? (
          <SetupView
            onDone={() => {
              setSetupModel(false);
              setAdminTab('models');
            }}
            cancelLabel={tr('进入管理后台')}
            onCancel={() => setSetupModel(false)}
          />
        ) : tab === 'admin' && role === 'admin' ? (
          <Admin
            brandName={brand}
            onBrandUpdated={onBrandUpdated}
            initialTab={adminTab}
            onBack={() => window.open('/app/', '_blank', 'noopener,noreferrer')}
            backLabel={tr('打开用户端')}
            onOpenSupportDesk={() => void switchToSupport()}
            onAddChannel={() => setSetupModel(true)}
          />
        ) : tab === 'admin' && role === 'ops' ? (
          <OpsPanel back={() => window.open('/app/', '_blank', 'noopener,noreferrer')} />
        ) : (
          <SupportDesk brandName={brand} logoUrl={logoUrl} embedded onSessionEnd={() => void logout()} />
        )}
      </div>
    </div>
  );
}
