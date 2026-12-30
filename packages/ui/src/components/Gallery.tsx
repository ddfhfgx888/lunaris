// 图库：集中展示和管理已生成的图片/视频作品（浏览、预览、下载、删除、筛选）。生成不在这里做，在聊天的“生图选项”里。进行中的任务显示进度，可取消，失败可重试或删除。
import { locale, tr } from '../i18n';
import { type CSSProperties, useCallback, useEffect, useRef, useState } from 'react';
import { Check, CheckSquare, Copy, Download, ImagePlus, MessageSquare, Play, RotateCcw, Share2, Trash2, Video, X } from 'lucide-react';
import { api, ApiError, apiRaw } from '../lib/api';
import { promptDialog } from '../lib/dialogs';
import { usePlan } from '../lib/plan';
import { money } from '../lib/money';
import { Button } from './Button';
import { FilterSeg, PageShell, Tabs } from './Pages';
import { ThinkingLabel, ThinkingMark } from './ThinkingIndicator';
import { Modal, cx } from './ui';

export type GenOutput = { idx: number; mime: string; size: number; width?: number; height?: number; durationSec?: number; url: string; thumbUrl?: string | null };
export type Generation = {
  id: string; kind: 'image' | 'video'; model: string; prompt: string; status: 'queued' | 'running' | 'succeeded' | 'failed' | 'canceled';
  progress?: number; error?: string; credits?: number; costAmount?: number; createdAt: string; finishedAt?: string | null; outputs: GenOutput[];
  params?: Record<string, unknown>; chatId?: string | null; sharedBy?: string; shared?: boolean;
};

const apiPath = (u: string) => u.replace(/^\/api\/v1/, '');
const cache = new Map<string, string>();
const MAX_BLOB_CACHE = 100;
function putBlobCache(key: string, objUrl: string) {
  if (cache.has(key)) {
    const old = cache.get(key)!;
    if (old !== objUrl) URL.revokeObjectURL(old);
    cache.delete(key);
  }
  cache.set(key, objUrl);
  while (cache.size > MAX_BLOB_CACHE) {
    const oldest = cache.keys().next().value;
    if (!oldest) break;
    const oldUrl = cache.get(oldest);
    cache.delete(oldest);
    if (oldUrl) URL.revokeObjectURL(oldUrl);
  }
}
// 切换账号时释放上一个账号的图片 / 视频 blob（见 lib/accounts.ts）
if (typeof window !== 'undefined') window.addEventListener('lx:account-reset', () => { cache.forEach(u => URL.revokeObjectURL(u)); cache.clear(); });

/** 图片/视频文件下载需要带登录令牌，不能直接放进 src，这里取成 blob 再显示 */
export function useAuthedUrl(url?: string | null) {
  const [src, setSrc] = useState<string>(url ? cache.get(url) ?? '' : '');
  useEffect(() => {
    if (!url) { setSrc(''); return; }
    const hit = cache.get(url);
    if (hit) { setSrc(hit); return; }
    let alive = true;
    apiRaw(apiPath(url)).then(r => (r.ok ? r.blob() : null)).then(b => {
      if (!b) return;
      if (!alive) return;
      const o = URL.createObjectURL(b);
      putBlobCache(url, o);
      setSrc(o);
    }).catch(() => {});
    return () => { alive = false; };
  }, [url]);
  return src;
}

const statusText = (g: Generation) => g.status === 'queued' ? tr('排队中…') : g.status === 'running' ? (g.progress ? tr('绘制中 {0}%', g.progress) : tr('绘制中…')) : g.status === 'failed' ? tr('生成失败') : g.status === 'canceled' ? tr('已取消') : '';
const when = (s: string) => new Date(s).toLocaleString(locale, { month: 'numeric', day: 'numeric', hour: '2-digit', minute: '2-digit', hour12: false });

function parseRatioStr(s?: unknown): number | null {
  if (typeof s !== 'string') return null;
  const m = /^\s*(\d+(?:\.\d+)?)\s*[:xX×/]\s*(\d+(?:\.\d+)?)\s*$/.exec(s);
  if (!m) return null;
  const w = Number(m[1]), h = Number(m[2]);
  return w > 0 && h > 0 ? w / h : null;
}

/** 解析作品真实宽高比：优先使用服务端测得的像素宽高，其次已解码图片的自然比例，再回退到生成参数里的 size / aspectRatio，最后 1:1。 */
export function resolveAspectRatio(
  o?: Pick<GenOutput, 'width' | 'height'> | null,
  params?: Record<string, unknown>,
  naturalRatio?: number | null,
): number {
  if (o && o.width && o.height && o.width > 0 && o.height > 0) return o.width / o.height;
  if (naturalRatio && Number.isFinite(naturalRatio) && naturalRatio > 0) return naturalRatio;
  const fromSize = parseRatioStr(params?.size);
  if (fromSize) return fromSize;
  const fromRatio = parseRatioStr(params?.aspectRatio);
  if (fromRatio) return fromRatio;
  return 1;
}

/** 对话内联画布尺寸：按真实比例计算等面积、受边界约束的宽高（绝不强制 1:1 裁切），移动端自动按 min(100%, w) 缩放不溢出。 */
export function inlineFrameStyle(ratio: number, multi = false): CSSProperties {
  const r = Math.min(2.4, Math.max(0.42, Number.isFinite(ratio) && ratio > 0 ? ratio : 1));
  const target = multi ? 212 : 284;
  const maxW = multi ? 310 : 420;
  const maxH = multi ? 280 : 384;
  let w = target * Math.sqrt(r);
  let h = target / Math.sqrt(r);
  if (w > maxW) { w = maxW; h = w / r; }
  if (h > maxH) { h = maxH; w = h * r; }
  return { width: `min(100%, ${Math.round(w)}px)`, aspectRatio: String(r) };
}

/** 响应式瀑布流列数（与原 grid-cols-2 md:grid-cols-3 xl:grid-cols-4 断点一致）。 */
function useGalleryCols(): number {
  const get = () => (typeof window === 'undefined' ? 3 : window.innerWidth >= 1280 ? 4 : window.innerWidth >= 768 ? 3 : 2);
  const [cols, setCols] = useState(get);
  useEffect(() => {
    const onResize = () => setCols(get());
    window.addEventListener('resize', onResize, { passive: true });
    return () => window.removeEventListener('resize', onResize);
  }, []);
  return cols;
}

/** 生图进行中的月晕柔光画布（按目标比例零跳变，双层柔光慢漂 + 中央月相双星轨 + 底部细进度） */
function GeneratingVeil({ label, subtitle, progress }: { label: string; subtitle?: string; progress?: number }) {
  const pct = typeof progress === 'number' && progress > 0 ? Math.min(100, Math.max(4, progress)) : 0;
  return (
    <div className="absolute inset-0 lx-gen-canvas overflow-hidden flex flex-col items-center justify-center p-5 text-center select-none" role="status" aria-label={label}>
      <span aria-hidden className="pointer-events-none absolute -inset-1/3 lx-gen-veil-a" />
      <span aria-hidden className="pointer-events-none absolute -inset-1/3 lx-gen-veil-b" />
      <div className="relative z-10 flex flex-col items-center gap-2.5 max-w-full">
        <ThinkingMark size={26} />
        <ThinkingLabel active className="text-[13.5px] font-medium tracking-[0.01em]">{label}</ThinkingLabel>
        {subtitle && <span className="text-[11.5px] text-[var(--lx-text-3)] truncate max-w-[200px]">{subtitle}</span>}
      </div>
      <div aria-hidden className="absolute inset-x-0 bottom-0 h-[2.5px] bg-[var(--lx-border)] overflow-hidden">
        {pct > 0 ? (
          <div className="h-full w-full origin-left bg-[var(--lx-accent)] transition-transform duration-300 ease-[var(--lx-ease-out)]" style={{ transform: `scaleX(${pct / 100})` }} />
        ) : (
          <div className="h-full w-1/2 bg-gradient-to-r from-transparent via-[var(--lx-accent)] to-transparent opacity-80 lx-gen-indet" />
        )}
      </div>
    </div>
  );
}

export function Thumb({
  g,
  className,
  style,
  fullRes = false,
  fit = 'contain',
  onNaturalRatio,
}: {
  g: Generation;
  className?: string;
  style?: CSSProperties;
  /** 对话内联等关键展示位直接加载原图，避免缩略图在高清屏/宽图上放大发糊 */
  fullRes?: boolean;
  fit?: 'contain' | 'cover';
  onNaturalRatio?: (ratio: number) => void;
}) {
  const o = g.outputs[0];
  const mediaUrl = g.status === 'succeeded'
    ? (fullRes && g.kind === 'image' ? o?.url : (o?.thumbUrl ?? (g.kind === 'image' ? o?.url : null)))
    : null;
  const src = useAuthedUrl(mediaUrl);
  return (
    <div className={cx('relative overflow-hidden bg-[var(--lx-card)] grid place-items-center', className)} style={style}>
      {src ? (
        <img
          src={src}
          alt={g.prompt}
          decoding="async"
          onLoad={e => {
            const el = e.currentTarget;
            if (el.naturalWidth > 0 && el.naturalHeight > 0) onNaturalRatio?.(el.naturalWidth / el.naturalHeight);
          }}
          className={cx('absolute inset-0 w-full h-full lx-img-reveal', fit === 'cover' ? 'object-cover' : 'object-contain')}
        />
      ) : g.status === 'succeeded' ? (g.kind === 'video' ? <Video size={28} strokeWidth={1.3} className="text-[var(--lx-text-3)]" /> : <GeneratingVeil label={tr('加载成图…')} />) : null}
      {g.status === 'succeeded' && g.kind === 'video' && <span className="absolute inset-0 grid place-items-center"><span className="grid place-items-center h-10 w-10 rounded-full bg-black/55 text-white"><Play size={18} fill="currentColor" /></span></span>}
      {(g.status === 'queued' || g.status === 'running') && (
        <GeneratingVeil label={statusText(g)} subtitle={g.model || undefined} progress={g.progress} />
      )}
      {(g.status === 'failed' || g.status === 'canceled') && <div className="absolute inset-0 grid place-items-center px-4 text-center text-[13px] text-[var(--lx-text-2)]"><div>{statusText(g)}{g.error ? <span className="block mt-1.5 text-[12px] text-[var(--lx-danger)] line-clamp-3 break-all">{g.error}</span> : null}</div></div>}
    </div>
  );
}

async function downloadOutput(g: Generation, o: GenOutput) {
  const r = await apiRaw(apiPath(o.url));
  if (!r.ok) return;
  const a = document.createElement('a');
  a.href = URL.createObjectURL(await r.blob());
  a.download = `${g.kind}-${g.id.slice(0, 8)}-${o.idx + 1}.${o.mime.split('/')[1]?.replace('jpeg', 'jpg') || 'bin'}`;
  a.click();
  setTimeout(() => URL.revokeObjectURL(a.href), 1500);
}

/** 把任意格式图片转成 image/png 写入剪贴板，确保 Chrome / Safari / Electron 均可直接粘贴到聊天或文档中 */
async function copyImageOutput(o: GenOutput): Promise<void> {
  if (!navigator.clipboard || typeof ClipboardItem === 'undefined') throw new Error(tr('当前环境不支持复制图片'));
  const r = await apiRaw(apiPath(o.url));
  if (!r.ok) throw new Error(tr('加载图片失败'));
  const blob = await r.blob();
  let pngBlob = blob;
  if (blob.type !== 'image/png') {
    const bmp = await createImageBitmap(blob);
    const canvas = document.createElement('canvas');
    canvas.width = bmp.width;
    canvas.height = bmp.height;
    const ctx = canvas.getContext('2d');
    if (!ctx) { bmp.close(); throw new Error(tr('无法转换图片')); }
    ctx.drawImage(bmp, 0, 0);
    bmp.close();
    pngBlob = await new Promise<Blob>((resolve, reject) =>
      canvas.toBlob(b => (b ? resolve(b) : reject(new Error(tr('编码失败')))), 'image/png'),
    );
  }
  await navigator.clipboard.write([new ClipboardItem({ 'image/png': pngBlob })]);
}

function canNativeShareFile(): boolean {
  return typeof navigator !== 'undefined' && typeof navigator.share === 'function' && typeof navigator.canShare === 'function';
}

async function nativeShareOutput(g: Generation, o: GenOutput): Promise<boolean> {
  if (!canNativeShareFile()) return false;
  const r = await apiRaw(apiPath(o.url));
  if (!r.ok) throw new Error(tr('加载图片失败'));
  const blob = await r.blob();
  const ext = o.mime.split('/')[1]?.replace('jpeg', 'jpg') || 'png';
  const file = new File([blob], `${g.kind}-${g.id.slice(0, 8)}-${o.idx + 1}.${ext}`, { type: o.mime || blob.type || 'image/png' });
  if (!navigator.canShare({ files: [file] })) return false;
  await navigator.share({ files: [file], title: g.prompt.slice(0, 60) || tr('Lunaris 生成图片') });
  return true;
}

export function Preview({ g, initialIdx = 0, onClose, onChanged, onReuse, onDeleted }: {
  g: Generation;
  initialIdx?: number;
  onClose: () => void;
  onChanged: () => void;
  onReuse?: (g: Generation) => void;
  onDeleted?: () => void;
}) {
  const [idx, setIdx] = useState(Math.min(Math.max(0, initialIdx), Math.max(0, g.outputs.length - 1)));
  useEffect(() => {
    setIdx(Math.min(Math.max(0, initialIdx), Math.max(0, g.outputs.length - 1)));
  }, [initialIdx, g.id, g.outputs.length]);
  const o = g.outputs[idx];
  const src = useAuthedUrl(g.status === 'succeeded' ? o?.url : null);
  const [msg, setMsg] = useState('');
  const [copiedImg, setCopiedImg] = useState(false);
  const [askDel, setAskDel] = useState(false);
  const { can } = usePlan();
  const shared = !!(g.shared || g.sharedBy);
  return (
    <Modal title={g.kind === 'video' ? tr('视频') : tr('图片')} onClose={onClose} wide>
      <div className="grid place-items-center rounded-xl bg-[var(--lx-card)] min-h-[240px] max-h-[60vh] overflow-hidden">
        {!src ? <ThinkingMark size={24} /> : g.kind === 'video'
          ? <video src={src} controls autoPlay className="max-h-[60vh] max-w-full" />
          : <img src={src} alt={g.prompt} className="max-h-[60vh] max-w-full object-contain" />}
      </div>
      {g.outputs.length > 1 && (
        <div className="flex gap-2 mt-2 overflow-x-auto">
          {g.outputs.map((x, i) => {
            const ar = Math.min(2.0, Math.max(0.5, resolveAspectRatio(x, g.params)));
            return (
              <button
                key={i}
                type="button"
                onClick={() => setIdx(i)}
                style={{ aspectRatio: String(ar) }}
                className={cx('h-14 shrink-0 rounded-md overflow-hidden border', i === idx ? 'border-[var(--lx-accent)]' : 'border-[var(--lx-border)]')}
              >
                <Thumb g={{ ...g, outputs: [x] }} className="h-full w-full" fit="contain" />
              </button>
            );
          })}
        </div>
      )}
      {g.prompt && <p className="mt-3 text-[14px] leading-relaxed whitespace-pre-wrap max-h-32 overflow-y-auto">{g.prompt}</p>}
      <div className="mt-1 text-[12px] text-[var(--lx-text-3)]">{g.model} · {when(g.createdAt)}{(g.costAmount ?? g.credits) ? ` · ${money(g.costAmount ?? g.credits)}` : ''}{o?.width ? ` · ${o.width}×${o.height}` : ''}{o?.durationSec ? tr(' · {0} 秒', o.durationSec) : ''}{g.sharedBy ? tr(' · 来自 {0}', g.sharedBy) : ''}</div>
      <div className="flex flex-wrap items-center gap-2 mt-4">
        {o && <Button onClick={() => downloadOutput(g, o)}><Download size={15} />{tr('下载')}</Button>}
        {o && g.kind === 'image' && (
          <Button onClick={async () => {
            setMsg('');
            try {
              await copyImageOutput(o);
              setCopiedImg(true);
              setTimeout(() => setCopiedImg(false), 1800);
            } catch (x) {
              setMsg(x instanceof Error ? x.message : tr('复制图片失败'));
            }
          }}>
            {copiedImg ? <Check size={15} className="text-[var(--lx-success)]" /> : <Copy size={15} />}
            {copiedImg ? tr('已复制图片') : tr('复制图片')}
          </Button>
        )}
        {o && canNativeShareFile() && (
          <Button onClick={async () => {
            setMsg('');
            try {
              const ok = await nativeShareOutput(g, o);
              if (!ok) setMsg(tr('当前浏览器不支持直接分享文件，请使用下载或复制图片'));
            } catch (x) {
              if (x instanceof Error && x.name === 'AbortError') return;
              setMsg(x instanceof Error ? x.message : tr('分享失败'));
            }
          }}>
            <Share2 size={15} />{tr('分享')}</Button>
        )}
        {onReuse && !shared && g.kind === 'image' && <Button onClick={() => { onClose(); onReuse(g); }}><RotateCcw size={15} />{tr('用此提示词再生成')}</Button>}
        {!shared && can('artifactShare') && <Button onClick={async () => { const e = await promptDialog({ title: tr('分享给同团队成员'), message: tr('输入对方的账号邮箱'), placeholder: 'colleague@company.com', confirmText: tr('分享') }); if (!e?.trim()) return; try { await api(`/generations/${g.id}/share`, 'POST', { email: e.trim() }); setMsg(tr('已分享')); } catch (x) { setMsg(x instanceof ApiError ? x.message : tr('分享失败')); } }}><Share2 size={15} />{tr('发给同事')}</Button>}
        <span className="flex-1" />
        {!shared && (askDel
          ? <><span className="text-[13px] text-[var(--lx-text-2)]">{tr('删除这件作品和它的文件？')}</span><Button onClick={() => setAskDel(false)}>{tr('取消')}</Button><Button variant="primary" onClick={async () => { try { await api(`/generations/${g.id}`, 'DELETE'); onDeleted?.(); onChanged(); onClose(); } catch (x) { setAskDel(false); setMsg(x instanceof ApiError ? x.message : tr('删除失败')); } }}>{tr('确认删除')}</Button></>
          : <Button onClick={() => setAskDel(true)}><Trash2 size={15} />{tr('删除')}</Button>)}
      </div>
      {msg && <div className="mt-2 text-[13px] text-[var(--lx-text-2)]" role="status">{msg}</div>}
    </Modal>
  );
}

type Tab = 'all' | 'image' | 'video' | 'shared';
const isShared = (g: Generation) => !!(g.shared || g.sharedBy);

/** 删除确认（页面内的对话框，不用浏览器原生 confirm） */
function ConfirmDelete({ count, busy, onYes, onNo }: { count: number; busy: boolean; onYes: () => void; onNo: () => void }) {
  return (
    <Modal title={tr('删除作品')} onClose={onNo}>
      <p className="text-[14px] leading-relaxed">{count > 1 ? tr('删除选中的 {0} 件作品和它们的文件？', count) : tr('删除这件作品和它的文件？')}{tr('此操作无法撤销。')}</p>
      <div className="flex justify-end gap-2 mt-5">
        <Button onClick={onNo} disabled={busy}>{tr('取消')}</Button>
        <Button variant="primary" onClick={onYes} disabled={busy} autoFocus>{busy ? tr('删除中…') : tr('删除')}</Button>
      </div>
    </Modal>
  );
}

/** 图片（原“图库”）：只展示和管理已生成的作品（浏览、预览、下载、删除、再生成）。生成放在聊天的“生图选项”里。
 *  embedded：嵌在“产物 → 图片”标签里，不带页面外壳（侧边栏不再单独有“图库”）。 */
export function GalleryPage({ onOpenSidebar, onGoChat, onReuse, embedded = false }: { onOpenSidebar?: () => void; onGoChat?: () => void; onReuse?: (g: Generation) => void; embedded?: boolean }) {
  const { has } = usePlan();
  const showVideo = has('videoGen');
  const [tab, setTab] = useState<Tab>('all');
  const [list, setList] = useState<Generation[] | null>(null);
  const [open, setOpen] = useState<Generation | null>(null);
  const [picking, setPicking] = useState(false);
  const [picked, setPicked] = useState<Set<string>>(new Set());
  const [askDel, setAskDel] = useState<string[] | null>(null);
  const [deleting, setDeleting] = useState(false);
  const [err, setErr] = useState('');
  const [natRatios, setNatRatios] = useState<Record<string, number>>({});
  const cols = useGalleryCols();
  const pages = useRef(1); // 已展开的页数；刷新时把这些页一起重取
  const seq = useRef(0);
  const [more, setMore] = useState(false);
  const [moreBusy, setMoreBusy] = useState(false);
  const load = useCallback(async () => {
    const my = ++seq.current;
    const q = tab === 'shared' ? 'scope=shared' : `scope=mine${tab === 'all' ? '' : `&kind=${tab}`}`;
    try {
      const all: Generation[] = [];
      let cursor = '';
      for (let i = 0; i < pages.current; i++) {
        const r = await api<{ data: Generation[]; nextCursor?: string | null }>(`/generations?${q}&limit=60${cursor ? `&cursor=${encodeURIComponent(cursor)}` : ''}`);
        all.push(...r.data);
        cursor = r.nextCursor ?? '';
        if (!cursor) break;
      }
      if (my !== seq.current) return;
      setList(all); setMore(!!cursor);
    } catch (x) {
      if (my !== seq.current) return;
      setList(l => l ?? []); setErr(x instanceof ApiError ? x.message : tr('加载失败'));
    }
  }, [tab]);
  const loadMore = async () => { pages.current++; setMoreBusy(true); await load(); setMoreBusy(false); };
  useEffect(() => { pages.current = 1; setList(null); setMore(false); setErr(''); setPicked(new Set()); load(); }, [load]);
  // 视频总开关关闭时不应停在视频筛选上
  useEffect(() => { if (!showVideo && tab === 'video') setTab('all'); }, [showVideo, tab]);
  // 有任务在跑时定时刷新进度
  useEffect(() => {
    if (!list?.some(g => g.status === 'queued' || g.status === 'running')) return;
    const t = setInterval(load, 3000);
    return () => clearInterval(t);
  }, [list, load]);
  useEffect(() => { if (open) { const fresh = list?.find(g => g.id === open.id); if (fresh && fresh !== open) setOpen(fresh); } }, [list]); // eslint-disable-line react-hooks/exhaustive-deps

  const act = async (g: Generation, a: 'cancel' | 'retry') => { setErr(''); try { await api(`/generations/${g.id}/${a}`, 'POST'); load(); } catch (x) { setErr(x instanceof ApiError ? x.message : tr('操作失败')); } };
  const toggle = (id: string) => setPicked(p => { const n = new Set(p); if (n.has(id)) n.delete(id); else n.add(id); return n; });
  const exitPick = () => { setPicking(false); setPicked(new Set()); };
  async function doDelete() {
    if (!askDel) return;
    setDeleting(true); setErr('');
    const failed: string[] = [];
    for (const id of askDel) { try { await api(`/generations/${id}`, 'DELETE'); } catch (x) { failed.push(x instanceof ApiError ? x.message : tr('删除失败')); } }
    setDeleting(false); setAskDel(null); setPicked(new Set());
    if (failed.length) setErr(tr('{0} 件删除失败：{1}', failed.length, failed[0])); else if (picking) setPicking(false);
    load();
  }
  const mine = (list ?? []).filter(g => !isShared(g));
  const reuse = (g: Generation) => { setOpen(null); onReuse?.(g); };
  const tabs: [Tab, string][] = showVideo ? [['all', tr('全部')], ['image', tr('图片')], ['video', tr('视频')], ['shared', tr('与您共享')]] : [['all', tr('全部')], ['image', tr('图片')], ['shared', tr('与您共享')]];
  const iconBtn = 'grid place-items-center h-8 w-8 rounded-lg bg-[var(--lx-surface)] text-[var(--lx-text)] shadow-sm border border-[var(--lx-border)] hover:bg-[var(--lx-hover)]';

  const actions = mine.length > 0 && tab !== 'shared' ? (
    picking ? <div className="flex items-center gap-2">
      <span className="text-[13px] text-[var(--lx-text-2)]">{tr('已选 ')}{picked.size}</span>
      <Button disabled={picked.size === 0} onClick={() => setAskDel([...picked])}><Trash2 size={15} />{tr('删除')}</Button>
      <Button onClick={exitPick}>{tr('完成')}</Button>
    </div> : <Button onClick={() => setPicking(true)}><CheckSquare size={15} />{tr('选择')}</Button>
  ) : undefined;
  const content = (
    <>
      {embedded
        ? <div className="flex flex-wrap items-start gap-3"><div className="flex-1 min-w-0"><FilterSeg<Tab> label={tr('作品筛选')} options={tabs} value={tab} onChange={setTab} /></div>{actions}</div>
        : <Tabs<Tab> tabs={tabs} value={tab} onChange={setTab} />}
      {err && <div className="mb-4 text-[13px] text-[var(--lx-danger)]" role="alert">{err}</div>}
      {list && list.length === 0 && (
        <div className="py-20 text-center text-[var(--lx-text-2)]">
          <ImagePlus size={40} strokeWidth={1.2} className="mx-auto mb-4" />
          <p className="max-w-sm mx-auto leading-relaxed">{tab === 'shared' ? tr('还没有人和你共享作品。') : tr('还没有作品。在聊天里描述想要的画面，或在输入框“+”菜单里选择「生成图片」。')}</p>
          {tab !== 'shared' && onGoChat && <div className="mt-5"><Button variant="primary" onClick={onGoChat}><MessageSquare size={15} />{tr('去聊天')}</Button></div>}
        </div>
      )}
      {list && list.length > 0 && (() => {
        const columns: Generation[][] = Array.from({ length: cols }, () => []);
        const heights = Array.from({ length: cols }, () => 0);
        for (const g of list) {
          const r = Math.min(2.15, Math.max(0.48, resolveAspectRatio(g.outputs[0], g.params, natRatios[g.id])));
          let best = 0;
          for (let i = 1; i < cols; i++) if (heights[i] < heights[best]) best = i;
          columns[best].push(g);
          heights[best] += 1 / r + 0.34;
        }
        return (
          <div className="flex items-start gap-5 max-sm:gap-4">
            {columns.map((col, ci) => (
              <div key={ci} className="flex-1 min-w-0 flex flex-col gap-5 max-sm:gap-4">
                {col.map(g => {
                  const shared = isShared(g);
                  const done = g.status === 'succeeded';
                  const busy = g.status === 'queued' || g.status === 'running';
                  const on = picked.has(g.id);
                  const r = Math.min(2.15, Math.max(0.48, resolveAspectRatio(g.outputs[0], g.params, natRatios[g.id])));
                  return (
                    <div key={g.id} className={cx('group relative rounded-2xl border bg-[var(--lx-surface)] overflow-hidden transition-shadow hover:shadow-md', on ? 'border-[var(--lx-accent)] ring-2 ring-[var(--lx-accent)]' : 'border-[var(--lx-border)]')}>
                      <button type="button" className="block w-full text-left" aria-label={g.prompt}
                        onClick={() => { if (picking && !shared) toggle(g.id); else if (done) setOpen(g); }}>
                        <Thumb
                          g={g}
                          className="w-full"
                          style={{ aspectRatio: String(r) }}
                          fit="contain"
                          onNaturalRatio={nr => setNatRatios(prev => (prev[g.id] && Math.abs(prev[g.id] - nr) < 0.01 ? prev : { ...prev, [g.id]: nr }))}
                        />
                        <span className="block px-3.5 pt-3 pb-3.5"><span className="block text-[13.5px] leading-snug line-clamp-2 break-words">{g.prompt}</span>
                          <span className="block mt-1.5 text-[12px] text-[var(--lx-text-3)]">{g.kind === 'video' ? tr('视频') : tr('图片')} · {when(g.createdAt)}</span></span>
                      </button>
                      {picking && !shared && <span className={cx('absolute left-2.5 top-2.5 grid place-items-center h-6 w-6 rounded-full border-2 pointer-events-none', on ? 'bg-[var(--lx-accent)] border-[var(--lx-accent)] text-[var(--lx-accent-fg)]' : 'bg-black/30 border-white')}>{on && <Check size={14} strokeWidth={3} />}</span>}
                      {!picking && (
                        <div className={cx('absolute right-2 top-2 flex gap-1.5 transition-opacity', done ? 'opacity-0 group-hover:opacity-100 focus-within:opacity-100 max-md:opacity-100' : '')}>
                          {busy && <button type="button" className={iconBtn} aria-label={tr('取消')} title={tr('取消')} onClick={() => act(g, 'cancel')}><X size={15} /></button>}
                          {(g.status === 'failed' || g.status === 'canceled') && !shared && <button type="button" className={iconBtn} aria-label={tr('重试')} title={tr('重试')} onClick={() => act(g, 'retry')}><RotateCcw size={15} /></button>}
                          {done && g.outputs[0] && <button type="button" className={iconBtn} aria-label={tr('下载')} title={tr('下载')} onClick={() => downloadOutput(g, g.outputs[0])}><Download size={15} /></button>}
                          {done && !shared && g.kind === 'image' && onReuse && <button type="button" className={iconBtn} aria-label={tr('用此提示词再生成')} title={tr('用此提示词再生成')} onClick={() => reuse(g)}><RotateCcw size={15} /></button>}
                          {!shared && !busy && <button type="button" className={iconBtn} aria-label={tr('删除')} title={tr('删除')} onClick={() => setAskDel([g.id])}><Trash2 size={15} /></button>}
                        </div>
                      )}
                    </div>
                  );
                })}
              </div>
            ))}
          </div>
        );
      })()}
      {more && <div className="mt-6 text-center"><Button disabled={moreBusy} onClick={loadMore}>{moreBusy ? tr('加载中…') : tr('加载更多')}</Button></div>}
      {open && <Preview g={open} onClose={() => setOpen(null)} onChanged={load} onReuse={open.kind === 'image' && onReuse ? reuse : undefined} />}
      {askDel && <ConfirmDelete count={askDel.length} busy={deleting} onYes={doDelete} onNo={() => !deleting && setAskDel(null)} />}
    </>
  );
  if (embedded) return content;
  return <PageShell title={tr('图片')} onOpenSidebar={onOpenSidebar} actions={actions}>{content}</PageShell>;
}

/** 对话里内联显示一次生成：按目标/真实宽高比排布（零 1:1 裁切与发糊），进行中展示月晕柔光画布，完成后原图清晰显影 */
export function GenerationInline({ id, onReuse }: { id: string; onReuse?: (g: Generation) => void }) {
  const [g, setG] = useState<Generation | null>(null);
  const [openIdx, setOpenIdx] = useState<number | null>(null);
  const [deleted, setDeleted] = useState(false);
  const [natRatios, setNatRatios] = useState<Record<number, number>>({});
  const load = useCallback(() => {
    api<Generation>(`/generations/${id}`).then(setG).catch(e => {
      if (e instanceof ApiError && e.status === 404) setDeleted(true);
    });
  }, [id]);
  useEffect(load, [load]);
  useEffect(() => {
    if (!g || (g.status !== 'queued' && g.status !== 'running')) return;
    const t = setInterval(load, 2500);
    return () => clearInterval(t);
  }, [g, load]);
  if (deleted) {
    return <div className="text-[12.5px] text-[var(--lx-text-3)] italic">{tr('该生成作品已删除')}</div>;
  }
  if (!g) {
    return (
      <div className="relative overflow-hidden rounded-2xl border border-[var(--lx-border)] max-w-full" style={inlineFrameStyle(1)}>
        <GeneratingVeil label={tr('绘制中…')} />
      </div>
    );
  }
  const multi = g.outputs.length > 1;
  const pendingRatio = resolveAspectRatio(null, g.params);
  return (
    <>
      <div className="flex flex-wrap items-start gap-2.5">
        {g.status === 'succeeded' ? g.outputs.map((o, i) => {
          const r = resolveAspectRatio(o, g.params, natRatios[o.idx]);
          return (
            <button
              key={o.idx}
              type="button"
              onClick={() => setOpenIdx(i)}
              style={inlineFrameStyle(r, multi)}
              className="group relative block shrink-0 max-w-full rounded-2xl overflow-hidden border border-[var(--lx-border)] bg-[var(--lx-card)] transition-transform duration-200 ease-[var(--lx-ease-out)] active:scale-[0.985]"
              aria-label={g.prompt}
            >
              <Thumb
                g={{ ...g, outputs: [o] }}
                fullRes
                fit="contain"
                onNaturalRatio={nr => setNatRatios(prev => (prev[o.idx] && Math.abs(prev[o.idx] - nr) < 0.01 ? prev : { ...prev, [o.idx]: nr }))}
                className="w-full h-full transition-transform duration-300 ease-[var(--lx-ease-out)] group-hover:scale-[1.015]"
              />
            </button>
          );
        }) : (
          <Thumb
            g={g}
            style={inlineFrameStyle(pendingRatio, false)}
            className="rounded-2xl border border-[var(--lx-border)] max-w-full"
          />
        )}
      </div>
      {openIdx !== null && (
        <Preview
          g={g}
          initialIdx={openIdx}
          onClose={() => setOpenIdx(null)}
          onChanged={load}
          onReuse={g.kind === 'image' ? onReuse : undefined}
          onDeleted={() => setDeleted(true)}
        />
      )}
    </>
  );
}
