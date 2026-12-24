import { tr } from '../i18n';
import { useCallback, useEffect, useRef, useState } from 'react';
import { AnimatePresence, motion } from 'motion/react';
import { AlertCircle, Check, X } from 'lucide-react';
import { EASE_OUT, useReducedMotion } from './overlay';

// 全站统一的复制与轻量提示：写剪贴板（带降级）+ 可中断叠层 Toast（悬停与后台标签自动暂停计时）。
// 所有复制按钮都应走 copyText() / useCopied()，文案统一为“已复制”；失败给出“复制失败”。

type ToastItem = { id: number; text: string; kind: 'ok' | 'err'; duration: number };
let seq = 0;
const listeners = new Set<(t: ToastItem) => void>();

export function showToast(text: string, kind: 'ok' | 'err' = 'ok', duration?: number) {
  const t: ToastItem = { id: ++seq, text, kind, duration: duration ?? (kind === 'err' ? 4200 : 2000) };
  listeners.forEach(fn => fn(t));
}

/** 没有 Clipboard API（非安全上下文、旧 WebView）时的降级 */
function legacyCopy(text: string): boolean {
  try {
    const ta = document.createElement('textarea');
    ta.value = text; ta.setAttribute('readonly', '');
    ta.style.cssText = 'position:fixed;top:0;left:0;opacity:0;pointer-events:none';
    const sel = document.getSelection(); const saved = sel && sel.rangeCount ? sel.getRangeAt(0) : null;
    document.body.appendChild(ta); ta.select(); ta.setSelectionRange(0, text.length);
    const ok = document.execCommand('copy');
    document.body.removeChild(ta);
    if (saved && sel) { sel.removeAllRanges(); sel.addRange(saved); }
    return ok;
  } catch { return false; }
}

/** 复制文本并弹出提示；返回是否成功 */
export async function copyText(text: string, okText = tr('已复制')): Promise<boolean> {
  let ok = false;
  try { if (navigator.clipboard?.writeText) { await navigator.clipboard.writeText(text); ok = true; } } catch { /* 走降级 */ }
  if (!ok) ok = legacyCopy(text);
  showToast(ok ? okText : tr('复制失败，请手动选中文字复制'), ok ? 'ok' : 'err');
  return ok;
}

/** 复制后按钮短暂变成对勾：const { done, copy } = useCopied(); done 在约 1.5 秒内为 true */
export function useCopied(ms = 1500) {
  const [done, setDone] = useState(false);
  const timer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  useEffect(() => () => clearTimeout(timer.current), []);
  const copy = useCallback(async (text: string) => {
    const ok = await copyText(text);
    if (ok) { setDone(true); clearTimeout(timer.current); timer.current = setTimeout(() => setDone(false), ms); }
    return ok;
  }, [ms]);
  return { done, copy };
}

function ToastPill({ item, paused, reduced, onDismiss }: { item: ToastItem; paused: boolean; reduced: boolean; onDismiss: (id: number) => void }) {
  const remaining = useRef(item.duration);
  const startedAt = useRef(Date.now());

  useEffect(() => {
    if (paused) return;
    startedAt.current = Date.now();
    const timer = window.setTimeout(() => onDismiss(item.id), Math.max(200, remaining.current));
    return () => {
      window.clearTimeout(timer);
      remaining.current = Math.max(0, remaining.current - (Date.now() - startedAt.current));
    };
  }, [paused, item.id, onDismiss]);

  return (
    <motion.div
      layout
      initial={reduced ? { opacity: 0 } : { opacity: 0, y: 12, scale: 0.96 }}
      animate={reduced ? { opacity: 1 } : { opacity: 1, y: 0, scale: 1 }}
      exit={reduced ? { opacity: 0 } : { opacity: 0, y: 8, scale: 0.96 }}
      transition={{ duration: reduced ? 0.12 : 0.22, ease: EASE_OUT }}
      className={`pointer-events-auto inline-flex items-center gap-2 max-w-[min(92vw,420px)] pl-3.5 pr-3 py-2 rounded-full text-[13.5px] shadow-[0_10px_28px_-6px_rgba(0,0,0,0.28)] ${
        item.kind === 'err' ? 'bg-[var(--lx-danger)] text-white' : 'bg-[var(--lx-text)] text-[var(--lx-bg)]'
      }`}
    >
      <span aria-hidden className="shrink-0 opacity-90">
        {item.kind === 'err' ? <AlertCircle size={15} /> : <Check size={14} strokeWidth={2.4} />}
      </span>
      <span className="min-w-0 break-words">{item.text}</span>
      {item.kind === 'err' && (
        <button
          type="button"
          aria-label={tr('关闭提示')}
          onClick={() => onDismiss(item.id)}
          className="ml-0.5 -mr-1 grid place-items-center h-5 w-5 rounded-full opacity-80 hover:opacity-100 hover:bg-white/15 transition-opacity duration-150"
        >
          <X size={13} />
        </button>
      )}
    </motion.div>
  );
}

/** 挂在应用根部：可中断、支持悬停与切后台暂停计时的叠层 Toast */
export function ToastHost() {
  const [items, setItems] = useState<ToastItem[]>([]);
  const [hovering, setHovering] = useState(false);
  const [hidden, setHidden] = useState(() => typeof document !== 'undefined' && document.visibilityState === 'hidden');
  const reduced = useReducedMotion();

  useEffect(() => {
    const on = (t: ToastItem) => setItems(a => [...a.filter(x => x.text !== t.text), t].slice(-3));
    listeners.add(on);
    return () => { listeners.delete(on); };
  }, []);

  useEffect(() => {
    const onVis = () => setHidden(document.visibilityState === 'hidden');
    document.addEventListener('visibilitychange', onVis);
    return () => document.removeEventListener('visibilitychange', onVis);
  }, []);

  const dismiss = useCallback((id: number) => setItems(a => a.filter(x => x.id !== id)), []);

  return (
    <div
      className="lx-nosel fixed left-1/2 -translate-x-1/2 z-[200] flex flex-col items-center gap-2 pointer-events-none"
      style={{ bottom: 'calc(5.25rem + env(safe-area-inset-bottom, 0px))' }}
      role="status"
      aria-live="polite"
      onMouseEnter={() => setHovering(true)}
      onMouseLeave={() => setHovering(false)}
    >
      <AnimatePresence mode="popLayout" initial={false}>
        {items.map(t => (
          <ToastPill key={t.id} item={t} paused={hovering || hidden} reduced={reduced} onDismiss={dismiss} />
        ))}
      </AnimatePresence>
    </div>
  );
}
