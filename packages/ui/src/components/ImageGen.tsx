// 聊天里的“生图参数”（仿 ChatGPT 折叠胶囊）：默认收起，参数可完全由对话模型根据描述传导，也可点开微调模型/比例/尺寸/质量/张数。
// 参考图不再单独设置，直接通过主输入框「+」添加（或拖入/粘贴图片）即可自动作为参考图传入。
import { tr } from '../i18n';
import { useEffect, useState } from 'react';
import { Check, ChevronDown, Lock, RotateCcw, SlidersHorizontal } from 'lucide-react';
import { api, prefs } from '../lib/api';
import { TIER_NAME, openUpgrade, UpgradeChip } from '../lib/plan';
import type { Generation } from './Gallery';
import { MenuItem, Popover, cx } from './ui';

export type MediaModel = {
  id: string;
  displayName: string;
  vendor?: string;
  vendorLabel?: string;
  featured?: boolean;
  locked?: boolean;
  needTier?: string;
  needPlan?: { name?: string };
  media?: {
    sizes?: string[];
    aspectRatios?: string[];
    maxImages?: number;
    qualities?: string[];
    supportsRefImages?: boolean;
    maxRefImages?: number;
    unitPrice?: number;
  };
};

export type ImgOpts = {
  model: string;
  aspect: string;
  size: string;
  quality: string;
  n: number;
};

const KEY = 'imggen';
export const emptyImgOpts: ImgOpts = { model: '', aspect: '', size: '', quality: '', n: 1 };

/** 读上次的选择；存储不可用或内容坏了就用默认值（所有参数默认自动，由对话模型传导）。 */
export function loadImgOpts(): ImgOpts {
  try {
    const v = JSON.parse(prefs.get(KEY, '{}'));
    return {
      model: String(v.model ?? ''),
      aspect: String(v.aspect ?? ''),
      size: String(v.size ?? ''),
      quality: String(v.quality ?? ''),
      n: Math.max(1, Number(v.n) || 1),
    };
  } catch {
    return emptyImgOpts;
  }
}

export function saveImgOpts(o: ImgOpts) {
  try {
    prefs.set(KEY, JSON.stringify({ model: o.model, aspect: o.aspect, size: o.size, quality: o.quality, n: o.n }));
  } catch {
    /* 存储不可用 */
  }
}

/** 从一条已有作品还原选项（图库里“用此提示词再生成”）。 */
export function optsFromGeneration(g: Generation, base: ImgOpts): ImgOpts {
  const p = g.params ?? {};
  return {
    ...base,
    model: g.model,
    aspect: String(p.aspectRatio ?? ''),
    size: String(p.size ?? ''),
    quality: String(p.quality ?? ''),
    n: Math.max(1, Number(p.n ?? 1) || 1),
  };
}

/** 默认模型变了（主模型选择器或 设置 → 默认模型）：两处互相通知，各自重新读取 */
export const DEFAULTS_EVENT = 'lx:default-models';
export const notifyDefaultsChanged = () => window.dispatchEvent(new Event(DEFAULTS_EVENT));

/** 可选的生图模型（含被档位锁定的，灰显） */
export function useImageModels(active: boolean) {
  const [list, setList] = useState<MediaModel[] | null>(null);
  useEffect(() => {
    if (!active || list) return;
    api<{ data: MediaModel[] }>('/models?kind=image&includeLocked=1').then(r => setList(r.data)).catch(() => setList([]));
  }, [active, list]);
  return list;
}

/** 当前生效的模型：选中的那个（没被锁），否则第一个可用的 */
export const currentImageModel = (list: MediaModel[] | null, o: ImgOpts) =>
  list?.find(m => m.id === o.model && !m.locked) ?? list?.find(m => !m.locked);

/** 仅返回用户手动指定的非默认参数；空对象表示全部交由对话模型传导。 */
export function imgParams(o: ImgOpts, m?: MediaModel) {
  const media = m?.media ?? {};
  const p: Record<string, unknown> = {};
  if (o.size && media.sizes?.includes(o.size)) p.size = o.size;
  if (o.aspect && media.aspectRatios?.includes(o.aspect)) p.aspectRatio = o.aspect;
  if (o.quality && media.qualities?.includes(o.quality)) p.quality = o.quality;
  if (o.n > 1) p.n = Math.min(o.n, media.maxImages ?? 1);
  return p;
}

function PillRow({
  label,
  value,
  options,
  onChange,
}: {
  label: string;
  value: string;
  options: { value: string; label: string }[];
  onChange: (v: string) => void;
}) {
  return (
    <div className="flex flex-col gap-1.5">
      <div className="text-[11.5px] text-[var(--lx-text-3)]">{label}</div>
      <div className="flex flex-wrap gap-1.5">
        {options.map(opt => {
          const active = value === opt.value;
          return (
            <button
              key={opt.value}
              type="button"
              onClick={() => onChange(opt.value)}
              className={cx(
                'h-7 px-2.5 rounded-lg text-[12px] border transition-[background-color,border-color,color,transform] duration-120 active:scale-[0.97]',
                active
                  ? 'border-[var(--lx-accent)] bg-[color-mix(in_srgb,var(--lx-accent)_12%,transparent)] text-[var(--lx-accent)] font-medium'
                  : 'border-[var(--lx-border)] bg-[var(--lx-surface)] text-[var(--lx-text-2)] hover:bg-[var(--lx-hover)] hover:text-[var(--lx-text)]',
              )}
            >
              {opt.label}
            </button>
          );
        })}
      </div>
    </div>
  );
}

/** 折叠在输入框工具栏里的生图参数浮层（默认收起，仅在需要微调时展开）。 */
export function ImageOptionsPopover({
  list,
  opts,
  onChange,
}: {
  list: MediaModel[] | null;
  opts: ImgOpts;
  onChange: (o: ImgOpts) => void;
}) {
  const cur = currentImageModel(list, opts);
  const media = cur?.media ?? {};
  const set = (patch: Partial<ImgOpts>) => onChange({ ...opts, ...patch });

  // 当前模型不支持的参数值回到自动
  useEffect(() => {
    if (!cur) return;
    const fix: Partial<ImgOpts> = {};
    if (opts.model !== cur.id) fix.model = cur.id;
    if (opts.aspect && !media.aspectRatios?.includes(opts.aspect)) fix.aspect = '';
    if (opts.size && !media.sizes?.includes(opts.size)) fix.size = '';
    if (opts.quality && !media.qualities?.includes(opts.quality)) fix.quality = '';
    if (opts.n > (media.maxImages ?? 1)) fix.n = media.maxImages ?? 1;
    if (Object.keys(fix).length) onChange({ ...opts, ...fix });
  }); // eslint-disable-line react-hooks/exhaustive-deps

  const customParts = [
    opts.aspect,
    opts.size,
    opts.quality,
    opts.n > 1 ? tr('{0}张', opts.n) : '',
  ].filter(Boolean);
  const hasCustom = customParts.length > 0;
  const triggerText = hasCustom ? customParts.join(' · ') : tr('参数');

  return (
    <Popover
      up
      width="w-72"
      trigger={({ open, toggle }) => (
        <button
          type="button"
          aria-label={tr('生图参数')}
          aria-expanded={open}
          onClick={toggle}
          data-testid="image-options-trigger"
          className={cx(
            'inline-flex items-center gap-1.5 h-7 px-2.5 rounded-full text-[12.5px] transition-[background-color,color,transform] duration-150 ease-[var(--lx-ease-out)] active:scale-[0.97]',
            open || hasCustom
              ? 'bg-[var(--lx-hover)] text-[var(--lx-text)]'
              : 'text-[var(--lx-text-2)] hover:bg-[var(--lx-hover)] hover:text-[var(--lx-text)]',
          )}
        >
          <SlidersHorizontal size={12} strokeWidth={1.8} />
          <span className="max-w-[140px] truncate">{triggerText}</span>
        </button>
      )}
    >
      {() => (
        <div className="p-3 flex flex-col gap-3 max-h-[60vh] overflow-y-auto" data-testid="image-options">
          <div className="flex items-start justify-between gap-2">
            <div>
              <div className="text-[13px] font-medium text-[var(--lx-text)]">{tr('生图参数')}</div>
              <div className="text-[11.5px] text-[var(--lx-text-3)] mt-0.5">{tr('默认由对话模型按描述自动传导')}</div>
            </div>
            {hasCustom && (
              <button
                type="button"
                onClick={() => set({ aspect: '', size: '', quality: '', n: 1 })}
                className="inline-flex items-center gap-1 text-[11.5px] text-[var(--lx-text-2)] hover:text-[var(--lx-text)] shrink-0"
              >
                <RotateCcw size={11} />{tr('恢复自动')}</button>
            )}
          </div>

          {list && list.length === 0 ? (
            <div className="text-[12.5px] text-[var(--lx-text-2)]">{tr('管理员尚未配置图片生成模型。')}</div>
          ) : (
            <div className="flex flex-col gap-1.5">
              <div className="text-[11.5px] text-[var(--lx-text-3)]">{tr('生图模型')}</div>
              <Popover
                up
                width="w-64"
                trigger={({ open, toggle }) => (
                  <button
                    type="button"
                    aria-label={tr('选择生图模型')}
                    aria-expanded={open}
                    onClick={toggle}
                    className={cx(
                      'h-8 w-full px-2.5 rounded-lg border border-[var(--lx-border-strong)] bg-[var(--lx-surface)] text-[12.5px] inline-flex items-center justify-between gap-2 text-left hover:bg-[var(--lx-hover)]',
                      open && 'bg-[var(--lx-hover)]',
                    )}
                  >
                    <span className="truncate">{cur?.displayName ?? (list ? tr('没有可用模型') : tr('加载中…'))}</span>
                    <ChevronDown size={13} className="shrink-0 text-[var(--lx-text-2)]" />
                  </button>
                )}
              >
                {close => (
                  <div role="listbox" aria-label={tr('生图模型')}>
                    {(list ?? []).map(m =>
                      m.locked ? (
                        <MenuItem
                          key={m.id}
                          title={m.displayName}
                          role="option"
                          aria-selected={false}
                          aria-disabled="true"
                          hint={tr('升级到 {0} 档可用', m.needPlan?.name ?? TIER_NAME[m.needTier ?? ''] ?? tr('更高'))}
                          right={
                            <span className="inline-flex items-center gap-1.5">
                              <Lock size={14} className="text-[var(--lx-text-3)]" />
                              <UpgradeChip />
                            </span>
                          }
                          className="text-[var(--lx-text-2)]"
                          onClick={() => {
                            close();
                            openUpgrade();
                          }}
                        />
                      ) : (
                        <MenuItem
                          key={m.id}
                          title={m.displayName}
                          role="option"
                          aria-selected={m.id === cur?.id}
                          right={m.id === cur?.id ? <Check size={15} /> : undefined}
                          onClick={() => {
                            set({ model: m.id });
                            close();
                          }}
                        />
                      ),
                    )}
                  </div>
                )}
              </Popover>
            </div>
          )}

          {!!media.aspectRatios?.length && (
            <PillRow
              label={tr('比例')}
              value={opts.aspect}
              options={[{ value: '', label: tr('自动') }, ...media.aspectRatios.map(a => ({ value: a, label: a }))]}
              onChange={v => set({ aspect: v, size: v ? '' : opts.size })}
            />
          )}

          {!!media.sizes?.length && (
            <PillRow
              label={tr('尺寸')}
              value={opts.size}
              options={[{ value: '', label: tr('自动') }, ...media.sizes.map(s => ({ value: s, label: s }))]}
              onChange={v => set({ size: v, aspect: v ? '' : opts.aspect })}
            />
          )}

          {!!media.qualities?.length && (
            <PillRow
              label={tr('质量')}
              value={opts.quality}
              options={[{ value: '', label: tr('自动') }, ...media.qualities.map(q => ({ value: q, label: q }))]}
              onChange={v => set({ quality: v })}
            />
          )}

          {(media.maxImages ?? 1) > 1 && (
            <PillRow
              label={tr('张数')}
              value={String(opts.n)}
              options={Array.from({ length: Math.min(4, media.maxImages!) }, (_, i) => ({
                value: String(i + 1),
                label: i === 0 ? tr('自动 / 1 张') : tr('{0} 张', i + 1),
              }))}
              onChange={v => set({ n: Number(v) || 1 })}
            />
          )}

          <div className="pt-2 border-t border-[var(--lx-border)] text-[11.5px] text-[var(--lx-text-3)]">{tr('需要参考图时，直接点输入框左下角「+」添加图片或粘贴图片即可。')}</div>
        </div>
      )}
    </Popover>
  );
}
