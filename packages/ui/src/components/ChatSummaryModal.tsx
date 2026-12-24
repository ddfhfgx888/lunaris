import { locale, tr } from '../i18n';
import { useCallback, useEffect, useState } from 'react';
import { Check, CheckCircle2, Copy, ListChecks, RefreshCw, Tag } from 'lucide-react';
import { api, ApiError } from '../lib/api';
import { copyText } from '../lib/copy';
import { Button } from './Button';
import { ThinkingIndicator } from './ThinkingIndicator';
import { Modal } from './ui';

export type ChatSummaryResp = {
  exists: boolean;
  chatId: string;
  overview?: string;
  keyPoints?: string[];
  decisions?: string[];
  actionItems?: string[];
  topics?: string[];
  messageCount?: number;
  currentMessageCount?: number;
  model?: string;
  updatedAt?: string;
  stale?: boolean;
};

function summaryToMarkdown(title: string, s: ChatSummaryResp): string {
  const lines: string[] = [`# ${title || tr('对话概要')}`];
  if (s.overview) lines.push('', s.overview);
  if (s.topics && s.topics.length > 0) lines.push('', tr('**主题**：{0}', s.topics.join(' · ')));
  if (s.keyPoints && s.keyPoints.length > 0) {
    lines.push('', tr('## 关键要点'), ...s.keyPoints.map(p => `- ${p}`));
  }
  if (s.decisions && s.decisions.length > 0) {
    lines.push('', tr('## 结论与决定'), ...s.decisions.map(d => `- ${d}`));
  }
  if (s.actionItems && s.actionItems.length > 0) {
    lines.push('', tr('## 后续行动项'), ...s.actionItems.map(a => `- [ ] ${a}`));
  }
  return lines.join('\n');
}

const fmtWhen = (iso?: string) =>
  iso ? new Date(iso).toLocaleString(locale, { month: 'numeric', day: 'numeric', hour: '2-digit', minute: '2-digit', hour12: false }) : '';

export function ChatSummaryModal({
  chatId,
  chatTitle,
  onClose,
}: {
  chatId: string;
  chatTitle: string;
  onClose: () => void;
}) {
  const [data, setData] = useState<ChatSummaryResp | null>(null);
  const [loading, setLoading] = useState(true);
  const [generating, setGenerating] = useState(false);
  const [err, setErr] = useState('');
  const [copied, setCopied] = useState(false);

  const generate = useCallback(async () => {
    setGenerating(true);
    setErr('');
    try {
      const r = await api<ChatSummaryResp>(`/chats/${chatId}/summary`, 'POST', {});
      setData(r);
    } catch (e) {
      setErr(e instanceof ApiError ? e.message : tr('生成对话概要失败'));
    } finally {
      setGenerating(false);
      setLoading(false);
    }
  }, [chatId]);

  useEffect(() => {
    let alive = true;
    setLoading(true);
    setErr('');
    api<ChatSummaryResp>(`/chats/${chatId}/summary`)
      .then(r => {
        if (!alive) return;
        if (r.exists) {
          setData(r);
          setLoading(false);
        } else {
          void generate();
        }
      })
      .catch(e => {
        if (!alive) return;
        setErr(e instanceof ApiError ? e.message : tr('读取概要失败'));
        setLoading(false);
      });
    return () => { alive = false; };
  }, [chatId, generate]);

  const busy = loading || generating;
  const hasContent = !!(data?.exists && (data.overview || (data.keyPoints && data.keyPoints.length > 0)));

  return (
    <Modal title={tr('对话概要')} onClose={onClose} wide>
      {busy && !hasContent ? (
        <div className="py-12 flex flex-col items-center justify-center gap-2 text-center">
          <ThinkingIndicator label={tr('正在提炼对话概要…')} size={22} />
        </div>
      ) : (
        <div className="flex flex-col gap-4 max-h-[65vh] overflow-y-auto pr-0.5 lx-scroll">
          {err && <div className="px-3 py-2.5 rounded-xl bg-[color-mix(in_srgb,var(--lx-danger)_10%,transparent)] text-[13px] text-[var(--lx-danger)]" role="alert">{err}</div>}
          {data?.stale && !generating && (
            <div className="flex items-center justify-between gap-2 px-3 py-2 rounded-xl border border-[color-mix(in_srgb,var(--lx-accent)_30%,transparent)] bg-[color-mix(in_srgb,var(--lx-accent)_8%,transparent)] text-[12.5px]">
              <span className="text-[var(--lx-text-2)]">{tr('对话已有新消息，概要可能已过时')}</span>
              <button type="button" onClick={generate} className="text-[var(--lx-accent)] font-medium hover:underline shrink-0">{tr('立即更新')}</button>
            </div>
          )}
          {generating && hasContent && (
            <div className="py-1"><ThinkingIndicator label={tr('正在更新对话概要…')} size={16} /></div>
          )}
          {hasContent && data && (
            <>
              {data.overview && (
                <div className="p-4 rounded-xl border border-[var(--lx-border)] bg-[var(--lx-card)] text-[14.5px] leading-[1.65] text-[var(--lx-text)]">
                  {data.overview}
                </div>
              )}
              {data.topics && data.topics.length > 0 && (
                <div className="flex flex-wrap items-center gap-1.5">
                  <Tag size={13} className="text-[var(--lx-text-3)] mr-0.5" />
                  {data.topics.map((t, i) => (
                    <span key={i} className="px-2.5 py-0.5 rounded-full text-[12px] border border-[var(--lx-border)] bg-[var(--lx-surface)] text-[var(--lx-text-2)]">
                      {t}
                    </span>
                  ))}
                </div>
              )}
              {data.keyPoints && data.keyPoints.length > 0 && (
                <section className="flex flex-col gap-2">
                  <h3 className="text-[12.5px] font-semibold text-[var(--lx-text-2)] tracking-wide">{tr('关键要点')}</h3>
                  <ul className="flex flex-col gap-1.5">
                    {data.keyPoints.map((pt, i) => (
                      <li key={i} className="flex items-start gap-2.5 text-[14px] leading-relaxed text-[var(--lx-text)]">
                        <span className="mt-[2px] grid place-items-center h-5 w-5 rounded-full bg-[var(--lx-hover)] text-[11px] font-medium text-[var(--lx-text-2)] shrink-0">{i + 1}</span>
                        <span className="min-w-0 flex-1">{pt}</span>
                      </li>
                    ))}
                  </ul>
                </section>
              )}
              {data.decisions && data.decisions.length > 0 && (
                <section className="flex flex-col gap-2">
                  <h3 className="text-[12.5px] font-semibold text-[var(--lx-text-2)] tracking-wide flex items-center gap-1.5">
                    <CheckCircle2 size={14} className="text-[var(--lx-accent)]" />{tr('结论与决定')}</h3>
                  <ul className="flex flex-col gap-1.5 pl-1">
                    {data.decisions.map((d, i) => (
                      <li key={i} className="text-[14px] leading-relaxed text-[var(--lx-text)] flex items-start gap-2">
                        <span className="text-[var(--lx-accent)] shrink-0">·</span>
                        <span>{d}</span>
                      </li>
                    ))}
                  </ul>
                </section>
              )}
              {data.actionItems && data.actionItems.length > 0 && (
                <section className="flex flex-col gap-2">
                  <h3 className="text-[12.5px] font-semibold text-[var(--lx-text-2)] tracking-wide flex items-center gap-1.5">
                    <ListChecks size={14} className="text-[var(--lx-text-2)]" />{tr('后续行动项')}</h3>
                  <ul className="flex flex-col gap-1.5 pl-1">
                    {data.actionItems.map((a, i) => (
                      <li key={i} className="text-[14px] leading-relaxed text-[var(--lx-text)] flex items-start gap-2">
                        <span className="mt-1.5 h-1.5 w-1.5 rounded-full bg-[var(--lx-text-3)] shrink-0" />
                        <span>{a}</span>
                      </li>
                    ))}
                  </ul>
                </section>
              )}
              <div className="text-[11.5px] text-[var(--lx-text-3)] pt-1 border-t border-[var(--lx-border)]">{tr('基于 ')}{data.messageCount ?? 0}{tr(' 条消息')}{data.model ? ` · ${data.model}` : ''}{data.updatedAt ? tr(' · 更新于 {0}', fmtWhen(data.updatedAt)) : ''}
              </div>
            </>
          )}
        </div>
      )}
      <div className="flex items-center gap-2 mt-4 pt-3 border-t border-[var(--lx-border)]">
        <Button disabled={busy} onClick={generate}>
          <RefreshCw size={14} className={generating ? 'animate-spin' : ''} />
          {generating ? tr('更新中…') : tr('刷新')}
        </Button>
        <span className="flex-1" />
        {hasContent && data && (
          <Button variant="primary" onClick={async () => {
            await copyText(summaryToMarkdown(chatTitle, data));
            setCopied(true);
            setTimeout(() => setCopied(false), 1800);
          }}>
            {copied ? <Check size={15} /> : <Copy size={15} />}
            {copied ? tr('已复制') : tr('复制概要')}
          </Button>
        )}
      </div>
    </Modal>
  );
}
