// 管理后台 → 临时调整：在一段时间内给模型打折、临时开放或停用，可限定套餐、用户、思考强度和总量。
import { tr } from '../i18n';
import { useState } from 'react';
import { Pencil, Plus, Power, RotateCcw, Trash2, X } from 'lucide-react';
import { api } from '../lib/api';
import { currencySymbol } from '../lib/money';
import {
  CheckRow, confirmAction, count, DataTable, errText, Field, FieldGrid, FilterSelect, FormSection, fromLocalInput, Meter, moneyBrief, NumberInput, PageActions, RowMenu, runAction, Section, Segmented, Select, Sheet, StatusBadge, Tag, TextInput, toLocalInput, Toolbar, useData, useDebounced, useTextFilter, When, type Column, type Option, type Tone,
} from './AdminUi';
import { PickChips } from './AdminOpenRouter';
import { Button } from './Button';

type Adj = {
  id: string; name: string; enabled: boolean; priority: number; status: string; modelSlugs: string[]; planIds: string[]; userIds: string[]; efforts: string[];
  accessMode: 'keep' | 'allow' | 'deny'; denyReason: string; discountRate: number | null; badgeText: string; effectiveBadge: string; startsAt?: string | null; endsAt?: string | null;
  maxTotalUses?: number | null; maxUsesPerUser?: number | null; maxTotalBudget?: number | null; usedCount: number; usedBudget: number;
};
type Model = { slug: string; displayName: string; enabled: boolean };
type Plan = { id: string; name: string };

const EFFORTS: Option[] = [['none', tr('不思考')], ['minimal', tr('极低')], ['low', tr('低')], ['medium', tr('中')], ['high', tr('高')], ['xhigh', tr('极高')]];
const STATUS: Record<string, readonly [Tone, string]> = { active: ['success', tr('生效中')], scheduled: ['info', tr('未开始')], expired: ['neutral', tr('已结束')], exhausted: ['warning', tr('已用完')], disabled: ['neutral', tr('已停用')] };
const priceText = (r: number) => (r === 0 ? tr('免费') : r === 1 ? tr('原价') : tr('原价的 {0}%', Math.round(r * 100)));
const effect = (a: Adj) => (a.accessMode === 'deny' ? tr('停用') : [a.accessMode === 'allow' && tr('临时开放'), a.discountRate != null && priceText(a.discountRate)].filter(Boolean).join(tr('，')) || tr('没有变化'));

export function AdjustmentsAdmin() {
  const { data, err, loading, reload } = useData<{ data: Adj[] }>('/platform/model-adjustments');
  const models = useData<{ data: Model[] }>('/platform/models');
  const plans = useData<{ data: Plan[] }>('/platform/plans');
  const [q, setQ] = useState('');
  const [status, setStatus] = useState('');
  const [edit, setEdit] = useState<{ row?: Adj } | null>(null);
  const modelName = (s: string) => models.data?.data.find(m => m.slug === s)?.displayName ?? s;
  const planName = (id: string) => plans.data?.data.find(p => p.id === id)?.name ?? id.slice(0, 8);
  const rows = useTextFilter(data?.data.filter(a => !status || a.status === status), q, a => [a.name, ...a.modelSlugs]);
  const few = (l: string[]) => (l.length > 2 ? tr('{0} 等 {1} 个', l.slice(0, 2).join(tr('、')), l.length) : l.join(tr('、')));

  async function toggle(a: Adj) {
    if (a.enabled && !(await confirmAction({ action: tr('停用调整'), target: a.name, effects: [tr('模型马上恢复原来的价格和使用范围。')], danger: false }))) return;
    if (await runAction(() => api(`/platform/model-adjustments/${a.id}`, 'PATCH', { enabled: !a.enabled }), a.enabled ? tr('已停用') : tr('已启用'))) reload();
  }
  async function reset(a: Adj) {
    if (!(await confirmAction({ action: tr('计数清零'), target: a.name, effects: [tr('已用 {0} 次、已优惠 {1} 会变成 0，上限重新开始计算。', count(a.usedCount), moneyBrief(a.usedBudget)), tr('不能撤销。')] }))) return;
    if (await runAction(() => api(`/platform/model-adjustments/${a.id}/reset`, 'POST'), tr('已清零'))) reload();
  }
  async function remove(a: Adj) {
    if (!(await confirmAction({ action: tr('删除调整'), target: a.name, effects: [tr('模型马上恢复原来的价格和使用范围，删除后无法恢复。')] }))) return;
    if (await runAction(() => api(`/platform/model-adjustments/${a.id}`, 'DELETE'), tr('已删除'))) reload();
  }
  const columns: Column<Adj>[] = [
    { key: 'name', header: tr('名称'), mobile: 'title', cell: a => <>{a.name}{a.effectiveBadge && <span className="ml-2"><Tag title={tr('用户在模型旁看到的角标')}>{a.effectiveBadge}</Tag></span>}</> },
    { key: 'effect', header: tr('效果'), cell: effect },
    { key: 'scope', header: tr('范围'), wrap: true, cell: a => <div className="max-w-[260px]">{a.modelSlugs.length ? few(a.modelSlugs.map(modelName)) : tr('全部模型')}<div className="text-xs text-[var(--lx-text-2)]">{[a.planIds.length > 0 && a.planIds.map(planName).join(tr('、')), a.userIds.length > 0 && tr('{0} 个用户', a.userIds.length), a.efforts.length > 0 && tr('思考 {0}', a.efforts.map(e => EFFORTS.find(x => x[0] === e)?.[1] ?? e).join(tr('、')))].filter(Boolean).join(tr('，')) || tr('全部用户')}</div></div> },
    { key: 'time', header: tr('时间'), hideBelow: 'lg', cell: a => (!a.startsAt && !a.endsAt ? tr('不限') : <>{a.startsAt ? <When at={a.startsAt} /> : tr('现在')} – {a.endsAt ? <When at={a.endsAt} /> : tr('不限')}</>) },
    { key: 'used', header: tr('已用'), hideBelow: 'xl', cell: a => <div className="flex flex-col gap-1.5"><Meter label={tr('次数')} used={a.usedCount} limit={a.maxTotalUses} format={count} /><Meter label={tr('优惠')} used={a.usedBudget} limit={a.maxTotalBudget} /></div> },
    { key: 'status', header: tr('状态'), mobile: 'badge', cell: a => { const s = STATUS[a.status] ?? STATUS.disabled; return <StatusBadge tone={s[0]}>{s[1]}</StatusBadge>; } },
  ];
  return (
    <>
      <PageActions><Button size="sm" variant="primary" onClick={() => setEdit({})}><Plus size={15} />{tr('新建调整')}</Button></PageActions>
      <Section flush>
        <Toolbar search={{ value: q, onChange: setQ, placeholder: tr('搜索名称或模型') }} onReset={q || status ? () => { setQ(''); setStatus(''); } : undefined}>
          <FilterSelect label={tr('状态')} value={status} onChange={setStatus} options={[['', tr('全部')], ...Object.entries(STATUS).map(([k, v]) => [k, v[1]] as const)]} />
        </Toolbar>
        <DataTable label={tr('临时调整')} columns={columns} rows={rows} rowKey={a => a.id} loading={loading} error={err} onRetry={reload} onRowClick={a => setEdit({ row: a })}
          empty={data?.data.length ? { title: tr('没有符合条件的调整') } : { title: tr('还没有临时调整'), hint: tr('可以限时打折、让低档套餐临时试用某个模型，或在维护时停用模型。到时间会自动恢复。') }}
          rowActions={a => <RowMenu items={[
            { label: tr('编辑'), icon: <Pencil size={15} />, onClick: () => setEdit({ row: a }) }, { label: a.enabled ? tr('停用') : tr('启用'), icon: <Power size={15} />, onClick: () => void toggle(a) },
            { label: tr('计数清零'), icon: <RotateCcw size={15} />, danger: true, disabled: !a.usedCount && !a.usedBudget, onClick: () => void reset(a) }, { label: tr('删除'), icon: <Trash2 size={15} />, danger: true, onClick: () => void remove(a) },
          ]} />} />
      </Section>
      {edit && <Editor row={edit.row} models={models.data?.data ?? []} plans={plans.data?.data ?? []} onClose={() => setEdit(null)} onSaved={() => { setEdit(null); reload(); }} />}
    </>
  );
}

const str = (n?: number | null) => (n == null ? '' : String(n));
const num = (s: string) => (s.trim() ? Number(s) : null);
const draftOf = (a?: Adj) => ({
  name: a?.name ?? '', priority: String(a?.priority ?? 10), modelSlugs: a?.modelSlugs ?? [], planIds: a?.planIds ?? [], userIds: a?.userIds ?? [], efforts: a?.efforts ?? [], accessMode: a?.accessMode ?? ('keep' as Adj['accessMode']),
  denyReason: a?.denyReason ?? '', price: a?.discountRate == null ? '' : String(Math.round(a.discountRate * 1000) / 10), badgeText: a?.badgeText ?? '', startsAt: toLocalInput(a?.startsAt), endsAt: toLocalInput(a?.endsAt),
  maxTotalUses: str(a?.maxTotalUses), maxUsesPerUser: str(a?.maxUsesPerUser), maxTotalBudget: str(a?.maxTotalBudget), enabled: a?.enabled ?? true,
});

function Editor({ row, models, plans, onClose, onSaved }: { row?: Adj; models: Model[]; plans: Plan[]; onClose: () => void; onSaved: () => void }) {
  const [base] = useState(() => draftOf(row));
  const [f, setF] = useState(base);
  const [err, setErr] = useState('');
  const [busy, setBusy] = useState(false);
  const set = (p: Partial<typeof base>) => setF(x => ({ ...x, ...p }));
  const badRange = !!f.startsAt && !!f.endsAt && f.endsAt <= f.startsAt;
  const deny = f.accessMode === 'deny';
  const options = [...models.filter(m => m.enabled || f.modelSlugs.includes(m.slug)).map(m => [m.slug, m.displayName] as const), ...f.modelSlugs.filter(s => !models.some(m => m.slug === s)).map(s => [s, s] as const)];
  async function save() {
    if (badRange) return;
    setBusy(true); setErr('');
    try {
      await api(row ? `/platform/model-adjustments/${row.id}` : '/platform/model-adjustments', row ? 'PATCH' : 'POST', {
        name: f.name.trim(), enabled: f.enabled, priority: Number(f.priority) || 0, modelSlugs: f.modelSlugs, planIds: f.planIds, userIds: f.userIds, efforts: f.efforts, accessMode: f.accessMode, denyReason: deny ? f.denyReason.trim() : '',
        discountRate: deny || !f.price.trim() ? null : Number(f.price) / 100, badgeText: f.badgeText.trim(), startsAt: fromLocalInput(f.startsAt), endsAt: fromLocalInput(f.endsAt),
        maxTotalUses: num(f.maxTotalUses), maxUsesPerUser: num(f.maxUsesPerUser), maxTotalBudget: num(f.maxTotalBudget),
      });
      onSaved();
    } catch (e) { setErr(errText(e, tr('保存失败'))); } finally { setBusy(false); }
  }
  return (
    <Sheet title={row ? tr('编辑调整') : tr('新建调整')} size="xl" onClose={onClose} dirty={!busy && JSON.stringify(f) !== JSON.stringify(base)} onSubmit={() => void save()}
      footer={<>{err && <span role="alert" className="flex-1 text-sm text-[var(--lx-danger-text)]">{err}</span>}<Button variant="ghost" onClick={onClose}>{tr('取消')}</Button><Button type="submit" variant="primary" disabled={busy}>{busy ? tr('正在保存…') : row ? tr('保存') : tr('创建')}</Button></>}>
      <div>
        <FormSection title={tr('做什么')}>
          <Field label={tr('名称')} help={tr('只有管理员能看到。')} required><TextInput value={f.name} onChange={e => set({ name: e.target.value })} required maxLength={120} /></Field>
          <Segmented label={tr('做什么')} value={f.accessMode} onChange={accessMode => set({ accessMode })} items={[['keep', tr('只调价格')], ['allow', tr('临时开放')], ['deny', tr('临时停用')]]} />
          <p className="text-xs text-[var(--lx-text-2)] -mt-2">{{ keep: tr('谁能用不变，只改扣费。'), allow: tr('套餐里没有这个模型的用户也能用。'), deny: tr('符合条件的请求会被拒绝。') }[f.accessMode]}</p>
          {deny ? <Field label={tr('告诉用户的原因')} optional><TextInput value={f.denyReason} onChange={e => set({ denyReason: e.target.value })} placeholder={tr('例如：模型正在维护，请先换一个')} /></Field>
            : <FieldGrid>
              <Field label={tr('按原价的多少扣费')} help={f.price.trim() ? tr('现在是：{0}', priceText(Number(f.price) / 100)) : tr('不填就是原价。填 0 是免费，填 50 是半价。')}><NumberInput unit="%" min={0} max={200} step="any" value={f.price} onChange={e => set({ price: e.target.value })} placeholder="100" /></Field>
              <Field label={tr('模型旁的角标')} help={tr('不填就按折扣自动生成。')} optional><TextInput value={f.badgeText} onChange={e => set({ badgeText: e.target.value })} /></Field>
            </FieldGrid>}
        </FormSection>
        <FormSection title={tr('对谁生效')} description={tr('每一项都不选，就是对全部生效。')}>
          <Field label={f.modelSlugs.length ? tr('模型（选了 {0} 个）', f.modelSlugs.length) : tr('模型')}><div className="max-h-44 overflow-y-auto"><PickChips label={tr('模型')} options={options} value={f.modelSlugs} onChange={modelSlugs => set({ modelSlugs })} /></div></Field>
          <Field label={tr('套餐')}><PickChips label={tr('套餐')} options={plans.map(p => [p.id, p.name] as const)} value={f.planIds} onChange={planIds => set({ planIds })} /></Field>
          <Field label={tr('思考强度')}><PickChips label={tr('思考强度')} options={EFFORTS} value={f.efforts} onChange={efforts => set({ efforts })} /></Field>
          <UserPicker value={f.userIds} onChange={userIds => set({ userIds })} />
        </FormSection>
        <FormSection title={tr('时间和上限')} description={tr('到时间或用完上限后，自动恢复原价和原来的使用范围。')}>
          <FieldGrid>
            <Field label={tr('开始时间')} help={tr('不填就是立即开始。')} optional><TextInput type="datetime-local" value={f.startsAt} onChange={e => set({ startsAt: e.target.value })} /></Field>
            <Field label={tr('结束时间')} help={tr('不填就一直有效。')} error={badRange && tr('结束时间要晚于开始时间')} optional><TextInput type="datetime-local" value={f.endsAt} onChange={e => set({ endsAt: e.target.value })} /></Field>
            <Field label={tr('总共能用几次')} optional><NumberInput unit={tr('次')} min={1} step={1} value={f.maxTotalUses} onChange={e => set({ maxTotalUses: e.target.value })} placeholder={tr('不限')} /></Field>
            <Field label={tr('每个用户能用几次')} optional><NumberInput unit={tr('次')} min={1} step={1} value={f.maxUsesPerUser} onChange={e => set({ maxUsesPerUser: e.target.value })} placeholder={tr('不限')} /></Field>
            {!deny && <Field label={tr('最多优惠多少钱')} help={tr('按少扣的额度累计。')} optional><NumberInput prefix={currencySymbol()} min={0.01} step="any" value={f.maxTotalBudget} onChange={e => set({ maxTotalBudget: e.target.value })} placeholder={tr('不限')} /></Field>}
            <Field label={tr('优先级')} help={tr('同一个请求符合几条调整时，数字大的先用。')}><NumberInput step={1} value={f.priority} onChange={e => set({ priority: e.target.value })} /></Field>
          </FieldGrid>
          <CheckRow label={tr('启用')} checked={f.enabled} onChange={enabled => set({ enabled })} />
        </FormSection>
      </div>
    </Sheet>
  );
}

/** 按邮箱选用户；接口只存用户编号，编辑旧规则时没查到邮箱的显示编号前 8 位 */
function UserPicker({ value, onChange }: { value: string[]; onChange: (v: string[]) => void }) {
  const [q, setQ] = useState('');
  const dq = useDebounced(q.trim());
  const found = useData<{ data: { id: string; email: string }[] }>(`/platform/users?limit=50&q=${encodeURIComponent(dq)}`);
  const [names, setNames] = useState<Record<string, string>>({});
  const nameOf = (id: string) => names[id] ?? found.data?.data.find(u => u.id === id)?.email ?? id.slice(0, 8);
  const list = (found.data?.data ?? []).filter(u => !value.includes(u.id));
  return (
    <Field label={tr('指定用户')} help={tr('先搜索邮箱，再从列表里选。')} error={found.err || undefined}>
      {value.length > 0 && <div className="flex flex-wrap gap-1.5">{value.map(id => <button key={id} type="button" onClick={() => onChange(value.filter(x => x !== id))} aria-label={tr('移除 {0}', nameOf(id))} className="inline-flex items-center gap-1 h-7 px-2 rounded-lg text-[13px] bg-[var(--lx-selected)] hover:bg-[var(--lx-hover)]">{nameOf(id)}<X size={13} aria-hidden /></button>)}</div>}
      <div className="grid sm:grid-cols-2 gap-2"><TextInput type="search" value={q} onChange={e => setQ(e.target.value)} onKeyDown={e => { if (e.key === 'Enter') e.preventDefault(); }} placeholder={tr('搜索邮箱')} />
        <Select id={undefined} aria-label={tr('添加用户')} value="" onChange={e => { const u = list.find(x => x.id === e.target.value); if (u) { setNames(n => ({ ...n, [u.id]: u.email })); onChange([...value, u.id]); } }} options={[['', list.length ? tr('添加用户…') : tr('没有找到用户')], ...list.map(u => [u.id, u.email] as const)]} /></div>
    </Field>
  );
}
