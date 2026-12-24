// 管理后台 → 邀请：邀请码（批量生成、停用）、使用记录（可导出）、按渠道统计、邀请奖励规则。
import { tr } from '../i18n';
import { useState } from 'react';
import { Copy, Plus, Power, PowerOff } from 'lucide-react';
import { api } from '../lib/api';
import { copyText } from '../lib/copy';
import { currencySymbol } from '../lib/money';
import { useSubPage } from '../lib/adminNav';
import { downloadCsv } from './AdminOps';
import {
  Banner, CheckRow, confirmAction, count, DataTable, errText, Field, FieldGrid, FilterSelect, FormSection, Loaded, Money, moneyBrief, NumberInput, PageActions, percent, RowMenu, runAction, SaveBar, Section, Segmented, Select, Sheet, StatusBadge, Tabs, TextArea, TextInput, Toolbar, useData, useDebounced, useDraft, When, type Column, type Tone,
} from './AdminUi';
import { Button } from './Button';

type Rules = { personalCodes: boolean; inviteeCredits: number; inviterCredits: number; inviterTrigger: 'first_use' | 'first_paid'; inviterMaxRewards: number; ipDailyLimit: number; delayHours: number; deviceOnce: boolean };
type Code = {
  id: string; code: string; kind: 'personal' | 'admin'; ownerEmail: string; batchId: string; batchName: string; channel: string; note: string; maxUses: number | null; usedCount: number;
  expiresAt: string | null; bonusAmount: number; trialPlanName: string; trialDays: number; disabled: boolean; status: string; createdAt: string; signups: number; usedUsers: number; paidUsers: number;
};
type List = { data: Code[]; total: number; page: number; pageSize: number; channels: string[]; settings: Rules };
type Signup = {
  id: number; email: string; code: string; codeKind: string; channel: string; inviterEmail: string; ip: string; registeredAt: string; firstUseAt: string | null; firstPaidAt: string | null;
  inviteeRewardAmount: number; inviteeStatus: string; inviteeNote: string; inviterRewardAmount: number; inviterStatus: string; inviterNote: string;
};
type ChannelRow = { channel: string; codes: number; registered: number; used: number; paid: number; useRate: number | null; paidRate: number | null; rewardAmount: number };

const STATUS: Record<string, readonly [Tone, string]> = { active: ['success', tr('可用')], disabled: ['neutral', tr('已停用')], expired: ['neutral', tr('已过期')], exhausted: ['neutral', tr('已用完')] };
const REWARD: Record<string, string> = { none: '—', pending: tr('等待发放'), granted: tr('已发放'), skipped: tr('没有发放（疑似重复注册）'), capped: tr('已到次数上限') };
const PAGE = 50;

export function InvitesAdmin() {
  const [view, setView] = useSubPage(['codes', 'signups', 'channels', 'rules'] as const);
  return (
    <>
      <Tabs label={tr('邀请')} value={view} onChange={setView} items={[{ id: 'codes', label: tr('邀请码') }, { id: 'signups', label: tr('使用记录') }, { id: 'channels', label: tr('按渠道') }, { id: 'rules', label: tr('奖励规则') }]} />
      {view === 'codes' && <CodesView />}
      {view === 'signups' && <SignupsView />}
      {view === 'channels' && <ChannelsView />}
      {view === 'rules' && <RulesView />}
    </>
  );
}

function CodesView() {
  const [kind, setKind] = useState<'admin' | 'personal'>('admin');
  const [q, setQ] = useState('');
  const dq = useDebounced(q.trim());
  const [channel, setChannel] = useState('');
  const filter = `kind=${kind}&q=${encodeURIComponent(dq)}&channel=${encodeURIComponent(channel)}`;
  const [paged, setPaged] = useState({ key: filter, page: 0 });
  const page = paged.key === filter ? paged.page : 0;
  const { data, err, loading, reload } = useData<List>(`/platform/invites?${filter}&page=${page + 1}&pageSize=${PAGE}`);
  const [gen, setGen] = useState(false);
  const [made, setMade] = useState<string[] | null>(null);
  const admin = kind === 'admin';

  async function toggle(c: Code) {
    if (!c.disabled && !(await confirmAction({ action: tr('停用邀请码'), target: c.code, effects: [tr('不能再用它注册，已经注册的用户不受影响。之后可以重新启用。')], danger: false }))) return;
    if (await runAction(() => api(`/platform/invites/${c.id}`, 'PATCH', { disabled: !c.disabled }), c.disabled ? tr('已启用') : tr('已停用'))) reload();
  }
  async function disableBatch(c: Code) {
    if (!(await confirmAction({ action: tr('停用整批'), target: c.batchName || c.batchId.slice(0, 8), effects: [tr('这一批的邀请码都不能再用来注册，已经注册的用户不受影响。'), tr('重新启用要逐个操作。')] }))) return;
    if (await runAction(() => api(`/platform/invites/batches/${c.batchId}/disable`, 'POST'), tr('已停用整批'))) reload();
  }
  const columns: Column<Code>[] = [
    { key: 'code', header: tr('邀请码'), mobile: 'title', cell: c => <><span className="font-mono">{c.code}</span>{c.batchName && <div className="text-xs font-normal text-[var(--lx-text-2)]">{c.batchName}</div>}</> },
    admin ? { key: 'ch', header: tr('渠道'), cell: c => <>{c.channel || <span className="text-[var(--lx-text-2)]">{tr('没有填写')}</span>}{c.note && <div className="text-xs text-[var(--lx-text-2)] truncate max-w-[200px]" title={c.note}>{c.note}</div>}</> } : { key: 'owner', header: tr('邀请人'), cell: c => c.ownerEmail },
    { key: 'used', header: tr('已用次数'), align: 'right', cell: c => <>{count(c.usedCount)}<span className="text-[var(--lx-text-2)]"> / {c.maxUses != null ? count(c.maxUses) : tr('不限')}</span></> },
    { key: 'conv', header: tr('注册 / 使用 / 付费'), align: 'right', hideBelow: 'lg', cell: c => `${count(c.signups)} / ${count(c.usedUsers)} / ${count(c.paidUsers)}` },
    ...(admin ? [
      { key: 'gift', header: tr('赠送'), cell: (c: Code) => (c.bonusAmount > 0 || c.trialDays > 0 ? <>{c.bonusAmount > 0 && tr('{0} 积分', moneyBrief(c.bonusAmount))}{c.trialDays > 0 && <div className={c.bonusAmount > 0 ? 'text-xs text-[var(--lx-text-2)]' : ''}>{tr('{0} {1} 天', c.trialPlanName, c.trialDays)}</div>}</> : '—') },
      { key: 'exp', header: tr('到期'), hideBelow: 'xl' as const, cell: (c: Code) => (c.expiresAt ? <When at={c.expiresAt} dateOnly /> : tr('不过期')) },
    ] : []),
    { key: 'at', header: tr('创建时间'), hideBelow: 'xl', cell: c => <When at={c.createdAt} /> },
    { key: 'status', header: tr('状态'), mobile: 'badge', cell: c => { const s = STATUS[c.status] ?? ['neutral', c.status]; return <StatusBadge tone={s[0]}>{s[1]}</StatusBadge>; } },
  ];
  return (
    <>
      <PageActions><Button size="sm" variant="primary" onClick={() => setGen(true)}><Plus size={15} />{tr('生成邀请码')}</Button></PageActions>
      {made && <Banner tone="success" title={tr('已生成 {0} 个邀请码。', made.length)} onClose={() => setMade(null)} action={<Button size="sm" onClick={() => copyText(made.join('\n'))}><Copy size={14} />{made.length > 1 ? tr('全部复制') : tr('复制')}</Button>}><span className="font-mono break-all">{made.slice(0, 5).join('  ')}{made.length > 5 && ' …'}</span></Banner>}
      <Section flush>
        <Toolbar search={{ value: q, onChange: setQ, placeholder: admin ? tr('搜索邀请码、批次或备注') : tr('搜索邀请码或邮箱') }} onReset={q || channel ? () => { setQ(''); setChannel(''); } : undefined}>
          <Segmented label={tr('来源')} value={kind} onChange={k => { setKind(k); setChannel(''); }} items={[['admin', tr('管理员生成')], ['personal', tr('用户自己的')]]} />
          {admin && <FilterSelect label={tr('渠道')} value={channel} onChange={setChannel} options={[['', tr('全部')], ...(data?.channels ?? []).map(c => [c, c] as const)]} />}
        </Toolbar>
        <DataTable label={tr('邀请码')} columns={columns} rows={data?.data} rowKey={c => c.id} loading={loading} error={err} onRetry={reload} paging={{ page, pageSize: PAGE, total: data?.total, onPage: p => setPaged({ key: filter, page: p }) }}
          empty={{ title: q || channel ? tr('没有符合条件的邀请码') : admin ? tr('还没有生成过邀请码') : tr('还没有用户打开过“邀请好友”') }}
          rowActions={c => <RowMenu items={[
            { label: tr('复制邀请码'), icon: <Copy size={15} />, onClick: () => void copyText(c.code) }, { label: c.disabled ? tr('启用') : tr('停用'), icon: <Power size={15} />, onClick: () => void toggle(c) },
            admin && !!c.batchId && { label: tr('停用整批'), icon: <PowerOff size={15} />, danger: true, onClick: () => void disableBatch(c) },
          ]} />} />
      </Section>
      {gen && <Generate onClose={() => setGen(false)} onDone={codes => { setGen(false); setMade(codes); setKind('admin'); reload(); }} />}
    </>
  );
}

const BLANK = { mode: 'many' as 'many' | 'one', count: '10', code: '', prefix: '', maxUses: '1', validDays: '30', bonusAmount: '', trialPlanId: '', trialDays: '7', channel: '', note: '', batchName: '' };

function Generate({ onClose, onDone }: { onClose: () => void; onDone: (codes: string[]) => void }) {
  const [f, setF] = useState(BLANK);
  const plans = useData<{ data: { id: string; name: string; audience?: string }[] }>('/platform/plans');
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState('');
  const set = (p: Partial<typeof BLANK>) => setF(x => ({ ...x, ...p }));
  const one = f.mode === 'one';
  async function submit() {
    setBusy(true); setErr('');
    try {
      const days = f.trialPlanId ? Number(f.trialDays) || 0 : 0;
      const r = await api<{ codes: string[] }>('/platform/invites', 'POST', {
        count: one ? 1 : Number(f.count), code: one ? f.code.trim() : undefined, prefix: one ? undefined : f.prefix.trim() || undefined, maxUses: Number(f.maxUses) || 0, validDays: Number(f.validDays) || 0,
        bonusAmount: Number(f.bonusAmount) || 0, trialPlanId: days > 0 ? f.trialPlanId : undefined, trialDays: days, channel: f.channel.trim(), note: f.note.trim(), batchName: f.batchName.trim(),
      });
      onDone(r.codes);
    } catch (e) { setErr(errText(e, tr('生成失败'))); } finally { setBusy(false); }
  }
  return (
    <Sheet title={tr('生成邀请码')} size="lg" onClose={onClose} dirty={!busy && JSON.stringify(f) !== JSON.stringify(BLANK)} onSubmit={() => void submit()}
      footer={<>{err && <span role="alert" className="flex-1 text-sm text-[var(--lx-danger-text)]">{err}</span>}<Button variant="ghost" onClick={onClose}>{tr('取消')}</Button><Button type="submit" variant="primary" disabled={busy}>{busy ? tr('正在生成…') : one ? tr('生成') : tr('生成 {0} 个', Number(f.count) || 0)}</Button></>}>
      <Segmented label={tr('生成方式')} value={f.mode} onChange={mode => set({ mode })} items={[['many', tr('随机生成一批')], ['one', tr('自己定一个码')]]} />
      {one ? <Field label={tr('邀请码')} required><TextInput className="font-mono" value={f.code} onChange={e => set({ code: e.target.value })} required /></Field>
        : <FieldGrid><Field label={tr('数量')} help={tr('一次最多 1000 个。')}><NumberInput unit={tr('个')} min={1} max={1000} step={1} value={f.count} onChange={e => set({ count: e.target.value })} required /></Field><Field label={tr('前缀')} help={tr('最多 8 个字符。')} optional><TextInput className="font-mono" value={f.prefix} onChange={e => set({ prefix: e.target.value })} maxLength={8} /></Field></FieldGrid>}
      <FieldGrid>
        <Field label={tr('每个码能用几次')} help={tr('填 0 表示不限次数。')}><NumberInput unit={tr('次')} min={0} step={1} value={f.maxUses} onChange={e => set({ maxUses: e.target.value })} /></Field>
        <Field label={tr('有效期')} help={tr('填 0 表示不过期。')}><NumberInput unit={tr('天')} min={0} step={1} value={f.validDays} onChange={e => set({ validDays: e.target.value })} /></Field>
        <Field label={tr('额外送的积分')} help={tr('在“奖励规则”的注册奖励之外另送。')} optional><NumberInput prefix={currencySymbol()} min={0} step="0.01" value={f.bonusAmount} onChange={e => set({ bonusAmount: e.target.value })} placeholder="0" /></Field>
        <Field label={tr('送试用套餐')} error={plans.err && tr('没能读取套餐列表')}><Select value={f.trialPlanId} onChange={e => set({ trialPlanId: e.target.value })} options={[['', tr('不送')], ...(plans.data?.data ?? []).filter(p => p.audience !== 'team').map(p => [p.id, p.name] as const)]} /></Field>
        {f.trialPlanId && <Field label={tr('试用时长')}><NumberInput unit={tr('天')} min={1} max={366} step={1} value={f.trialDays} onChange={e => set({ trialDays: e.target.value })} required /></Field>}
      </FieldGrid>
      <FieldGrid>
        <Field label={tr('渠道')} help={tr('写在哪里推广的，用来统计效果。')} optional><TextInput value={f.channel} onChange={e => set({ channel: e.target.value })} maxLength={40} /></Field>
        <Field label={tr('批次名')} optional><TextInput value={f.batchName} onChange={e => set({ batchName: e.target.value })} maxLength={60} /></Field>
      </FieldGrid>
      <Field label={tr('备注')} help={tr('只有管理员能看到。')} optional><TextArea rows={2} value={f.note} onChange={e => set({ note: e.target.value })} maxLength={200} /></Field>
      <p className="text-xs text-[var(--lx-text-2)] leading-relaxed">{tr('管理员生成的码不受“同一 IP 上限”限制，靠使用次数控制。同一邮箱或设备仍然只能领一次奖励。')}</p>
    </Sheet>
  );
}

function SignupsView() {
  const [page, setPage] = useState(0);
  const { data, err, loading, reload } = useData<{ data: Signup[]; total: number }>(`/platform/invites/signups?page=${page + 1}&pageSize=${PAGE}`);
  const reward = (status: string, amount: number, why: string) => <>{status === 'granted' ? <Money v={amount} /> : REWARD[status] ?? status}{why && <div className="text-xs text-[var(--lx-text-2)]">{why}</div>}</>;
  const columns: Column<Signup>[] = [
    { key: 'user', header: tr('用户'), mobile: 'title', cell: s => <>{s.email || tr('已注销的用户')}<div className="text-xs font-normal text-[var(--lx-text-2)]">{s.ip}</div></> },
    { key: 'code', header: tr('邀请码'), cell: s => <><span className="font-mono">{s.code}</span><div className="text-xs text-[var(--lx-text-2)]">{s.codeKind === 'personal' ? tr('用户邀请') : s.channel || tr('没有填写渠道')}</div></> },
    { key: 'by', header: tr('邀请人'), hideBelow: 'lg', cell: s => s.inviterEmail || '—' },
    { key: 'reg', header: tr('注册'), cell: s => <When at={s.registeredAt} /> },
    { key: 'use', header: tr('第一次使用'), hideBelow: 'xl', cell: s => <When at={s.firstUseAt} /> },
    { key: 'pay', header: tr('第一次付费'), hideBelow: 'lg', cell: s => <When at={s.firstPaidAt} /> },
    { key: 'r1', header: tr('用户的奖励'), align: 'right', cell: s => reward(s.inviteeStatus, s.inviteeRewardAmount, s.inviteeNote) },
    { key: 'r2', header: tr('邀请人的奖励'), align: 'right', cell: s => reward(s.inviterStatus, s.inviterRewardAmount, s.inviterNote) },
  ];
  return (
    <>
      <PageActions><Button size="sm" onClick={() => downloadCsv('/platform/invites/signups?format=csv', 'invite-signups.csv')}>{tr('导出 CSV')}</Button></PageActions>
      <Section flush><DataTable label={tr('使用记录')} columns={columns} rows={data?.data} rowKey={s => s.id} loading={loading} error={err} onRetry={reload} empty={{ title: tr('还没有人用邀请码注册') }} paging={{ page, pageSize: PAGE, total: data?.total, onPage: setPage }} /></Section>
    </>
  );
}

function ChannelsView() {
  const { data, err, loading, reload } = useData<{ data: ChannelRow[] }>('/platform/invites/channels');
  const columns: Column<ChannelRow>[] = [
    { key: 'c', header: tr('渠道'), mobile: 'title', cell: r => tr(r.channel) },
    { key: 'n', header: tr('邀请码'), align: 'right', cell: r => count(r.codes) },
    { key: 'reg', header: tr('注册'), align: 'right', cell: r => count(r.registered) },
    { key: 'use', header: tr('开始使用'), align: 'right', cell: r => tr('{0}（{1}）', count(r.used), percent(r.useRate)) },
    { key: 'pay', header: tr('付费'), align: 'right', cell: r => tr('{0}（{1}）', count(r.paid), percent(r.paidRate)) },
    { key: 'cost', header: tr('已发奖励'), align: 'right', cell: r => <Money v={r.rewardAmount} /> },
  ];
  return <Section flush><DataTable label={tr('按渠道')} columns={columns} rows={data?.data} rowKey={r => r.channel} loading={loading} error={err} onRetry={reload} empty={{ title: tr('还没有数据'), hint: tr('生成邀请码时填上渠道，这里就会按渠道统计。') }} /></Section>;
}

function RulesView() {
  const state = useData<List>('/platform/invites?kind=admin&pageSize=1');
  const d = useDraft<Rules>(state.data?.settings);
  const [saving, setSaving] = useState(false);
  const [err, setErr] = useState('');
  async function save() {
    if (!d.v) return;
    setSaving(true); setErr('');
    try { await api('/platform/settings/invite_rewards', 'PUT', d.v); d.commit(); state.reload(); } catch (e) { setErr(errText(e, tr('保存失败'))); } finally { setSaving(false); }
  }
  return (
    <Loaded state={state} lines={8}>{() => { const r = d.v; if (!r) return null; const num = (k: 'inviteeCredits' | 'inviterCredits' | 'inviterMaxRewards' | 'ipDailyLimit' | 'delayHours') => ({ min: 0, value: String(r[k]), onChange: (e: React.ChangeEvent<HTMLInputElement>) => d.set({ [k]: Number(e.target.value) }) }); return <>
      <Section>
        <FormSection title={tr('邀请好友')} description={tr('用户在“设置 → 邀请好友”里看到自己的邀请码。')}>
          <CheckRow label={tr('让用户邀请好友')} checked={r.personalCodes} onChange={personalCodes => d.set({ personalCodes })} />
        </FormSection>
        <FormSection title={tr('奖励')} description={tr('奖励会加到用户的积分，流水里写“邀请奖励”。')}>
          <FieldGrid>
            <Field label={tr('新用户注册就得')}><NumberInput prefix={currencySymbol()} step="0.01" {...num('inviteeCredits')} /></Field>
            <Field label={tr('邀请人得')}><NumberInput prefix={currencySymbol()} step="0.01" {...num('inviterCredits')} /></Field>
            <Field label={tr('什么时候发给邀请人')}><Select value={r.inviterTrigger} onChange={e => d.set({ inviterTrigger: e.target.value as Rules['inviterTrigger'] })} options={[['first_use', tr('新用户第一次使用后')], ['first_paid', tr('新用户第一次付费后')]]} /></Field>
            <Field label={tr('再等多久才发')} help={tr('填 0 表示马上发。')}><NumberInput unit={tr('小时')} step={1} {...num('delayHours')} /></Field>
            <Field label={tr('每个邀请人最多奖励')} help={tr('填 0 表示不限。')}><NumberInput unit={tr('次')} step={1} {...num('inviterMaxRewards')} /></Field>
          </FieldGrid>
        </FormSection>
        <FormSection title={tr('防止刷奖励')} description={tr('同一个邮箱只能领一次，删号重新注册也不再发。大小写、+ 标签和 Gmail 的点都算同一个邮箱。判为重复的注册，邀请人也没有奖励。')}>
          <Field label={tr('同一 IP 每天最多领奖')} help={tr('只限制用户自己的邀请码，填 0 表示不限。')} className="max-w-xs"><NumberInput unit={tr('次')} step={1} {...num('ipDailyLimit')} /></Field>
          <CheckRow label={tr('同一台设备只能领一次')} help={tr('要客户端上报设备编号才有效。')} checked={r.deviceOnce} onChange={deviceOnce => d.set({ deviceOnce })} />
        </FormSection>
      </Section>
      <SaveBar dirty={d.dirty} saving={saving} error={err} onSave={() => void save()} onReset={d.reset} />
    </>; }}</Loaded>
  );
}
