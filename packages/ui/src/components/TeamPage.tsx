// 团队空间的页面：首页、共享对话、助手目录、知识库、成员；个人空间里是团队入口（见 docs/team-collab-kb-design.md）。
import { locale, tr } from '../i18n';
import { roleText } from '../lib/roles';
import { useCallback, useEffect, useRef, useState } from 'react';
import { BookOpen, Bot, Check, ChevronLeft, ChevronRight, Circle, FileText, Layers, Loader2, MessageSquareText, Plus, RotateCcw, Search, Settings2, Trash2, Upload, UserPlus } from 'lucide-react';
import { api, apiUpload, ApiError } from '../lib/api';
import { confirmDialog } from '../lib/dialogs';
import { Button } from './Button';
import { PageShell } from './Pages';
import type { OrgInfo } from './Console';
import { WindowBar } from './PlanPanel';
import { JoinDialog, PendingInvites } from './Spaces';
import { InviteDialog, LockedNotice, PlanBadge, SpaceIcon } from './TeamUi';
import { money } from '../lib/money';
import { openTeamSettings, openTeamSetup, useApi, type SetupStep, type TeamHomeData } from '../lib/team';
import { Avatar, IconButton, cx, fieldCls } from './ui';

export type KB = { id: string; name: string; description: string; docCount: number; readyCount: number };
type Doc = { id: string; name: string; size: number; status: 'pending' | 'processing' | 'ready' | 'error'; error: string; chunkCount: number; stale: boolean; createdBy: string };
type Team = { id: string; name: string; members: { userId: string; email: string; displayName: string; role: string }[]; canManageKnowledge: boolean; knowledgeReady: boolean };
type TeamChat = { id: string; title: string; updatedAt: string; author: string; projectName: string; mine: boolean };

const ACCEPT = '.txt,.md,.markdown,.csv,.tsv,.json,.yaml,.yml,.xml,.html,.htm,.pdf,.docx,.xlsx,.pptx,.py,.go,.js,.ts,.tsx,.jsx,.java,.c,.h,.cpp,.cs,.rs,.sh,.sql,.toml,.ini,.log,.kt,.swift,.css';
const errText = (e: unknown) => (e instanceof ApiError ? e.message : tr('操作失败'));
const kb = (n: number) => (n < 1024 * 1024 ? `${Math.max(1, Math.round(n / 1024))} KB` : `${(n / 1048576).toFixed(1)} MB`);
const card = 'rounded-xl border border-[var(--lx-border)] bg-[var(--lx-surface)]';

export type TeamView = 'home' | 'chats' | 'assistants' | 'kb' | 'members';

/** 团队空间的各个页面；在个人空间里打开时是团队介绍与入口 */
export function TeamPage({ view, orgs, canCreate, onOpenSidebar, onSwitchOrg, onOpenChat, onOpenProject, onUseAssistant, onManageAssistants, onNewChat, onNavigate }: {
  view: TeamView; orgs: OrgInfo[]; canCreate?: boolean; onOpenSidebar?: () => void; onSwitchOrg: (id: string) => void; onOpenChat: (id: string) => void;
  onOpenProject: (id: string) => void; onUseAssistant: (id: string) => void; onManageAssistants: () => void; onNewChat: () => void; onNavigate: (v: TeamView) => void;
}) {
  const active = orgs.find(o => o.active);
  if (active?.type !== 'team') return <TeamIntro orgs={orgs} canCreate={canCreate} onOpenSidebar={onOpenSidebar} onSwitchOrg={onSwitchOrg} />;
  const perms = active.permissions;
  const locked = !!active.plan?.locked;
  const notice = locked && <LockedNotice className="mb-6" canManage={perms.includes('billing:manage')} />;
  if (view === 'chats') return <PageShell title={tr('共享对话')} onOpenSidebar={onOpenSidebar}>{notice}<TeamChats onOpen={onOpenChat} searchable /></PageShell>;
  if (view === 'assistants') return <PageShell title={tr('团队助手')} onOpenSidebar={onOpenSidebar} actions={<Button onClick={onManageAssistants}>{tr('新建与管理')}</Button>}>{notice}<Directory onUse={onUseAssistant} /></PageShell>;
  if (view === 'kb') return <PageShell title={tr('知识库')} onOpenSidebar={onOpenSidebar}>{notice}<KnowledgePage /></PageShell>;
  if (view === 'members') return <MembersPage org={active} notice={notice} onOpenSidebar={onOpenSidebar} />;
  return <Home org={active} notice={notice} onOpenSidebar={onOpenSidebar} onOpenChat={onOpenChat} onOpenProject={onOpenProject} onUseAssistant={onUseAssistant} onNewChat={onNewChat} onNavigate={onNavigate} />;
}

function TeamIntro({ orgs, canCreate, onOpenSidebar, onSwitchOrg }: { orgs: OrgInfo[]; canCreate?: boolean; onOpenSidebar?: () => void; onSwitchOrg: (id: string) => void }) {
  const teams = orgs.filter(o => o.type === 'team');
  const [join, setJoin] = useState(false);
  return (
    <PageShell title={tr('团队')} onOpenSidebar={onOpenSidebar}>
      <p className="text-[15px] text-[var(--lx-text-2)] mt-0 mb-5 max-w-[620px]">{tr('团队里可以共享项目和对话、一起维护知识库和助手，用量也和个人分开计算。个人空间里的内容不会被团队看到。')}</p>
      <div className="flex flex-wrap gap-2 mb-8">
        {canCreate && <Button variant="primary" onClick={() => openTeamSetup()}><Plus size={16} />{tr('创建团队')}</Button>}
        <Button onClick={() => setJoin(true)}><UserPlus size={16} />{tr('用邀请链接加入')}</Button>
      </div>
      <div className="mb-6 max-w-[520px] empty:hidden"><PendingInvites onJoined={onSwitchOrg} /></div>
      {teams.length > 0 && (
        <section>
          <h2 className="text-[16px] font-semibold m-0 mb-3">{tr('我的团队')}</h2>
          <div className="grid gap-3 md:grid-cols-2">
            {teams.map(t => (
              <button key={t.id} type="button" onClick={() => onSwitchOrg(t.id)} className={cx(card, 'p-4 text-left hover:bg-[var(--lx-hover)] flex items-center gap-3')}>
                <SpaceIcon name={t.name} icon={t.icon} size={36} />
                <span className="min-w-0 flex-1">
                  <span className="flex items-center gap-1.5"><span className="text-[15px] font-medium truncate">{t.name}</span><PlanBadge plan={t.plan} /></span>
                  <span className="block text-[13px] text-[var(--lx-text-2)]">{roleText(t.role)}{t.memberCount ? tr(' · {0} 人', t.memberCount) : ''}</span>
                </span>
                <ChevronRight size={17} className="text-[var(--lx-text-3)]" />
              </button>
            ))}
          </div>
        </section>
      )}
      {join && <JoinDialog onClose={() => setJoin(false)} onJoined={onSwitchOrg} />}
    </PageShell>
  );
}

const SETUP: Record<SetupStep, [string, string, string]> = {
  plan: [tr('开通团队套餐'), tr('选择席位数量，或使用兑换码'), 'billing:manage'],
  invite: [tr('邀请成员'), tr('按邮箱或发一个链接'), 'invite:create'],
  instructions: [tr('写下团队指令'), tr('让回答符合你们的规范'), 'org:write'],
  knowledge: [tr('建第一个知识库'), tr('上传资料，对话时引用'), 'kb:manage'],
};

const when = (iso: string) => new Date(iso).toLocaleString(locale, { month: 'numeric', day: 'numeric', hour: '2-digit', minute: '2-digit', hour12: false });

function Home({ org, notice, onOpenSidebar, onOpenChat, onOpenProject, onUseAssistant, onNewChat, onNavigate }: {
  org: OrgInfo; notice: React.ReactNode; onOpenSidebar?: () => void; onOpenChat: (id: string) => void; onOpenProject: (id: string) => void; onUseAssistant: (id: string) => void; onNewChat: () => void; onNavigate: (v: TeamView) => void;
}) {
  const { data: h, err, reload } = useApi<TeamHomeData>('/team/home');
  const [invite, setInvite] = useState(false);
  const has = (p: string) => org.permissions.includes(p);
  const patch = async (body: object) => { try { await api('/team/setup', 'PATCH', body); await reload(); } catch { /* 清单状态保存失败时保持原样 */ } };
  const steps = (h?.setup.steps ?? []).filter(s => has(SETUP[s.id][2]));
  const left = steps.filter(s => !s.done && !s.skipped);
  const showSetup = !!h && !h.setup.dismissed && has('org:write') && left.length > 0;
  const skipped = (h?.setup.steps ?? []).filter(s => s.skipped).map(s => s.id);
  const q = h?.quota;
  const mine = q?.memberWindows;
  const icon = { chat: <MessageSquareText size={17} />, project: <Layers size={17} />, assistant: <Bot size={17} /> };
  const kind = { chat: tr('对话'), project: tr('项目'), assistant: tr('助手') };
  const openItem = (r: TeamHomeData['recent'][number]) => (r.kind === 'chat' ? onOpenChat(r.id) : r.kind === 'project' ? onOpenProject(r.id) : onUseAssistant(r.id));
  return (
    <PageShell title={org.name} onOpenSidebar={onOpenSidebar} actions={<div className="flex gap-3 max-sm:w-full max-sm:*:flex-1">
      {has('invite:create') && <Button onClick={() => setInvite(true)}><UserPlus size={16} />{tr('邀请成员')}</Button>}
      <Button variant="primary" onClick={onNewChat}><Plus size={16} />{tr('新对话')}</Button>
    </div>}>
      {(h?.description || org.description) && <p className="-mt-4 mb-6 text-[15px] text-[var(--lx-text-2)] max-w-[640px]">{h?.description || org.description}</p>}
      {notice}
      {err && <div role="alert" className="mb-4 text-sm text-[var(--lx-danger)]">{err}</div>}
      {showSetup && (
        <section className={cx(card, 'p-5 mb-8')} aria-label={tr('开始使用')}>
          <div className="flex items-center gap-3">
            <h2 className="flex-1 text-[16px] font-semibold m-0">{tr('开始使用')}</h2>
            <span className="text-[13px] text-[var(--lx-text-2)] lx-num">{tr('已完成 {0} / {1}', steps.filter(s => s.done).length, steps.length)}</span>
            <button type="button" className="text-[13px] text-[var(--lx-text-2)] hover:text-[var(--lx-text)]" onClick={() => patch({ dismissed: true })}>{tr('不再显示')}</button>
          </div>
          <ul className="list-none m-0 mt-2 p-0 divide-y divide-[var(--lx-border)]">
            {steps.map(s => (
              <li key={s.id} className="flex items-center gap-3 py-2.5">
                {s.done ? <span className="grid place-items-center h-5 w-5 rounded-full bg-[var(--lx-accent)] text-[var(--lx-accent-fg)]"><Check size={13} /></span> : <Circle size={20} className="text-[var(--lx-border-strong)]" />}
                <span className="flex-1 min-w-0"><span className={cx('block text-[14.5px]', s.done && 'text-[var(--lx-text-2)]')}>{SETUP[s.id][0]}</span>{!s.done && <span className="block text-[13px] text-[var(--lx-text-2)]">{SETUP[s.id][1]}</span>}</span>
                {!s.done && !s.skipped && s.id !== 'plan' && <Button size="sm" variant="ghost" className="max-sm:hidden" onClick={() => patch({ skipped: [...skipped, s.id] })}>{tr('跳过')}</Button>}
                {!s.done && <Button size="sm" onClick={() => openTeamSetup(org.id, s.id)}>{tr('去完成')}</Button>}
              </li>
            ))}
          </ul>
        </section>
      )}
      {h && (
        <div className="grid gap-8 lg:grid-cols-[minmax(0,1fr)_300px]">
          <section className="min-w-0">
            <div className="flex items-center mb-3"><h2 className="flex-1 text-[16px] font-semibold m-0">{tr('最近的共享内容')}</h2>{h.counts.chats > 0 && <button type="button" className="text-[13.5px] text-[var(--lx-text-2)] hover:text-[var(--lx-text)]" onClick={() => onNavigate('chats')}>{tr('全部共享对话')}</button>}</div>
            {h.recent.length ? (
              <ul className={cx(card, 'list-none p-0 m-0 divide-y divide-[var(--lx-border)] overflow-hidden')}>
                {h.recent.map(r => (
                  <li key={r.kind + r.id}>
                    <button type="button" onClick={() => openItem(r)} className="w-full flex items-center gap-3 text-left px-4 py-3 hover:bg-[var(--lx-hover)]">
                      <span className="shrink-0 text-[var(--lx-accent)]">{icon[r.kind]}</span>
                      <span className="flex-1 min-w-0"><span className="block text-[14.5px] truncate">{r.name || tr('新对话')}</span><span className="block text-[13px] text-[var(--lx-text-2)] truncate">{kind[r.kind]} · {r.author} · {when(r.at)}</span></span>
                    </button>
                  </li>
                ))}
              </ul>
            ) : <p className={cx(card, 'm-0 p-5 text-[14px] text-[var(--lx-text-2)]')}>{tr('还没有共享内容。打开自己的对话，点右上角的“仅自己”改为团队可见，同事就能在这里看到。')}</p>}
          </section>
          <aside className="min-w-0 flex flex-col gap-6">
            {!h.billingDisabled && !h.locked && q && (
              <section>
                <h2 className="text-[16px] font-semibold m-0 mb-3">{mine || q.quotaMode === 'member' ? tr('我的额度') : tr('全队额度')}</h2>
                <div className={cx(card, 'p-4 flex flex-col gap-4')}>
                  {q.limited ? <>
                    <WindowBar label={tr('5 小时')} w={(mine ?? q.windows).fiveHour} />
                    <WindowBar label={tr('7 天')} w={(mine ?? q.windows).sevenDay} />
                  </> : <div className="text-[14px] text-[var(--lx-text-2)]">{tr('这个套餐不限额')}</div>}
                  {q.extraEnabled && <div className="text-[13px] text-[var(--lx-text-2)]">{q.creditCapAmount == null ? tr('本月用了团队额度 {0}', money(q.creditUsedMonthAmount)) : tr('本月用了团队额度 {0}，上限 {1}', money(q.creditUsedMonthAmount), money(q.creditCapAmount))}</div>}
                </div>
              </section>
            )}
            <section>
              <h2 className="text-[16px] font-semibold m-0 mb-3">{tr('团队')}</h2>
              <ul className={cx(card, 'list-none p-1.5 m-0')}>
                {([['members', tr('团队成员'), h.counts.members], ['assistants', tr('团队助手'), h.counts.assistants], ['kb', tr('知识库'), h.counts.knowledge]] as [TeamView, string, number][]).map(([v, label, n]) => (
                  <li key={v}><button type="button" onClick={() => onNavigate(v)} className="w-full flex items-center px-3 h-10 rounded-lg text-[14px] hover:bg-[var(--lx-hover)]"><span className="flex-1 text-left">{label}</span><span className="text-[var(--lx-text-2)] lx-num mr-1.5">{n}</span><ChevronRight size={15} className="text-[var(--lx-text-3)]" /></button></li>
                ))}
              </ul>
            </section>
          </aside>
        </div>
      )}
      {invite && <InviteDialog onClose={() => setInvite(false)} onInvited={() => void reload()} canPickRole={has('member:read')} />}
    </PageShell>
  );
}

type DirAssistant = { id: string; name: string; description: string; owner: string; mine: boolean; uses: number; users: number; knowledge: number };

/** 团队助手目录：使用次数只统计次数，不含对话内容 */
function Directory({ onUse }: { onUse: (id: string) => void }) {
  const { data, err } = useApi<{ data: DirAssistant[] }>('/team/assistants');
  const [q, setQ] = useState('');
  const k = q.trim().toLowerCase();
  const list = (data?.data ?? []).filter(a => !k || `${a.name} ${a.description} ${a.owner}`.toLowerCase().includes(k));
  if (err) return <div role="alert" className="text-sm text-[var(--lx-danger)]">{err}</div>;
  if (!data) return null;
  if (!data.data.length) return <p className="m-0 text-[14.5px] text-[var(--lx-text-2)]">{tr('还没有团队助手。新建助手时把可见范围设为团队，就会出现在这里。')}</p>;
  return (
    <>
      {data.data.length > 6 && <SearchBox value={q} onChange={setQ} label={tr('搜索助手')} />}
      <ul className="list-none m-0 p-0 grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
        {list.map(a => (
          <li key={a.id} className={cx(card, 'p-4 flex flex-col')}>
            <div className="flex items-center gap-2.5"><SpaceIcon name={a.name} size={32} /><span className="min-w-0"><span className="block text-[15px] font-medium truncate">{a.name}</span><span className="block text-[12.5px] text-[var(--lx-text-2)] truncate">{a.mine ? tr('我创建的') : tr('{0} 创建', a.owner)}</span></span></div>
            <p className="flex-1 m-0 mt-2.5 text-[13.5px] text-[var(--lx-text-2)] line-clamp-3">{a.description || tr('没有简介')}</p>
            <div className="mt-3 flex items-center gap-2"><span className="flex-1 text-[12.5px] text-[var(--lx-text-2)]">{a.uses ? tr('{0} 人用过 {1} 次', a.users, a.uses) : tr('还没有人用过')}</span><Button size="sm" onClick={() => onUse(a.id)}>{tr('使用')}</Button></div>
          </li>
        ))}
      </ul>
      {!list.length && <p className="text-[14px] text-[var(--lx-text-2)]">{tr('没有找到相关内容。')}</p>}
    </>
  );
}

const SearchBox = ({ value, onChange, label }: { value: string; onChange: (v: string) => void; label: string }) => (
  <div className="relative mb-4 max-w-sm"><Search size={15} className="absolute left-3 top-1/2 -translate-y-1/2 text-[var(--lx-text-3)]" /><input className={cx(fieldCls, '!pl-9')} value={value} onChange={e => onChange(e.target.value)} placeholder={label} aria-label={label} /></div>
);

function KnowledgePage() {
  const { data, err } = useApi<Team>('/team');
  if (err) return <div role="alert" className="text-sm text-[var(--lx-danger)]">{err}</div>;
  return data && <Knowledge canManage={data.canManageKnowledge} ready={data.knowledgeReady} />;
}

function MembersPage({ org, notice, onOpenSidebar }: { org: OrgInfo; notice: React.ReactNode; onOpenSidebar?: () => void }) {
  const { data, err } = useApi<Team>('/team');
  const [q, setQ] = useState('');
  const [invite, setInvite] = useState(false);
  const has = (p: string) => org.permissions.includes(p);
  const k = q.trim().toLowerCase();
  const list = (data?.members ?? []).filter(m => !k || `${m.displayName} ${m.email}`.toLowerCase().includes(k));
  return (
    <PageShell title={tr('团队成员')} onOpenSidebar={onOpenSidebar} actions={<>
      {has('member:write') && <Button onClick={() => openTeamSettings('members')}><Settings2 size={16} />{tr('管理成员')}</Button>}
      {has('invite:create') && <Button variant="primary" onClick={() => setInvite(true)}><UserPlus size={16} />{tr('邀请成员')}</Button>}
    </>}>
      {notice}
      {err && <div role="alert" className="text-sm text-[var(--lx-danger)]">{err}</div>}
      {data && <p className="-mt-3 mb-5 text-[14px] text-[var(--lx-text-2)]">{org.plan?.seats ? tr('{0} 位成员，共 {1} 个席位', data.members.length, org.plan.seats) : tr('{0} 位成员', data.members.length)}</p>}
      {(data?.members.length ?? 0) > 8 && <SearchBox value={q} onChange={setQ} label={tr('搜索成员')} />}
      {list.length > 0 && (
        <ul className={cx(card, 'list-none p-0 m-0 divide-y divide-[var(--lx-border)]')}>
          {list.map(m => (
            <li key={m.userId} className="flex items-center gap-3 px-4 py-3 text-[14px]">
              <Avatar name={m.displayName || m.email} size={32} />
              <span className="flex-1 min-w-0"><span className="block truncate font-medium">{m.displayName || m.email.split('@')[0]}</span><span className="block truncate text-[13px] text-[var(--lx-text-2)]">{m.email}</span></span>
              <span className="shrink-0 text-[13px] text-[var(--lx-text-2)]">{roleText(m.role)}</span>
            </li>
          ))}
        </ul>
      )}
      {invite && <InviteDialog onClose={() => setInvite(false)} canPickRole={has('member:read')} />}
    </PageShell>
  );
}

export function TeamChats({ projectId, onOpen, searchable }: { projectId?: string; onOpen: (id: string) => void; searchable?: boolean }) {
  const [all, setList] = useState<TeamChat[] | null>(null);
  const [q, setQ] = useState('');
  const k = q.trim().toLowerCase();
  const list = all && k ? all.filter(c => `${c.title} ${c.author} ${c.projectName}`.toLowerCase().includes(k)) : all;
  useEffect(() => {
    api<{ data: TeamChat[] }>(`/team/chats${projectId ? `?projectId=${projectId}` : ''}`).then(r => setList(r.data)).catch(() => setList([]));
  }, [projectId]);
  if (!list) return null;
  if (!all!.length) return projectId ? null : <p className="text-[var(--lx-text-2)]">{tr('还没有团队可见的对话。在团队里打开自己的对话，点右上角“团队可见”即可共享。')}</p>;
  return (
    <>
    {searchable && all!.length > 8 && <SearchBox value={q} onChange={setQ} label={tr('搜索共享对话')} />}
    {!list.length && <p className="m-0 text-[14px] text-[var(--lx-text-2)]">{tr('没有找到相关内容。')}</p>}
    <ul className={cx(card, 'list-none p-0 m-0 divide-y divide-[var(--lx-border)] empty:hidden')}>
      {list.map(c => (
        <li key={c.id}>
          <button type="button" onClick={() => onOpen(c.id)} className="w-full text-left px-4 py-2.5 hover:bg-[var(--lx-hover)]">
            <span className="block text-[14px] truncate">{c.title || tr('新对话')}</span>
            <span className="block text-[12.5px] text-[var(--lx-text-3)] truncate">{c.mine ? tr('我') : c.author}{c.projectName ? ` · ${c.projectName}` : ''} · {new Date(c.updatedAt).toLocaleString(locale, { month: 'numeric', day: 'numeric', hour: '2-digit', minute: '2-digit' })}</span>
          </button>
        </li>
      ))}
    </ul>
    </>
  );
}

function Knowledge({ canManage, ready }: { canManage: boolean; ready: boolean }) {
  const [list, setList] = useState<KB[] | null>(null);
  const [open, setOpen] = useState<KB | null>(null);
  const [name, setName] = useState('');
  const [err, setErr] = useState('');
  const load = useCallback(() => { api<{ data: KB[] }>('/team/kbs').then(r => setList(r.data)).catch(e => setErr(errText(e))); }, []);
  useEffect(load, [load]);

  if (open) return <Documents base={open} canManage={canManage} onBack={() => { setOpen(null); load(); }} />;
  return (
    <div className="flex flex-col gap-4">
      {!ready && <div className="text-[14px] rounded-lg bg-[var(--lx-hover)] px-3 py-2">{tr('还不能上传资料：需要平台管理员在“渠道与模型”里添加一个带 embedding 能力的模型。')}</div>}
      {canManage && (
        <form className="flex gap-2" onSubmit={async e => {
          e.preventDefault(); setErr('');
          try { await api('/team/kbs', 'POST', { name: name.trim() }); setName(''); load(); } catch (x) { setErr(errText(x)); }
        }}>
          <input className={cx(fieldCls, 'max-w-xs')} value={name} onChange={e => setName(e.target.value)} placeholder={tr('新知识库名称，如：员工手册')} maxLength={60} aria-label={tr('新知识库名称')} />
          <Button type="submit" variant="primary" disabled={!name.trim()}>{tr('新建知识库')}</Button>
        </form>
      )}
      {err && <div className="text-sm text-[var(--lx-danger)]" role="alert">{err}</div>}
      {list && !list.length && <p className="text-[var(--lx-text-2)] m-0">{canManage ? tr('建一个知识库并上传资料，团队成员在对话里勾选后，回答会参考这些资料。') : tr('团队管理员还没有建知识库。')}</p>}
      <div className="grid gap-3 md:grid-cols-2">
        {list?.map(k => (
          <button key={k.id} type="button" onClick={() => setOpen(k)} className={cx(card, 'flex items-center gap-3 p-4 text-left hover:bg-[var(--lx-hover)]')}>
            <BookOpen size={20} className="shrink-0 text-[var(--lx-text-2)]" />
            <span className="min-w-0">
              <span className="block text-[15px] font-medium truncate">{k.name}</span>
              <span className="block text-[13px] text-[var(--lx-text-2)]">{k.docCount}{tr(' 个文档')}{k.readyCount < k.docCount ? tr('，{0} 个可用', k.readyCount) : ''}</span>
            </span>
          </button>
        ))}
      </div>
    </div>
  );
}

function Documents({ base, canManage, onBack }: { base: KB; canManage: boolean; onBack: () => void }) {
  const [docs, setDocs] = useState<Doc[] | null>(null);
  const [err, setErr] = useState('');
  const [uploading, setUploading] = useState('');
  const [q, setQ] = useState('');
  const [hits, setHits] = useState<{ doc: string; content: string; score: number; seq: number }[] | null>(null);
  const input = useRef<HTMLInputElement>(null);
  const path = `/team/kbs/${base.id}`;
  const load = useCallback(() => api<{ data: Doc[] }>(`${path}/documents`).then(r => setDocs(r.data)).catch(e => setErr(errText(e))), [path]);
  useEffect(() => { void load(); }, [load]);
  // 有文档在处理时轮询
  const working = docs?.some(d => d.status === 'pending' || d.status === 'processing');
  useEffect(() => {
    if (!working) return;
    const t = setInterval(() => void load(), 2000);
    return () => clearInterval(t);
  }, [working, load]);
  const act = async (f: () => Promise<unknown>) => { setErr(''); try { await f(); } catch (e) { setErr(errText(e)); } await load(); };

  async function upload(files: File[]) {
    setErr('');
    const failed: string[] = [];
    for (let i = 0; i < files.length; i++) {
      setUploading(tr('上传中 {0} / {1}', i + 1, files.length));
      const fd = new FormData();
      fd.append('file', files[i]);
      try { await apiUpload(`${path}/documents`, fd); } catch (e) { failed.push(`${files[i].name}：${errText(e)}`); }
    }
    setUploading('');
    if (failed.length) setErr(failed.join('；'));
    await load();
  }

  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-center gap-2">
        <IconButton label={tr('返回知识库列表')} onClick={onBack}><ChevronLeft size={18} /></IconButton>
        <h2 className="text-[17px] font-medium m-0 flex-1 min-w-0 truncate">{base.name}</h2>
        {canManage && <>
          <Button variant="primary" disabled={!!uploading} onClick={() => input.current?.click()}><Upload size={15} />{uploading || tr('上传资料')}</Button>
          <Button onClick={async () => { if (!(await confirmDialog(tr('删除知识库「{0}」及其全部文档？', base.name)))) return; try { await api(path, 'DELETE'); onBack(); } catch (e) { setErr(errText(e)); } }}>{tr('删除知识库')}</Button>
          <input ref={input} type="file" multiple accept={ACCEPT} className="hidden" onChange={e => { void upload([...(e.target.files ?? [])]); e.target.value = ''; }} />
        </>}
      </div>
      <p className="text-[13px] text-[var(--lx-text-3)] m-0">{tr('支持 txt、md、csv、代码、html、pdf、docx、xlsx、pptx，单个不超过 20MB。扫描件（图片型 PDF）暂时读不出文字。')}</p>
      {err && <div className="text-sm text-[var(--lx-danger)]" role="alert">{err}</div>}
      {docs && !docs.length && <p className="text-[var(--lx-text-2)] m-0">{tr('这个知识库还是空的。')}</p>}
      {!!docs?.length && (
        <ul className={cx(card, 'list-none p-0 m-0 divide-y divide-[var(--lx-border)]')}>
          {docs.map(d => (
            <li key={d.id} className="flex items-center gap-3 px-4 py-2.5">
              <FileText size={17} className="shrink-0 text-[var(--lx-text-2)]" />
              <span className="flex-1 min-w-0">
                <span className="block text-[14px] truncate">{d.name}</span>
                <span className={cx('block text-[12.5px] truncate', d.status === 'error' ? 'text-[var(--lx-danger)]' : 'text-[var(--lx-text-3)]')} title={d.error}>
                  {d.status === 'ready' ? tr('{0} · {1} 段{2}', kb(d.size), d.chunkCount, d.stale ? tr(' · 向量模型已更换，需重新处理') : '') : d.status === 'error' ? d.error : tr('处理中…')}
                </span>
              </span>
              {(d.status === 'pending' || d.status === 'processing') && <Loader2 size={15} className="animate-spin text-[var(--lx-text-2)]" />}
              {canManage && (d.status === 'error' || d.stale) && <IconButton label={tr('重新处理')} onClick={() => act(() => api(`${path}/documents/${d.id}/reprocess`, 'POST'))}><RotateCcw size={15} /></IconButton>}
              {canManage && <IconButton label={tr('删除文档')} onClick={async () => { if (await confirmDialog(tr('删除「{0}」？', d.name))) void act(() => api(`${path}/documents/${d.id}`, 'DELETE')); }}><Trash2 size={15} /></IconButton>}
            </li>
          ))}
        </ul>
      )}
      {!!docs?.some(d => d.status === 'ready') && (
        <form className="flex gap-2" onSubmit={async e => {
          e.preventDefault(); setErr(''); setHits(null);
          try { setHits((await api<{ data: NonNullable<typeof hits> }>(`${path}/search`, 'POST', { query: q })).data); } catch (x) { setErr(errText(x)); }
        }}>
          <input className={fieldCls} value={q} onChange={e => setQ(e.target.value)} placeholder={tr('试一下检索：输入一个问题')} aria-label={tr('试检索')} />
          <Button type="submit" disabled={!q.trim()}>{tr('检索')}</Button>
        </form>
      )}
      {hits && !hits.length && <p className="text-[var(--lx-text-2)] m-0">{tr('没有找到相关内容。')}</p>}
      {hits?.map(h => (
        <div key={`${h.doc}-${h.seq}`} className={cx(card, 'p-3')}>
          <div className="text-[12.5px] text-[var(--lx-text-3)] mb-1">{h.doc}{tr(' · 相似度 ')}{h.score.toFixed(2)}</div>
          <div className="text-[13.5px] whitespace-pre-wrap line-clamp-4">{h.content}</div>
        </div>
      ))}
    </div>
  );
}
