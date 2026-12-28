// 管理后台共用组件：页头操作、分区、工具栏、表格（含手机卡片视图）、抽屉、表单、状态与指标。
// 新页面请先用这里的组件，不要再手写表格外框、加载 / 空 / 错误状态或确认文案。
import { locale, tr } from '../i18n';
import {
  createContext, useCallback, useContext, useEffect, useId, useMemo, useRef, useState,
  type InputHTMLAttributes, type ReactNode, type SelectHTMLAttributes, type TextareaHTMLAttributes,
} from 'react';
import { createPortal } from 'react-dom';
import { AlertTriangle, CheckCircle2, ChevronLeft, ChevronRight, CircleAlert, Copy, Info, MoreHorizontal, RefreshCw, Search, X } from 'lucide-react';
import { api, ApiError } from '../lib/api';
import { copyText, showToast } from '../lib/copy';
import { confirmDialog } from '../lib/dialogs';
import { currencySymbol } from '../lib/money';
import { confirmDiscard, useUnsavedGuard } from '../lib/adminNav';
import { useMediaQuery } from '../lib/overlay';
import { TIER_NAME } from '../lib/plan';
import { Button } from './Button';
import { cx, Drawer, fieldCls, IconButton, MenuItem, Popover, Switch } from './ui';

// ---------------------------------------------------------------- 数据

export const errText = (e: unknown, fallback = tr('操作失败')) => (e instanceof ApiError ? e.message : e instanceof TypeError ? tr('网络错误，请稍后再试') : fallback);

/** 读取一个接口。loading 只在请求进行中为真；重新读取成功后旧错误会清掉，失败时保留旧数据 */
export function useData<T>(path: string) {
  const [data, setData] = useState<T | null>(null);
  const [err, setErr] = useState('');
  const [loading, setLoading] = useState(true);
  const seq = useRef(0);
  const reload = useCallback(() => {
    const n = ++seq.current;
    setLoading(true);
    api<T>(path)
      .then(d => { if (n === seq.current) { setData(d); setErr(''); } })
      .catch(e => { if (n === seq.current) setErr(errText(e, tr('加载失败'))); })
      .finally(() => { if (n === seq.current) setLoading(false); });
  }, [path]);
  useEffect(() => { reload(); return () => { seq.current++; }; }, [reload]);
  return { data, err, loading, reload };
}

/** 执行一次写操作：失败弹出原因并返回 false，成功可选提示 */
export async function runAction(fn: () => Promise<unknown>, okText?: string): Promise<boolean> {
  try {
    await fn();
    if (okText) showToast(okText, 'ok');
    return true;
  } catch (e) {
    showToast(errText(e), 'err');
    return false;
  }
}

/** 危险操作确认：写清对象与后果。effects 每条一行 */
export function confirmAction({ action, target, effects = [], danger = true }: { action: string; target: string; effects?: string[]; danger?: boolean }) {
  return confirmDialog({
    title: action,
    message: [target, ...(effects.length ? ['', ...effects.map(e => (effects.length > 1 ? `· ${e}` : e))] : [])].join('\n'),
    confirmText: action,
    danger,
  });
}

/** 编辑草稿：和初始值不同即为未保存 */
export function useDraft<T extends object>(initial: T | null | undefined) {
  const [base, setBase] = useState<T | null>(initial ?? null);
  const [v, setV] = useState<T | null>(initial ?? null);
  const key = JSON.stringify(initial ?? null);
  useEffect(() => { const next = JSON.parse(key) as T | null; setBase(next); setV(next); }, [key]);
  const dirty = JSON.stringify(v) !== JSON.stringify(base);
  const set = useCallback((patch: Partial<T>) => setV(cur => (cur ? { ...cur, ...patch } : cur)), []);
  return { v, set, dirty, reset: () => setV(base), commit: () => setBase(v) };
}

// ---------------------------------------------------------------- 数字与时间

/** 列表里的金额：两位小数；不足一分写成 <0.01。精确值放在 title 里 */
export function moneyBrief(v?: number | null): string {
  if (v == null || !Number.isFinite(v)) return '—';
  const s = currencySymbol(), a = Math.abs(v), sign = v < 0 ? '-' : '';
  if (a > 0 && a < 0.01) return `${sign}<${s}0.01`;
  return `${sign}${s}${a.toLocaleString(locale, { minimumFractionDigits: 2, maximumFractionDigits: 2 })}`;
}
export const Money = ({ v, className }: { v?: number | null; className?: string }) => (
  <span className={cx('lx-num whitespace-nowrap', className)} title={v == null ? undefined : `${currencySymbol()}${v}`}>{moneyBrief(v)}</span>
);
export const count = (n?: number | null) => (n == null ? '—' : n.toLocaleString(locale));
export const compact = (n?: number | null) => (n == null ? '—' : new Intl.NumberFormat(locale, { notation: 'compact', maximumFractionDigits: 1 }).format(n));
export const percent = (v?: number | null, digits = 1) => (v == null || !Number.isFinite(v) ? '—' : `${(v * 100).toFixed(digits)}%`);

/** 列表里的时间：今年省略年份，到分钟；完整时间放在 title 里 */
export function When({ at, dateOnly = false }: { at?: string | null; dateOnly?: boolean }) {
  if (!at) return <span className="text-[var(--lx-text-2)]">—</span>;
  const d = new Date(at);
  const sameYear = d.getFullYear() === new Date().getFullYear();
  const text = d.toLocaleString(locale, {
    ...(sameYear ? {} : { year: 'numeric' }), month: '2-digit', day: '2-digit',
    ...(dateOnly ? {} : { hour: '2-digit', minute: '2-digit', hour12: false }),
  });
  return <time dateTime={d.toISOString()} title={d.toLocaleString(locale, { hour12: false })} className="lx-num whitespace-nowrap">{text}</time>;
}

// ---------------------------------------------------------------- 页头

/** Shell 提供的页头操作区；为空时 PageActions 原地显示 */
export const HeaderSlotContext = createContext<HTMLElement | null>(null);

/** 把本页的操作按钮放进页头右侧。一页只放一个 primary，其余用 quiet 或 RowMenu */
export function PageActions({ children }: { children: ReactNode }) {
  const slot = useContext(HeaderSlotContext);
  if (slot) return createPortal(children, slot);
  return <div className="flex flex-wrap items-center justify-end gap-2">{children}</div>;
}

export function PageHeader({ title, description, eyebrow, actions, slotRef }: {
  title: ReactNode; description?: ReactNode; eyebrow?: ReactNode; actions?: ReactNode; slotRef?: (el: HTMLElement | null) => void;
}) {
  return (
    <header className="flex flex-wrap items-end justify-between gap-x-6 gap-y-3">
      <div className="min-w-0 max-md:hidden">
        {eyebrow && <div className="text-xs text-[var(--lx-text-2)] mb-1.5">{eyebrow}</div>}
        <h1 className="lx-serif text-[1.625rem] leading-tight tracking-[-0.015em]">{title}</h1>
        {description && <p className="text-[13px] text-[var(--lx-text-2)] mt-1 leading-relaxed max-w-2xl">{description}</p>}
      </div>
      <div ref={slotRef} className="flex flex-wrap items-center gap-2 empty:hidden">{actions}</div>
    </header>
  );
}

// ---------------------------------------------------------------- 分区

/** 带标题的内容块。flush：内容（如表格）贴边，不加内边距 */
export function Section({ title, description, actions, flush = false, className, children }: {
  title?: ReactNode; description?: ReactNode; actions?: ReactNode; flush?: boolean; className?: string; children: ReactNode;
}) {
  return (
    <section
      className={cx('border border-[var(--lx-border)] bg-[var(--lx-surface)] shadow-[0_1px_2px_rgba(0,0,0,0.03)] min-w-0', flush && 'overflow-clip', className)}
      style={{ borderRadius: 'var(--lx-radius-card)' }}
    >
      {(title || actions) && (
        <div className={cx('flex flex-wrap items-start justify-between gap-x-4 gap-y-2 px-5 max-md:px-4 pt-4 pb-3 border-b border-[color-mix(in_srgb,var(--lx-border)_75%,transparent)]')}>
          <div className="min-w-0">
            {title && <h2 className="text-[15px] font-semibold leading-6 tracking-[-0.01em]">{title}</h2>}
            {description && <p className="text-[13px] text-[var(--lx-text-2)] mt-0.5 leading-relaxed max-w-2xl">{description}</p>}
          </div>
          {actions && <div className="flex flex-wrap items-center gap-2">{actions}</div>}
        </div>
      )}
      {flush ? children : <div className="px-5 max-md:px-4 py-4">{children}</div>}
    </section>
  );
}

/** 左侧说明、右侧字段的长表单分区；窄屏上下排 */
export function FormSection({ id, title, description, children }: { id?: string; title: ReactNode; description?: ReactNode; children: ReactNode }) {
  return (
    <section id={id} className="grid gap-x-10 gap-y-4 lg:grid-cols-[240px_minmax(0,1fr)] py-6 first:pt-0 last:pb-0 border-t border-[var(--lx-border)] first:border-t-0 scroll-mt-4">
      <div>
        <h3 className="text-[14px] font-semibold">{title}</h3>
        {description && <p className="text-[13px] text-[var(--lx-text-2)] mt-1 leading-relaxed">{description}</p>}
      </div>
      <div className="flex flex-col gap-4 min-w-0">{children}</div>
    </section>
  );
}

/** 两列字段网格，窄屏单列 */
export const FieldGrid = ({ children, cols = 2 }: { children: ReactNode; cols?: 2 | 3 }) => (
  <div className={cx('grid gap-4', cols === 3 ? 'sm:grid-cols-2 xl:grid-cols-3' : 'sm:grid-cols-2')}>{children}</div>
);

// ---------------------------------------------------------------- 字段

const FieldContext = createContext<{ id: string; describedBy?: string; invalid: boolean } | null>(null);

/** 标签 + 控件 + 说明 / 错误。控件用下面的 TextInput / NumberInput / Select / TextArea 时会自动关联 */
export function Field({ label, help, error, required, optional, className, children }: {
  label: ReactNode; help?: ReactNode; error?: ReactNode; required?: boolean; optional?: boolean; className?: string; children: ReactNode;
}) {
  const id = useId();
  const noteId = `${id}-note`;
  return (
    <div className={cx('flex flex-col gap-1.5 min-w-0', className)}>
      <label htmlFor={id} className="text-[13px] font-medium">
        {label}
        {required && <span className="text-[var(--lx-danger-text)] ml-0.5" aria-hidden>*</span>}
        {optional && <span className="ml-1.5 font-normal text-[var(--lx-text-2)]">{tr('可选')}</span>}
      </label>
      <FieldContext.Provider value={{ id, describedBy: help || error ? noteId : undefined, invalid: !!error }}>{children}</FieldContext.Provider>
      {(error || help) && (
        <div id={noteId} role={error ? 'alert' : undefined} className={cx('text-xs leading-relaxed', error ? 'text-[var(--lx-danger-text)]' : 'text-[var(--lx-text-2)]')}>
          {error || help}
        </div>
      )}
    </div>
  );
}

function useFieldProps() {
  const f = useContext(FieldContext);
  return f ? { id: f.id, 'aria-describedby': f.describedBy, 'aria-invalid': f.invalid || undefined } : {};
}
const invalidCls = 'aria-[invalid=true]:border-[var(--lx-danger)]';

export const TextInput = ({ className, ...p }: InputHTMLAttributes<HTMLInputElement>) => (
  <input {...useFieldProps()} {...p} className={cx(fieldCls, 'h-9 text-sm', invalidCls, className)} />
);

/** 数字输入，单位直接写在框里（天、元、次…） */
export function NumberInput({ unit, prefix, className, ...p }: Omit<InputHTMLAttributes<HTMLInputElement>, 'prefix'> & { unit?: ReactNode; prefix?: ReactNode }) {
  const f = useFieldProps();
  return (
    <div className={cx('relative flex items-center', className)}>
      {prefix && <span className="absolute left-3 text-sm text-[var(--lx-text-2)] pointer-events-none">{prefix}</span>}
      <input type="number" inputMode="decimal" {...f} {...p} className={cx(fieldCls, 'h-9 text-sm lx-num', !!prefix && 'pl-7', !!unit && 'pr-14', invalidCls)} />
      {unit && <span className="absolute right-3 text-xs text-[var(--lx-text-2)] pointer-events-none bg-[var(--lx-surface)] pl-1">{unit}</span>}
    </div>
  );
}

export type Option = readonly [value: string, label: string];
export function Select({ options, className, children, ...p }: SelectHTMLAttributes<HTMLSelectElement> & { options?: readonly Option[] }) {
  return (
    <select {...useFieldProps()} {...p} className={cx(fieldCls, 'h-9 text-sm pr-8', invalidCls, className)}>
      {options ? options.map(([v, l]) => <option key={v} value={v}>{l}</option>) : children}
    </select>
  );
}

export const TextArea = ({ className, rows = 4, ...p }: TextareaHTMLAttributes<HTMLTextAreaElement>) => (
  <textarea {...useFieldProps()} rows={rows} {...p} className={cx(fieldCls, 'h-auto py-2 text-sm resize-y', invalidCls, className)} />
);

/** 一行开关：左边名称与说明，右边开关 */
export function SwitchRow({ label, help, checked, onChange, disabled }: { label: string; help?: ReactNode; checked: boolean; onChange: (v: boolean) => void; disabled?: boolean }) {
  return (
    <div className={cx('flex items-start justify-between gap-6 py-1', disabled && 'opacity-50 pointer-events-none')} inert={disabled || undefined}>
      <div className="min-w-0">
        <div className="text-sm">{label}</div>
        {help && <div className="text-xs text-[var(--lx-text-2)] mt-0.5 leading-relaxed">{help}</div>}
      </div>
      <span className="pt-0.5"><Switch checked={checked} onChange={onChange} label={label} /></span>
    </div>
  );
}

export function CheckRow({ label, help, checked, onChange, disabled }: { label: ReactNode; help?: ReactNode; checked: boolean; onChange: (v: boolean) => void; disabled?: boolean }) {
  return (
    <label className={cx('flex items-start gap-2.5 text-sm cursor-pointer', disabled && 'opacity-50 pointer-events-none')}>
      <input type="checkbox" className="mt-[3px] h-4 w-4 shrink-0 accent-[var(--lx-accent)]" checked={checked} disabled={disabled} onChange={e => onChange(e.target.checked)} />
      <span className="min-w-0">{label}{help && <span className="block text-xs text-[var(--lx-text-2)] mt-0.5 leading-relaxed">{help}</span>}</span>
    </label>
  );
}

/** 保存栏：有改动、正在保存或出错时出现在底部 */
export function SaveBar({ dirty, saving, error, onSave, onReset, saveText = tr('保存') }: {
  dirty: boolean; saving?: boolean; error?: string; onSave?: () => void; onReset?: () => void; saveText?: string;
}) {
  useUnsavedGuard(dirty && !saving);
  if (!dirty && !saving && !error) return null;
  return (
    <div className="sticky bottom-3 z-10 lx-pop lx-fade flex flex-wrap items-center gap-3 px-4 py-2.5" style={{ borderRadius: 'var(--lx-radius-card)' }} role="status">
      <span className={cx('text-sm flex-1 min-w-0', error ? 'text-[var(--lx-danger-text)]' : 'text-[var(--lx-text-2)]')}>{error || tr('有未保存的修改')}</span>
      {onReset && <Button size="sm" variant="ghost" onClick={onReset} disabled={saving || !dirty}>{tr('还原')}</Button>}
      <Button size="sm" variant="primary" type={onSave ? 'button' : 'submit'} onClick={onSave} disabled={saving || !dirty}>{saving ? tr('正在保存…') : saveText}</Button>
    </div>
  );
}

/** 分区内的保存行：同一页有多个互相独立的表单时，每个分区一行 */
export function SaveRow({ dirty, saving, onSave, onReset, saveText = tr('保存'), children }: { dirty: boolean; saving?: boolean; onSave?: () => void; onReset?: () => void; saveText?: string; children?: ReactNode }) {
  useUnsavedGuard(dirty && !saving);
  return (
    <div className={cx('flex flex-wrap items-center gap-2.5 pt-1 transition-all', dirty && 'sticky bottom-3 z-[5] rounded-xl border border-[var(--lx-border)] bg-[color-mix(in_srgb,var(--lx-surface)_92%,transparent)] backdrop-blur-md shadow-[0_8px_24px_rgba(0,0,0,0.08)] px-4 py-2.5')}>
      <Button size="sm" variant="primary" type={onSave ? 'button' : 'submit'} disabled={!dirty || saving} onClick={onSave}>{saving ? tr('正在保存…') : saveText}</Button>
      {onReset && dirty && <Button size="sm" variant="ghost" onClick={onReset} disabled={saving}>{tr('还原')}</Button>}
      {dirty && !saving && <span className="text-xs text-[var(--lx-text-2)]" role="status">{tr('有未保存的修改')}</span>}
      {children}
    </div>
  );
}

/** 抽屉、弹窗里的小表格：不带工具栏与分页 */
export function MiniTable({ head, rows, empty = tr('没有数据'), label }: { head: readonly (ReactNode | { text: ReactNode; right: true })[]; rows: readonly (readonly ReactNode[])[]; empty?: string; label: string }) {
  if (rows.length === 0) return <div className="text-[13px] text-[var(--lx-text-2)] py-2">{empty}</div>;
  const right = head.map(h => !!h && typeof h === 'object' && 'right' in h);
  return (
    <div className="overflow-x-auto">
      <table className="w-full text-[13px]" aria-label={label}>
        <thead><tr>{head.map((h, i) => <th key={i} scope="col" className={cx('font-medium text-xs text-[var(--lx-text-2)] pb-1.5 pr-4 last:pr-0 whitespace-nowrap', right[i] ? 'text-right' : 'text-left')}>{right[i] ? (h as { text: ReactNode }).text : h as ReactNode}</th>)}</tr></thead>
        <tbody>{rows.map((r, i) => <tr key={i}>{r.map((c, j) => <td key={j} className={cx('py-2 pr-4 last:pr-0 border-t border-[var(--lx-border)] align-top', right[j] && 'text-right lx-num whitespace-nowrap')}>{c}</td>)}</tr>)}</tbody>
      </table>
    </div>
  );
}

// ---------------------------------------------------------------- 标签切换

/** 页内子视图标签（下划线）。只用于同一对象的不同视图；不要再嵌套第二层 */
export function Tabs<T extends string>({ items, value, onChange, label }: { items: readonly { id: T; label: string; count?: number }[]; value: T; onChange: (id: T) => void; label: string }) {
  const ref = useRef<HTMLDivElement>(null);
  const move = (e: React.KeyboardEvent) => {
    const d = e.key === 'ArrowRight' ? 1 : e.key === 'ArrowLeft' ? -1 : 0;
    if (!d) return;
    e.preventDefault();
    const i = (items.findIndex(x => x.id === value) + d + items.length) % items.length;
    onChange(items[i].id);
    ref.current?.querySelectorAll<HTMLElement>('[role=tab]')[i]?.focus();
  };
  return (
    <div ref={ref} role="tablist" aria-label={label} onKeyDown={move} className="flex items-center gap-1 border-b border-[var(--lx-border)] overflow-x-auto overflow-y-hidden [scrollbar-width:none]">
      {items.map(it => {
        const on = it.id === value;
        return (
          <button key={it.id} type="button" role="tab" aria-selected={on} tabIndex={on ? 0 : -1} onClick={() => onChange(it.id)}
            className={cx('relative shrink-0 px-3.5 h-10 text-sm whitespace-nowrap rounded-t-lg transition-colors duration-150 focus-visible:outline-offset-[-2px]', on ? 'font-semibold text-[var(--lx-text)]' : 'text-[var(--lx-text-2)] hover:text-[var(--lx-text)] hover:bg-[var(--lx-hover)]')}>
            {it.label}
            {it.count != null && <span className="ml-1.5 text-xs text-[var(--lx-text-2)] lx-num">{count(it.count)}</span>}
            {on && <span aria-hidden className="absolute left-2.5 right-2.5 bottom-0 h-[2.5px] rounded-full bg-[var(--lx-accent)]" />}
          </button>
        );
      })}
    </div>
  );
}

/** 分段选择：时间范围、排序方式等少量互斥选项 */
export function Segmented<T extends string>({ items, value, onChange, label }: { items: readonly (readonly [T, string])[]; value: T; onChange: (v: T) => void; label: string }) {
  return (
    <div role="group" aria-label={label} className="inline-flex self-start max-w-full overflow-x-auto p-0.5 rounded-lg bg-[var(--lx-hover)] [scrollbar-width:none]">
      {items.map(([v, l]) => (
        <button key={v} type="button" aria-pressed={v === value} onClick={() => onChange(v)}
          className={cx('h-7 px-3 rounded-md text-[13px] whitespace-nowrap transition-[background-color,color] duration-150', v === value ? 'bg-[var(--lx-surface)] font-medium shadow-[0_1px_2px_rgba(0,0,0,0.12)]' : 'text-[color-mix(in_srgb,var(--lx-text)_25%,var(--lx-text-2))] hover:text-[var(--lx-text)]')}>
          {l}
        </button>
      ))}
    </div>
  );
}

// ---------------------------------------------------------------- 状态

export type Tone = 'neutral' | 'success' | 'warning' | 'danger' | 'info';
const toneVar: Record<Tone, string> = {
  neutral: 'var(--lx-text-2)', success: 'var(--lx-success)', warning: 'var(--lx-warning)', danger: 'var(--lx-danger)', info: 'var(--lx-link)',
};

/** 状态：颜色点 + 文字，不只靠颜色 */
export const StatusBadge = ({ tone = 'neutral', children, title }: { tone?: Tone; children: ReactNode; title?: string }) => (
  <span title={title} className="inline-flex items-center gap-1.5 text-[13px] whitespace-nowrap">
    <span aria-hidden className="h-[7px] w-[7px] rounded-full shrink-0" style={{ background: toneVar[tone] }} />
    {children}
  </span>
);

/** 分类标签（套餐、类型等），不表示好坏 */
export const Tag = ({ children, title }: { children: ReactNode; title?: string }) => (
  <span title={title} className="inline-flex items-center px-1.5 h-5 rounded text-xs whitespace-nowrap bg-[var(--lx-hover)] text-[color-mix(in_srgb,var(--lx-text)_25%,var(--lx-text-2))]">{children}</span>
);

/** 最低档位标签。用词同 lib/plan 的 TierBadge，文字颜色加深到 4.5:1 */
export const TierTag = ({ tier }: { tier: string }) => (
  <span title={tr('最低档位：{0}', TIER_NAME[tier] ?? tier)} className={cx('ml-1.5 px-1.5 rounded text-[11px] border', tier === 'free' ? 'border-[var(--lx-border-strong)] text-[var(--lx-text-2)]' : 'border-[var(--lx-accent)] text-[color-mix(in_srgb,var(--lx-accent)_60%,var(--lx-text))]')}>{TIER_NAME[tier] ?? tier}</span>
);

const bannerIcon = { neutral: Info, info: Info, success: CheckCircle2, warning: AlertTriangle, danger: CircleAlert } as const;

/** 需要注意的事项。action 放能解决它的按钮或跳转 */
export function Banner({ tone = 'info', title, children, action, onClose }: { tone?: Tone; title?: ReactNode; children?: ReactNode; action?: ReactNode; onClose?: () => void }) {
  const Icon = bannerIcon[tone];
  return (
    <div role={tone === 'danger' ? 'alert' : 'status'} className="flex flex-wrap items-start gap-x-3 gap-y-2 px-4 py-3 text-sm border"
      style={{
        borderRadius: 'var(--lx-radius-card)',
        background: `color-mix(in srgb, ${toneVar[tone]} 8%, var(--lx-surface))`,
        borderColor: `color-mix(in srgb, ${toneVar[tone]} 22%, var(--lx-border))`,
      }}>
      <Icon size={17} className="mt-0.5 shrink-0" style={{ color: toneVar[tone] }} aria-hidden />
      <div className="flex-1 min-w-[200px] leading-relaxed">
        {title && <span className="font-medium">{title}</span>}
        
        {children && <span className={cx('text-[var(--lx-text-2)]', !!title && 'ml-2')}>{children}</span>}
      </div>
      {action && <div className="flex items-center gap-2">{action}</div>}
      {onClose && <IconButton label={tr('关闭')} className="!h-6 !w-6" onClick={onClose}><X size={14} /></IconButton>}
    </div>
  );
}

export const TextLink = ({ className, danger, ...p }: React.ButtonHTMLAttributes<HTMLButtonElement> & { danger?: boolean }) => (
  <button type="button" {...p} className={cx('text-[13px] underline-offset-4 hover:underline max-md:relative max-md:after:absolute max-md:after:-inset-x-2 max-md:after:-inset-y-2.5 disabled:opacity-40 disabled:pointer-events-none', danger ? 'text-[var(--lx-danger-text)]' : 'text-[var(--lx-link)]', className)} />
);

// ---------------------------------------------------------------- 指标

/** 指标条：一组 StatTile 放在同一个框里，用细线分隔 */
export const StatRow = ({ children, cols = 4 }: { children: ReactNode; cols?: 2 | 3 | 4 | 5 }) => (
  <div className="overflow-hidden border border-[var(--lx-border)] bg-[var(--lx-surface)] shadow-[0_1px_2px_rgba(0,0,0,0.03)]" style={{ borderRadius: 'var(--lx-radius-card)' }}>
    <div className={cx('grid grid-cols-2 -mr-px -mb-px', { 2: '', 3: 'md:grid-cols-3', 4: 'lg:grid-cols-4', 5: 'md:grid-cols-3 xl:grid-cols-5' }[cols])}>{children}</div>
  </div>
);

export function StatTile({ label, value, unit, sub, tone, onClick, unavailable }: {
  label: ReactNode; value?: ReactNode; unit?: ReactNode; sub?: ReactNode; tone?: Tone; onClick?: () => void;
  /** 数字拿不到时写原因，不显示 0 */
  unavailable?: string;
}) {
  const body = (
    <>
      <div className="text-[13px] text-[var(--lx-text-2)]">{label}</div>
      {unavailable
        ? <div className="text-sm text-[var(--lx-text-2)] mt-1.5">{unavailable}</div>
        : <div className="mt-0.5 text-[22px] leading-8 font-semibold tracking-[-0.015em] lx-num" style={tone && tone !== 'neutral' ? { color: tone === 'danger' ? 'var(--lx-danger-text)' : toneVar[tone] } : undefined}>
            {value}{unit && <span className="ml-1 text-[13px] leading-none font-normal text-[var(--lx-text-2)] tracking-normal">{unit}</span>}
          </div>}
      {sub && <div className="text-xs text-[var(--lx-text-2)] leading-relaxed mt-0.5">{sub}</div>}
    </>
  );
  const cls = 'flex flex-col items-stretch justify-start text-left min-w-0 px-5 max-md:px-4 py-3.5 border-r border-b border-[var(--lx-border)]';
  return onClick
    ? <button type="button" onClick={onClick} className={cx(cls, 'hover:bg-[var(--lx-hover)] transition-colors duration-150 focus-visible:outline-offset-[-2px]')}>{body}</button>
    : <div className={cls}>{body}</div>;
}

/** 已用 / 上限进度。limit 为 0 或空表示不限 */
export function Meter({ label, used, limit, format = moneyBrief }: { label: string; used: number; limit?: number | null; format?: (n: number) => string }) {
  const r = limit ? Math.min(1, used / limit) : 0;
  const tone = r >= 1 ? 'var(--lx-danger)' : r >= 0.8 ? 'var(--lx-warning)' : 'var(--lx-text-2)';
  return (
    <div className="min-w-[132px]">
      <div className="flex justify-between gap-2 text-xs lx-num"><span className="text-[var(--lx-text-2)]">{label}</span><span className="whitespace-nowrap">{format(used)}{limit ? <span className="text-[var(--lx-text-2)]"> / {format(limit)}</span> : <span className="text-[var(--lx-text-2)]"> · {tr('不限')}</span>}</span></div>
      <div className="mt-1 h-1 rounded-full bg-[var(--lx-hover)] overflow-hidden" role="meter" aria-label={label} aria-valuemin={0} aria-valuemax={limit || undefined} aria-valuenow={used}>
        <div className="h-full rounded-full" style={{ width: `${r * 100}%`, background: tone }} />
      </div>
    </div>
  );
}

// ---------------------------------------------------------------- 加载 / 空 / 错误

export const Skeleton = ({ className = 'h-4 w-full' }: { className?: string }) => <div aria-hidden className={cx('rounded bg-[var(--lx-hover)] animate-pulse', className)} />;

export function EmptyState({ title, hint, action }: { title: ReactNode; hint?: ReactNode; action?: ReactNode }) {
  return (
    <div className="flex flex-col items-center text-center gap-1 px-6 py-12">
      <div className="text-sm font-medium">{title}</div>
      {hint && <div className="text-[13px] text-[var(--lx-text-2)] max-w-md leading-relaxed">{hint}</div>}
      {action && <div className="mt-3 flex flex-wrap justify-center gap-2">{action}</div>}
    </div>
  );
}

export const ErrorState = ({ message, onRetry }: { message: string; onRetry?: () => void }) => (
  <EmptyState title={tr('没能读取数据')} hint={message} action={onRetry && <Button size="sm" onClick={onRetry}><RefreshCw size={14} />{tr('重试')}</Button>} />
);

/** 非表格内容的读取状态：加载骨架 → 错误 → 内容 */
export function Loaded<T>({ state, lines = 4, children }: { state: { data: T | null; err: string; reload: () => void }; lines?: number; children: (data: T) => ReactNode }) {
  if (state.data) {
    return <>{state.err && <Banner tone="warning" title={tr('刷新失败，下面是较早的数据。')} action={<TextLink onClick={state.reload}>{tr('重试')}</TextLink>}>{state.err}</Banner>}{children(state.data)}</>;
  }
  if (state.err) return <ErrorState message={state.err} onRetry={state.reload} />;
  return <div className="flex flex-col gap-3 py-2" aria-busy="true" aria-label={tr('正在加载')}>{Array.from({ length: lines }, (_, i) => <Skeleton key={i} className={cx('h-4', i % 3 === 2 ? 'w-2/3' : 'w-full')} />)}</div>;
}

// ---------------------------------------------------------------- 工具栏

/** 表格上方一行：搜索、筛选在左，次要操作在右。回车提交搜索 */
export function Toolbar({ search, children, actions, summary, onReset }: {
  search?: { value: string; onChange: (v: string) => void; onSubmit?: () => void; placeholder: string };
  children?: ReactNode; actions?: ReactNode; summary?: ReactNode; onReset?: () => void;
}) {
  return (
    <div className="flex flex-col gap-2.5 px-5 max-md:px-4 py-3">
      <div className="flex flex-wrap items-center gap-2">
        {search && (
          <form className="relative w-[260px] max-md:w-full" role="search" onSubmit={e => { e.preventDefault(); search.onSubmit?.(); }}>
            <Search size={15} aria-hidden className="absolute left-2.5 top-1/2 -translate-y-1/2 text-[var(--lx-text-2)] pointer-events-none" />
            <input type="search" value={search.value} onChange={e => search.onChange(e.target.value)} placeholder={search.placeholder} aria-label={search.placeholder} className={cx(fieldCls, '!h-8 pl-8 text-[13px]')} />
          </form>
        )}
        {children}
        {onReset && <TextLink onClick={onReset}>{tr('清除筛选')}</TextLink>}
        {summary && <div className="ml-auto max-md:ml-0 text-[13px] text-[var(--lx-text-2)] lx-num">{summary}</div>}
        {actions && <div className={cx('flex flex-wrap items-center gap-2', !summary && 'ml-auto')}>{actions}</div>}
      </div>
    </div>
  );
}

/** 筛选下拉：名称写在框里（“状态：全部”） */
export function FilterSelect({ label, value, onChange, options }: { label: string; value: string; onChange: (v: string) => void; options: readonly Option[] }) {
  return (
    <label className={cx('inline-flex items-center h-8 pl-2.5 rounded-lg border text-[13px] bg-[var(--lx-surface)] max-w-full', value ? 'border-[var(--lx-border-strong)]' : 'border-[var(--lx-border)]')}>
      <span className="text-[var(--lx-text-2)] whitespace-nowrap">{label}</span>
      <select value={value} onChange={e => onChange(e.target.value)} aria-label={label} className="h-full pl-1.5 pr-1.5 bg-[var(--lx-surface)] rounded-lg max-w-[180px]">
        {options.map(([v, l]) => <option key={v} value={v}>{l}</option>)}
      </select>
    </label>
  );
}

export function DateRange({ from, to, onChange }: { from: string; to: string; onChange: (v: { from: string; to: string }) => void }) {
  const c = 'h-full bg-transparent rounded text-[13px] w-[118px]';
  return (
    <div role="group" aria-label={tr('日期范围')} className="inline-flex items-center h-8 px-2.5 gap-1.5 rounded-lg border border-[var(--lx-border)] bg-[var(--lx-surface)]">
      <input type="date" aria-label={tr('开始日期')} value={from} max={to || undefined} onChange={e => onChange({ from: e.target.value, to })} className={c} />
      <span aria-hidden className="text-[var(--lx-text-2)]">–</span>
      <input type="date" aria-label={tr('结束日期')} value={to} min={from || undefined} onChange={e => onChange({ from, to: e.target.value })} className={c} />
    </div>
  );
}

// ---------------------------------------------------------------- 表格

export type Column<T> = {
  key: string;
  header: ReactNode;
  cell: (row: T) => ReactNode;
  align?: 'left' | 'right';
  width?: string;
  /** 允许换行（描述类长文字）；默认不换行 */
  wrap?: boolean;
  /** 窗口窄于该断点时不显示这一列（手机卡片不受影响） */
  hideBelow?: 'lg' | 'xl' | '2xl';
  /** 手机卡片里的位置：title 首行标题，badge 首行右侧，hide 不显示；缺省为“名称：值” */
  mobile?: 'title' | 'badge' | 'hide';
};

export type Paging = { page: number; pageSize: number; total?: number; hasMore?: boolean; onPage: (page: number) => void };

const hideCls = { lg: 'max-lg:hidden', xl: 'max-xl:hidden', '2xl': 'max-2xl:hidden' } as const;
const interactive = 'button,a,input,select,textarea,label,[role=switch],[role=menuitem]';

/**
 * 数据表：自带加载骨架、空、错误、分页；手机上每行变成一张卡片。
 * 给了 onRowClick 时整行可点，第一列同时是可聚焦的按钮。rowActions 放在最右并固定。
 */
export function DataTable<T>({ columns, rows, rowKey, label, loading, error, onRetry, empty, onRowClick, rowActions, rowTone, paging, footer }: {
  columns: readonly Column<T>[];
  rows: readonly T[] | null | undefined;
  rowKey: (row: T) => string | number;
  /** 表格名称，给读屏用 */
  label: string;
  loading?: boolean;
  error?: string;
  onRetry?: () => void;
  empty?: { title: ReactNode; hint?: ReactNode; action?: ReactNode };
  onRowClick?: (row: T) => void;
  rowActions?: (row: T) => ReactNode;
  /** 需要处理的行在左侧加一条色线 */
  rowTone?: (row: T) => Tone | undefined;
  paging?: Paging;
  footer?: ReactNode;
}) {
  const phone = useMediaQuery('(max-width: 767px)');
  const list = rows ?? [];
  const click = (row: T) => onRowClick && ((e: React.MouseEvent) => { if (!(e.target as HTMLElement).closest(interactive)) onRowClick(row); });
  const foot = <>{paging && <Pagination {...paging} rowCount={list.length} />}{footer && <div className="px-5 max-md:px-4 py-3 text-xs text-[var(--lx-text-2)] leading-relaxed border-t border-[var(--lx-border)]">{footer}</div>}</>;

  if (!rows) {
    if (error) return <ErrorState message={error} onRetry={onRetry} />;
    return <div className="px-5 max-md:px-4 py-3 flex flex-col gap-4 border-t border-[var(--lx-border)]" aria-busy="true" aria-label={tr('正在加载')}>{Array.from({ length: 6 }, (_, i) => <Skeleton key={i} className="h-5 w-full" />)}</div>;
  }
  const stale = error && <div className="px-4 pb-3"><Banner tone="warning" title={tr('刷新失败，下面是较早的数据。')} action={onRetry && <TextLink onClick={onRetry}>{tr('重试')}</TextLink>}>{error}</Banner></div>;
  if (list.length === 0) return <>{stale}<div className="border-t border-[var(--lx-border)]"><EmptyState title={empty?.title ?? tr('没有数据')} hint={empty?.hint} action={empty?.action} /></div>{foot}</>;

  if (phone) {
    const title = columns.find(c => c.mobile === 'title') ?? columns[0];
    const badge = columns.find(c => c.mobile === 'badge');
    const rest = columns.filter(c => c !== title && c !== badge && c.mobile !== 'hide');
    return (
      <>
        {stale}
        <ul aria-label={label} className={cx('transition-opacity', loading && 'opacity-60')}>
          {list.map(row => (
            <li key={rowKey(row)} onClick={click(row)} className="border-t border-[var(--lx-border)] px-4 py-3">
              <div className="flex items-start gap-2">
                <div className="flex-1 min-w-0 text-sm font-medium break-words">
                  {onRowClick ? <button type="button" onClick={() => onRowClick(row)} className="text-left max-w-full">{title.cell(row)}</button> : title.cell(row)}
                </div>
                {badge && <div className="shrink-0 pt-px">{badge.cell(row)}</div>}
                {rowActions && <div className="shrink-0 -my-1 -mr-2">{rowActions(row)}</div>}
              </div>
              {rest.length > 0 && (
                <dl className="mt-2 grid grid-cols-[auto_minmax(0,1fr)] gap-x-4 gap-y-1.5 text-[13px]">
                  {rest.map(c => <div key={c.key} className="contents"><dt className="text-[var(--lx-text-2)]">{c.header}</dt><dd className="min-w-0 justify-self-end text-right break-words lx-num">{c.cell(row)}</dd></div>)}
                </dl>
              )}
            </li>
          ))}
        </ul>
        {foot}
      </>
    );
  }

  return (
    <>
      {stale}
      <div className={cx('overflow-x-auto transition-opacity', loading && 'opacity-60')} aria-busy={loading || undefined}>
        <table className="w-full border-separate border-spacing-0 text-[13.5px]" aria-label={label}>
          <thead>
            <tr>
              {columns.map(c => (
                <th key={c.key} scope="col" style={{ width: c.width }} className={cx('h-9 px-3 first:pl-5 last:pr-5 text-xs font-medium text-[var(--lx-text-2)] whitespace-nowrap border-y border-[var(--lx-border)] bg-[var(--lx-card)]', c.align === 'right' ? 'text-right' : 'text-left', c.hideBelow && hideCls[c.hideBelow])}>{c.header}</th>
              ))}
              {rowActions && <th scope="col" className="w-px px-3 border-y border-[var(--lx-border)] bg-[var(--lx-card)] sticky right-0"><span className="sr-only">{tr('操作')}</span></th>}
            </tr>
          </thead>
          <tbody>
            {list.map(row => {
              const tone = rowTone?.(row);
              return (
                <tr key={rowKey(row)} onClick={click(row)} className={cx('group', onRowClick && 'cursor-pointer')}>
                  {columns.map((c, i) => (
                    <td key={c.key}
                      style={i === 0 && tone ? { boxShadow: `inset 3px 0 0 ${toneVar[tone]}` } : undefined}
                      className={cx('px-3 first:pl-5 last:pr-5 py-2.5 align-middle border-b border-[var(--lx-border)] group-last:border-b-0 transition-colors duration-100', onRowClick && 'group-hover:bg-[color-mix(in_srgb,var(--lx-text)_3%,var(--lx-surface))]', c.align === 'right' && 'text-right lx-num', !c.wrap && 'whitespace-nowrap', c.hideBelow && hideCls[c.hideBelow])}>
                      {i === 0 && onRowClick ? <button type="button" onClick={() => onRowClick(row)} className="text-left font-medium max-w-full">{c.cell(row)}</button> : c.cell(row)}
                    </td>
                  ))}
                  {rowActions && <td className={cx('w-px px-3 py-1 text-right whitespace-nowrap border-b border-[var(--lx-border)] group-last:border-b-0 sticky right-0 bg-[var(--lx-surface)]', onRowClick && 'group-hover:bg-[color-mix(in_srgb,var(--lx-text)_3%,var(--lx-surface))]')}>{rowActions(row)}</td>}
                </tr>
              );
            })}
          </tbody>
        </table>
      </div>
      {foot}
    </>
  );
}

/** 页码从 0 开始。知道总数时显示范围，否则按 hasMore 判断下一页 */
export function Pagination({ page, pageSize, total, hasMore, onPage, rowCount }: Paging & { rowCount?: number }) {
  const more = total != null ? (page + 1) * pageSize < total : !!hasMore;
  if (page === 0 && !more) return null;
  const from = page * pageSize + 1, to = page * pageSize + (rowCount ?? pageSize);
  return (
    <nav aria-label={tr('分页')} className="flex items-center justify-between gap-3 px-5 max-md:px-4 py-2 border-t border-[var(--lx-border)] text-[13px] text-[var(--lx-text-2)] lx-num">
      <span>{total != null ? tr('第 {0}–{1} 条，共 {2} 条', count(from), count(to), count(total)) : tr('第 {0}–{1} 条', count(from), count(to))}</span>
      <span className="flex items-center gap-1">
        <IconButton label={tr('上一页')} disabled={page === 0} onClick={() => onPage(page - 1)}><ChevronLeft size={16} /></IconButton>
        <IconButton label={tr('下一页')} disabled={!more} onClick={() => onPage(page + 1)}><ChevronRight size={16} /></IconButton>
      </span>
    </nav>
  );
}

export type RowMenuItem = { label: string; icon?: ReactNode; onClick: () => void; danger?: boolean; disabled?: boolean; hint?: string } | null | false | undefined;

const focusFirst = (el: HTMLElement | null) => { if (el) requestAnimationFrame(() => el.querySelector<HTMLElement>('button:not(:disabled)')?.focus({ preventScroll: true })); };

/** 行内“更多”菜单；危险项自动排到最后并用细线隔开 */
export function RowMenu({ items, label = tr('更多操作'), trigger }: { items: readonly RowMenuItem[]; label?: string; trigger?: (s: { open: boolean; toggle: () => void }) => ReactNode }) {
  const list = items.filter(Boolean) as Exclude<RowMenuItem, null | false | undefined>[];
  const safe = list.filter(i => !i.danger), danger = list.filter(i => i.danger);
  if (list.length === 0) return null;
  // 方向键在菜单项之间移动；打开后焦点落在第一项
  const onKey = (e: React.KeyboardEvent<HTMLDivElement>) => {
    const step = e.key === 'ArrowDown' ? 1 : e.key === 'ArrowUp' ? -1 : 0;
    if (!step && e.key !== 'Home' && e.key !== 'End') return;
    e.preventDefault();
    const els = [...e.currentTarget.querySelectorAll<HTMLElement>('button:not(:disabled)')];
    const at = els.indexOf(document.activeElement as HTMLElement);
    (step ? els[(at + step + els.length) % els.length] : els[e.key === 'Home' ? 0 : els.length - 1])?.focus();
  };
  return (
    <Popover align="right" width="w-56" trigger={trigger ?? (({ open, toggle }) => (
      <IconButton label={label} aria-haspopup="menu" aria-expanded={open} className="!h-8 !w-8" onClick={toggle}><MoreHorizontal size={16} /></IconButton>
    ))}>
      {close => (
        <div role="menu" aria-label={label} onKeyDown={onKey} ref={focusFirst}>
          {[...safe, ...danger].map((it, i) => (
            <div key={it.label}>
              {i === safe.length && safe.length > 0 && <div role="separator" className="my-1 h-px bg-[var(--lx-border)]" />}
              <MenuItem icon={it.icon} title={it.label} hint={it.hint} danger={it.danger} className={it.danger ? '!text-[var(--lx-danger-text)]' : ''} disabled={it.disabled} onClick={() => { close(); it.onClick(); }} />
            </div>
          ))}
        </div>
      )}
    </Popover>
  );
}

// ---------------------------------------------------------------- 抽屉

const sheetW = { md: 'w-[480px]', lg: 'w-[640px]', xl: 'w-[860px]' } as const;

/**
 * 右侧抽屉：查看一行的详情或编辑。footer 固定在底部；dirty 时关闭会先确认。手机上占满宽度。
 * 传了 onSubmit 时内容与 footer 在同一个 form 里，footer 的保存按钮用 type="submit"。
 */
export function Sheet({ open = true, onClose, title, subtitle, badge, size = 'md', footer, dirty = false, onSubmit, children }: {
  open?: boolean; onClose: () => void; title: string; subtitle?: ReactNode; badge?: ReactNode; size?: keyof typeof sheetW;
  footer?: ReactNode; dirty?: boolean; onSubmit?: () => void; children: ReactNode;
}) {
  useUnsavedGuard(open && dirty);
  const latest = useRef({ dirty, onClose });
  latest.current = { dirty, onClose };
  const close = useCallback(() => {
    if (!latest.current.dirty) { latest.current.onClose(); return; }
    void confirmDiscard().then(ok => { if (ok) latest.current.onClose(); });
  }, []);
  const inner = (
    <>
      <div className="flex-1 min-h-0 overflow-y-auto overscroll-contain px-6 max-md:px-4 py-5 flex flex-col gap-6">{children}</div>
      {footer && <div className="shrink-0 flex flex-wrap items-center justify-end gap-2 px-6 max-md:px-4 py-3 border-t border-[var(--lx-border)] lx-safe-bottom">{footer}</div>}
    </>
  );
  return (
    <Drawer open={open} onClose={close} title={title} bare zClass="z-[45]" width={cx(sheetW[size], 'max-md:!w-full max-md:!max-w-full')}>
      <div className="shrink-0 flex items-start gap-3 px-6 max-md:px-4 pb-3 border-b border-[var(--lx-border)] lx-overlay-top">
        <div className="flex-1 min-w-0">
          <div className="flex flex-wrap items-center gap-x-3 gap-y-1"><h2 className="font-semibold text-[17px] leading-7 break-words min-w-0">{title}</h2>{badge}</div>
          {subtitle && <div className="text-[13px] text-[var(--lx-text-2)] break-words">{subtitle}</div>}
        </div>
        <IconButton label={tr('关闭')} className="-mr-2" onClick={close}><X size={18} /></IconButton>
      </div>
      {onSubmit
        ? <form className="flex-1 min-h-0 flex flex-col" onSubmit={e => { e.preventDefault(); onSubmit(); }}>{inner}</form>
        : inner}
    </Drawer>
  );
}

/** 抽屉里的小节 */
export const SheetSection = ({ title, actions, children }: { title: ReactNode; actions?: ReactNode; children: ReactNode }) => (
  <section>
    <div className="flex items-center justify-between gap-3 mb-2.5 min-h-7"><h3 className="text-[13px] font-semibold">{title}</h3>{actions}</div>
    {children}
  </section>
);

/** 抽屉里的危险操作区，和普通操作分开 */
export const DangerZone = ({ children }: { children: ReactNode }) => (
  <section className="border-t border-[var(--lx-border)] pt-5 flex flex-col gap-3">
    <h3 className="text-[13px] font-semibold text-[var(--lx-danger-text)]">{tr('危险操作')}</h3>
    {children}
  </section>
);
export const DangerRow = ({ title, help, action }: { title: ReactNode; help: ReactNode; action: ReactNode }) => (
  <div className="flex flex-wrap items-center justify-between gap-x-6 gap-y-2">
    <div className="min-w-0 flex-1 basis-60"><div className="text-sm">{title}</div><div className="text-xs text-[var(--lx-text-2)] leading-relaxed">{help}</div></div>
    {action}
  </div>
);
/** 会造成损失的按钮：描边、红字；真正的确认在对话框里 */
export const DangerButton = (p: React.ComponentProps<typeof Button>) => <Button size="sm" {...p} className={cx('!text-[var(--lx-danger-text)]', p.className)} />;

/** 名称—值列表；值为空的项传 null 会被跳过 */
export function KeyValue({ items, cols = 1 }: { items: readonly (readonly [ReactNode, ReactNode] | null | false | undefined)[]; cols?: 1 | 2 }) {
  return (
    <dl className={cx('grid gap-x-8 text-[13.5px]', cols === 2 && 'sm:grid-cols-2')}>
      {items.map((it, i) => it && (
        <div key={i} className="flex items-baseline justify-between gap-4 py-1.5 border-b border-[var(--lx-border)]">
          <dt className="text-[var(--lx-text-2)] shrink-0">{it[0]}</dt><dd className="min-w-0 text-right break-words lx-num">{it[1]}</dd>
        </div>
      ))}
    </dl>
  );
}

export type TimelineItem = { id: string | number; title: ReactNode; at?: string | null; tone?: Tone; detail?: ReactNode };
/** 事件时间线（订单、退款、集成回调等） */
export const Timeline = ({ items }: { items: readonly TimelineItem[] }) => (
  <ol className="flex flex-col">
    {items.map((it, i) => (
      <li key={it.id} className="relative pl-5 pb-4 last:pb-0">
        {i < items.length - 1 && <span aria-hidden className="absolute left-[3px] top-3 bottom-0 w-px -mb-1.5 bg-[var(--lx-border-strong)]" />}
        <span aria-hidden className="absolute left-0 top-[7px] h-[7px] w-[7px] rounded-full" style={{ background: toneVar[it.tone ?? 'neutral'] }} />
        <div className="flex flex-wrap items-baseline justify-between gap-x-3 text-[13.5px]"><span>{it.title}</span><span className="text-xs text-[var(--lx-text-2)]"><When at={it.at} /></span></div>
        {it.detail && <div className="text-xs text-[var(--lx-text-2)] mt-0.5 leading-relaxed break-words">{it.detail}</div>}
      </li>
    ))}
  </ol>
);

/** 可复制的编号、地址 */
export const Copyable = ({ text, children, mono = true }: { text: string; children?: ReactNode; mono?: boolean }) => (
  <span className="inline-flex items-center gap-1 min-w-0 max-w-full">
    <span className={cx('min-w-0 break-all', mono && 'font-mono text-[12.5px]')}>{children ?? text}</span>
    <IconButton label={tr('复制')} className="!h-6 !w-6" onClick={() => copyText(text)}><Copy size={13} /></IconButton>
  </span>
);

/** 搜索框内容停顿后再生效，避免每个字都请求 */
export function useDebounced<T>(value: T, ms = 300): T {
  const [v, setV] = useState(value);
  useEffect(() => { const t = setTimeout(() => setV(value), ms); return () => clearTimeout(t); }, [value, ms]);
  return v;
}

/** 前端筛选：在给定字段里找子串 */
export function useTextFilter<T>(rows: readonly T[] | undefined | null, q: string, pick: (r: T) => (string | null | undefined)[]) {
  return useMemo(() => {
    const s = q.trim().toLowerCase();
    if (!rows || !s) return rows ?? null;
    return rows.filter(r => pick(r).some(x => x?.toLowerCase().includes(s)));
  }, [rows, q]); // eslint-disable-line react-hooks/exhaustive-deps
}

/** datetime-local 输入框与接口时间互转（按浏览器时区） */
export const toLocalInput = (iso?: string | null) => {
  if (!iso) return '';
  const d = new Date(iso);
  return new Date(d.getTime() - d.getTimezoneOffset() * 60_000).toISOString().slice(0, 16);
};
export const fromLocalInput = (v: string) => (v ? new Date(v).toISOString() : null);
