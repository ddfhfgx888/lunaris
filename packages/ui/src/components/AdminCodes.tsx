// 管理后台 → 兑换码：批次列表；生成与查看明文都在抽屉里完成。
import { tr } from '../i18n';
import { useState } from 'react';
import { Plus } from 'lucide-react';
import { api } from '../lib/api';
import { copyText, showToast } from '../lib/copy';
import { promptDialog } from '../lib/dialogs';
import { currencySymbol, money } from '../lib/money';
import {
  Banner, confirmAction, count, DataTable, errText, Field, FieldGrid, Money, NumberInput, PageActions, percent, RowMenu, runAction, Section, Segmented, Select,
  Sheet, StatusBadge, Tag, TextArea, TextInput, Toolbar, useData, useTextFilter, When, type Column,
} from './AdminUi';
import { Button } from './Button';

type Kind = 'plan' | 'team_plan' | 'credits' | 'reset';
type Batch = {
  id: string; name: string; kind?: Kind; type?: Kind; amount?: number; credits?: number; plan?: string; planDays?: number; seats?: number; resetMaxPer7d?: number;
  paidAmount?: number | null; effectivePaidAmount?: number | null; paidRatio?: number | null; paidSet?: boolean; paidTotalAmount?: number | null;
  used: number; total: number; maxUses: number; disabled: number; expiresAt?: string | null; createdAt: string;
};
type PlanOpt = { id: string; name: string; slug?: string; tier?: number; audience?: string; seatMin?: number; seatMax?: number };

/** 兑换码四类（旧批次的 type 与 kind 同值） */
const KINDS: readonly (readonly [Kind, string, string])[] = [
  ['plan', tr('套餐激活码'), tr('兑换后立即换成所选套餐，到期自动回到默认套餐。')],
  ['team_plan', tr('团队套餐码'), tr('由团队所有者在“套餐与账单”里兑换，给团队开通或延长指定席位数的套餐。')],
  ['credits', tr('积分码'), tr('给用户增加额外用量积分。套餐额度用完，并且用户开启了额外用量后才会消耗。')],
  ['reset', tr('重置卡'), tr('兑换后立即清零 5 小时与 7 天的已用额度。图片额度不受影响。')],
];
const kindName = (k?: string) => KINDS.find(x => x[0] === k)?.[1] ?? k ?? '—';
const kindOf = (b: Batch) => b.kind ?? b.type;

function downloadText(content: string, filename: string, mime = 'text/plain;charset=utf-8') {
  const url = URL.createObjectURL(new Blob([content], { type: mime }));
  const a = document.createElement('a');
  a.href = url; a.download = filename; a.click();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}

function batchState(b: Batch): { tone: 'success' | 'neutral' | 'warning'; text: string } {
  if (b.total > 0 && b.disabled === b.total) return { tone: 'neutral', text: tr('已作废') };
  if (b.used >= b.total * b.maxUses) return { tone: 'neutral', text: tr('已用完') };
  if (b.expiresAt && new Date(b.expiresAt) < new Date()) return { tone: 'neutral', text: tr('已过期') };
  return { tone: 'success', text: tr('可兑换') };
}

const blank = { name: '', kind: 'plan' as Kind, amount: '10', paid: '', planId: '', planDays: '30', count: '10', maxUses: '1', prefix: '', resetMax: '1', expires: '', seats: '5' };

function CreateSheet({ onClose, onMade }: { onClose: () => void; onMade: (m: { name: string; codes: string[] }) => void }) {
  const plans = useData<{ data: PlanOpt[] }>('/platform/plans');
  const [f, setF] = useState(blank);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState('');
  const set = (p: Partial<typeof blank>) => setF(x => ({ ...x, ...p }));
  const team = f.kind === 'team_plan';
  const forKind = (plans.data?.data ?? []).filter(p => (p.audience === 'team') === team).sort((a, b) => (a.tier ?? 0) - (b.tier ?? 0));
  const picked = forKind.find(p => p.id === f.planId);
  async function create() {
    setErr(''); setBusy(true);
    try {
      const r = await api<{ codes: string[] }>('/platform/redeem-batches', 'POST', {
        name: f.name, kind: f.kind,
        ...(f.kind === 'credits' ? { amount: Number(f.amount) } : {}),
        ...(f.kind !== 'reset' && f.paid.trim() !== '' ? { paidAmount: Number(f.paid) } : {}),
        ...(f.kind === 'plan' || team ? { planId: f.planId, planDays: Number(f.planDays) } : {}),
        ...(team ? { seats: Number(f.seats) } : {}),
        ...(f.kind === 'reset' ? { resetMaxPer7d: Math.max(0, Math.floor(Number(f.resetMax) || 0)) } : {}),
        count: Number(f.count), maxUses: Math.max(1, Number(f.maxUses) || 1), prefix: f.prefix,
        ...(f.expires ? { expiresAt: new Date(f.expires + 'T23:59:59').toISOString() } : {}),
      });
      onMade({ name: f.name, codes: r.codes });
    } catch (x) { setErr(errText(x)); setBusy(false); }
  }
  return (
    <Sheet title={tr('生成兑换码')} onClose={onClose} onSubmit={create} dirty={!busy && JSON.stringify(f) !== JSON.stringify(blank)}
      footer={<><Button size="sm" variant="ghost" onClick={onClose}>{tr('取消')}</Button><Button size="sm" variant="primary" type="submit" disabled={busy}>{busy ? tr('正在生成…') : tr('生成 {0} 个', count(Number(f.count) || 0))}</Button></>}>
      <div className="flex flex-col gap-2">
        <Segmented label={tr('类型')} value={f.kind} onChange={kind => set({ kind, planId: '' })} items={KINDS.map(([k, n]) => [k, n] as const)} />
        <p className="text-[13px] text-[var(--lx-text-2)] leading-relaxed">{KINDS.find(x => x[0] === f.kind)?.[2]}</p>
      </div>
      <Field label={tr('批次名称')} required help={tr('只在后台显示，用来区分渠道或活动。')}><TextInput value={f.name} onChange={e => set({ name: e.target.value })} required autoFocus /></Field>
      {(f.kind === 'plan' || team) && <FieldGrid>
        <Field label={tr('套餐')} required><Select value={f.planId} onChange={e => set({ planId: e.target.value })} required
          options={[['', tr('选择套餐')], ...forKind.map(p => [p.id, p.name] as const)]} /></Field>
        <Field label={tr('有效时长')} required><NumberInput unit={tr('天')} min={1} value={f.planDays} onChange={e => set({ planDays: e.target.value })} required /></Field>
        {team && <Field label={tr('席位')} required help={picked && tr('可选 {0}–{1} 席', picked.seatMin ?? 1, picked.seatMax ?? 1)}><NumberInput unit={tr('席')} min={picked?.seatMin ?? 1} max={picked?.seatMax} value={f.seats} onChange={e => set({ seats: e.target.value })} required /></Field>}
      </FieldGrid>}
      {f.kind === 'credits' && <Field label={tr('每张面额')} required help={tr('用户得到的额外用量积分，按模型官方单价扣减。')}><NumberInput prefix={currencySymbol()} min={0.000001} step="any" value={f.amount} onChange={e => set({ amount: e.target.value })} required /></Field>}
      {f.kind === 'reset' && <Field label={tr('每个用户每 7 天最多使用')} help={tr('填 0 表示不限制。')}><NumberInput unit={tr('张')} min={0} value={f.resetMax} onChange={e => set({ resetMax: e.target.value })} /></Field>}
      {f.kind !== 'reset' && <Field label={tr('每张实际收款')} optional help={f.kind === 'credits' ? tr('留空时按面额计算收入。') : tr('例如 29.9 元卖出一张月卡就填 29.9。不填时，这批码不计入收入与盈亏。')}>
        <NumberInput prefix={currencySymbol()} min={0} step="any" value={f.paid} onChange={e => set({ paid: e.target.value })} /></Field>}
      <FieldGrid>
        <Field label={tr('数量')} help={tr('一次最多 1000 个。')}><NumberInput unit={tr('个')} min={1} max={1000} value={f.count} onChange={e => set({ count: e.target.value })} /></Field>
        <Field label={tr('每个码可兑换')} help={tr('大于 1 时，多个用户可以用同一个码。')}><NumberInput unit={tr('次')} min={1} value={f.maxUses} onChange={e => set({ maxUses: e.target.value })} /></Field>
        <Field label={tr('前缀')} optional><TextInput maxLength={8} value={f.prefix} onChange={e => set({ prefix: e.target.value })} /></Field>
        <Field label={tr('兑换截止日期')} optional help={tr('留空表示长期有效。')}><TextInput type="date" value={f.expires} onChange={e => set({ expires: e.target.value })} /></Field>
      </FieldGrid>
      {err && <Banner tone="danger">{err}</Banner>}
    </Sheet>
  );
}

function MadeSheet({ made, onClose }: { made: { name: string; codes: string[] }; onClose: () => void }) {
  const [saved, setSaved] = useState(false);
  const text = made.codes.join('\n');
  const close = async () => {
    if (!saved && !(await confirmAction({ action: tr('不保存就关闭'), target: tr('这 {0} 个兑换码还没有复制或下载。', count(made.codes.length)), effects: [tr('关闭后无法再次查看明文，只能作废后重新生成。')] }))) return;
    onClose();
  };
  return (
    <Sheet title={tr('已生成 {0} 个兑换码', count(made.codes.length))} subtitle={made.name} onClose={close}
      footer={<>
        <Button size="sm" variant="ghost" onClick={close}>{tr('关闭')}</Button>
        <Button size="sm" onClick={() => { setSaved(true); downloadText(`\uFEFF${tr('卡密,批次')}\n` + made.codes.map(c => `${c},"${made.name.replace(/"/g, '""')}"`).join('\n'), tr('{0}-卡密表.csv', made.name), 'text/csv;charset=utf-8'); }}>{tr('下载 CSV')}</Button>
        <Button size="sm" onClick={() => { setSaved(true); downloadText(text, tr('{0}-发卡导入.txt', made.name)); }}>{tr('下载 TXT')}</Button>
        <Button size="sm" variant="primary" onClick={() => { setSaved(true); copyText(text); }}>{tr('复制全部')}</Button>
      </>}>
      <Banner tone="warning" title={tr('明文只显示这一次。')}>{tr('请先复制或下载，再关闭。TXT 每行一个，可直接导入常见发卡系统。')}</Banner>
      <TextArea readOnly aria-label={tr('兑换码')} className="font-mono" rows={Math.min(20, Math.max(4, made.codes.length))} value={text} onFocus={e => e.target.select()} />
    </Sheet>
  );
}

export function CodesAdmin() {
  const [kind, setKind] = useState<'' | Kind>('');
  const [q, setQ] = useState('');
  const { data, err, loading, reload } = useData<{ data: Batch[] }>(`/platform/redeem-batches${kind ? `?kind=${kind}` : ''}`);
  const rows = useTextFilter(data?.data, q, b => [b.name, b.plan]);
  const [creating, setCreating] = useState(false);
  const [made, setMade] = useState<{ name: string; codes: string[] } | null>(null);

  async function editPaid(b: Batch) {
    const v = await promptDialog({
      title: tr('修改每张实际收款'), defaultValue: b.paidAmount == null ? '' : String(b.paidAmount), confirmText: tr('保存'),
      message: tr('{0}，单位 {1}。会影响收入与盈亏统计。留空则恢复默认：积分码按面额，套餐码不计收入。', b.name, currencySymbol()),
    });
    if (v === null) return;
    const n = v.trim() === '' ? null : Number(v);
    if (n !== null && !(n >= 0)) { showToast(tr('请输入不小于 0 的数字'), 'err'); return; }
    if (await runAction(() => api(`/platform/redeem-batches/${b.id}`, 'PATCH', { paidAmount: n }), tr('已保存'))) reload();
  }
  async function disable(b: Batch) {
    const left = b.total * b.maxUses - b.used;
    if (!(await confirmAction({ action: tr('作废兑换码'), target: b.name, effects: [tr('还没使用的 {0} 次兑换立即失效，不能恢复。', count(left)), tr('已经兑换的用户不受影响。')] }))) return;
    if (await runAction(() => api(`/platform/redeem-batches/${b.id}/disable`, 'POST'), tr('已作废'))) reload();
  }

  const columns: Column<Batch>[] = [
    { key: 'name', header: tr('批次'), mobile: 'title', cell: b => <span className="font-medium">{b.name}</span> },
    { key: 'kind', header: tr('类型'), cell: b => <Tag>{kindName(kindOf(b))}</Tag> },
    { key: 'what', header: tr('兑换内容'), wrap: true, cell: b => {
      const k = kindOf(b);
      return k === 'credits' ? tr('{0} 积分', money(b.amount ?? b.credits ?? 0)) : k === 'reset' ? (b.resetMaxPer7d ? tr('每人每 7 天最多 {0} 张', b.resetMaxPer7d) : tr('使用次数不限')) : k === 'team_plan' ? tr('{0}，{1} 席，{2} 天', b.plan ?? '—', b.seats ?? '—', b.planDays ?? '—') : tr('{0}，{1} 天', b.plan ?? '—', b.planDays ?? '—');
    } },
    { key: 'used', header: tr('已兑换'), align: 'right', cell: b => `${count(b.used)} / ${count(b.total * b.maxUses)}` },
    { key: 'paid', header: tr('每张收款'), align: 'right', cell: b => kindOf(b) === 'reset' ? '—' : b.effectivePaidAmount == null
      ? <span className="text-[var(--lx-text-2)]">{tr('未填写')}</span>
      : <><Money v={b.effectivePaidAmount} />{b.paidRatio != null && <div className="text-xs text-[var(--lx-text-2)]">{b.paidSet ? tr('面额的 {0}', percent(b.paidRatio, 0)) : tr('按面额')}</div>}</> },
    { key: 'total', header: tr('已收合计'), align: 'right', hideBelow: 'xl', cell: b => b.paidTotalAmount != null && b.used > 0 ? <Money v={b.paidTotalAmount} /> : '—' },
    { key: 'exp', header: tr('截止'), hideBelow: 'xl', cell: b => b.expiresAt ? <When at={b.expiresAt} dateOnly /> : tr('长期') },
    { key: 'created', header: tr('生成时间'), hideBelow: '2xl', cell: b => <When at={b.createdAt} /> },
    { key: 'state', header: tr('状态'), mobile: 'badge', cell: b => { const s = batchState(b); return <StatusBadge tone={s.tone}>{s.text}</StatusBadge>; } },
  ];
  return (
    <>
      <PageActions><Button size="sm" variant="primary" onClick={() => setCreating(true)}><Plus size={15} />{tr('生成兑换码')}</Button></PageActions>
      <Section flush>
        <Toolbar search={{ value: q, onChange: setQ, placeholder: tr('搜索批次名称') }}>
          <Segmented label={tr('按类型筛选')} value={kind} onChange={setKind} items={[['', tr('全部')], ...KINDS.map(([k, n]) => [k, n] as const)]} />
        </Toolbar>
        <DataTable label={tr('兑换码批次')} columns={columns} rows={rows} rowKey={b => b.id} loading={loading} error={err} onRetry={reload}
          empty={q || kind ? { title: tr('没有符合条件的批次') } : { title: tr('还没有兑换码'), hint: tr('生成后可以发给用户，或导入发卡网出售。'), action: <Button size="sm" onClick={() => setCreating(true)}>{tr('生成兑换码')}</Button> }}
          rowActions={b => <RowMenu items={[
            kindOf(b) !== 'reset' && { label: tr('修改每张实际收款'), onClick: () => editPaid(b) },
            { label: tr('作废兑换码'), danger: true, disabled: b.disabled === b.total, onClick: () => disable(b) },
          ]} />}
          footer={tr('已收合计 = 每张收款 × 已兑换次数，会计入“收入与成本”和“盈亏分析”。')} />
      </Section>
      {creating && <CreateSheet onClose={() => setCreating(false)} onMade={m => { setCreating(false); setMade(m); reload(); }} />}
      {made && <MadeSheet made={made} onClose={() => setMade(null)} />}
    </>
  );
}
