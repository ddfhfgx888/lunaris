import { locale, tr } from '../i18n';
import { useMemo, useRef, useState } from 'react';
import { Check, ChevronDown, ChevronLeft, ChevronRight, Lock, Route, Search } from 'lucide-react';
import { prefs } from '../lib/api';
import { TIER_NAME, openUpgrade, UpgradeChip } from '../lib/plan';
import { MenuItem, cx } from './ui';

export type ModelPromo = {
  id: string;
  name?: string;
  badge: string;
  accessMode?: 'keep' | 'allow' | 'deny';
  discountRate?: number;
  efforts?: string[];
  endsAt?: string;
  remainingUses?: number;
  userRemainingUses?: number;
};

/** 选择器里一项（聊天模型与生图模型共用的最小形状） */
export type PickItem = {
  id: string; displayName: string; vendor?: string; vendorLabel?: string; featured?: boolean;
  locked?: boolean; needTier?: string; minTier?: string; needPlan?: { name?: string };
  lockReason?: string;
  promo?: ModelPromo;
  /** 服务端算好的“常用”序号（GET /models，从 1 起；不在常用里为 null），见 api/CHANGES.md “模型选择器展示配置” */
  pickerRank?: number | null;
  /** 混合模式虚拟项：单独置顶显示，不参与常用 / 厂商分组 */
  hybrid?: boolean; description?: string;
};

/** GET /models 顶层的 picker：管理员在后台集中配置的选择器展示规则 */
export type PickerConfig = {
  mode: 'pinned' | 'auto'; maxCommon: number; perVendorFallback: number; showRecent: boolean; hideLocked: boolean;
  vendorOrder: string[]; groupLabels?: Record<string, string>; recentMax?: number;
};
let pickerConfig: PickerConfig | null = null;
/** 载入模型列表时记下服务端的 picker 配置（没有该字段的旧后端传 undefined，沿用内置规则） */
export function setPickerConfig(c?: PickerConfig | null) { pickerConfig = c ?? null; }

/** 厂商展示顺序（服务端 vendorOrder 优先）；不在表里的厂商排在“其它”之前，按名称排 */
const VENDOR_ORDER = ['anthropic', 'openai', 'google', 'deepseek', 'moonshot', 'minimax', 'qwen', 'zhipu', 'xai'];
const vendorRank = (v?: string) => { const order = pickerConfig?.vendorOrder?.length ? pickerConfig.vendorOrder : VENDOR_ORDER; const i = order.indexOf(v ?? ''); return i >= 0 ? i : (!v || v === 'other') ? 1000 : 100; };
const label = (key: string, fallback: string) => pickerConfig?.groupLabels?.[key] || fallback;

const RECENT_KEY = 'recentModels';
const RECENT_MAX = 5;
const COMMON_MAX = 12;
const IMG_COMMON_MAX = 5;
const BATCH = 30;

export function readRecent(kind: 'chat' | 'image' = 'chat'): string[] {
  try { const v = JSON.parse(prefs.get(RECENT_KEY + (kind === 'image' ? 'Img' : ''), '[]')); return Array.isArray(v) ? v.filter(x => typeof x === 'string') : []; } catch { return []; }
}
export function recordRecent(id: string, kind: 'chat' | 'image' = 'chat') {
  try { prefs.set(RECENT_KEY + (kind === 'image' ? 'Img' : ''), JSON.stringify([id, ...readRecent(kind).filter(x => x !== id)].slice(0, RECENT_MAX))); } catch { /* 存储不可用就不记 */ }
}

/** 版本号越大越新：取名称里第一段数字（如 4.5、5.1、3-7）逐段比较 */
function versionOf(m: PickItem): number[] {
  const mt = (m.id + ' ' + m.displayName).match(/\d+(?:[.-]\d+)*/);
  return mt ? mt[0].split(/[.-]/).map(Number) : [];
}
function cmpNewest(a: PickItem, b: PickItem): number {
  const x = versionOf(a), y = versionOf(b);
  for (let i = 0; i < Math.max(x.length, y.length); i++) { const d = (y[i] ?? -1) - (x[i] ?? -1); if (d) return d; }
  return a.displayName.localeCompare(b.displayName);
}
const cmpDisplay = (a: PickItem, b: PickItem) => vendorRank(a.vendor) - vendorRank(b.vendor) || (a.vendorLabel ?? '').localeCompare(b.vendorLabel ?? '') || cmpNewest(a, b);

/**
 * 默认显示的“常用”。
 * 服务端给了 pickerRank（新后端）：按服务端顺序（管理员 pinned，用户不可用的已由同厂商替补；或自动规则），
 * 再把当前选中与（showRecent 时）本机最近使用的接在后面，总数不超过 maxCommon（当前选中总会显示）。
 * 旧后端：当前选中 + 最近使用（≤5）+ 管理员推荐；没有任何推荐时每个厂商取最新的 1~2 个。最多 max 个，按厂商顺序排。
 */
export function pickCommon<T extends PickItem>(items: T[], currentId: string | undefined, recent: string[], max: number): T[] {
  if (!items || items.length === 0) return [];
  const byId = new Map(items.map(m => [m.id, m]));
  const ranked = items.filter(m => m.pickerRank != null).sort((a, b) => (a.pickerRank ?? 0) - (b.pickerRank ?? 0));
  if (ranked.length) {
    const cap = pickerConfig?.maxCommon ?? max;
    const out: T[] = ranked.filter(m => !m.locked || pickerConfig?.hideLocked === false).slice(0, cap);
    const extra = (m?: T, force = false) => { if (m && !m.locked && !out.includes(m) && (force || out.length < cap)) out.push(m); };
    if (pickerConfig?.showRecent !== false) recent.slice(0, pickerConfig?.recentMax ?? RECENT_MAX).forEach(id => extra(byId.get(id)));
    const cur = byId.get(currentId ?? '');
    if (cur && !out.includes(cur)) { if (out.length >= cap && out.length) out.pop(); extra(cur, true); }
    return out;
  }
  const chosen: T[] = [];
  const add = (m?: T) => { if (m && !m.locked && !chosen.includes(m) && chosen.length < max) chosen.push(m); };
  add(byId.get(currentId ?? ''));
  if (pickerConfig?.showRecent !== false) recent.slice(0, RECENT_MAX).forEach(id => add(byId.get(id)));
  const feat = items.filter(m => m.featured).sort(cmpDisplay);
  if (feat.length) feat.forEach(add);
  else {
    const vendors = new Map<string, T[]>();
    for (const m of items) { if (m.locked) continue; const k = m.vendor || 'other'; vendors.set(k, [...(vendors.get(k) ?? []), m]); }
    const named = [...vendors.keys()].filter(k => k !== 'other');
    const per = pickerConfig?.perVendorFallback || (named.length <= 3 ? 2 : 1);
    const keys = named.length ? named : vendors.has('other') ? ['other'] : [];
    for (const k of keys.sort((a, b) => vendorRank(a) - vendorRank(b))) [...(vendors.get(k) ?? [])].sort(cmpNewest).slice(0, named.length ? per : 4).forEach(add);
  }
  return chosen.sort(cmpDisplay);
}

function groupByVendor<T extends PickItem>(items: T[]): { key: string; label: string; items: T[] }[] {
  const g = new Map<string, { key: string; label: string; items: T[] }>();
  for (const m of [...items].sort(cmpDisplay)) {
    const key = m.vendor || 'other';
    if (!g.has(key)) g.set(key, { key, label: label(key, m.vendorLabel || tr('其它')), items: [] });
    g.get(key)!.items.push(m);
  }
  return [...g.values()];
}

const promoHint = (m: PickItem): string | undefined => {
  const pr = m.promo;
  if (!pr) return undefined;
  const parts: string[] = [];
  if (pr.efforts && pr.efforts.length > 0) parts.push(tr('限 {0} 档', pr.efforts.join('/')));
  if (pr.userRemainingUses != null) parts.push(tr('剩余 {0} 次', pr.userRemainingUses));
  else if (pr.remainingUses != null) parts.push(tr('限量余 {0} 次', pr.remainingUses));
  if (pr.endsAt) parts.push(tr('至 {0}', new Date(pr.endsAt).toLocaleDateString(locale, { month: 'numeric', day: 'numeric' })));
  return parts.length ? parts.join(' · ') : undefined;
};

export function PromoBadge({ text }: { text: string }) {
  return (
    <span className="inline-flex items-center px-1.5 py-[1px] rounded-md text-[10.5px] font-medium leading-4 shrink-0 bg-[color-mix(in_srgb,var(--lx-accent)_13%,transparent)] text-[var(--lx-accent)] border border-[color-mix(in_srgb,var(--lx-accent)_26%,transparent)]">
      {text}
    </span>
  );
}

const lockHint = (m: PickItem) => m.lockReason || tr('升级到 {0} 档可用', m.needPlan?.name ?? TIER_NAME[m.needTier ?? m.minTier ?? ''] ?? tr('更高'));
const heading = (t: string) => <div className="px-2.5 pt-2 pb-0.5 text-[11px] tracking-wide text-[var(--lx-text-3)]" role="presentation">{t}</div>;

export type EffortStop = { id: string; label: string };

/**
 * 胶囊式思考强度滑块（对标 ChatGPT / Apple 触感滑块）：
 * 粗胶囊底轨 + 强调色左填充 + 轨道内圆点刻度 + 纯白圆形拇指；支持点击、拖拽与方向键调节。
 */
export function PillEffortSlider({ stops, value, onChange }: {
  stops: EffortStop[]; value: string; onChange: (id: string) => void;
}) {
  const trackRef = useRef<HTMLDivElement>(null);
  const [dragging, setDragging] = useState(false);
  const n = stops.length;
  if (n < 2) return null;
  const idx = Math.max(0, stops.findIndex(s => s.id === value));
  const t = idx / (n - 1);

  const pickAt = (clientX: number) => {
    const el = trackRef.current;
    if (!el) return;
    const rect = el.getBoundingClientRect();
    const usable = Math.max(1, rect.width - 32);
    const raw = (clientX - rect.left - 16) / usable;
    const next = Math.round(Math.max(0, Math.min(1, raw)) * (n - 1));
    if (stops[next] && stops[next].id !== value) onChange(stops[next].id);
  };

  return (
    <div className="w-full select-none">
      <div
        ref={trackRef}
        role="slider"
        tabIndex={0}
        aria-label={tr('思考强度')}
        aria-valuemin={0}
        aria-valuemax={n - 1}
        aria-valuenow={idx}
        aria-valuetext={stops[idx]?.label ?? value}
        onPointerDown={e => {
          e.currentTarget.setPointerCapture(e.pointerId);
          setDragging(true);
          pickAt(e.clientX);
        }}
        onPointerMove={e => { if (dragging) pickAt(e.clientX); }}
        onPointerUp={() => setDragging(false)}
        onPointerCancel={() => setDragging(false)}
        onKeyDown={e => {
          if (e.key === 'ArrowRight' || e.key === 'ArrowUp') { e.preventDefault(); onChange(stops[Math.min(n - 1, idx + 1)].id); }
          else if (e.key === 'ArrowLeft' || e.key === 'ArrowDown') { e.preventDefault(); onChange(stops[Math.max(0, idx - 1)].id); }
          else if (e.key === 'Home') { e.preventDefault(); onChange(stops[0].id); }
          else if (e.key === 'End') { e.preventDefault(); onChange(stops[n - 1].id); }
        }}
        className="relative h-8 w-full rounded-full bg-[color-mix(in_srgb,var(--lx-text)_10%,transparent)] cursor-pointer touch-none outline-none focus-visible:ring-2 focus-visible:ring-[var(--lx-accent)]/50"
      >
        {/* 左侧强调色胶囊填充条，包裹圆形拇指 */}
        <div
          className="absolute inset-y-0 left-0 rounded-full bg-[var(--lx-accent)] transition-[width] duration-150 ease-[var(--lx-ease-out)]"
          style={{ width: `calc(32px + (100% - 32px) * ${t})` }}
        />
        {/* 轨道内圆点刻度 */}
        {stops.map((s, i) => {
          const st = i / (n - 1);
          const inside = i < idx;
          return (
            <span
              key={s.id}
              aria-hidden
              className={cx(
                'pointer-events-none absolute top-1/2 -translate-x-1/2 -translate-y-1/2 h-1 w-1 rounded-full transition-colors duration-150',
                i === idx ? 'opacity-0' : inside ? 'bg-white/65' : 'bg-[var(--lx-text-3)]/55',
              )}
              style={{ left: `calc(16px + (100% - 32px) * ${st})` }}
            />
          );
        })}
        {/* 纯白圆形滑块拇指 */}
        <div
          className={cx(
            'pointer-events-none absolute top-[3px] h-[26px] w-[26px] rounded-full bg-white shadow-[0_1px_4px_rgba(0,0,0,0.22),0_0_0_1px_rgba(0,0,0,0.06)] transition-[left,transform] duration-150 ease-[var(--lx-ease-out)]',
            dragging && 'scale-105',
          )}
          style={{ left: `calc(3px + (100% - 32px) * ${t})` }}
        />
      </div>
      {/* 刻度文字（点击直达） */}
      <div className="relative h-5 mt-1.5 text-[11px] text-[var(--lx-text-3)]" aria-hidden>
        {stops.map((s, i) => {
          const st = i / (n - 1);
          return (
            <button
              key={s.id}
              type="button"
              tabIndex={-1}
              onClick={() => onChange(s.id)}
              className={cx(
                'absolute -translate-x-1/2 whitespace-nowrap px-1 py-0.5 rounded transition-colors hover:text-[var(--lx-text)]',
                i === idx && 'text-[var(--lx-text)] font-medium',
              )}
              style={{ left: `calc(16px + (100% - 32px) * ${st})` }}
            >
              {s.label}
            </button>
          );
        })}
      </div>
    </div>
  );
}

/** 思考强度弹窗视图（已选模型 → 居中强度标题 + 当前模型切换入口 + 胶囊滑块） */
export function EffortPopoverCard({
  modelName, promoBadge, effortLabel, stops, value, note, onEffort, onSwitchModel, extra,
}: {
  modelName: string; promoBadge?: string; effortLabel: string; stops: EffortStop[]; value: string; note?: string;
  onEffort: (id: string) => void; onSwitchModel: () => void; extra?: React.ReactNode;
}) {
  return (
    <div className="px-3 pt-2 pb-1.5">
      <div className="flex flex-col items-center text-center mb-3">
        <div className="text-[15px] font-semibold text-[var(--lx-accent)] leading-snug">{effortLabel}</div>
        <button
          type="button"
          onClick={onSwitchModel}
          className="group mt-0.5 inline-flex items-center gap-1 px-2 py-0.5 rounded-md text-[13px] text-[var(--lx-text-2)] hover:text-[var(--lx-text)] hover:bg-[var(--lx-hover)] transition-[background-color,color,transform] duration-150 ease-[var(--lx-ease-out)] active:scale-[0.97] max-w-full"
        >
          <span className="truncate max-w-[175px]">{modelName}</span>
          {promoBadge && <PromoBadge text={promoBadge} />}
          <ChevronRight size={13} className="shrink-0 opacity-70 transition-transform duration-150 ease-[var(--lx-ease-out)] group-hover:translate-x-0.5" />
        </button>
      </div>
      <PillEffortSlider stops={stops} value={value} onChange={onEffort} />
      {note && <div className="mt-1 text-[11px] text-[var(--lx-text-3)] text-center">{note}</div>}
      {extra}
    </div>
  );
}

/** 从模型列表返回思考强度卡片的轻量顶栏 */
export function ModelListBackHeader({ onBack }: { onBack: () => void }) {
  return (
    <div className="flex items-center justify-between gap-2 px-1 pb-1.5 mb-1 border-b border-[var(--lx-border)]">
      <button
        type="button"
        onClick={onBack}
        className="group inline-flex items-center gap-0.5 h-7 px-1.5 rounded-md text-[12px] text-[var(--lx-text-2)] hover:text-[var(--lx-text)] hover:bg-[var(--lx-hover)] transition-[background-color,color,transform] duration-150 ease-[var(--lx-ease-out)] active:scale-[0.97]"
      >
        <ChevronLeft size={14} className="transition-transform duration-150 ease-[var(--lx-ease-out)] group-hover:-translate-x-0.5" />{tr('思考强度')}</button>
      <span className="text-[12px] text-[var(--lx-text-3)] pr-1.5">{tr('切换模型')}</span>
    </div>
  );
}

/**
 * 主模型选择器的内容（参考 Claude / ChatGPT）：
 *  顶部搜索；默认只列“常用”聊天模型 → children（线路等）→ 常用图像模型 → “更多模型”折叠入口。
 *  展开后按厂商小分组，分批渲染；锁定模型灰显放最底；搜索时直接展开全部匹配项。
 */
export function ModelPickerBody({ models: allModels, locked, imgModels, currentId, imgCurrentId, imgActive, imgNote, onPick, onPickImg, children }: {
  models: PickItem[]; locked: PickItem[]; imgModels: PickItem[]; currentId: string; imgCurrentId?: string; imgActive: boolean; imgNote?: string;
  onPick: (id: string) => void; onPickImg?: (id: string) => void; children?: React.ReactNode;
}) {
  const [q, setQ] = useState('');
  const [more, setMore] = useState(false);
  const [limit, setLimit] = useState(BATCH);
  const hybrid = allModels.find(m => m.hybrid);
  const models = useMemo(() => allModels.filter(m => !m.hybrid), [allModels]);
  const recent = useMemo(() => readRecent('chat'), []);
  const recentImg = useMemo(() => readRecent('image'), []);
  const common = useMemo(() => pickCommon(models, currentId, recent, COMMON_MAX), [models, currentId, recent]);
  const imgCommon = useMemo(() => pickCommon(imgModels, imgCurrentId, recentImg, IMG_COMMON_MAX), [imgModels, imgCurrentId, recentImg]);

  const chatRow = (m: PickItem) => (
    <MenuItem
      key={m.id}
      title={m.displayName}
      hint={promoHint(m)}
      role="option"
      aria-selected={!imgActive && m.id === currentId}
      right={
        <span className="inline-flex items-center gap-1.5 shrink-0">
          {m.promo?.badge && <PromoBadge text={m.promo.badge} />}
          {!imgActive && m.id === currentId && <Check size={16} />}
        </span>
      }
      onClick={() => onPick(m.id)}
    />
  );
  const imgRow = (m: PickItem) => m.locked ? (
    <MenuItem key={m.id} title={m.displayName} role="option" aria-selected={false} aria-disabled="true"
      hint={lockHint(m)} right={<span className="inline-flex items-center gap-1.5"><Lock size={14} className="text-[var(--lx-text-3)]" />{!m.lockReason && <UpgradeChip />}</span>} className="text-[var(--lx-text-2)]" onClick={() => { if (!m.lockReason) openUpgrade(); }} />
  ) : (
    <MenuItem key={m.id} title={m.displayName} hint={tr('图片')} role="option" aria-selected={m.id === imgCurrentId}
      right={m.id === imgCurrentId ? <Check size={16} /> : undefined} onClick={() => onPickImg?.(m.id)} />
  );
  // 锁定模型不能选；档位不足时点一下直达升级，临时禁用则仅展示原因
  const lockedRow = (m: PickItem) => (
    <MenuItem key={m.id} title={m.displayName} role="option" aria-selected={false} aria-disabled="true"
      hint={lockHint(m)} right={<span className="inline-flex items-center gap-1.5"><Lock size={14} className="text-[var(--lx-text-3)]" />{!m.lockReason && <UpgradeChip />}</span>} className="text-[var(--lx-text-2)]" onClick={() => { if (!m.lockReason) openUpgrade(); }} />
  );

  const hybridOn = !!hybrid && !imgActive && hybrid.id === currentId;
  const hybridRow = hybrid && (
    <div role="listbox" aria-label={hybrid.displayName} className="mb-1 pb-1 border-b border-[var(--lx-border)]">
      <button type="button" role="option" aria-selected={hybridOn} onClick={() => onPick(hybrid.id)}
        className="w-full flex items-start gap-2.5 px-2.5 py-2 rounded-lg text-left hover:bg-[var(--lx-hover)]">
        <Route size={16} className="mt-0.5 shrink-0 text-[var(--lx-accent)]" aria-hidden />
        <span className="min-w-0 flex-1">
          <span className="block text-sm truncate">{hybrid.displayName}</span>
          {hybrid.description && <span className="block text-xs leading-snug text-[var(--lx-text-3)]">{hybrid.description}</span>}
        </span>
        {hybridOn && <Check size={16} className="mt-0.5 shrink-0" />}
      </button>
    </div>
  );

  const needle = q.trim().toLowerCase();
  const hit = (m: PickItem) => (m.displayName + ' ' + m.id + ' ' + (m.vendorLabel ?? '')).toLowerCase().includes(needle);
  const search = (
    <div className="relative px-1 pb-1.5">
      <Search size={14} className="absolute left-3.5 top-[9px] text-[var(--lx-text-3)] pointer-events-none" />
      <input value={q} onChange={e => { setQ(e.target.value); setLimit(BATCH); }} placeholder={tr('搜索模型')} aria-label={tr('搜索模型')}
        className="w-full h-8 pl-8 pr-2 rounded-lg text-[13px] bg-[var(--lx-hover)] outline-none placeholder:text-[var(--lx-text-3)]" />
    </div>
  );

  // 搜索：直接展开全部匹配项（按厂商分组，锁定的放最后），不显示强度 / 线路
  if (needle) {
    const ms = models.filter(hit), ls = locked.filter(hit), is = imgModels.filter(hit);
    const groups = groupByVendor(ms);
    const hy = !!hybrid && hit(hybrid);
    const rows = ms.length;
    let rest = limit;
    return (
      <div>
        {search}
        <div role="listbox" aria-label={tr('模型搜索结果')} className="max-h-[50dvh] overflow-y-auto overscroll-contain">
          {hy && hybridRow}
          {!hy && rows + ls.length + is.length === 0 && <div className="px-2.5 py-3 text-[13px] text-[var(--lx-text-3)]">{tr('没有匹配的模型')}</div>}
          {groups.map(g => { const part = g.items.slice(0, Math.max(0, rest)); rest -= part.length; return part.length ? <div key={g.key}>{heading(g.label)}{part.map(chatRow)}</div> : null; })}
          {rows > limit && <button type="button" onClick={() => setLimit(limit + BATCH)} className="w-full h-8 text-[13px] text-[var(--lx-text-2)] hover:bg-[var(--lx-hover)] rounded-lg">{tr('显示更多（还有 ')}{rows - limit}{tr(' 个）')}</button>}
          {is.length > 0 && <div>{heading(tr('图像生成'))}{is.slice(0, 20).map(imgRow)}</div>}
          {ls.length > 0 && <div>{heading(label('locked', tr('需升级套餐')))}{ls.map(lockedRow)}</div>}
        </div>
      </div>
    );
  }

  const restChat = models.filter(m => !common.includes(m));
  const restImg = imgModels.filter(m => !imgCommon.includes(m));
  const hasMore = restChat.length + restImg.length + locked.length > 0;
  const groups = groupByVendor(restChat);
  const total = restChat.length;
  let left = limit;
  return (
    <div>
      {models.length + locked.length > 8 && search}
      <div className="max-h-[min(320px,46dvh)] overflow-y-auto overscroll-contain lx-scroll">
        {hybridRow}
        <div role="listbox" aria-label={tr('模型')}>{common.map(chatRow)}</div>
        {children}
        {onPickImg && imgCommon.length > 0 && (
          <div className="mt-1 pt-2 border-t border-[var(--lx-border)]">
            <div className="flex items-baseline gap-2 mb-1 px-2.5 text-xs text-[var(--lx-text-2)]">
              <span className="shrink-0">{tr('图像生成')}</span>
              <span className="min-w-0 truncate text-[var(--lx-text-3)]" title={imgNote || undefined} role="status">{imgNote ? imgNote.replace(/。.*$/, '') : tr('对话里画图时使用')}</span>
            </div>
            <div role="listbox" aria-label={tr('图像生成模型')}>{imgCommon.map(imgRow)}</div>
          </div>
        )}
        {hasMore && (
          <div className="mt-1 pt-1 border-t border-[var(--lx-border)]">
            <button type="button" aria-expanded={more} onClick={() => setMore(!more)}
              className={cx('w-full flex items-center justify-between h-9 px-2.5 rounded-lg text-[14px] hover:bg-[var(--lx-hover)] transition-[background-color,transform] duration-100 ease-[var(--lx-ease-out)] active:scale-[0.99]')}>
              <span>{label('more', tr('更多模型'))}</span>
              <ChevronRight size={15} className={cx('text-[var(--lx-text-2)] transition-transform duration-150 ease-[var(--lx-ease-out)]', more && 'rotate-90')} />
            </button>
            {more && (
              <div role="listbox" aria-label={tr('更多模型')}>
                {groups.map(g => { const part = g.items.slice(0, Math.max(0, left)); left -= part.length; return part.length ? <div key={g.key}>{heading(g.label)}{part.map(chatRow)}</div> : null; })}
                {total > limit && <button type="button" onClick={() => setLimit(limit + BATCH)} className="w-full h-8 text-[13px] text-[var(--lx-text-2)] hover:bg-[var(--lx-hover)] rounded-lg">{tr('显示更多（还有 ')}{total - limit}{tr(' 个）')}</button>}
                {restImg.length > 0 && onPickImg && <div>{heading(tr('更多图像生成模型'))}{restImg.map(imgRow)}</div>}
                {locked.length > 0 && <div>{heading(label('locked', tr('需升级套餐')))}{locked.map(lockedRow)}</div>}
              </div>
            )}
          </div>
        )}
      </div>
    </div>
  );
}
