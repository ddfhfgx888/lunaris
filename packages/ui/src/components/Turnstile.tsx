// 人机验证小组件：支持 Cloudflare Turnstile、阿里云验证码 2.0、腾讯云天御验证码 TCaptcha、
// Google reCAPTCHA v2、hCaptcha、Yandex SmartCaptcha。
// 令牌一次性：每次提交受保护的请求后调用 reset() 换新令牌。
import { lang, tr } from '../i18n';
import { forwardRef, useEffect, useId, useImperativeHandle, useRef, useState } from 'react';
import { Check, ShieldCheck } from 'lucide-react';

type TurnstileApi = {
  render: (el: HTMLElement, opts: Record<string, unknown>) => string;
  reset: (id?: string) => void;
  remove?: (id?: string) => void;
  destroy?: (id?: string) => void;
};
type TencentCaptchaCtor = new (appId: string, cb: (res: { ret: number; ticket?: string; randstr?: string }) => void) => { show: () => void };
declare global {
  interface Window {
    turnstile?: TurnstileApi;
    TencentCaptcha?: TencentCaptchaCtor;
    AliyunCaptchaConfig?: { region: string; prefix: string };
    initAliyunCaptcha?: (opts: Record<string, unknown>) => void;
  }
}

const scripts: Record<string, [string, string]> = {
  turnstile: ['turnstile', 'https://challenges.cloudflare.com/turnstile/v0/api.js?render=explicit'],
  recaptcha: ['grecaptcha', 'https://www.google.com/recaptcha/api.js?render=explicit'],
  hcaptcha: ['hcaptcha', 'https://js.hcaptcha.com/1/api.js?render=explicit'],
  smartcaptcha: ['smartCaptcha', 'https://smartcaptcha.cloud.yandex.ru/captcha.js?render=onload'],
};
const loading = new Map<string, Promise<TurnstileApi>>();
function loadScript(provider: string) {
  const pending = loading.get(provider);
  if (pending) return pending;
  const [name, url] = scripts[provider] ?? scripts.turnstile;
  const task = new Promise<TurnstileApi>((resolve, reject) => {
    const cb = 'lxCaptcha_' + name;
    const globals = window as unknown as Record<string, unknown>;
    const script = document.createElement('script');
    globals[cb] = () => { delete globals[cb]; resolve(globals[name] as TurnstileApi); };
    script.src = url + '&onload=' + cb;
    script.onerror = () => { loading.delete(provider); delete globals[cb]; reject(new Error(tr('人机验证加载失败'))); };
    document.head.appendChild(script);
  });
  loading.set(provider, task);
  return task;
}

const rawScriptCache = new Map<string, Promise<void>>();
function loadRawScript(url: string) {
  const existing = rawScriptCache.get(url);
  if (existing) return existing;
  const p = new Promise<void>((resolve, reject) => {
    const s = document.createElement('script');
    s.src = url;
    s.async = true;
    s.onload = () => resolve();
    s.onerror = () => { rawScriptCache.delete(url); reject(new Error(tr('人机验证加载失败'))); };
    document.head.appendChild(s);
  });
  rawScriptCache.set(url, p);
  return p;
}

export type TurnstileHandle = { reset: () => void };

export const Turnstile = forwardRef<TurnstileHandle, { provider?: string; siteKey: string; onToken: (t: string) => void; onError?: (msg: string) => void }>(
  function Turnstile({ provider: source, siteKey, onToken, onError }, ref) {
    const provider = source || 'turnstile';
    const widget = useRef<TurnstileApi | null>(null);
    const box = useRef<HTMLDivElement>(null);
    const id = useRef<string | null>(null);
    const cb = useRef({ onToken, onError });
    cb.current = { onToken, onError };
    const [verified, setVerified] = useState(false);
    const [busy, setBusy] = useState(false);
    const uid = useId().replace(/:/g, '');
    const btnId = `lx-cap-btn-${uid}`;
    const elId = `lx-cap-el-${uid}`;

    useImperativeHandle(ref, () => ({
      reset: () => {
        setVerified(false);
        cb.current.onToken('');
        if (id.current != null && widget.current) widget.current.reset(id.current);
      },
    }), []);

    // 标准 iframe 验证服务（Turnstile / reCAPTCHA / hCaptcha / SmartCaptcha）
    useEffect(() => {
      if (provider === 'aliyun' || provider === 'tencent') return;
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
    }, [siteKey, provider]);

    // 阿里云验证码 2.0 弹出模式初始化
    useEffect(() => {
      if (provider !== 'aliyun') return;
      let dead = false;
      const idx = siteKey.indexOf(':');
      const prefix = idx >= 0 ? siteKey.slice(0, idx).trim() : '';
      const sceneId = idx >= 0 ? siteKey.slice(idx + 1).trim() : siteKey.trim();
      window.AliyunCaptchaConfig = { region: 'cn', prefix };
      loadRawScript('https://o.alicdn.com/captcha-frontend/aliyunCaptcha/AliyunCaptcha.js').then(() => {
        if (dead || !window.initAliyunCaptcha) return;
        window.initAliyunCaptcha({
          SceneId: sceneId,
          mode: 'popup',
          element: '#' + elId,
          button: '#' + btnId,
          captchaVerifyCallback: (param: string) => {
            setVerified(true);
            cb.current.onToken(param);
            return { captchaResult: true, bizResult: true };
          },
          onBizResultCallback: () => {},
        });
      }).catch(e => cb.current.onError?.(e instanceof Error ? e.message : tr('人机验证加载失败')));
      return () => { dead = true; };
    }, [provider, siteKey, btnId, elId]);

    async function runTencent() {
      setBusy(true);
      try {
        await loadRawScript('https://turing.captcha.qcloud.com/TCaptcha.js');
        if (!window.TencentCaptcha) throw new Error(tr('人机验证加载失败'));
        const cap = new window.TencentCaptcha(siteKey.trim(), res => {
          if (res && res.ret === 0 && res.ticket) {
            setVerified(true);
            cb.current.onToken(JSON.stringify({ ticket: res.ticket, randstr: res.randstr || '' }));
          } else {
            setVerified(false);
            cb.current.onToken('');
          }
        });
        cap.show();
      } catch (e) {
        cb.current.onError?.(e instanceof Error ? e.message : tr('人机验证加载失败'));
      } finally {
        setBusy(false);
      }
    }

    if (provider === 'aliyun' || provider === 'tencent') {
      return (
        <div className="flex flex-col items-center gap-1.5" aria-label={tr('人机验证')}>
          <div id={elId} />
          <button
            id={btnId}
            type="button"
            disabled={busy}
            onClick={provider === 'tencent' ? () => void runTencent() : undefined}
            className={`w-full h-11 rounded-xl border px-4 text-sm font-medium inline-flex items-center justify-center gap-2 transition-colors ${
              verified
                ? 'border-emerald-500/40 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300'
                : 'border-[var(--lx-border-strong)] bg-[var(--lx-surface)] text-[var(--lx-text)] hover:bg-[var(--lx-hover)]'
            }`}
          >
            {verified ? <Check size={16} /> : <ShieldCheck size={16} />}
            {verified
              ? tr('已完成安全验证')
              : provider === 'aliyun'
                ? tr('点击完成阿里云安全验证')
                : tr('点击完成腾讯云安全验证')}
          </button>
        </div>
      );
    }

    return <div ref={box} className="flex justify-center min-h-[65px]" aria-label={tr('人机验证')} />;
  },
);
