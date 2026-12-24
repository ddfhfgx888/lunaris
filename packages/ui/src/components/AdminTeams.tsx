// 平台控制台 → 组织团队：团队列表、套餐与席位的发放、团队额度，以及新团队的默认设置。
// 套餐表单里的“团队套餐”分区和团队兑换码的字段也放在这里，AdminPlans.tsx / Admin.tsx 只各引用一处。
import { tr } from '../i18n';
import { useEffect, useState, type ReactNode } from 'react';
import { Plus, Settings2 } from 'lucide-react';
import { api } from '../lib/api';
import { showToast } from '../lib/copy';
import { promptDialog } from '../lib/dialogs';
import { currencySymbol, money } from '../lib/money';
import { roleText } from '../lib/roles';
import { cents, daysLeft, PERIOD_SOURCE, type TeamBillingState, type TeamPlan } from '../lib/team';
import {
  Banner, confirmAction, count, DangerButton, DangerRow, DangerZone, DataTable, Field, FieldGrid, FilterSelect, FormSection, KeyValue, Loaded, Meter, Money,
  NumberInput, PageActions, runAction, Section, Select, Sheet, SheetSection, StatusBadge, SwitchRow, Tag, TextInput, TextLink, Toolbar, useData, useDebounced, When, type Column,
} from './AdminUi';
import { Button } from './Button';
import { SpaceIcon } from './TeamUi';

type TeamRow = {
  id: string; name: string; icon: string; status: string; createdAt: string; members: number; ownerEmail: string;
  plan: string; planSource: string; seats: number; planActive: boolean; planEndsAt: string | null; cost30dAmount: number; creditAmount: number;
};
type TeamDetail = {
  id: string; name: string; status: string; createdAt: string; chats: number; requests30d: number; cost30dAmount: number; team: TeamBillingState;
  members: { userId: string; email: string; userStatus: string; role: string; status: string; joinedAt: string }[];
};
type AdminPlan = TeamPlan & { audience?: string };
type PlatformSettings = {
  org_creation?: { enabled?: boolean; maxPerUser?: number }; billing?: { disabled?: boolean };
  team?: { embedModel?: string; trialDays?: number; trialSeats?: number };
};

const PAGE = 25;
const int = (v: string) => Math.max(0, Math.floor(Number(v) || 0));
export const isTeamPlan = (p: { audience?: string }) => p.audience === 'team';

/** 套餐状态：未开通、即将到期、生效中 */
function PlanState({ live, ends }: { live: boolean; ends?: string | null }) {
  if (!live) return <StatusBadge>{ends ? tr('已到期') : tr('未开通')}</StatusBadge>;
  const left = daysLeft(ends);
  return left <= 7 ? <StatusBadge tone="warning">{tr('{0} 天后到期', left)}</StatusBadge> : <StatusBadge tone="success">{tr('生效中')}</StatusBadge>;
}

// ---------------------------------------------------------------- 列表

export function TeamsAdmin() {
  const settings = useData<PlatformSettings>('/platform/settings');
  const billing = !settings.data?.billing?.disabled;
  const [q, setQ] = useState('');
  const [state, setState] = useState('');
  const [page, setPage] = useState(0);
  const find = useDebounced(q.trim());
  const { data, err, loading, reload } = useData<{ data: TeamRow[] }>(`/platform/orgs?q=${encodeURIComponent(find)}&state=${state}`);
  const [open, setOpen] = useState<{ id: string; name: string } | null>(null);
  const [panel, setPanel] = useState<'' | 'create' | 'defaults'>('');
  useEffect(() => setPage(0), [find, state]);
  const all = data?.data;
  const last = all ? Math.max(0, Math.ceil(all.length / PAGE) - 1) : 0;
  const at = Math.min(page, last);

  const columns: Column<TeamRow>[] = [
    {
      key: 'name', header: tr('团队'), mobile: 'title', cell: o => (
        <span className="flex items-center gap-2.5 min-w-0 max-w-[260px]">
          <SpaceIcon name={o.name} icon={o.icon} size={28} />
          <span className="min-w-0"><span className="block truncate">{o.name}</span><span className="block truncate text-xs font-normal text-[var(--lx-text-2)]">{o.ownerEmail || tr('没有所有者')}</span></span>
        </span>
      ),
    },
    { key: 'status', header: tr('状态'), mobile: 'badge', cell: o => (o.status === 'suspended' ? <StatusBadge tone="danger">{tr('已暂停')}</StatusBadge> : billing ? <PlanState live={o.planActive} ends={o.planEndsAt} /> : <StatusBadge tone="success">{tr('正常')}</StatusBadge>) },
    ...(billing ? [
      { key: 'plan', header: tr('套餐'), cell: o => (o.planActive ? <span className="inline-flex items-center gap-2">{o.plan}<Tag>{PERIOD_SOURCE[o.planSource] ?? o.planSource}</Tag></span> : '—') },
      { key: 'seats', header: tr('席位'), cell: o => (o.planActive ? <Meter label={tr('团队成员')} used={o.members} limit={o.seats} format={count} /> : tr('{0} 名成员', count(o.members))) },
      { key: 'ends', header: tr('到期时间'), cell: o => <When at={o.planEndsAt} dateOnly /> },
      { key: 'credit', header: tr('团队额度'), align: 'right', hideBelow: 'xl', cell: o => <Money v={o.creditAmount} /> },
    ] satisfies Column<TeamRow>[] : [{ key: 'members', header: tr('成员数'), align: 'right', cell: o => count(o.members) } satisfies Column<TeamRow>]),
    { key: 'cost', header: tr('30 天消耗'), align: 'right', cell: o => <Money v={o.cost30dAmount} /> },
    { key: 'created', header: tr('创建时间'), hideBelow: '2xl', mobile: 'hide', cell: o => <When at={o.createdAt} dateOnly /> },
  ];

  return (
    <>
      <PageActions>
        <Button onClick={() => setPanel('defaults')}><Settings2 size={15} />{tr('默认设置')}</Button>
        <Button variant="primary" onClick={() => setPanel('create')}><Plus size={15} />{tr('新建团队')}</Button>
      </PageActions>
      {!billing && <Banner title={tr('计费已关闭')}>{tr('所有团队功能直接可用，不区分套餐与席位。')}</Banner>}
      <Section flush>
        <Toolbar search={{ value: q, onChange: setQ, placeholder: tr('搜索团队名称或所有者邮箱') }}
          onReset={q || state ? () => { setQ(''); setState(''); } : undefined}
          summary={all && tr('共 {0} 个团队', count(all.length))}>
          {billing && <FilterSelect label={tr('套餐')} value={state} onChange={setState} options={[['', tr('全部')], ['active', tr('生效中')], ['expired', tr('未开通或已到期')]]} />}
        </Toolbar>
        <DataTable label={tr('团队列表')} columns={columns} rows={all?.slice(at * PAGE, (at + 1) * PAGE)} rowKey={o => o.id} loading={loading} error={err} onRetry={reload}
          onRowClick={o => setOpen({ id: o.id, name: o.name })} paging={{ page: at, pageSize: PAGE, total: all?.length ?? 0, onPage: setPage }}
          empty={find || state ? { title: tr('没有符合条件的团队') } : { title: tr('还没有团队'), hint: tr('用户可以自己创建团队，你也可以在这里替他们创建。'), action: <Button size="sm" onClick={() => setPanel('create')}>{tr('新建团队')}</Button> }} />
      </Section>
      {open && <TeamSheet key={open.id} id={open.id} name={open.name} onClose={() => setOpen(null)} onChanged={reload} />}
      {panel === 'create' && <CreateTeam onClose={() => setPanel('')} onDone={(id, name) => { setPanel(''); reload(); setOpen({ id, name }); }} />}
      {panel === 'defaults' && <TeamDefaults settings={settings.data} billing={billing} onClose={() => setPanel('')} onSaved={() => { setPanel(''); settings.reload(); }} />}
    </>
  );
}

function CreateTeam({ onClose, onDone }: { onClose: () => void; onDone: (id: string, name: string) => void }) {
  const [f, setF] = useState({ name: '', ownerEmail: '' });
  const [busy, setBusy] = useState(false);
  async function save() {
    if (busy) return;
    setBusy(true);
    let id = '';
    const ok = await runAction(async () => { id = (await api<{ id: string }>('/platform/orgs', 'POST', { name: f.name.trim(), ownerEmail: f.ownerEmail.trim() })).id; }, tr('团队已创建'));
    setBusy(false);
    if (ok) onDone(id, f.name.trim());
  }
  return (
    <Sheet title={tr('新建团队')} onClose={onClose} dirty={!busy && !!(f.name || f.ownerEmail)} onSubmit={() => void save()}
      footer={<><Button onClick={onClose}>{tr('取消')}</Button><Button type="submit" variant="primary" disabled={busy || !f.name.trim() || !f.ownerEmail.trim()}>{busy ? tr('正在创建…') : tr('创建')}</Button></>}>
      <Field label={tr('团队名称')} required><TextInput value={f.name} maxLength={60} required onChange={e => setF({ ...f, name: e.target.value })} /></Field>
      <Field label={tr('所有者邮箱')} required help={tr('必须是已经注册的用户。所有者可以邀请成员、管理套餐与席位。')}><TextInput type="email" value={f.ownerEmail} required onChange={e => setF({ ...f, ownerEmail: e.target.value })} /></Field>
    </Sheet>
  );
}

function TeamDefaults({ settings, billing, onClose, onSaved }: { settings: PlatformSettings | null; billing: boolean; onClose: () => void; onSaved: () => void }) {
  const oc = settings?.org_creation, t = settings?.team;
  const init = { create: oc?.enabled !== false, max: String(oc?.maxPerUser ?? 5), days: String(t?.trialDays ?? 0), seats: String(t?.trialSeats || 5), embed: t?.embedModel ?? '' };
  const [base] = useState(init);
  const [f, setF] = useState(init);
  const [busy, setBusy] = useState(false);
  const models = useData<{ data: { slug: string; displayName: string; enabled: boolean; capabilities: string[] }[] }>('/platform/models');
  const embeds = (models.data?.data ?? []).filter(m => m.enabled && m.capabilities.includes('embedding'));
  const dirty = JSON.stringify(f) !== JSON.stringify(base);
  async function save() {
    if (busy) return;
    setBusy(true);
    const ok = await runAction(async () => {
      await api('/platform/settings/team', 'PUT', { embedModel: f.embed, trialDays: int(f.days), trialSeats: int(f.seats) || 5 });
      await api('/platform/settings/org_creation', 'PUT', { enabled: f.create, maxPerUser: int(f.max) || 5 });
    }, tr('已保存'));
    setBusy(false);
    if (ok) onSaved();
  }
  return (
    <Sheet title={tr('团队默认设置')} onClose={onClose} dirty={dirty && !busy} onSubmit={() => void save()}
      footer={<><Button onClick={onClose}>{tr('取消')}</Button><Button type="submit" variant="primary" disabled={busy || !dirty}>{busy ? tr('正在保存…') : tr('保存')}</Button></>}>
      <SheetSection title={tr('创建团队')}>
        <div className="flex flex-col gap-4">
          <SwitchRow label={tr('允许用户自己创建团队')} help={tr('关闭后，只有平台管理员可以创建。')} checked={f.create} onChange={v => setF({ ...f, create: v })} />
          {f.create && <Field label={tr('每个用户最多创建')}><NumberInput min={1} max={100} required value={f.max} unit={tr('个')} onChange={e => setF({ ...f, max: e.target.value })} /></Field>}
        </div>
      </SheetSection>
      {billing && (
        <SheetSection title={tr('新团队试用')}>
          <p className="text-xs text-[var(--lx-text-2)] -mt-1.5 mb-3">{tr('只影响之后新建的团队，已有团队不变。')}</p>
          <FieldGrid>
            <Field label={tr('试用时长')} help={tr('0 表示不提供试用。每个用户只有一次。')}><NumberInput min={0} max={365} required value={f.days} unit={tr('天')} onChange={e => setF({ ...f, days: e.target.value })} /></Field>
            <Field label={tr('试用席位')}><NumberInput min={1} max={1000} required disabled={!int(f.days)} value={f.seats} unit={tr('席')} onChange={e => setF({ ...f, seats: e.target.value })} /></Field>
          </FieldGrid>
        </SheetSection>
      )}
      <SheetSection title={tr('知识库')}>
        <Field label={tr('向量模型')} help={embeds.length || !models.data ? tr('这一项对所有知识库生效。更换后，已有资料需要重新处理才能检索。') : tr('还没有启用向量模型，知识库暂时不能上传资料。请先在“渠道与模型”里添加。')}>
          <Select value={f.embed} onChange={e => setF({ ...f, embed: e.target.value })}
            options={[['', tr('自动选择')], ...(f.embed && !embeds.some(m => m.slug === f.embed) ? [[f.embed, f.embed] as const] : []), ...embeds.map(m => [m.slug, m.displayName] as const)]} />
        </Field>
      </SheetSection>
    </Sheet>
  );
}

// ---------------------------------------------------------------- 详情

type Edit = '' | 'plan' | 'seats' | 'credit';

function TeamSheet({ id, name, onClose, onChanged }: { id: string; name: string; onClose: () => void; onChanged: () => void }) {
  const state = useData<TeamDetail>(`/platform/orgs/${id}`);
  const d = state.data;
  const [edit, setEdit] = useState<Edit>('');
  const done = () => { setEdit(''); state.reload(); onChanged(); };
  const act = async (fn: () => Promise<unknown>, ok?: string) => { if (await runAction(fn, ok)) done(); };
  const suspended = d?.status === 'suspended';
  return (
    <Sheet title={d?.name ?? name} size="lg" onClose={onClose} dirty={edit !== ''} subtitle={d && <>{tr('创建于')} <When at={d.createdAt} dateOnly /></>}
      badge={d && (suspended ? <StatusBadge tone="danger">{tr('已暂停')}</StatusBadge> : d.team.billingDisabled ? undefined : <PlanState live={!d.team.locked} ends={d.team.period?.paidThrough ?? d.team.periods?.[0]?.endsAt} />)}>
      <Loaded state={state} lines={8}>{d => <TeamBody d={d} edit={edit} setEdit={setEdit} done={done} act={act} onGone={() => { setEdit(''); onChanged(); onClose(); }} />}</Loaded>
    </Sheet>
  );
}

function TeamBody({ d, edit, setEdit, done, act, onGone }: { d: TeamDetail; edit: Edit; setEdit: (e: Edit) => void; done: () => void; act: (fn: () => Promise<unknown>, ok?: string) => Promise<void>; onGone: () => void }) {
  const b = d.team, suspended = d.status === 'suspended', now = Date.now();
  const shown = (b.periods ?? []).slice(0, 8);
  const left = daysLeft(b.period?.paidThrough);
  const remaining = !b.billingDisabled && left > 0 ? [tr('团队套餐还剩 {0} 天，不会自动退款', left)] : [];
  const url = `/platform/orgs/${d.id}`;
  async function rename() {
    const n = (await promptDialog({ title: tr('新的团队名称'), defaultValue: d.name }))?.trim();
    if (n && n !== d.name) await act(() => api(url, 'PATCH', { name: n }), tr('已保存'));
  }
  async function suspend() {
    if (await confirmAction({ action: tr('暂停团队'), target: d.name, effects: [tr('成员会立即失去这个团队空间的访问权限'), tr('数据保留，随时可以恢复'), ...remaining] })) await act(() => api(url, 'PATCH', { status: 'suspended' }), tr('已暂停'));
  }
  async function remove() {
    const typed = await promptDialog({ title: tr('永久删除团队'), message: [tr('永久删除「{0}」及其全部对话、项目、知识库与文件，无法恢复。', d.name), ...remaining, tr('请输入团队名称确认：')].join('\n'), placeholder: d.name, confirmText: tr('永久删除') });
    if (typed == null) return;
    if (typed.trim() !== d.name) { showToast(tr('团队名称不一致'), 'err'); return; }
    if (await runAction(() => api(url, 'DELETE'), tr('已删除'))) onGone();
  }
  async function cancel(p: NonNullable<TeamBillingState['periods']>[number]) {
    const live = new Date(p.startsAt).getTime() <= now;
    if (await confirmAction({ action: tr('撤销这段套餐'), target: tr('{0} · {1} · {2} 席', d.name, p.plan ?? '', p.seats), effects: live ? [tr('套餐会立即结束；没有其他生效的时段时，团队变为只能查看'), tr('团队内容不会删除')] : [tr('这段时间还没有开始，撤销后不再生效')] }))
      await act(() => api(`${url}/team-plan/${p.id}`, 'DELETE'), tr('已撤销'));
  }
  return (
    <>
      <SheetSection title={tr('概况')} actions={<TextLink onClick={() => void rename()}>{tr('改名')}</TextLink>}>
        <KeyValue cols={2} items={[
          [tr('在用成员'), count(b.seats.used)],
          [tr('待接受的邀请'), count(b.seats.pending)],
          [tr('对话数'), count(d.chats)],
          [tr('30 天请求'), count(d.requests30d)],
          [tr('30 天消耗'), <Money key="c" v={d.cost30dAmount} />],
          !b.billingDisabled && [tr('额度方式'), b.quotaMode === 'shared' ? tr('全队共用') : tr('每人一份')],
        ]} />
      </SheetSection>

      {!b.billingDisabled && (
        <SheetSection title={tr('套餐与席位')} actions={edit === '' && <div className="flex items-center gap-2">
          {b.period && <Button size="sm" onClick={() => setEdit('seats')}>{tr('调整席位')}</Button>}
          <Button size="sm" variant="primary" onClick={() => setEdit('plan')}>{b.period ? tr('延长') : tr('开通套餐')}</Button>
        </div>}>
          <div className="flex flex-col gap-4">
            {edit === 'plan' && <GrantForm d={d} onCancel={() => setEdit('')} onDone={done} />}
            {edit === 'seats' && <SeatsForm d={d} onCancel={() => setEdit('')} onDone={done} />}
            {b.period
              ? <>
                  <Meter label={tr('已用席位')} used={b.seats.used} limit={b.seats.total} format={count} />
                  <KeyValue items={[
                    [tr('当前套餐'), b.plan?.name ?? '—'],
                    [tr('有效期至'), <When key="e" at={b.period.paidThrough} />],
                    b.nextSeats != null && b.nextSeats !== b.seats.total && [tr('下个周期的席位'), count(b.nextSeats)],
                  ]} />
                </>
              : <Banner tone="neutral" title={tr('团队套餐未生效')}>{tr('成员可以查看已有内容，不能新建、共享、上传或邀请。')}</Banner>}
            {shown.length > 0 && (
              <ul className="flex flex-col text-[13px]" aria-label={tr('套餐记录')}>
                {shown.map(p => {
                  const over = !!p.canceledAt || new Date(p.endsAt).getTime() <= now, live = !over && new Date(p.startsAt).getTime() <= now;
                  return (
                    <li key={p.id} className="flex flex-wrap items-center gap-x-3 gap-y-1 py-2 border-b border-[var(--lx-border)] last:border-b-0">
                      <span className="flex-1 min-w-[180px]">
                        <span className={over ? 'text-[var(--lx-text-2)]' : ''}>{p.plan} · {tr('{0} 席', p.seats)}</span>
                        <span className="block text-xs text-[var(--lx-text-2)]"><When at={p.startsAt} dateOnly /> – <When at={p.endsAt} dateOnly />{p.note && ` · ${p.note}`}</span>
                      </span>
                      <Tag>{PERIOD_SOURCE[p.source] ?? p.source}</Tag>
                      <StatusBadge tone={live ? 'success' : over ? 'neutral' : 'info'}>{p.canceledAt ? tr('已撤销') : over ? tr('已结束') : live ? tr('生效中') : tr('未开始')}</StatusBadge>
                      {!over && (p.source === 'order'
                        ? <span className="text-xs text-[var(--lx-text-2)]">{tr('请在订单里退款')}</span>
                        : <TextLink danger onClick={() => void cancel(p)}>{tr('撤销')}</TextLink>)}
                    </li>
                  );
                })}
              </ul>
            )}
          </div>
        </SheetSection>
      )}

      {!b.billingDisabled && (
        <SheetSection title={tr('团队额度')} actions={edit === '' && <Button size="sm" onClick={() => setEdit('credit')}>{tr('调整')}</Button>}>
          <div className="flex flex-col gap-4">
            {edit === 'credit' && <CreditForm d={d} onCancel={() => setEdit('')} onDone={done} />}
            <KeyValue items={[
              [tr('余额'), <Money key="b" v={b.creditAmount} />],
              [tr('本月已用'), <Money key="m" v={b.creditUsedMonthAmount} />],
              [tr('套餐用完后使用团队额度'), b.extraEnabled ? tr('已开启') : tr('未开启')],
            ]} />
          </div>
        </SheetSection>
      )}

      <SheetSection title={tr('团队成员')}>
        <ul className="flex flex-col text-[13px]" aria-label={tr('团队成员')}>
          {d.members.map(m => (
            <li key={m.userId} className="flex flex-wrap items-center gap-x-3 gap-y-0.5 py-2 border-b border-[var(--lx-border)] last:border-b-0">
              <span className="flex-1 min-w-[160px] break-all">{m.email}</span>
              <span className="text-[var(--lx-text-2)]">{roleText(m.role)}</span>
              <StatusBadge tone={m.userStatus !== 'active' ? 'danger' : m.status === 'active' ? 'success' : 'neutral'}>
                {m.userStatus === 'pending' ? tr('账号待审核') : m.userStatus !== 'active' ? tr('账号已停用') : m.status === 'active' ? tr('活跃') : tr('已停用')}
              </StatusBadge>
            </li>
          ))}
        </ul>
      </SheetSection>

      <DangerZone>
        {suspended
          ? <DangerRow title={tr('恢复团队')} help={tr('成员重新获得访问权限。')} action={<Button size="sm" onClick={() => void act(() => api(url, 'PATCH', { status: 'active' }), tr('已恢复'))}>{tr('恢复')}</Button>} />
          : <DangerRow title={tr('暂停团队')} help={tr('成员暂时不能进入这个团队空间，数据保留。')} action={<DangerButton onClick={() => void suspend()}>{tr('暂停')}</DangerButton>} />}
        <DangerRow title={tr('永久删除团队')} help={tr('删除全部对话、项目、知识库与文件，无法恢复。')} action={<DangerButton onClick={() => void remove()}>{tr('删除')}</DangerButton>} />
      </DangerZone>
    </>
  );
}

/** 抽屉里就地展开的小表单 */
function InlineForm({ busy, disabled, submit, onCancel, onSubmit, children }: { busy: boolean; disabled?: boolean; submit: string; onCancel: () => void; onSubmit: () => void; children: ReactNode }) {
  return (
    <form className="flex flex-col gap-4 p-4 rounded-xl border border-[var(--lx-border-strong)]" onSubmit={e => { e.preventDefault(); if (!busy) onSubmit(); }}>
      {children}
      <div className="flex justify-end gap-2"><Button size="sm" onClick={onCancel} disabled={busy}>{tr('取消')}</Button><Button size="sm" variant="primary" type="submit" disabled={busy || disabled}>{busy ? tr('正在保存…') : submit}</Button></div>
    </form>
  );
}
type FormProps = { d: TeamDetail; onCancel: () => void; onDone: () => void };
function useSubmit(onDone: () => void) {
  const [busy, setBusy] = useState(false);
  return { busy, run: async (fn: () => Promise<unknown>, ok: string) => { setBusy(true); const r = await runAction(fn, ok); setBusy(false); if (r) onDone(); } };
}

function GrantForm({ d, onCancel, onDone }: FormProps) {
  const b = d.team;
  const res = useData<{ data: AdminPlan[] }>('/platform/plans');
  const plans = (res.data?.data ?? []).filter(isTeamPlan);
  const [f, setF] = useState({ planId: b.plan?.id ?? '', seats: String(b.seats.total || ''), days: '30', note: '' });
  const plan = plans.find(p => p.id === f.planId) ?? plans[0];
  const min = Math.max(plan?.seatMin ?? 1, b.seats.used);
  const seats = f.seats || String(min);
  const { busy, run } = useSubmit(onDone);
  const start = b.period ? new Date(b.period.paidThrough) : new Date();
  const end = new Date(start.getTime() + int(f.days) * 86_400_000).toISOString();
  if (res.data && !plan) return <Banner tone="warning" title={tr('还没有团队套餐')}>{tr('请先在“套餐配置”里新建一个团队套餐。')}</Banner>;
  return (
    <InlineForm busy={busy} disabled={!plan} submit={b.period ? tr('延长') : tr('开通')} onCancel={onCancel}
      onSubmit={() => void run(() => api(`/platform/orgs/${d.id}/team-plan`, 'POST', { planId: plan?.id, seats: int(seats), days: int(f.days), note: f.note.trim() }), b.period ? tr('已延长') : tr('已开通'))}>
      <FieldGrid>
        <Field label={tr('套餐')}><Select value={plan?.id ?? ''} onChange={e => setF({ ...f, planId: e.target.value })} options={plans.map(p => [p.id, p.name] as const)} /></Field>
        <Field label={tr('席位')} help={plan && tr('可选 {0}–{1} 席，团队现有 {2} 名成员', plan.seatMin, plan.seatMax, b.seats.used)}><NumberInput required min={min} max={plan?.seatMax} value={seats} unit={tr('席')} onChange={e => setF({ ...f, seats: e.target.value })} /></Field>
        <Field label={tr('时长')} help={int(f.days) > 0 && <>{b.period ? tr('接在现有套餐之后，有效期至') : tr('有效期至')} <When at={end} dateOnly /></>}><NumberInput required min={1} max={3650} value={f.days} unit={tr('天')} onChange={e => setF({ ...f, days: e.target.value })} /></Field>
        <Field label={tr('备注')} optional help={tr('只有平台管理员和团队所有者能看到。')}><TextInput maxLength={200} value={f.note} onChange={e => setF({ ...f, note: e.target.value })} /></Field>
      </FieldGrid>
    </InlineForm>
  );
}

function SeatsForm({ d, onCancel, onDone }: FormProps) {
  const cur = d.team.seats.total;
  const [n, setN] = useState(String(cur));
  const { busy, run } = useSubmit(onDone);
  const v = int(n);
  return (
    <InlineForm busy={busy} disabled={v === cur} submit={tr('保存')} onCancel={onCancel}
      onSubmit={() => void run(() => api(`/platform/orgs/${d.id}/seats`, 'PATCH', { seats: v }), v > cur ? tr('席位已增加') : tr('下个周期起生效'))}>
      <Field label={tr('席位')} help={v < cur ? tr('减少的席位从下个周期开始生效，不能少于 {0} 名现有成员。', d.team.seats.used) : tr('增加的席位立即生效，到当前周期结束。')}>
        <NumberInput required min={Math.max(1, d.team.seats.used)} max={10000} value={n} unit={tr('席')} onChange={e => setN(e.target.value)} />
      </Field>
    </InlineForm>
  );
}

function CreditForm({ d, onCancel, onDone }: FormProps) {
  const [f, setF] = useState({ dir: 'add', amount: '', note: '' });
  const { busy, run } = useSubmit(onDone);
  const amount = Math.max(0, Number(f.amount) || 0), minus = f.dir === 'sub';
  async function save() {
    if (minus && !(await confirmAction({ action: tr('扣减团队额度'), target: d.name, effects: [tr('扣减 {0}，余额变为 {1}', money(amount), money((d.team.creditAmount ?? 0) - amount))] }))) return;
    await run(() => api(`/platform/orgs/${d.id}/credits`, 'POST', { amountDelta: minus ? -amount : amount, note: f.note.trim() }), tr('团队额度已调整'));
  }
  return (
    <InlineForm busy={busy} disabled={!amount} submit={tr('保存')} onCancel={onCancel} onSubmit={() => void save()}>
      <FieldGrid>
        <Field label={tr('方式')}><Select value={f.dir} onChange={e => setF({ ...f, dir: e.target.value })} options={[['add', tr('增加')], ['sub', tr('扣减')]]} /></Field>
        <Field label={tr('金额')}><NumberInput required min={0} step="any" prefix={currencySymbol()} value={f.amount} onChange={e => setF({ ...f, amount: e.target.value })} /></Field>
      </FieldGrid>
      <Field label={tr('备注')} optional><TextInput maxLength={200} value={f.note} onChange={e => setF({ ...f, note: e.target.value })} /></Field>
    </InlineForm>
  );
}

// ---------------------------------------------------------------- 套餐表单里的团队字段

export type PlanTeamFields = { audience?: string; seatMin?: number; seatMax?: number; seatPriceCents?: number; billingPeriod?: string };

/** 提交时带上的团队字段；适用对象只在新建时能设 */
export const planTeamBody = (p: PlanTeamFields, isNew: boolean) => ({
  ...(isNew ? { audience: p.audience ?? 'personal' } : {}),
  ...(isTeamPlan(p) ? { seatMin: p.seatMin, seatMax: p.seatMax, seatPriceCents: p.seatPriceCents, billingPeriod: p.billingPeriod } : {}),
});

export function PlanTeamSection({ value, isNew, onChange }: { value: PlanTeamFields; isNew: boolean; onChange: (patch: PlanTeamFields) => void }) {
  const team = isTeamPlan(value);
  const [price, setPrice] = useState(value.seatPriceCents ? String(value.seatPriceCents / 100) : '');
  const min = value.seatMin ?? 2, year = value.billingPeriod === 'year';
  return (
    <FormSection title={tr('适用对象')} description={team ? tr('团队套餐由团队订阅，按席位计价。下面的限额按每个席位计算。') : tr('个人套餐由用户自己订阅。')}>
      <FieldGrid>
        <Field label={tr('套餐类型')} help={isNew ? tr('创建后不能更改。') : undefined}>
          <Select disabled={!isNew} value={value.audience ?? 'personal'} options={[['personal', tr('个人')], ['team', tr('团队')]]}
            onChange={e => onChange(e.target.value === 'team' ? { audience: 'team', seatMin: 2, seatMax: 200, seatPriceCents: value.seatPriceCents ?? 0, billingPeriod: 'month' } : { audience: 'personal' })} />
        </Field>
        {team && <Field label={tr('计费周期')}><Select value={value.billingPeriod ?? 'month'} options={[['month', tr('按月')], ['year', tr('按年')]]} onChange={e => onChange({ billingPeriod: e.target.value })} /></Field>}
        {team && <>
          <Field label={tr('最少席位')}><NumberInput required min={1} max={10000} value={value.seatMin ?? ''} unit={tr('席')} onChange={e => onChange({ seatMin: int(e.target.value) })} /></Field>
          <Field label={tr('最多席位')}><NumberInput required min={Math.max(1, min)} max={10000} value={value.seatMax ?? ''} unit={tr('席')} onChange={e => onChange({ seatMax: int(e.target.value) })} /></Field>
          <Field label={year ? tr('每席每年价格') : tr('每席每月价格')} help={value.seatPriceCents ? tr('最低 {0} 起（{1} 席）', cents(value.seatPriceCents * min), min) : tr('填 0 表示不在线出售，只能用兑换码或由平台开通。')}>
            <NumberInput min={0} step="0.01" prefix="¥" value={price} onChange={e => { setPrice(e.target.value); onChange({ seatPriceCents: Math.max(0, Math.round((Number(e.target.value) || 0) * 100)) }); }} />
          </Field>
        </>}
      </FieldGrid>
    </FormSection>
  );
}

/** 套餐列表里团队套餐的席位与价格 */
export const planSeatText = (p: PlanTeamFields) => tr('{0}–{1} 席 · {2}', p.seatMin ?? 1, p.seatMax ?? 1, p.seatPriceCents ? (p.billingPeriod === 'year' ? tr('{0}/席/年', cents(p.seatPriceCents)) : tr('{0}/席/月', cents(p.seatPriceCents))) : tr('不在线出售'));
