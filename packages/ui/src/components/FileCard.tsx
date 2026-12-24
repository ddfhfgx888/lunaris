// 助手交付的文件（sandbox_export_file → SSE file.created / content.files）：图标、文件名、大小、下载；图片 / 文本 / PDF 可预览。
// /files/{id} 需要登录令牌，不能直接放进 href / src，这里经 apiRaw 取成 blob。
import { tr } from '../i18n';
import { useEffect, useState } from 'react';
import { Download, Eye, File as FileIcon, FileArchive, FileText, Image as ImageIcon, Loader2 } from 'lucide-react';
import { apiRaw } from '../lib/api';
import type { FileRef } from '../lib/tree';
import { Modal } from './ui';

const fmtSize = (n?: number) => n == null ? '' : n >= 1 << 20 ? `${(n / (1 << 20)).toFixed(1)} MB` : n >= 1024 ? `${(n / 1024).toFixed(1)} KB` : `${n} B`;
const isImage = (m: string) => m.startsWith('image/') && m !== 'image/svg+xml';
const isText = (f: FileRef) => f.mime.startsWith('text/') || ['application/json', 'application/xml', 'application/yaml', 'image/svg+xml'].includes(f.mime);
const isPdf = (m: string) => m === 'application/pdf';
const canPreview = (f: FileRef) => isImage(f.mime) || isText(f) || isPdf(f.mime);

async function fetchBlob(f: FileRef): Promise<Blob> {
  const r = await apiRaw(`/files/${f.id}`);
  if (!r.ok) throw new Error(r.status === 404 ? tr('文件不存在或无权访问') : tr('下载失败'));
  // 服务端对非图片一律返回 octet-stream：按文件自己的 MIME 重新包装，预览（PDF / 图片）才能正确显示
  return new Blob([await r.arrayBuffer()], { type: f.mime || 'application/octet-stream' });
}

function iconFor(f: FileRef) {
  if (isImage(f.mime)) return <ImageIcon size={20} />;
  if (f.kind === 'folder' || /zip|gzip|tar|7z|bzip|xz/.test(f.mime)) return <FileArchive size={20} />;
  if (isText(f) || isPdf(f.mime)) return <FileText size={20} />;
  return <FileIcon size={20} />;
}

function Preview({ f, onClose }: { f: FileRef; onClose: () => void }) {
  const [url, setUrl] = useState('');
  const [text, setText] = useState<string | null>(null);
  const [err, setErr] = useState('');
  useEffect(() => {
    let alive = true, made = '';
    fetchBlob(f).then(async b => {
      if (!alive) return;
      if (isText(f)) setText((await b.text()).slice(0, 200_000));
      else { made = URL.createObjectURL(b); setUrl(made); }
    }).catch(e => alive && setErr(e instanceof Error ? e.message : tr('预览失败')));
    return () => { alive = false; if (made) URL.revokeObjectURL(made); };
  }, [f]);
  return (
    <Modal title={f.name} onClose={onClose} wide>
      <div className="min-h-[200px] max-h-[70vh] overflow-auto rounded-xl bg-[var(--lx-card)]">
        {err ? <div className="p-4 text-sm text-[var(--lx-danger)]">{err}</div>
          : text != null ? <pre className="p-3 text-xs font-mono whitespace-pre-wrap break-all">{text}</pre>
          : !url ? <div className="grid place-items-center h-[200px]"><Loader2 className="animate-spin text-[var(--lx-text-3)]" /></div>
          : isPdf(f.mime) ? <iframe title={f.name} src={url} className="w-full h-[68vh] border-0" />
          : <img src={url} alt={f.name} className="max-w-full mx-auto" />}
      </div>
    </Modal>
  );
}

export function FileCard({ f }: { f: FileRef }) {
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState('');
  const [preview, setPreview] = useState(false);
  async function download() {
    setBusy(true); setErr('');
    try {
      const b = await fetchBlob(f);
      const a = document.createElement('a');
      a.href = URL.createObjectURL(b); a.download = f.name; a.click();
      setTimeout(() => URL.revokeObjectURL(a.href), 1500);
    } catch (e) { setErr(e instanceof Error ? e.message : tr('下载失败')); }
    finally { setBusy(false); }
  }
  return (
    <div className="flex items-center gap-3 px-3 py-2.5 w-full max-w-sm min-w-0 border border-[var(--lx-border)] bg-[var(--lx-surface)]" style={{ borderRadius: 'var(--lx-radius-card)' }}>
      <span aria-hidden className="shrink-0 grid place-items-center h-10 w-10 rounded-lg bg-[var(--lx-hover)] text-[var(--lx-text-2)]">{iconFor(f)}</span>
      <span className="min-w-0 flex-1">
        <span className="block font-medium truncate" title={f.name}>{f.name}</span>
        <span className="block text-xs text-[var(--lx-text-2)] truncate">{err ? <span className="text-[var(--lx-danger)]">{err}</span> : [f.kind === 'folder' ? tr('文件夹（zip）') : '', fmtSize(f.size)].filter(Boolean).join(' · ') || tr('文件')}</span>
      </span>
      {canPreview(f) && (
        <button type="button" aria-label={tr('预览 {0}', f.name)} title={tr('预览')} onClick={() => setPreview(true)} className="shrink-0 grid place-items-center h-9 w-9 rounded-lg text-[var(--lx-text-2)] hover:bg-[var(--lx-hover)]"><Eye size={17} /></button>
      )}
      <button type="button" aria-label={tr('下载 {0}', f.name)} title={tr('下载')} disabled={busy} onClick={download} className="shrink-0 grid place-items-center h-9 w-9 rounded-lg text-[var(--lx-text-2)] hover:bg-[var(--lx-hover)] disabled:opacity-60">
        {busy ? <Loader2 size={17} className="animate-spin" /> : <Download size={17} />}
      </button>
      {preview && <Preview f={f} onClose={() => setPreview(false)} />}
    </div>
  );
}
