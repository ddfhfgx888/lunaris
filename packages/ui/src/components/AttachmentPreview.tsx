// 富媒体附件预览卡片（对齐 ChatGPT 样式：图片显示方形缩略图，文档/Word/Excel/PPT/PDF/代码/压缩包/安装包等显示「顶部类型预览区 + 底部专属彩色图标与文件名」）。
import { useEffect, useState } from 'react';
import { X } from 'lucide-react';
import { apiRaw } from '../lib/api';
import type { FileRef } from '../lib/tree';
import { tr } from '../i18n';

export type AttachmentKind =
  | 'image'
  | 'word'
  | 'excel'
  | 'ppt'
  | 'pdf'
  | 'text'
  | 'code'
  | 'archive'
  | 'audio'
  | 'video'
  | 'app'
  | 'generic';

export interface FileTypeVisual {
  kind: AttachmentKind;
  color: string;
  tint: string;
  badge: string;
  ext: string;
}

const WORD_EXT = new Set(['doc', 'docx', 'rtf', 'odt', 'wps']);
const EXCEL_EXT = new Set(['xls', 'xlsx', 'csv', 'tsv', 'ods', 'et']);
const PPT_EXT = new Set(['ppt', 'pptx', 'key', 'odp', 'dps']);
const TEXT_EXT = new Set(['txt', 'md', 'markdown', 'log', 'ini', 'cfg', 'env']);
const CODE_EXT = new Set([
  'js', 'mjs', 'cjs', 'ts', 'tsx', 'jsx', 'py', 'go', 'java', 'kt', 'kts',
  'rs', 'c', 'h', 'cc', 'cpp', 'hpp', 'cs', 'php', 'rb', 'swift', 'scala',
  'sh', 'bash', 'zsh', 'ps1', 'bat', 'sql', 'html', 'htm', 'css', 'scss',
  'less', 'xml', 'json', 'yaml', 'yml', 'toml', 'vue', 'svelte', 'dart',
]);
const ARCHIVE_EXT = new Set(['zip', 'rar', '7z', 'tar', 'gz', 'tgz', 'bz2', 'xz', 'zst']);
const AUDIO_EXT = new Set(['mp3', 'wav', 'm4a', 'aac', 'flac', 'ogg', 'opus', 'wma']);
const VIDEO_EXT = new Set(['mp4', 'mov', 'webm', 'mkv', 'avi', 'wmv', 'm4v', 'flv']);
const APP_EXT = new Set(['exe', 'msi', 'dmg', 'pkg', 'apk', 'aab', 'deb', 'rpm', 'appimage', 'iso']);
const IMAGE_EXT = new Set(['png', 'jpg', 'jpeg', 'gif', 'webp', 'bmp', 'avif', 'heic', 'heif', 'ico']);

export function fileExt(name: string): string {
  const clean = (name || '').trim();
  const dot = clean.lastIndexOf('.');
  if (dot <= 0 || dot === clean.length - 1) return '';
  return clean.slice(dot + 1).toLowerCase();
}

export function classifyAttachment(name: string, mime = ''): FileTypeVisual {
  const ext = fileExt(name);
  const m = (mime || '').toLowerCase();

  if ((m.startsWith('image/') && m !== 'image/svg+xml') || IMAGE_EXT.has(ext)) {
    return { kind: 'image', color: '#0EA5E9', tint: 'rgba(14,165,233,0.10)', badge: ext ? ext.toUpperCase() : 'IMG', ext };
  }
  if (WORD_EXT.has(ext) || m.includes('wordprocessingml') || m.includes('msword')) {
    return { kind: 'word', color: '#2B579A', tint: 'rgba(43,87,154,0.10)', badge: ext ? ext.toUpperCase() : 'DOCX', ext };
  }
  if (EXCEL_EXT.has(ext) || m.includes('spreadsheetml') || m.includes('ms-excel') || m === 'text/csv') {
    return { kind: 'excel', color: '#217346', tint: 'rgba(33,115,70,0.10)', badge: ext ? ext.toUpperCase() : 'XLSX', ext };
  }
  if (PPT_EXT.has(ext) || m.includes('presentationml') || m.includes('ms-powerpoint')) {
    return { kind: 'ppt', color: '#D24726', tint: 'rgba(210,71,38,0.10)', badge: ext ? ext.toUpperCase() : 'PPTX', ext };
  }
  if (ext === 'pdf' || m === 'application/pdf') {
    return { kind: 'pdf', color: '#DC2626', tint: 'rgba(220,38,38,0.10)', badge: 'PDF', ext: 'pdf' };
  }
  if (ARCHIVE_EXT.has(ext) || /zip|gzip|tar|7z|rar|bzip|xz/.test(m)) {
    return { kind: 'archive', color: '#7C3AED', tint: 'rgba(124,58,237,0.10)', badge: ext ? ext.toUpperCase() : 'ZIP', ext };
  }
  if (AUDIO_EXT.has(ext) || m.startsWith('audio/')) {
    return { kind: 'audio', color: '#0D9488', tint: 'rgba(13,148,136,0.10)', badge: ext ? ext.toUpperCase() : 'AUDIO', ext };
  }
  if (VIDEO_EXT.has(ext) || m.startsWith('video/')) {
    return { kind: 'video', color: '#E11D48', tint: 'rgba(225,29,72,0.10)', badge: ext ? ext.toUpperCase() : 'VIDEO', ext };
  }
  if (APP_EXT.has(ext) || m.includes('x-msdownload') || m.includes('android.package-archive') || m.includes('apple-diskimage')) {
    return { kind: 'app', color: '#475569', tint: 'rgba(71,85,105,0.11)', badge: ext ? ext.toUpperCase() : 'APP', ext };
  }
  if (CODE_EXT.has(ext) || m.includes('json') || m.includes('javascript') || m.includes('typescript') || m.includes('xml') || m.includes('yaml')) {
    return { kind: 'code', color: '#4F46E5', tint: 'rgba(79,70,229,0.10)', badge: ext ? ext.toUpperCase() : 'CODE', ext };
  }
  if (TEXT_EXT.has(ext) || m.startsWith('text/')) {
    return { kind: 'text', color: '#0284C7', tint: 'rgba(2,132,199,0.10)', badge: ext ? ext.toUpperCase() : 'TXT', ext };
  }
  return { kind: 'generic', color: '#64748B', tint: 'rgba(100,116,139,0.10)', badge: ext ? ext.slice(0, 5).toUpperCase() : 'FILE', ext };
}

/** 专属彩色小图标：用于附件卡片底部文件名左侧，以及助手交付文件列表 */
export function FileTypeBadgeIcon({ name, mime, size = 16 }: { name: string; mime?: string; size?: number }) {
  const v = classifyAttachment(name, mime);
  switch (v.kind) {
    case 'word':
      return (
        <svg width={size} height={size} viewBox="0 0 24 24" fill="none" aria-hidden className="shrink-0">
          <rect x="2.5" y="2.5" width="19" height="19" rx="4.5" fill={v.color} />
          <path d="M6.6 8.2h2l1.4 5.6 1.5-5.6h1.5l1.5 5.6 1.4-5.6h2l-2.3 8.4h-1.8l-1.5-5.2-1.5 5.2H9L6.6 8.2Z" fill="#fff" />
        </svg>
      );
    case 'excel':
      return (
        <svg width={size} height={size} viewBox="0 0 24 24" fill="none" aria-hidden className="shrink-0">
          <rect x="2.5" y="2.5" width="19" height="19" rx="4.5" fill={v.color} />
          <path d="M8.2 7.8h2.2l1.6 2.9 1.6-2.9h2.2l-2.7 4.4 2.9 4.6h-2.3l-1.7-3.1-1.7 3.1H8l2.9-4.6-2.7-4.4Z" fill="#fff" />
        </svg>
      );
    case 'ppt':
      return (
        <svg width={size} height={size} viewBox="0 0 24 24" fill="none" aria-hidden className="shrink-0">
          <rect x="2.5" y="2.5" width="19" height="19" rx="4.5" fill={v.color} />
          <path d="M8.5 7.5h4.3c2.2 0 3.7 1.3 3.7 3.3 0 2-1.5 3.3-3.7 3.3h-2.2v2.7H8.5V7.5Zm2.1 4.9h2c1.1 0 1.8-.6 1.8-1.6s-.7-1.6-1.8-1.6h-2v3.2Z" fill="#fff" />
        </svg>
      );
    case 'pdf':
      return (
        <svg width={size} height={size} viewBox="0 0 24 24" fill="none" aria-hidden className="shrink-0">
          <rect x="2.5" y="2.5" width="19" height="19" rx="4.5" fill={v.color} />
          <text x="12" y="14.8" textAnchor="middle" fill="#fff" fontSize="7.4" fontWeight="800" fontFamily="system-ui, -apple-system, sans-serif" letterSpacing="-0.3">PDF</text>
        </svg>
      );
    case 'text':
      return (
        <svg width={size} height={size} viewBox="0 0 24 24" fill="none" aria-hidden className="shrink-0">
          <rect x="2.5" y="2.5" width="19" height="19" rx="4.5" fill={v.color} />
          <path d="M7.2 8.5h9.6M7.2 12h9.6M7.2 15.5h6.2" stroke="#fff" strokeWidth="1.9" strokeLinecap="round" />
        </svg>
      );
    case 'code':
      return (
        <svg width={size} height={size} viewBox="0 0 24 24" fill="none" aria-hidden className="shrink-0">
          <rect x="2.5" y="2.5" width="19" height="19" rx="4.5" fill={v.color} />
          <path d="M9.5 8.8 6.3 12l3.2 3.2M14.5 8.8 17.7 12l-3.2 3.2M13 7.8l-2 8.4" stroke="#fff" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" />
        </svg>
      );
    case 'archive':
      return (
        <svg width={size} height={size} viewBox="0 0 24 24" fill="none" aria-hidden className="shrink-0">
          <rect x="2.5" y="2.5" width="19" height="19" rx="4.5" fill={v.color} />
          <path d="M7 8.5h10v8a1 1 0 0 1-1 1H8a1 1 0 0 1-1-1v-8Zm0 0 1-2h8l1 2M12 8.5v5.5m-1.5-2.5h3" stroke="#fff" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round" />
        </svg>
      );
    case 'audio':
      return (
        <svg width={size} height={size} viewBox="0 0 24 24" fill="none" aria-hidden className="shrink-0">
          <rect x="2.5" y="2.5" width="19" height="19" rx="4.5" fill={v.color} />
          <path d="M7.5 13.5v-3M10.5 16V8M13.5 14.5v-5M16.5 13v-2" stroke="#fff" strokeWidth="2" strokeLinecap="round" />
        </svg>
      );
    case 'video':
      return (
        <svg width={size} height={size} viewBox="0 0 24 24" fill="none" aria-hidden className="shrink-0">
          <rect x="2.5" y="2.5" width="19" height="19" rx="4.5" fill={v.color} />
          <path d="M10 8.5 16 12l-6 3.5v-7Z" fill="#fff" />
        </svg>
      );
    case 'app':
      return (
        <svg width={size} height={size} viewBox="0 0 24 24" fill="none" aria-hidden className="shrink-0">
          <rect x="2.5" y="2.5" width="19" height="19" rx="4.5" fill={v.color} />
          <path d="M12 6.8 17 9.5v5L12 17.2 7 14.5v-5l5-2.7Zm0 0v10.4M7 9.5l5 2.7 5-2.7" stroke="#fff" strokeWidth="1.6" strokeLinejoin="round" />
        </svg>
      );
    default:
      return (
        <svg width={size} height={size} viewBox="0 0 24 24" fill="none" aria-hidden className="shrink-0">
          <path d="M6 3.5h7.6L18 7.9V19a1.5 1.5 0 0 1-1.5 1.5h-10A1.5 1.5 0 0 1 5 19V5A1.5 1.5 0 0 1 6 3.5Z" stroke={v.color} strokeWidth="1.8" strokeLinejoin="round" />
          <path d="M13.5 3.5V8H18" stroke={v.color} strokeWidth="1.8" strokeLinejoin="round" />
        </svg>
      );
  }
}

/** 认证图片缩略图缓存：避免列表滚动或重渲染时重复拉取 /files/{id} */
const thumbCache = new Map<string, string>();

function useAuthenticatedThumb(f: FileRef, enabled: boolean): string {
  const [url, setUrl] = useState<string>(() => f.previewUrl || thumbCache.get(f.id) || '');
  useEffect(() => {
    if (!enabled) return;
    if (f.previewUrl) {
      setUrl(f.previewUrl);
      return;
    }
    const cached = thumbCache.get(f.id);
    if (cached) {
      setUrl(cached);
      return;
    }
    if (!f.id || f.id.startsWith('tmp')) return;
    let alive = true;
    apiRaw(`/files/${f.id}`)
      .then(async r => {
        if (!r.ok || !alive) return;
        const blob = new Blob([await r.arrayBuffer()], { type: f.mime || 'image/png' });
        const made = URL.createObjectURL(blob);
        thumbCache.set(f.id, made);
        if (alive) setUrl(made);
      })
      .catch(() => {});
    return () => { alive = false; };
  }, [f.id, f.mime, f.previewUrl, enabled]);
  return url;
}

function formatBytes(n?: number): string {
  if (!n || n <= 0) return '';
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(n < 10 * 1024 ? 1 : 0)} KB`;
  return `${(n / (1024 * 1024)).toFixed(1)} MB`;
}

function kindSubtitle(v: FileTypeVisual): string {
  switch (v.kind) {
    case 'word': return `Word · ${v.badge}`;
    case 'excel': return `Excel · ${v.badge}`;
    case 'ppt': return `PowerPoint · ${v.badge}`;
    case 'pdf': return 'PDF';
    case 'text': return v.badge || 'TXT';
    case 'code': return v.badge || 'CODE';
    case 'archive': return v.badge || 'ZIP';
    case 'audio': return v.badge || 'AUDIO';
    case 'video': return v.badge || 'VIDEO';
    case 'app': return v.badge || 'APP';
    default: return v.badge || 'FILE';
  }
}

/** 附件卡片：图片为圆角方形实图预览；文档为同高度极简横向纸面卡片（单一精致类型图标 + 完整文件名 + 类型/大小/摘要，避免重复双图标与厚重色块）。 */
export function AttachmentCard({
  f,
  onRemove,
  compact = false,
}: {
  f: FileRef;
  onRemove?: () => void;
  compact?: boolean;
}) {
  const v = classifyAttachment(f.name, f.mime);
  const isImg = v.kind === 'image';
  const thumbUrl = useAuthenticatedThumb(f, isImg);
  const sizeStr = formatBytes(f.size);
  const subLine = f.previewText
    ? f.previewText.replace(/\s+/g, ' ').slice(0, 48)
    : sizeStr ? `${kindSubtitle(v)} · ${sizeStr}` : kindSubtitle(v);

  if (isImg) {
    const dimCls = compact ? 'w-[60px] h-[60px]' : 'w-[68px] h-[68px]';
    return (
      <div
        title={f.name}
        className={`group relative shrink-0 ${dimCls} rounded-xl border border-[var(--lx-border)] bg-[var(--lx-surface)] overflow-hidden shadow-[0_1px_2px_rgba(0,0,0,0.04)] transition-[border-color] duration-150 hover:border-[var(--lx-border-strong,var(--lx-border))]`}
      >
        {thumbUrl ? (
          <img src={thumbUrl} alt={f.name} className="w-full h-full object-cover block" />
        ) : (
          <div className="w-full h-full grid place-items-center" style={{ backgroundColor: v.tint }}>
            <FileTypeBadgeIcon name={f.name} mime={f.mime} size={24} />
          </div>
        )}
        {onRemove && (
          <button
            type="button"
            aria-label={tr('移除 {0}', f.name)}
            onClick={e => { e.stopPropagation(); onRemove(); }}
            className="absolute top-1 right-1 grid place-items-center h-[18px] w-[18px] rounded-full bg-black/65 text-white hover:bg-black/85 transition-opacity duration-150 opacity-90 sm:opacity-0 sm:group-hover:opacity-100 focus:opacity-100"
          >
            <X size={11} strokeWidth={2.5} />
          </button>
        )}
      </div>
    );
  }

  const hCls = compact ? 'h-[60px] min-w-[172px] max-w-[224px]' : 'h-[68px] min-w-[192px] max-w-[248px]';
  const badgeBoxCls = compact ? 'w-9 h-9 rounded-[10px]' : 'w-10 h-10 rounded-[11px]';
  const iconSz = compact ? 22 : 24;

  return (
    <div
      title={f.name}
      className={`group relative shrink-0 ${hCls} flex items-center gap-2.5 pl-2.5 ${onRemove ? 'pr-7' : 'pr-3'} rounded-xl border border-[var(--lx-border)] bg-[var(--lx-surface)] shadow-[0_1px_2px_rgba(0,0,0,0.035)] transition-[border-color,background-color] duration-150 hover:border-[var(--lx-border-strong,var(--lx-border))]`}
    >
      <div
        className={`shrink-0 ${badgeBoxCls} grid place-items-center`}
        style={{ backgroundColor: v.tint }}
      >
        <FileTypeBadgeIcon name={f.name} mime={f.mime} size={iconSz} />
      </div>
      <div className="min-w-0 flex-1 flex flex-col justify-center gap-0.5">
        <div className="text-[13px] font-medium leading-tight text-[var(--lx-text)] truncate">{f.name}</div>
        <div className="text-[11.5px] leading-tight text-[var(--lx-text-3)] truncate">{subLine}</div>
      </div>
      {onRemove && (
        <button
          type="button"
          aria-label={tr('移除 {0}', f.name)}
          onClick={e => { e.stopPropagation(); onRemove(); }}
          className="absolute top-1.5 right-1.5 grid place-items-center h-[18px] w-[18px] rounded-full text-[var(--lx-text-3)] hover:bg-[var(--lx-hover)] hover:text-[var(--lx-text)] transition-[opacity,background-color,color] duration-150 opacity-85 sm:opacity-0 sm:group-hover:opacity-100 focus:opacity-100"
        >
          <X size={12} strokeWidth={2.2} />
        </button>
      )}
    </div>
  );
}
