import { useEffect, useRef, useState } from 'react';
import { prefs } from './api';

/**
 * 流式输出平滑（只在渲染层，不改 SSE 协议与已保存内容）：
 *  - “已接收文本”（网络块拼起来的）与“显示文本”分开；显示文本用 requestAnimationFrame 匀速追赶；
 *  - 速度按积压自适应：rate = max(MIN_RATE, 积压 × GAIN)（字符 / 秒）。积压少时约 70 字符/秒，积压大时按比例加快，
 *    追平的时间常数约 1/GAIN ≈ 0.3 秒；
 *  - 提交（触发 Markdown 重新解析）节流到每 COMMIT_MS（50ms）一次，追平时立刻提交；
 *  - 流结束：drainSmooth() 把剩余部分在 DRAIN_MAX_MS（1 秒）内追平；用户点“停止”/出错：直接显示全部；
 *  - 关闭设置、系统/应用“减少动效”、标签页在后台时直接显示全部。
 */
export const MIN_RATE = 70;
export const GAIN = 3.5;
export const COMMIT_MS = 50;
export const DRAIN_MAX_MS = 1000;

const KEY = 'streamSmooth';
export function streamSmoothEnabled(): boolean {
  try { return prefs.get(KEY, 'on') !== 'off'; } catch { return true; }
}
export function setStreamSmooth(on: boolean) {
  try { prefs.set(KEY, on ? 'on' : 'off'); } catch { /* 存储不可用时本次会话内不记忆 */ }
}
function reducedMotion(): boolean {
  try {
    if (document.documentElement.dataset.motion === 'reduce') return true;
    return !!window.matchMedia?.('(prefers-reduced-motion: reduce)').matches;
  } catch { return false; }
}

// 正在追赶的渲染器；返回 true 表示已追平
const active = new Set<() => boolean>();
let finishAt = 0; // >0：流已结束，必须在此时刻前追平

/** 流结束后调用：加速追平并等待（最长 DRAIN_MAX_MS）。用户点停止时不要调用。 */
export function drainSmooth(maxMs = DRAIN_MAX_MS): Promise<void> {
  if (active.size === 0) return Promise.resolve();
  const t0 = performance.now();
  finishAt = t0 + maxMs;
  return new Promise(resolve => {
    const tick = () => {
      let done = true;
      active.forEach(f => { if (!f()) done = false; });
      if (done || performance.now() >= finishAt || document.hidden) { finishAt = 0; resolve(); } else setTimeout(tick, 30);
    };
    setTimeout(tick, 30);
  });
}

/** 返回平滑后的显示文本。active=false（或关闭 / 减少动效）时直接返回 target。 */
export function useSmoothText(target: string, on: boolean): string {
  const enabled = on && streamSmoothEnabled() && !reducedMotion();
  const tgt = useRef(target);
  tgt.current = target;
  const pos = useRef(enabled ? 0 : target.length);
  const [shown, setShown] = useState(enabled ? '' : target);
  // 刚挂载时已有内容（切回正在生成的对话、重渲染）直接显示，不从头重放
  const first = useRef(true);
  if (first.current) { first.current = false; pos.current = target.length; if (enabled && shown !== target) setShown(target); }

  useEffect(() => {
    if (!enabled) { pos.current = tgt.current.length; setShown(tgt.current); return; }
    let raf = 0; let last = performance.now(); let lastCommit = 0; let frac = 0; let committed = pos.current;
    const commit = (force: boolean, now: number) => {
      const p = Math.floor(pos.current);
      if (p === committed) return;
      if (!force && now - lastCommit < COMMIT_MS) return;
      let end = p; const t = tgt.current;
      const c = t.charCodeAt(end - 1);
      if (c >= 0xd800 && c <= 0xdbff && end < t.length) end++; // 不拆开代理对（emoji 等）
      committed = end; lastCommit = now; setShown(t.slice(0, end));
    };
    const step = (now: number) => {
      const dt = Math.min(0.1, Math.max(0, (now - last) / 1000)); last = now;
      const len = tgt.current.length;
      if (pos.current > len) pos.current = len; // 文本被替换为更短的内容
      const backlog = len - pos.current;
      if (backlog > 0) {
        let rate = Math.max(MIN_RATE, backlog * GAIN);
        if (finishAt) rate = Math.max(rate, backlog / Math.max(0.05, (finishAt - now) / 1000));
        frac += rate * dt;
        const adv = Math.floor(frac); frac -= adv;
        pos.current = Math.min(len, pos.current + adv);
        commit(pos.current >= len, now);
      }
      raf = requestAnimationFrame(step);
    };
    const caughtUp = () => { commit(true, performance.now()); return pos.current >= tgt.current.length; };
    active.add(caughtUp);
    raf = requestAnimationFrame(step);
    return () => { cancelAnimationFrame(raf); active.delete(caughtUp); };
  }, [enabled]);

  return enabled ? tgt.current.slice(0, Math.max(0, Math.min(shown.length, target.length))) : target;
}
