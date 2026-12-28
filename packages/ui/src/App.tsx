import { OpsPanel } from './components/AdminProtection';
import { initialScope, applyLangScope } from './i18n';
import { tr } from './i18n';
import { useCallback, useEffect, useRef, useState } from 'react';
import { applyAppearance, syncFromServer } from './lib/appearance';
import { billingOn, setBilling } from './lib/money';
import { asSearchMode, PlanCtx, PlanRefreshCtx, type PlanInfo } from './lib/plan';
import { api, configureHost, hasTokens, prefs, setPrefScope, setTokens, switchOrg, type HostConfig } from './lib/api';
import { addingAccount, cancelAddAccount, takeReloginEmail, clearAddingFlag, onAccountChange, rememberCurrent, setProfile, signOutAccount } from './lib/accounts';
import { SESSION_EXPIRED_EVENT } from './lib/draft';
import { SavedAccountsOnLogin } from './components/AccountMenu';
import { CrashScreen, ErrorBoundary } from './components/ErrorBoundary';
import { showToast, ToastHost } from './lib/copy';
import { confirmDialog, DialogHost } from './lib/dialogs';
import { Button } from './components/Button';
import { exchangeOAuthCode, oauthErrorText, takeOAuthResult, type AuthBoot } from './lib/authExtras';
import { Admin } from './components/Admin';
import type { BrandConfig } from './components/AdminBrand';
import { AuthView } from './components/AuthView';
import { SupportDesk } from './components/SupportDesk';
import { configureHelp } from './lib/help';
import { SupportWidget, type SupportBoot } from './components/SupportWidget';
import { SharedChatPage } from './components/SharedChatPage';
import { ForcedPasswordView } from './components/PasswordUi';
import { ChatView, type Model } from './components/ChatView';
import { Console, type OrgInfo } from './components/Console';
import { JoinDialog, SpacePanel, TeamPicker } from './components/Spaces';
import { TeamSetup } from './components/TeamSetup';
import { LockedDialog } from './components/TeamUi';
import { TEAM_NAV_EVENT, useTeamLockedPrompt, type InviteCard, type SetupStep, type TeamNav, type TeamTab } from './lib/team';
import { rememberTeamLink, takeTeamLink } from './lib/teamLink';
import { SetupView } from './components/SetupView';
import { SetupWizard } from './components/SetupWizard';
import { DeviceAuthorize } from './components/DeviceAuthorize';
import type { Theme } from './components/Sidebar';
import { setPickerConfig, type PickerConfig } from './components/ModelPicker';

type Boot = AuthBoot & {
  brand: BrandConfig; registration: string; needsSetup?: boolean; setupWizard?: boolean; needsDatabase?: boolean;
  modelsConfigured: boolean; searchConfigured?: boolean; sandboxConfigured?: boolean;
  transcribeConfigured?: boolean; speechConfigured?: boolean; researchConfigured?: boolean; allowAutoApproval?: boolean;
  billing?: { currency: string; symbol: string; enabled?: boolean };
  /** Code 会话可选引擎：pi = 高级编码（local 由桌面端运行；cloud 需平台开放） */
  codeEngines?: { pi?: { local: boolean; cloud: boolean } };
  /** 平台是否允许普通用户自助创建团队组织 */
  orgCreation?: { enabled: boolean; maxPerUser: number };
  /** 客服系统公开配置 */
  support?: SupportBoot;
};
type Me = { id: string; email: string; displayName?: string | null; avatarUrl?: string | null; mustChangePassword?: boolean; platformRole?: string; balance: number; balanceAmount?: number; currency?: string; plan?: string; preferences?: { memory?: boolean; toolApproval?: 'ask' | 'auto' | 'turbo'; searchMode?: 'auto' | 'on' | 'off'; focus?: Record<string, unknown>; personalization?: { nickname?: string; greetingName?: string; showGreetingName?: boolean; personaName?: string } } };

function isDarkTheme(t: Theme) {
  return t === 'dark' || (t === 'system' && !!window.matchMedia?.('(prefers-color-scheme: dark)').matches);
}

function applyBrandMeta(brand: BrandConfig | undefined) {
  if (!brand) return;
  const name = brand.name?.trim() || 'Lunaris';
  const tpl = brand.titleTemplate?.trim();
  document.title = tpl ? tpl.replace(/\{brand\}/g, name).replace(/\{page\}/g, '').replace(/^\s*[·\-|]\s*|\s*[·\-|]\s*$/g, '') || name : name;
  const ac = brand.accent?.trim();
  if (ac && /^#[0-9a-fA-F]{6}$/.test(ac)) document.documentElement.style.setProperty('--lx-accent', ac);
  else document.documentElement.style.removeProperty('--lx-accent');
  if (brand.faviconUrl?.trim()) {
    let link = document.querySelector<HTMLLinkElement>('link[rel="icon"]');
    if (!link) {
      link = document.createElement('link');
      link.rel = 'icon';
      document.head.appendChild(link);
    }
    link.href = brand.faviconUrl.trim();
  }
  if (brand.appleTouchIconUrl?.trim()) {
    let apple = document.querySelector<HTMLLinkElement>('link[rel="apple-touch-icon"]');
    if (!apple) {
      apple = document.createElement('link');
      apple.rel = 'apple-touch-icon';
      document.head.appendChild(apple);
    }
    apple.href = brand.appleTouchIconUrl.trim();
  }
}

function applyTheme(t: Theme) {
  const el = document.documentElement;
  if (t === 'system') el.removeAttribute('data-theme'); else el.dataset.theme = t;
  const dark = t === 'dark' || (t === 'system' && window.matchMedia?.('(prefers-color-scheme: dark)').matches);
  const bg = dark ? '#262624' : '#FFFFFF';
  const metas = document.querySelectorAll<HTMLMetaElement>('meta[name="theme-color"]');
  if (metas.length > 0) {
    metas.forEach(m => {
      if (t === 'system') {
        const isDarkMeta = m.media.includes('dark');
        m.content = isDarkMeta ? '#262624' : '#FFFFFF';
      } else {
        m.content = bg;
      }
    });
  }
}

export type LunarisAppProps = {
  /** 宿主配置：服务器地址、令牌存储、打开外链的方式等。网页保持默认即可 */
  host?: Partial<HostConfig>;
};

export default function LunarisApp(props: LunarisAppProps) {
  // 切换 / 添加 / 退出账号后整棵界面重新挂载：上一个账号的对话、草稿、缓存、轮询与流式连接随组件卸载一并清掉
  const [epoch, setEpoch] = useState(0);
  useEffect(() => onAccountChange(() => { setProfile(null); setEpoch(n => n + 1); }), []);
  return <><ErrorBoundary key={epoch} fallback={<CrashScreen />}><LunarisAppInner {...props} /></ErrorBoundary><ToastHost /><DialogHost /></>;
}

function LunarisAppInner({ host }: LunarisAppProps) {
  // 必须在第一次请求之前生效，所以放在 state 初始化里同步执行
  useState(() => { if (host) configureHost(host); rememberTeamLink(); return null; });

  const [boot, setBoot] = useState<Boot | null>(null);
  const [me, setMe] = useState<Me | null>(null);
  const [planInfo, setPlanInfo] = useState<PlanInfo | null>(null);
  const [models, setModels] = useState<Model[]>([]);
  const [lockedModels, setLockedModels] = useState<Model[]>([]); // 套餐档位不够的模型（灰显、不可选）
  const [modelsReady, setModelsReady] = useState(false); // 避免登录后 /me 先返回、/models 尚未返回时误闪配置页
  const [setup, setSetup] = useState(false);
  const [adminTab, setAdminTab] = useState<string | undefined>(); // 添加渠道后直接到“渠道与模型”，接着导入模型
  const [view, setView] = useState<'chat' | 'admin' | 'console' | 'team-setup'>(initialScope === 'admin' || location.hash.startsWith('#admin/') ? 'admin' : 'chat');
  const [orgs, setOrgs] = useState<OrgInfo[]>([]);
  const [invite, setInvite] = useState(() => new URLSearchParams(location.search).get('invite') ?? undefined);
  const inviteRef = useRef(invite); // 登录后还要处理的邀请；处理一次就清空
  const [joining, setJoining] = useState('');
  const [picking, setPicking] = useState<'choose' | 'not-member' | null>(null); // 直达团队套餐：有多个团队时先选一个
  const [teamNav, setTeamNav] = useState<{ tab: TeamTab; sub?: string } | undefined>();
  const [setupAt, setSetupAt] = useState<{ orgId?: string; step?: SetupStep; n: number }>({ n: 0 });
  const locked = useTeamLockedPrompt();
  const [loading, setLoading] = useState(true);
  const [offline, setOffline] = useState(false);
  const [authErr, setAuthErr] = useState(''); // Google 登录回跳带回的错误，显示在登录页
  const [relogin, setRelogin] = useState(takeReloginEmail); // 重新登录已过期的已保存账号：预填邮箱
  const [, rerender] = useState(0);
  const [theme, setTheme] = useState<Theme>(() => (prefs.get('theme', 'system') as Theme));

  useEffect(() => { applyAppearance(); }, []);
  useEffect(() => { applyTheme(theme); prefs.set('theme', theme); }, [theme]);

  // 已经进入界面后再刷新资料失败（断网、服务器重启）：保留当前界面，不退出登录
  const ready = useRef(false);
  ready.current = !!boot && !!me && modelsReady;
  useEffect(() => {
    const on = (e: Event) => {
      setAuthErr(tr('登录已过期，请重新登录')); setRelogin((e as CustomEvent<string>).detail || '');
      setMe(null); setModelsReady(false); setProfile(null);
    };
    window.addEventListener(SESSION_EXPIRED_EVENT, on);
    return () => window.removeEventListener(SESSION_EXPIRED_EVENT, on);
  }, []);

  const load = useCallback(async () => {
    try {
      const b = await api<Boot>('/bootstrap');
      setBilling(b.billing); setBoot(b); setOffline(false);
      applyBrandMeta(b.brand); configureHelp(b.brand?.helpUrl);
      // Google 登录 / 绑定回跳：#lx_oauth_code=… 换令牌；#lx_oauth_error=… 提示；#lx_oauth_linked=google 提示已绑定
      const oauth = takeOAuthResult();
      if (oauth.code) {
        try { setTokens(await exchangeOAuthCode(oauth.code)); } catch (e) { setAuthErr(e instanceof Error ? e.message : tr('登录失败')); }
      } else if (oauth.error) {
        if (hasTokens()) showToast(oauthErrorText(oauth.error), 'err'); else setAuthErr(oauthErrorText(oauth.error));
      } else if (oauth.linked) showToast(tr('已绑定第三方账号'));
      if (hasTokens()) {
        try {
          // 打开邀请链接的人先看清是哪个团队再决定；凭邀请注册的新账号已经加入，直接切过去
          const pending = inviteRef.current;
          if (pending) {
            inviteRef.current = undefined; setInvite(undefined);
            history.replaceState(null, '', location.pathname);
            const card = await api<InviteCard>('/invitations/preview', 'POST', { token: pending }).catch(() => null);
            if (card?.alreadyMember) await switchOrg(card.orgId).catch(() => {}); else setJoining(pending);
          }
          const m = await api<Me>('/me');
          // 记入本机账号列表（“添加账号”登录成功即在此加入，不替换其它账号）；偏好按账号隔离；资料供头像等处使用
          setPrefScope(m.id); rememberCurrent(m); clearAddingFlag();
          setProfile({ id: m.id, email: m.email, displayName: m.displayName, avatarUrl: m.avatarUrl, plan: m.plan });
          if (m.mustChangePassword) { setMe(m); return; } // 管理员重置过密码：先强制改密，其余接口此时会 403
          syncFromServer(m.preferences as Record<string, unknown> | undefined);
          const [orgsRes, mr] = await Promise.all([
            api<{ data: OrgInfo[] }>('/orgs'),
            api<{ data: Model[]; picker?: PickerConfig }>('/models?includeLocked=1'),
          ]);
          setPickerConfig(mr.picker); // 后台“模型选择器展示”配置（常用顺序、厂商顺序、是否并入最近使用等）
          const ms = mr.data;
          // 一次性提交账号、组织与模型，避免登录瞬间出现“已登录但模型数为 0”的中间帧而闪现配置页
          setOrgs(orgsRes.data);
          // 团队套餐未生效时所有模型都算“档位不够”，但已有内容要能照常打开；发送由服务端拦下并给出统一提示
          const teamLocked = !!orgsRes.data.find(o => o.active)?.plan?.locked;
          setModels(ms.filter(x => teamLocked || !x.locked));
          setLockedModels(ms.filter(x => !teamLocked && x.locked));
          setModelsReady(true);
          setMe(m);
          api<PlanInfo>('/me/plan').then(setPlanInfo).catch(() => setPlanInfo(null));
        } catch {
          // 服务端明确拒绝登录时，令牌已在 api.ts 里清掉；其它错误（断网、5xx）不能把用户登出
          if (!hasTokens()) { setMe(null); setModelsReady(false); setProfile(null); } else if (!ready.current) setOffline(true);
        }
      } else { setMe(null); setModelsReady(false); }
    } catch { if (!ready.current) setOffline(true); } finally { setLoading(false); }
  }, []);
  useEffect(() => { load(); }, [load]);
  // 从后台返回应用后，浏览器后退可以再回到后台的那一页
  useEffect(() => {
    const on = () => { if (location.hash.startsWith('#admin/')) setView('admin'); };
    window.addEventListener('popstate', on);
    return () => window.removeEventListener('popstate', on);
  }, []);
  // 管理后台可以单独选语言；两边不同时进出后台会刷新一次
  useEffect(() => { if (me) applyLangScope(view === 'admin' && me.platformRole === 'admin' ? 'admin' : 'app'); }, [me, view]);
  // 只刷新套餐与用量（对话结束、切换额外用量后调用，比整页 load 轻）
  const refreshPlan = useCallback(() => { api<PlanInfo>('/me/plan').then(setPlanInfo).catch(() => {}); }, []);

  const inTeamSpace = !!me && view !== 'admin' && orgs.some(o => o.active && o.type === 'team');
  useEffect(() => { // 团队空间用自己的强调色
    if (inTeamSpace) document.body.dataset.space = 'team'; else delete document.body.dataset.space;
    return () => { delete document.body.dataset.space; };
  }, [inTeamSpace]);
  useEffect(() => {
    const go = (e: Event) => {
      const d = (e as CustomEvent<TeamNav>).detail;
      if (d.to === 'settings') { setTeamNav({ tab: d.tab, sub: d.sub }); setView('console'); }
      else { setSetupAt(s => ({ orgId: d.orgId, step: d.step, n: s.n + 1 })); setView('team-setup'); }
    };
    window.addEventListener(TEAM_NAV_EVENT, go);
    return () => window.removeEventListener(TEAM_NAV_EVENT, go);
  }, []);

  const openTeamPlan = async (id: string) => {
    setPicking(null);
    try { if (!orgs.some(o => o.id === id && o.active)) { await switchOrg(id); await load(); } } catch (e) { showToast(e instanceof Error ? e.message : tr('切换失败'), 'err'); return; }
    setTeamNav({ tab: 'billing' }); setView('console');
  };
  const canCreateTeam = me?.platformRole === 'admin' || boot?.orgCreation?.enabled !== false;
  useEffect(() => { // 从官网或手机端直达团队套餐；计费关闭时照常进入应用
    if (!me || me.mustChangePassword || !modelsReady) return;
    const link = takeTeamLink();
    if (!link || !billingOn()) return;
    const teams = orgs.filter(o => o.type === 'team');
    const only = link.team ? teams.find(o => o.id === link.team) : teams.length === 1 ? teams[0] : undefined;
    if (only) void openTeamPlan(only.id);
    else if (link.team || teams.length) { setView('chat'); setPicking(link.team ? 'not-member' : 'choose'); }
    else if (canCreateTeam) { setSetupAt(s => ({ n: s.n + 1 })); setView('team-setup'); }
    else showToast(tr('这里没有开放自助创建团队，请联系平台管理员。'), 'err');
  }, [me, modelsReady]);

  if (loading) return <div className="h-full bg-[var(--lx-bg)]" />;
  if (offline || !boot) {
    return (
      <div className="h-full grid place-items-center bg-[var(--lx-bg)] p-6 text-center">
        <div className="flex flex-col items-center gap-3">
          <div className="text-[var(--lx-text-2)]">{tr('无法连接服务器')}</div>
          <Button onClick={() => { setLoading(true); load(); }}>{tr('重试')}</Button>
        </div>
      </div>
    );
  }
  const brand = boot.brand.name || 'Lunaris';
  const dark = isDarkTheme(theme);
  const logoUrl = (dark ? boot.brand.logoDarkUrl || boot.brand.logoUrl : boot.brand.logoUrl) || null;

  // 独立客服专管工作台（/app/support-desk 或 /support-desk）：完全独立于普通用户账号体系
  if (/\/support-desk\/?$/.test(location.pathname)) {
    return <SupportDesk brandName={brand} logoUrl={logoUrl} />;
  }
  // 公开只读对话分享页（/app/share/<token> 或 /share/<token>）：无需登录即可浏览
  const shareMatch = /\/share\/([A-Za-z0-9_-]{16,64})\/?$/.exec(location.pathname);
  if (shareMatch) {
    return <SharedChatPage token={shareMatch[1]} brandName={brand} logoUrl={logoUrl} theme={theme} onTheme={setTheme} />;
  }

  // 空实例：先走初始化向导（已有令牌的旧账号信息一律忽略）
  if (boot.setupWizard) {
    return <SetupWizard key={boot.needsDatabase ? 'db' : 'admin'} needsDatabase={!!boot.needsDatabase} onDone={() => { setLoading(true); load(); }} />;
  }

  if (new URLSearchParams(location.search).get('support') === '1') {
    const embed = new URLSearchParams(location.search).get('embed') === '1';
    if (embed) {
      return (
        <main className="min-h-full overflow-auto bg-[var(--lx-bg)] p-3">
          {(!boot.support?.enabled || (!me && !boot.support.guestEnabled)) && (
            <p className="text-center text-sm text-[var(--lx-text-2)] py-6">{tr('请登录后联系支持，或查看帮助中心的其他联系方式。')}</p>
          )}
          <SupportWidget isLoggedIn={!!me} config={boot.support} brandName={brand} source="help" />
        </main>
      );
    }
    return <main className="min-h-full overflow-auto py-5 text-center"><div className="mb-5"><h1 className="text-2xl">{brand}</h1>
      {(!boot.support?.enabled || (!me && !boot.support.guestEnabled)) && <p>{tr('请登录后联系支持，或查看帮助中心的其他联系方式。')}</p>}
      <a href="/help/">{tr('帮助')}</a> · <a href="/app/">{tr('打开应用')}</a></div>
      <SupportWidget isLoggedIn={!!me} config={boot.support} brandName={brand} source="help" /></main>;
  }
  if (!me) {
    return (
      <>
        <AuthView key={relogin} brand={brand} logoUrl={logoUrl} tagline={boot.brand.tagline} registration={boot.registration} needsSetup={!!boot.needsSetup} invite={invite}
          auth={boot} initialError={authErr} initialEmail={relogin || undefined}
          footer={boot.needsSetup ? null : <SavedAccountsOnLogin adding={addingAccount()} onRelogin={setRelogin}
            onBack={() => { cancelAddAccount().then(ok => { if (!ok) { clearAddingFlag(); rerender(n => n + 1); } }).catch(e => { clearAddingFlag(); rerender(n => n + 1); showToast(e instanceof Error ? e.message : tr('切换失败'), 'err'); }); }} />}
          onDone={() => { if (invite && !hasTokens()) return; setAuthErr(''); history.replaceState(null, '', location.pathname + (/^#settings\//.test(location.hash) ? location.hash : '')); load(); }} />
        <SupportWidget isLoggedIn={false} config={boot.support} brandName={brand} source="login" />
      </>
    );
  }

  if (me.mustChangePassword) {
    return <ForcedPasswordView brand={brand} logoUrl={logoUrl} email={me.email} onDone={() => { setLoading(true); load(); }}
      onLogout={() => { setTokens(null); setMe(null); }} />;
  }
  // /device：设备码授权页（Lunaris Code 命令行等），登录后显示
  if (location.pathname === '/device') {
    return <DeviceAuthorize brand={brand} onDone={() => location.assign('/')} />;
  }
  const isAdmin = me.platformRole === 'admin';
  const activeOrg = orgs.find(o => o.active);
  // 先读到新空间再切回对话，免得对话页带着旧空间的信息去请求
  const goSpace = async (id: string) => { await switchOrg(id); await load(); setView('chat'); };
  const teamLayer = (
    <>
      <SpacePanel orgs={orgs} canCreate={isAdmin || boot.orgCreation?.enabled !== false} onSwitch={goSpace} />
      {joining && <JoinDialog token={joining} onClose={() => setJoining('')} onJoined={goSpace} />}
      {picking && <TeamPicker orgs={orgs} notMember={picking === 'not-member'} canCreate={canCreateTeam} onPick={id => void openTeamPlan(id)} onCreate={() => { setPicking(null); setSetupAt(s => ({ n: s.n + 1 })); setView('team-setup'); }} onClose={() => setPicking(null)} />}
      {locked.open && activeOrg?.type === 'team' && <LockedDialog canManage={activeOrg.permissions.includes('billing:manage')} onClose={locked.close} />}
    </>
  );
  if (view === 'team-setup') {
    return (
      <PlanCtx.Provider value={planInfo}><PlanRefreshCtx.Provider value={refreshPlan}>
        <TeamSetup key={setupAt.n} orgId={setupAt.orgId} step={setupAt.step} onCreated={load} onClose={() => { setView('chat'); void load(); }} />
        {locked.open && <LockedDialog canManage onClose={locked.close} />}
      </PlanRefreshCtx.Provider></PlanCtx.Provider>
    );
  }
  if (view === 'console' && activeOrg?.type === 'team') {
    return (
      <PlanCtx.Provider value={planInfo}><PlanRefreshCtx.Provider value={refreshPlan}>
      <Console
        key={activeOrg.id}
        org={activeOrg}
        nav={teamNav}
        onBack={() => setView('chat')}
        onRefreshOrgs={load}
        onSwitchedOrg={goSpace}
      />
      {teamLayer}
      </PlanRefreshCtx.Provider></PlanCtx.Provider>
    );
  }
  if (me.platformRole === 'ops' && view === 'admin') return <OpsPanel back={()=>setView('chat')}/>;
  if (isAdmin && view === 'admin' && !setup) {
    return (
      <Admin
        brandName={brand}
        onBrandUpdated={next => {
          setBoot(prev => (prev ? { ...prev, brand: next } : prev));
          applyBrandMeta(next);
        }}
        initialTab={adminTab}
        onBack={() => { setAdminTab(undefined); setView('chat'); load(); }}
        onAddChannel={() => setSetup(true)}
      />
    );
  }
  if (!modelsReady) return <div className="h-full bg-[var(--lx-bg)]" />;
  // 有模型但当前套餐都不能用（只有锁定的）：仍进入对话页，能看历史、能升级，不是“还没配置模型”
  const noModels = models.length === 0 && lockedModels.length === 0;
  if (setup || (isAdmin && noModels && view !== 'admin')) {
    return <SetupView onDone={() => { setSetup(false); setAdminTab('models'); setView('admin'); load(); }} cancelLabel={models.length || view === 'admin' ? undefined : tr('稍后添加')} onCancel={() => { setSetup(false); if (noModels) setView('admin'); }} />;
  }
  if (noModels) {
    return <div className="h-full grid place-items-center bg-[var(--lx-bg)] p-6 text-center text-[var(--lx-text-2)]">{tr('管理员尚未配置模型，请联系管理员。')}{teamLayer}</div>;
  }
  return (
    <PlanCtx.Provider value={planInfo}><PlanRefreshCtx.Provider value={refreshPlan}>
      <ChatView key={activeOrg?.id} focusPref={me.preferences?.focus as any} personalizationPref={me.preferences?.personalization} displayName={me.displayName} onRefresh={load} brand={brand} logoUrl={logoUrl} email={me.email} balance={me.balanceAmount ?? me.balance} plan={me.plan} models={models} lockedModels={lockedModels} ops={me.platformRole==='ops'} isAdmin={isAdmin}
        orgs={orgs} canCreateOrg={isAdmin || boot.orgCreation?.enabled !== false} searchEnabled={!!boot.searchConfigured} sandboxEnabled={!!boot.sandboxConfigured} codeEngines={boot.codeEngines} theme={theme} onTheme={setTheme}
        speechEnabled={!!boot.speechConfigured} transcribeEnabled={!!boot.transcribeConfigured} researchEnabled={!!boot.researchConfigured}
        allowAutoApproval={boot.allowAutoApproval !== false} toolApproval={boot.allowAutoApproval !== false && (me.preferences?.toolApproval === 'auto' || me.preferences?.toolApproval === 'turbo') ? me.preferences.toolApproval : 'ask'}
        searchPref={asSearchMode(me.preferences?.searchMode)}
        onAdmin={() => setView('admin')} onConsole={() => { setTeamNav(undefined); setView('console'); }}
        onSwitchOrg={goSpace}
        onLogout={() => { void signOutAccount(me.id); }} />
      {teamLayer}
    </PlanRefreshCtx.Provider></PlanCtx.Provider>
  );
}
