// 富内容公告（Web / Desktop 共用）：顶部克制横幅 + 富内容弹窗（支持 Markdown、配图、亮点指标卡、可一键切换的模型特惠卡、快捷行动按钮）。
import { locale, tr } from '../i18n';
import { safeHttpUrl } from '../lib/safeUrl';
import { useEffect, useState } from 'react';
import { AlertTriangle, ArrowRight, Bell, Cpu, ExternalLink, Info, Tag, X } from 'lucide-react';
import { api, getHost, hostPlatform } from '../lib/api';
import { Button } from './Button';
import { Markdown } from './Markdown';
import { Modal, cx } from './ui';

export type AnnouncementBlockItem = {
  label?: string;
  value?: string;
  slug?: string;
  badge?: string;
  note?: string;
};

export type AnnouncementBlock = {
  type: 'markdown' | 'image' | 'highlights' | 'models' | 'action';
  text?: string;
  url?: string;
  caption?: string;
  label?: string;
  actionType?: 'select_model' | 'open_url' | 'open_settings';
  target?: string;
  items?: AnnouncementBlockItem[];
};

export type Announcement = {
  id: string;
  title: string;
  summary: string;
  kind: 'promo' | 'notice' | 'update' | 'maintenance';
  displayMode: 'banner' | 'modal' | 'both';
  blocks: AnnouncementBlock[];
  platforms?: string[];
  pinned?: boolean;
  dismissible?: boolean;
  startsAt?: string | null;
  endsAt?: string | null;
  updatedAt?: string;
};

const KIND_META: Record<Announcement['kind'], { label: string; icon: typeof Tag; pillCls: string; barCls: string }> = {
  promo: {
    label: tr('限时特惠'),
    icon: Tag,
    pillCls: 'bg-[color-mix(in_srgb,var(--lx-accent)_14%,transparent)] text-[var(--lx-accent)] border-[color-mix(in_srgb,var(--lx-accent)_26%,transparent)]',
    barCls: 'bg-[color-mix(in_srgb,var(--lx-accent)_7%,var(--lx-surface))] border-[color-mix(in_srgb,var(--lx-accent)_22%,var(--lx-border))]',
  },
  update: {
    label: tr('更新动态'),
    icon: Bell,
    pillCls: 'bg-[var(--lx-surface)] text-[var(--lx-text)] border-[var(--lx-border)]',
    barCls: 'bg-[var(--lx-card)] border-[var(--lx-border)]',
  },
  notice: {
    label: tr('平台公告'),
    icon: Info,
    pillCls: 'bg-[var(--lx-surface)] text-[var(--lx-text-2)] border-[var(--lx-border)]',
    barCls: 'bg-[var(--lx-card)] border-[var(--lx-border)]',
  },
  maintenance: {
    label: tr('维护提醒'),
    icon: AlertTriangle,
    pillCls: 'bg-[color-mix(in_srgb,var(--lx-warning)_14%,transparent)] text-[var(--lx-warning)] border-[color-mix(in_srgb,var(--lx-warning)_28%,transparent)]',
    barCls: 'bg-[color-mix(in_srgb,var(--lx-warning)_8%,var(--lx-surface))] border-[color-mix(in_srgb,var(--lx-warning)_26%,var(--lx-border))]',
  },
};

export function AnnouncementRichBody({
  ann,
  onSelectModel,
  onOpenSettings,
  onDone,
}: {
  ann: Announcement;
  onSelectModel?: (slug: string) => void;
  onOpenSettings?: (tab: string) => void;
  onDone?: () => void;
}) {
  const meta = KIND_META[ann.kind] ?? KIND_META.notice;
  const Icon = meta.icon;
  const runAction = (type?: string, target?: string) => {
    if (!target) return;
    if (type === 'select_model') {
      onSelectModel?.(target);
      onDone?.();
    } else if (type === 'open_settings') {
      onOpenSettings?.(target);
      onDone?.();
    } else if (type === 'open_url') {
      const safe = safeHttpUrl(target);
      if (safe) getHost().openExternal(safe);
    }
  };

  return (
    <div className="flex flex-col gap-4">
      <div className="flex items-center gap-2 flex-wrap">
        <span className={cx('inline-flex items-center gap-1 px-2 py-0.5 rounded-md border text-[11.5px] font-medium', meta.pillCls)}>
          <Icon size={12} />{meta.label}
        </span>
        {ann.endsAt && (
          <span className="text-[12px] text-[var(--lx-text-3)]">{tr('截止 ')}{new Date(ann.endsAt).toLocaleString(locale, { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit', hour12: false })}
          </span>
        )}
      </div>

      {ann.summary && (
        <p className="text-[14px] text-[var(--lx-text-2)] leading-relaxed m-0">{ann.summary}</p>
      )}

      {(ann.blocks ?? []).map((b, idx) => {
        if (b.type === 'image' && b.url) {
          return (
            <figure key={idx} className="m-0 flex flex-col gap-1.5">
              <img src={b.url} alt={b.caption || ann.title} className="w-full max-h-[260px] object-cover rounded-xl border border-[var(--lx-border)]" />
              {b.caption && <figcaption className="text-[12px] text-[var(--lx-text-3)] text-center">{b.caption}</figcaption>}
            </figure>
          );
        }
        if (b.type === 'highlights' && b.items?.length) {
          return (
            <div key={idx} className="grid gap-2.5 grid-cols-2 sm:grid-cols-3">
              {b.items.map((it, i) => (
                <div key={i} className="rounded-xl border border-[var(--lx-border)] bg-[var(--lx-card)] px-3.5 py-2.5">
                  <div className="text-[11.5px] text-[var(--lx-text-3)]">{it.label}</div>
                  <div className="text-[17px] font-semibold text-[var(--lx-text)] mt-0.5 tabular-nums">{it.value}</div>
                </div>
              ))}
            </div>
          );
        }
        if (b.type === 'markdown' && b.text) {
          return (
            <div key={idx} className="text-[14px] leading-relaxed text-[var(--lx-text)]">
              <Markdown text={b.text} autoImages />
            </div>
          );
        }
        if (b.type === 'models' && b.items?.length) {
          return (
            <div key={idx} className="grid gap-2.5 sm:grid-cols-2">
              {b.items.map((m, i) => (
                <button
                  key={i}
                  type="button"
                  onClick={() => m.slug && runAction('select_model', m.slug)}
                  disabled={!m.slug || !onSelectModel}
                  className={cx(
                    'group text-left rounded-xl border border-[var(--lx-border)] bg-[var(--lx-card)] p-3 flex items-start gap-2.5',
                    'hover:border-[color-mix(in_srgb,var(--lx-accent)_40%,var(--lx-border))] hover:bg-[var(--lx-hover)] transition-[border-color,background-color,transform] duration-150 active:scale-[0.985]',
                    'disabled:opacity-70 disabled:pointer-events-none',
                  )}
                >
                  <span className="grid place-items-center h-8 w-8 shrink-0 rounded-lg bg-[color-mix(in_srgb,var(--lx-accent)_12%,transparent)] text-[var(--lx-accent)]">
                    <Cpu size={15} />
                  </span>
                  <span className="flex-1 min-w-0">
                    <span className="flex items-center gap-1.5 flex-wrap">
                      <span className="text-[13.5px] font-medium text-[var(--lx-text)] truncate">{m.label || m.slug}</span>
                      {m.badge && (
                        <span className="px-1.5 py-0.5 rounded text-[10.5px] font-medium bg-[color-mix(in_srgb,var(--lx-accent)_14%,transparent)] text-[var(--lx-accent)]">
                          {m.badge}
                        </span>
                      )}
                    </span>
                    {m.note && <span className="block text-[12px] text-[var(--lx-text-2)] mt-0.5 line-clamp-2">{m.note}</span>}
                  </span>
                  {m.slug && onSelectModel && (
                    <ArrowRight size={14} className="shrink-0 mt-1 text-[var(--lx-text-3)] group-hover:text-[var(--lx-accent)] group-hover:translate-x-0.5 transition-[color,transform]" />
                  )}
                </button>
              ))}
            </div>
          );
        }
        if (b.type === 'action' && b.label && b.target) {
          return (
            <div key={idx} className="flex flex-wrap gap-2">
              <Button variant="primary" size="sm" onClick={() => runAction(b.actionType, b.target)}>
                {b.label}
                {b.actionType === 'open_url' ? <ExternalLink size={13} /> : <ArrowRight size={13} />}
              </Button>
            </div>
          );
        }
        return null;
      })}
    </div>
  );
}

/** 对话页顶部的公告横幅 + 自动/手动富内容弹窗 */
export function AnnouncementHost({
  onSelectModel,
  onOpenSettings,
}: {
  onSelectModel: (slug: string) => void;
  onOpenSettings: (tab: string) => void;
}) {
  const [list, setList] = useState<Announcement[]>([]);
  const [detail, setDetail] = useState<Announcement | null>(null);
  const [seenModalIds, setSeenModalIds] = useState<string[]>([]);

  useEffect(() => {
    const plat = hostPlatform();
    api<{ data: Announcement[] }>(`/announcements?platform=${encodeURIComponent(plat)}`)
      .then(r => {
        const items = r.data ?? [];
        setList(items);
        // 首次出现 modal / both 公告时，按本会话记一次自动弹出
        const auto = items.find(a => a.displayMode === 'modal' || a.displayMode === 'both');
        if (auto) {
          const key = `lx_ann_seen_${auto.id}_${auto.updatedAt ?? ''}`;
          let already = false;
          try { already = sessionStorage.getItem(key) === '1'; } catch { /* ignore */ }
          if (!already) {
            try { sessionStorage.setItem(key, '1'); } catch { /* ignore */ }
            setDetail(auto);
            setSeenModalIds(s => [...s, auto.id]);
          }
        }
      })
      .catch(() => {});
  }, []);

  const dismiss = async (a: Announcement) => {
    setList(prev => prev.filter(x => x.id !== a.id));
    if (detail?.id === a.id) setDetail(null);
    await api(`/announcements/${a.id}/dismiss`, 'POST').catch(() => {});
  };

  const banner = list.find(a => a.displayMode === 'banner' || a.displayMode === 'both') ?? (!detail && list.find(a => !seenModalIds.includes(a.id)));
  const meta = banner ? (KIND_META[banner.kind] ?? KIND_META.notice) : null;
  const BannerIcon = meta?.icon ?? Tag;

  return (
    <>
      {banner && meta && (
        <div className="px-3 pt-2 shrink-0">
          <div className={cx(
            'mx-auto max-w-[760px] rounded-xl border px-3 py-2 flex items-center gap-2.5 text-[13px]',
            meta.barCls,
          )}>
            <span className={cx('inline-flex items-center gap-1 px-1.5 py-0.5 rounded-md border text-[11px] font-medium shrink-0', meta.pillCls)}>
              <BannerIcon size={11} />{meta.label}
            </span>
            <button
              type="button"
              onClick={() => setDetail(banner)}
              className="flex-1 min-w-0 text-left flex items-center gap-2 group"
            >
              <span className="font-medium text-[var(--lx-text)] truncate">{banner.title}</span>
              {banner.summary && <span className="hidden sm:inline text-[var(--lx-text-2)] truncate">{banner.summary}</span>}
            </button>
            <button
              type="button"
              onClick={() => setDetail(banner)}
              className="shrink-0 inline-flex items-center gap-0.5 text-[12px] font-medium text-[var(--lx-accent)] hover:underline underline-offset-4 px-1"
            >{tr('查看详情')}<ArrowRight size={12} />
            </button>
            {banner.dismissible !== false && (
              <button
                type="button"
                aria-label={tr('关闭公告')}
                onClick={() => void dismiss(banner)}
                className="shrink-0 grid place-items-center h-6 w-6 rounded-md text-[var(--lx-text-3)] hover:text-[var(--lx-text)] hover:bg-[var(--lx-hover)] transition-colors"
              >
                <X size={14} />
              </button>
            )}
          </div>
        </div>
      )}

      {detail && (
        <Modal title={detail.title} onClose={() => setDetail(null)} wide>
          <AnnouncementRichBody
            ann={detail}
            onSelectModel={onSelectModel}
            onOpenSettings={onOpenSettings}
            onDone={() => setDetail(null)}
          />
          <div className="flex items-center justify-end gap-2 mt-5 pt-3 border-t border-[var(--lx-border)]">
            {detail.dismissible !== false && (
              <Button size="sm" onClick={() => void dismiss(detail)}>{tr('不再提示')}</Button>
            )}
            <Button size="sm" variant="primary" onClick={() => setDetail(null)}>{tr('我知道了')}</Button>
          </div>
        </Modal>
      )}
    </>
  );
}
