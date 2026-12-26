import { tr } from '../i18n';
import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import { AnimatePresence, motion } from 'motion/react';
import { ArrowLeft, ChevronDown, ChevronRight, Menu, Search, Star } from 'lucide-react';
import { EASE_DRAWER, EASE_OUT, useEscapeLayer, useReducedMotion } from '../lib/overlay';
import { HeaderSlotContext, PageHeader } from './AdminUi';
import { cx, IconButton,Popover } from './ui';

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

const itemCls = 'w-full flex items-center gap-2.5 text-left h-8 px-2.5 rounded-lg text-[13.5px] transition-[background-color,color] duration-150 ease-[var(--lx-ease-out)] focus-visible:outline-offset-[-2px]';

/** 管理类页面（平台控制台、组织控制台）共用的外壳：左侧导航 + 页头 + 主画布 */
export function ConsoleShell({
  title, subtitle, tabs, groups, tab, onTab, onBack, footer, children,
}: {
  title: string;
  subtitle?: string;
  /** 扁平导航（组织控制台） */
  tabs?: readonly (readonly [string, string])[];
  /** 分组导航（平台控制台）：一级分类在侧边栏，页签在内容区 */
  groups?: readonly ConsoleNavGroup[];
  tab: string;
  onTab: (k: string) => void;
  onBack: () => void;
  /** 侧栏底部附加内容（返回按钮上方） */
  footer?: ReactNode;
  children: ReactNode;
}) {
  const [pins,setPins]=useState<string[]>(()=>{
    try{const raw=JSON.parse(localStorage.getItem('lx.nav.pinned')||'[]');return Array.isArray(raw)?raw.slice(0,6):[]}catch{return []}
  });
  function pin(id:string){
    const next=pins.includes(id)?pins.filter(v=>v!==id):[id,...pins].slice(0,6);
    setPins(next);
    try{localStorage.setItem('lx.nav.pinned',JSON.stringify(next))}catch{}
  }
  const [drawer, setDrawer] = useState(false);
  const [showPins,setShowPins]=useState(false);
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
      const el = Array.from(document.querySelectorAll<HTMLInputElement>('[data-nav-search]')).find(i=>i.offsetParent!==null);
      if(!el){e.preventDefault();setDrawer(true);requestAnimationFrame(()=>Array.from(document.querySelectorAll<HTMLInputElement>('[data-nav-search]')).find(i=>i.offsetParent!==null)?.focus());return}
      e.preventDefault();
      el.focus(); el.select();
    };
    window.addEventListener('keydown', on);
    return () => window.removeEventListener('keydown', on);
  }, [groups]);

  const go = (id: string) => { setQ(''); setDrawer(false); onTab(id); };
  const s = q.trim().toLowerCase();
  const hits = s ? all.flatMap(g => g.items.filter(it => `${it.label} ${g.label} ${it.keywords ?? ''} ${it.description??''} ${it.id}`.toLowerCase().includes(s)).map(it => ({ it, g }))) : [];

  const itemButton = (item: ConsoleNavItem, indent: boolean, hint?: string) => {
    const active = tab === item.id || !s && item.id===currentGroup?.id;
    return (
      <button key={item.id} type="button" onClick={() => go(item.id)} aria-current={active ? 'page' : undefined}
        className={cx(itemCls, indent && !item.icon && 'pl-[34px]', active ? 'bg-[color-mix(in_srgb,var(--lx-accent)_12%,var(--lx-surface))] font-semibold text-[var(--lx-text)]' : 'text-[var(--lx-text-2)] hover:bg-[var(--lx-hover)] hover:text-[var(--lx-text)]')}>
        {item.icon && <span className={cx('shrink-0', active && 'text-[var(--lx-accent)]')}>{item.icon}</span>}
        <span className="truncate flex-1">{item.label}</span>
        {hint && <span className="text-xs text-[var(--lx-text-2)] truncate max-w-[45%]">{hint}</span>}
      </button>
    );
  };

  const pagePicker=groups&&currentGroup&&currentGroup.items.length>1?(
    <Popover width="w-[232px]" trigger={({open,toggle})=>(
      <button type="button" aria-expanded={open} aria-haspopup="menu" onClick={toggle} className="inline-flex items-center gap-2 hover:text-[var(--lx-text-2)]">
        {current?.label}<ChevronDown size={17} className={cx('transition-transform',open&&'rotate-180')}/>
      </button>
    )}>{close=><div role="menu">
      {currentGroup.items.map(item=><button key={item.id} type="button" role="menuitem" onClick={()=>{close();go(item.id)}} aria-current={tab===item.id?'page':undefined}
        className={cx(itemCls,tab===item.id?'font-medium bg-[var(--lx-selected)]':'hover:bg-[var(--lx-hover)]')}>{item.label}</button>)}
    </div>}</Popover>
  ):current?.label;

  const nav = (
    <aside className="h-full w-[212px] max-w-[86vw] shrink-0 flex flex-col bg-[var(--lx-sidebar)] border-r border-[var(--lx-border)] lx-safe-bottom" aria-label={title}>
      <div className="px-5 pt-4 pb-3 shrink-0 lx-safe-top">
        <div className="lx-serif text-[18px] leading-tight tracking-[-0.01em]">{title}</div>
        {subtitle && <div className="text-xs text-[var(--lx-text-2)] truncate mt-0.5">{subtitle}</div>}
      </div>
      {groups && all.flatMap(g => g.items).length > 8 && (
        <form className="px-2.5 pb-2 shrink-0 relative" role="search" onSubmit={e => { e.preventDefault(); if (hits[0]) go(hits[0].it.id); }}>
          <Search size={14} aria-hidden className="absolute left-5 top-[9px] text-[var(--lx-text-2)] pointer-events-none" />
          <input data-nav-search type="search" value={q} onChange={e => setQ(e.target.value)} aria-label={tr('查找页面')} placeholder={tr('查找页面')} title="Ctrl K"
            className="w-full h-8 pl-8 pr-2 rounded-full text-[13px] bg-[var(--lx-hover)]" />
        </form>
      )}

      <nav className="flex-1 overflow-y-auto overscroll-contain px-2.5 pb-3 flex flex-col gap-0.5" aria-label={title}>
        {groups&&!s&&pins.length>0&&<div className="mb-2 pb-2 border-b border-[var(--lx-border)]">
          <button className={itemCls} type="button" aria-expanded={showPins} onClick={()=>setShowPins(!showPins)}><Star size={15}/>{tr('常用页面')}<ChevronRight className={cx("ml-auto",showPins&&"rotate-90")} size={14}/></button>
          {showPins&&pins.map(id=>all.flatMap(g=>g.items).find(i=>i.id===id)).map(item=>item&&itemButton(item,false))}
        </div>}
        {s ? (
          hits.length ? hits.map(({ it, g }) => itemButton({ ...it, icon: undefined }, false, g.label)) : <p className="px-2.5 py-2 text-[13px] text-[var(--lx-text-2)]">{tr('没有匹配的页面')}</p>
        ) : all.map(group => {
          if (!group.label) return <div key={group.id} className="flex flex-col gap-0.5">{group.items.map(it => itemButton(it, false))}</div>;
          const here=group===currentGroup;
          return <button type="button" key={group.id} aria-current={here?'page':undefined} onClick={()=>go(here?tab:group.items[0].id)}
            className={cx(itemCls,'h-10',here?'bg-[var(--lx-selected)] text-[var(--lx-text)] font-semibold':'text-[var(--lx-text-2)] hover:bg-[var(--lx-hover)]')}>
              <span className={here?'text-[var(--lx-accent)]':''}>{group.icon}</span>{group.label}
            </button>;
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
            {groups&&<IconButton label={pins.includes(tab)?tr('取消常用'):tr('添加到常用')} onClick={()=>pin(tab)}><Star size={16} fill={pins.includes(tab)?'currentColor':'none'}/></IconButton>}
            <h1 className="font-semibold text-[15px] md:hidden">{pagePicker}</h1>
            <span className="text-[13px] text-[var(--lx-text-2)] truncate max-md:hidden">{currentGroup?.label || title}</span>
          </div>
        </div>
        <div className="mx-auto max-w-[1280px] px-8 max-lg:px-6 py-7 max-md:px-4 max-md:py-4 flex flex-col gap-5">

          <div className="flex gap-3 items-start justify-between max-md:contents">
          <div className="flex-1 min-w-0"><PageHeader title={pagePicker} description={current?.description} slotRef={setSlot} /></div>
          {groups&&<button type="button" className="max-lg:hidden shrink-0 flex items-center gap-1.5 rounded-full px-3 h-9 text-xs text-[var(--lx-text-2)] hover:bg-[var(--lx-hover)]" onClick={()=>pin(tab)} aria-pressed={pins.includes(tab)}>
            <Star size={15} fill={pins.includes(tab)?'currentColor':'none'}/>{pins.includes(tab)?tr('取消常用'):tr('添加到常用')}
          </button>}
          </div>
          <HeaderSlotContext.Provider value={slot}>{children}</HeaderSlotContext.Provider>
        </div>
      </main>
    </div>
  );
}
