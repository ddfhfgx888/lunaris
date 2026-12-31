import { tr } from '../i18n';
import { useEffect, useRef, useState } from 'react';
import { motion } from 'motion/react';
import { Check, ChevronLeft, ChevronRight, Copy, Download, Globe, Share2, X } from 'lucide-react';
import { previewDoc, type Artifact } from '../lib/artifacts';
import { PublishSiteModal } from './HostedSites';
import { Markdown } from './Markdown';
import { SandboxFrame } from './SandboxFrame';
import { useCopied } from '../lib/copy';
import { EASE_DRAWER, useEscapeLayer, useMediaQuery, useReducedMotion } from '../lib/overlay';
import { IconButton, cx } from './ui';

// 右侧 Artifacts 面板：同一 identifier 的多次输出就是版本；桌面端支持拖拽左缘平滑调宽。
export function ArtifactPanel({ versions, chatId, onClose, onShare }: { versions: Artifact[]; chatId?: string; onClose: () => void; onShare?: (identifier: string) => void }) {
  const [idx, setIdx] = useState(versions.length - 1);
  const [tab, setTab] = useState<'preview' | 'code'>('preview');
  const [widthPx, setWidthPx] = useState<number | null>(null);
  const [resizing, setResizing] = useState(false);
  const [publishing, setPublishing] = useState(false);
  const asideRef = useRef<HTMLElement>(null);
  const { done: copied, copy: copyArt } = useCopied();
  const isDesktop = useMediaQuery('(min-width: 768px)');
  const reduced = useReducedMotion();

  useEscapeLayer(true, onClose);
  useEffect(() => { setIdx(versions.length - 1); }, [versions.length, versions[0]?.identifier]);

  const a = versions[Math.min(idx, versions.length - 1)];
  if (!a) return null;
  const doc = previewDoc(a);
  const canPreview = doc !== null || a.type === 'markdown';

  const copy = () => copyArt(a.content);
  function download() {
    const ext = a.type === 'html' ? 'html' : a.type === 'svg' ? 'svg' : a.type === 'markdown' ? 'md' : 'txt';
    const url = URL.createObjectURL(new Blob([a.content], { type: 'text/plain;charset=utf-8' }));
    const el = document.createElement('a');
    el.href = url;
    el.download = `${a.identifier}.${ext}`;
    el.click();
    window.setTimeout(() => URL.revokeObjectURL(url), 1000);
  }

  function startResize(e: React.PointerEvent<HTMLDivElement>) {
    if (!isDesktop) return;
    e.preventDefault();
    const handle = e.currentTarget;
    handle.setPointerCapture(e.pointerId);
    const startX = e.clientX;
    const startW = asideRef.current?.getBoundingClientRect().width ?? Math.min(window.innerWidth * 0.48, 760);
    setResizing(true);
    const onMove = (ev: PointerEvent) => {
      const next = Math.max(340, Math.min(window.innerWidth * 0.72, startW + (startX - ev.clientX)));
      if (asideRef.current) asideRef.current.style.width = `${next}px`;
    };
    const onUp = (ev: PointerEvent) => {
      handle.releasePointerCapture(ev.pointerId);
      handle.removeEventListener('pointermove', onMove);
      handle.removeEventListener('pointerup', onUp);
      handle.removeEventListener('pointercancel', onUp);
      setResizing(false);
      if (asideRef.current) setWidthPx(asideRef.current.getBoundingClientRect().width);
    };
    handle.addEventListener('pointermove', onMove);
    handle.addEventListener('pointerup', onUp);
    handle.addEventListener('pointercancel', onUp);
  }

  return (
    <motion.aside
      ref={asideRef}
      initial={reduced ? { opacity: 0 } : { opacity: 0, x: 24 }}
      animate={reduced ? { opacity: 1 } : { opacity: 1, x: 0 }}
      exit={reduced ? { opacity: 0 } : { opacity: 0, x: 24 }}
      transition={{ duration: reduced ? 0.12 : 0.24, ease: EASE_DRAWER }}
      className="@container fixed inset-0 z-30 md:relative md:inset-auto md:z-auto md:w-[min(48%,760px)] shrink-0 flex flex-col bg-[var(--lx-surface)] border-l border-[var(--lx-border)] lx-safe-top lx-safe-bottom"
      style={isDesktop && widthPx ? { width: `${widthPx}px` } : undefined}
      aria-label="Artifact"
    >
      {/* 桌面端左缘拖拽调宽手柄 */}
      <div
        role="separator"
        aria-orientation="vertical"
        aria-label={tr('拖动调整面板宽度')}
        onPointerDown={startResize}
        className={cx(
          'max-md:hidden absolute inset-y-0 -left-1.5 w-3 cursor-col-resize z-10 group flex items-center justify-center touch-none',
        )}
      >
        <span className={cx(
          'w-0.5 h-10 rounded-full transition-[background-color,height] duration-150 ease-[var(--lx-ease-out)]',
          resizing ? 'bg-[var(--lx-accent)] h-16' : 'bg-transparent group-hover:bg-[var(--lx-border-strong)]',
        )} />
      </div>

      {/* 面板窄（手机、平板）时一行放不下：标题、版本、关闭在第一行，其余在第二行 */}
      <div className="flex items-center gap-1 px-3 h-12 @max-md:h-auto @max-md:py-1 @max-md:flex-wrap shrink-0 border-b border-[var(--lx-border)]">
        <div className="min-w-0 flex-1 px-1 font-medium truncate">{a.title}</div>
        {versions.length > 1 && (
          <span className="inline-flex items-center text-xs text-[var(--lx-text-2)] lx-num">
            <IconButton label={tr('上一版本')} className="!h-7 !w-7" disabled={idx === 0} onClick={() => setIdx(idx - 1)}><ChevronLeft size={16} /></IconButton>
            v{idx + 1}/{versions.length}
            <IconButton label={tr('下一版本')} className="!h-7 !w-7" disabled={idx === versions.length - 1} onClick={() => setIdx(idx + 1)}><ChevronRight size={16} /></IconButton>
          </span>
        )}
        <div className="hidden @max-md:block basis-full h-0 order-1" aria-hidden />
        {canPreview && (
          <div className="inline-flex p-0.5 text-sm rounded-lg bg-[var(--lx-hover)] @max-md:order-2 @max-md:mr-auto" role="tablist">
            {(['preview', 'code'] as const).map(t => (
              <button
                key={t}
                type="button"
                role="tab"
                aria-selected={tab === t}
                onClick={() => setTab(t)}
                className={cx(
                  'px-3 h-7 rounded-md transition-[background-color,color,box-shadow] duration-150 ease-[var(--lx-ease-out)]',
                  tab === t ? 'bg-[var(--lx-surface)] text-[var(--lx-text)] shadow-sm' : 'text-[var(--lx-text-2)] hover:text-[var(--lx-text)]',
                )}
              >
                {t === 'preview' ? tr('预览') : tr('代码')}
              </button>
            ))}
          </div>
        )}
        <IconButton label={copied ? tr('已复制') : tr('复制')} className="@max-md:order-2" onClick={copy}>
          {copied ? <Check size={16} className="text-[var(--lx-success)]" /> : <Copy size={16} />}
        </IconButton>
        {canPreview && (
          <IconButton label={tr('发布为托管站点')} className="@max-md:order-2" onClick={() => setPublishing(true)}>
            <Globe size={16} />
          </IconButton>
        )}
        {onShare && <IconButton label={tr('分享给同事')} className="@max-md:order-2" onClick={() => onShare(a.identifier)}><Share2 size={16} /></IconButton>}
        <IconButton label={tr('下载')} className="@max-md:order-2" onClick={download}><Download size={16} /></IconButton>
        <IconButton label={tr('关闭面板')} onClick={onClose}><X size={18} /></IconButton>
      </div>
      <div className={cx('flex-1 min-h-0 overflow-auto overscroll-contain', resizing && 'pointer-events-none select-none')}>
        {canPreview && tab === 'preview' ? (
          doc !== null ? (
            <SandboxFrame title={a.title} sandbox="allow-scripts allow-forms" doc={doc} className="w-full h-full bg-white border-0" />
          ) : (
            <div className="p-6"><Markdown text={a.content} /></div>
          )
        ) : (
          <pre className="p-5 text-sm font-mono whitespace-pre-wrap break-words">{a.content}</pre>
        )}
      </div>
      {publishing && (
        <PublishSiteModal
          initial={{ chatId, artifactIdentifier: a.identifier, title: a.title, runtime: a.type, content: a.content }}
          onClose={() => setPublishing(false)}
          onSaved={site => { window.open(site.url, '_blank', 'noopener,noreferrer'); }}
        />
      )}
    </motion.aside>
  );
}
