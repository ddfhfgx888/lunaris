// 空间切换：个人空间与各团队的列表（带套餐徽标）、待处理的邀请、接受邀请前的确认。
// 桌面从侧边栏弹出菜单；手机与快捷键（Ctrl/⌘+Shift+E）打开面板，方向键选择。
import { locale, tr } from '../i18n';
import { useCallback, useEffect, useRef, useState } from 'react';
import { AnimatePresence } from 'motion/react';
import { Check, ChevronsUpDown, Plus, Settings2, UserPlus, LogOut } from 'lucide-react';
import { api } from '../lib/api';
import { showToast } from '../lib/copy';
import { roleText } from '../lib/roles';
import { openSpaces, openTeamSettings, openTeamSetup, SPACE_EVENT, teamErr, useApi, type InviteCard } from '../lib/team';
import { Button } from './Button';
import type { OrgInfo } from './Console';
import { BottomSheet, PlanBadge, SpaceIcon, useNarrow } from './TeamUi';
import { MenuItem, Modal, Popover, cx, fieldCls } from './ui';

const spaceName = (o?: OrgInfo) => (!o ? '' : o.type === 'personal' ? tr('个人空间') : o.name);
export const SWITCH_KEYS = /mac/i.test(typeof navigator === 'undefined' ? '' : navigator.userAgent) ? '⌘⇧E' : 'Ctrl+Shift+E';

/** 发给我的邀请：接受或拒绝 */
export function PendingInvites({ onJoined }: { onJoined: (orgId: string) => void }) {
  const { data, reload } = useApi<{ data: InviteCard[] }>('/me/invitations');
  const [busy, setBusy] = useState('');
  const list = (data?.data ?? []).filter(i => !i.alreadyMember);
  if (!list.length) return null;
  async function act(i: InviteCard, what: 'accept' | 'decline') {
    setBusy(i.id);
    try {
      const r = await api<{ orgId: string } | undefined>(`/me/invitations/${i.id}/${what}`, 'POST');
      if (what === 'accept' && r) { showToast(tr('已加入「{0}」', i.orgName)); onJoined(r.orgId); } else await reload();
    } catch (e) { showToast(teamErr(e), 'err'); } finally { setBusy(''); }
  }
  return (
    <ul className="list-none m-0 p-0 flex flex-col gap-2" aria-label={tr('待处理的邀请')}>
      {list.map(i => (
        <li key={i.id} className="p-3 rounded-xl border border-[var(--lx-border-strong)]">
          <div className="flex items-center gap-2.5">
            <SpaceIcon name={i.orgName} icon={i.icon} size={30} />
            <div className="flex-1 min-w-0 text-[13.5px]"><div className="font-medium truncate">{i.orgName}</div><div className="text-[12.5px] text-[var(--lx-text-2)]">{tr('{0} 邀请你以“{1}”身份加入', i.invitedBy, roleText(i.role))}</div></div>
          </div>
          {i.linkRequired ? <p className="m-0 mt-2 text-[12.5px] text-[var(--lx-text-2)]">{tr('请先验证邮箱，或打开邀请邮件里的链接来接受。')}</p> : (
            <div className="mt-2.5 flex gap-2">
              <Button size="sm" variant="primary" disabled={!!busy} onClick={() => act(i, 'accept')}>{tr('加入')}</Button>
              <Button size="sm" variant="ghost" disabled={!!busy} onClick={() => act(i, 'decline')}>{tr('拒绝')}</Button>
            </div>
          )}
        </li>
      ))}
    </ul>
  );
}

function SpaceList({ orgs, canCreate, onSwitch, onJoin, close, autoFocus }: {
  orgs: OrgInfo[]; canCreate?: boolean; onSwitch: (id: string) => void; onJoin: () => void; close: () => void; autoFocus?: boolean;
}) {
  const ref = useRef<HTMLDivElement>(null);
  const active = orgs.find(o => o.active);
  useEffect(() => { if (autoFocus) setTimeout(() => ref.current?.querySelector<HTMLElement>('[data-space][aria-current="true"]')?.focus(), 60); }, [autoFocus]);
  const onKey = (e: React.KeyboardEvent) => {
    if (e.key !== 'ArrowDown' && e.key !== 'ArrowUp') return;
    const items = [...(ref.current?.querySelectorAll<HTMLElement>('button:not([disabled])') ?? [])];
    if (!items.length) return;
    e.preventDefault(); e.stopPropagation();
    const i = items.indexOf(document.activeElement as HTMLElement);
    items[(i + (e.key === 'ArrowDown' ? 1 : -1) + items.length) % items.length].focus();
  };
  return (
    <div ref={ref} onKeyDown={onKey}>
      <div role="menu" aria-label={tr('切换空间')} className="flex flex-col gap-px">
        {orgs.map(o => (
          <button key={o.id} type="button" role="menuitem" data-space aria-current={o.active || undefined} onClick={() => { close(); if (!o.active) onSwitch(o.id); }}
            className={cx('w-full flex items-center gap-3 px-2.5 py-2 min-h-[48px] rounded-lg text-left transition-colors duration-100 hover:bg-[var(--lx-hover)]', o.active && 'bg-[var(--lx-selected)]')}>
            <SpaceIcon name={o.name} icon={o.icon} personal={o.type === 'personal'} size={30} />
            <span className="flex-1 min-w-0">
              <span className="flex items-center gap-1.5 min-w-0 text-[14px]"><span className="truncate font-medium">{spaceName(o)}</span><PlanBadge plan={o.plan} /></span>
              <span className="block truncate text-[12.5px] text-[var(--lx-text-2)]">{o.type === 'personal' ? tr('只有你自己') : `${roleText(o.role)}${o.memberCount ? tr(' · {0} 人', o.memberCount) : ''}`}</span>
            </span>
            {o.active && <Check size={16} className="shrink-0" />}
          </button>
        ))}
      </div>
      <div className="my-2 empty:hidden"><PendingInvites onJoined={id => { close(); onSwitch(id); }} /></div>
      <div className="my-1 border-t border-[var(--lx-border)]" />
      {active?.type === 'team' && active.permissions.length > 0 && <MenuItem icon={<Settings2 size={16} />} title={tr('团队设置')} onClick={() => { close(); openTeamSettings(); }} />}
      {active?.type === 'team' && !active.permissions.length && <MenuItem icon={<LogOut size={16} />} title={tr('退出团队')} onClick={() => { close(); openTeamSettings('security', 'leave'); }} />}
      {canCreate && <MenuItem icon={<Plus size={16} />} title={tr('创建团队')} onClick={() => { close(); openTeamSetup(); }} />}
      <MenuItem icon={<UserPlus size={16} />} title={tr('用邀请链接加入')} onClick={() => { close(); onJoin(); }} />
    </div>
  );
}

export function SpaceSwitcher({ orgs, canCreate, onSwitch }: { orgs: OrgInfo[]; canCreate?: boolean; onSwitch: (id: string) => void }) {
  const narrow = useNarrow();
  const [join, setJoin] = useState(false);
  const active = orgs.find(o => o.active);
  if (!active) return null;
  const button = (expanded: boolean, onClick: () => void) => (
    <button type="button" aria-haspopup="menu" aria-expanded={expanded} onClick={onClick} title={tr('切换空间（{0}）', SWITCH_KEYS)}
      className="w-full flex items-center gap-2.5 h-11 px-2 mb-1.5 rounded-lg border border-[var(--lx-border-strong)] bg-[var(--lx-surface)] hover:bg-[var(--lx-hover)] transition-[background-color,transform] duration-150 ease-[var(--lx-ease-out)] active:scale-[0.985]">
      <SpaceIcon name={active.name} icon={active.icon} personal={active.type === 'personal'} size={28} />
      <span className="flex-1 min-w-0 flex items-center gap-1.5 text-[14px]"><span className="truncate font-medium">{spaceName(active)}</span>{active.type === 'team' && <PlanBadge plan={active.plan} />}</span>
      <ChevronsUpDown size={14} className="text-[var(--lx-text-3)] shrink-0" />
    </button>
  );
  return (
    <>
      {narrow ? button(false, openSpaces) : (
        <Popover width="w-[300px]" trigger={({ open, toggle }) => button(open, toggle)}>
          {close => <SpaceList orgs={orgs} canCreate={canCreate} onSwitch={onSwitch} onJoin={() => setJoin(true)} close={close} />}
        </Popover>
      )}
      <AnimatePresence>{join && <JoinDialog key="join" onClose={() => setJoin(false)} onJoined={onSwitch} />}</AnimatePresence>
    </>
  );
}

/** 放在应用最外层：响应快捷键与手机端的切换按钮 */
export function SpacePanel({ orgs, canCreate, onSwitch }: { orgs: OrgInfo[]; canCreate?: boolean; onSwitch: (id: string) => void }) {
  const [open, setOpen] = useState(false);
  const [join, setJoin] = useState(false);
  useEffect(() => {
    const show = () => setOpen(true);
    const key = (e: KeyboardEvent) => {
      if ((e.ctrlKey || e.metaKey) && e.shiftKey && !e.altKey && e.key.toLowerCase() === 'e') { e.preventDefault(); setOpen(o => !o); }
    };
    window.addEventListener(SPACE_EVENT, show);
    window.addEventListener('keydown', key);
    return () => { window.removeEventListener(SPACE_EVENT, show); window.removeEventListener('keydown', key); };
  }, []);
  const close = useCallback(() => setOpen(false), []);
  return (
    <>
      <BottomSheet open={open} title={tr('切换空间')} onClose={close}><SpaceList autoFocus orgs={orgs} canCreate={canCreate} onSwitch={onSwitch} onJoin={() => setJoin(true)} close={close} /></BottomSheet>
      <AnimatePresence>{join && <JoinDialog key="join" onClose={() => setJoin(false)} onJoined={onSwitch} />}</AnimatePresence>
    </>
  );
}

/** 从官网或手机端直达团队套餐时，选择要查看哪个团队 */
export function TeamPicker({ orgs, notMember, canCreate, onPick, onCreate, onClose }: { orgs: OrgInfo[]; notMember: boolean; canCreate: boolean; onPick: (id: string) => void; onCreate: () => void; onClose: () => void }) {
  const teams = orgs.filter(o => o.type === 'team');
  return (
    <Modal title={tr('查看哪个团队的套餐？')} onClose={onClose}>
      {notMember && <p role="alert" className="mt-0 mb-3 text-[14px] text-[var(--lx-text-2)]">{tr('当前账号不在链接指定的团队里。可以换一个账号登录，或选择其他团队。')}</p>}
      <div className="flex flex-col gap-1">
        {teams.map(o => (
          <button key={o.id} type="button" onClick={() => onPick(o.id)} className="w-full flex items-center gap-3 px-2.5 py-2 min-h-[52px] rounded-lg text-left hover:bg-[var(--lx-hover)]">
            <SpaceIcon name={o.name} icon={o.icon} size={32} />
            <span className="flex-1 min-w-0"><span className="flex items-center gap-1.5 text-[14px]"><span className="truncate font-medium">{o.name}</span><PlanBadge plan={o.plan} /></span><span className="block text-[12.5px] text-[var(--lx-text-2)]">{roleText(o.role)}</span></span>
          </button>
        ))}
        {canCreate && <MenuItem icon={<Plus size={16} />} title={tr('创建团队')} onClick={onCreate} />}
      </div>
    </Modal>
  );
}

/** 加入团队前的确认：先看清是哪个团队、谁邀请、什么角色，点“加入”才会成为成员 */
export function JoinDialog({ token: given, onClose, onJoined }: { token?: string; onClose: () => void; onJoined: (orgId: string) => void }) {
  const [token, setToken] = useState(given ?? '');
  const [card, setCard] = useState<InviteCard | null>(null);
  const [err, setErr] = useState('');
  const [busy, setBusy] = useState(false);
  const look = useCallback(async (t: string) => {
    setBusy(true); setErr('');
    try { setCard(await api<InviteCard>('/invitations/preview', 'POST', { token: t.trim() })); } catch (e) { setErr(teamErr(e, tr('邀请无效或已过期'))); } finally { setBusy(false); }
  }, []);
  useEffect(() => { if (given) void look(given); }, [given, look]);
  async function accept() {
    if (!card) return;
    if (card.alreadyMember) { onClose(); onJoined(card.orgId); return; }
    setBusy(true); setErr('');
    try { const r = await api<{ orgId: string }>('/invitations/accept', 'POST', { token: token.trim() }); showToast(tr('已加入「{0}」', card.orgName)); onClose(); onJoined(r.orgId); }
    catch (e) { setErr(teamErr(e)); setBusy(false); }
  }
  return (
    <Modal title={card ? tr('加入团队') : tr('用邀请链接加入')} onClose={onClose}>
      {card ? (
        <div className="flex flex-col items-center text-center">
          <SpaceIcon name={card.orgName} icon={card.icon} size={56} />
          <div className="lx-serif text-[24px] mt-3 break-words max-w-full">{card.orgName}</div>
          {card.description && <p className="m-0 mt-1 text-[14px] text-[var(--lx-text-2)]">{card.description}</p>}
          <p className="m-0 mt-3 text-[14px]">{card.alreadyMember ? tr('你已经是这个团队的成员。') : tr('{0} 邀请你以“{1}”身份加入，团队现有 {2} 人。', card.invitedBy, roleText(card.role), card.memberCount)}</p>
          {!card.alreadyMember && <p className="m-0 mt-1 text-[13px] text-[var(--lx-text-2)]">{tr('团队看不到你个人空间里的内容。邀请 {0} 前有效。', new Date(card.expiresAt).toLocaleDateString(locale))}</p>}
          {err && <div role="alert" className="mt-3 text-[13px] text-[var(--lx-danger)]">{err}</div>}
          <div className="mt-5 flex gap-2"><Button onClick={onClose}>{tr('暂不加入')}</Button><Button variant="primary" disabled={busy} onClick={accept}>{card.alreadyMember ? tr('进入团队') : tr('加入团队')}</Button></div>
        </div>
      ) : given ? (
        <div className="text-[14px]">{err ? <div role="alert" className="text-[var(--lx-danger)]">{err}</div> : <span className="text-[var(--lx-text-2)]">{tr('正在读取邀请…')}</span>}</div>
      ) : (
        <form className="flex flex-col gap-3" onSubmit={e => { e.preventDefault(); void look(token); }}>
          <label className="flex flex-col gap-1 text-[13px] text-[var(--lx-text-2)]">{tr('粘贴收到的邀请链接')}<input autoFocus required className={cx(fieldCls, 'font-mono text-[13px] text-[var(--lx-text)]')} value={token} onChange={e => setToken(e.target.value)} /></label>
          {err && <div role="alert" className="text-[13px] text-[var(--lx-danger)]">{err}</div>}
          <div className="flex justify-end gap-2"><Button onClick={onClose}>{tr('取消')}</Button><Button type="submit" variant="primary" disabled={busy || !token.trim()}>{tr('下一步')}</Button></div>
        </form>
      )}
    </Modal>
  );
}
