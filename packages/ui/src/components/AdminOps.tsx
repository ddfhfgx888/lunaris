// 管理后台：用户、团队、运行状态、审计日志。
import { tr } from '../i18n';
import { roleText } from '../lib/roles';
import { useCallback, useEffect, useRef, useState } from 'react';
import { Plus } from 'lucide-react';
import { api, ApiError, apiRaw } from '../lib/api';
import { showToast } from '../lib/copy';
import { useAdminNav } from '../lib/adminNav';
import { auditLabel } from '../lib/auditLabels';
import { TeamsAdmin } from './AdminTeams';
import { MiniWindow, PlanTag, USER_ROLE, USER_STATUS, UserDetailDrawer, useUserActions, type PlanBrief, type WinBrief } from './AdminSubs';
import {
  Banner, CheckRow, confirmAction, count, DangerButton, DangerRow, DangerZone, DataTable, DateRange, errText, Field, FilterSelect, KeyValue, Loaded, MiniTable, Money, NumberInput, PageActions,
  percent, RowMenu, runAction, SaveRow, Section, Sheet, SheetSection, StatRow, StatTile, StatusBadge, Tag, TextInput, Toolbar, useData, useDebounced, useDraft, useTextFilter, When, type Column,
} from './AdminUi';
import { Button } from './Button';
import { Avatar } from './ui';

/** 带鉴权地取一个 CSV 并交给浏览器保存（接口会校验管理员身份，不能用普通链接）。 */
export async function downloadCsv(path: string, name: string) {
  try {
    const r = await apiRaw(path);
    if (!r.ok) throw new ApiError(r.status, 'export', tr('导出失败'));
    const a = document.createElement('a');
    a.href = URL.createObjectURL(await r.blob());
    a.download = name;
    a.click();
    setTimeout(() => URL.revokeObjectURL(a.href), 10_000);
  } catch (e) { showToast(e instanceof ApiError ? e.message : tr('导出失败'), 'err'); }
}

// ---------- 运行状态 ----------

type Sys = {
  version: string; startedAt: string; uptimeSeconds: number;
  db: { ok: boolean; pingMs: number; conns: number; inUse: number; idle: number; maxConns: number };
  runtime: { goVersion: string; goroutines: number; heapMB: number; sysMB: number; gcCycles: number; cpus: number };
  counts: { users: number; teamOrgs: number; chats: number; messages: number };
  channels: { active: number; disabled: number };
  nodes: { ok: number; down: number; disabled: number };
  last24h: { requests: number; failedRequests: number; generations: number; failedGenerations: number };
  backup: { configured: boolean; error?: string; latestFile?: string; latestAt?: string; ageHours?: number };
};

const uptime = (s: number) => { const d = Math.floor(s / 86400), h = Math.floor((s % 86400) / 3600), m = Math.floor((s % 3600) / 60); return d ? tr('{0} 天 {1} 小时', d, h) : h ? tr('{0} 小时 {1} 分钟', h, m) : tr('{0} 分钟', m); };
const rate = (a: number, b: number) => (b ? percent(a / b) : '—');

type ReleaseInfo = { state:string; current:string; latest:string; label:string; checked:number };
export function UpdatePanel(){
  const check=useData<ReleaseInfo>('/platform/updates');
  const d=check.data;
  if(!d)return null;
  const labels:Record<string,string>={disabled:tr('未配置宿主机更新服务'),offline:tr('更新服务离线'),current:tr('已是最新版本'),available:tr('有可用更新'),queued:tr('等待升级'),installing:tr('正在升级'),failed:tr('升级检查或执行失败，请查看宿主机日志')};
  const tone = d.state==='current'?'success':d.state==='available'?'warning':d.state==='failed'?'danger':'neutral';
  return <Section title={tr('服务端更新')} actions={<div className="flex items-center gap-2">
    <Button size="sm" variant="quiet" onClick={check.reload}>{tr('刷新')}</Button>
    {d.state==='available'&&<Button size="sm" variant="primary" onClick={async()=>{
      if(!window.confirm(tr('备份后升级到 {0}？服务将短暂中断。',d.label)))return;
      await runAction(()=>api('/platform/updates','POST',{latest:d.latest}),tr('已提交升级任务'));check.reload();
    }}>{tr('备份并升级')}</Button>}
  </div>}><div className="flex flex-wrap gap-3 items-center text-sm">
    <StatusBadge tone={tone}>{labels[d.state] ?? d.state}</StatusBadge>
    {d.label && <code className="px-2 py-0.5 rounded bg-[var(--lx-hover)] text-xs break-all">{d.label}</code>}
    {d.checked>0&&<time className="text-xs text-[var(--lx-text-2)]">{new Date(d.checked*1000).toLocaleString()}</time>}
  </div></Section>;
}
export function SystemAdmin() {
  const state = useData<Sys>('/platform/system');
  const nav = useAdminNav();
  const { reload } = state;
  useEffect(() => { const t = setInterval(reload, 15_000); return () => clearInterval(t); }, [reload]);
  return (
    <Loaded state={state} lines={8}>{d => {
      const b = d.backup;
      const stale = b.configured && !b.error && (b.ageHours ?? 0) > 36;
      const problems = [
        !d.db.ok && <Banner key="db" tone="danger" title={tr('数据库连不上。')}>{tr('用户现在无法正常使用。')}</Banner>,
        d.channels.active === 0 && <Banner key="ch" tone="danger" title={tr('没有启用的渠道。')} action={<Button size="sm" onClick={() => nav.goto('models')}>{tr('去启用')}</Button>}>{tr('用户无法对话。')}</Banner>,
        d.nodes.down > 0 && <Banner key="node" tone="warning" title={tr('{0} 个沙箱节点连不上。', d.nodes.down)} action={<Button size="sm" onClick={() => nav.goto('sandbox')}>{tr('查看节点')}</Button>} />,
        b.configured && b.error && <Banner key="be" tone="warning" title={tr('读不到备份信息。')}>{tr(b.error)}</Banner>,
        stale && <Banner key="bs" tone="warning" title={tr('超过 36 小时没有新备份。')}>{tr('请检查备份任务。')}</Banner>,
      ].filter(Boolean);
      return (
        <>
          <UpdatePanel/>
          {problems.length ? <div className="flex flex-col gap-2">{problems}</div> : <Banner tone="success" title={tr('服务运行正常。')}>{tr('数据库、渠道和节点都可用。')}</Banner>}
          <Section title={tr('近 24 小时')} flush>
            <div className="[&>div]:rounded-none [&>div]:border-x-0 [&>div]:border-b-0"><StatRow>
              <StatTile label={tr('对话请求')} value={count(d.last24h.requests)} unit={tr('次')} />
              <StatTile label={tr('失败的请求')} value={count(d.last24h.failedRequests)} unit={tr('次')} sub={tr('占 {0}', rate(d.last24h.failedRequests, d.last24h.requests))} tone={d.last24h.failedRequests / Math.max(1, d.last24h.requests) > 0.1 ? 'danger' : undefined} />
              <StatTile label={tr('图片与视频生成')} value={count(d.last24h.generations)} unit={tr('次')} />
              <StatTile label={tr('失败的生成')} value={count(d.last24h.failedGenerations)} unit={tr('次')} sub={tr('占 {0}', rate(d.last24h.failedGenerations, d.last24h.generations))} />
            </StatRow></div>
          </Section>
          <div className="grid lg:grid-cols-2 gap-5 items-start">
            <Section title={tr('服务')}>
              <KeyValue items={[
                [tr('版本'), d.version || '—'], [tr('已运行'), uptime(d.uptimeSeconds)], [tr('启动时间'), <When key="s" at={d.startedAt} />],
                [tr('内存占用'), tr('{0} MB（向系统申请 {1} MB）', d.runtime.heapMB.toFixed(0), d.runtime.sysMB.toFixed(0))],
                [tr('处理器'), tr('{0} 核', d.runtime.cpus)], ['Go', `${d.runtime.goVersion} · ${count(d.runtime.goroutines)} goroutines · GC ${count(d.runtime.gcCycles)}`],
              ]} />
            </Section>
            <div className="flex flex-col gap-5">
              <Section title={tr('依赖')}>
                <KeyValue items={[
                  [tr('数据库'), <StatusBadge key="d" tone={d.db.ok ? 'success' : 'danger'}>{d.db.ok ? tr('正常，响应 {0} 毫秒', d.db.pingMs.toFixed(1)) : tr('连不上')}</StatusBadge>],
                  [tr('数据库连接'), tr('使用 {0}，空闲 {1}，上限 {2}', d.db.inUse, d.db.idle, d.db.maxConns)],
                  [tr('渠道'), tr('{0} 个启用，{1} 个停用', d.channels.active, d.channels.disabled)],
                  [tr('沙箱节点'), tr('{0} 个正常，{1} 个连不上，{2} 个停用', d.nodes.ok, d.nodes.down, d.nodes.disabled)],
                  [tr('最新备份'), !b.configured ? tr('未配置') : b.error ? '—' : <span key="b" title={b.latestFile}><When at={b.latestAt} /></span>],
                ]} />
                {!b.configured && <p className="text-xs text-[var(--lx-text-2)] mt-3 leading-relaxed">{tr('在服务的环境变量里把 LUNARIS_BACKUP_DIR 设为备份目录，这里就会显示最新备份的时间。')}</p>}
              </Section>
              <Section title={tr('数据量')}>
                <KeyValue cols={2} items={[[tr('用户'), count(d.counts.users)], [tr('团队'), count(d.counts.teamOrgs)], [tr('会话'), count(d.counts.chats)], [tr('消息'), count(d.counts.messages)]]} />
              </Section>
            </div>
          </div>
          <p className="text-xs text-[var(--lx-text-2)]">{tr('每 15 秒自动刷新。')}</p>
        </>
      );
    }}</Loaded>
  );
}

// ---------- 用户 ----------

type U = {
  id: string; email: string; status: string; platformRole: string; balanceAmount: number; extraCreditsAmount?: number; createdAt: string; lastSeenAt?: string | null; sessions: number; avatarUrl?: string | null;
  plan: PlanBrief | null; planEndsAt: string | null; limitsResetAt?: string | null; windows: { fiveHour: WinBrief; sevenDay: WinBrief };
};
const PAGE = 50;

export function UsersAdmin() {
  const nav = useAdminNav();
  const [q, setQ] = useState(nav.location.params.q ?? '');
  const [status, setStatus] = useState(nav.location.params.status ?? '');
  const [page, setPage] = useState(0);
  const query = useDebounced(q.trim());
  const { data, err, loading, reload } = useData<{ data: U[]; total: number }>(`/platform/users?q=${encodeURIComponent(query)}&status=${status}&limit=${PAGE}&offset=${page * PAGE}`);
  const pending = useData<{ total: number }>('/platform/users?status=pending&limit=1');
  const [drawer, setDrawer] = useState('');
  const actions = useUserActions(() => { reload(); pending.reload(); });
  const waiting = pending.data?.total ?? 0;
  const pickStatus = (v: string) => { setStatus(v); setPage(0); };

  const columns: Column<U>[] = [
    { key: 'user', header: tr('用户'), mobile: 'title', cell: u => (
      <span className="inline-flex items-center gap-2.5 max-w-full"><Avatar name={u.email} src={u.avatarUrl} size={26} /><span className="truncate max-w-[260px]" title={u.email}>{u.email}</span>{u.platformRole && <Tag>{USER_ROLE[u.platformRole] ?? u.platformRole}</Tag>}</span>) },
    { key: 'plan', header: tr('套餐'), cell: u => <><PlanTag plan={u.plan} />{u.planEndsAt && <div className="text-xs text-[var(--lx-text-2)]">{tr('到期 ')}<When at={u.planEndsAt} dateOnly /></div>}</> },
    { key: 'win', header: tr('额度占用'), hideBelow: 'lg', cell: u => <div className="flex gap-5 max-md:flex-col max-md:gap-2"><MiniWindow label={tr('5 小时')} w={u.windows?.fiveHour} /><MiniWindow label={tr('7 天')} w={u.windows?.sevenDay} /></div> },
    { key: 'credits', header: tr('额外积分'), align: 'right', cell: u => <Money v={u.extraCreditsAmount ?? u.balanceAmount} /> },
    { key: 'seen', header: tr('最近活跃'), hideBelow: 'xl', cell: u => <When at={u.lastSeenAt} /> },
    { key: 'created', header: tr('注册'), hideBelow: '2xl', cell: u => <When at={u.createdAt} dateOnly /> },
    { key: 'state', header: tr('状态'), mobile: 'badge', cell: u => { const s = USER_STATUS[u.status] ?? ['neutral', u.status]; return <StatusBadge tone={s[0]}>{s[1]}</StatusBadge>; } },
  ];
  return (
    <>
      <PageActions><Button size="sm" onClick={() => downloadCsv(`/platform/users?format=csv&q=${encodeURIComponent(query)}&status=${status}`, 'users.csv')}>{tr('导出 CSV')}</Button></PageActions>
      {waiting > 0 && status !== 'pending' && <Banner tone="warning" title={tr('{0} 个用户等待审核。', count(waiting))} action={<Button size="sm" onClick={() => { setQ(''); pickStatus('pending'); }}>{tr('去审核')}</Button>}>{tr('通过后他们才能开始使用。')}</Banner>}
      <Section flush>
        <Toolbar search={{ value: q, onChange: v => { setQ(v); setPage(0); }, placeholder: tr('搜索用户邮箱') }}
          onReset={query || status ? () => { setQ(''); pickStatus(''); } : undefined} summary={data && tr('共 {0} 个用户', count(data.total))}>
          <FilterSelect label={tr('状态')} value={status} onChange={pickStatus} options={[['', tr('全部')], ['active', tr('正常')], ['pending', tr('待审核')], ['disabled', tr('已停用')]]} />
        </Toolbar>
        <DataTable label={tr('用户')} columns={columns} rows={data?.data} rowKey={u => u.id} loading={loading} error={err} onRetry={reload} onRowClick={u => setDrawer(u.id)}
          rowTone={u => (u.status === 'pending' ? 'warning' : undefined)}
          empty={{ title: status === 'pending' ? tr('没有等待审核的用户') : tr('没有符合条件的用户') }}
          rowActions={u => <span className="inline-flex items-center gap-1">
            {u.status === 'pending' && <Button size="sm" onClick={() => runAction(() => api(`/platform/users/${u.id}`, 'PATCH', { status: 'active' }), tr('已通过，用户现在可以使用')).then(ok => { if (ok) { reload(); pending.reload(); } })}>{tr('通过')}</Button>}
            <RowMenu items={[{ label: tr('查看详情'), onClick: () => setDrawer(u.id) }, ...actions.items({ id: u.id, email: u.email, status: u.status, platformRole: u.platformRole, planName: u.plan?.name, subscribed: !!u.planEndsAt, credits: u.extraCreditsAmount ?? u.balanceAmount, sessions: u.sessions })]} />
          </span>}
          paging={{ page, pageSize: PAGE, total: data?.total ?? 0, onPage: setPage }} />
      </Section>
      {drawer && <UserDetailDrawer key={drawer} id={drawer} onClose={() => setDrawer('')} onChanged={reload} />}
      {actions.dialogs}
    </>
  );
}

// ---------- 团队 ----------

/** 团队的列表、套餐与席位、默认设置都在 AdminTeams.tsx */
export const OrgsAdmin = TeamsAdmin;

// ---------- 审计日志 ----------

type A = { id: number; actor: string; action: string; targetType: string; targetId: string; ip?: string; createdAt: string; detail?: unknown };
const AUDIT_AREAS = [
  ['', tr('全部')], ['user.', tr('用户')], ['org', tr('团队')], ['plan.', tr('套餐')], ['payment.', tr('订单与支付')], ['redeem.', tr('兑换码')], ['channel.', tr('渠道')], ['model', tr('模型')],
  ['rout', tr('路由')], ['setting', tr('设置')], ['support.', tr('客服')], ['integration.', tr('支付接入')], ['export.', tr('导出')], ['release.', tr('客户端版本')],
] as const;
const blankAudit = { actor: '', action: '', from: '', to: '' };

export function AuditAdmin() {
  const nav = useAdminNav();
  const [f, setF] = useState({ ...blankAudit, action: nav.location.params.action ?? '' });
  const set = (p: Partial<typeof f>) => setF(x => ({ ...x, ...p }));
  const actor = useDebounced(f.actor.trim());
  const [rows, setRows] = useState<A[] | null>(null);
  const [more, setMore] = useState(false);
  const [err, setErr] = useState('');
  const [loading, setLoading] = useState(true);
  const [show, setShow] = useState<A | null>(null);
  const seq = useRef(0);
  const query = `actor=${encodeURIComponent(actor)}&action=${encodeURIComponent(f.action)}&from=${f.from}&to=${f.to}`;
  const load = useCallback(async (before?: number) => {
    const n = ++seq.current;
    setErr(''); setLoading(true);
    try {
      const r = await api<{ data: A[]; hasMore: boolean }>(`/platform/audit?${query}&limit=100${before ? `&before=${before}` : ''}`);
      if (n !== seq.current) return;
      setRows(prev => (before ? [...(prev ?? []), ...r.data] : r.data)); setMore(r.hasMore);
    } catch (e) { if (n === seq.current) setErr(errText(e, tr('加载失败'))); } finally { if (n === seq.current) setLoading(false); }
  }, [query]);
  useEffect(() => { void load(); }, [load]);
  const name = (a: A) => auditLabel(a.action) ?? a.action;
  const columns: Column<A>[] = [
    { key: 'action', header: tr('操作'), mobile: 'title', cell: name },
    { key: 'actor', header: tr('操作者'), cell: a => a.actor || <span className="text-[var(--lx-text-2)]">{tr('系统')}</span> },
    { key: 'target', header: tr('对象'), hideBelow: 'lg', cell: a => <span className="font-mono text-xs text-[var(--lx-text-2)]">{[a.targetType, /^[0-9a-f]{8}-[0-9a-f]{4}-/i.test(a.targetId) ? a.targetId.slice(0, 8) : a.targetId].filter(Boolean).join(' ') || '—'}</span> },
    { key: 'ip', header: tr('来源 IP'), hideBelow: 'lg', cell: a => <span className="text-[var(--lx-text-2)] lx-num">{a.ip || '—'}</span> },
    { key: 'at', header: tr('时间'), cell: a => <When at={a.createdAt} /> },
  ];
  const dirty = !!(f.actor || f.action || f.from || f.to);
  return (
    <>
      <PageActions><Button size="sm" onClick={() => downloadCsv(`/platform/audit?format=csv&${query}`, 'audit.csv')}>{tr('导出 CSV')}</Button></PageActions>
      <Section flush>
        <Toolbar search={{ value: f.actor, onChange: v => set({ actor: v }), placeholder: tr('搜索操作者邮箱') }} onReset={dirty ? () => setF(blankAudit) : undefined}>
          <FilterSelect label={tr('范围')} value={f.action} onChange={action => set({ action })} options={AUDIT_AREAS.some(a => a[0] === f.action) ? AUDIT_AREAS : [...AUDIT_AREAS, [f.action, auditLabel(f.action) ?? f.action]]} />
          <DateRange from={f.from} to={f.to} onChange={set} />
        </Toolbar>
        <DataTable label={tr('审计日志')} columns={columns} rows={rows} rowKey={a => a.id} loading={loading} error={err} onRetry={() => void load()} onRowClick={setShow} empty={{ title: tr('没有符合条件的记录') }} />
        {more && <div className="p-3 text-center border-t border-[var(--lx-border)]"><Button size="sm" disabled={loading} onClick={() => load(rows?.[rows.length - 1]?.id)}>{loading ? tr('正在加载…') : tr('加载更早的记录')}</Button></div>}
      </Section>
      {show && (
        <Sheet title={name(show)} onClose={() => setShow(null)}>
          <KeyValue items={[
            [tr('时间'), <When key="t" at={show.createdAt} />], [tr('操作者'), show.actor || tr('系统')], [tr('来源 IP'), show.ip || '—'],
            [tr('对象'), <span key="o" className="font-mono text-xs break-all">{[show.targetType, show.targetId].filter(Boolean).join(' ') || '—'}</span>], [tr('操作代码'), <span key="c" className="font-mono text-xs">{show.action}</span>],
          ]} />
          {show.detail != null && <SheetSection title={tr('记录内容')}><pre className="text-xs font-mono whitespace-pre-wrap break-words p-3 rounded-lg bg-[var(--lx-hover)] overflow-auto">{JSON.stringify(show.detail, null, 2)}</pre></SheetSection>}
        </Sheet>
      )}
    </>
  );
}
