// 管理后台 → 订阅；以及用户详情抽屉、更换套餐、调整积分等在多个页面共用的用户操作。
import { locale, tr } from '../i18n';
import { useState, type ReactNode } from 'react';
import { api } from '../lib/api';
import { showToast } from '../lib/copy';
import { currencySymbol } from '../lib/money';
import { useAdminNav } from '../lib/adminNav';
import {
  Banner, confirmAction, count, DataTable, errText, Field, FilterSelect, KeyValue, Loaded, Meter, MiniTable, Money, moneyBrief, NumberInput, RowMenu, runAction,
  Section, Segmented, Select, Sheet, SheetSection, StatusBadge, Tag, TextInput, Toolbar, useData, useDebounced, When, type Column, type RowMenuItem, type Tone,
} from './AdminUi';
import { Button } from './Button';
import { ResetPasswordDialog } from './PasswordUi';
import type { LimitWindow, ImageWindow } from '../lib/plan';

/** 用户当前生效的套餐（有效订阅优先，其次默认套餐；都没有为 null） */
export type PlanBrief = { id: string; slug: string; name: string; tier: number; isDefault: boolean };
export type WinBrief = Pick<LimitWindow, 'limitAmount' | 'usedAmount' | 'percent' | 'unlimited' | 'exceeded'>;

export const PlanTag = ({ plan }: { plan: PlanBrief | null | undefined }) => plan
  ? <span className="inline-flex items-center gap-1.5 whitespace-nowrap">{plan.name}{plan.isDefault && <Tag title={tr('没有订阅，使用默认套餐')}>{tr('默认')}</Tag>}</span>
  : <span className="text-[var(--lx-text-2)]" title={tr('没有订阅，也没有设置默认套餐')}>{tr('无套餐')}</span>;

/** 列表里的紧凑额度占用 */
export function MiniWindow({ label, w }: { label: string; w?: WinBrief }) {
  return w ? <Meter label={label} used={w.usedAmount} limit={w.unlimited ? null : w.limitAmount} /> : null;
}

// ---------- 更换套餐 ----------

type PlanOpt = { id: string; name: string; slug?: string; tier: number; isDefault: boolean; audience?: string };
type UserRef = { id: string; email: string };

export function AssignPlanDialog({ user, current, onClose, onDone }: { user: UserRef; current?: string; onClose: () => void; onDone: () => void }) {
  const plans = useData<{ data: PlanOpt[] }>('/platform/plans');
  const [planId, setPlanId] = useState('');
  const [days, setDays] = useState('30');
  const [note, setNote] = useState('');
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState('');
  const list = (plans.data?.data ?? []).filter(p => p.audience !== 'team').sort((a, b) => a.tier - b.tier || a.name.localeCompare(b.name, locale));
  const n = Math.floor(Number(days));
  const daysOk = n >= 1 && n <= 3650;
  const until = daysOk ? new Date(Date.now() + n * 86400000).toISOString() : null;
  async function submit() {
    if (!planId || !daysOk) return;
    setErr(''); setBusy(true);
    try { await api(`/platform/users/${user.id}/subscription`, 'POST', { planId, days: n, note: note.trim() }); showToast(tr('套餐已更换'), 'ok'); onDone(); onClose(); }
    catch (x) { setErr(errText(x)); setBusy(false); }
  }
  return (
    <Sheet title={tr('更换套餐')} subtitle={current ? tr('{0}，当前是 {1}', user.email, current) : user.email} onClose={onClose} onSubmit={submit} dirty={!busy && !!planId}
      footer={<><Button size="sm" variant="ghost" onClick={onClose}>{tr('取消')}</Button><Button size="sm" variant="primary" type="submit" disabled={busy || !planId || !daysOk}>{busy ? tr('正在更换…') : tr('更换套餐')}</Button></>}>
      <Field label={tr('新套餐')} required><Select value={planId} onChange={e => setPlanId(e.target.value)} required
        options={[['', tr('选择套餐')], ...list.map(p => [p.id, p.isDefault ? tr('{0}（默认）', p.name) : p.name] as const)]} /></Field>
      <div className="flex flex-col gap-2">
        <Field label={tr('有效时长')} required error={days && !daysOk ? tr('需在 1 到 3650 天之间') : undefined}><NumberInput unit={tr('天')} min={1} max={3650} value={days} onChange={e => setDays(e.target.value)} required /></Field>
        <Segmented label={tr('常用时长')} value={days} onChange={setDays} items={['7', '30', '90', '365'].map(d => [d, tr('{0} 天', d)] as const)} />
      </div>
      <Field label={tr('备注')} optional help={tr('会写进审计日志和订阅记录。')}><TextInput value={note} maxLength={200} onChange={e => setNote(e.target.value)} /></Field>
      <Banner tone="info">{tr('立即生效，并结束现有订阅。')}{until && <>{' '}{tr('新套餐到期日：')}<When at={until} dateOnly />{tr('，之后回到默认套餐。')}</>}{' '}{tr('额外用量积分不变。')}</Banner>
      {err && <Banner tone="danger">{err}</Banner>}
    </Sheet>
  );
}

export async function cancelSubscription(u: UserRef): Promise<boolean> {
  if (!(await confirmAction({ action: tr('结束订阅'), target: u.email, effects: [tr('立即回到默认套餐，剩余天数作废。'), tr('不会自动退款；额外用量积分不变。')] }))) return false;
  return runAction(() => api(`/platform/users/${u.id}/subscription`, 'DELETE'), tr('订阅已结束'));
}

// ---------- 调整积分 ----------

function CreditsSheet({ user, balance, onClose, onDone }: { user: UserRef; balance: number; onClose: () => void; onDone: () => void }) {
  const [dir, setDir] = useState<'add' | 'sub'>('add');
  const [amount, setAmount] = useState('');
  const [busy, setBusy] = useState(false);
  const n = Math.round(Number(amount) * 1e6) / 1e6;
  const ok = Number.isFinite(n) && n > 0;
  const after = balance + (dir === 'add' ? n : -n);
  async function submit() {
    if (!ok) return;
    setBusy(true);
    if (await runAction(() => api(`/platform/users/${user.id}`, 'PATCH', { amountDelta: dir === 'add' ? n : -n }), tr('积分已调整'))) { onDone(); onClose(); } else setBusy(false);
  }
  return (
    <Sheet title={tr('调整额外用量积分')} subtitle={user.email} onClose={onClose} onSubmit={submit} dirty={!busy && !!amount}
      footer={<><Button size="sm" variant="ghost" onClick={onClose}>{tr('取消')}</Button><Button size="sm" variant="primary" type="submit" disabled={busy || !ok}>{!ok ? tr('确定') : dir === 'add' ? tr('增加 {0}', moneyBrief(n)) : tr('扣减 {0}', moneyBrief(n))}</Button></>}>
      <Segmented label={tr('方向')} value={dir} onChange={setDir} items={[['add', tr('增加')], ['sub', tr('扣减')]]} />
      <Field label={tr('金额')} required help={tr('最多 6 位小数。会记入用户的积分流水和审计日志。')}><NumberInput prefix={currencySymbol()} min={0.000001} step="any" value={amount} onChange={e => setAmount(e.target.value)} autoFocus required /></Field>
      <KeyValue items={[[tr('当前余额'), <Money key="a" v={balance} />], [tr('调整后'), <b key="b" className={ok && after < 0 ? 'font-semibold text-[var(--lx-danger-text)]' : 'font-semibold'}><Money v={ok ? after : balance} /></b>]]} />
    </Sheet>
  );
}

// ---------- 用户操作（列表的“更多”菜单与详情抽屉共用） ----------

export type ActionUser = UserRef & { status: string; platformRole: string; planName?: string; subscribed: boolean; credits: number; sessions: number };

export function useUserActions(onChanged: () => void): { items: (u: ActionUser) => RowMenuItem[]; assign: (u: UserRef, current?: string) => void; dialogs: ReactNode } {
  const [assigning, setAssigning] = useState<{ user: UserRef; current?: string } | null>(null);
  const [boost, setBoost] = useState<UserRef | null>(null);
  const [credits, setCredits] = useState<ActionUser | null>(null);
  const [resetPw, setResetPw] = useState<UserRef | null>(null);
  const patch = async (u: UserRef, body: object, ok: string) => { if (await runAction(() => api(`/platform/users/${u.id}`, 'PATCH', body), ok)) onChanged(); };
  const post = async (u: UserRef, path: string, ok: string) => { if (await runAction(() => api(`/platform/users/${u.id}/${path}`, 'POST'), ok)) onChanged(); };
  const items = (u: ActionUser): RowMenuItem[] => {
    const admin = u.platformRole === 'admin';
    return [
      u.status === 'pending' && { label: tr('通过审核'), onClick: () => patch(u, { status: 'active' }, tr('已通过，用户现在可以使用')) },
      u.status === 'disabled' && { label: tr('恢复账号'), onClick: () => patch(u, { status: 'active' }, tr('账号已恢复')) },
      { label: tr('更换套餐'), onClick: () => setAssigning({ user: u, current: u.planName }) },
      { label: tr('临时增加额度'), onClick: () => setBoost(u) },
      { label: tr('调整积分'), onClick: () => setCredits(u) },
      { label: tr('清零已用额度'), onClick: async () => {
        if (await confirmAction({ action: tr('清零已用额度'), target: u.email, danger: false, effects: [tr('5 小时与 7 天的已用额度从现在重新计算。'), tr('用量记录和账单不变，图片额度不重置。')] })) await post(u, 'reset-limits', tr('已清零'));
      } },
      { label: tr('重置密码'), onClick: () => setResetPw(u) },
      !admin && { label: tr('设为管理员'), danger: true, onClick: async () => {
        if (await confirmAction({ action: tr('设为管理员'), target: u.email, effects: [tr('可以查看所有用户，修改套餐、支付、模型密钥等全部设置。')] })) await patch(u, { platformRole: 'admin' }, tr('已设为管理员'));
      } },
      admin && { label: tr('取消管理员'), danger: true, onClick: async () => {
        if (await confirmAction({ action: tr('取消管理员'), target: u.email, effects: [tr('不能再打开管理后台，个人账号不受影响。')] })) await patch(u, { platformRole: '' }, tr('已取消管理员'));
      } },
      u.sessions > 0 && { label: tr('强制下线'), danger: true, onClick: async () => {
        if (await confirmAction({ action: tr('强制下线'), target: u.email, effects: [tr('{0} 个登录会话全部退出，需要重新登录。', count(u.sessions))] })) await post(u, 'logout', tr('已全部下线'));
      } },
      u.subscribed && { label: tr('结束订阅'), danger: true, onClick: async () => { if (await cancelSubscription(u)) onChanged(); } },
      u.status !== 'disabled' && { label: tr('停用账号'), danger: true, onClick: async () => {
        if (await confirmAction({ action: tr('停用账号'), target: u.email, effects: [tr('立即退出所有设备，并且不能再登录。'), tr('数据、套餐和积分保留，可以随时恢复。')] })) await patch(u, { status: 'disabled' }, tr('账号已停用'));
      } },
    ];
  };
  return {
    items, assign: (user, current) => setAssigning({ user, current }),
    dialogs: <>
      {assigning && <AssignPlanDialog user={assigning.user} current={assigning.current} onClose={() => setAssigning(null)} onDone={onChanged} />}
      {boost && <BoostSheet user={boost} onClose={()=>setBoost(null)} onDone={onChanged} />}
      {credits && <CreditsSheet user={credits} balance={credits.credits} onClose={() => setCredits(null)} onDone={onChanged} />}
      {resetPw && <ResetPasswordDialog user={resetPw} onClose={() => setResetPw(null)} />}
    </>,
  };
}

// ---------- 用户详情抽屉 ----------

type Detail = {
  id: string; email: string; displayName?: string | null; status: string; banned: boolean; platformRole: string; createdAt: string;
  login: { lastSeenAt: string | null; lastLoginAt: string | null; activeSessions: number };
  plan: (PlanBrief & { endsAt: string | null; limit5hAmount: number; limit7dAmount: number }) | null;
  subscriptions: SubRow[];
  windows: { fiveHour: LimitWindow; sevenDay: LimitWindow };
  limited: boolean; limitsResetAt: string | null;
  extraUsage: { enabled: boolean; creditsAmount: number }; extraCreditsAmount: number;
  images: { basic: { perDay: ImageWindow; per7d: ImageWindow }; advanced: { perDay: ImageWindow; per7d: ImageWindow } };
  ledger: { id: number; amount: number; balanceAfterAmount: number; reason: string; createdAt: string }[];
  usage30d: { requests: number; inputTokens: number; outputTokens: number; costAmount: number; requests24h: number; cost24hAmount: number; topModels: { model: string; requests: number; costAmount: number }[] };
  recentUsage: { model: string; inputTokens: number; outputTokens: number; costAmount: number; status: string; createdAt: string }[];
};

const REASON: Record<string, string> = { redeem: tr('兑换码'), plan_grant: tr('套餐赠送'), admin_adjust: tr('管理员调整'), usage: tr('用量扣费'), invite_reward: tr('邀请奖励') };
export const USER_STATUS: Record<string, readonly [Tone, string]> = { active: ['success', tr('正常')], pending: ['warning', tr('待审核')], disabled: ['neutral', tr('已停用')] };
export const USER_ROLE: Record<string, string> = { admin: tr('管理员'), ops: tr('运维'), '': tr('普通用户') };
const RUN_STATUS: Record<string, string> = { error: tr('失败'), stopped: tr('用户停止') };

function imgText(w: ImageWindow) {
  if (w.unavailable) return tr('不包含');
  if (w.unlimited) return tr('已用 {0} 张，不限', w.used);
  return tr('{0} / {1} 张', w.used, w.limit);
}

export function UserDetailDrawer({ id, onClose, onChanged, onAssign }: { id: string; onClose: () => void; onChanged: () => void; onAssign?: (u: UserRef, current?: string) => void }) {
  const state = useData<Detail>(`/platform/users/${id}`);
  const nav = useAdminNav();
  const data = state.data;
  const activeSub = data?.subscriptions.find(s => s.status === 'active');
  const actions = useUserActions(() => { state.reload(); onChanged(); });
  const st = data && (USER_STATUS[data.status] ?? ['neutral', data.status] as const);
  return (
    <>
      <Sheet title={data?.email ?? tr('用户详情')} size="lg" onClose={onClose}
        subtitle={data && [data.displayName, USER_ROLE[data.platformRole] ?? data.platformRole].filter(Boolean).join(' · ')}
        badge={st && <StatusBadge tone={st[0]}>{st[1]}</StatusBadge>}
        footer={data && <>
          <span className="mr-auto"><RowMenu items={actions.items({ id: data.id, email: data.email, status: data.status, platformRole: data.platformRole, planName: data.plan?.name, subscribed: !!activeSub, credits: data.extraCreditsAmount, sessions: data.login.activeSessions })}
            trigger={({ open, toggle }) => <Button size="sm" aria-haspopup="menu" aria-expanded={open} onClick={toggle}>{tr('更多操作')}</Button>} /></span>
          <Button size="sm" variant="primary" onClick={() => (onAssign ?? actions.assign)({ id: data.id, email: data.email }, data.plan?.name)}>{tr('更换套餐')}</Button>
        </>}>
        <Loaded state={state} lines={8}>{d => <>
          <SheetSection title={tr('套餐与额度')}>
            <KeyValue items={[
              [tr('当前套餐'), <PlanTag key="p" plan={d.plan} />],
              [tr('到期时间'), d.plan && !d.plan.isDefault && d.plan.endsAt ? <When key="e" at={d.plan.endsAt} /> : tr('不会到期')],
              activeSub && [tr('来源'), [SOURCE[activeSub.source] ?? activeSub.source, activeSub.note].filter(Boolean).join(' · ')],
              [tr('额外用量积分'), <><Money v={d.extraCreditsAmount} /> <span className="text-[var(--lx-text-2)]">{d.extraUsage.enabled ? tr('（用户已开启使用）') : tr('（用户未开启使用）')}</span></>],
            ]} />
            <div className="grid sm:grid-cols-2 gap-x-8 gap-y-3 mt-4">
              <MiniWindow label={tr('近 5 小时')} w={d.windows.fiveHour} /><MiniWindow label={tr('近 7 天')} w={d.windows.sevenDay} />
            </div>
            <p className="text-xs text-[var(--lx-text-2)] mt-2">{!d.limited && tr('当前套餐没有额度上限，直接从积分扣费。')}{d.limitsResetAt && <>{tr('上次清零：')}<When at={d.limitsResetAt} /></>}</p>
          </SheetSection>
          <SheetSection title={tr('图片额度')}>
            <KeyValue items={(['basic', 'advanced'] as const).map(t => [t === 'basic' ? tr('基础图片') : tr('高级图片'), tr('今天 {0}，7 天 {1}', imgText(d.images[t].perDay), imgText(d.images[t].per7d))] as const)} />
          </SheetSection>
          <SheetSection title={tr('近 30 天用量')} actions={<Button size="sm" variant="ghost" onClick={() => { onClose(); nav.goto(`usage?user=${encodeURIComponent(d.email)}`); }}>{tr('查看明细')}</Button>}>
            <KeyValue items={[
              [tr('消耗额度'), <><Money v={d.usage30d.costAmount} /> <span className="text-[var(--lx-text-2)]">{tr('（近 24 小时 {0}）', moneyBrief(d.usage30d.cost24hAmount))}</span></>],
              [tr('请求'), tr('{0} 次（近 24 小时 {1} 次）', count(d.usage30d.requests), count(d.usage30d.requests24h))],
              [tr('token'), tr('输入 {0}，输出 {1}', count(d.usage30d.inputTokens), count(d.usage30d.outputTokens))],
            ]} />
            {d.usage30d.topModels.length > 0 && <div className="mt-4"><MiniTable label={tr('常用模型')} head={[tr('常用模型'), { text: tr('请求'), right: true }, { text: tr('消耗'), right: true }]}
              rows={d.usage30d.topModels.map(m => [m.model, count(m.requests), <Money key="c" v={m.costAmount} />])} /></div>}
          </SheetSection>
          <SheetSection title={tr('账号')}>
            <KeyValue cols={2} items={[
              [tr('注册时间'), <When key="a" at={d.createdAt} />], [tr('最近登录'), <When key="b" at={d.login.lastLoginAt} />],
              [tr('最近活跃'), <When key="c" at={d.login.lastSeenAt} />], [tr('登录中的会话'), tr('{0} 个', d.login.activeSessions)],
            ]} />
          </SheetSection>
          <SheetSection title={tr('积分流水')}>
            <MiniTable label={tr('积分流水')} empty={tr('还没有流水')} head={[tr('时间'), tr('类型'), { text: tr('变动'), right: true }, { text: tr('余额'), right: true }]}
              rows={d.ledger.map(l => [<When key="t" at={l.createdAt} />, REASON[l.reason] ?? l.reason, `${l.amount > 0 ? '+' : ''}${moneyBrief(l.amount)}`, moneyBrief(l.balanceAfterAmount)])} />
          </SheetSection>
          <SheetSection title={tr('最近请求')}>
            <MiniTable label={tr('最近请求')} empty={tr('还没有请求')} head={[tr('时间'), tr('模型'), { text: tr('消耗'), right: true }]}
              rows={d.recentUsage.map(u => [<When key="t" at={u.createdAt} />, <span key="m">{u.model}{u.status !== 'done' && <span className="ml-2 text-xs text-[var(--lx-danger-text)]">{RUN_STATUS[u.status] ?? u.status}</span>}</span>, moneyBrief(u.costAmount)])} />
          </SheetSection>
          {d.subscriptions.length > 0 && <SheetSection title={tr('订阅记录')}>
            <MiniTable label={tr('订阅记录')} head={[tr('套餐'), tr('开始'), tr('到期'), tr('状态')]} rows={d.subscriptions.map(s => [s.planName, <When key="s" at={s.startsAt} dateOnly />, <When key="e" at={s.endsAt} dateOnly />, <SubStatus key="t" s={s} />])} />
          </SheetSection>}
        </>}</Loaded>
      </Sheet>
      {actions.dialogs}
    </>
  );
}

// ---------- 订阅列表页 ----------

export type SubRow = { id: string; userId: string; email: string; planId: string; planSlug: string; planName: string; tier: number; startsAt: string; endsAt: string; source: string; note: string; canceledAt: string | null; status: 'active' | 'expired' | 'canceled' };
const SOURCE: Record<string, string> = { admin: tr('管理员指定'), redeem: tr('激活码'), invite: tr('邀请试用'), order: tr('在线购买'), payment: tr('在线购买') };
const DAY = 86400000;

function SubStatus({ s }: { s: SubRow }) {
  if (s.status === 'canceled') return <StatusBadge title={tr('已结束或被新套餐替换')}>{tr('已结束')}</StatusBadge>;
  if (s.status === 'expired') return <StatusBadge>{tr('已到期')}</StatusBadge>;
  const left = Math.ceil((new Date(s.endsAt).getTime() - Date.now()) / DAY);
  return left <= 7 ? <StatusBadge tone="warning">{tr('{0} 天后到期', Math.max(0, left))}</StatusBadge> : <StatusBadge tone="success">{tr('生效中')}</StatusBadge>;
}

const PAGE = 50;

export function SubscriptionsAdmin({ onOpenUser }: { onOpenUser?: (id: string) => void }) {
  const nav = useAdminNav();
  const [q, setQ] = useState(nav.location.params.q ?? '');
  const [planId, setPlanId] = useState('');
  const [status, setStatus] = useState(nav.location.params.status ?? 'active');
  const [page, setPage] = useState(0);
  const query = useDebounced(q.trim());
  const plans = useData<{ data: PlanOpt[] }>('/platform/plans');
  const { data, err, loading, reload } = useData<{ data: SubRow[]; total: number }>(`/platform/subscriptions?q=${encodeURIComponent(query)}&planId=${encodeURIComponent(planId)}&status=${status}&limit=${PAGE}&offset=${page * PAGE}`);
  const [drawer, setDrawer] = useState('');
  const [ver, setVer] = useState(0);
  const actions = useUserActions(() => { reload(); setVer(v => v + 1); });
  const list = (plans.data?.data ?? []).filter(p => p.audience !== 'team').sort((a, b) => a.tier - b.tier);
  const open = (s: SubRow) => (onOpenUser ? onOpenUser(s.userId) : setDrawer(s.userId));
  const columns: Column<SubRow>[] = [
    { key: 'email', header: tr('用户'), mobile: 'title', cell: s => s.email },
    { key: 'plan', header: tr('套餐'), cell: s => s.planName },
    { key: 'start', header: tr('开始'), hideBelow: 'lg', cell: s => <When at={s.startsAt} dateOnly /> },
    { key: 'end', header: tr('到期'), cell: s => <When at={s.status === 'canceled' && s.canceledAt ? s.canceledAt : s.endsAt} dateOnly /> },
    { key: 'source', header: tr('来源'), cell: s => SOURCE[s.source] ?? s.source },
    { key: 'note', header: tr('备注'), hideBelow: 'xl', cell: s => <span className="block max-w-[220px] truncate text-[var(--lx-text-2)]" title={s.note}>{s.note || '—'}</span> },
    { key: 'state', header: tr('状态'), mobile: 'badge', cell: s => <SubStatus s={s} /> },
  ];
  const filtered = !!(query || planId || status);
  return (
    <>
      <Section flush>
        <Toolbar search={{ value: q, onChange: v => { setQ(v); setPage(0); }, placeholder: tr('搜索用户邮箱') }}
          onReset={query || planId || status !== 'active' ? () => { setQ(''); setPlanId(''); setStatus('active'); setPage(0); } : undefined}>
          <FilterSelect label={tr('套餐')} value={planId} onChange={v => { setPlanId(v); setPage(0); }} options={[['', tr('全部')], ...list.map(p => [p.id, p.name] as const)]} />
          <FilterSelect label={tr('状态')} value={status} onChange={v => { setStatus(v); setPage(0); }} options={[['', tr('全部')], ['active', tr('生效中')], ['expired', tr('已到期')], ['canceled', tr('已结束')]]} />
        </Toolbar>
        <DataTable label={tr('订阅')} columns={columns} rows={data?.data} rowKey={s => s.id} loading={loading} error={err} onRetry={reload} onRowClick={open}
          empty={{ title: filtered ? tr('没有符合条件的订阅') : tr('还没有订阅'), hint: tr('用户购买、兑换激活码或由管理员指定套餐后，会出现在这里。') }}
          rowActions={s => <RowMenu items={[
            { label: tr('查看用户'), onClick: () => open(s) },
            s.status === 'active' && { label: tr('更换套餐'), onClick: () => actions.assign({ id: s.userId, email: s.email }, s.planName) },
            s.status === 'active' && { label: tr('结束订阅'), danger: true, onClick: async () => { if (await cancelSubscription({ id: s.userId, email: s.email })) reload(); } },
          ]} />}
          paging={{ page, pageSize: PAGE, total: data?.total ?? 0, onPage: setPage }}
          footer={tr('没有订阅的用户使用默认套餐，不在这里列出。')} />
      </Section>
      {drawer && <UserDetailDrawer key={`${drawer}-${ver}`} id={drawer} onClose={() => setDrawer('')} onChanged={reload} />}
      {actions.dialogs}
    </>
  );
}

type Boost = {five:number;seven:number;until:string};
function BoostSheet({user,onClose,onDone}:{user:UserRef;onClose:()=>void;onDone:()=>void}){
  const {data,err:error,reload}=useData<{boost:Boost|null}>('/platform/users/'+user.id);
  const [draft,setDraft]=useState<Boost>();
  const [busy,setBusy]=useState(false);
  const [defaultUntil]=useState(()=>new Date(Date.now()+7*86400000).toISOString());
  const value=draft ?? data?.boost ?? {five:0,seven:0,until:defaultUntil};
  const date=new Date(value.until);
  const local=value.until ? new Date(date.getTime()-date.getTimezoneOffset()*60000).toISOString().slice(0,16) : '';
  const revoke=!value.five && !value.seven;
  async function save(){
    if(!data || busy || !draft) return;
    if(!await confirmAction({action:revoke?tr('撤销临时额度'):tr('临时增加额度'),target:user.email,effects:[revoke?tr('立即恢复个人套餐原额度。'):tr('5 小时增加 {0}%，7 天增加 {1}%，到期时间为 {2}。',value.five,value.seven,date.toLocaleString(locale))]}))return;
    setBusy(true);
    if(await runAction(()=>api('/platform/users/'+user.id+'/quota-boost','PUT',{...value,until:revoke?null:value.until}),tr('已保存'))){onDone();onClose()}
    else setBusy(false);
  }
  return <Sheet title={tr('临时增加额度')} subtitle={user.email} onClose={onClose} onSubmit={save}
    footer={<><Button variant="ghost" onClick={onClose}>{tr('取消')}</Button><Button type="submit" variant="primary" disabled={!draft || busy || (!data?.boost && revoke)}>{revoke && data?.boost ? tr('撤销临时额度'):tr('保存')}</Button></>}>
    {data ? <>
      <p className="text-sm text-[var(--lx-text-2)]">{tr('按当前个人套餐限额计算，保存后覆盖上次设置。填 0 取消加赠。不限额窗口和团队不受影响。')}</p>
      {(['five','seven'] as const).map(key=><Field key={key} label={key==='five'?tr('5 小时增幅'):tr('7 天增幅')}><NumberInput unit="%" min={0} max={500} step={1} required value={value[key]} onChange={e=>setDraft({...value,[key]:Number(e.target.value)})}/></Field>)}
      <Field label={tr('到期时间（本地时间）')}><TextInput type="datetime-local" required={!revoke} value={local} onChange={e=>setDraft({...value,until:e.target.value?new Date(e.target.value).toISOString():''})}/></Field>
    </> : <Button onClick={reload}>{error?tr('重试'):tr('加载中…')}</Button>}
  </Sheet>;
}
