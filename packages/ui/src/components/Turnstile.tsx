// Cloudflare Turnstile 小组件：只有启用（给了 siteKey）时才加载 Cloudflare 脚本。
// 令牌一次性：每次提交受保护的请求后调用 reset() 换新令牌。
// 若站点配置了 CSP，需要放行 script-src / frame-src https://challenges.cloudflare.com（见部署文档）。
import { lang, tr } from '../i18n';
import { forwardRef, useEffect, useImperativeHandle, useRef } from 'react';

type TurnstileApi = {
  render: (el: HTMLElement, opts: Record<string, unknown>) => string;
  reset: (id?: string) => void;
  remove?: (id?: string) => void;
  destroy?: (id?: string) => void;
};
declare global { interface Window { turnstile?: TurnstileApi } }

const scripts: Record<string,[string,string]> = {
  turnstile: ['turnstile','https://challenges.cloudflare.com/turnstile/v0/api.js?render=explicit'],
  recaptcha: ['grecaptcha','https://www.google.com/recaptcha/api.js?render=explicit'],
  hcaptcha: ['hcaptcha','https://js.hcaptcha.com/1/api.js?render=explicit'],
  smartcaptcha: ['smartCaptcha','https://smartcaptcha.cloud.yandex.ru/captcha.js?render=onload'],
};
const loading = new Map<string, Promise<TurnstileApi>>();
function loadScript(provider: string) {
  const pending = loading.get(provider);
  if (pending) return pending;
  const [name,url] = scripts[provider] ?? scripts.turnstile;
  const task = new Promise<TurnstileApi>((resolve,reject)=>{
    const cb = 'lxCaptcha_' + name;
    const globals = window as unknown as Record<string,unknown>;
    const script = document.createElement('script');
    globals[cb] = () => { delete globals[cb]; resolve(globals[name] as TurnstileApi); };
    script.src = url + '&onload=' + cb;
    script.onerror = () => { loading.delete(provider); delete globals[cb]; reject(new Error(tr('人机验证加载失败'))); };
    document.head.appendChild(script);
  });
  loading.set(provider,task);
  return task;
}

export type TurnstileHandle = { reset: () => void };

export const Turnstile = forwardRef<TurnstileHandle, { provider?:string; siteKey: string; onToken: (t: string) => void; onError?: (msg: string) => void }>(
  function Turnstile({ provider: source, siteKey, onToken, onError }, ref) {
    const provider = source || 'turnstile';
    const widget = useRef<TurnstileApi | null>(null);
    const box = useRef<HTMLDivElement>(null);
    const id = useRef<string | null>(null);
    const cb = useRef({ onToken, onError });
    cb.current = { onToken, onError };

    useImperativeHandle(ref, () => ({
      reset: () => { cb.current.onToken(''); if (id.current != null && widget.current) widget.current.reset(id.current); },
    }), []);

    useEffect(() => {
      let dead = false;
      const container = box.current;
      loadScript(provider).then(api => {
        if (dead || !box.current || !api) return;
        widget.current = api;
        const dark = document.documentElement.dataset.theme === 'dark' || (!document.documentElement.dataset.theme && matchMedia('(prefers-color-scheme: dark)').matches);
        id.current = api.render(box.current, {
          sitekey: siteKey, theme: dark ? 'dark' : 'light', language: lang.toLowerCase(),
          callback: (t: string) => cb.current.onToken(t),
          'expired-callback': () => cb.current.onToken(''),
          'error-callback': () => { cb.current.onToken(''); cb.current.onError?.(tr('人机验证加载失败，请刷新页面重试')); },
        });
      }).catch(e => cb.current.onError?.(e instanceof Error ? e.message : tr('人机验证加载失败')));
      return () => { dead = true; if (id.current != null && widget.current) { widget.current.remove?.(id.current); widget.current.destroy?.(id.current); container?.replaceChildren(); } id.current = null; };
    }, [siteKey,provider]);

    return <div ref={box} className="flex justify-center min-h-[65px]" aria-label={tr('人机验证')} />;
  },
);
