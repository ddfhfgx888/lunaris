// 覆盖层基础设施：全局栈顶 Esc 调度、焦点陷阱与还原、背景滚动锁定、三端同步动效曲线与减少动效检测。
import { useEffect, useState, type RefObject } from 'react';

export const EASE_OUT = [0.23, 1, 0.32, 1] as const;
export const EASE_IN_OUT = [0.77, 0, 0.175, 1] as const;
export const EASE_DRAWER = [0.32, 0.72, 0, 1] as const;

// ---------- 全局 Esc 栈：始终只关闭最顶层弹窗 / 抽屉 / 菜单 ----------
const escStack: Array<() => void> = [];
let escListening = false;

function onGlobalKeyDown(e: KeyboardEvent) {
  if (e.key !== 'Escape' || escStack.length === 0) return;
  const top = escStack[escStack.length - 1];
  e.preventDefault();
  e.stopPropagation();
  top();
}

export function pushEscape(handler: () => void): () => void {
  if (typeof window === 'undefined') return () => {};
  if (!escListening) {
    window.addEventListener('keydown', onGlobalKeyDown, true);
    escListening = true;
  }
  escStack.push(handler);
  return () => {
    const idx = escStack.lastIndexOf(handler);
    if (idx >= 0) escStack.splice(idx, 1);
  };
}

export function useEscapeLayer(active: boolean, onClose: () => void) {
  useEffect(() => {
    if (!active) return;
    return pushEscape(onClose);
  }, [active, onClose]);
}

// ---------- 背景滚动锁定（引用计数，支持嵌套覆盖层） ----------
let lockCount = 0;
let prevOverflow = '';

export function useScrollLock(active: boolean) {
  useEffect(() => {
    if (!active || typeof document === 'undefined') return;
    if (lockCount === 0) {
      prevOverflow = document.body.style.overflow;
      document.body.style.overflow = 'hidden';
    }
    lockCount++;
    return () => {
      lockCount = Math.max(0, lockCount - 1);
      if (lockCount === 0) document.body.style.overflow = prevOverflow;
    };
  }, [active]);
}

// ---------- 焦点陷阱与关闭后焦点还原 ----------
const FOCUSABLE = 'a[href],button:not([disabled]),textarea:not([disabled]),input:not([disabled]):not([type="hidden"]),select:not([disabled]),[tabindex]:not([tabindex="-1"])';

export function useFocusTrap(ref: RefObject<HTMLElement | null>, active: boolean) {
  useEffect(() => {
    if (!active || typeof document === 'undefined') return;
    const prev = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    const root = ref.current;
    if (root && !root.contains(document.activeElement)) {
      const auto = root.querySelector<HTMLElement>('[autofocus]');
      const first = auto ?? root.querySelector<HTMLElement>(FOCUSABLE) ?? root;
      first.focus({ preventScroll: true });
    }
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== 'Tab' || !ref.current) return;
      const items = [...ref.current.querySelectorAll<HTMLElement>(FOCUSABLE)].filter(el => el.offsetParent !== null);
      if (items.length === 0) { e.preventDefault(); return; }
      const first = items[0], last = items[items.length - 1];
      if (e.shiftKey) {
        if (document.activeElement === first || !ref.current.contains(document.activeElement)) {
          e.preventDefault();
          last.focus();
        }
      } else if (document.activeElement === last || !ref.current.contains(document.activeElement)) {
        e.preventDefault();
        first.focus();
      }
    };
    document.addEventListener('keydown', onKey);
    return () => {
      document.removeEventListener('keydown', onKey);
      if (prev && prev.isConnected) prev.focus({ preventScroll: true });
    };
  }, [ref, active]);
}

// ---------- 减少动效检测（同步响应系统偏好 + 设置项 data-motion="reduce"） ----------
export function isReducedMotion(): boolean {
  if (typeof window === 'undefined') return false;
  return document.documentElement.dataset.motion === 'reduce' || !!window.matchMedia?.('(prefers-reduced-motion: reduce)').matches;
}

export function useReducedMotion(): boolean {
  const [reduced, setReduced] = useState(isReducedMotion);
  useEffect(() => {
    if (typeof window === 'undefined') return;
    const sync = () => setReduced(isReducedMotion());
    const mq = window.matchMedia?.('(prefers-reduced-motion: reduce)');
    mq?.addEventListener?.('change', sync);
    const mo = new MutationObserver(sync);
    mo.observe(document.documentElement, { attributes: true, attributeFilter: ['data-motion'] });
    sync();
    return () => {
      mq?.removeEventListener?.('change', sync);
      mo.disconnect();
    };
  }, []);
  return reduced;
}

// ---------- 响应式媒体查询 ----------
export function useMediaQuery(query: string): boolean {
  const [matches, setMatches] = useState(() => (typeof window !== 'undefined' ? window.matchMedia(query).matches : false));
  useEffect(() => {
    if (typeof window === 'undefined') return;
    const mq = window.matchMedia(query);
    const sync = () => setMatches(mq.matches);
    sync();
    mq.addEventListener('change', sync);
    return () => mq.removeEventListener('change', sync);
  }, [query]);
  return matches;
}
