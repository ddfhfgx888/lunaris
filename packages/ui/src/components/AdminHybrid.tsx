// 管理后台 → 渠道与模型 → 混合模式：平台设置 hybrid_routing（见 server/internal/httpapi/hybrid_routing.go）。
import { tr } from '../i18n';
import { useState } from 'react';
import { ArrowDown, ArrowUp, X } from 'lucide-react';
import { api } from '../lib/api';
import { showToast } from '../lib/copy';
import { Banner, CheckRow, errText, Field, FormSection, Loaded, Segmented, Select, Sheet, TextInput, useData, useDraft } from './AdminUi';
import { Button } from './Button';
import { IconButton } from './ui';

type Slot = 'fast' | 'standard' | 'strong' | 'code' | 'vision';
type Cfg = { enabled: boolean; displayName: string; sensitivity: 'low' | 'balanced' | 'high'; slots: Partial<Record<Slot, string[]>> };
type ChatModel = { slug: string; displayName: string; enabled: boolean; capabilities: string[] };

const SLOTS: [Slot, string, string][] = [
  ['standard', tr('日常'), tr('普通任务。其它任务没有合适的模型时也用它，必填。')], ['fast', tr('快速'), tr('打招呼和简单问题。')], ['strong', tr('强推理'), tr('复杂推理和研究。')],
  ['code', tr('编程'), tr('写代码和 Code 会话。')], ['vision', tr('看图'), tr('消息带图片，而选中的模型看不了图时。')],
];
const NOT_CHAT = ['transcription', 'tts', 'image_gen', 'video_gen', 'embedding', 'rerank'];
const MAX_PER_SLOT = 8;

/** 有顺序的模型列表：上移、下移、移除、添加 */
export function OrderedModels({ label, value, onChange, nameOf, candidates, max }: { label: string; value: string[]; onChange: (v: string[]) => void; nameOf: (id: string) => React.ReactNode; candidates: readonly (readonly [string, string])[]; max: number }) {
  const move = (i: number, d: number) => { const n = [...value]; [n[i], n[i + d]] = [n[i + d], n[i]]; onChange(n); };
  const rest = candidates.filter(c => !value.includes(c[0]));
  return (
    <div className="flex flex-col gap-2">
      {value.length > 0 && <ol aria-label={label} className="rounded-lg border border-[var(--lx-border)] divide-y divide-[var(--lx-border)]">{value.map((id, i) => (
        <li key={id} className="flex items-center gap-2 pl-3 pr-1 min-h-10 text-sm">
          <span className="w-5 text-xs text-[var(--lx-text-2)] lx-num">{i + 1}</span><span className="min-w-0 flex-1 truncate" title={id}>{nameOf(id)}</span>
          <IconButton label={tr('上移')} disabled={i === 0} onClick={() => move(i, -1)}><ArrowUp size={14} /></IconButton>
          <IconButton label={tr('下移')} disabled={i === value.length - 1} onClick={() => move(i, 1)}><ArrowDown size={14} /></IconButton>
          <IconButton label={tr('移除')} onClick={() => onChange(value.filter(x => x !== id))}><X size={14} /></IconButton>
        </li>
      ))}</ol>}
      {rest.length > 0 && value.length < max && <Select value="" aria-label={tr('给{0}添加模型', label)} onChange={e => { if (e.target.value) onChange([...value, e.target.value]); }} options={[['', tr('添加模型')], ...rest]} />}
    </div>
  );
}

export function HybridDialog({ models, onClose }: { models: ChatModel[]; onClose: () => void }) {
  const state = useData<{ hybrid_routing?: Partial<Cfg> }>('/platform/settings');
  const s = state.data?.hybrid_routing;
  const d = useDraft<Cfg>(state.data ? { enabled: !!s?.enabled, displayName: s?.displayName ?? tr('混合模式'), sensitivity: s?.sensitivity ?? 'balanced', slots: s?.slots ?? {} } : null);
  const [err, setErr] = useState('');
  const [busy, setBusy] = useState(false);
  const chat = models.filter(m => m.enabled && !NOT_CHAT.some(c => m.capabilities.includes(c))).map(m => [m.slug, m.displayName] as const);
  async function save() {
    if (d.v!.enabled && !d.v!.slots.standard?.length) { setErr(tr('启用前，请给“日常”至少选一个模型')); return; }
    setBusy(true); setErr('');
    try { await api('/platform/settings/hybrid_routing', 'PUT', d.v); showToast(tr('已保存'), 'ok'); d.commit(); onClose(); } catch (e) { setErr(errText(e)); setBusy(false); }
  }
  return (
    <Sheet title={tr('混合模式')} subtitle={tr('按每条消息的任务挑模型，按实际用的模型扣费。')} size="lg" onClose={onClose} onSubmit={save} dirty={!busy && d.dirty}
      footer={<><Button size="sm" variant="ghost" onClick={onClose}>{tr('取消')}</Button><Button size="sm" variant="primary" type="submit" disabled={busy || !d.dirty}>{busy ? tr('正在保存…') : tr('保存')}</Button></>}>
      {err && <Banner tone="danger">{err}</Banner>}
      <Loaded state={state} lines={8}>{() => d.v && <>
        <FormSection title={tr('选择器里的选项')}>
          <CheckRow label={tr('启用混合模式')} checked={d.v.enabled} onChange={enabled => d.set({ enabled })} />
          <Field label={tr('显示名称')}><TextInput value={d.v.displayName} maxLength={40} onChange={e => d.set({ displayName: e.target.value })} /></Field>
          <div><div className="text-[13px] font-medium mb-1.5">{tr('倾向')}</div><Segmented label={tr('倾向')} value={d.v.sensitivity} onChange={sensitivity => d.set({ sensitivity })} items={[['low', tr('更省')], ['balanced', tr('均衡')], ['high', tr('多用强模型')]]} /></div>
        </FormSection>
        {SLOTS.map(([slot, label, hint]) => (
          <FormSection key={slot} title={label} description={hint}>
            <OrderedModels label={label} value={d.v!.slots[slot] ?? []} onChange={v => d.set({ slots: { ...d.v!.slots, [slot]: v } })} nameOf={id => models.find(m => m.slug === id)?.displayName ?? id} candidates={chat} max={MAX_PER_SLOT} />
          </FormSection>
        ))}
        <p className="text-xs text-[var(--lx-text-2)]">{tr('同一类有多个模型时，从上到下使用第一个可用的。')}</p>
      </>}</Loaded>
    </Sheet>
  );
}
