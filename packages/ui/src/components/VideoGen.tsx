// 聊天里的“生视频参数”浮层（与生图参数对称）：支持选择视频模型、画面比例、分辨率、时长，并自动使用附件图片作为首/尾帧参考图。
import { tr } from '../i18n';
import { useEffect, useState } from 'react';
import { Check, ChevronDown, Lock, RotateCcw, SlidersHorizontal } from 'lucide-react';
import { api, prefs } from '../lib/api';
import { TIER_NAME, openUpgrade, UpgradeChip } from '../lib/plan';
import type { MediaModel } from './ImageGen';
import { MenuItem, Popover, cx } from './ui';

export type VidOpts = {
  model: string;
  aspect: string;
  resolution: string;
  duration: number;
};

const KEY = 'vidgen';
export const emptyVidOpts: VidOpts = { model: '', aspect: '', resolution: '', duration: 0 };

export function loadVidOpts(): VidOpts {
  try {
    const v = JSON.parse(prefs.get(KEY, '{}'));
    return {
      model: String(v.model ?? ''),
      aspect: String(v.aspect ?? ''),
      resolution: String(v.resolution ?? ''),
      duration: Math.max(0, Number(v.duration) || 0),
    };
  } catch {
    return emptyVidOpts;
  }
}

export function saveVidOpts(o: VidOpts) {
  try {
    prefs.set(KEY, JSON.stringify({ model: o.model, aspect: o.aspect, resolution: o.resolution, duration: o.duration }));
  } catch {
    /* ignore */
  }
}

export function useVideoModels(active: boolean) {
  const [list, setList] = useState<MediaModel[] | null>(null);
  useEffect(() => {
    if (!active || list) return;
    api<{ data: MediaModel[] }>('/models?kind=video&includeLocked=1').then(r => setList(r.data)).catch(() => setList([]));
  }, [active, list]);
  return list;
}

export const currentVideoModel = (list: MediaModel[] | null, o: VidOpts) =>
  list?.find(m => m.id === o.model && !m.locked) ?? list?.find(m => !m.locked);

export function vidParams(o: VidOpts, m?: MediaModel) {
  const media = (m?.media ?? {}) as { aspectRatios?: string[]; resolutions?: string[]; durations?: number[] };
  const p: Record<string, unknown> = {};
  if (o.aspect && media.aspectRatios?.includes(o.aspect)) p.aspectRatio = o.aspect;
  if (o.resolution && media.resolutions?.includes(o.resolution)) p.resolution = o.resolution;
  if (o.duration > 0 && media.durations?.includes(o.duration)) p.duration = o.duration;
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

export function VideoOptionsPopover({
  list,
  opts,
  onChange,
}: {
  list: MediaModel[] | null;
  opts: VidOpts;
  onChange: (o: VidOpts) => void;
}) {
  const cur = currentVideoModel(list, opts);
  const media = (cur?.media ?? {}) as {
    aspectRatios?: string[];
    resolutions?: string[];
    durations?: number[];
    supportsRefImages?: boolean;
  };
  const set = (patch: Partial<VidOpts>) => onChange({ ...opts, ...patch });

  useEffect(() => {
    if (!cur) return;
    const fix: Partial<VidOpts> = {};
    if (opts.model !== cur.id) fix.model = cur.id;
    if (opts.aspect && !media.aspectRatios?.includes(opts.aspect)) fix.aspect = '';
    if (opts.resolution && !media.resolutions?.includes(opts.resolution)) fix.resolution = '';
    if (opts.duration > 0 && !media.durations?.includes(opts.duration)) fix.duration = 0;
    if (Object.keys(fix).length) onChange({ ...opts, ...fix });
  }, [cur?.id, opts.model, opts.aspect, opts.resolution, opts.duration]); // eslint-disable-line react-hooks/exhaustive-deps

  const customParts = [
    opts.aspect,
    opts.resolution,
    opts.duration > 0 ? tr('{0}秒', opts.duration) : '',
  ].filter(Boolean);
  const hasCustom = customParts.length > 0;
  const triggerText = hasCustom ? customParts.join(' · ') : tr('视频参数');

  return (
    <Popover
      align="left"
      trigger={({ toggle }) => (
        <button
          type="button"
          onClick={toggle}
          className={cx(
            'inline-flex items-center gap-1 h-7 px-2.5 rounded-full text-[12px] border transition-[background-color,border-color,color] duration-150',
            hasCustom
              ? 'border-[color-mix(in_srgb,var(--lx-accent)_38%,transparent)] bg-[color-mix(in_srgb,var(--lx-accent)_8%,transparent)] text-[var(--lx-accent)]'
              : 'border-[var(--lx-border)] bg-[var(--lx-surface)] text-[var(--lx-text-2)] hover:bg-[var(--lx-hover)] hover:text-[var(--lx-text)]',
          )}
        >
          <SlidersHorizontal size={12} />
          <span className="truncate max-w-[160px]">{triggerText}</span>
          <ChevronDown size={12} className="opacity-70" />
        </button>
      )}
    >
      {close => (
        <div className="w-[288px] p-3 flex flex-col gap-3">
          <div className="flex items-center justify-between">
            <span className="text-[12.5px] font-medium text-[var(--lx-text)]">{tr('视频生成参数')}</span>
            {hasCustom && (
              <button
                type="button"
                onClick={() => set({ aspect: '', resolution: '', duration: 0 })}
                className="inline-flex items-center gap-1 text-[11.5px] text-[var(--lx-text-3)] hover:text-[var(--lx-text)]"
              >
                <RotateCcw size={11} />{tr('恢复默认')}
              </button>
            )}
          </div>

          {list && list.length > 0 && (
            <div className="flex flex-col gap-1">
              <div className="text-[11.5px] text-[var(--lx-text-3)]">{tr('视频模型')}</div>
              <div className="max-h-36 overflow-y-auto flex flex-col gap-0.5 rounded-lg border border-[var(--lx-border)] p-1">
                {list.map(m => (
                  <MenuItem
                    key={m.id}
                    title={m.displayName}
                    icon={m.locked ? <Lock size={13} /> : undefined}
                    onClick={() => {
                      if (m.locked) {
                        openUpgrade();
                        close();
                        return;
                      }
                      set({ model: m.id });
                    }}
                    className={cx('py-1.5 text-[12.5px]', m.locked && 'opacity-65')}
                    right={
                      m.locked ? (
                        <UpgradeChip label={m.needPlan?.name || (m.needTier ? TIER_NAME[m.needTier] : '') || tr('升级')} />
                      ) : cur?.id === m.id ? (
                        <Check size={14} className="text-[var(--lx-accent)] shrink-0" />
                      ) : undefined
                    }
                  />
                ))}
              </div>
            </div>
          )}

          {media.aspectRatios && media.aspectRatios.length > 0 && (
            <PillRow
              label={tr('画幅比例')}
              value={opts.aspect}
              options={[{ value: '', label: tr('自动') }, ...media.aspectRatios.map(r => ({ value: r, label: r }))]}
              onChange={aspect => set({ aspect })}
            />
          )}

          {media.resolutions && media.resolutions.length > 0 && (
            <PillRow
              label={tr('分辨率')}
              value={opts.resolution}
              options={[{ value: '', label: tr('自动') }, ...media.resolutions.map(r => ({ value: r, label: r }))]}
              onChange={resolution => set({ resolution })}
            />
          )}

          {media.durations && media.durations.length > 0 && (
            <PillRow
              label={tr('时长')}
              value={opts.duration ? String(opts.duration) : ''}
              options={[{ value: '', label: tr('自动') }, ...media.durations.map(d => ({ value: String(d), label: tr('{0}秒', d) }))]}
              onChange={v => set({ duration: Number(v) || 0 })}
            />
          )}

          {media.supportsRefImages && (
            <div className="text-[11px] text-[var(--lx-text-3)] leading-relaxed border-t border-[var(--lx-border)] pt-2">
              {tr('提示：在输入框直接上传 1~2 张图片将自动作为首帧 / 尾帧参考图生成图生视频。')}
            </div>
          )}
        </div>
      )}
    </Popover>
  );
}
