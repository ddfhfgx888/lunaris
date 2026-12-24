// 管理后台图表：单一纵轴，带刻度、图例、悬停 / 键盘读数和表格视图。颜色见 global.css 的 --lx-chart-*（已按两种主题校验）。
import { tr } from '../i18n';
import { useEffect, useId, useRef, useState, type ReactNode } from 'react';
import { cx } from './ui';
import { EmptyState, TextLink } from './AdminUi';

export const chartColor = (i: number) => `var(--lx-chart-${i + 1})`;

export type Series = { key: string; label: string; kind?: 'bar' | 'line'; color?: string };
type Point = Record<string, unknown>;

function useWidth() {
  const ref = useRef<HTMLDivElement>(null);
  const [w, setW] = useState(0);
  useEffect(() => {
    const el = ref.current;
    if (!el) return;
    const ro = new ResizeObserver(([e]) => setW(e.contentRect.width));
    ro.observe(el);
    return () => ro.disconnect();
  }, []);
  return [ref, w] as const;
}

/** 好读的刻度：1 / 2 / 5 × 10ⁿ */
function ticks(min: number, max: number, want = 4): number[] {
  if (max === min) max = min + 1;
  const raw = (max - min) / want, mag = 10 ** Math.floor(Math.log10(raw));
  const step = ([1, 2, 5, 10].find(m => m * mag >= raw) ?? 10) * mag;
  const out: number[] = [];
  for (let v = Math.floor(min / step) * step; v < max + step * 0.999; v += step) out.push(Number(v.toPrecision(12)));
  return out;
}

const num = (v: unknown) => (typeof v === 'number' && Number.isFinite(v) ? v : 0);

export const Legend = ({ series }: { series: readonly Series[] }) => (
  <ul className="flex flex-wrap gap-x-4 gap-y-1 text-xs text-[var(--lx-text-2)]">
    {series.map((s, i) => (
      <li key={s.key} className="inline-flex items-center gap-1.5">
        <span aria-hidden className={s.kind === 'line' ? 'h-0.5 w-3.5 rounded-full' : 'h-2.5 w-2.5 rounded-[3px]'} style={{ background: s.color ?? chartColor(i) }} />{s.label}
      </li>
    ))}
  </ul>
);

/**
 * 按日期的趋势图。所有序列共用一个纵轴，单位不同的指标请分成两张图。
 * format 用于读数，axisFormat 用于刻度。
 */
export function TrendChart({ data, x, series, format, axisFormat = format, label, height = 220, actions }: {
  data: readonly Point[]; x: string; series: readonly Series[]; format: (v: number) => string; axisFormat?: (v: number) => string;
  /** 图表标题，也作为读屏名称 */
  label: string; height?: number; actions?: ReactNode;
}) {
  const [ref, w] = useWidth();
  const [at, setAt] = useState<number | null>(null);
  const [table, setTable] = useState(false);
  const titleId = useId();
  const bars = series.filter(s => s.kind !== 'line'), lines = series.filter(s => s.kind === 'line');
  const all = data.flatMap(d => series.map(s => num(d[s.key])));
  const T = ticks(Math.min(0, ...all), Math.max(0, ...all));
  const lo = T[0], hi = T[T.length - 1];
  const padL = 12 + Math.max(...T.map(t => axisFormat(t).length)) * 6.6, padB = 22, padT = 8;
  const plotW = Math.max(0, w - padL - 4), plotH = height - padB - padT;
  const y = (v: number) => padT + plotH * (1 - (v - lo) / (hi - lo));
  const slot = plotW / Math.max(1, data.length);
  const cx0 = (i: number) => padL + slot * (i + 0.5);
  const barW = Math.max(2, Math.min(18, (slot * 0.68 - (bars.length - 1) * 2) / Math.max(1, bars.length)));
  const groupW = barW * bars.length + 2 * (bars.length - 1);
  const every = Math.max(1, Math.ceil(data.length / Math.max(2, Math.floor(plotW / 76))));
  const short = (s: unknown) => String(s ?? '').replace(/^\d{4}-/, '');
  const color = (s: Series) => s.color ?? chartColor(series.indexOf(s));
  const cur = at == null ? null : data[at];

  const pick = (clientX: number) => {
    const r = ref.current?.getBoundingClientRect();
    if (!r || data.length === 0) return;
    setAt(Math.max(0, Math.min(data.length - 1, Math.floor((clientX - r.left - padL) / slot))));
  };
  const key = (e: React.KeyboardEvent) => {
    const d = e.key === 'ArrowRight' ? 1 : e.key === 'ArrowLeft' ? -1 : 0;
    if (d) { e.preventDefault(); setAt(i => Math.max(0, Math.min(data.length - 1, (i ?? (d > 0 ? -1 : data.length)) + d))); }
    else if (e.key === 'Escape') setAt(null);
  };

  return (
    <figure aria-labelledby={titleId} className="m-0">
      <figcaption className="flex flex-wrap items-center justify-between gap-x-4 gap-y-2 mb-3">
        <span id={titleId} className="text-[15px] font-semibold">{label}</span>
        <span className="flex flex-wrap items-center gap-x-4 gap-y-1">
          {series.length > 1 && <Legend series={series} />}
          {actions}
          {data.length > 0 && <TextLink onClick={() => setTable(t => !t)} aria-pressed={table}>{table ? tr('看图表') : tr('看表格')}</TextLink>}
        </span>
      </figcaption>
      {data.length === 0 ? <EmptyState title={tr('这段时间没有数据')} /> : table ? (
        <div className="overflow-auto max-h-[280px]" tabIndex={0} aria-label={label}>
          <table className="w-full text-[13px] lx-num">
            <thead><tr><th className="text-left font-medium text-[var(--lx-text-2)] py-1.5 pr-4 sticky top-0 bg-[var(--lx-surface)]">{tr('日期')}</th>{series.map(s => <th key={s.key} className="text-right font-medium text-[var(--lx-text-2)] py-1.5 pl-4 sticky top-0 bg-[var(--lx-surface)]">{s.label}</th>)}</tr></thead>
            <tbody>{data.map((d, i) => <tr key={i}><td className="py-1.5 pr-4 border-t border-[var(--lx-border)]">{String(d[x])}</td>{series.map(s => <td key={s.key} className="text-right py-1.5 pl-4 border-t border-[var(--lx-border)]">{format(num(d[s.key]))}</td>)}</tr>)}</tbody>
          </table>
        </div>
      ) : (
        <div ref={ref} className="relative touch-pan-y rounded" style={{ height }} tabIndex={0} role="group" aria-label={tr('{0}，左右方向键逐日查看', label)}
          onKeyDown={key} onBlur={() => setAt(null)} onPointerMove={e => pick(e.clientX)} onPointerDown={e => pick(e.clientX)} onPointerLeave={() => setAt(null)}>
          {w > 0 && (
            <svg width={w} height={height} aria-hidden className="block">
              {T.map(t => (
                <g key={t}>
                  <line x1={padL} x2={w} y1={y(t)} y2={y(t)} stroke={t === 0 ? 'var(--lx-border-strong)' : 'var(--lx-border)'} />
                  <text x={padL - 8} y={y(t) + 4} textAnchor="end" fontSize="11" fill="var(--lx-text-2)" className="lx-num">{axisFormat(t)}</text>
                </g>
              ))}
              {at != null && <rect x={padL + slot * at} y={padT} width={slot} height={plotH} fill="var(--lx-hover)" />}
              {data.map((d, i) => (
                <g key={i}>
                  {bars.map((s, j) => {
                    const v = num(d[s.key]), a = y(Math.max(0, v)), b = y(Math.min(0, v)), h = Math.max(v === 0 ? 0 : 1, b - a);
                    return <rect key={s.key} x={cx0(i) - groupW / 2 + j * (barW + 2)} y={v < 0 ? b - h : a} width={barW} height={h} rx={Math.min(3, barW / 3, h / 2)} fill={color(s)} />;
                  })}
                  {i % every === 0 && <text x={cx0(i)} y={height - 6} textAnchor="middle" fontSize="11" fill="var(--lx-text-2)" className="lx-num">{short(d[x])}</text>}
                </g>
              ))}
              {lines.map(s => (
                <g key={s.key}>
                  <polyline fill="none" stroke={color(s)} strokeWidth="2" strokeLinejoin="round" strokeLinecap="round" points={data.map((d, i) => `${cx0(i)},${y(num(d[s.key]))}`).join(' ')} />
                  {(at != null || data.length === 1) && <circle cx={cx0(at ?? 0)} cy={y(num(data[at ?? 0][s.key]))} r="4" fill={color(s)} stroke="var(--lx-surface)" strokeWidth="2" />}
                </g>
              ))}
            </svg>
          )}
          {cur && (
            <div role="status" className="lx-pop absolute top-1 z-10 px-3 py-2 text-xs pointer-events-none min-w-[150px]"
              style={{ borderRadius: 'var(--lx-radius-button)', ...(cx0(at!) > w / 2 ? { right: w - cx0(at!) + slot / 2 + 6 } : { left: cx0(at!) + slot / 2 + 6 }) }}>
              <div className="font-medium mb-1 lx-num">{String(cur[x])}</div>
              {series.map(s => (
                <div key={s.key} className="flex items-center justify-between gap-4 leading-5">
                  <span className="inline-flex items-center gap-1.5 text-[var(--lx-text-2)]"><span aria-hidden className="h-2 w-2 rounded-[2px]" style={{ background: color(s) }} />{s.label}</span>
                  <span className="lx-num">{format(num(cur[s.key]))}</span>
                </div>
              ))}
            </div>
          )}
        </div>
      )}
    </figure>
  );
}

export type RankItem = { id: string; label: ReactNode; value: number; note?: ReactNode; onClick?: () => void };

/** 排行：名称、数值和相对长度。只用一种颜色，因为长度已经表达大小 */
export function RankList({ items, format, empty = tr('这段时间没有数据') }: { items: readonly RankItem[]; format: (v: number) => string; empty?: string }) {
  const max = Math.max(0, ...items.map(i => i.value));
  if (items.length === 0) return <div className="text-[13px] text-[var(--lx-text-2)] py-6 text-center">{empty}</div>;
  return (
    <ol className="flex flex-col gap-0.5 -mx-2">
      {items.map(it => {
        const body = (
          <>
            <span className="flex items-baseline justify-between gap-3 text-[13.5px]"><span className="truncate min-w-0">{it.label}</span><span className="lx-num shrink-0">{format(it.value)}</span></span>
            <span className="mt-1 flex items-center gap-3">
              <span aria-hidden className="h-1 flex-1 rounded-full bg-[var(--lx-hover)] overflow-hidden"><span className="block h-full rounded-full" style={{ width: `${max ? (Math.max(0, it.value) / max) * 100 : 0}%`, background: chartColor(0) }} /></span>
              {it.note && <span className="text-xs text-[var(--lx-text-2)] lx-num shrink-0">{it.note}</span>}
            </span>
          </>
        );
        const cls = 'block w-full text-left px-2 py-1.5 rounded-lg';
        return <li key={it.id}>{it.onClick ? <button type="button" onClick={it.onClick} className={cx(cls, 'hover:bg-[var(--lx-hover)] transition-colors duration-150')}>{body}</button> : <div className={cls}>{body}</div>}</li>;
      })}
    </ol>
  );
}
