// 通用小组件：图标按钮、弹窗、侧边抽屉、触发点感知弹出菜单、合成层开关、表单控件样式。
import { tr } from '../i18n';
import { useCallback, useEffect, useLayoutEffect, useRef, useState, type ReactNode } from 'react';
import { createPortal } from 'react-dom';
import { AnimatePresence, motion, useIsPresent } from 'motion/react';
import { X } from 'lucide-react';
import { resolveApiUrl } from '../lib/api';
import { EASE_DRAWER, EASE_OUT, useEscapeLayer, useFocusTrap, useReducedMotion, useScrollLock } from '../lib/overlay';

export const cx = (...a: (string | false | null | undefined)[]) => a.filter(Boolean).join(' ');

/** 临时对话（无痕模式）图标：虚线圆环里一弯新月，安静、不留痕迹（与 Android 端 LunarisIcons.Ghost 三端统一） */
export function IncognitoIcon({ size = 18, strokeWidth = 1.7, className = '' }: { size?: number; strokeWidth?: number; className?: string }) {
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth={strokeWidth}
      strokeLinecap="round"
      strokeLinejoin="round"
      className={className}
      aria-hidden="true"
    >
      <path d="M20.91 13.25A9 9 0 0 1 19.09 17.54M17.42 19.19A9 9 0 0 1 13.10 20.93M10.75 20.91A9 9 0 0 1 6.46 19.09M4.81 17.42A9 9 0 0 1 3.07 13.10M3.09 10.75A9 9 0 0 1 4.91 6.46M6.58 4.81A9 9 0 0 1 10.90 3.07M13.25 3.09A9 9 0 0 1 17.54 4.91M19.19 6.58A9 9 0 0 1 20.93 10.90" />
      <path d="M13.4 7.3A4.9 4.9 0 1 0 13.4 16.7A7 7 0 0 1 13.4 7.3Z" />
    </svg>
  );
}

export const IconButton = ({ label, className = '', children, ...p }: React.ButtonHTMLAttributes<HTMLButtonElement> & { label: string }) => (
  <button
    type="button"
    aria-label={label}
    title={label}
    {...p}
    className={`inline-grid place-items-center h-9 w-9 shrink-0 rounded-full text-[var(--lx-text-2)] hover:text-[var(--lx-text)] hover:bg-[var(--lx-hover)] transition-[transform,background-color,color,opacity] duration-150 ease-[var(--lx-ease-out)] active:scale-[0.94] disabled:opacity-40 disabled:pointer-events-none ${className}`}
  >
    {children}
  </button>
);

/** 表单控件的统一外观（Admin / Console / Settings 都用它） */
export const fieldCls = 'w-full h-10 px-3 rounded-xl border border-[var(--lx-border)] bg-[var(--lx-surface)] outline-none transition-[border-color,box-shadow] duration-150 ease-[var(--lx-ease-out)] focus:border-[color-mix(in_srgb,var(--lx-text)_38%,transparent)] focus:shadow-[0_0_0_3px_color-mix(in_srgb,var(--lx-accent)_14%,transparent)]';
export const fieldStyle = {} as const;

/** 居中弹窗：Portal 到 body、栈顶 Esc、焦点陷阱与还原、背景锁定、物理感入退场 */
export function Modal({ title, onClose, children, wide = false, bare = false }: { title: string; onClose: () => void; children: ReactNode; wide?: boolean; bare?: boolean }) {
  const boxRef = useRef<HTMLDivElement>(null);
  const reduced = useReducedMotion();
  const isPresent = useIsPresent();
  useEscapeLayer(isPresent, onClose);
  useScrollLock(isPresent);
  useFocusTrap(boxRef, isPresent);

  if (typeof document === 'undefined') return null;

  return createPortal(
    <motion.div
      initial={{ opacity: 0 }}
      animate={{ opacity: 1 }}
      exit={{ opacity: 0 }}
      transition={{ duration: reduced ? 0.1 : 0.16, ease: EASE_OUT }}
      className="fixed inset-0 z-50 grid place-items-center p-4 bg-black/40"
      onPointerDown={e => { if (e.target === e.currentTarget && isPresent) onClose(); }}
      role="dialog"
      aria-modal="true"
      aria-label={title}
    >
      <motion.div
        ref={boxRef}
        tabIndex={-1}
        initial={reduced ? { opacity: 0 } : { opacity: 0, scale: 0.96, y: 6 }}
        animate={reduced ? { opacity: 1 } : { opacity: 1, scale: 1, y: 0 }}
        exit={reduced ? { opacity: 0 } : { opacity: 0, scale: 0.97, y: 4 }}
        transition={{ duration: reduced ? 0.1 : 0.19, ease: EASE_OUT }}
        className={cx('lx-pop w-full max-h-[88dvh] flex flex-col overflow-hidden outline-none', wide ? 'max-w-4xl' : 'max-w-lg')}
        style={{ borderRadius: 'var(--lx-radius-dialog)' }}
      >
        <div className={cx('flex items-center px-5 h-14 shrink-0', bare && 'border-b border-[var(--lx-border)]')}>
          <h2 className="font-semibold text-[16px]">{title}</h2>
          <div className="flex-1" />
          <IconButton label={tr('关闭')} onClick={onClose}><X size={18} /></IconButton>
        </div>
        <div className={cx('flex-1 min-h-0', bare ? 'overflow-hidden' : 'overflow-y-auto px-5 pb-5')}>{children}</div>
      </motion.div>
    </motion.div>,
    document.body,
  );
}

/** 统一侧滑抽屉：支持左/右侧滑入滑出、栈顶 Esc、焦点陷阱、背景锁定与减少动效降级 */
export function Drawer({
  open, onClose, side = 'right', title, width = 'w-[min(460px,92vw)]', zClass = 'z-[60]', bare = false, children,
}: {
  open: boolean; onClose: () => void; side?: 'left' | 'right'; title: string; width?: string; zClass?: string; bare?: boolean; children: ReactNode;
}) {
  const panelRef = useRef<HTMLDivElement>(null);
  const reduced = useReducedMotion();
  useEscapeLayer(open, onClose);
  useScrollLock(open);
  useFocusTrap(panelRef, open);

  if (typeof document === 'undefined') return null;

  const offX = side === 'left' ? '-100%' : '100%';
  return createPortal(
    <AnimatePresence>
      {open && (
        <motion.div
          key="lx-drawer-backdrop"
          initial={{ opacity: 0 }}
          animate={{ opacity: 1 }}
          exit={{ opacity: 0 }}
          transition={{ duration: reduced ? 0.12 : 0.22, ease: EASE_OUT }}
          className={cx('fixed inset-0 flex bg-black/40', side === 'right' ? 'justify-end' : 'justify-start', zClass)}
          onPointerDown={e => { if (e.target === e.currentTarget) onClose(); }}
          role="dialog"
          aria-modal="true"
          aria-label={title}
        >
          <motion.div
            ref={panelRef}
            tabIndex={-1}
            initial={reduced ? { opacity: 0 } : { x: offX }}
            animate={reduced ? { opacity: 1 } : { x: 0 }}
            exit={reduced ? { opacity: 0 } : { x: offX }}
            transition={{ duration: reduced ? 0.12 : 0.3, ease: EASE_DRAWER }}
            className={cx(
              'h-full max-w-[92vw] bg-[var(--lx-surface)] flex flex-col overflow-hidden outline-none shadow-[0_12px_40px_rgba(0,0,0,0.2)]',
              side === 'right' ? 'border-l border-[var(--lx-border)]' : 'border-r border-[var(--lx-border)]',
              width,
            )}
          >
            {bare ? children : (
              <>
                <div className="flex items-center gap-2 px-5 min-h-14 shrink-0 border-b border-[var(--lx-border)] lx-overlay-top">
                  <h2 className="font-semibold text-[16px] flex-1 min-w-0 truncate">{title}</h2>
                  <IconButton label={tr('关闭')} onClick={onClose}><X size={18} /></IconButton>
                </div>
                <div className="flex-1 min-h-0 overflow-y-auto px-5 py-4 lx-safe-bottom">{children}</div>
              </>
            )}
          </motion.div>
        </motion.div>
      )}
    </AnimatePresence>,
    document.body,
  );
}

type PopPos = { left: number; top?: number; bottom?: number; maxH?: number; origin: string };

/** 触发点感知弹出菜单：Portal + ResizeObserver 自适应 + 动态 transform-origin + 可中断入退场 + 方向键导航 */
export function Popover({ trigger, children, align = 'left', up = false, width = 'w-72', panelClass = 'p-1.5' }: {
  trigger: (s: { open: boolean; toggle: () => void }) => ReactNode; children: (close: () => void) => ReactNode;
  align?: 'left' | 'right'; up?: boolean; width?: string; panelClass?: string;
}) {
  const [open, setOpen] = useState(false);
  const ref = useRef<HTMLDivElement>(null);
  const popRef = useRef<HTMLDivElement>(null);
  const lockedSideRef = useRef<'up' | 'down' | null>(null);
  const [pos, setPos] = useState<PopPos | null>(null);
  const [more, setMore] = useState(false);
  const reduced = useReducedMotion();

  const closeAndRestore = useCallback((restoreFocus = false) => {
    setOpen(false);
    if (restoreFocus) {
      const btn = ref.current?.querySelector<HTMLElement>('button,[tabindex]');
      btn?.focus({ preventScroll: true });
    }
  }, []);

  const measure = useCallback(() => {
    const wrap = ref.current, pop = popRef.current;
    if (!wrap || !pop) return;
    const t = (wrap.firstElementChild as HTMLElement | null) ?? wrap;
    const r = t.getBoundingClientRect();
    const vw = window.innerWidth, vh = window.visualViewport?.height || window.innerHeight, edge = 8, gap = 6;
    const w = pop.offsetWidth;
    const clampX = (x: number) => Math.max(edge, Math.min(x, vw - w - edge));
    let left = align === 'right' ? r.right - w : r.left;
    let originX: 'left' | 'right' = align === 'right' ? 'right' : 'left';
    if (left + w > vw - edge) { left = r.right - w; originX = 'right'; }
    if (left < edge) { left = r.left; originX = 'left'; }
    left = clampX(left);
    const commitPos = (next: PopPos) => setPos(prev =>
      prev && prev.left === next.left && prev.top === next.top && prev.bottom === next.bottom && prev.maxH === next.maxH && prev.origin === next.origin
        ? prev
        : next,
    );
    const need = pop.scrollHeight + 2;
    const above = r.top - gap - edge, below = vh - r.bottom - gap - edge;
    const locked = lockedSideRef.current;
    if (locked) {
      const goUp = locked === 'up';
      const room = Math.max(140, goUp ? above : below);
      commitPos(goUp
        ? { left, bottom: window.innerHeight - r.top + gap, maxH: need > room ? room : undefined, origin: `bottom ${originX}` }
        : { left, top: r.bottom + gap, maxH: need > room ? room : undefined, origin: `top ${originX}` });
      return;
    }
    const want = up ? above : below, other = up ? below : above;
    if (want >= need || other >= need) {
      const goUp = want >= need ? up : !up;
      lockedSideRef.current = goUp ? 'up' : 'down';
      commitPos(goUp
        ? { left, bottom: window.innerHeight - r.top + gap, origin: `bottom ${originX}` }
        : { left, top: r.bottom + gap, origin: `top ${originX}` });
    } else if (need <= vh - 2 * edge) {
      const top = Math.max(edge, Math.min(r.bottom - need, vh - need - edge));
      if (r.right + gap + w <= vw - edge) commitPos({ left: r.right + gap, top, origin: 'center left' });
      else if (r.left - gap - w >= edge) commitPos({ left: r.left - gap - w, top, origin: 'center right' });
      else commitPos({ left, top: vh - need - edge, origin: `bottom ${originX}` });
    } else {
      const goUp = above >= below;
      lockedSideRef.current = goUp ? 'up' : 'down';
      const room = Math.max(140, goUp ? above : below);
      commitPos(goUp
        ? { left, bottom: window.innerHeight - r.top + gap, maxH: room, origin: `bottom ${originX}` }
        : { left, top: r.bottom + gap, maxH: room, origin: `top ${originX}` });
    }
  }, [align, up]);

  useLayoutEffect(() => {
    if (!open) { lockedSideRef.current = null; setPos(null); setMore(false); return; }
    measure();
  }, [open, measure]);

  useEffect(() => {
    const p = popRef.current;
    if (!open || !p) return;
    const ro = new ResizeObserver(() => {
      measure();
      setMore(p.scrollHeight - p.clientHeight - p.scrollTop > 4);
    });
    ro.observe(p);
    return () => ro.disconnect();
  }, [open, measure]);

  useLayoutEffect(() => {
    const p = popRef.current;
    if (open && p) setMore(p.scrollHeight - p.clientHeight - p.scrollTop > 4);
  }, [open, pos]);

  useEscapeLayer(open, useCallback(() => closeAndRestore(true), [closeAndRestore]));

  useEffect(() => {
    if (!open) return;
    const inside = (t: EventTarget | null) => {
      const e = t as Element | null;
      return !!e && ((ref.current?.contains(e) ?? false) || (popRef.current?.contains(e) ?? false) || !!e.closest?.('[data-lx-fly]'));
    };
    const down = (e: PointerEvent) => { if (!inside(e.target)) setOpen(false); };
    const resize = () => measure();
    document.addEventListener('pointerdown', down, true);
    window.addEventListener('resize', resize);
    window.visualViewport?.addEventListener('resize', resize);
    return () => {
      document.removeEventListener('pointerdown', down, true);
      window.removeEventListener('resize', resize);
      window.visualViewport?.removeEventListener('resize', resize);
    };
  }, [open, measure]);

  const onMenuKeyDown = (e: React.KeyboardEvent<HTMLDivElement>) => {
    if (!['ArrowDown', 'ArrowUp', 'Home', 'End'].includes(e.key)) return;
    const target = e.target as HTMLElement | null;
    if (target && (target.tagName === 'INPUT' || target.tagName === 'TEXTAREA')) return;
    const items = [...(popRef.current?.querySelectorAll<HTMLElement>('button:not([disabled]),[role="menuitem"]:not([aria-disabled="true"]),[role="option"]:not([aria-disabled="true"])') ?? [])];
    if (items.length === 0) return;
    e.preventDefault();
    const cur = items.indexOf(document.activeElement as HTMLElement);
    const next = e.key === 'Home' ? 0 : e.key === 'End' ? items.length - 1 : e.key === 'ArrowDown' ? (cur + 1) % items.length : (cur <= 0 ? items.length - 1 : cur - 1);
    items[next]?.focus();
  };

  return (
    <div ref={ref} className="relative">
      {trigger({ open, toggle: () => setOpen(o => !o) })}
      {typeof document !== 'undefined' && createPortal(
        <AnimatePresence>
          {open && (
            <motion.div
              ref={popRef}
              key="lx-popover"
              data-lx-popover
              initial={reduced ? { opacity: 0 } : { opacity: 0, scale: 0.95, y: up ? 6 : -6 }}
              animate={pos ? (reduced ? { opacity: 1 } : { opacity: 1, scale: 1, y: 0 }) : (reduced ? { opacity: 0 } : { opacity: 0, scale: 0.95, y: up ? 6 : -6 })}
              exit={reduced ? { opacity: 0 } : { opacity: 0, scale: 0.97, y: up ? 4 : -4 }}
              transition={{ duration: reduced ? 0.1 : 0.16, ease: EASE_OUT }}
              onKeyDown={onMenuKeyDown}
              onScroll={e => { const p = e.currentTarget; setMore(p.scrollHeight - p.clientHeight - p.scrollTop > 4); }}
              className={cx('lx-pop fixed z-[60] max-w-[calc(100vw-16px)]', panelClass, width)}
              style={{
                borderRadius: 'var(--lx-radius-card)',
                overflowY: 'auto',
                overscrollBehavior: 'contain',
                left: pos?.left ?? 0,
                top: pos?.top,
                bottom: pos?.bottom,
                maxHeight: pos?.maxH ?? 'calc(100dvh - 16px)',
                transformOrigin: pos?.origin ?? (up ? `bottom ${align}` : `top ${align}`),
                visibility: pos ? 'visible' : 'hidden',
                ...(more ? { WebkitMaskImage: 'linear-gradient(to bottom, #000 calc(100% - 28px), transparent)', maskImage: 'linear-gradient(to bottom, #000 calc(100% - 28px), transparent)' } : null),
              }}
            >
              {children(() => setOpen(false))}
            </motion.div>
          )}
        </AnimatePresence>,
        document.body,
      )}
    </div>
  );
}

/** 仅视觉轨道开关，供 MenuItem 内嵌使用（Claude / Linear 42×24px 纤细尺寸） */
export const SwitchThumb = ({ checked }: { checked: boolean }) => (
  <span
    aria-hidden="true"
    className={cx(
      'relative inline-block h-6 w-[42px] shrink-0 rounded-full transition-colors duration-150 ease-[var(--lx-ease-out)]',
      checked ? 'bg-[var(--lx-accent)]' : 'bg-[color-mix(in_srgb,var(--lx-text)_18%,transparent)]',
    )}
  >
    <span
      className={cx(
        'absolute top-0.5 left-0.5 h-5 w-5 rounded-full bg-white shadow-[0_1px_2px_rgba(0,0,0,0.22)] transition-transform duration-150 ease-[var(--lx-ease-out)]',
        checked ? 'translate-x-[18px]' : 'translate-x-0',
      )}
    />
  </span>
);

export const MenuItem = ({ icon, title, hint, right, danger, checked, className = '', ...p }: React.ButtonHTMLAttributes<HTMLButtonElement> & {
  icon?: ReactNode; title: string; hint?: string; right?: ReactNode; danger?: boolean; checked?: boolean;
}) => (
  <button
    type="button"
    role={checked !== undefined ? 'menuitemcheckbox' : (p.role ?? 'menuitem')}
    aria-checked={checked !== undefined ? checked : p['aria-checked']}
    {...p}
    className={`w-full flex items-center gap-3 px-2.5 py-2 rounded-lg text-left text-sm transition-[background-color,color,transform] duration-100 ease-[var(--lx-ease-out)] hover:bg-[var(--lx-hover)] active:scale-[0.985] disabled:opacity-50 disabled:pointer-events-none ${danger ? 'text-[var(--lx-danger)]' : ''} ${className}`}
  >
    {icon && <span className={cx('shrink-0', danger ? 'text-[var(--lx-danger)]' : 'text-[var(--lx-text-2)]')}>{icon}</span>}
    <span className="min-w-0 flex-1 truncate">{title}{hint && <span className="ml-2 text-[var(--lx-text-3)]">{hint}</span>}</span>
    {checked !== undefined ? <SwitchThumb checked={checked} /> : right}
  </button>
);

export const Switch = ({ checked, onChange, label }: { checked: boolean; onChange: (v: boolean) => void; label: string }) => (
  <button
    type="button"
    role="switch"
    aria-checked={checked}
    aria-label={label}
    onClick={e => { e.stopPropagation(); onChange(!checked); }}
    className={cx(
      'relative h-6 w-[42px] shrink-0 rounded-full transition-[background-color,transform] duration-150 ease-[var(--lx-ease-out)] active:scale-[0.95]',
      checked ? 'bg-[var(--lx-accent)]' : 'bg-[color-mix(in_srgb,var(--lx-text)_18%,transparent)]',
    )}
  >
    <span
      className={cx(
        'absolute top-0.5 left-0.5 h-5 w-5 rounded-full bg-white shadow-[0_1px_2px_rgba(0,0,0,0.22)] transition-transform duration-150 ease-[var(--lx-ease-out)]',
        checked ? 'translate-x-[18px]' : 'translate-x-0',
      )}
    />
  </button>
);

/** Claude 风格暖陶土放射星标 SVG（28×28 整数网格、柔和有机瓣线，仅用于首页问候与空状态点缀） */
export function ClaudeSpark({ size = 28, className = '' }: { size?: number; className?: string }) {
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 28 28"
      fill="none"
      aria-hidden="true"
      focusable="false"
      className={cx('shrink-0 text-[var(--lx-accent)] lx-spark-enter', className)}
    >
      <g stroke="currentColor" strokeWidth="2.15" strokeLinecap="round">
        <line x1="14" y1="3.2" x2="14" y2="10.4" />
        <line x1="14" y1="17.6" x2="14" y2="24.8" />
        <line x1="3.2" y1="14" x2="10.4" y2="14" />
        <line x1="17.6" y1="14" x2="24.8" y2="14" />
        <line x1="6.35" y1="6.35" x2="11.45" y2="11.45" />
        <line x1="16.55" y1="16.55" x2="21.65" y2="21.65" />
        <line x1="21.65" y1="6.35" x2="16.55" y2="11.45" />
        <line x1="11.45" y1="16.55" x2="6.35" y2="21.65" />
      </g>
      <circle cx="14" cy="14" r="2.2" fill="currentColor" />
    </svg>
  );
}

/** 圆形头像：有 src（服务端 avatarUrl，公开地址）时显示图片；没有或加载失败时显示名字首字符，不出现破图 */
export function Avatar({ name, size = 28, src, className }: { name: string; size?: number; src?: string | null; className?: string }) {
  const url = src ? resolveApiUrl(src) : '';
  const [failed, setFailed] = useState('');
  const showImg = !!url && failed !== url;
  return (
    <span
      className={cx('relative inline-grid place-items-center shrink-0 rounded-full overflow-hidden bg-[color-mix(in_srgb,var(--lx-text)_14%,transparent)] font-medium uppercase select-none', className)}
      style={{ width: size, height: size, fontSize: size * 0.42 }}
      aria-hidden="true"
    >
      {showImg
        ? <img src={url} alt="" draggable={false} decoding="async" className="absolute inset-0 h-full w-full object-cover" onError={() => setFailed(url)} />
        : Array.from(name || '?')[0]}
    </span>
  );
}
