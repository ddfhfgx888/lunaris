import { locale, tr } from '../i18n';
import { useEffect, useState } from 'react';
import { ArrowRight, Moon, ShieldCheck, Sun } from 'lucide-react';
import { api, ApiError } from '../lib/api';
import { Button } from './Button';
import { Markdown } from './Markdown';
import type { Theme } from './Sidebar';
import { ThinkingMark } from './ThinkingIndicator';

type SharedMsg = { role: 'user' | 'assistant'; text: string; model?: string; createdAt?: string };
type PublicShare = {
  token: string;
  title: string;
  messages: SharedMsg[];
  redacted: boolean;
  anonymous: boolean;
  authorName?: string;
  viewCount: number;
  createdAt: string;
  expiresAt?: string | null;
  brand?: string;
};

const fmtDate = (iso: string) =>
  new Date(iso).toLocaleDateString(locale, { year: 'numeric', month: 'long', day: 'numeric' });

export function SharedChatPage({
  token,
  brandName,
  logoUrl,
  theme,
  onTheme,
}: {
  token: string;
  brandName: string;
  logoUrl?: string | null;
  theme: Theme;
  onTheme: (t: Theme) => void;
}) {
  const [data, setData] = useState<PublicShare | null>(null);
  const [err, setErr] = useState('');

  useEffect(() => {
    let alive = true;
    setErr('');
    api<PublicShare>(`/shares/${encodeURIComponent(token)}`)
      .then(r => {
        if (!alive) return;
        setData(r);
        document.title = `${r.title} · ${r.brand || brandName}`;
      })
      .catch(e => {
        if (!alive) return;
        setErr(e instanceof ApiError ? e.message : tr('无法加载分享内容'));
      });
    return () => { alive = false; };
  }, [token, brandName]);

  const dark = theme === 'dark' || (theme === 'system' && typeof window !== 'undefined' && window.matchMedia?.('(prefers-color-scheme: dark)').matches);
  const brand = data?.brand || brandName || 'Lunaris';

  return (
    <div className="min-h-full bg-[var(--lx-bg)] text-[var(--lx-text)] flex flex-col">
      <header className="sticky top-0 z-10 border-b border-[var(--lx-border)] bg-[color-mix(in_srgb,var(--lx-bg)_88%,transparent)] backdrop-blur-md">
        <div className="mx-auto max-w-[780px] px-4 h-14 flex items-center justify-between gap-3">
          <a href="/app/" className="inline-flex items-center gap-2 font-semibold text-[15px] tracking-tight text-[var(--lx-text)]">
            {logoUrl && <img src={logoUrl} alt="" className="h-6 w-6 rounded object-contain" />}
            <span>{brand}</span>
          </a>
          <div className="flex items-center gap-2">
            <button
              type="button"
              aria-label={dark ? tr('切换到浅色') : tr('切换到深色')}
              onClick={() => onTheme(dark ? 'light' : 'dark')}
              className="grid place-items-center h-8 w-8 rounded-lg text-[var(--lx-text-2)] hover:bg-[var(--lx-hover)]"
            >
              {dark ? <Sun size={16} /> : <Moon size={16} />}
            </button>
            <Button size="sm" variant="primary" onClick={() => location.assign('/app/')}>{tr('打开 ')}{brand}<ArrowRight size={14} />
            </Button>
          </div>
        </div>
      </header>

      <main className="flex-1 mx-auto w-full max-w-[780px] px-4 py-8 sm:py-10">
        {err ? (
          <div className="py-20 text-center flex flex-col items-center gap-3">
            <div className="text-[16px] font-medium text-[var(--lx-text)]">{err}</div>
            <p className="text-[13.5px] text-[var(--lx-text-3)]">{tr('该分享链接可能已被作者撤销或已超过有效期。')}</p>
            <Button className="mt-2" onClick={() => location.assign('/app/')}>{tr('前往 ')}{brand}</Button>
          </div>
        ) : !data ? (
          <div className="py-24 flex justify-center"><ThinkingMark size={26} /></div>
        ) : (
          <>
            <div className="pb-6 mb-8 border-b border-[var(--lx-border)]">
              <h1 className="text-[24px] sm:text-[28px] font-semibold tracking-tight leading-snug text-[var(--lx-text)]">
                {data.title}
              </h1>
              <div className="mt-3 flex flex-wrap items-center gap-2 text-[12.5px] text-[var(--lx-text-3)]">
                <span>{data.anonymous ? tr('匿名分享') : tr('由 {0} 分享', data.authorName || tr('用户'))}</span>
                <span>·</span>
                <span>{fmtDate(data.createdAt)}</span>
                <span>·</span>
                <span>{data.messages.length}{tr(' 条消息')}</span>
                {data.redacted && (
                  <span className="inline-flex items-center gap-1 px-2 py-0.5 rounded-full bg-[color-mix(in_srgb,var(--lx-success)_13%,transparent)] text-[var(--lx-success)] font-medium">
                    <ShieldCheck size={12} />{tr('已脱敏保护')}</span>
                )}
              </div>
            </div>

            <div className="flex flex-col gap-7">
              {data.messages.map((m, i) => (
                m.role === 'user' ? (
                  <div key={i} className="flex justify-end">
                    <div className="max-w-[86%] px-4 py-2.5 rounded-2xl bg-[var(--lx-bubble)] text-[15.5px] leading-[1.6] whitespace-pre-wrap break-words text-[var(--lx-text)]">
                      {m.text}
                    </div>
                  </div>
                ) : (
                  <div key={i} className="flex flex-col gap-1.5">
                    <Markdown text={m.text} />
                  </div>
                )
              ))}
            </div>

            <footer className="mt-14 pt-6 border-t border-[var(--lx-border)] flex flex-col sm:flex-row sm:items-center justify-between gap-3 text-[12.5px] text-[var(--lx-text-3)]">
              <span>{tr('本页面为只读对话快照，后续对话内容不会同步至此。')}</span>
              <a href="/app/" className="text-[var(--lx-accent)] font-medium hover:underline inline-flex items-center gap-1">{tr('使用 ')}{brand}{tr(' 开启新对话')}<ArrowRight size={13} />
              </a>
            </footer>
          </>
        )}
      </main>
    </div>
  );
}
