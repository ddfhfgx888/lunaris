// 管理后台 → 客服：工单一览、客服账号与权限、快捷回复、AI 客服与规则、客服操作记录。客服自己在 /app/support-desk 工作台里回复。
import { tr } from '../i18n';
import { useState } from 'react';
import { ArrowRight, Copy, ExternalLink, Image as ImageIcon, KeyRound, Pencil, Plus, Power, Trash2 } from 'lucide-react';
import { api, apiUpload, resolveApiUrl } from '../lib/api';
import { auditLabel } from '../lib/auditLabels';
import { copyText, showToast } from '../lib/copy';
import { currencySymbol } from '../lib/money';
import { useSubPage } from '../lib/adminNav';
import {
  Banner, CheckRow, confirmAction, Copyable, count, DataTable, errText, Field, FieldGrid, FilterSelect, FormSection, Loaded, moneyBrief, NumberInput, PageActions, percent, RowMenu, runAction, SaveBar, Section, Select, Sheet, SheetSection, StatRow, StatTile, StatusBadge, Tabs, Tag, TextArea, TextInput, TextLink, Toolbar, useData, useDraft, useTextFilter, When, type Column, type Tone,
} from './AdminUi';
import { Button } from './Button';
import { AgentAvatar, SUPPORT_CATS, SUPPORT_CAT_LABEL, SupportAvatarPickerModal, TemplateEditorModal, type GalleryItem, type GalleryStyle, type QuickReplyTemplate } from './SupportShared';

type PermSpec = { key: string; group: string; label: string; description: string; risk: 'low' | 'medium' | 'high' };
type RolePreset = { id: string; name: string; description: string; permissions: string[] };
type Agent = {
  id: string; username: string; displayName: string; avatarUrl?: string; pendingAvatarUrl?: string; pendingAvatarAt?: string | null; status: 'active' | 'disabled'; online: boolean; maxConcurrent: number;
  permissions: string[]; note: string; activeTickets?: number; lastLoginAt?: string | null; createdAt: string;
};
type SupportSettings = {
  enabled: boolean; guestEnabled: boolean; aiEnabled: boolean; aiRepliesBeforeHuman:number; guestAiEnabled: boolean; aiDailyPerVisitor: number; aiDailyTotal: number; aiDailyBudget: number; aiModel: string; welcomeMessage: string; workingHoursNote: string; knowledgeBase: string; aiAllowedTools: Record<string, boolean>;
  agentMaxCreditAdjust: number; agentMaxPlanDays: number; avatarRequireApproval: boolean; customAvatarGalleryUrl: string;
  emailInboundEnabled?: boolean; emailWebhookSecret?: string; hasEmailWebhookSecret?: boolean;
  supportFromEmail?: string; supportFromName?: string; resendApiKey?: string; hasResendApiKey?: boolean;
  emailIntentThreshold?: number; emailHumanNotifyTo?: string; emailAutoReplyEnabled?: boolean;
};
type Overview = { waitingHuman: number; openAI: number; openHuman: number; resolved7d: number; total7d: number; aiSelfHandleRate: number; onlineAgents: number; totalAgents: number; pendingAvatars?: number; aiReplies24h: number; aiGuestReplies24h: number; aiCost24h: number; deskUrl: string };
type Ticket = { id: string; ticketNo: string | number; userEmail?: string; guestEmail?: string; guestName?: string; source?: string; queue?: string; automationStatus?: string; subject: string; handlerMode: string; assignedAgentName?: string; status: string; lastMessageAt?: string | null };
type Log = { id: string | number; createdAt: string; agentName: string; action: string; targetUserEmail?: string; reason?: string };

const TICKET: Record<string, readonly [Tone, string]> = { waiting_human: ['warning', tr('等待客服')], open: ['info', tr('进行中')], resolved: ['success', tr('已解决')], closed: ['neutral', tr('已关闭')] };
const AUTO_BADGE: Record<string, readonly [Tone, string]> = {
  ai_handling: ['info', tr('AI 处理中')],
  pending_human: ['warning', tr('待人工接入')],
  human_handling: ['success', tr('人工处理中')],
  resolved: ['success', tr('已解决')],
  closed: ['neutral', tr('已关闭')],
};
const ADMIN_QUEUE: Record<string, string> = {
  billing: tr('账单与支付'),
  account: tr('账号与安全'),
  technical: tr('技术支持'),
  abuse: tr('风控与申诉'),
  sales: tr('商务与定制'),
  general: tr('常规咨询'),
};

/** 权限的名称与说明：接口只给中文，这里按 key 提供可翻译的文案；没有收录的原样显示 */
const PERMS: Record<string, readonly [string, string]> = {
  'ticket:view_all': [tr('查看全部工单'), tr('不勾选时只能看到等待接入的和自己负责的。')], 'ticket:reply': [tr('回复用户'), tr('也可以写只有客服能看到的备注。')],
  'ticket:assign': [tr('接入、转交和结束工单'), tr('也可以重新打开已经结束的工单。')], 'ticket:ai_toggle': [tr('在 AI 和人工之间切换'), tr('决定这个工单由谁回复。')],
  'user:read': [tr('查看用户资料和额度'), tr('邮箱、状态、套餐、用量限额和积分。')], 'user:view_orders': [tr('查看订单和兑换记录'), tr('最近的支付订单和用过的兑换码。')], 'user:view_usage': [tr('查看最近的请求'), tr('用量明细和报错，用来排查问题。')],
  'user:reset_limits': [tr('重置用量限额'), tr('把 5 小时和 7 天的已用量清零。')], 'user:adjust_credits': [tr('增减积分'), tr('每次不超过“规则”里的上限。')], 'user:manage_plan': [tr('送套餐或换套餐'), tr('每次不超过“规则”里的天数。')],
  'user:reset_password': [tr('重置用户密码'), tr('生成临时密码，用户登录后必须改掉。')], 'user:toggle_status': [tr('审核、停用和启用用户'), tr('停用后用户不能登录。')],
  'order:sync': [tr('向支付网关查单'), tr('确认已付款后会自动补发。')], 'code:issue_comp': [tr('发补偿兑换码'), tr('积分、套餐或重置卡，每次一张。')], 'kb:manage': [tr('管理快捷回复'), tr('新增、修改和删除大家共用的快捷回复。')],
};
const GROUPS: Record<string, string> = { ticket: tr('工单'), user: tr('用户'), order: tr('订单与补偿'), code: tr('订单与补偿'), kb: tr('快捷回复') };
const PRESETS: Record<string, string> = { l1: tr('初级客服'), l2: tr('高级客服'), lead: tr('客服主管') };
const RISK: Record<string, string> = { medium: tr('较敏感'), high: tr('敏感') };

const AI_TOOLS: { key: string; write?: boolean; label: string; help: string }[] = [
  { key: 'get_system_status', label: tr('查看可用模型、客户端版本和公告'), help: tr('用来回答“有哪些模型”“最新版本是多少”。') },
  { key: 'get_available_plans', label: tr('查看套餐和价格'), help: tr('包括限额和在售商品。') },
  { key: 'get_user_account_summary', label: tr('查看提问者自己的账户'), help: tr('套餐、用量、积分和最近 5 笔订单，看不到别人的。') },
  { key: 'toggle_extra_usage', write: true, label: tr('替用户打开或关闭“额外用量”'), help: tr('用户有积分但到了用量限额时有用。') },
  { key: 'update_user_preferences', write: true, label: tr('替用户改个人偏好'), help: tr('只限昵称、记忆和联网搜索。') },
  { key: 'sync_my_pending_order', write: true, label: tr('替用户查没到账的订单'), help: tr('支付网关确认付过款后会自动补发。') },
];

export function AdminSupport() {
  const [view, setView] = useSubPage(['tickets', 'agents', 'templates', 'settings', 'log'] as const);
  const overview = useData<Overview>('/platform/support/overview');
  const deskUrl = overview.data?.deskUrl || `${location.origin}/app/support-desk`;
  return (
    <>
      <PageActions><Button size="sm" onClick={() => copyText(deskUrl)}><Copy size={14} />{tr('复制客服工作台地址')}</Button><Button size="sm" onClick={() => window.open('/app/support-desk', '_blank')}><ExternalLink size={14} />{tr('打开客服工作台')}</Button></PageActions>
      <Tabs label={tr('客服')} value={view} onChange={setView} items={[{ id: 'tickets', label: tr('工单') }, { id: 'agents', label: tr('客服账号'), count: overview.data?.pendingAvatars || undefined }, { id: 'templates', label: tr('快捷回复') }, { id: 'settings', label: tr('AI 客服与规则') }, { id: 'log', label: tr('操作记录') }]} />
      {view === 'tickets' && <Tickets overview={overview.data} />}
      {view === 'agents' && <Agents deskUrl={deskUrl} onChanged={overview.reload} />}
      {view === 'templates' && <Templates />}
      {view === 'settings' && <Settings overview={overview.data} />}
      {view === 'log' && <Logs />}
    </>
  );
}

function Tickets({ overview: o }: { overview: Overview | null }) {
  const { data, err, loading, reload } = useData<{ data: Ticket[] }>('/platform/support/tickets');
  const [q, setQ] = useState('');
  const [status, setStatus] = useState('');
  const who = (t: Ticket) => t.userEmail || t.guestEmail || t.guestName || tr('访客');
  const rows = useTextFilter(data?.data.filter(t => !status || t.status === status), q, t => [String(t.ticketNo), who(t), t.subject, t.assignedAgentName]);
  const columns: Column<Ticket>[] = [
    { key: 'subject', header: tr('主题'), mobile: 'title', cell: t => <span className="inline-flex items-center gap-1.5 max-w-[340px]"><span className="truncate" title={t.subject}>{t.subject || tr('没有主题')}</span>{t.source === 'email' && <Tag>{tr('邮件')}</Tag>}</span> },
    { key: 'no', header: tr('单号'), hideBelow: 'lg', cell: t => `#${t.ticketNo}` },
    { key: 'user', header: tr('用户'), cell: who },
    { key: 'queue', header: tr('队列'), hideBelow: 'lg', cell: t => ADMIN_QUEUE[t.queue || 'general'] ?? t.queue ?? tr('常规咨询') },
    { key: 'by', header: tr('谁在处理'), cell: t => (t.handlerMode === 'ai' ? tr('AI 客服') : t.assignedAgentName || tr('还没人接')) },
    { key: 'at', header: tr('最近消息'), cell: t => <When at={t.lastMessageAt} /> },
    { key: 'status', header: tr('状态'), mobile: 'badge', cell: t => { const s = (t.automationStatus && AUTO_BADGE[t.automationStatus]) || TICKET[t.status] || ['neutral', t.status]; return <StatusBadge tone={s[0]}>{s[1]}</StatusBadge>; } },
  ];
  return (
    <>
      {o && <StatRow>
        <StatTile label={tr('等待客服接入')} value={count(o.waitingHuman)} tone={o.waitingHuman ? 'warning' : undefined} onClick={() => setStatus('waiting_human')} />
        <StatTile label={tr('进行中')} value={count(o.openAI + o.openHuman)} sub={tr('AI 在回 {0}，客服在回 {1}', count(o.openAI), count(o.openHuman))} />
        <StatTile label={tr('近 7 天由 AI 解决')} value={percent(o.total7d ? o.aiSelfHandleRate : null, 0)} sub={tr('近 7 天共 {0} 单', count(o.total7d))} />
        <StatTile label={tr('在线客服')} value={count(o.onlineAgents)} unit={tr('/ {0} 人', count(o.totalAgents))} />
      </StatRow>}
      <Section flush>
        <Toolbar search={{ value: q, onChange: setQ, placeholder: tr('搜索单号、用户或主题') }} onReset={q || status ? () => { setQ(''); setStatus(''); } : undefined}>
          <FilterSelect label={tr('状态')} value={status} onChange={setStatus} options={[['', tr('全部')], ...Object.entries(TICKET).map(([k, v]) => [k, v[1]] as const)]} />
        </Toolbar>
        <DataTable label={tr('工单')} columns={columns} rows={rows} rowKey={t => t.id} loading={loading} error={err} onRetry={reload} rowTone={t => (t.status === 'waiting_human' ? 'warning' : undefined)} empty={{ title: q || status ? tr('没有符合条件的工单') : tr('还没有工单') }} footer={tr('只列出最近的工单。要回复用户，请打开客服工作台。')} />
      </Section>
    </>
  );
}

// ---------- 客服账号 ----------

type AgentsResp = { data: Agent[]; permissions: PermSpec[]; presets: RolePreset[] };

function Agents({ deskUrl, onChanged }: { deskUrl: string; onChanged: () => void }) {
  const { data, err, loading, reload } = useData<AgentsResp>('/platform/support/agents');
  const [edit, setEdit] = useState<{ row?: Agent } | null>(null);
  const [avatarOf, setAvatarOf] = useState<Agent | null>(null);
  const [secret, setSecret] = useState<{ name: string; password: string } | null>(null);
  const changed = () => { reload(); onChanged(); };
  const pending = (data?.data ?? []).filter(a => a.pendingAvatarUrl);

  async function resetPw(a: Agent) {
    if (!(await confirmAction({ action: tr('重置密码'), target: tr('{0}（{1}）', a.displayName, a.username), effects: [tr('旧密码马上失效，正在登录的设备会退出。'), tr('新密码只显示一次。')] }))) return;
    await runAction(async () => { const r = await api<{ password: string }>(`/platform/support/agents/${a.id}/reset-password`, 'POST', {}); setSecret({ name: a.username, password: r.password }); });
  }
  async function toggle(a: Agent) {
    const on = a.status === 'active';
    if (on && !(await confirmAction({ action: tr('停用账号'), target: tr('{0}（{1}）', a.displayName, a.username), effects: [tr('马上退出登录，也不能再登录工作台。'), a.activeTickets ? tr('手上还有 {0} 个没结束的工单，需要别人接手。', a.activeTickets) : tr('之后可以重新启用。')], danger: false }))) return;
    if (await runAction(() => api(`/platform/support/agents/${a.id}`, 'PATCH', { status: on ? 'disabled' : 'active' }), on ? tr('已停用') : tr('已启用'))) changed();
  }
  async function remove(a: Agent) {
    if (!(await confirmAction({ action: tr('删除账号'), target: tr('{0}（{1}）', a.displayName, a.username), effects: [tr('不能恢复，操作记录会保留。'), a.activeTickets ? tr('手上还有 {0} 个没结束的工单。', a.activeTickets) : ''].filter(Boolean) }))) return;
    if (await runAction(() => api(`/platform/support/agents/${a.id}`, 'DELETE'), tr('已删除'))) changed();
  }
  const review = async (a: Agent, ok: boolean) => { if (await runAction(() => api(`/platform/support/agents/${a.id}/avatar/${ok ? 'approve' : 'reject'}`, 'POST', {}), ok ? tr('已换成新头像') : tr('已拒绝'))) changed(); };

  const columns: Column<Agent>[] = [
    { key: 'name', header: tr('客服'), mobile: 'title', cell: a => <span className="inline-flex items-center gap-2.5"><AgentAvatar src={a.avatarUrl} name={a.displayName} size={32} /><span>{a.displayName}<span className="block text-xs font-normal text-[var(--lx-text-2)]">{a.username}</span></span></span> },
    { key: 'load', header: tr('手上的工单'), align: 'right', cell: a => <>{count(a.activeTickets ?? 0)}<span className="text-[var(--lx-text-2)]"> / {count(a.maxConcurrent)}</span></> },
    { key: 'perm', header: tr('权限'), cell: a => { const p = data?.presets.find(x => x.permissions.length === a.permissions.length && x.permissions.every(k => a.permissions.includes(k))); return p ? PRESETS[p.id] ?? p.name : tr('自定义，{0} 项', a.permissions.length); } },
    { key: 'note', header: tr('备注'), hideBelow: 'xl', cell: a => <span className="block max-w-[200px] truncate" title={a.note}>{a.note || '—'}</span> },
    { key: 'login', header: tr('最近登录'), hideBelow: 'lg', cell: a => <When at={a.lastLoginAt} /> },
    { key: 'status', header: tr('状态'), mobile: 'badge', cell: a => (a.status === 'disabled' ? <StatusBadge>{tr('已停用')}</StatusBadge> : a.online ? <StatusBadge tone="success">{tr('在线')}</StatusBadge> : <StatusBadge>{tr('离线')}</StatusBadge>) },
  ];
  return (
    <>
      <PageActions><Button size="sm" variant="primary" disabled={!data} onClick={() => setEdit({})}><Plus size={15} />{tr('新建客服账号')}</Button></PageActions>
      {secret && <Banner tone="success" title={tr('{0} 的密码（只显示这一次）：', secret.name)} onClose={() => setSecret(null)}><Copyable text={secret.password} /><span className="block">{tr('登录地址：{0}', deskUrl)}</span></Banner>}
      {pending.length > 0 && <Section title={tr('等待审核的头像')} description={tr('通过后，用户会看到新头像。')}><ul className="flex flex-col divide-y divide-[var(--lx-border)]">{pending.map(a => (
        <li key={a.id} className="flex flex-wrap items-center gap-3 py-3 first:pt-0 last:pb-0"><AgentAvatar src={a.avatarUrl} name={a.displayName} size={40} /><ArrowRight size={15} aria-hidden className="text-[var(--lx-text-2)]" /><img src={resolveApiUrl(a.pendingAvatarUrl || '')} alt={tr('{0} 的新头像', a.displayName)} className="w-12 h-12 rounded-full object-cover" /><span className="flex-1 min-w-0 text-sm truncate">{a.displayName}</span><Button size="sm" variant="ghost" onClick={() => void review(a, false)}>{tr('拒绝')}</Button><Button size="sm" onClick={() => void review(a, true)}>{tr('通过')}</Button></li>
      ))}</ul></Section>}
      <Section flush>
        <DataTable label={tr('客服账号')} columns={columns} rows={data?.data} rowKey={a => a.id} loading={loading} error={err} onRetry={reload} onRowClick={a => setEdit({ row: a })}
          empty={{ title: tr('还没有客服账号'), hint: tr('客服账号和普通用户分开，只能登录客服工作台。') }}
          rowActions={a => <RowMenu items={[
            { label: tr('编辑和权限'), icon: <Pencil size={15} />, onClick: () => setEdit({ row: a }) }, { label: tr('换头像'), icon: <ImageIcon size={15} />, onClick: () => setAvatarOf(a) },
            { label: a.status === 'active' ? tr('停用') : tr('启用'), icon: <Power size={15} />, onClick: () => void toggle(a) }, { label: tr('重置密码'), icon: <KeyRound size={15} />, danger: true, onClick: () => void resetPw(a) }, { label: tr('删除'), icon: <Trash2 size={15} />, danger: true, onClick: () => void remove(a) },
          ]} />} />
      </Section>
      {edit && data && <AgentEditor row={edit.row} permissions={data.permissions} presets={data.presets} onClose={() => setEdit(null)} onSaved={s => { setEdit(null); if (s) setSecret(s); changed(); }} />}
      {avatarOf && <SupportAvatarPickerModal title={tr('换头像：{0}', avatarOf.displayName)} currentUrl={avatarOf.avatarUrl} pendingUrl={avatarOf.pendingAvatarUrl} requireApproval={false} onClose={() => setAvatarOf(null)}
        fetchGallery={(style, seed) => api<{ styles: GalleryStyle[]; items: GalleryItem[]; error?: string }>(`/platform/support/avatar-gallery?style=${encodeURIComponent(style)}&seed=${encodeURIComponent(seed)}`)}
        onUploadFile={async file => { const fd = new FormData(); fd.append('file', file); const r = await apiUpload<{ avatarUrl?: string }>(`/platform/support/agents/${avatarOf.id}/avatar`, fd); changed(); return r; }}
        onSelectUrl={async url => { const r = await api<{ avatarUrl?: string }>(`/platform/support/agents/${avatarOf.id}/avatar/from-url`, 'POST', { url }); changed(); return r; }} />}
    </>
  );
}

function AgentEditor({ row, permissions, presets, onClose, onSaved }: { row?: Agent; permissions: PermSpec[]; presets: RolePreset[]; onClose: () => void; onSaved: (secret?: { name: string; password: string }) => void }) {
  const [base] = useState(() => ({ username: row?.username ?? '', displayName: row?.displayName ?? '', password: '', max: String(row?.maxConcurrent ?? 20), note: row?.note ?? '', perms: row?.permissions ?? presets[0]?.permissions ?? [] }));
  const [f, setF] = useState(base);
  const [err, setErr] = useState('');
  const [busy, setBusy] = useState(false);
  const set = (p: Partial<typeof base>) => setF(x => ({ ...x, ...p }));
  const preset = presets.find(p => p.permissions.length === f.perms.length && p.permissions.every(k => f.perms.includes(k)));
  const groups = new Map<string, PermSpec[]>();
  for (const p of permissions) { const g = GROUPS[p.key.split(':')[0]] ?? p.group; groups.set(g, [...(groups.get(g) ?? []), p]); }
  async function save() {
    setBusy(true); setErr('');
    const body = { displayName: f.displayName.trim(), maxConcurrent: Math.max(1, Number(f.max) || 20), permissions: f.perms, note: f.note.trim() };
    try {
      if (row) { await api(`/platform/support/agents/${row.id}`, 'PATCH', body); onSaved(); return; }
      const r = await api<Agent & { generatedPassword?: string }>('/platform/support/agents', 'POST', { ...body, username: f.username.trim(), password: f.password });
      onSaved(r.generatedPassword ? { name: f.username.trim(), password: r.generatedPassword } : undefined);
    } catch (e) { setErr(errText(e, tr('保存失败'))); } finally { setBusy(false); }
  }
  return (
    <Sheet title={row ? row.displayName : tr('新建客服账号')} subtitle={row?.username} size="lg" onClose={onClose} dirty={!busy && JSON.stringify(f) !== JSON.stringify(base)} onSubmit={() => void save()}
      footer={<>{err && <span role="alert" className="flex-1 text-sm text-[var(--lx-danger-text)]">{err}</span>}<Button variant="ghost" onClick={onClose}>{tr('取消')}</Button><Button type="submit" variant="primary" disabled={busy}>{busy ? tr('正在保存…') : row ? tr('保存') : tr('创建账号')}</Button></>}>
      <FieldGrid>
        {!row && <Field label={tr('登录账号')} help={tr('3–32 位字母、数字或 . _ -，之后不能改。')} required><TextInput value={f.username} onChange={e => set({ username: e.target.value })} required minLength={3} maxLength={32} autoComplete="off" /></Field>}
        <Field label={tr('显示名称')} help={tr('用户会看到这个名字。')} required><TextInput value={f.displayName} onChange={e => set({ displayName: e.target.value })} required /></Field>
        {!row && <Field label={tr('初始密码')} help={tr('至少 8 位。不填就自动生成，创建后显示一次。')} optional><TextInput type="password" autoComplete="new-password" minLength={8} value={f.password} onChange={e => set({ password: e.target.value })} /></Field>}
        <Field label={tr('最多同时接待')}><NumberInput unit={tr('个工单')} min={1} max={500} step={1} value={f.max} onChange={e => set({ max: e.target.value })} /></Field>
      </FieldGrid>
      <Field label={tr('备注')} help={tr('只有管理员能看到。')} optional><TextInput value={f.note} onChange={e => set({ note: e.target.value })} /></Field>
      <SheetSection title={tr('权限')} actions={<span className="text-xs text-[var(--lx-text-2)]">{tr('选了 {0} 项，共 {1} 项', f.perms.length, permissions.length)}</span>}>
        <Field label={tr('按角色选')} help={tr('选好后还可以在下面逐项调整。')}><Select value={preset?.id ?? ''} onChange={e => { const p = presets.find(x => x.id === e.target.value); if (p) set({ perms: [...p.permissions] }); }}>{!preset && <option value="">{tr('自定义')}</option>}{presets.map(p => <option key={p.id} value={p.id}>{PRESETS[p.id] ?? p.name}</option>)}</Select></Field>
        <div className="mt-5 flex flex-col gap-5">{[...groups].map(([g, list]) => <fieldset key={g} className="flex flex-col gap-3"><legend className="text-[13px] font-medium mb-3">{g}</legend>{list.map(p => { const t = PERMS[p.key] ?? [p.label, p.description]; return <CheckRow key={p.key} label={<span className="inline-flex flex-wrap items-center gap-2">{t[0]}{RISK[p.risk] && <Tag>{RISK[p.risk]}</Tag>}</span>} help={t[1]} checked={f.perms.includes(p.key)} onChange={on => set({ perms: on ? [...f.perms, p.key] : f.perms.filter(k => k !== p.key) })} />; })}</fieldset>)}</div>
      </SheetSection>
    </Sheet>
  );
}

// ---------- 快捷回复 ----------

function Templates() {
  const { data, err, loading, reload } = useData<{ data: QuickReplyTemplate[] }>('/platform/support/quick-replies');
  const [cat, setCat] = useState('');
  const [q, setQ] = useState('');
  const [edit, setEdit] = useState<{ row: QuickReplyTemplate | null } | null>(null);
  const rows = useTextFilter(data?.data.filter(t => !cat || t.category === cat), q, t => [t.title, t.shortcut, t.content]);
  async function restore() {
    await runAction(async () => { const r = await api<{ added: number }>('/platform/support/quick-replies/restore-presets', 'POST'); showToast(r.added > 0 ? tr('补上了 {0} 条自带的快捷回复', r.added) : tr('自带的快捷回复都在，没有缺少')); reload(); });
  }
  async function remove(t: QuickReplyTemplate) {
    if (!(await confirmAction({ action: tr('删除快捷回复'), target: t.title, effects: [t.isPreset ? tr('所有客服都不能再用。之后可以用“补回自带的”恢复。') : tr('所有客服都不能再用，而且不能恢复。')] }))) return;
    if (await runAction(() => api(`/platform/support/quick-replies/${t.id}`, 'DELETE'), tr('已删除'))) reload();
  }
  const columns: Column<QuickReplyTemplate>[] = [
    { key: 'title', header: tr('标题'), mobile: 'title', cell: t => <span className="inline-flex items-center gap-2">{t.title}{t.isPreset && <Tag>{tr('自带')}</Tag>}</span> },
    { key: 'content', header: tr('内容'), wrap: true, cell: t => <span className="line-clamp-2 text-[var(--lx-text-2)] max-w-[520px]">{t.content}</span> },
    { key: 'key', header: tr('快捷词'), cell: t => (t.shortcut ? <span className="font-mono text-[12.5px]">{t.shortcut}</span> : '—') },
    { key: 'cat', header: tr('分类'), hideBelow: 'lg', cell: t => SUPPORT_CAT_LABEL[t.category] || t.category },
  ];
  return (
    <>
      <PageActions><Button size="sm" variant="primary" onClick={() => setEdit({ row: null })}><Plus size={15} />{tr('新建快捷回复')}</Button></PageActions>
      <Section flush>
        <Toolbar search={{ value: q, onChange: setQ, placeholder: tr('搜索标题、快捷词或内容') }} onReset={q || cat ? () => { setQ(''); setCat(''); } : undefined} actions={<TextLink onClick={() => void restore()}>{tr('补回自带的')}</TextLink>}>
          <FilterSelect label={tr('分类')} value={cat} onChange={setCat} options={[['', tr('全部')], ...(SUPPORT_CATS as [string, string][])]} />
        </Toolbar>
        <DataTable label={tr('快捷回复')} columns={columns} rows={rows} rowKey={t => t.id} loading={loading} error={err} onRetry={reload} onRowClick={t => setEdit({ row: t })}
          empty={{ title: q || cat ? tr('没有符合条件的快捷回复') : tr('还没有快捷回复') }} footer={tr('发送时，花括号里的昵称、工单号会自动换成真实内容，其余的由客服填写。')}
          rowActions={t => <RowMenu items={[{ label: tr('编辑'), icon: <Pencil size={15} />, onClick: () => setEdit({ row: t }) }, { label: tr('删除'), icon: <Trash2 size={15} />, danger: true, onClick: () => void remove(t) }]} />} />
      </Section>
      {edit && <TemplateEditorModal initial={edit.row} onClose={() => setEdit(null)} onSave={async p => { await api(edit.row ? `/platform/support/quick-replies/${edit.row.id}` : '/platform/support/quick-replies', edit.row ? 'PATCH' : 'POST', p); showToast(tr('已保存')); reload(); }} />}
    </>
  );
}

// ---------- AI 客服与规则 ----------

function Settings({ overview: o }: { overview: Overview | null }) {
  const state = useData<SupportSettings>('/platform/support/settings');
  const models = useData<{ data: { slug: string; displayName: string; enabled: boolean; capabilities: string[] }[] }>('/platform/models');
  const d = useDraft<SupportSettings>(state.data);
  const [saving, setSaving] = useState(false);
  const [err, setErr] = useState('');
  const chat = (models.data?.data ?? []).filter(m => m.enabled && !['transcription', 'tts', 'image_gen', 'video_gen'].some(c => m.capabilities.includes(c)));
  async function save() {
    if (!d.v) return;
    if (!(d.v.agentMaxCreditAdjust > 0) || !(d.v.agentMaxPlanDays >= 1)) { setErr(tr('客服的上限要大于 0')); return; }
    if (!(d.v.aiDailyPerVisitor >= 1) || !(d.v.aiDailyTotal >= 1) || !(d.v.aiDailyBudget > 0)) { setErr(tr('AI 客服的每天上限要大于 0')); return; }
    setSaving(true); setErr('');
    try { await api('/platform/support/settings', 'PUT', d.v); d.commit(); state.reload(); } catch (e) { setErr(errText(e, tr('保存失败'))); } finally { setSaving(false); }
  }
  return (
    <Loaded state={state} lines={10}>{() => { const c = d.v; if (!c) return null; return <>
      <Section>
        <FormSection title={tr('客服入口')}>
          <CheckRow label={tr('显示“联系客服”')} help={tr('应用、登录页和官网都会显示。')} checked={c.enabled} onChange={enabled => d.set({ enabled })} />
          <CheckRow label={tr('没有登录也能咨询')} checked={c.guestEnabled} disabled={!c.enabled} onChange={guestEnabled => d.set({ guestEnabled })} />
          <Field label={tr('欢迎语')}><TextInput value={c.welcomeMessage} onChange={e => d.set({ welcomeMessage: e.target.value })} /></Field>
          <Field label={tr('等待人工时的提示')} help={tr('可以写上工作时间。')}><TextInput value={c.workingHoursNote} onChange={e => d.set({ workingHoursNote: e.target.value })} /></Field>
        </FormSection>
        <FormSection title={tr('AI 客服')} description={tr('先由 AI 回答，用户随时可以转人工。退款、改积分、送套餐、重置密码和停用账号只能由客服来做。')}>
          <CheckRow label={tr('先由 AI 回复')} checked={c.aiEnabled} onChange={aiEnabled => d.set({ aiEnabled })} />
          <CheckRow label={tr('没有登录的访客也先由 AI 回复')} help={tr('关闭后，访客直接排队等客服。')} checked={c.guestAiEnabled} disabled={!c.aiEnabled || !c.guestEnabled} onChange={guestAiEnabled => d.set({ guestAiEnabled })} />
          <FieldGrid cols={3}>
            <Field label={tr('主动转人工前的 AI 回复数')} help={tr('0 允许直接转人工。高风险事项或服务异常仍可自动转接。')}><NumberInput min={0} max={10} step={1} value={c.aiRepliesBeforeHuman??0} onChange={e=>d.set({aiRepliesBeforeHuman:Number(e.target.value)})}/></Field>
            <Field label={tr('每人每天')} help={tr('访客按 IP 计算。')}><NumberInput unit={tr('次')} min={1} step={1} value={c.aiDailyPerVisitor || ''} onChange={e => d.set({ aiDailyPerVisitor: Number(e.target.value) })} /></Field>
            <Field label={tr('全站每天')}><NumberInput unit={tr('次')} min={1} step={1} value={c.aiDailyTotal || ''} onChange={e => d.set({ aiDailyTotal: Number(e.target.value) })} /></Field>
            <Field label={tr('全站每天花费')}><NumberInput prefix={currencySymbol()} min={0.01} step="any" value={c.aiDailyBudget || ''} onChange={e => d.set({ aiDailyBudget: Number(e.target.value) })} /></Field>
          </FieldGrid>
          <p className="text-xs text-[var(--lx-text-2)] leading-relaxed">{tr('按最近 24 小时计算。全站的上限对访客和登录用户分别算，用完后自动转人工。')}{o && tr('最近 24 小时 AI 回复了 {0} 次，其中访客 {1} 次，花费 {2}。', count(o.aiReplies24h), count(o.aiGuestReplies24h), moneyBrief(o.aiCost24h))}</p>
          <Field label={tr('用哪个模型')}><Select value={c.aiModel} onChange={e => d.set({ aiModel: e.target.value })}><option value="">{tr('跟随平台默认的对话模型')}</option>{c.aiModel && !chat.some(m => m.slug === c.aiModel) && <option value={c.aiModel}>{c.aiModel}</option>}{chat.map(m => <option key={m.slug} value={m.slug}>{m.displayName}</option>)}</Select></Field>
          <Field label={tr('AI 需要知道的内容')} help={tr('例如退款规则、兑换码怎么用、常见报错怎么处理。')} optional><TextArea rows={7} value={c.knowledgeBase} onChange={e => d.set({ knowledgeBase: e.target.value })} /></Field>
        </FormSection>
        <FormSection title={tr('AI 可以做什么')} description={tr('只能查看或修改正在提问的用户自己的内容。')}>
          {AI_TOOLS.map(t => <CheckRow key={t.key} label={<span className="inline-flex flex-wrap items-center gap-2">{t.label}{t.write && <Tag>{tr('会修改')}</Tag>}</span>} help={t.help} checked={c.aiAllowedTools?.[t.key] !== false} onChange={on => d.set({ aiAllowedTools: { ...c.aiAllowedTools, [t.key]: on } })} />)}
        </FormSection>
        <FormSection title={tr('客服的上限')} description={tr('有相应权限的客服，每次操作不能超过这里的数。')}>
          <FieldGrid>
            <Field label={tr('每次增减积分')}><NumberInput prefix={currencySymbol()} min={1} max={100000} step="any" value={c.agentMaxCreditAdjust || ''} onChange={e => d.set({ agentMaxCreditAdjust: Number(e.target.value) })} /></Field>
            <Field label={tr('每次送套餐')}><NumberInput unit={tr('天')} min={1} max={3650} step={1} value={c.agentMaxPlanDays || ''} onChange={e => d.set({ agentMaxPlanDays: Number(e.target.value) })} /></Field>
          </FieldGrid>
        </FormSection>
        <FormSection title={tr('邮件客服自动化（Cloudflare Email Worker + Resend）')} description={tr('接收发往 support@lunariscloud.com 的入站邮件，自动意图分类、队列分流、AI 知识库回信，并在人工回复时沿原线程经 Resend 发送。')}>
          <CheckRow label={tr('启用邮件客服自动化')} checked={!!c.emailInboundEnabled} onChange={emailInboundEnabled => d.set({ emailInboundEnabled })} />
          <CheckRow label={tr('AI 处理与转人工确认时自动发送回信')} checked={c.emailAutoReplyEnabled !== false} onChange={emailAutoReplyEnabled => d.set({ emailAutoReplyEnabled })} />
          <Field label={tr('入站 Webhook 地址')} help={tr('将此地址填入 Cloudflare Email Worker 的 LUNARIS_WEBHOOK_URL。')}>
            <Copyable text={`${location.origin}/api/webhooks/email-inbound`} />
          </Field>
          <FieldGrid cols={2}>
            <Field label={tr('客服发件/回复地址')}><TextInput value={c.supportFromEmail ?? 'support@lunariscloud.com'} onChange={e => d.set({ supportFromEmail: e.target.value })} placeholder="support@lunariscloud.com" /></Field>
            <Field label={tr('发件人名称')}><TextInput value={c.supportFromName ?? 'Lunaris Support'} onChange={e => d.set({ supportFromName: e.target.value })} placeholder="Lunaris Support" /></Field>
          </FieldGrid>
          <FieldGrid cols={2}>
            <Field label={tr('Webhook HMAC-SHA256 密钥')} help={c.hasEmailWebhookSecret ? tr('已配置（留空保持不变）') : tr('需与 Worker 的 LUNARIS_WEBHOOK_SECRET 一致')}>
              <TextInput type="password" value={c.emailWebhookSecret ?? ''} onChange={e => d.set({ emailWebhookSecret: e.target.value })} placeholder={c.hasEmailWebhookSecret ? '••••••••' : tr('输入 32+ 位随机密钥')} />
            </Field>
            <Field label={tr('Resend API Key（可选）')} help={c.hasResendApiKey ? tr('已配置（留空保持不变）') : tr('留空时自动复用「系统 -> 设置 -> 邮件」中的 Resend SMTP')}>
              <TextInput type="password" value={c.resendApiKey ?? ''} onChange={e => d.set({ resendApiKey: e.target.value })} placeholder={c.hasResendApiKey ? 're_••••••••' : 're_...'} />
            </Field>
          </FieldGrid>
          <FieldGrid cols={2}>
            <Field label={tr('转人工意图置信度阈值')} help={tr('0.1 - 1.0，默认 0.75。高于该值且命中高风险意图时直接转人工。')}>
              <NumberInput min={0.1} max={1} step={0.05} value={c.emailIntentThreshold ?? 0.75} onChange={e => d.set({ emailIntentThreshold: Number(e.target.value) })} />
            </Field>
            <Field label={tr('转人工提醒邮箱（可选）')} help={tr('工单进入待人工队列或客户回复人工工单时发送提醒。')} optional>
              <TextInput type="email" value={c.emailHumanNotifyTo ?? ''} onChange={e => d.set({ emailHumanNotifyTo: e.target.value })} placeholder="ops@lunariscloud.com" />
            </Field>
          </FieldGrid>
        </FormSection>
        <FormSection title={tr('客服头像')}>
          <CheckRow label={tr('客服换头像要先审核')} help={tr('打开后，新头像会出现在“客服账号”里等你通过。')} checked={!!c.avatarRequireApproval} onChange={avatarRequireApproval => d.set({ avatarRequireApproval })} />
          <Field label={tr('自己的头像库地址')} help={tr('返回图片或 JSON 图片列表的接口。不填就用自带的头像库。')} optional><TextInput type="url" value={c.customAvatarGalleryUrl ?? ''} onChange={e => d.set({ customAvatarGalleryUrl: e.target.value })} placeholder="https://…" /></Field>
        </FormSection>
      </Section>
      <SaveBar dirty={d.dirty} saving={saving} error={err} onSave={() => void save()} onReset={() => { d.reset(); setErr(''); }} />
    </>; }}</Loaded>
  );
}

function Logs() {
  const { data, err, loading, reload } = useData<{ data: Log[] }>('/platform/support/audit');
  const [q, setQ] = useState('');
  const rows = useTextFilter(data?.data, q, l => [l.agentName, l.targetUserEmail, l.reason, auditLabel(l.action)]);
  const columns: Column<Log>[] = [
    { key: 'act', header: tr('做了什么'), mobile: 'title', cell: l => auditLabel(l.action) ?? l.action },
    { key: 'who', header: tr('客服'), cell: l => l.agentName },
    { key: 'user', header: tr('用户'), cell: l => l.targetUserEmail || '—' },
    { key: 'why', header: tr('原因'), wrap: true, cell: l => l.reason || '—' },
    { key: 'at', header: tr('时间'), cell: l => <When at={l.createdAt} /> },
  ];
  return <Section flush><Toolbar search={{ value: q, onChange: setQ, placeholder: tr('搜索客服、用户或原因') }} /><DataTable label={tr('操作记录')} columns={columns} rows={rows} rowKey={l => l.id} loading={loading} error={err} onRetry={reload} empty={{ title: q ? tr('没有符合条件的记录') : tr('还没有记录') }} /></Section>;
}
