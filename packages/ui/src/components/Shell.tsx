import { tr } from '../i18n';
import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import { AnimatePresence, motion } from 'motion/react';
import { ArrowLeft, ChevronRight, Menu, Search } from 'lucide-react';
import { EASE_DRAWER, EASE_OUT, useEscapeLayer, useReducedMotion } from '../lib/overlay';
import { HeaderSlotContext, PageHeader } from './AdminUi';
import { cx, IconButton } from './ui';

export type ConsoleNavItem = {
  id: string;
  label: string;
  icon?: ReactNode;
  /** 页头下的一句说明 */
  description?: string;
  /** 查找页面时的其它叫法，空格分隔 */
  keywords?: string;
};

export type ConsoleNavGroup = {
  id: string;
  /** 空名称的分组直接平铺（如总览） */
  label: string;
  icon?: ReactNode;
  items: readonly ConsoleNavItem[];
};

const OPEN_KEY = 'lx.admin.navOpen';
const readOpen = (): string[] => { try { return JSON.parse(localStorage.getItem(OPEN_KEY) ?? '[]') as string[]; } catch { return []; } };

const itemCls = 'w-full flex items-center gap-2.5 text-left h-8 px-2.5 rounded-lg text-[13.5px] transition-[background-color,color] duration-150 ease-[var(--lx-ease-out)] focus-visible:outline-offset-[-2px]';

/** 管理类页面（平台控制台、组织控制台）共用的外壳：左侧导航 + 页头 + 主画布 */
export function ConsoleShell({
  title, subtitle, tabs, groups, tab, onTab, onBack, footer, children,
}: {
  title: string;
  subtitle?: string;
  /** 扁平导航（组织控制台） */
  tabs?: readonly (readonly [string, string])[];
  /** 分组导航（平台控制台）：分组可折叠，当前页所在的组总是展开 */
  groups?: readonly ConsoleNavGroup[];
  tab: string;
  onTab: (k: string) => void;
  onBack: () => void;
  /** 侧栏底部附加内容（返回按钮上方） */
  footer?: ReactNode;
  children: ReactNode;
}) {
  const [drawer, setDrawer] = useState(false);
  const [opened, setOpened] = useState<string[]>(readOpen);
  const [q, setQ] = useState('');
  const [slot, setSlot] = useState<HTMLElement | null>(null);
  const mainRef = useRef<HTMLElement>(null);
  const reduced = useReducedMotion();
  useEscapeLayer(drawer, useCallback(() => setDrawer(false), []));

  const all: readonly ConsoleNavGroup[] = useMemo(
    () => groups ?? [{ id: 'default', label: '', items: (tabs ?? []).map(([id, label]) => ({ id, label })) }],
    [groups, tabs],
  );
  const current = all.flatMap(g => g.items).find(it => it.id === tab);
  const currentGroup = all.find(g => g.items.some(it => it.id === tab));

  useEffect(() => { mainRef.current?.scrollTo(0, 0); }, [tab]);

  // Ctrl / Cmd + K：查找页面
  useEffect(() => {
    if (!groups) return;
    const on = (e: KeyboardEvent) => {
      if (!(e.ctrlKey || e.metaKey) || e.shiftKey || e.altKey || e.key.toLowerCase() !== 'k') return;
      const el = document.querySelector<HTMLInputElement>('[data-nav-search]');
      if (!el || el.offsetParent === null) return;
      e.preventDefault();
      el.focus(); el.select();
    };
    window.addEventListener('keydown', on);
    return () => window.removeEventListener('keydown', on);
  }, [groups]);

  const go = (id: string) => { setQ(''); setDrawer(false); onTab(id); };
  const toggle = (id: string) => setOpened(o => {
    const next = o.includes(id) ? o.filter(x => x !== id) : [...o, id];
    try { localStorage.setItem(OPEN_KEY, JSON.stringify(next)); } catch { /* 隐私模式 */ }
    return next;
  });
  const s = q.trim().toLowerCase();
  const hits = s ? all.flatMap(g => g.items.filter(it => `${it.label} ${g.label} ${it.keywords ?? ''} ${it.id}`.toLowerCase().includes(s)).map(it => ({ it, g }))) : [];

  const itemButton = (item: ConsoleNavItem, indent: boolean, hint?: string) => {
    const active = tab === item.id;
    return (
      <button key={item.id} type="button" onClick={() => go(item.id)} aria-current={active ? 'page' : undefined}
        className={cx(itemCls, indent && !item.icon && 'pl-[34px]', active ? 'bg-[var(--lx-selected)] font-medium text-[var(--lx-text)]' : 'text-[var(--lx-text-2)] hover:bg-[var(--lx-hover)] hover:text-[var(--lx-text)]')}>
        {item.icon && <span className={cx('shrink-0', active && 'text-[var(--lx-accent)]')}>{item.icon}</span>}
        <span className="truncate flex-1">{item.label}</span>
        {hint && <span className="text-xs text-[var(--lx-text-2)] truncate max-w-[45%]">{hint}</span>}
      </button>
    );
  };

  const nav = (
    <aside className="h-full w-[236px] max-w-[86vw] shrink-0 flex flex-col bg-[var(--lx-sidebar)] border-r border-[var(--lx-border)] lx-safe-bottom" aria-label={title}>
      <div className="px-5 pt-4 pb-3 shrink-0 lx-safe-top">
        <div className="lx-serif text-[18px] leading-tight tracking-[-0.01em]">{title}</div>
        {subtitle && <div className="text-xs text-[var(--lx-text-2)] truncate mt-0.5">{subtitle}</div>}
      </div>
      {groups && all.flatMap(g => g.items).length > 8 && (
        <form className="px-2.5 pb-2 shrink-0 relative" role="search" onSubmit={e => { e.preventDefault(); if (hits[0]) go(hits[0].it.id); }}>
          <Search size={14} aria-hidden className="absolute left-5 top-[9px] text-[var(--lx-text-2)] pointer-events-none" />
          <input data-nav-search type="search" value={q} onChange={e => setQ(e.target.value)} aria-label={tr('查找页面')} placeholder={tr('查找页面')} title="Ctrl K"
            className="w-full h-8 pl-8 pr-2 rounded-lg text-[13px] bg-[var(--lx-surface)] border border-[var(--lx-border)] focus:border-[var(--lx-border-strong)]" />
        </form>
      )}

      <nav className="flex-1 overflow-y-auto overscroll-contain px-2.5 pb-3 flex flex-col gap-0.5" aria-label={title}>
        {s ? (
          hits.length ? hits.map(({ it, g }) => itemButton({ ...it, icon: undefined }, false, g.label)) : <p className="px-2.5 py-2 text-[13px] text-[var(--lx-text-2)]">{tr('没有匹配的页面')}</p>
        ) : all.map(group => {
          if (!group.label) return <div key={group.id} className="flex flex-col gap-0.5">{group.items.map(it => itemButton(it, false))}</div>;
          const here = group === currentGroup;
          const open = here || opened.includes(group.id);
          return (
            <div key={group.id} className="flex flex-col gap-0.5">
              <button type="button" aria-expanded={open} disabled={here} onClick={() => toggle(group.id)}
                className={cx(itemCls, here ? 'text-[var(--lx-text)] font-medium cursor-default' : 'text-[var(--lx-text-2)] hover:bg-[var(--lx-hover)] hover:text-[var(--lx-text)]')}>
                {group.icon && <span className={cx('shrink-0', here && 'text-[var(--lx-accent)]')}>{group.icon}</span>}
                <span className="truncate flex-1">{group.label}</span>
                {!here && <ChevronRight size={14} aria-hidden className={cx('shrink-0 transition-transform duration-150', open && 'rotate-90')} />}
              </button>
              {open && <div className="flex flex-col gap-0.5 mb-1">{group.items.map(it => itemButton(it, true))}</div>}
            </div>
          );
        })}
      </nav>

      <div className="p-2.5 border-t border-[var(--lx-border)] shrink-0 flex flex-col gap-1">
        {footer}
        <button type="button" onClick={onBack} className={cx(itemCls, 'text-[var(--lx-text-2)] hover:bg-[var(--lx-hover)] hover:text-[var(--lx-text)]')}>
          <ArrowLeft size={15} />{tr('返回应用')}
        </button>
      </div>
    </aside>
  );

  return (
    <div className="h-full flex bg-[var(--lx-bg)] relative overflow-hidden">
      <div className="max-lg:hidden h-full">{nav}</div>
      <AnimatePresence>
        {drawer && (
          <motion.div key="console-backdrop" initial={{ opacity: 0 }} animate={{ opacity: 1 }} exit={{ opacity: 0 }}
            transition={{ duration: reduced ? 0.12 : 0.2, ease: EASE_OUT }}
            className="absolute inset-0 z-20 bg-black/40 lg:hidden" onPointerDown={() => setDrawer(false)} aria-hidden />
        )}
      </AnimatePresence>
      <AnimatePresence>
        {drawer && (
          <motion.div key="console-drawer"
            initial={reduced ? { opacity: 0 } : { x: '-100%' }} animate={reduced ? { opacity: 1 } : { x: 0 }} exit={reduced ? { opacity: 0 } : { x: '-100%' }}
            transition={{ duration: reduced ? 0.12 : 0.28, ease: EASE_DRAWER }}
            className="absolute inset-y-0 left-0 z-30 lg:hidden h-full shadow-[0_12px_40px_rgba(0,0,0,0.22)]">
            {nav}
          </motion.div>
        )}
      </AnimatePresence>

      <main ref={mainRef} className="flex-1 min-w-0 overflow-y-auto overscroll-contain lx-safe-bottom">
        <div className="lg:hidden sticky top-0 z-10 bg-[var(--lx-bg)] border-b border-[var(--lx-border)] lx-safe-top">
          <div className="flex items-center gap-1 px-2 h-12">
            <IconButton label={tr('打开导航')} aria-expanded={drawer} onClick={() => setDrawer(true)}><Menu size={18} /></IconButton>
            <h1 className="font-semibold text-[15px] truncate md:hidden">{current?.label}</h1>
            <span className="text-[13px] text-[var(--lx-text-2)] truncate max-md:hidden">{currentGroup?.label || title}</span>
          </div>
        </div>
        <div className="mx-auto max-w-[1280px] px-8 max-lg:px-6 py-7 max-md:px-4 max-md:py-4 flex flex-col gap-5">
          <PageHeader title={current?.label ?? ''} description={current?.description} eyebrow={currentGroup?.label || undefined} slotRef={setSlot} />
          <HeaderSlotContext.Provider value={slot}>{children}</HeaderSlotContext.Provider>
        </div>
      </main>
    </div>
  );
}
