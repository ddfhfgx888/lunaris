import { tr } from '../i18n';
import { useEffect, useState } from 'react';
import { AnimatePresence, motion } from 'motion/react';
import { BookOpen, ChevronDown, ChevronRight, Clock, Code2, Download, Ellipsis, Headphones, House, Layers, LogOut, MessageSquareText, PanelLeft, Pencil, Pin, PinOff, Plus, RefreshCw, Search, Settings as SettingsIcon, Shapes, SlidersHorizontal, CreditCard, Store, Trash2, User, UserRound, Users } from 'lucide-react';
import { getHost, hostPlatform, type HostUpdaterState } from '../lib/api';
import { EASE_OUT, useReducedMotion } from '../lib/overlay';
import { Brand } from './AuthView';
import { openUpgrade, isFreePlan, tightestWindow, usePlan } from '../lib/plan';
import { usePayAvailable } from './PurchasePanel';
import { billingOn, money } from '../lib/money';
import type { OrgInfo } from './Console';
import { openTeamSettings } from '../lib/team';
import { SpaceSwitcher } from './Spaces';
import { Avatar, IconButton, MenuItem, Popover, cx } from './ui';
import { AccountSection } from './AccountMenu';
import { openHelp } from '../lib/help';
import { signOutAll, useAccounts, useProfile } from '../lib/accounts';

export type CodeInfo = { environment: 'cloud' | 'local'; repo?: string; branch?: string; permission: 'ask' | 'auto' | 'turbo' | 'plan'; dir?: string; archive?: string; engine?: 'builtin' | 'pi' };
export type ChatItem = { id: string; title: string; pinned: boolean; updatedAt: string; mode?: 'chat' | 'code'; code?: CodeInfo | null };
export type Theme = 'system' | 'light' | 'dark';
export type Mode = 'chat' | 'code';
/** 'gallery'（旧图库）与 'customize'（旧自定义）只为兼容旧入口保留：分别跳到 产物 → 图片、个性化市场 */
export type Page = 'chat' | 'projects' | 'artifacts' | 'assistants' | 'tasks' | 'market' | 'gallery' | 'customize' | 'team' | 'team-home' | 'team-chats' | 'team-assistants' | 'team-kb' | 'team-members';

const NavRow = ({ icon, label, onClick, active, badge }: { icon: React.ReactNode; label: string; onClick: () => void; active?: boolean; badge?: string }) => (
  <button type="button" onClick={onClick} aria-current={active ? 'page' : undefined}
    className={cx(
      'w-full flex items-center gap-3 h-[34px] px-2.5 rounded-lg text-[14px] text-left transition-[background-color,color,transform] duration-100 ease-[var(--lx-ease-out)] active:scale-[0.985]',
      active ? 'bg-[var(--lx-selected)] font-medium' : 'hover:bg-[var(--lx-hover)]',
    )}>
    <span className="text-[var(--lx-text)] w-[18px] grid place-items-center">{icon}</span>
    <span className="flex-1">{label}</span>
    {badge && <span className="px-1.5 h-[18px] grid place-items-center text-[11px] leading-none rounded-md border border-[var(--lx-border-strong)] bg-[var(--lx-surface)]">{badge}</span>}
  </button>
);

function Section({ title, children }: { title: string; children: React.ReactNode }) {
  const [open, setOpen] = useState(true);
  const reduced = useReducedMotion();
  return (
    <section className="mb-3">
      <button type="button" aria-expanded={open} onClick={() => setOpen(!open)}
        className="flex items-center gap-1 h-7 px-2.5 text-[12px] text-[var(--lx-text-2)] hover:text-[var(--lx-text)] transition-colors duration-100 max-w-full">
        <span className="truncate">{title}</span>
        <ChevronRight size={12} className={cx('shrink-0 transition-transform duration-150 ease-[var(--lx-ease-out)]', open && 'rotate-90')} />
      </button>
      <AnimatePresence initial={false}>
        {open && (
          <motion.div
            initial={reduced ? { opacity: 0 } : { opacity: 0, height: 0 }}
            animate={reduced ? { opacity: 1 } : { opacity: 1, height: 'auto' }}
            exit={reduced ? { opacity: 0 } : { opacity: 0, height: 0 }}
            transition={{ duration: reduced ? 0.1 : 0.18, ease: EASE_OUT }}
            className="overflow-hidden"
          >
            <div className="flex flex-col gap-px">{children}</div>
          </motion.div>
        )}
      </AnimatePresence>
    </section>
  );
}

/** 仓库地址里取最后一段作为显示名 */
export const repoName = (repo?: string) => (repo ? repo.replace(/\.git$/, '').split('/').filter(Boolean).pop() ?? repo : '');

export function Sidebar(p: {
  brand: string; logoUrl?: string | null; email: string; balance: number; plan?: string;
  mode: Mode; onMode: (m: Mode) => void;
  pinnedProjects?: { id: string; name: string }[]; activeProjectId?: string | null; onProject?: (id: string) => void;
  page: Page; onPage: (p: Page) => void; onSearch: () => void;
  chats: ChatItem[]; activeId: string | null; onOpen: (id: string) => void; onNew: () => void;
  onPin: (c: ChatItem) => void; onRename: (c: ChatItem) => void; onDelete: (c: ChatItem) => void;
  orgs: OrgInfo[]; onSwitchOrg: (id: string) => void;
  canConsole: boolean; canCreateOrg?: boolean;
  onSettings: (tab?: string) => void; onAccount: () => void; onConsole: () => void; onImport?: () => void; onLogout: () => void;
  theme: Theme; onTheme: (t: Theme) => void; onClose: () => void;
  collapsed?: boolean; onExpand?: () => void;
}) {
  const updater = getHost().updater;
  const [upd, setUpd] = useState<HostUpdaterState | null>(null);
  useEffect(() => {
    if (!updater) return;
    void updater.get().then(setUpd).catch(() => {});
    return updater.onState(setUpd);
  }, [updater]);
  const isWeb = hostPlatform() === 'web';
  const { can, offText, plan } = usePlan();
  const tight = tightestWindow(plan); // 5 小时 / 7 天里占用更高的那条
  const paid = billingOn();
  const payOpen = usePayAvailable(); // false = 在线购买未开放（只能用兑换码）
  const planName = plan?.name || p.plan || '';
  const activeOrg = p.orgs.find(o => o.active);
  const code = p.mode === 'code';
  const team = activeOrg?.type === 'team' ? activeOrg : undefined;
  const manageBilling = !!team?.permissions.includes('billing:manage');
  const pinned = p.chats.filter(c => c.pinned);
  const recents = p.chats.filter(c => !c.pinned);
  const profile = useProfile();
  const { accounts } = useAccounts();
  const name = profile?.displayName?.trim() || p.email.split('@')[0];

  // Code 模式：最近的会话按“环境 · 仓库”分组
  const groups = new Map<string, ChatItem[]>();
  if (code) for (const c of recents) {
    const k = c.code ? `${c.code.environment === 'local' ? tr('本机') : tr('云端沙箱')}${c.code.repo ? ' · ' + repoName(c.code.repo) : ''}` : tr('未分组');
    groups.set(k, [...(groups.get(k) ?? []), c]);
  }

  const row = (c: ChatItem) => (
    <div key={c.id} className={cx(
      'group relative flex items-center rounded-lg transition-colors duration-100 ease-[var(--lx-ease-out)]',
      p.page === 'chat' && c.id === p.activeId ? 'bg-[var(--lx-selected)]' : 'hover:bg-[var(--lx-hover)]',
    )}>
      <button type="button" onClick={() => p.onOpen(c.id)} className="flex-1 min-w-0 text-left truncate h-[34px] pl-2.5 pr-9 text-[14px] active:scale-[0.99] transition-transform duration-100">{c.title || (code ? tr('新会话') : tr('新对话'))}</button>
      <div className="absolute right-1 lx-hover-reveal">
        <Popover width="w-44" trigger={({ open, toggle }) => (
          <button type="button" aria-label={tr('对话菜单')} aria-expanded={open} onClick={toggle} className="grid place-items-center h-7 w-7 rounded-md text-[var(--lx-text-2)] hover:bg-[var(--lx-selected)] transition-[background-color,transform] duration-100 active:scale-[0.94]"><Ellipsis size={16} /></button>
        )}>
          {close => (
            <div role="menu">
              <MenuItem icon={c.pinned ? <PinOff size={16} /> : <Pin size={16} />} title={c.pinned ? tr('取消置顶') : tr('置顶')} onClick={() => { close(); p.onPin(c); }} />
              <MenuItem icon={<Pencil size={16} />} title={tr('重命名')} onClick={() => { close(); p.onRename(c); }} />
              <MenuItem icon={<Trash2 size={16} />} title={tr('删除')} danger onClick={() => { close(); p.onDelete(c); }} />
            </div>
          )}
        </Popover>
      </div>
    </div>
  );

  const modeBtn = (m: Mode, icon: React.ReactNode, label: string) => (
    <button type="button" role="radio" aria-checked={p.mode === m} aria-label={label} title={m === 'code' && !can('code') ? offText('code') : label} disabled={m === 'code' && !can('code')} onClick={() => p.onMode(m)}
      className={cx(
        'grid place-items-center h-8 w-9 rounded-md transition-[background-color,color,box-shadow,transform] duration-150 ease-[var(--lx-ease-out)] active:scale-[0.94] disabled:opacity-40',
        p.mode === m ? 'bg-[var(--lx-surface)] text-[var(--lx-text)] shadow-[0_0_0_1px_var(--lx-border-strong)]' : 'text-[var(--lx-text-2)] hover:text-[var(--lx-text)]',
      )}>{icon}</button>
  );

  const accountMenu = (close: () => void) => (
    <div role="menu">
      <AccountSection email={p.email} close={close} />
      <div className="my-1.5 border-t border-[var(--lx-border)]" />
      <MenuItem icon={<SettingsIcon size={17} />} title={tr('设置')} right={<span className="text-xs text-[var(--lx-text-3)]">Ctrl+,</span>} onClick={() => { close(); p.onSettings(); }} />
      <MenuItem icon={<SlidersHorizontal size={17} />} title={tr('个性化')} hint={tr('风格 · 语气 · 首页称呼')} onClick={() => { close(); p.onSettings('personalization'); }} />
      <MenuItem icon={<User size={17} />} title={tr('使用情况')} hint={tight ? `${tight.label} ${Math.round(tight.w.percent * 100)}%` : paid && !team ? tr('额外用量积分 {0}', money(p.balance)) : undefined} onClick={() => { close(); p.onSettings('usage'); }} />
      {paid && manageBilling && <MenuItem icon={<CreditCard size={17} />} title={tr('团队套餐与席位')} onClick={() => { close(); openTeamSettings('billing'); }} />}
      {paid && !team && plan && <MenuItem icon={<CreditCard size={17} />} title={isFreePlan(plan) ? tr('升级订阅') : tr('订阅与方案')} hint={payOpen===false?tr('暂未开放 · 可用兑换码'):undefined} onClick={()=>{close();openUpgrade('buy')}}/>}
      <MenuItem icon={<Headphones size={17} />} title={tr('帮助与客服')} onClick={() => { close(); openHelp(); }} />
      <MenuItem icon={<Download size={17} />} title={tr('下载客户端')} hint={isWeb ? 'Windows · macOS · Android' : tr('手机 / 其他桌面端')} onClick={() => { close(); p.onSettings('downloads'); }} />
      {updater && (
        <MenuItem
          icon={<RefreshCw size={17} className={upd?.status === 'checking' || upd?.status === 'installing' ? 'animate-spin' : ''} />}
          title={
            upd?.status === 'installing' ? tr('正在重启安装…')
              : upd?.status === 'downloaded' ? tr('重启更新 v{0}', upd.latestVersion ?? '')
              : tr('检查更新')
          }
          hint={
            upd?.status === 'installing' ? tr('即将自动重启')
              : upd?.status === 'downloading' ? tr('下载中 {0}%', upd.percent ?? 0)
              : upd?.status === 'downloaded' ? tr('已下载，点击立即安装')
              : upd?.status === 'up_to_date' ? tr('v{0} · 已是最新', upd.currentVersion)
              : upd?.currentVersion ? tr('当前 v{0}', upd.currentVersion) : undefined
          }
          onClick={() => {
            close();
            if (upd?.status === 'installing') return;
            if (upd?.status === 'downloaded') void updater.install();
            else void updater.check(true);
          }}
        />
      )}
      {p.canConsole && <MenuItem icon={<Users size={17} />} title={tr('团队设置')} onClick={() => { close(); p.onConsole(); }} />}
      <div className="my-1.5 border-t border-[var(--lx-border)]" />
      <div className="flex items-center gap-1 px-2.5 py-1" role="radiogroup" aria-label={tr('外观')}>
        <span className="text-sm mr-auto">{tr('外观')}</span>
        {([['system', tr('自动')], ['light', tr('浅色')], ['dark', tr('深色')]] as const).map(([v, label]) => (
          <button key={v} type="button" role="radio" aria-checked={p.theme === v} onClick={() => p.onTheme(v)}
            className={cx('px-2 h-7 rounded-md text-[13px] transition-[background-color,color,transform] duration-150 ease-[var(--lx-ease-out)] active:scale-[0.95]', p.theme === v ? 'bg-[var(--lx-selected)] text-[var(--lx-text)] font-medium' : 'text-[var(--lx-text-2)] hover:bg-[var(--lx-hover)]')}>{label}</button>
        ))}
      </div>
      <div className="my-1.5 border-t border-[var(--lx-border)]" />
      <MenuItem icon={<LogOut size={17} />} title={accounts.length > 1 ? tr('退出此账号') : tr('退出登录')} onClick={() => { close(); p.onLogout(); }} />
      {accounts.length > 1 && <MenuItem icon={<LogOut size={17} />} title={tr('退出所有账号')} onClick={() => { close(); void signOutAll(); }} />}
    </div>
  );

  if (p.collapsed) {
    const railBtn = (key: string, icon: React.ReactNode, label: string, onClick: () => void, active?: boolean, disabled?: boolean) => (
      <button key={key} type="button" aria-label={label} title={label} aria-current={active ? 'page' : undefined} disabled={disabled} onClick={onClick}
        className={cx(
          'grid place-items-center h-9 w-9 rounded-lg transition-[background-color,color,transform] duration-150 ease-[var(--lx-ease-out)] active:scale-[0.94] disabled:opacity-40',
          active ? 'bg-[var(--lx-selected)] text-[var(--lx-text)]' : 'text-[var(--lx-text-2)] hover:bg-[var(--lx-hover)] hover:text-[var(--lx-text)]',
        )}>
        {icon}
      </button>
    );
    const nextMode: Mode = code ? 'chat' : 'code';
    const nextModeLabel = code ? tr('对话') : 'Code';
    return (
      <aside className="h-full w-[56px] shrink-0 flex flex-col items-center bg-[var(--lx-sidebar)] border-r border-[var(--lx-border)] py-2 gap-1 lx-safe-top lx-safe-bottom transition-[width] duration-200 ease-[var(--lx-ease-out)]" aria-label={tr('侧边栏')}>
        {railBtn('expand', <PanelLeft size={18} />, tr('展开侧边栏'), p.onExpand ?? (() => {}))}
        {railBtn('mode', code ? <MessageSquareText size={17} strokeWidth={1.7} /> : <Code2 size={17} strokeWidth={1.7} />, nextMode === 'code' && !can('code') ? offText('code') : `${tr('模式')} · ${nextModeLabel}`, () => p.onMode(nextMode), false, nextMode === 'code' && !can('code'))}
        <div className="w-6 h-px bg-[var(--lx-border)] my-1 shrink-0" />
        <div className="flex-1 min-h-0 overflow-y-auto overflow-x-hidden flex flex-col items-center gap-1 w-full px-1">
          {railBtn('new', <Plus size={18} strokeWidth={1.7} />, code ? tr('新会话') : tr('新对话'), p.onNew, p.page === 'chat' && p.activeId === null)}
          {railBtn('search', <Search size={17} strokeWidth={1.6} />, tr('搜索'), p.onSearch)}
          {!code && team && <>
            {railBtn('team-home', <House size={17} strokeWidth={1.6} />, tr('首页'), () => p.onPage('team-home'), p.page === 'team-home')}
            {railBtn('team-chats', <MessageSquareText size={17} strokeWidth={1.6} />, tr('共享对话'), () => p.onPage('team-chats'), p.page === 'team-chats')}
            {railBtn('projects', <Layers size={17} strokeWidth={1.6} />, tr('项目'), () => p.onPage('projects'), p.page === 'projects')}
            {railBtn('artifacts', <Shapes size={17} strokeWidth={1.6} />, tr('产物'), () => p.onPage('artifacts'), p.page === 'artifacts')}
            {railBtn('team-assistants', <UserRound size={17} strokeWidth={1.6} />, tr('团队助手'), () => p.onPage('team-assistants'), p.page === 'team-assistants' || p.page === 'assistants')}
            {railBtn('team-kb', <BookOpen size={17} strokeWidth={1.6} />, tr('知识库'), () => p.onPage('team-kb'), p.page === 'team-kb')}
            {railBtn('team-members', <Users size={17} strokeWidth={1.6} />, tr('团队成员'), () => p.onPage('team-members'), p.page === 'team-members')}
            {railBtn('market', <Store size={17} strokeWidth={1.6} />, tr('个性化市场'), () => p.onPage('market'), p.page === 'market')}
            {can('scheduledTasks') && railBtn('tasks', <Clock size={17} strokeWidth={1.6} />, tr('定时任务'), () => p.onPage('tasks'), p.page === 'tasks')}
          </>}
          {!code && !team && <>
            {railBtn('projects', <Layers size={17} strokeWidth={1.6} />, tr('项目'), () => p.onPage('projects'), p.page === 'projects')}
            {railBtn('artifacts', <Shapes size={17} strokeWidth={1.6} />, tr('产物'), () => p.onPage('artifacts'), p.page === 'artifacts')}
            {railBtn('assistants', <UserRound size={17} strokeWidth={1.6} />, tr('助手'), () => p.onPage('assistants'), p.page === 'assistants')}
            {railBtn('team', <Users size={17} strokeWidth={1.6} />, tr('团队'), () => p.onPage('team'), p.page === 'team')}
            {railBtn('market', <Store size={17} strokeWidth={1.6} />, tr('个性化市场'), () => p.onPage('market'), p.page === 'market')}
            {can('scheduledTasks') && railBtn('tasks', <Clock size={17} strokeWidth={1.6} />, tr('定时任务'), () => p.onPage('tasks'), p.page === 'tasks')}
          </>}
          {code && <>
            {railBtn('market', <Store size={17} strokeWidth={1.6} />, tr('个性化市场'), () => p.onPage('market'), p.page === 'market')}
            {can('scheduledTasks') && railBtn('tasks', <Clock size={17} strokeWidth={1.6} />, tr('定时任务'), () => p.onPage('tasks'), p.page === 'tasks')}
          </>}
        </div>
        <div className="pt-2 border-t border-[var(--lx-border)] w-full flex justify-center shrink-0">
          <Popover up width="w-[272px]" trigger={({ open, toggle }) => (
            <button type="button" aria-expanded={open} aria-label={tr('账户菜单')} title={name} onClick={toggle}
              className={cx('grid place-items-center h-9 w-9 rounded-lg transition-[background-color,transform] duration-100 active:scale-[0.94]', open ? 'bg-[var(--lx-selected)]' : 'hover:bg-[var(--lx-hover)]')}>
              <Avatar name={name} src={profile?.avatarUrl} size={26} />
            </button>
          )}>
            {accountMenu}
          </Popover>
        </div>
      </aside>
    );
  }

  return (
    <aside className="h-full w-[var(--lx-sidebar-w)] max-w-[86vw] shrink-0 flex flex-col bg-[var(--lx-sidebar)] border-r border-[var(--lx-border)] lx-safe-top transition-[width] duration-200 ease-[var(--lx-ease-out)]" aria-label={tr('侧边栏')}>
      <div className="flex items-center gap-2 px-2.5 h-[52px] shrink-0">
        <IconButton label={tr('收起侧边栏')} onClick={p.onClose} className="text-[var(--lx-text)]"><PanelLeft size={18} /></IconButton>
        <span className="flex-1 min-w-0 truncate"><Brand name={p.brand} logoUrl={p.logoUrl} size="sm" textOnly={!p.logoUrl} /></span>
        <div className="inline-flex p-0.5 rounded-lg bg-[var(--lx-hover)]" role="radiogroup" aria-label={tr('模式')}>
          {modeBtn('chat', <MessageSquareText size={17} strokeWidth={1.7} />, tr('对话'))}
          {modeBtn('code', <Code2 size={17} strokeWidth={1.7} />, 'Code')}
        </div>
      </div>

      <div className="px-2 flex flex-col gap-px">
        <SpaceSwitcher orgs={p.orgs} canCreate={p.canCreateOrg} onSwitch={p.onSwitchOrg} />
        <NavRow icon={<Plus size={18} strokeWidth={1.6} />} label={code ? tr('新会话') : tr('新对话')} onClick={p.onNew} active={p.page === 'chat' && p.activeId === null} />
        <NavRow icon={<Search size={18} strokeWidth={1.6} />} label={tr('搜索')} onClick={p.onSearch} />
        {!code && team && <>
          <NavRow icon={<House size={18} strokeWidth={1.6} />} label={tr('首页')} onClick={() => p.onPage('team-home')} active={p.page === 'team-home'} />
          <NavRow icon={<MessageSquareText size={18} strokeWidth={1.6} />} label={tr('共享对话')} onClick={() => p.onPage('team-chats')} active={p.page === 'team-chats'} />
          <NavRow icon={<Layers size={18} strokeWidth={1.6} />} label={tr('项目')} onClick={() => p.onPage('projects')} active={p.page === 'projects'} />
          <NavRow icon={<Shapes size={18} strokeWidth={1.6} />} label={tr('产物')} onClick={() => p.onPage('artifacts')} active={p.page === 'artifacts'} />
          <NavRow icon={<UserRound size={18} strokeWidth={1.6} />} label={tr('团队助手')} onClick={() => p.onPage('team-assistants')} active={p.page === 'team-assistants' || p.page === 'assistants'} />
          <NavRow icon={<BookOpen size={18} strokeWidth={1.6} />} label={tr('知识库')} onClick={() => p.onPage('team-kb')} active={p.page === 'team-kb'} />
          <NavRow icon={<Users size={18} strokeWidth={1.6} />} label={tr('团队成员')} onClick={() => p.onPage('team-members')} active={p.page === 'team-members'} />
          <NavRow icon={<Store size={18} strokeWidth={1.6} />} label={tr('个性化市场')} onClick={() => p.onPage('market')} active={p.page === 'market'} />
          {can('scheduledTasks') && <NavRow icon={<Clock size={18} strokeWidth={1.6} />} label={tr('定时任务')} onClick={() => p.onPage('tasks')} active={p.page === 'tasks'} />}
        </>}
        {!code && !team && <>
          <NavRow icon={<Layers size={18} strokeWidth={1.6} />} label={tr('项目')} onClick={() => p.onPage('projects')} active={p.page === 'projects'} />
          <NavRow icon={<Shapes size={18} strokeWidth={1.6} />} label={tr('产物')} onClick={() => p.onPage('artifacts')} active={p.page === 'artifacts'} />
          <NavRow icon={<UserRound size={18} strokeWidth={1.6} />} label={tr('助手')} onClick={() => p.onPage('assistants')} active={p.page === 'assistants'} />
          <NavRow icon={<Users size={18} strokeWidth={1.6} />} label={tr('团队')} onClick={() => p.onPage('team')} active={p.page === 'team'} />
          <NavRow icon={<Store size={18} strokeWidth={1.6} />} label={tr('个性化市场')} onClick={() => p.onPage('market')} active={p.page === 'market'} />
          {can('scheduledTasks') && <NavRow icon={<Clock size={18} strokeWidth={1.6} />} label={tr('定时任务')} onClick={() => p.onPage('tasks')} active={p.page === 'tasks'} />}
        </>}
        {code && <>
          <NavRow icon={<Store size={18} strokeWidth={1.6} />} label={tr('个性化市场')} onClick={() => p.onPage('market')} active={p.page === 'market'} />
          {can('scheduledTasks') && <NavRow icon={<Clock size={18} strokeWidth={1.6} />} label={tr('定时任务')} onClick={() => p.onPage('tasks')} active={p.page === 'tasks'} />}
        </>}
      </div>

      <nav className="flex-1 min-h-0 overflow-y-auto overscroll-contain px-2 pt-5 pb-2" aria-label={code ? tr('会话列表') : tr('对话列表')}>
        {(pinned.length > 0 || (p.pinnedProjects?.length ?? 0) > 0) && (
          <Section title={tr('已置顶')}>
            {(p.pinnedProjects ?? []).map(pr => (
              <button key={pr.id} type="button" onClick={() => p.onProject?.(pr.id)}
                className={cx('w-full flex items-center gap-2.5 h-[34px] px-2.5 rounded-lg text-[14px] text-left transition-[background-color,transform] duration-100 ease-[var(--lx-ease-out)] active:scale-[0.985]', p.activeProjectId === pr.id ? 'bg-[var(--lx-selected)] font-medium' : 'hover:bg-[var(--lx-hover)]')}>
                <Layers size={16} className="shrink-0 text-[var(--lx-text-2)]" /><span className="truncate">{pr.name}</span>
              </button>
            ))}
            {pinned.map(row)}
          </Section>
        )}
        {code
          ? [...groups.entries()].map(([k, list]) => <Section key={k} title={k}>{list.map(row)}</Section>)
          : <Section title={tr('最近')}>{recents.map(row)}</Section>}
        {p.chats.length === 0 && <div className="px-2.5 py-2 text-[13px] text-[var(--lx-text-3)]">{code ? tr('还没有会话') : tr('还没有对话')}</div>}
      </nav>

      <div className="px-2 py-2 border-t border-[var(--lx-border)] lx-safe-bottom">
        {paid && team?.plan?.locked && manageBilling && (
          <button type="button" onClick={() => openTeamSettings('billing')}
            className="w-full mb-1.5 flex items-center justify-center h-9 rounded-lg bg-[var(--lx-accent)] text-[var(--lx-accent-fg)] text-[13.5px] font-medium transition-transform duration-150 ease-[var(--lx-ease-out)] active:scale-[var(--lx-press-scale)]">{tr('开通团队套餐')}</button>
        )}
        {paid && plan && !team && !isFreePlan(plan) && (
          <button type="button" onClick={() => openUpgrade('buy')} title={tr('管理订阅与账单')}
            className="w-full mb-1.5 flex items-center justify-center gap-1.5 h-8 rounded-full text-[var(--lx-text-2)] text-[13px] font-medium hover:bg-[var(--lx-hover)] transition-[background-color,transform] duration-150 ease-[var(--lx-ease-out)] active:scale-[var(--lx-press-scale)]"><CreditCard size={15}/>{tr('管理订阅与账单')}</button>
        )}
        <Popover up width="w-[272px]" trigger={({ open, toggle }) => (
          <button type="button" aria-expanded={open} aria-label={tr('账户菜单')} onClick={toggle} className={cx('w-full flex items-center gap-2.5 px-2 rounded-lg text-left transition-[background-color,transform] duration-100 ease-[var(--lx-ease-out)] active:scale-[0.985]', tight ? 'h-12' : 'h-10', open ? 'bg-[var(--lx-selected)]' : 'hover:bg-[var(--lx-hover)]')}>
            <Avatar name={name} src={profile?.avatarUrl} size={24} />
            <span className="flex-1 min-w-0">
              <span className="flex items-center gap-1.5 min-w-0 text-[14px]"><span className="truncate">{name}</span>
                {planName ? <span className="shrink-0 px-1.5 h-[18px] grid place-items-center text-[11px] leading-none rounded-md border border-[var(--lx-border-strong)] bg-[var(--lx-surface)] text-[var(--lx-text-2)]" title={tr('当前套餐')}>{planName}</span>
                  : paid && !team && <span className="shrink-0 text-[var(--lx-text-2)] text-[13px] lx-num">{money(p.balance)}</span>}
              </span>
              {tight && (
                <span className="flex items-center gap-1.5 mt-0.5" title={tr('{0}配额已用 {1}%（剩余 {2}%）', tight.label, Math.round(tight.w.percent * 100), Math.max(0, 100 - Math.round(tight.w.percent * 100)))}>
                  <span className="text-[11px] text-[var(--lx-text-2)] shrink-0 lx-num">{tight.label} {Math.round(tight.w.percent * 100)}%</span>
                  <span className="flex-1 h-1 rounded-full bg-[var(--lx-hover)] overflow-hidden"><span className="block h-full rounded-full origin-left transition-transform duration-200 ease-[var(--lx-ease-out)]" style={{ transform: `scaleX(${Math.min(1, Math.max(0.02, tight.w.percent))})`, background: tight.w.percent >= 0.9 ? 'var(--lx-danger)' : tight.w.percent >= 0.7 ? 'var(--lx-warning)' : 'var(--lx-accent)' }} /></span>
                </span>
              )}
            </span>
            <ChevronDown size={14} className={cx('text-[var(--lx-text-2)] transition-transform duration-150 ease-[var(--lx-ease-out)]', open && 'rotate-180')} />
          </button>
        )}>
          {accountMenu}
        </Popover>
      </div>

    </aside>
  );
}
