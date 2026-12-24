// 管理后台 → 渠道与模型 → 常用模型和顺序：用户的模型选择器默认展示哪些模型。
// GET / PUT /platform/model-picker；预览 GET /platform/model-picker/preview?plan=。见 api/CHANGES.md “模型选择器展示配置”。
import { tr } from '../i18n';
import { useState } from 'react';
import { api } from '../lib/api';
import { showToast } from '../lib/copy';
import { OrderedModels } from './AdminHybrid';
import { ListInput } from './AdminOpenRouter';
import { Banner, CheckRow, confirmAction, errText, Field, FieldGrid, FilterSelect, FormSection, Loaded, MiniTable, NumberInput, Select, Sheet, TextInput, useData, useDraft } from './AdminUi';
import { Button } from './Button';

type Cfg = { pinned: string[]; maxCommon: number; perVendorFallback: number; showRecent: boolean; hideLocked: boolean; vendorOrder: string[]; groupLabels: Record<string, string> };
type M = { id: string; displayName: string; vendor?: string; vendorLabel?: string; minTier?: string };
type Resp = { config: Cfg; effectivePinned: string[]; models: M[]; defaults: Cfg; limits: { maxPinned: number; maxCommon: number } };
type Preview = { plan: { id: string; name: string } | null; common: { rank: number; id: string; displayName: string; vendorLabel?: string; source: string; substituteFor?: string }[]; skipped: { id: string; reason: string }[]; available: number; note: string };

export function ModelPickerDialog({ onClose, onSaved }: { onClose: () => void; onSaved?: () => void }) {
  const state = useData<Resp>('/platform/model-picker');
  const d = useDraft<Cfg>(state.data ? { ...state.data.config, pinned: state.data.effectivePinned.slice(0, state.data.limits.maxPinned) } : null);
  const plans = useData<{ data: { id: string; name: string }[] }>('/platform/plans');
  const [plan, setPlan] = useState('');
  const pv = useData<Preview>(`/platform/model-picker/preview${plan ? `?plan=${encodeURIComponent(plan)}` : ''}`);
  const [err, setErr] = useState('');
  const [busy, setBusy] = useState(false);
  const save = async (body: Cfg, note: string) => {
    setBusy(true); setErr('');
    try { await api('/platform/model-picker', 'PUT', body); showToast(note, 'ok'); d.commit(); state.reload(); pv.reload(); onSaved?.(); } catch (x) { setErr(errText(x)); } finally { setBusy(false); }
  };
  const nameOf = (id: string) => { const m = state.data?.models.find(x => x.id === id); return m ? <>{m.displayName}<span className="text-[var(--lx-text-2)] ml-2 text-xs">{m.vendorLabel}</span></> : <>{id}<span className="text-[var(--lx-danger-text)] ml-2 text-xs">{tr('已停用或不存在')}</span></>; };
  return (
    <Sheet title={tr('常用模型和顺序')} subtitle={tr('用户打开选择器先看到这些，其余在“更多模型”里。')} size="lg" onClose={onClose} dirty={d.dirty} onSubmit={() => save(d.v!, tr('已保存，用户下次打开选择器时生效'))}
      footer={<><Button size="sm" variant="ghost" className="mr-auto" disabled={busy || !d.v?.pinned.length} onClick={async () => { if (await confirmAction({ action: tr('恢复自动选择'), target: tr('常用模型列表'), effects: [tr('清空列表，改为每个厂商显示最新的几个模型。')] })) await save({ ...d.v!, pinned: [] }, tr('已恢复自动选择')); }}>{tr('恢复自动选择')}</Button>
        <Button size="sm" variant="ghost" onClick={onClose}>{tr('关闭')}</Button><Button size="sm" variant="primary" type="submit" disabled={busy || !d.dirty}>{busy ? tr('正在保存…') : tr('保存')}</Button></>}>
      {err && <Banner tone="danger">{err}</Banner>}
      <Loaded state={state} lines={8}>{r => d.v && <>
        <FormSection title={tr('常用模型')} description={d.v.pinned.length ? tr('{0} / {1} 个。用户的套餐用不了某个模型时，换成同厂商最新的可用模型。', d.v.pinned.length, r.limits.maxPinned) : tr('现在是自动选择：每个厂商显示最新的几个。')}>
          <OrderedModels label={tr('常用模型')} value={d.v.pinned} onChange={pinned => d.set({ pinned })} nameOf={nameOf} max={r.limits.maxPinned} candidates={r.models.map(m => [m.id, m.vendorLabel ? tr('{0}（{1}）', m.displayName, m.vendorLabel) : m.displayName] as const)} />
        </FormSection>
        <FormSection title={tr('显示方式')}>
          <FieldGrid>
            <Field label={tr('最多显示')}><NumberInput unit={tr('个')} min={1} max={r.limits.maxCommon} value={d.v.maxCommon} onChange={e => d.set({ maxCommon: Number(e.target.value) || 1 })} /></Field>
            <Field label={tr('自动选择时，每个厂商')}><Select value={String(d.v.perVendorFallback)} onChange={e => d.set({ perVendorFallback: Number(e.target.value) })} options={[['0', tr('自动（1 到 2 个）')], ...[1, 2, 3, 4, 5].map(n => [String(n), tr('{0} 个', n)] as const)]} /></Field>
            <Field label={tr('厂商顺序')} optional help={tr('厂商 ID，用逗号分隔。')}><ListInput value={d.v.vendorOrder} onChange={vendorOrder => d.set({ vendorOrder })} placeholder={r.defaults.vendorOrder.join(', ')} /></Field>
            <Field label={tr('“更多模型”的名称')} optional><TextInput value={d.v.groupLabels?.more ?? ''} onChange={e => d.set({ groupLabels: { ...d.v!.groupLabels, more: e.target.value } })} placeholder={tr('更多模型')} /></Field>
          </FieldGrid>
          <CheckRow label={tr('加入用户最近用过的模型')} help={tr('最多 5 个，记在用户自己的设备上。')} checked={d.v.showRecent} onChange={showRecent => d.set({ showRecent })} />
          <CheckRow label={tr('把用户套餐用不了的模型放到“更多模型”')} checked={d.v.hideLocked} onChange={hideLocked => d.set({ hideLocked })} />
        </FormSection>
        <FormSection title={tr('预览')} description={d.dirty ? tr('有未保存的修改，保存后预览才会更新。') : tr('用户现在看到的常用列表。')}>
          <div><FilterSelect label={tr('套餐')} value={plan} onChange={setPlan} options={[['', tr('默认套餐')], ...(plans.data?.data ?? []).map(p => [p.id, p.name] as const)]} /></div>
          <Loaded state={pv}>{p => <>
            <MiniTable label={tr('预览')} empty={tr('这个套餐没有可用的对话模型')} head={[{ text: '#', right: true }, tr('模型'), tr('厂商'), tr('来源')]} rows={p.common.map(c => [c.rank, c.displayName, c.vendorLabel ?? '—', c.source === 'substitute' ? tr('代替 {0}', c.substituteFor ?? '') : c.source === 'pinned' ? tr('常用列表') : tr('自动')])} />
            {p.skipped.length > 0 && <p className="text-xs text-[var(--lx-text-2)]">{tr('跳过：{0}', p.skipped.map(s => tr('{0}（{1}）', s.id, s.reason === 'locked' ? tr('档位不够') : tr('套餐不可用'))).join(tr('、')))}</p>}
          </>}</Loaded>
        </FormSection>
      </>}</Loaded>
    </Sheet>
  );
}
