// 管理后台 → 路由 → 线路与分组：把渠道分成组，并绑定到用户 / 团队 / 套餐，让他们使用同一模型时走不同渠道。
// 分组同时是“线路”：打开“允许用户选择”后，普通用户可以在模型选择器里按模型手动选（见 api/CHANGES.md §57）。
import { tr } from '../i18n';
import { useRef, useState } from 'react';
import { Plus, Trash2 } from 'lucide-react';
import { api } from '../lib/api';
import { showToast } from '../lib/copy';
import {
  Banner, CheckRow, confirmAction, DataTable, errText, Field, FieldGrid, FormSection, KeyValue, Loaded, MiniTable, NumberInput, PageActions, RowMenu, runAction, Section, Select, Sheet, SheetSection,
  StatusBadge, SwitchRow, Tag, TextInput, useData, type Column,
} from './AdminUi';
import { Button } from './Button';
import { IconButton } from './ui';

type Member = { channelId: string; channelName?: string; priority?: number | null; weight?: number | null; enabled: boolean };
type Binding = { type: 'user' | 'org' | 'plan'; id: string; label?: string };
type Group = {
  id: string; name: string; description: string; enabled: boolean; isDefault: boolean; fallbackToAll: boolean; members: Member[]; bindings: Binding[];
  label?: string; displayLabel?: string; userSelectable?: boolean; sortOrder?: number; planIds?: string[]; orgIds?: string[]; memberCount?: number; bindingCount?: number;
};
const NEW: Group = { id: '', name: '', description: '', enabled: true, isDefault: false, fallbackToAll: true, members: [], bindings: [] };
const TYPES = [['user', tr('用户')], ['org', tr('团队')], ['plan', tr('套餐')]] as const;
const typeName = (t: string) => TYPES.find(x => x[0] === t)?.[1] ?? t;
type Named = { id: string; name: string };

/** 多选：每项一个复选框 */
function PickMany({ label, help, items, value, onChange }: { label: string; help: string; items: Named[]; value: string[]; onChange: (v: string[]) => void }) {
  if (!items.length) return null;
  return (
    <fieldset>
      <legend className="text-[13px] font-medium mb-1.5">{label}</legend>
      <div className="flex flex-wrap gap-x-5 gap-y-1.5">{items.map(p => (
        <label key={p.id} className="inline-flex items-center gap-2 text-sm min-h-7"><input type="checkbox" className="accent-[var(--lx-accent)]" checked={value.includes(p.id)} onChange={e => onChange(e.target.checked ? [...value, p.id] : value.filter(v => v !== p.id))} />{p.name}</label>
      ))}</div>
      <p className="text-xs text-[var(--lx-text-2)] mt-1">{help}</p>
    </fieldset>
  );
}

function GroupEditor({ group, channels, onClose, onSaved }: { group: Group; channels: Named[]; onClose: () => void; onSaved: () => void }) {
  const savedId = useRef(group.id); // 新建成功、后面的渠道或指定没存上时记住 id：再点保存是继续改这一组，不会又建一个
  const [userQ, setUserQ] = useState('');
  const users = useData<{ data: { id: string; email: string }[] }>(`/platform/users?limit=50&q=${encodeURIComponent(userQ.trim())}`);
  const orgs = useData<{ data: Named[] }>('/platform/orgs');
  const plans = useData<{ data: Named[] }>('/platform/plans');
  const [g, setG] = useState({
    name: group.name, description: group.description ?? '', enabled: group.enabled ?? true, isDefault: group.isDefault ?? false, fallbackToAll: group.fallbackToAll ?? true,
    label: group.label ?? '', userSelectable: group.userSelectable ?? false, sortOrder: group.sortOrder ?? 0, planIds: group.planIds ?? [], orgIds: group.orgIds ?? [],
  });
  const [members, setMembers] = useState<Member[]>(group.members ?? []);
  const [bindings, setBindings] = useState<Binding[]>(group.bindings ?? []);
  const [initial] = useState(() => JSON.stringify([g, members, bindings]));
  const [add, setAdd] = useState<Binding['type']>('plan');
  const [err, setErr] = useState('');
  const [busy, setBusy] = useState(false);
  const set = (p: Partial<typeof g>) => setG(x => ({ ...x, ...p }));
  const setM = (i: number, p: Partial<Member>) => setMembers(ms => ms.map((m, j) => (j === i ? { ...m, ...p } : m)));
  const subjects = (add === 'user' ? (users.data?.data ?? []).map(u => ({ id: u.id, name: u.email })) : add === 'org' ? orgs.data?.data ?? [] : plans.data?.data ?? []).filter(s => !bindings.some(b => b.type === add && b.id === s.id));
  const dup = new Set(members.map(m => m.channelId)).size !== members.length;

  async function save() {
    if (dup) { setErr(tr('同一个渠道只能添加一次')); return; }
    setErr(''); setBusy(true);
    try {
      let id = savedId.current;
      if (id) await api(`/platform/route-groups/${id}`, 'PATCH', g);
      else { id = (await api<{ id: string }>('/platform/route-groups', 'POST', g)).id; savedId.current = id; }
      await api(`/platform/route-groups/${id}/members`, 'PUT', members.map(m => ({ channelId: m.channelId, priority: m.priority ?? undefined, weight: m.weight ?? undefined, enabled: m.enabled })));
      await api(`/platform/route-groups/${id}/bindings`, 'PUT', bindings.map(b => ({ type: b.type, id: b.id })));
      showToast(tr('已保存'), 'ok'); onSaved(); onClose();
    } catch (x) { setErr(errText(x)); if (savedId.current) onSaved(); setBusy(false); }
  }
  return (
    <Sheet title={group.id ? group.name : tr('新建线路')} subtitle={tr('一组渠道，可以指定给用户，也可以让用户自己选。')} size="xl" onClose={onClose} onSubmit={save} dirty={!busy && JSON.stringify([g, members, bindings]) !== initial}
      footer={<><Button size="sm" variant="ghost" onClick={onClose}>{tr('取消')}</Button><Button size="sm" variant="primary" type="submit" disabled={busy}>{busy ? tr('正在保存…') : tr('保存')}</Button></>}>
      {err && <Banner tone="danger">{err}</Banner>}
      <FormSection title={tr('基本信息')}>
        <FieldGrid>
          <Field label={tr('名称')} required><TextInput value={g.name} onChange={e => set({ name: e.target.value })} required maxLength={60} autoFocus={!group.id} /></Field>
          <Field label={tr('说明')} optional help={tr('用户可以选这条线路时会看到，例如“响应更快”。')}><TextInput value={g.description} onChange={e => set({ description: e.target.value })} maxLength={500} /></Field>
        </FieldGrid>
        <CheckRow label={tr('启用')} checked={g.enabled} onChange={enabled => set({ enabled })} />
      </FormSection>
      <FormSection title={tr('渠道')} description={tr('优先级大的先用，同级按权重分配。留空就用渠道自己的值。')}>
        {members.length > 0 && <ul className="flex flex-col gap-2">{members.map((m, i) => (
          <li key={i} className="grid grid-cols-[minmax(0,1fr)_96px_96px_auto_auto] max-sm:grid-cols-[1fr_1fr_auto_auto] gap-2 items-center">
            <Select className="max-sm:col-span-4" value={m.channelId} onChange={e => setM(i, { channelId: e.target.value })} aria-label={tr('渠道')} options={channels.map(c => [c.id, c.name] as const)} />
            <NumberInput aria-label={tr('优先级')} placeholder={tr('优先级')} value={m.priority ?? ''} onChange={e => setM(i, { priority: e.target.value === '' ? null : Number(e.target.value) })} />
            <NumberInput aria-label={tr('权重')} placeholder={tr('权重')} min={1} value={m.weight ?? ''} onChange={e => setM(i, { weight: e.target.value === '' ? null : Math.max(1, Number(e.target.value)) })} />
            <label className="inline-flex items-center gap-1.5 text-sm whitespace-nowrap"><input type="checkbox" className="accent-[var(--lx-accent)]" checked={m.enabled} onChange={e => setM(i, { enabled: e.target.checked })} />{tr('启用')}</label>
            <IconButton label={tr('移除渠道')} onClick={() => setMembers(ms => ms.filter((_, j) => j !== i))}><Trash2 size={15} /></IconButton>
          </li>
        ))}</ul>}
        <div><Button size="sm" disabled={members.length >= channels.length} onClick={() => setMembers(ms => [...ms, { channelId: channels.find(c => !ms.some(m => m.channelId === c.id))!.id, enabled: true }])}><Plus size={14} />{tr('添加渠道')}</Button></div>
        <CheckRow label={tr('没有可用渠道时改用其它渠道')} help={tr('关闭后，组内渠道都不可用时请求会直接失败。')} checked={g.fallbackToAll} onChange={fallbackToAll => set({ fallbackToAll })} />
      </FormSection>
      <FormSection title={tr('指定给谁')} description={tr('他们默认走这组渠道。多条都匹配时，用户优先于团队，团队优先于套餐。')}>
        <CheckRow label={tr('作为默认分组')} help={tr('没有被指定的用户都用它。')} checked={g.isDefault} onChange={isDefault => set({ isDefault })} />
        {bindings.length > 0 && <ul className="flex flex-wrap gap-1.5">{bindings.map((b, i) => (
          <li key={b.type + b.id} className="inline-flex items-center gap-1.5 h-8 pl-3 pr-1 rounded-full text-[13px] bg-[var(--lx-hover)]"><span className="text-[var(--lx-text-2)]">{typeName(b.type)}</span>{b.label ?? b.id.slice(0, 8)}
            <button type="button" aria-label={tr('移除 {0}', b.label ?? '')} className="grid place-items-center h-6 w-6 rounded-full hover:bg-[var(--lx-selected)]" onClick={() => setBindings(bs => bs.filter((_, j) => j !== i))}>×</button></li>
        ))}</ul>}
        <div className="grid sm:grid-cols-[120px_minmax(0,1fr)] gap-2">
          <Select value={add} onChange={e => setAdd(e.target.value as Binding['type'])} aria-label={tr('对象类型')} options={TYPES} />
          <div className="flex gap-2">
            {add === 'user' && <TextInput placeholder={tr('搜索用户邮箱')} aria-label={tr('搜索用户邮箱')} value={userQ} onChange={e => setUserQ(e.target.value)} />}
            <Select value="" aria-label={tr('选择对象')} options={[['', tr('添加{0}', typeName(add))], ...subjects.map(s => [s.id, s.name] as const)]}
              onChange={e => { const s = subjects.find(x => x.id === e.target.value); if (s) setBindings(bs => [...bs, { type: add, id: s.id, label: s.name }]); }} />
          </div>
        </div>
      </FormSection>
      <FormSection title={tr('让用户自己选')} description={tr('打开后，这条线路会出现在模型选择器里。售价不变，用户选了更贵的渠道会增加你的成本。')}>
        <CheckRow label={tr('允许用户选择')} help={tr('管理员始终可以选。')} checked={g.userSelectable} onChange={userSelectable => set({ userSelectable })} />
        {g.userSelectable && <>
          <FieldGrid>
            <Field label={tr('显示名')} optional help={tr('留空就用名称。')}><TextInput value={g.label} onChange={e => set({ label: e.target.value })} maxLength={40} placeholder={tr('例如：快速')} /></Field>
            <Field label={tr('排序')} help={tr('数字小的排在前面。')}><NumberInput value={g.sortOrder} onChange={e => set({ sortOrder: Number(e.target.value) || 0 })} /></Field>
          </FieldGrid>
          <PickMany label={tr('只给这些套餐')} help={tr('都不选就是不限。')} items={plans.data?.data ?? []} value={g.planIds} onChange={planIds => set({ planIds })} />
          <PickMany label={tr('只给这些团队')} help={tr('都不选就是不限。')} items={orgs.data?.data ?? []} value={g.orgIds} onChange={orgIds => set({ orgIds })} />
        </>}
      </FormSection>
    </Sheet>
  );
}

// ---------- 查看某个用户会走哪些渠道 ----------

type Resolved = {
  email: string; model: string; plan?: { name: string }; fallbackUsed: boolean; purposeFallback?: string;
  group: { name: string; reason: string; reasonText?: string; fallbackToAll: boolean } | null;
  candidates: { order: number; routeId: string; channelName: string; upstream: string; priority: number; weight: number; inGroup: boolean; breakerOpen: boolean; purposes: string[]; crossPurpose: boolean }[];
};
const REASON: Record<string, string> = { user: tr('按用户指定'), org: tr('按团队指定'), plan: tr('按套餐指定'), default: tr('默认分组') };
export const PURPOSE_OPTIONS = [['', tr('不区分用途')], ['chat', tr('日常对话')], ['code', tr('Code 与长任务')], ['auxiliary', tr('辅助调用')]] as const;

export function RouteCheckSheet({ onClose }: { onClose: () => void }) {
  const [q, setQ] = useState('');
  const users = useData<{ data: { id: string; email: string }[] }>(`/platform/users?limit=50&q=${encodeURIComponent(q.trim())}`);
  const models = useData<{ data: { slug: string; enabled: boolean }[] }>('/platform/models');
  const [u, setU] = useState('');
  const [m, setM] = useState('');
  const [purpose, setPurpose] = useState('');
  const [out, setOut] = useState<Resolved | null>(null);
  const [err, setErr] = useState('');
  async function run() {
    setErr(''); setOut(null);
    try { setOut(await api(`/platform/route-groups/resolve?userId=${encodeURIComponent(u)}&model=${encodeURIComponent(m)}${purpose ? `&purpose=${purpose}` : ''}`)); } catch (e) { setErr(errText(e)); }
  }
  return (
    <Sheet title={tr('检查路由')} subtitle={tr('看某个用户使用某个模型时，会按什么顺序使用渠道。')} size="lg" onClose={onClose} onSubmit={run}
      footer={<><Button size="sm" variant="ghost" onClick={onClose}>{tr('关闭')}</Button><Button size="sm" variant="primary" type="submit" disabled={!u || !m}>{tr('检查')}</Button></>}>
      <Field label={tr('用户')} required><span className="flex gap-2"><TextInput placeholder={tr('搜索用户邮箱')} aria-label={tr('搜索用户邮箱')} value={q} onChange={e => { setQ(e.target.value); setU(''); }} />
        <Select value={u} onChange={e => setU(e.target.value)} aria-label={tr('用户')} options={[['', tr('选择用户')], ...(users.data?.data ?? []).map(x => [x.id, x.email] as const)]} /></span></Field>
      <FieldGrid>
        <Field label={tr('模型')} required><Select value={m} onChange={e => setM(e.target.value)} options={[['', tr('选择模型')], ...(models.data?.data ?? []).filter(x => x.enabled).map(x => [x.slug, x.slug] as const)]} /></Field>
        <Field label={tr('用途')}><Select value={purpose} onChange={e => setPurpose(e.target.value)} options={PURPOSE_OPTIONS} /></Field>
      </FieldGrid>
      {err && <Banner tone="danger">{err}</Banner>}
      {out && <>
        <SheetSection title={tr('结果')}>
          <KeyValue items={[[tr('套餐'), out.plan?.name ?? tr('无套餐')], [tr('使用的分组'), out.group ? `${out.group.name}（${REASON[out.group.reason] ?? out.group.reasonText ?? out.group.reason}）` : tr('没有分组，使用模型的全部路由')]]} />
          {out.fallbackUsed && <div className="mt-3"><Banner tone="warning">{tr('分组内没有可用渠道，已改用其它渠道。')}</Banner></div>}
          {out.purposeFallback === 'all_routes' && <div className="mt-3"><Banner tone="info">{tr('没有专门用于这个用途的路由，使用全部路由。')}</Banner></div>}
        </SheetSection>
        <SheetSection title={tr('渠道顺序')}>
          <MiniTable label={tr('渠道顺序')} empty={tr('没有可用渠道，请求会失败')} head={[{ text: '#', right: true }, tr('渠道'), tr('上游模型'), { text: tr('优先级'), right: true }, { text: tr('权重'), right: true }, tr('状态')]}
            rows={out.candidates.map(c => [c.order, c.channelName, c.upstream, c.priority, c.weight, c.breakerOpen ? <StatusBadge key="b" tone="danger">{tr('暂停使用（连续失败）')}</StatusBadge> : <StatusBadge key="b" tone="success">{tr('可用')}</StatusBadge>])} />
        </SheetSection>
      </>}
    </Sheet>
  );
}

// ---------- 页面 ----------

/** 平台设置 line_select：关闭后普通用户不能手动选线路，管理员仍可 */
function LineSelectSwitch() {
  const state = useData<{ line_select?: { enabled?: boolean } }>('/platform/settings');
  return (
    <Loaded state={state} lines={1}>{d => (
      <SwitchRow label={tr('用户可以在模型选择器里选线路')} help={tr('总开关。关闭后，用户已选的线路暂不生效；管理员不受影响。')} checked={d.line_select?.enabled !== false}
        onChange={async v => { if (await runAction(() => api('/platform/settings/line_select', 'PUT', { enabled: v }), v ? tr('已打开') : tr('已关闭'))) state.reload(); }} />
    )}</Loaded>
  );
}

export function RouteGroupsAdmin() {
  const { data, err, loading, reload } = useData<{ data: Group[] }>('/platform/route-groups');
  const chans = useData<{ data: Named[] }>('/platform/channels');
  const [edit, setEdit] = useState<Group | null>(null);
  const [check, setCheck] = useState(false);
  const channels = (chans.data?.data ?? []).map(c => ({ id: c.id, name: c.name }));
  // 列表接口只带成员数：编辑前取完整详情（含成员与绑定），避免保存时把成员清空
  const open = async (g: Group) => { try { setEdit(await api<Group>(`/platform/route-groups/${g.id}`)); } catch (e) { showToast(errText(e), 'err'); } };
  const columns: Column<Group>[] = [
    { key: 'name', header: tr('线路'), mobile: 'title', cell: g => <><span className="inline-flex items-center gap-1.5">{g.name}{g.isDefault && <Tag>{tr('默认')}</Tag>}</span>{g.description && <div className="text-xs text-[var(--lx-text-2)] max-w-[320px] truncate" title={g.description}>{g.description}</div>}</> },
    { key: 'ch', header: tr('渠道'), align: 'right', cell: g => tr('{0} 个', g.memberCount ?? g.members?.length ?? 0) },
    { key: 'bind', header: tr('指定给'), align: 'right', cell: g => { const n = g.bindingCount ?? g.bindings?.length ?? 0; return n ? tr('{0} 个对象', n) : '—'; } },
    { key: 'sel', header: tr('谁能选'), cell: g => !g.userSelectable ? tr('仅管理员') : g.planIds?.length || g.orgIds?.length ? tr('部分用户') : tr('所有用户') },
    { key: 'state', header: tr('状态'), mobile: 'badge', cell: g => <StatusBadge tone={g.enabled ? 'success' : 'neutral'}>{g.enabled ? tr('启用') : tr('停用')}</StatusBadge> },
  ];
  return (
    <>
      <PageActions>
        <Button size="sm" onClick={() => setCheck(true)}>{tr('检查路由')}</Button>
        <Button size="sm" variant="primary" onClick={() => setEdit(NEW)}><Plus size={15} />{tr('新建线路')}</Button>
      </PageActions>
      <Section flush>
        <DataTable label={tr('线路')} columns={columns} rows={data?.data} rowKey={g => g.id} loading={loading} error={err} onRetry={reload} onRowClick={open}
          empty={{ title: tr('还没有线路'), hint: tr('所有用户都按模型自己的路由使用渠道。想让不同用户走不同渠道时再新建。') }}
          rowActions={g => <RowMenu items={[
            { label: tr('编辑'), onClick: () => open(g) },
            { label: tr('删除'), danger: true, onClick: async () => {
              if (await confirmAction({ action: tr('删除线路'), target: g.name, effects: [tr('指定给它的用户、团队和套餐回到默认路由。'), tr('渠道本身不受影响。')] }) && await runAction(() => api(`/platform/route-groups/${g.id}`, 'DELETE'), tr('已删除'))) reload();
            } },
          ]} />}
          footer={tr('用户手动选的线路优先，其次是模型的默认线路，再按这里的指定。')} />
      </Section>
      <Section><LineSelectSwitch /></Section>
      {edit && <GroupEditor group={edit} channels={channels} onClose={() => setEdit(null)} onSaved={reload} />}
      {check && <RouteCheckSheet onClose={() => setCheck(false)} />}
    </>
  );
}
