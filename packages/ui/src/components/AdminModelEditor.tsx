// 管理后台 → 渠道与模型 → 编辑模型：名称、价格、路由、谁能用、能力、思考、图片 / 视频参数。
import { tr } from '../i18n';
import { useState, type ReactNode } from 'react';
import { Plus, Trash2 } from 'lucide-react';
import { api } from '../lib/api';
import { showToast } from '../lib/copy';
import { currencySymbol } from '../lib/money';
import { TIER_OPTIONS } from '../lib/plan';
import { Banner, CheckRow, errText, Field, FieldGrid, FormSection, NumberInput, Select, Sheet, Tag, TextArea, TextInput, useData } from './AdminUi';
import { useVideoEnabled } from './AdminGenerations';
import { ListInput, PickChips, ProviderPrefsForm, PurposeChips, cleanPrefs, prefsSummary, type ProviderPrefs } from './AdminOpenRouter';
import { CLASS_TEXT } from './AdminRoutingRules';
import { Button } from './Button';
import { IconButton } from './ui';

/** 预设库给出的参考单价（已按 usdRate 换成当前币种）；priceUsd 为美元原价 */
export type PriceSuggestion = { priceInputPerM?: number | null; priceOutputPerM?: number | null; priceCacheReadPerM?: number | null; priceCacheWritePerM?: number | null; priceUsd?: unknown } | null;
export type Media = { adapter?: string; sizes?: string[]; aspectRatios?: string[]; maxImages?: number; qualities?: string[]; durations?: number[]; resolutions?: string[]; supportsRefImages?: boolean; maxRefImages?: number; supportsAudio?: boolean; unitPrice?: number; imageTier?: 'basic' | 'advanced' };
type Level = { id: string; label: string; value: string };
export type Reasoning = { type: 'effort' | 'budget' | 'toggle' | 'none'; default?: string; param?: string; levels: { id: string; label?: string; value?: string | number | boolean }[] };
export type Preset = { minTier?: string; media?: Media | null; contextWindow?: number; maxOutput?: number; capabilities?: string[]; reasoning?: Reasoning | null; thinkingVisibility?: string; inputModalities?: string[]; supportsStreaming?: boolean; priceSuggestion?: PriceSuggestion } | null;
export type Route = { id?: string; channelId: string; channelName?: string; upstreamName: string; priority: number; weight: number; enabled: boolean; purposes?: string[]; managed?: string; provider?: ProviderPrefs | null; channelType?: string };
export type FullModel = {
  featured?: boolean; id: string; slug: string; displayName: string; enabled: boolean; capabilities: string[]; contextWindow: number; maxOutput: number;
  temperatureMin: number | null; temperatureMax: number | null; topPMin: number | null; topPMax: number | null; supportsStreaming: boolean;
  reasoning: Reasoning | null; thinkingVisibility: string; inputModalities: string[]; notes: string; allowedPlanIds: string[]; allowedOrgIds: string[];
  inputPrice: number; outputPrice: number; routes: Route[]; media?: Media | null; minTier?: string; imageTierEffective?: 'basic' | 'advanced';
  priceInputPerM?: number; priceOutputPerM?: number; priceCacheReadPerM?: number | null; priceCacheWritePerM?: number | null; pricePerCall?: number;
  defaultRouteGroupId?: string | null; family?: string; class?: string; familyOverride?: string | null; classOverride?: string | null;
};

/** 模型按什么计价：听写 / 朗读按次，图片 / 视频看 media.unitPrice，其余按 token */
export const priceKind = (caps: string[] = []) => (caps.includes('image_gen') ? 'image' : caps.includes('video_gen') ? 'video' : caps.includes('transcription') || caps.includes('tts') ? 'call' : 'chat');
export const CAPS: [string, string][] = [['vision', tr('看图')], ['tools', tr('工具')], ['reasoning', tr('推理')], ['transcription', tr('听写')], ['tts', tr('朗读')], ['image_gen', tr('生成图片')], ['video_gen', tr('生成视频')]];
const ADAPTERS: [string, string][] = [
  ['openai_images', tr('OpenAI 图片接口')],
  ['chat_modalities', tr('聊天接口出图（经 OpenRouter 等网关）')],
  ['gemini_native', tr('Gemini 原生接口')],
  ['ark_tasks', tr('火山方舟异步任务 (Seedance)')],
  ['openai_videos', tr('OpenAI 视频接口 (Sora)')],
  ['gemini_veo', tr('Google Gemini Veo 原生接口')],
  ['kling_videos', tr('可灵视频接口 (Kling)')],
  ['runway_videos', tr('Runway 视频接口 (Gen-3 / Gen-4)')],
];
const VIDEO_ADAPTER_IDS = new Set(['ark_tasks', 'openai_videos', 'gemini_veo', 'kling_videos', 'runway_videos']);
const MODS: [string, string][] = [['text', tr('文本')], ['image', tr('图片')], ['audio', tr('音频')], ['video', tr('视频')], ['pdf', 'PDF'], ['file', tr('文件')]];
const VIS: [string, string][] = [['none', tr('不返回')], ['summary', tr('只返回摘要')], ['full', tr('完整返回')], ['encrypted', tr('加密返回')]];
const PARAMS: Record<string, [string, string][]> = {
  effort: [['reasoning_effort', tr('reasoning_effort（OpenAI）')], ['extra_body_merge', tr('合并进请求体（自定义）')]],
  budget: [['thinking_budget', tr('thinking.budget_tokens（Anthropic）')], ['extra_body_merge', tr('合并进请求体（自定义）')]],
  toggle: [['enable_thinking', tr('enable_thinking（Qwen）')], ['thinking_type', tr('thinking.type（DeepSeek、GLM）')]],
};
const L = (id: string, label: string, value = id): Level => ({ id, label, value });
const OFF = L('none', tr('关闭')), LOW = L('low', tr('低')), MID = L('medium', tr('中')), HIGH = L('high', tr('高')), XHIGH = L('xhigh', tr('极高')), MAX = L('max', tr('最大'));
const REASONING_PRESETS: { id: string; label: string; type: 'effort' | 'budget' | 'toggle'; param: string; def: string; levels: Level[] }[] = [
  { id: 'e3', label: tr('三档：低到高'), type: 'effort', param: 'reasoning_effort', def: 'medium', levels: [LOW, MID, HIGH] },
  { id: 'e4', label: tr('四档：关闭到高'), type: 'effort', param: 'reasoning_effort', def: 'medium', levels: [OFF, LOW, MID, HIGH] },
  { id: 'e5', label: tr('五档：低到最大'), type: 'effort', param: 'reasoning_effort', def: 'medium', levels: [LOW, MID, HIGH, XHIGH, MAX] },
  { id: 'e6', label: tr('六档：关闭到最大'), type: 'effort', param: 'reasoning_effort', def: 'medium', levels: [OFF, LOW, MID, HIGH, XHIGH, MAX] },
  { id: 'b3', label: tr('思考预算：2K、8K、24K'), type: 'budget', param: 'thinking_budget', def: 'medium', levels: [L('low', tr('低'), '2048'), L('medium', tr('中'), '8192'), L('high', tr('高'), '24576')] },
  { id: 't2', label: tr('开关：开启或关闭'), type: 'toggle', param: 'thinking_type', def: 'on', levels: [L('on', tr('开启'), 'true'), L('off', tr('关闭'), 'false')] },
];
const strOf = (v?: number | null) => (v == null ? '' : String(v));
const num = (v: string): number | null => (v.trim() === '' ? null : Number(v));
const toLevels = (r?: Reasoning | null): Level[] => (r?.levels ?? []).map(l => ({ id: l.id, label: l.label ?? l.id, value: l.value == null ? l.id : String(l.value) }));

const Pair = ({ label, help, children }: { label: string; help?: string; children: ReactNode }) => (
  <fieldset><legend className="text-[13px] font-medium mb-1.5">{label}</legend><div className="grid grid-cols-2 gap-2">{children}</div>{help && <p className="text-xs text-[var(--lx-text-2)] mt-1">{help}</p>}</fieldset>
);

export function ModelEditor({ model, channels, plans, onClose, onSaved }: { model: FullModel; channels: { id: string; name: string; upstreamType?: string }[]; plans: { id: string; name: string }[]; onClose: () => void; onSaved: () => void }) {
  const videoOn = useVideoEnabled();
  const caps = videoOn ? CAPS : CAPS.filter(c => c[0] !== 'video_gen');
  const adapters = videoOn ? ADAPTERS : ADAPTERS.filter(a => !VIDEO_ADAPTER_IDS.has(a[0]));
  const [f, setF] = useState({
    displayName: model.displayName, contextWindow: String(model.contextWindow || ''), maxOutput: String(model.maxOutput || ''),
    tMin: strOf(model.temperatureMin), tMax: strOf(model.temperatureMax), pMin: strOf(model.topPMin), pMax: strOf(model.topPMax),
    streaming: model.supportsStreaming, vis: model.thinkingVisibility || 'none', caps: model.capabilities ?? [], mods: model.inputModalities ?? [],
    notes: model.notes ?? '', plans: model.allowedPlanIds ?? [], minTier: model.minTier ?? 'free', defaultLine: model.defaultRouteGroupId ?? '',
    familyOv: model.familyOverride ?? '', classOv: model.classOverride ?? '', featured: !!model.featured,
  });
  const set = (p: Partial<typeof f>) => setF(x => ({ ...x, ...p }));
  const lines = useData<{ data: { id: string; name: string; displayLabel?: string; enabled: boolean; userSelectable?: boolean }[] }>('/platform/route-groups');
  const [r, setR] = useState({ type: (model.reasoning?.type ?? 'none') as string, param: model.reasoning?.param ?? '', def: model.reasoning?.default ?? '', levels: toLevels(model.reasoning) });
  const [routes, setRoutes] = useState<Route[]>(model.routes ?? []);
  const [media, setMedia] = useState<Media>(model.media ?? {});
  const setMd = (p: Partial<Media>) => setMedia(m => ({ ...m, ...p }));
  const [mediaRev, setMediaRev] = useState(0); // 套用预设后让列表输入框重新取值
  const [pr, setPr] = useState({ inp: strOf(model.priceInputPerM), out: strOf(model.priceOutputPerM), cr: strOf(model.priceCacheReadPerM), cw: strOf(model.priceCacheWritePerM), call: strOf(model.pricePerCall) });
  const [refPrice, setRefPrice] = useState(false); // 当前价格来自预设库的参考价，用户改动后清除
  const setP = (p: Partial<typeof pr>) => { setPr(x => ({ ...x, ...p })); setRefPrice(false); };
  const [prefsOpen, setPrefsOpen] = useState<number | null>(null);
  const [err, setErr] = useState('');
  const [busy, setBusy] = useState(false);
  const kind = priceKind(f.caps);
  const isMedia = kind === 'image' || kind === 'video';
  const sym = currencySymbol();
  const snap = JSON.stringify([f, r, routes, media, pr]);
  const [initial] = useState(snap);

  async function applyPreset() {
    try {
      const x = await api<{ matched: boolean; preset: Preset; priceSuggestion?: PriceSuggestion }>(`/platform/model-presets?name=${encodeURIComponent(model.slug || model.displayName)}`);
      const p = x.preset;
      if (!x.matched || !p) { showToast(tr('预设库里没有这个模型'), 'err'); return; }
      set({ contextWindow: p.contextWindow ? String(p.contextWindow) : f.contextWindow, maxOutput: p.maxOutput ? String(p.maxOutput) : f.maxOutput, caps: p.capabilities ?? f.caps, mods: p.inputModalities ?? f.mods, vis: p.thinkingVisibility ?? f.vis, streaming: p.supportsStreaming ?? f.streaming, minTier: p.minTier ?? f.minTier });
      setR(p.reasoning ? { type: p.reasoning.type, param: p.reasoning.param ?? '', def: p.reasoning.default ?? '', levels: toLevels(p.reasoning) } : { type: 'none', param: '', def: '', levels: [] });
      if (p.media) { setMedia(p.media); setMediaRev(n => n + 1); }
      const sg = x.priceSuggestion ?? p.priceSuggestion;
      if (sg?.priceInputPerM != null) { setPr(y => ({ ...y, inp: strOf(sg.priceInputPerM), out: strOf(sg.priceOutputPerM), cr: strOf(sg.priceCacheReadPerM), cw: strOf(sg.priceCacheWritePerM) })); setRefPrice(true); }
      showToast(tr('已填入预设，保存后生效'), 'ok');
    } catch (e) { showToast(errText(e), 'err'); }
  }

  const levelValue = (l: Level): string | number | boolean => (r.type === 'budget' ? Number(l.value) || 0 : r.type === 'toggle' ? !(l.value === 'false' || l.value === '0' || l.value === '') : l.value || l.id);
  async function save() {
    if (r.type !== 'none' && r.levels.some(l => !l.id.trim())) { setErr(tr('每个思考档位都要填 ID')); return; }
    setErr(''); setBusy(true);
    const reasoning = r.type === 'none' && r.levels.length === 0 ? null : {
      type: r.type, ...(r.param ? { param: r.param } : {}), ...(r.def ? { default: r.def } : {}),
      levels: r.type === 'none' ? [] : r.levels.map(l => ({ id: l.id.trim(), label: l.label.trim() || l.id.trim(), value: levelValue(l) })),
    };
    let saved = false;
    try {
      await api(`/platform/models/${model.id}`, 'PATCH', {
        displayName: f.displayName, contextWindow: Number(f.contextWindow) || 0, maxOutput: Number(f.maxOutput) || 0,
        temperatureMin: num(f.tMin), temperatureMax: num(f.tMax), topPMin: num(f.pMin), topPMax: num(f.pMax),
        supportsStreaming: f.streaming, thinkingVisibility: f.vis, capabilities: f.caps, inputModalities: f.mods, notes: f.notes,
        allowedPlanIds: f.plans, minTier: f.minTier, reasoning, ...(isMedia ? { media } : {}), defaultRouteGroupId: f.defaultLine || null, familyOverride: f.familyOv.trim(), classOverride: f.classOv, featured: f.featured,
        ...(kind === 'chat' ? { priceInputPerM: Number(pr.inp) || 0, priceOutputPerM: Number(pr.out) || 0, priceCacheReadPerM: num(pr.cr), priceCacheWritePerM: num(pr.cw) } : {}),
        ...(kind === 'call' ? { pricePerCall: Number(pr.call) || 0 } : {}),
      });
      saved = true;
      await api(`/platform/models/${model.id}/routes`, 'PUT', { routes: routes.map(x => ({ channelId: x.channelId, upstreamName: x.upstreamName, priority: x.priority, weight: x.weight, enabled: x.enabled, purposes: x.purposes ?? [], managed: x.managed ?? '', provider: cleanPrefs(x.provider) })) });
      showToast(tr('模型已保存'), 'ok'); onSaved(); onClose();
    } catch (x) { setErr(saved ? tr('模型参数已保存，但路由没有保存：{0}', errText(x)) : errText(x)); if (saved) onSaved(); setBusy(false); }
  }
  const updL = (i: number, p: Partial<Level>) => setR(x => ({ ...x, levels: x.levels.map((l, j) => (j === i ? { ...l, ...p } : l)) }));
  const updR = (i: number, p: Partial<Route>) => setRoutes(rs => rs.map((x, j) => (j === i ? { ...x, ...p } : x)));
  const free = kind === 'chat' ? !Number(pr.inp) && !Number(pr.out) : kind === 'call' ? !Number(pr.call) : !media.unitPrice;
  const usePreset = (id: string) => { const p = REASONING_PRESETS.find(x => x.id === id); if (p) setR({ type: p.type, param: p.param, def: p.def, levels: p.levels.map(x => ({ ...x })) }); };
  const strs = (v: string) => v.split(/[,，\s]+/).filter(Boolean);

  return (
    <Sheet title={model.displayName} subtitle={<span className="font-mono">{model.slug}</span>} size="xl" onClose={onClose} onSubmit={save} dirty={!busy && snap !== initial}
      footer={<><Button size="sm" className="mr-auto" onClick={applyPreset}>{tr('按名称填入预设')}</Button><Button size="sm" variant="ghost" onClick={onClose}>{tr('取消')}</Button><Button size="sm" type="submit" variant="primary" disabled={busy}>{busy ? tr('正在保存…') : tr('保存')}</Button></>}>
      {err && <Banner tone="danger">{err}</Banner>}
      <FormSection title={tr('基本信息')}>
        <Field label={tr('显示名称')} required><TextInput value={f.displayName} onChange={e => set({ displayName: e.target.value })} required /></Field>
        {kind === 'chat' && <CheckRow label={tr('放进模型选择器的常用列表')} help={tr('顺序在“默认与展示”里调整。')} checked={f.featured} onChange={featured => set({ featured })} />}
        <Field label={tr('备注')} optional help={tr('只有管理员能看到。')}><TextArea rows={2} maxLength={2000} value={f.notes} onChange={e => set({ notes: e.target.value })} /></Field>
      </FormSection>

      <FormSection title={tr('用户价格')} description={kind === 'chat' ? tr('每百万 token 的单价，用户按它扣费。') : undefined}>
        {free && <Banner tone="warning">{tr('现在价格是 0，用户使用不会扣费。')}</Banner>}
        {refPrice && <Banner tone="info">{tr('这是预设库的参考价，请核对渠道成本后再保存。')}</Banner>}
        {kind === 'chat' && <FieldGrid>
          <Field label={tr('输入')}><NumberInput prefix={sym} unit={tr('/ 百万 token')} min={0} step="any" value={pr.inp} onChange={e => setP({ inp: e.target.value })} /></Field>
          <Field label={tr('输出')}><NumberInput prefix={sym} unit={tr('/ 百万 token')} min={0} step="any" value={pr.out} onChange={e => setP({ out: e.target.value })} /></Field>
          <Field label={tr('缓存读取')} optional help={tr('留空就按输入价。')}><NumberInput prefix={sym} unit={tr('/ 百万 token')} min={0} step="any" value={pr.cr} onChange={e => setP({ cr: e.target.value })} /></Field>
          <Field label={tr('缓存写入')} optional help={tr('留空就按输入价。')}><NumberInput prefix={sym} unit={tr('/ 百万 token')} min={0} step="any" value={pr.cw} onChange={e => setP({ cw: e.target.value })} /></Field>
        </FieldGrid>}
        {kind === 'call' && <Field className="max-w-xs" label={tr('单价')}><NumberInput prefix={sym} unit={tr('/ 次')} min={0} step="any" value={pr.call} onChange={e => setP({ call: e.target.value })} /></Field>}
        {isMedia && <Field className="max-w-xs" label={tr('单价')}><NumberInput prefix={sym} unit={kind === 'video' ? tr('/ 秒') : tr('/ 张')} min={0} step="any" value={media.unitPrice ?? 0} onChange={e => setMd({ unitPrice: Number(e.target.value) })} /></Field>}
      </FormSection>

      <FormSection title={tr('渠道路由')} description={tr('可以挂多个渠道。先用优先级大的，同级按权重分配，失败自动换下一个。')}>
        <ul className="flex flex-col gap-3">
          {routes.map((x, i) => (
            <li key={i} className="rounded-xl border border-[var(--lx-border)] p-3 flex flex-col gap-3">
              <div className="grid grid-cols-[minmax(0,1fr)_minmax(0,1.3fr)_88px_88px] max-sm:grid-cols-2 gap-2">
                <Field label={tr('渠道')}><Select value={x.channelId} onChange={e => updR(i, { channelId: e.target.value })} options={channels.map(c => [c.id, c.name] as const)} /></Field>
                <Field label={tr('上游模型名')}><TextInput value={x.upstreamName} onChange={e => updR(i, { upstreamName: e.target.value })} spellCheck={false} required /></Field>
                <Field label={tr('优先级')}><NumberInput value={x.priority} onChange={e => updR(i, { priority: Number(e.target.value) })} /></Field>
                <Field label={tr('权重')}><NumberInput min={1} value={x.weight} onChange={e => updR(i, { weight: Math.max(1, Number(e.target.value)) })} /></Field>
              </div>
              <div className="flex flex-wrap items-center gap-x-4 gap-y-2 text-[13px]">
                <span className="inline-flex flex-wrap items-center gap-2">{tr('用途')}<PurposeChips value={x.purposes ?? []} onChange={v => updR(i, { purposes: v })} />{!x.purposes?.length && <span className="text-[var(--lx-text-2)]">{tr('全部用途')}</span>}</span>
                <label className="inline-flex items-center gap-1.5"><input type="checkbox" className="accent-[var(--lx-accent)]" checked={x.enabled} onChange={e => updR(i, { enabled: e.target.checked })} />{tr('启用')}</label>
                {x.managed && <Tag title={tr('由分流规则建立，再次应用规则时会更新')}>{x.managed === 'auto:backup' ? tr('自动备用') : tr('自动分流')}</Tag>}
                <span className="ml-auto"><IconButton label={tr('删除路由')} disabled={routes.length <= 1} onClick={() => setRoutes(rs => rs.filter((_, j) => j !== i))}><Trash2 size={15} /></IconButton></span>
              </div>
              {channels.find(c => c.id === x.channelId)?.upstreamType === 'openrouter' && <div>
                <button type="button" aria-expanded={prefsOpen === i} className="text-[13px] underline underline-offset-2" onClick={() => setPrefsOpen(prefsOpen === i ? null : i)}>{tr('OpenRouter 上游偏好')}</button><span className="text-[13px] text-[var(--lx-text-2)] ml-2">{prefsSummary(x.provider) || tr('沿用渠道设置')}</span>
                {prefsOpen === i && <div className="mt-3"><ProviderPrefsForm value={x.provider ?? {}} onChange={p => updR(i, { provider: p })} inherit={tr('渠道设置')} /></div>}
              </div>}
            </li>
          ))}
        </ul>
        <div><Button size="sm" disabled={!channels.length} onClick={() => setRoutes(rs => [...rs, { channelId: channels[0].id, upstreamName: model.routes[0]?.upstreamName ?? model.slug, priority: 0, weight: 1, enabled: true, purposes: [] }])}><Plus size={14} />{tr('添加路由')}</Button></div>
        {kind === 'chat' && <Field label={tr('默认线路')} help={tr('用户没有选过线路时使用。没有合适的渠道时自动改用其它路由。')}><Select value={f.defaultLine} onChange={e => set({ defaultLine: e.target.value })}
          options={[['', tr('自动（按用途）')], ...(lines.data?.data ?? []).map(g => [g.id, (g.displayLabel ?? g.name) + (g.enabled ? '' : tr('（已停用）'))] as const)]} /></Field>}
      </FormSection>

      <FormSection title={tr('谁能用')}>
        <Field label={tr('最低档位')} help={tr('档位不够的用户能看到它，但不能选。')}><Select value={f.minTier} onChange={e => set({ minTier: e.target.value })} options={TIER_OPTIONS} /></Field>
        <div><div className="text-[13px] font-medium mb-1.5">{tr('只给这些套餐')}</div><PickChips label={tr('只给这些套餐')} options={plans.map(p => [p.id, p.name] as const)} value={f.plans} onChange={v => set({ plans: v })} /><p className="text-xs text-[var(--lx-text-2)] mt-1.5">{tr('都不选就是所有套餐可用。')}{model.allowedOrgIds?.length > 0 && tr('另外限定了 {0} 个团队。', model.allowedOrgIds.length)}</p></div>
      </FormSection>

      <FormSection title={tr('能力')}>
        <div><div className="text-[13px] font-medium mb-1.5">{tr('支持的功能')}</div><PickChips label={tr('支持的功能')} options={caps} value={f.caps} onChange={v => set({ caps: v })} /></div>
        <div><div className="text-[13px] font-medium mb-1.5">{tr('可以接收的内容')}</div><PickChips label={tr('可以接收的内容')} options={MODS} value={f.mods} onChange={mods => set({ mods })} /></div>
        {kind === 'chat' && <>
          <FieldGrid>
            <Field label={tr('上下文长度')}><NumberInput unit="token" min={0} value={f.contextWindow} onChange={e => set({ contextWindow: e.target.value })} /></Field>
            <Field label={tr('最大输出')} help={tr('0 就是不限。')}><NumberInput unit="token" min={0} value={f.maxOutput} onChange={e => set({ maxOutput: e.target.value })} /></Field>
          </FieldGrid>
          <CheckRow label={tr('支持边生成边输出')} help={tr('不支持时，回复会等全部生成完再显示。')} checked={f.streaming} onChange={streaming => set({ streaming })} />
        </>}
      </FormSection>

      {isMedia && <FormSection key={mediaRev} title={kind === 'video' ? tr('视频生成') : tr('图片生成')} description={tr('用户能选的尺寸、比例等，多个用逗号分隔。')}>
        <FieldGrid>
          <Field label={tr('接口类型')} required><Select required value={media.adapter ?? ''} onChange={e => setMd({ adapter: e.target.value })} options={[['', tr('选择接口')], ...adapters]} /></Field>
          {kind === 'image' && <Field label={tr('占用哪类图片额度')}><Select value={media.imageTier ?? ''} onChange={e => setMd({ imageTier: (e.target.value || undefined) as Media['imageTier'] })} options={[['', model.imageTierEffective ? tr('自动（{0}）', model.imageTierEffective === 'advanced' ? tr('高级图片') : tr('基础图片')) : tr('自动')], ['basic', tr('基础图片')], ['advanced', tr('高级图片')]]} /></Field>}
          <Field label={tr('比例')} help={tr('例如 1:1, 16:9')}><ListInput parse={strs} value={media.aspectRatios ?? []} onChange={aspectRatios => setMd({ aspectRatios })} /></Field>
          <Field label={tr('尺寸')} help={tr('例如 1024x1024')}><ListInput parse={strs} value={media.sizes ?? []} onChange={sizes => setMd({ sizes })} /></Field>
          <Field label={tr('质量')} help={tr('例如 low, medium, high')}><ListInput parse={strs} value={media.qualities ?? []} onChange={qualities => setMd({ qualities })} /></Field>
          <Field label={tr('一次最多生成')}><NumberInput unit={tr('张')} min={1} value={media.maxImages ?? 1} onChange={e => setMd({ maxImages: Math.max(1, Number(e.target.value)) })} /></Field>
          {kind === 'video' && videoOn && <Field label={tr('时长（秒）')} help={tr('例如 5, 10')}><ListInput parse={strs} value={media.durations ?? []} onChange={v => setMd({ durations: v.map(Number).filter(n => n > 0) })} /></Field>}
          {kind === 'video' && videoOn && <Field label={tr('分辨率')} help={tr('例如 720p, 1080p')}><ListInput parse={strs} value={media.resolutions ?? []} onChange={resolutions => setMd({ resolutions })} /></Field>}
        </FieldGrid>
        <CheckRow label={tr('支持参考图')} checked={!!media.supportsRefImages} onChange={supportsRefImages => setMd({ supportsRefImages })} />
        {media.supportsRefImages && <Field className="max-w-xs" label={tr('最多参考图')}><NumberInput unit={tr('张')} min={0} value={media.maxRefImages ?? 0} onChange={e => setMd({ maxRefImages: Math.max(0, Number(e.target.value)) })} /></Field>}
      </FormSection>}

      {kind === 'chat' && <FormSection title={tr('思考')} description={tr('用户在选择器里能选的思考强度。')}>
        <FieldGrid>
          <Field label={tr('类型')}><Select value={r.type} onChange={e => { const t = e.target.value; if (t === 'none') setR({ type: 'none', param: '', def: '', levels: [] }); else { const p = REASONING_PRESETS.find(x => x.type === t)!; setR({ type: t, param: p.param, def: p.def, levels: p.levels.map(x => ({ ...x })) }); } }}
            options={[['none', tr('没有档位可选')], ['effort', tr('强度档位')], ['budget', tr('思考预算')], ['toggle', tr('开或关')]]} /></Field>
          <Field label={tr('套用常见档位')}><Select value="" onChange={e => usePreset(e.target.value)} options={[['', tr('选择')], ...REASONING_PRESETS.map(p => [p.id, p.label] as const)]} /></Field>
          <Field label={tr('思考过程')} help={tr('不返回或加密时，用户会看到“该模型不展示思考过程”。')}><Select value={f.vis} onChange={e => set({ vis: e.target.value })} options={VIS} /></Field>
          {r.type !== 'none' && <Field label={tr('发送方式')}><Select value={r.param} onChange={e => setR({ ...r, param: e.target.value })} options={[['', tr('默认')], ...(PARAMS[r.type] ?? [])]} /></Field>}
        </FieldGrid>
        {r.type !== 'none' && <>
          <div role="group" aria-label={tr('档位')} className="flex flex-col gap-2">
            <div aria-hidden className="grid grid-cols-[1fr_1fr_1fr_32px] gap-2 text-xs text-[var(--lx-text-2)]"><span>{tr('ID')}</span><span>{tr('显示名称')}</span><span>{r.type === 'budget' ? tr('token 预算') : r.type === 'toggle' ? 'true / false' : tr('发给上游的值')}</span></div>
            {r.levels.map((l, i) => (
              <div key={i} className="grid grid-cols-[1fr_1fr_1fr_32px] gap-2 items-center">
                <TextInput value={l.id} onChange={e => updL(i, { id: e.target.value })} aria-label={tr('档位 ID')} /><TextInput value={l.label} onChange={e => updL(i, { label: e.target.value })} aria-label={tr('显示名称')} /><TextInput value={l.value} onChange={e => updL(i, { value: e.target.value })} aria-label={tr('值')} />
                <IconButton label={tr('删除档位')} onClick={() => setR(x => ({ ...x, levels: x.levels.filter((_, j) => j !== i) }))}><Trash2 size={15} /></IconButton>
              </div>
            ))}
            <div><Button size="sm" onClick={() => setR(x => ({ ...x, levels: [...x.levels, L('', '')] }))}><Plus size={14} />{tr('添加档位')}</Button></div>
          </div>
          <Field className="max-w-xs" label={tr('默认档位')}><Select value={r.def} onChange={e => setR({ ...r, def: e.target.value })} options={[['', tr('无')], ...r.levels.filter(l => l.id).map(l => [l.id, l.label || l.id] as const)]} /></Field>
        </>}
      </FormSection>}

      {kind === 'chat' && <FormSection title={tr('高级')}>
        <FieldGrid>
          <Pair label={tr('temperature 范围')} help={tr('留空不限。')}><NumberInput step="0.1" min={0} max={2} aria-label={tr('temperature 最小值')} placeholder={tr('最小')} value={f.tMin} onChange={e => set({ tMin: e.target.value })} /><NumberInput step="0.1" min={0} max={2} aria-label={tr('temperature 最大值')} placeholder={tr('最大')} value={f.tMax} onChange={e => set({ tMax: e.target.value })} /></Pair>
          <Pair label={tr('top_p 范围')} help={tr('留空不限。')}><NumberInput step="0.05" min={0} max={1} aria-label={tr('top_p 最小值')} placeholder={tr('最小')} value={f.pMin} onChange={e => set({ pMin: e.target.value })} /><NumberInput step="0.05" min={0} max={1} aria-label={tr('top_p 最大值')} placeholder={tr('最大')} value={f.pMax} onChange={e => set({ pMax: e.target.value })} /></Pair>
          <Field label={tr('模型家族')} optional help={tr('分流规则用它匹配。留空自动判断（{0}）。', model.family ?? '—')}><TextInput value={f.familyOv} onChange={e => set({ familyOv: e.target.value })} maxLength={32} /></Field>
          <Field label={tr('模型类别')}><Select value={f.classOv} onChange={e => set({ classOv: e.target.value })} options={[['', tr('自动（{0}）', CLASS_TEXT[model.class ?? ''] ?? '—')], ...Object.entries(CLASS_TEXT)]} /></Field>
        </FieldGrid>
      </FormSection>}
    </Sheet>
  );
}
