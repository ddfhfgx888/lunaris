import { useCallback, useEffect, useRef, useState } from 'react';

/**
 * 粘底（三端统一规则）：
 *  - 只有用户本来就在底部附近（距底 < 80px）时，新内容才自动跟随；
 *  - 用户一旦向上滚（滚轮 / 触摸拖动 / 键盘 / 拖滚动条）就停止跟随，松手后也不自己跳回底部；
 *  - 用户滚回底部附近，或点“回到底部”，恢复跟随；用户自己发送消息时 stickNow() 回到底部并恢复跟随；
 *  - 跟随用瞬时滚动（不用 smooth，避免和用户手势对抗）；手指按着时不滚；
 *  - 内容增长（流式文字、工具步骤、图片 / 媒体卡片加载）用 ResizeObserver 感知，而不是在每次 delta 里强行滚。
 */
export const STICK_THRESHOLD = 80;

export function useStickToBottom() {
  const [scrollEl, setScrollEl] = useState<HTMLElement | null>(null);
  const [contentEl, setContentEl] = useState<HTMLElement | null>(null);
  const stick = useRef(true);
  const touching = useRef(false);
  const lastTop = useRef(0);
  const [away, setAway] = useState(false); // 用户已离开底部（不再跟随）

  const dist = (el: HTMLElement) => el.scrollHeight - el.scrollTop - el.clientHeight;
  const setStick = useCallback((v: boolean) => { stick.current = v; setAway(a => (a === !v ? a : !v)); }, []);

  const toBottom = useCallback(() => {
    const el = scrollEl; if (!el) return;
    el.scrollTop = el.scrollHeight; // 瞬时，不用 smooth
    lastTop.current = el.scrollTop;
  }, [scrollEl]);

  // ResizeObserver 回调本身就在布局之后、绘制之前，直接滚即可（不再套 rAF：后台 / 未绘制的页面里 rAF 会被暂停）
  const follow = useCallback(() => { if (stick.current && !touching.current) toBottom(); }, [toBottom]);

  /** 用户自己发送 / 打开对话 / 点“回到底部”：回到底部并恢复跟随 */
  const stickNow = useCallback(() => { setStick(true); toBottom(); setTimeout(toBottom, 60); }, [setStick, toBottom]);

  useEffect(() => {
    const el = scrollEl; if (!el) return;
    lastTop.current = el.scrollTop;
    setStick(true); toBottom();
    const onScroll = () => {
      const top = el.scrollTop; const d = dist(el);
      if (d < STICK_THRESHOLD) setStick(true);
      else if (top < lastTop.current - 1) setStick(false); // 只在“往上”时才算用户离开；内容增长不触发 scroll，不会误判
      lastTop.current = top;
    };
    const onWheel = (e: WheelEvent) => { if (e.deltaY < 0 && el.scrollHeight > el.clientHeight) setStick(false); };
    const onTouchStart = () => { touching.current = true; };
    const onTouchEnd = () => { touching.current = false; if (stick.current && dist(el) >= STICK_THRESHOLD) setStick(false); else follow(); };
    const onKey = (e: KeyboardEvent) => { const t = e.target as HTMLElement | null; if (t && (t.tagName === 'INPUT' || t.tagName === 'TEXTAREA' || t.isContentEditable)) return; if (['ArrowUp', 'PageUp', 'Home'].includes(e.key) || (e.key === ' ' && e.shiftKey)) setStick(false); };
    el.addEventListener('scroll', onScroll, { passive: true });
    el.addEventListener('wheel', onWheel, { passive: true });
    el.addEventListener('touchstart', onTouchStart, { passive: true });
    el.addEventListener('touchend', onTouchEnd, { passive: true });
    el.addEventListener('touchcancel', onTouchEnd, { passive: true });
    window.addEventListener('keydown', onKey);
    const ro = new ResizeObserver(follow);
    ro.observe(el); if (contentEl) ro.observe(contentEl);
    return () => {
      el.removeEventListener('scroll', onScroll); el.removeEventListener('wheel', onWheel);
      el.removeEventListener('touchstart', onTouchStart); el.removeEventListener('touchend', onTouchEnd); el.removeEventListener('touchcancel', onTouchEnd);
      window.removeEventListener('keydown', onKey); ro.disconnect();
    };
  }, [scrollEl, contentEl, follow, setStick, toBottom]);

  return { scrollRef: setScrollEl, contentRef: setContentEl, away, stickNow };
}
