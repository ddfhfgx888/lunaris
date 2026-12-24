// Cloudflare Turnstile 小组件：只有启用（给了 siteKey）时才加载 Cloudflare 脚本。
// 令牌一次性：每次提交受保护的请求后调用 reset() 换新令牌。
// 若站点配置了 CSP，需要放行 script-src / frame-src https://challenges.cloudflare.com（见部署文档）。
import { lang, tr } from '../i18n';
import { forwardRef, useEffect, useImperativeHandle, useRef } from 'react';

type TurnstileApi = {
  render: (el: HTMLElement, opts: Record<string, unknown>) => string;
  reset: (id?: string) => void;
  remove: (id?: string) => void;
};
declare global { interface Window { turnstile?: TurnstileApi } }

let loading: Promise<void> | null = null;
function loadScript(): Promise<void> {
  if (window.turnstile) return Promise.resolve();
  if (loading) return loading;
  loading = new Promise((resolve, reject) => {
    const s = document.createElement('script');
    s.src = 'https://challenges.cloudflare.com/turnstile/v0/api.js?render=explicit';
    s.async = true;
    s.onload = () => resolve();
    s.onerror = () => { loading = null; reject(new Error(tr('Turnstile 脚本加载失败'))); };
    document.head.appendChild(s);
  });
  return loading;
}

export type TurnstileHandle = { reset: () => void };

export const Turnstile = forwardRef<TurnstileHandle, { siteKey: string; onToken: (t: string) => void; onError?: (msg: string) => void }>(
  function Turnstile({ siteKey, onToken, onError }, ref) {
    const box = useRef<HTMLDivElement>(null);
    const id = useRef<string | null>(null);
    const cb = useRef({ onToken, onError });
    cb.current = { onToken, onError };

    useImperativeHandle(ref, () => ({
      reset: () => { cb.current.onToken(''); if (id.current && window.turnstile) window.turnstile.reset(id.current); },
    }), []);

    useEffect(() => {
      let dead = false;
      loadScript().then(() => {
        if (dead || !box.current || !window.turnstile) return;
        const dark = document.documentElement.dataset.theme === 'dark' || (!document.documentElement.dataset.theme && matchMedia('(prefers-color-scheme: dark)').matches);
        id.current = window.turnstile.render(box.current, {
          sitekey: siteKey, theme: dark ? 'dark' : 'light', language: lang.toLowerCase(),
          callback: (t: string) => cb.current.onToken(t),
          'expired-callback': () => cb.current.onToken(''),
          'error-callback': () => { cb.current.onToken(''); cb.current.onError?.(tr('人机验证加载失败，请刷新页面重试')); },
        });
      }).catch(e => cb.current.onError?.(e instanceof Error ? e.message : tr('人机验证加载失败')));
      return () => { dead = true; if (id.current && window.turnstile) window.turnstile.remove(id.current); id.current = null; };
    }, [siteKey]);

    return <div ref={box} className="flex justify-center min-h-[65px]" aria-label={tr('人机验证')} />;
  },
);
