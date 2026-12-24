// 团队设置：概览、成员与席位、套餐与账单、用量与额度、功能、安全与审计。
// 手机上列表变成卡片（RowList），不出现横向滚动的宽表格。
import { tr } from '../i18n';
import { roleText } from '../lib/roles';
import { useCallback, useEffect, useMemo, useState } from 'react';
import { AlertTriangle, BarChart3, Building2, CreditCard, Crown, Download, Gauge, Plus, Search, Shield, ShieldCheck, SlidersHorizontal, UserPlus, Users } from 'lucide-react';
import { showToast } from '../lib/copy';
import { confirmDialog, promptDialog } from '../lib/dialogs';
import { api, ApiError, apiRaw } from '../lib/api';
import { useProfile } from '../lib/accounts';
import { auditLabel } from '../lib/auditLabels';
import { Button } from './Button';
import { Card, Link, Input, fmt, useData } from './Admin';
import { ConsoleAssets } from './ConsoleAssets';
import { ConsoleShell } from './Shell';
import { Tabs } from './AdminUi';
import { Avatar, cx, fieldCls, Modal, Switch } from './ui';
import { billingOn, money } from '../lib/money';
import { featureName } from '../lib/plan';
import { daysLeft, openTeamSettings, type SpacePlan, type TeamBillingState, type TeamTab, useApi } from '../lib/team';
import { day, PrivacyNote, TeamBillingPage, TeamQuotaPage } from './TeamBilling';
import { IconPicker } from './TeamSetup';
import { InviteDialog, LockedNotice, Meter, PlanBadge, RowList, Segment, SpaceIcon, type Column } from './TeamUi';

export type OrgInfo = {
  id: string;
  name: string;
  type: string;
  role: string;
  permissions: string[];
  active: boolean;
  description?: string;
  announcement?: string;
  icon?: string;
  /** 团队套餐状态（个人空间为空） */
  plan?: SpacePlan | null;
  memberCount?: number;
  isOwner?: boolean;
};

const permLabel: Record<string, string> = {
  'member:read': tr('查看成员'),
  'member:write': tr('管理成员'),
  'invite:create': tr('邀请成员'),
  'role:write': tr('管理角色'),
  'usage:read': tr('查看用量'),
  'audit:read': tr('查看审计'),
  'org:write': tr('修改团队设置与共享资产'),
  'kb:manage': tr('维护知识库'),
  'space:manage': tr('管理团队项目与助手'),
  'billing:manage': tr('管理套餐与额度'),
};

const permDesc: Record<string, string> = {
  'member:read': tr('查看成员列表与角色定义'),
  'member:write': tr('修改角色、停用或移除成员'),
  'invite:create': tr('发出与撤销邀请'),
  'role:write': tr('创建、编辑与删除自定义角色'),
  'usage:read': tr('查看成员与模型的用量合计，导出 CSV；看不到私人对话'),
  'audit:read': tr('查看团队审计日志，导出 CSV'),
  'org:write': tr('编辑团队资料、团队指令、功能与模型开关，管理共享资产'),
  'kb:manage': tr('新建、删除知识库并上传资料'),
  'space:manage': tr('维护他人的团队项目、助手与对话共享状态'),
  'billing:manage': tr('购买套餐与席位、使用兑换码、设置额度方式与成员上限'),
};

const lbl = 'text-xs text-[var(--lx-text-2)] flex flex-col gap-1';
const alertErr = (e: unknown) => showToast(e instanceof ApiError ? e.message : tr('操作失败'), 'err');

const pill = (ok: boolean, text: string) => (
  <span className={cx('inline-flex items-center px-2 py-0.5 rounded-full text-xs whitespace-nowrap', ok ? 'bg-[color-mix(in_srgb,var(--lx-success)_12%,transparent)] text-[var(--lx-success)]' : 'bg-[var(--lx-hover)] text-[var(--lx-text-3)]')}>{text}</span>
);

async function saveCsv(path: string, name: string) {
  try {
    const r = await apiRaw(path);
    const url = URL.createObjectURL(await r.blob());
    const a = document.createElement('a');
    a.href = url; a.download = name; a.click();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
  } catch (e) { alertErr(e); }
}

export function Console({ org, nav, onBack, onRefreshOrgs, onSwitchedOrg }: {
  org: OrgInfo;
  /** 从别处跳进来时要打开的页；对象变化时重新定位 */
  nav?: { tab: TeamTab; sub?: string };
  onBack: () => void;
  onRefreshOrgs?: () => Promise<void> | void;
  onSwitchedOrg?: (fallbackOrgId: string) => Promise<void> | void;
}) {
  const has = (p: string) => org.permissions.includes(p);
  const sz = { size: 16, strokeWidth: 1.7 };
  type Sub = { id: string; label: string };
  const subs = (list: [string, string, boolean][]): Sub[] => list.filter(s => s[2]).map(([id, label]) => ({ id, label }));
  const all: { id: TeamTab; label: string; icon: React.ReactNode; subs: Sub[]; hint?: string }[] = [
    { id: 'overview', label: tr('概览'), icon: <Building2 {...sz} />, subs: subs([['stats', tr('概况'), org.permissions.length > 0], ['profile', tr('资料与公告'), has('org:write')]]) },
    { id: 'members', label: tr('成员与席位'), icon: <Users {...sz} />, subs: subs([['list', tr('团队成员'), has('member:read')], ['invites', tr('邀请'), has('invite:create')], ['roles', tr('角色与权限'), has('member:read')]]) },
    { id: 'billing', label: tr('套餐与账单'), icon: <CreditCard {...sz} />, subs: subs([['plan', tr('套餐与账单'), billingOn() && (has('billing:manage') || has('usage:read') || nav?.tab === 'billing')]]) },
    { id: 'usage', label: tr('用量与额度'), icon: <Gauge {...sz} />, subs: subs([['quota', tr('额度'), has('usage:read')], ['analytics', tr('用量分析'), has('usage:read')]]) },
    { id: 'features', label: tr('功能'), icon: <SlidersHorizontal {...sz} />, subs: subs([['instructions', tr('团队指令'), has('org:write')], ['switches', tr('功能与模型'), has('org:write')], ['assets', tr('共享资产'), has('member:read') || has('org:write')]]) },
    { id: 'security', label: tr('安全与审计'), icon: <ShieldCheck {...sz} />, subs: subs([['audit', tr('审计日志'), has('audit:read')], ['policy', tr('策略'), has('org:write')], ['leave', org.isOwner ? tr('退出与解散') : tr('退出团队'), true]]) },
  ];
  const tabs = all.filter(t => t.subs.length);
  const [at, setAt] = useState<{ tab: TeamTab; sub?: string }>(nav ?? { tab: 'overview' });
  useEffect(() => { if (nav) setAt(nav); }, [nav]);
  const tab = tabs.find(t => t.id === at.tab) ?? tabs[0];
  const sub = tab.subs.find(s => s.id === at.sub)?.id ?? tab.subs[0].id;
  const jump = (t: TeamTab, s?: string) => setAt({ tab: t, sub: s });
  const key = `${tab.id}/${sub}`;

  return (
    <ConsoleShell
      title={tr('团队设置')}
      subtitle={`${org.name} · ${roleText(org.role)}`}
      groups={[{ id: 'team', label: '', items: tabs.map(({ id, label, icon }) => ({ id, label, icon })) }]}
      tab={tab.id}
      onTab={t => jump(t as TeamTab)}
      onBack={onBack}
    >
      {tab.subs.length > 1 && <Tabs label={tab.label} items={tab.subs} value={sub} onChange={s => jump(tab.id, s)} />}
      {org.plan?.locked && tab.id !== 'billing' && <LockedNotice canManage={has('billing:manage')} />}
      {key === 'overview/stats' && <OverviewTab onJump={jump} has={has} />}
      {key === 'overview/profile' && <ProfileForm onRefreshOrgs={onRefreshOrgs} />}
      {key === 'members/list' && <Members canWrite={has('member:write')} canInvite={has('invite:create')} isOwner={!!org.isOwner} onRefreshOrgs={onRefreshOrgs} />}
      {key === 'members/invites' && <Invites />}
      {key === 'members/roles' && <Roles canWrite={has('role:write')} />}
      {key === 'billing/plan' && <TeamBillingPage teamId={org.id} onChanged={() => void onRefreshOrgs?.()} />}
      {key === 'usage/quota' && <TeamQuotaPage />}
      {key === 'usage/analytics' && <UsageTab />}
      {key === 'features/instructions' && <InstructionsForm />}
      {key === 'features/switches' && <SwitchesForm />}
      {key === 'features/assets' && <ConsoleAssets canWrite={has('org:write')} />}
      {key === 'security/audit' && <AuditTab />}
      {key === 'security/policy' && <PolicyForm />}
      {key === 'security/leave' && <LeavePanel org={org} onRefreshOrgs={onRefreshOrgs} onSwitchedOrg={onSwitchedOrg} />}
    </ConsoleShell>
  );
}

// ---------- 概览 ----------

type OverviewResp = {
  org: {
    id: string; name: string; type: string; status: string; description: string; announcement: string; icon?: string;
    createdAt: string; isOwner: boolean;
    settings: OrgSettingsData;
  };
  stats: {
    membersTotal: number; membersActive: number; membersDisabled: number; pendingInvites: number;
    chatsTotal: number; requests30d: number; tokens30d: number; cost30dAmount: number;
    monthCostAmount: number; monthlyBudgetAmount: number; budgetPercent: number;
  };
  assets: { assistants: number; skills: number; mcp: number; plugins: number; total: number };
  daily: { date: string; requests: number; costAmount: number }[];
};

function fmtTokens(n: number) {
  if (n >= 1_000_000) return `${(n / 1_000_000).toFixed(2)}M`;
  if (n >= 1_000) return `${(n / 1_000).toFixed(1)}K`;
  return String(n);
}

function OverviewTab({ onJump, has }: { onJump: (tab: TeamTab, sub?: string) => void; has: (p: string) => boolean }) {
  const { data } = useData<OverviewResp>('/console/overview');
  const { data: b } = useApi<TeamBillingState>('/team/billing');
  if (!data) return <Card><div className="text-sm text-[var(--lx-text-2)] py-4">{tr('正在加载团队概览…')}</div></Card>;
  const { org, stats, assets, daily } = data;
  const maxReq = Math.max(1, ...daily.map(d => d.requests));
  const hasBudget = billingOn() && stats.monthlyBudgetAmount > 0;
  const pct = Math.min(1, Math.max(0, stats.budgetPercent));

  return (
    <div className="flex flex-col gap-4">
      <Card>
        <div className="flex flex-wrap items-center gap-4">
          <SpaceIcon name={org.name} icon={org.icon} size={48} />
          <div className="min-w-0 flex-1 basis-[220px]">
            <div className="flex items-center gap-2 min-w-0">
              <h2 className="text-lg font-semibold m-0 truncate">{org.name}</h2>
              {b && <PlanBadge plan={{ name: b.plan?.name ?? '', endsAt: b.period?.paidThrough ?? null, locked: b.locked, trial: b.period?.source === 'trial' }} />}
            </div>
            {org.description && <p className="text-sm text-[var(--lx-text-2)] mt-1 mb-0">{org.description}</p>}
            <div className="text-xs text-[var(--lx-text-3)] mt-1.5">{tr('创建于 {0}', day(org.createdAt))}</div>
          </div>
          {has('invite:create') && <Button onClick={() => onJump('members', 'invites')}><UserPlus size={15} />{tr('邀请成员')}</Button>}
        </div>
        {b && !b.billingDisabled && b.period && (
          <div className="mt-5 grid gap-x-8 gap-y-4 sm:grid-cols-2">
            <div>
              <div className="flex text-[13px] mb-1.5"><span className="flex-1 text-[var(--lx-text-2)]">{tr('席位')}</span><span className="lx-num">{b.seats.used} / {b.seats.total}</span></div>
              <Meter value={b.seats.total ? b.seats.used / b.seats.total : 0} label={tr('席位占用')} />
            </div>
            <div className="text-[13px]"><span className="text-[var(--lx-text-2)]">{tr('套餐到期')}</span><div className="mt-0.5 text-[15px]">{day(b.period.paidThrough)}<span className="ml-2 text-[13px] text-[var(--lx-text-2)]">{tr('还有 {0} 天', daysLeft(b.period.paidThrough))}</span></div></div>
          </div>
        )}
      </Card>

      <div className="grid grid-cols-2 lg:grid-cols-4 gap-3">
        <KpiCard label={tr('活跃成员')} value={String(stats.membersActive)} sub={tr('共 {0} 人 · 待用邀请 {1}', stats.membersTotal, stats.pendingInvites)} onClick={() => onJump('members')} />
        <KpiCard label={tr('近 30 天请求')} value={String(stats.requests30d)} sub={tr('Token {0} · 会话 {1}', fmtTokens(stats.tokens30d), stats.chatsTotal)} onClick={() => onJump('usage', 'analytics')} />
        {billingOn() && <KpiCard label={tr('本月用量')} value={money(stats.monthCostAmount)} sub={hasBudget ? tr('预警线 {0}（{1}%）', money(stats.monthlyBudgetAmount), Math.round(stats.budgetPercent * 100)) : tr('近 30 天 {0}', money(stats.cost30dAmount))} onClick={() => onJump('usage')} />}
        <KpiCard label={tr('共享资产')} value={String(assets.total)} sub={tr('插件 {0} · 助手 {1} · 技能 {2} · MCP {3}', assets.plugins, assets.assistants, assets.skills, assets.mcp)} onClick={() => onJump('features', 'assets')} />
      </div>

      {hasBudget && (
        <Card>
          <div className="flex items-center justify-between text-sm mb-2">
            <span className="font-medium flex items-center gap-1.5">
              {pct >= 0.8 && <AlertTriangle size={15} className="text-[var(--lx-warning)]" />}{tr('本月用量提醒')}</span>
            <span className="lx-num text-xs text-[var(--lx-text-2)]">{money(stats.monthCostAmount)} / {money(stats.monthlyBudgetAmount)}</span>
          </div>
          <Meter value={pct} label={tr('本月用量提醒')} />
          <div className="text-xs text-[var(--lx-text-3)] mt-2">{tr('超过预警线只会提醒，不会停用服务。')}</div>
        </Card>
      )}

      <Card>
        <div className="flex items-center justify-between mb-3">
          <div className="text-sm font-medium">{tr('近 7 天活跃趋势')}</div>
          <div className="text-xs text-[var(--lx-text-3)]">{tr('按请求次数')}</div>
        </div>
        <div className="grid grid-cols-7 gap-2 items-end h-28 pt-2">
          {daily.map(d => (
            <div key={d.date} className="flex flex-col items-center gap-1.5 h-full justify-end">
              <div className="text-[11px] text-[var(--lx-text-3)] lx-num">{d.requests || ''}</div>
              <div className="w-full max-w-[36px] flex-1 flex items-end">
                <div
                  className="w-full rounded-t-md bg-[var(--lx-accent)]"
                  style={{ height: `${Math.max(4, Math.round((d.requests / maxReq) * 100))}%`, opacity: d.requests === 0 ? 0.18 : 0.85 }}
                  title={tr('{0}: {1} 次请求', d.date, d.requests)}
                />
              </div>
              <div className="text-[11px] text-[var(--lx-text-2)] lx-num">{d.date.slice(5)}</div>
            </div>
          ))}
        </div>
      </Card>
      <PrivacyNote />
    </div>
  );
}

function KpiCard({ label, value, sub, onClick }: { label: string; value: string; sub: string; onClick?: () => void }) {
  const look = 'text-left p-4 rounded-xl bg-[var(--lx-surface)] border border-[var(--lx-border)] min-w-0';
  const body = (
    <>
      <div className="text-xs text-[var(--lx-text-2)]">{label}</div>
      <div className="text-2xl font-semibold mt-1 lx-num truncate">{value}</div>
      <div className="text-xs text-[var(--lx-text-3)] mt-1 truncate" title={sub}>{sub}</div>
    </>
  );
  return onClick
    ? <button type="button" onClick={onClick} className={cx(look, 'hover:border-[var(--lx-border-strong)] transition-[border-color,transform] duration-150 ease-[var(--lx-ease-out)] active:scale-[0.985]')}>{body}</button>
    : <div className={look}>{body}</div>;
}

// ---------- 成员 ----------

type MemberRow = {
  userId: string; email: string; displayName?: string; status: string;
  roleId: string; role: string; isOwner?: boolean; joinedAt: string; avatarUrl?: string | null;
};

function Members({ canWrite, canInvite, isOwner, onRefreshOrgs }: {
  canWrite: boolean; canInvite: boolean; isOwner: boolean; onRefreshOrgs?: () => Promise<void> | void;
}) {
  const me = useProfile();
  const [q, setQ] = useState('');
  const [status, setStatus] = useState<'all' | 'active' | 'disabled'>('all');
  const [inviting, setInviting] = useState(false);
  const qs = useMemo(() => {
    const p = new URLSearchParams();
    if (q.trim()) p.set('q', q.trim());
    if (status !== 'all') p.set('status', status);
    const s = p.toString();
    return s ? `/console/members?${s}` : '/console/members';
  }, [q, status]);
  const { data, reload } = useData<{ data: MemberRow[] }>(qs);
  const roles = useData<{ data: RoleRow[] }>('/console/roles');
  const bill = useApi<TeamBillingState>('/team/billing');
  const seats = bill.data?.seats;

  const act = async (fn: () => Promise<unknown>, okMsg?: string) => {
    try { await fn(); if (okMsg) showToast(okMsg); } catch (e) { alertErr(e); }
    reload(); void bill.reload();
  };
  const who = (m: MemberRow) => m.displayName || m.email;

  async function transferOwner(m: MemberRow) {
    if (!await confirmDialog({
      title: tr('移交团队所有者'),
      message: tr('把所有者身份移交给「{0}」？对方会接管套餐、席位与团队额度，你会变成管理员。', who(m)),
      confirmText: tr('确认移交'), danger: true,
    })) return;
    await act(async () => {
      await api('/console/org/transfer-owner', 'POST', { targetUserId: m.userId, demoteSelf: true, confirm: true });
      await onRefreshOrgs?.();
    }, tr('已移交团队所有者'));
  }

  async function changeRole(m: MemberRow, roleId: string) {
    const r = roles.data?.data.find(x => x.id === roleId);
    const toOwner = !!r?.builtin && r.name === '所有者';
    if ((toOwner || m.isOwner) && !await confirmDialog({
      title: tr('修改所有者'),
      message: toOwner ? tr('把「{0}」设为所有者？所有者可以管理套餐、移除成员和解散团队。', who(m)) : tr('把「{0}」从所有者改为“{1}”？', who(m), roleText(r?.name ?? '')),
      confirmText: tr('确认修改'), danger: true,
    })) return;
    await act(() => api(`/console/members/${m.userId}`, 'PATCH', { roleId, ...(toOwner || m.isOwner ? { confirm: true } : {}) }), tr('角色已更新'));
  }

  /** 所有者只能由所有者管理；自己的角色不能自己改 */
  const editable = (m: MemberRow) => canWrite && m.userId !== me?.id && (isOwner || !m.isOwner);
  const cols: Column<MemberRow>[] = [
    { title: tr('成员'), cell: m => (
      <span className="inline-flex items-center gap-2.5 min-w-0 max-w-full">
        <Avatar name={who(m)} src={m.avatarUrl} size={28} />
        <span className="min-w-0">
          <span className="font-medium text-sm flex items-center gap-1.5"><span className="truncate">{m.displayName || m.email.split('@')[0]}</span>{m.isOwner && <Crown size={13} className="shrink-0 text-[var(--lx-accent)]" aria-label={tr('所有者')} />}{m.userId === me?.id && <span className="shrink-0 text-xs font-normal text-[var(--lx-text-3)]">{tr('我')}</span>}</span>
          <span className="block text-xs text-[var(--lx-text-3)] truncate">{m.email}</span>
        </span>
      </span>
    ) },
    { title: tr('角色'), cell: m => (editable(m) ? (
      <select aria-label={tr('{0} 的角色', who(m))} className="max-w-full bg-transparent text-sm cursor-pointer rounded-md px-1.5 py-1 hover:bg-[var(--lx-hover)]" value={m.roleId} onChange={e => void changeRole(m, e.target.value)}>
        {roles.data?.data.filter(r => isOwner || r.name !== '所有者').map(r => <option key={r.id} value={r.id}>{roleText(r.name)}</option>)}
      </select>
    ) : roleText(m.role)) },
    { title: tr('状态'), cell: m => pill(m.status === 'active', m.status === 'active' ? tr('活跃') : tr('已停用')) },
    { title: tr('加入时间'), cell: m => day(m.joinedAt) },
  ];

  return (
    <div className="flex flex-col gap-4">
      {seats && !bill.data!.billingDisabled && !bill.data!.locked && (
        <Card>
          <div className="flex flex-wrap items-center gap-x-6 gap-y-3">
            <div className="flex-1 min-w-[200px]">
              <div className="flex text-sm mb-1.5"><span className="flex-1 font-medium">{tr('席位')}</span><span className="lx-num">{seats.used} / {seats.total}</span></div>
              <Meter value={seats.total ? seats.used / seats.total : 0} label={tr('席位占用')} />
              <div className="mt-1.5 text-xs text-[var(--lx-text-2)]">{tr('活跃成员占用席位；停用或移除后空出来。有 {0} 个邀请等待接受。', seats.pending)}</div>
            </div>
            {bill.data!.canManage && <Button onClick={() => openTeamSettings('billing')}>{tr('管理席位')}</Button>}
          </div>
        </Card>
      )}
      <div className="flex flex-wrap items-center gap-2">
        <div className="relative flex-1 min-w-[200px] max-w-sm">
          <Search size={15} className="absolute left-3 top-1/2 -translate-y-1/2 text-[var(--lx-text-3)]" />
          <input value={q} onChange={e => setQ(e.target.value)} placeholder={tr('搜索邮箱或昵称…')} aria-label={tr('搜索成员')} className={`${fieldCls} !pl-8 text-sm h-9`} />
        </div>
        <Segment label={tr('状态')} value={status} onChange={setStatus} options={[['all', tr('全部')], ['active', tr('活跃')], ['disabled', tr('已停用')]]} />
        {canInvite && <Button variant="primary" className="sm:ml-auto" onClick={() => setInviting(true)}><UserPlus size={15} />{tr('邀请成员')}</Button>}
      </div>
      <Card>
        {data && <RowList columns={cols} rows={data.data} rowKey={m => m.userId} empty={tr('没有符合条件的成员。')} actions={canWrite ? m => editable(m) && (
          <>
            {isOwner && !m.isOwner && m.status === 'active' && <Link onClick={() => transferOwner(m)}>{tr('移交所有者')}</Link>}
            <Link onClick={() => act(() => api(`/console/members/${m.userId}`, 'PATCH', { status: m.status === 'active' ? 'disabled' : 'active', ...(m.isOwner ? { confirm: true } : {}) }), m.status === 'active' ? tr('已停用成员') : tr('已启用成员'))}>
              {m.status === 'active' ? tr('停用') : tr('启用')}
            </Link>
            <Link className="!text-[var(--lx-danger)]" onClick={async () => {
              if (await confirmDialog({ title: tr('移除成员'), message: tr('把 {0} 移出团队？席位会立即空出来；对方在团队里的内容保留，但不再能访问，已发出的公开链接也会失效。', m.email), confirmText: tr('移除'), danger: true })) {
                await act(() => api(`/console/members/${m.userId}`, 'DELETE'), tr('成员已移出'));
              }
            }}>{tr('移除')}</Link>
          </>
        ) : undefined} />}
      </Card>
      {inviting && <InviteDialog onClose={() => setInviting(false)} onInvited={() => void bill.reload()} />}
    </div>
  );
}

// ---------- 角色与权限 ----------

type RoleRow = { id: string; name: string; permissions: string[]; builtin: boolean; memberCount?: number };

function PermPicker({ known, value, onChange }: { known: string[]; value: string[]; onChange: (v: string[]) => void }) {
  return (
    <div className="grid sm:grid-cols-2 gap-2">
      {known.map(p => (
        <label key={p} className="flex items-start gap-2 p-2.5 rounded-lg border border-[var(--lx-border)] hover:bg-[var(--lx-hover)] cursor-pointer transition-colors duration-100">
          <input type="checkbox" className="mt-0.5" checked={value.includes(p)} onChange={e => onChange(e.target.checked ? [...value, p] : value.filter(x => x !== p))} />
          <span className="min-w-0">
            <span className="block text-sm font-medium">{permLabel[p] ?? p}</span>
            {permDesc[p] && <span className="block text-xs text-[var(--lx-text-3)]">{permDesc[p]}</span>}
          </span>
        </label>
      ))}
    </div>
  );
}

function Roles({ canWrite }: { canWrite: boolean }) {
  const { data, reload } = useData<{ data: RoleRow[]; knownPermissions: string[] }>('/console/roles');
  const [editing, setEditing] = useState<RoleRow | 'new' | null>(null);
  return (
    <div className="flex flex-col gap-4">
      {canWrite && <div><Button variant="primary" onClick={() => setEditing('new')}><Plus size={15} />{tr('新建角色')}</Button></div>}
      <div className="grid gap-3 md:grid-cols-2">
        {data?.data.map(r => (
          <Card key={r.id}>
            <div className="flex items-center gap-2">
              <Shield size={16} className="shrink-0 text-[var(--lx-text-2)]" />
              <span className="font-medium text-[15px] truncate">{roleText(r.name)}</span>
              {r.builtin && <span className="shrink-0 text-[11px] px-1.5 py-0.5 rounded-md bg-[var(--lx-card)] text-[var(--lx-text-3)]">{tr('内置')}</span>}
              <span className="ml-auto shrink-0 text-[13px] text-[var(--lx-text-2)]">{tr('{0} 人', r.memberCount ?? 0)}</span>
            </div>
            <p className="m-0 mt-2.5 text-[13px] leading-relaxed text-[var(--lx-text-2)]">{r.permissions.length ? r.permissions.map(p => permLabel[p] ?? p).join(' · ') : tr('仅使用产品功能')}</p>
            {canWrite && !r.builtin && (
              <div className="mt-3">
                <Link onClick={() => setEditing(r)}>{tr('编辑')}</Link>
                <Link className="!text-[var(--lx-danger)]" onClick={async () => {
                  if ((r.memberCount ?? 0) > 0) { showToast(tr('当前仍有 {0} 位成员使用该角色，请先调整成员角色', r.memberCount), 'err'); return; }
                  if (await confirmDialog({ title: tr('删除角色'), message: tr('确定删除自定义角色「{0}」？', r.name), confirmText: tr('删除'), danger: true })) {
                    try { await api(`/console/roles/${r.id}`, 'DELETE'); showToast(tr('角色已删除')); reload(); } catch (x) { alertErr(x); }
                  }
                }}>{tr('删除')}</Link>
              </div>
            )}
          </Card>
        ))}
      </div>
      {editing && <RoleModal role={editing === 'new' ? null : editing} known={data?.knownPermissions ?? []} onClose={() => setEditing(null)} onSaved={() => { setEditing(null); reload(); }} />}
    </div>
  );
}

function RoleModal({ role, known, onClose, onSaved }: { role: RoleRow | null; known: string[]; onClose: () => void; onSaved: () => void }) {
  const [name, setName] = useState(role?.name ?? '');
  const [perms, setPerms] = useState<string[]>(role?.permissions ?? []);
  const [busy, setBusy] = useState(false);
  async function save(e: React.FormEvent) {
    e.preventDefault(); setBusy(true);
    try {
      await api(role ? `/console/roles/${role.id}` : '/console/roles', role ? 'PATCH' : 'POST', { name: name.trim(), permissions: perms });
      showToast(role ? tr('角色已更新') : tr('角色已创建')); onSaved();
    } catch (x) { alertErr(x); } finally { setBusy(false); }
  }
  return (
    <Modal title={role ? tr('编辑角色 · {0}', role.name) : tr('新建角色')} onClose={onClose}>
      <form onSubmit={save} className="flex flex-col gap-3.5">
        <label className={lbl}>{tr('角色名称')}<Input value={name} onChange={e => setName(e.target.value)} required maxLength={40} placeholder={tr('例如：财务')} /></label>
        <PermPicker known={known} value={perms} onChange={setPerms} />
        <p className="m-0 text-xs text-[var(--lx-text-2)]">{tr('只能授予你自己拥有的权限。')}</p>
        <div className="flex justify-end gap-2 pt-1">
          <Button onClick={onClose}>{tr('取消')}</Button>
          <Button variant="primary" type="submit" disabled={busy || !name.trim()}>{busy ? tr('保存中…') : tr('保存')}</Button>
        </div>
      </form>
    </Modal>
  );
}

// ---------- 邀请 ----------

type InviteRow = {
  id: string; email: string; role: string; expiresAt: string; usedAt?: string | null; declinedAt?: string | null; pending: boolean;
  maxUses: number; useCount: number; note: string; createdBy: string; createdAt: string;
};

const inviteStatus = (i: InviteRow) => (i.declinedAt ? 'declined' : i.pending ? 'active' : new Date(i.expiresAt) < new Date() ? 'expired' : 'exhausted');
const inviteText: Record<string, string> = { active: tr('等待接受'), declined: tr('已拒绝'), expired: tr('已过期'), exhausted: tr('已用完') };

function Invites() {
  const { data, reload } = useData<{ data: InviteRow[] }>('/console/invitations');
  const [filter, setFilter] = useState<'active' | 'all'>('active');
  const [inviting, setInviting] = useState(false);
  const rows = (data?.data ?? []).filter(i => filter === 'all' || i.pending);
  const act = async (fn: () => Promise<unknown>, ok: string) => { try { await fn(); showToast(ok); } catch (x) { alertErr(x); } reload(); };
  const cols: Column<InviteRow>[] = [
    { title: tr('对象'), cell: i => <span className="min-w-0"><span className="block font-medium break-all">{i.email || tr('邀请链接')}</span>{i.note && <span className="block text-xs text-[var(--lx-text-3)]">{i.note}</span>}</span> },
    { title: tr('角色'), cell: i => roleText(i.role) },
    { title: tr('已加入'), cell: i => <span className="lx-num">{i.useCount} / {i.maxUses === 0 ? '∞' : i.maxUses}</span> },
    { title: tr('状态'), cell: i => { const s = inviteStatus(i); return pill(s === 'active', s === 'exhausted' && i.email ? tr('已加入') : inviteText[s]); } },
    { title: tr('到期时间'), cell: i => day(i.expiresAt) },
    { title: tr('邀请人'), cell: i => <span className="text-xs text-[var(--lx-text-2)] break-all">{i.createdBy || '—'}</span> },
  ];
  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-center gap-2">
        <Segment label={tr('筛选')} value={filter} onChange={setFilter} options={[['active', tr('等待接受')], ['all', tr('全部')]]} />
        <Button variant="primary" className="ml-auto" onClick={() => setInviting(true)}><UserPlus size={15} />{tr('邀请成员')}</Button>
      </div>
      <Card>
        {data && <RowList columns={cols} rows={rows} rowKey={i => i.id} empty={filter === 'active' ? tr('没有等待接受的邀请。') : tr('还没有邀请过成员。')} actions={i => (
          <>
            {i.email && i.pending && <Link onClick={() => act(() => api(`/console/invitations/${i.id}/resend`, 'POST'), tr('已重新发送'))}>{tr('重新发送')}</Link>}
            {i.pending && <Link className="!text-[var(--lx-danger)]" onClick={async () => {
              if (await confirmDialog({ title: tr('撤销邀请'), message: tr('撤销后链接立即失效，已加入的成员不受影响。'), confirmText: tr('撤销'), danger: true })) await act(() => api(`/console/invitations/${i.id}`, 'DELETE'), tr('邀请已撤销'));
            }}>{tr('撤销')}</Link>}
          </>
        )} />}
      </Card>
      {inviting && <InviteDialog onClose={() => setInviting(false)} onInvited={reload} />}
    </div>
  );
}

// ---------- 用量分析 ----------

type UsageResp = {
  days: number;
  totals?: { requests: number; inputTokens: number; outputTokens: number; costAmount: number };
  daily?: { date: string; requests: number; costAmount: number }[];
  members: { email: string; requests: number; inputTokens: number; outputTokens: number; credits: number; costAmount?: number }[];
  models: { model: string; requests: number; credits: number; costAmount?: number }[];
};

function UsageTab() {
  const [days, setDays] = useState(30);
  const { data } = useData<UsageResp>(`/console/usage?days=${days}`);
  const paid = billingOn();
  const daily = data?.daily ?? [];
  const maxDaily = Math.max(1, ...daily.map(d => d.requests));
  const amt = (r: { costAmount?: number; credits: number }) => r.costAmount ?? r.credits ?? 0;
  const maxCost = Math.max(0.000001, ...(data?.members.map(amt) ?? []));
  const mCols: Column<UsageResp['members'][number]>[] = [
    { title: tr('成员'), cell: m => <span className="break-all">{m.email}</span> },
    { title: tr('请求'), cell: m => <span className="lx-num">{m.requests}</span> },
    { title: tr('输入'), cell: m => <span className="lx-num text-[var(--lx-text-2)]">{fmtTokens(m.inputTokens)}</span> },
    { title: tr('输出'), cell: m => <span className="lx-num text-[var(--lx-text-2)]">{fmtTokens(m.outputTokens)}</span> },
    ...(paid ? [{ title: tr('用量'), cell: (m: UsageResp['members'][number]) => (
      <span className="flex items-center gap-2 justify-end md:justify-start"><span className="lx-num md:w-20 shrink-0">{money(amt(m))}</span>
        <span className="max-md:hidden flex-1 min-w-[80px] h-1.5 rounded-full bg-[var(--lx-hover)] overflow-hidden"><span className="block h-full rounded-full bg-[var(--lx-accent)] origin-left" style={{ transform: `scaleX(${Math.max(0.02, Math.min(1, amt(m) / maxCost))})` }} /></span></span>
    ) }] : []),
  ];
  const dCols: Column<UsageResp['models'][number]>[] = [
    { title: tr('模型'), cell: m => <span className="font-mono text-xs break-all">{m.model}</span> },
    { title: tr('请求'), cell: m => <span className="lx-num">{m.requests}</span> },
    ...(paid ? [{ title: tr('用量'), cell: (m: UsageResp['models'][number]) => <span className="lx-num">{money(amt(m))}</span> }] : []),
  ];
  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap gap-2 items-center">
        <Segment label={tr('时间范围')} value={days} onChange={setDays} options={[[7, tr('近 7 天')], [30, tr('近 30 天')], [90, tr('近 90 天')]]} />
        <Button onClick={() => void saveCsv(`/console/usage?days=${days}&format=csv`, `team-usage-${days}d.csv`)} className="ml-auto"><Download size={14} />{tr('导出 CSV')}</Button>
      </div>
      <PrivacyNote />
      {data?.totals && (
        <div className="grid grid-cols-2 lg:grid-cols-4 gap-3">
          <KpiCard label={tr('请求')} value={String(data.totals.requests)} sub={tr('活跃成员 {0} 人', data.members.length)} />
          <KpiCard label={tr('输入 Tokens')} value={fmtTokens(data.totals.inputTokens)} sub={tr('提问与上下文')} />
          <KpiCard label={tr('输出 Tokens')} value={fmtTokens(data.totals.outputTokens)} sub={tr('模型回复与推理')} />
          {paid && <KpiCard label={tr('用量')} value={money(data.totals.costAmount)} sub={tr('按模型价格折算')} />}
        </div>
      )}
      {daily.length > 0 && (
        <Card>
          <div className="text-sm font-medium mb-3 flex items-center gap-1.5"><BarChart3 size={15} />{tr('每日请求')}</div>
          <div className="flex items-end gap-1 h-24">
            {daily.map(d => (
              <div key={d.date} className="flex-1 h-full flex items-end" title={tr('{0}: {1} 次请求', d.date, d.requests)}>
                <div className="w-full rounded-t-sm bg-[var(--lx-accent)]" style={{ height: `${Math.max(4, Math.round((d.requests / maxDaily) * 100))}%`, opacity: d.requests === 0 ? 0.16 : 0.85 }} />
              </div>
            ))}
          </div>
          <div className="flex justify-between text-[11px] text-[var(--lx-text-3)] mt-1.5 lx-num"><span>{daily[0]?.date}</span><span>{daily[daily.length - 1]?.date}</span></div>
        </Card>
      )}
      <Card><div className="text-sm font-medium mb-2">{tr('按成员')}</div>{data && <RowList columns={mCols} rows={data.members} rowKey={m => m.email} empty={tr('这段时间没有用量。')} />}</Card>
      <Card><div className="text-sm font-medium mb-2">{tr('按模型')}</div>{data && <RowList columns={dCols} rows={data.models} rowKey={m => m.model} empty={tr('这段时间没有用量。')} />}</Card>
    </div>
  );
}

// ---------- 审计日志 ----------

type AuditRow = { id: number; actor: string; action: string; targetType: string; targetId: string; ip?: string; detail?: unknown; createdAt: string };

function AuditTab() {
  const [f, setF] = useState({ actor: '', action: '', from: '', to: '' });
  const [applied, setApplied] = useState(f);
  const [rows, setRows] = useState<AuditRow[] | null>(null);
  const [more, setMore] = useState(false);
  const [show, setShow] = useState<AuditRow | null>(null);
  const query = (a: typeof f, extra = '') => `actor=${encodeURIComponent(a.actor)}&action=${encodeURIComponent(a.action)}&from=${a.from}&to=${a.to}${extra}`;
  const load = useCallback(async (a: typeof f, before?: number) => {
    try {
      const r = await api<{ data: AuditRow[]; hasMore?: boolean }>(`/console/audit?${query(a, `&limit=80${before ? `&before=${before}` : ''}`)}`);
      setRows(prev => (before ? [...(prev ?? []), ...r.data] : r.data));
      setMore(!!r.hasMore);
    } catch (e) { alertErr(e); }
  }, []);
  useEffect(() => { void load(applied); }, [applied, load]);
  const cols: Column<AuditRow>[] = [
    { title: tr('动作'), cell: a => <span className="font-medium" title={a.action}>{auditLabel(a.action) ?? a.action}</span> },
    { title: tr('操作者'), cell: a => <span className="break-all">{a.actor || '—'}</span> },
    { title: tr('时间'), cell: a => fmt(a.createdAt) },
    { title: 'IP', cell: a => <span className="text-xs text-[var(--lx-text-3)] font-mono">{a.ip || '—'}</span> },
  ];
  return (
    <Card>
      <form className="grid grid-cols-2 lg:flex lg:flex-wrap gap-3 items-end mb-4" onSubmit={e => { e.preventDefault(); setApplied({ ...f }); }}>
        <label className={cx(lbl, 'min-w-0')}>{tr('操作者邮箱')}<Input value={f.actor} onChange={e => setF({ ...f, actor: e.target.value })} /></label>
        <label className={cx(lbl, 'min-w-0')}>{tr('动作代码')}<Input value={f.action} onChange={e => setF({ ...f, action: e.target.value })} placeholder={tr('如 member. / org.')} /></label>
        <label className={cx(lbl, 'min-w-0')}>{tr('起')}<Input type="date" value={f.from} onChange={e => setF({ ...f, from: e.target.value })} /></label>
        <label className={cx(lbl, 'min-w-0')}>{tr('止')}<Input type="date" value={f.to} onChange={e => setF({ ...f, to: e.target.value })} /></label>
        <Button type="submit">{tr('筛选')}</Button>
        <Button onClick={() => void saveCsv(`/console/audit?format=csv&${query(applied)}`, 'team-audit.csv')}><Download size={14} />{tr('导出 CSV')}</Button>
      </form>
      {rows && <RowList columns={cols} rows={rows} rowKey={a => a.id} empty={tr('没有符合条件的审计记录。')} actions={a => <Link onClick={() => setShow(a)}>{tr('详情')}</Link>} />}
      {more && <div className="pt-3"><Button onClick={() => load(applied, rows?.[rows.length - 1]?.id)}>{tr('加载更多')}</Button></div>}
      {show && (
        <Modal title={auditLabel(show.action) ?? show.action} onClose={() => setShow(null)}>
          <div className="text-[13px] text-[var(--lx-text-2)] mb-2 break-all">{show.actor} · {fmt(show.createdAt)}<br />{show.targetType} {show.targetId}</div>
          <pre className="m-0 text-xs bg-[var(--lx-bg)] p-3 overflow-auto max-h-[50vh] font-mono rounded-lg border border-[var(--lx-border)]">{JSON.stringify(show.detail ?? {}, null, 2)}</pre>
        </Modal>
      )}
    </Card>
  );
}

// ---------- 资料、指令、功能开关、策略 ----------

type OrgSettingsData = { systemPrompt: string; allowMemberShare: boolean; monthlyBudgetAmount: number; defaultInviteRoleId: string; disabledFeatures?: string[]; disabledModels?: string[] };
type OrgDetail = { id: string; name: string; icon?: string; description: string; announcement: string; isOwner: boolean; settings: OrgSettingsData };

/** 每一页只提交自己改的字段，不会覆盖别的页同时改的内容 */
function useOrgForm(after?: () => Promise<void> | void) {
  const { data, reload } = useData<OrgDetail>('/console/org');
  const [saving, setSaving] = useState(false);
  const save = async (body: Record<string, unknown>) => {
    setSaving(true);
    try { await api('/console/org', 'PATCH', body); showToast(tr('已保存')); reload(); await after?.(); } catch (x) { alertErr(x); } finally { setSaving(false); }
  };
  return { data, saving, save };
}
const SaveBar = ({ saving }: { saving: boolean }) => <div className="flex justify-end mt-5"><Button variant="primary" type="submit" disabled={saving}>{saving ? tr('保存中…') : tr('保存')}</Button></div>;

function ProfileForm({ onRefreshOrgs }: { onRefreshOrgs?: () => Promise<void> | void }) {
  const { data, saving, save } = useOrgForm(onRefreshOrgs);
  const [f, setF] = useState({ name: '', icon: '', description: '', announcement: '' });
  useEffect(() => { if (data) setF({ name: data.name, icon: data.icon ?? '', description: data.description ?? '', announcement: data.announcement ?? '' }); }, [data]);
  if (!data) return null;
  return (
    <Card className="max-w-2xl">
      <form className="flex flex-col gap-4" onSubmit={e => { e.preventDefault(); void save({ name: f.name.trim(), icon: f.icon, description: f.description.trim(), announcement: f.announcement.trim() }); }}>
        <label className={lbl}>{tr('团队名称')}<Input value={f.name} onChange={e => setF({ ...f, name: e.target.value })} required maxLength={60} /></label>
        <div className={lbl}>{tr('图标')}<IconPicker name={f.name} value={f.icon} onChange={icon => setF({ ...f, icon })} /></div>
        <label className={lbl}>{tr('团队简介（显示在邀请和首页上）')}<textarea className={`${fieldCls} py-2 text-sm min-h-[68px]`} value={f.description} onChange={e => setF({ ...f, description: e.target.value })} maxLength={300} /></label>
        <label className={lbl}>{tr('团队公告（显示在页面顶部，留空不显示）')}<textarea className={`${fieldCls} py-2 text-sm min-h-[68px]`} value={f.announcement} onChange={e => setF({ ...f, announcement: e.target.value })} maxLength={600} /></label>
        <SaveBar saving={saving} />
      </form>
    </Card>
  );
}

function InstructionsForm() {
  const { data, saving, save } = useOrgForm();
  const [text, setText] = useState('');
  useEffect(() => { if (data) setText(data.settings.systemPrompt ?? ''); }, [data]);
  if (!data) return null;
  return (
    <Card className="max-w-2xl">
      <form onSubmit={e => { e.preventDefault(); void save({ settings: { systemPrompt: text.trim() } }); }}>
        <label className={lbl}>
          <span className="flex items-center"><span className="flex-1 text-sm font-medium text-[var(--lx-text)]">{tr('团队指令')}</span><span className="lx-num">{text.length} / 4000</span></span>
          <span className="text-[13px] mb-1">{tr('会加到团队里每个人的每次对话中，个人空间不受影响。')}</span>
          <textarea className={`${fieldCls} py-2 text-sm min-h-[200px]`} value={text} onChange={e => setText(e.target.value)} maxLength={4000} placeholder={tr('例如：回答用简体中文，先给结论再给理由；涉及客户资料时提醒脱敏。')} />
        </label>
        <SaveBar saving={saving} />
      </form>
    </Card>
  );
}

const TEAM_FEATURES = ['webSearch', 'research', 'sandbox', 'code', 'codeAgent', 'mcp', 'skills', 'transcribe', 'speech', 'artifactShare', 'memory', 'apiAccess', 'scheduledTasks', 'imageGen', 'videoGen', 'remoteControl', 'remoteWrite'];

function SwitchesForm() {
  const { data, saving, save } = useOrgForm();
  const { data: bill } = useApi<TeamBillingState>('/team/billing');
  const { data: ms } = useApi<{ data: { id: string; displayName: string; hybrid?: boolean }[] }>('/models?includeLocked=1');
  const [q, setQ] = useState('');
  if (!data) return null;
  const offF = data.settings.disabledFeatures ?? [], offM = data.settings.disabledModels ?? [];
  // 被团队关掉的模型不会出现在 /models 里，补回列表才能重新打开
  const list = [...(ms?.data ?? []).filter(m => !m.hybrid), ...offM.filter(id => !ms?.data.some(m => m.id === id)).map(id => ({ id, displayName: id }))].sort((a, b) => a.displayName.localeCompare(b.displayName));
  const k = q.trim().toLowerCase();
  const flip = (arr: string[], id: string, on: boolean) => (on ? arr.filter(x => x !== id) : [...arr, id]);
  const inPlan = (f: string) => !!bill?.billingDisabled || bill?.plan?.features?.[f] !== false;
  const row = (id: string, name: string, on: boolean, disabled: boolean, note: string, change: (v: boolean) => void) => (
    <li key={id} className="flex items-center gap-3 py-2.5">
      <span className="flex-1 min-w-0"><span className={cx('block text-sm truncate', disabled && 'text-[var(--lx-text-3)]')}>{name}</span>{note && <span className="block text-xs text-[var(--lx-text-3)] truncate">{note}</span>}</span>
      <Switch checked={on && !disabled} label={name} onChange={v => { if (!disabled && !saving) change(v); }} />
    </li>
  );
  return (
    <div className="grid gap-4 lg:grid-cols-2 items-start">
      <Card>
        <div className="text-sm font-medium">{tr('功能')}</div>
        <p className="m-0 mt-0.5 text-[13px] text-[var(--lx-text-2)]">{tr('关闭后，所有成员在这个团队里都不能使用，个人空间不受影响。')}</p>
        <ul className="list-none m-0 mt-2 p-0 divide-y divide-[var(--lx-border)]">
          {TEAM_FEATURES.map(f => row(f, featureName[f] ?? f, !offF.includes(f), !inPlan(f), inPlan(f) ? '' : tr('当前套餐不包含'), v => void save({ settings: { disabledFeatures: flip(offF, f, v) } })))}
        </ul>
      </Card>
      <Card>
        <div className="text-sm font-medium">{tr('模型')}</div>
        <p className="m-0 mt-0.5 text-[13px] text-[var(--lx-text-2)]">{tr('关闭的模型不会出现在成员的模型列表里。')}</p>
        {list.length > 10 && <input className={cx(fieldCls, 'mt-3 text-sm')} value={q} onChange={e => setQ(e.target.value)} placeholder={tr('搜索模型')} aria-label={tr('搜索模型')} />}
        <ul className="list-none m-0 mt-2 p-0 divide-y divide-[var(--lx-border)] max-h-[560px] overflow-y-auto">
          {list.filter(m => !k || `${m.displayName} ${m.id}`.toLowerCase().includes(k)).map(m => row(m.id, m.displayName, !offM.includes(m.id), false, m.displayName === m.id ? '' : m.id, v => void save({ settings: { disabledModels: flip(offM, m.id, v) } })))}
        </ul>
      </Card>
    </div>
  );
}

function PolicyForm() {
  const { data, saving, save } = useOrgForm();
  const roles = useData<{ data: RoleRow[] }>('/console/roles');
  const [f, setF] = useState({ share: true, role: '', budget: '' });
  useEffect(() => { if (data) setF({ share: data.settings.allowMemberShare !== false, role: data.settings.defaultInviteRoleId ?? '', budget: data.settings.monthlyBudgetAmount ? String(data.settings.monthlyBudgetAmount) : '' }); }, [data]);
  if (!data) return null;
  return (
    <Card className="max-w-2xl">
      <form className="flex flex-col gap-5" onSubmit={e => { e.preventDefault(); void save({ settings: { allowMemberShare: f.share, defaultInviteRoleId: f.role, monthlyBudgetAmount: Number(f.budget) || 0 } }); }}>
        <div className="flex items-center gap-4">
          <div className="flex-1"><div className="text-sm font-medium">{tr('允许普通成员共享助手')}</div><div className="text-[13px] text-[var(--lx-text-2)]">{tr('关闭后，只有能修改团队设置的人可以把助手共享给团队。')}</div></div>
          <Switch checked={f.share} onChange={v => setF({ ...f, share: v })} label={tr('允许普通成员共享助手')} />
        </div>
        <label className={lbl}>{tr('新成员的默认角色')}<select className={`${fieldCls} text-sm`} value={f.role} onChange={e => setF({ ...f, role: e.target.value })}>
          <option value="">{tr('成员')}</option>
          {roles.data?.data.filter(r => r.name !== '所有者' && r.name !== '成员').map(r => <option key={r.id} value={r.id}>{roleText(r.name)}</option>)}
        </select></label>
        {billingOn() && <label className={lbl}>{tr('本月用量预警线（留空不提醒，超过也不会停用）')}<Input type="number" min={0} step="any" value={f.budget} onChange={e => setF({ ...f, budget: e.target.value })} placeholder={tr('例如 500')} /></label>}
        <SaveBar saving={saving} />
      </form>
    </Card>
  );
}

// ---------- 退出与解散 ----------

function LeavePanel({ org, onRefreshOrgs, onSwitchedOrg }: { org: OrgInfo; onRefreshOrgs?: () => Promise<void> | void; onSwitchedOrg?: (fallbackOrgId: string) => Promise<void> | void }) {
  const { data: bill } = useApi<TeamBillingState>('/team/billing');
  const per = bill && !bill.billingDisabled ? bill.period : null;
  const paidLeft = per ? tr('当前套餐「{0}」有效期至 {1}，还剩 {2} 天，解散后不会自动退款。', bill?.plan?.name ?? '', day(per.paidThrough), daysLeft(per.paidThrough)) : '';
  const away = async (r: { fallbackOrgId?: string }) => { if (r.fallbackOrgId && onSwitchedOrg) await onSwitchedOrg(r.fallbackOrgId); else await onRefreshOrgs?.(); };

  async function leave() {
    if (!await confirmDialog({ title: tr('退出团队'), message: tr('退出「{0}」？之后你不能再访问团队里的对话和共享内容，席位会空出来。', org.name), confirmText: tr('退出团队'), danger: true })) return;
    try { const r = await api<{ fallbackOrgId?: string }>(`/orgs/${org.id}/leave`, 'POST'); showToast(tr('已退出团队')); await away(r); } catch (x) { alertErr(x); }
  }
  async function dissolve() {
    const typed = await promptDialog({
      title: tr('解散团队'),
      message: tr('会永久删除「{0}」的全部对话、项目、文件、知识库与共享资产，无法恢复。', org.name) + paidLeft + tr('请输入团队名称确认：'),
      placeholder: org.name, confirmText: tr('永久解散'),
    });
    if (typed === null) return;
    if (typed.trim() !== org.name) { showToast(tr('输入的团队名称不一致'), 'err'); return; }
    try { const r = await api<{ fallbackOrgId?: string }>('/console/org', 'DELETE', { confirmName: typed.trim() }); showToast(tr('团队已解散')); await away(r); } catch (x) { alertErr(x); }
  }
  const row = (title: string, hint: string, button: string, onClick: () => void) => (
    <div className="flex flex-wrap items-center gap-3">
      <div className="flex-1 min-w-[220px]"><div className="text-sm font-medium">{title}</div><div className="text-[13px] text-[var(--lx-text-2)]">{hint}</div></div>
      <Button variant="danger" onClick={onClick}>{button}</Button>
    </div>
  );
  return (
    <Card className="max-w-2xl">
      <div className="flex flex-col gap-5">
        {row(tr('退出这个团队'), org.isOwner ? tr('你是所有者：如果没有其他所有者，请先在“成员”里移交。') : tr('退出后会回到个人空间。'), tr('退出团队'), leave)}
        {org.isOwner && <div className="pt-5 border-t border-[var(--lx-border)]">{row(tr('解散团队'), tr('永久删除团队的全部内容，不能撤销。') + paidLeft, tr('解散团队'), dissolve)}</div>}
      </div>
    </Card>
  );
}
