// 头像裁剪：纯 Canvas 实现（不引入第三方库）。
// 打开时自动缩放为“刚好铺满取景框、居中”；可拖动调整范围，滚轮 / 双指 / 滑块 / 键盘缩放，圆形或方形取景框，实时预览。
// 确定后在本地裁出正方形，输出 ≤512×512 的 WebP（浏览器不支持时 PNG），上传到 POST /me/avatar；服务端还会再校验与重编码。
import { tr } from '../i18n';
import { useCallback, useEffect, useRef, useState } from 'react';
import { Circle, Minus, Plus, RotateCcw, Square } from 'lucide-react';
import { ApiError, apiUpload } from '../lib/api';
import { Button } from './Button';
import { Modal, cx } from './ui';

const OUT = 512;      // 输出最大边长
const MAX_ZOOM = 6;   // 相对“铺满”的最大放大倍数
const MAX_INPUT = 20 << 20; // 本地可打开的原图上限（裁剪后很小，上传不会超 5MB）

type Img = { src: CanvasImageSource; w: number; h: number; close?: () => void };

async function loadImage(file: File): Promise<Img> {
  // createImageBitmap 会按 EXIF 方向摆正手机照片
  if (typeof createImageBitmap === 'function') {
    try {
      const b = await createImageBitmap(file, { imageOrientation: 'from-image' } as ImageBitmapOptions);
      return { src: b, w: b.width, h: b.height, close: () => b.close() };
    } catch { /* 走 <img> 兜底 */ }
  }
  const url = URL.createObjectURL(file);
  try {
    const el = new Image();
    el.decoding = 'async';
    el.src = url;
    await el.decode();
    return { src: el, w: el.naturalWidth, h: el.naturalHeight, close: () => URL.revokeObjectURL(url) };
  } catch (e) { URL.revokeObjectURL(url); throw e; }
}

/** 选好文件后打开裁剪框；onDone 收到新的 avatarUrl */
export function AvatarCropper({ file, onClose, onDone }: { file: File; onClose: () => void; onDone: (avatarUrl: string) => void }) {
  const [img, setImg] = useState<Img | null>(null);
  const [err, setErr] = useState('');
  const [busy, setBusy] = useState(false);
  const [round, setRound] = useState(true);
  const [stage, setStage] = useState(() => Math.min(320, Math.max(220, (typeof window !== 'undefined' ? window.innerWidth : 400) - 80)));
  const M = 20;              // 取景框到画布边缘的留白（框外的图片半透明显示）
  const F = stage - 2 * M;   // 取景框边长
  // 视图状态：zoom（相对铺满的倍数，≥1）与图片中心在画布里的位置
  const [view, setView] = useState({ zoom: 1, cx: stage / 2, cy: stage / 2 });
  const canvasRef = useRef<HTMLCanvasElement>(null);
  const p64 = useRef<HTMLCanvasElement>(null);
  const p32 = useRef<HTMLCanvasElement>(null);

  useEffect(() => {
    let alive = true, loaded: Img | null = null;
    if (!/^image\/(png|jpeg|webp|gif)$/.test(file.type)) { setErr(tr('请选择 PNG、JPEG、WebP 或 GIF 图片')); return; }
    if (file.size > MAX_INPUT) { setErr(tr('图片太大（不超过 20MB）')); return; }
    loadImage(file).then(i => { loaded = i; if (alive) setImg(i); else i.close?.(); }).catch(() => alive && setErr(tr('无法读取这张图片')));
    return () => { alive = false; loaded?.close?.(); };
  }, [file]);
  useEffect(() => {
    const on = () => setStage(Math.min(320, Math.max(220, window.innerWidth - 80)));
    window.addEventListener('resize', on);
    return () => window.removeEventListener('resize', on);
  }, []);

  const base = img ? F / Math.min(img.w, img.h) : 1; // “铺满”时的缩放
  /** 让图片始终盖住取景框 */
  const clamp = useCallback((v: { zoom: number; cx: number; cy: number }) => {
    if (!img) return v;
    const zoom = Math.min(MAX_ZOOM, Math.max(1, v.zoom));
    const s = base * zoom, w = img.w * s, h = img.h * s;
    const cx = Math.min(M + w / 2, Math.max(M + F - w / 2, v.cx));
    const cy = Math.min(M + h / 2, Math.max(M + F - h / 2, v.cy));
    return { zoom, cx, cy };
  }, [img, base, F]);
  const autoFit = useCallback(() => setView({ zoom: 1, cx: stage / 2, cy: stage / 2 }), [stage]);
  useEffect(() => { autoFit(); }, [img, stage, autoFit]);

  /** 以画布上的点 (px, py) 为中心缩放 */
  const zoomAt = useCallback((next: number, px = stage / 2, py = stage / 2) => {
    setView(v => {
      const z = Math.min(MAX_ZOOM, Math.max(1, next));
      const k = z / v.zoom;
      return clamp({ zoom: z, cx: px - (px - v.cx) * k, cy: py - (py - v.cy) * k });
    });
  }, [clamp, stage]);

  // 取景框内对应的原图区域
  const srcRect = () => {
    const s = base * view.zoom;
    const left = view.cx - (img!.w * s) / 2, top = view.cy - (img!.h * s) / 2;
    return { sx: (M - left) / s, sy: (M - top) / s, sw: F / s };
  };

  // 绘制主画布与预览
  useEffect(() => {
    const c = canvasRef.current;
    if (!c || !img) return;
    const dpr = window.devicePixelRatio || 1;
    c.width = stage * dpr; c.height = stage * dpr;
    const g = c.getContext('2d')!;
    g.setTransform(dpr, 0, 0, dpr, 0, 0);
    g.clearRect(0, 0, stage, stage);
    const s = base * view.zoom, w = img.w * s, h = img.h * s;
    g.imageSmoothingQuality = 'high';
    g.drawImage(img.src, view.cx - w / 2, view.cy - h / 2, w, h);
    // 取景框外压暗
    g.save();
    g.fillStyle = 'rgba(0,0,0,0.55)';
    g.beginPath();
    g.rect(0, 0, stage, stage);
    if (round) g.arc(stage / 2, stage / 2, F / 2, 0, Math.PI * 2, true);
    else { g.moveTo(M, M); g.lineTo(M, M + F); g.lineTo(M + F, M + F); g.lineTo(M + F, M); g.closePath(); }
    g.fill('evenodd');
    g.strokeStyle = 'rgba(255,255,255,0.9)';
    g.lineWidth = 1.5;
    g.beginPath();
    if (round) g.arc(stage / 2, stage / 2, F / 2, 0, Math.PI * 2); else g.rect(M, M, F, F);
    g.stroke();
    g.restore();
    const { sx, sy, sw } = srcRect();
    for (const [ref, size] of [[p64, 64], [p32, 32]] as const) {
      const pc = ref.current;
      if (!pc) continue;
      pc.width = size * dpr; pc.height = size * dpr;
      const pg = pc.getContext('2d')!;
      pg.imageSmoothingQuality = 'high';
      pg.drawImage(img.src, sx, sy, sw, sw, 0, 0, size * dpr, size * dpr);
    }
  });

  // 拖动与双指缩放（Pointer Events，鼠标 / 触屏 / 触控笔统一处理）
  const pts = useRef(new Map<number, { x: number; y: number }>());
  const pinch = useRef<{ d: number; zoom: number } | null>(null);
  const local = (e: React.PointerEvent | PointerEvent) => {
    const r = canvasRef.current!.getBoundingClientRect();
    return { x: e.clientX - r.left, y: e.clientY - r.top };
  };
  const onDown = (e: React.PointerEvent) => {
    (e.target as Element).setPointerCapture(e.pointerId);
    pts.current.set(e.pointerId, local(e));
    if (pts.current.size === 2) {
      const [a, b] = [...pts.current.values()];
      pinch.current = { d: Math.hypot(a.x - b.x, a.y - b.y), zoom: view.zoom };
    }
  };
  const onMove = (e: React.PointerEvent) => {
    const prev = pts.current.get(e.pointerId);
    if (!prev) return;
    const cur = local(e);
    pts.current.set(e.pointerId, cur);
    if (pts.current.size >= 2 && pinch.current) {
      const [a, b] = [...pts.current.values()];
      const d = Math.hypot(a.x - b.x, a.y - b.y);
      zoomAt(pinch.current.zoom * (d / Math.max(1, pinch.current.d)), (a.x + b.x) / 2, (a.y + b.y) / 2);
    } else {
      setView(v => clamp({ ...v, cx: v.cx + cur.x - prev.x, cy: v.cy + cur.y - prev.y }));
    }
  };
  const onUp = (e: React.PointerEvent) => {
    pts.current.delete(e.pointerId);
    if (pts.current.size < 2) pinch.current = null;
  };
  // 滚轮缩放：React 的 onWheel 是被动监听，不能 preventDefault，这里手动挂
  useEffect(() => {
    const c = canvasRef.current;
    if (!c) return;
    const on = (e: WheelEvent) => {
      e.preventDefault();
      const r = c.getBoundingClientRect();
      setView(v => {
        const z = Math.min(MAX_ZOOM, Math.max(1, v.zoom * Math.exp(-e.deltaY * 0.0015)));
        const px = e.clientX - r.left, py = e.clientY - r.top, k = z / v.zoom;
        return clamp({ zoom: z, cx: px - (px - v.cx) * k, cy: py - (py - v.cy) * k });
      });
    };
    c.addEventListener('wheel', on, { passive: false });
    return () => c.removeEventListener('wheel', on);
  }, [clamp, img]);
  const onKey = (e: React.KeyboardEvent) => {
    const step = e.shiftKey ? 20 : 5;
    const mv: Record<string, [number, number]> = { ArrowLeft: [step, 0], ArrowRight: [-step, 0], ArrowUp: [0, step], ArrowDown: [0, -step] };
    if (mv[e.key]) { e.preventDefault(); setView(v => clamp({ ...v, cx: v.cx + mv[e.key][0], cy: v.cy + mv[e.key][1] })); }
    else if (e.key === '+' || e.key === '=') { e.preventDefault(); zoomAt(view.zoom * 1.1); }
    else if (e.key === '-') { e.preventDefault(); zoomAt(view.zoom / 1.1); }
    else if (e.key === 'Enter') { e.preventDefault(); void save(); }
  };

  async function save() {
    if (!img || busy) return;
    setBusy(true); setErr('');
    try {
      const { sx, sy, sw } = srcRect();
      const side = Math.round(Math.min(OUT, Math.max(64, sw)));
      const c = document.createElement('canvas');
      c.width = side; c.height = side;
      const g = c.getContext('2d')!;
      g.imageSmoothingQuality = 'high';
      g.drawImage(img.src, sx, sy, sw, sw, 0, 0, side, side);
      let blob = await new Promise<Blob | null>(r => c.toBlob(r, 'image/webp', 0.92));
      if (!blob || blob.type !== 'image/webp') blob = await new Promise<Blob | null>(r => c.toBlob(r, 'image/png'));
      if (!blob) throw new Error(tr('无法生成图片'));
      const fd = new FormData();
      fd.append('file', blob, blob.type === 'image/webp' ? 'avatar.webp' : 'avatar.png');
      const r = await apiUpload<{ avatarUrl: string }>('/me/avatar', fd);
      onDone(r.avatarUrl);
    } catch (x) {
      setErr(x instanceof ApiError || x instanceof Error ? x.message : tr('上传失败'));
    } finally { setBusy(false); }
  }

  return (
    <Modal title={tr('调整头像')} onClose={() => { if (!busy) onClose(); }}>
      <div className="flex flex-col items-center gap-4">
        <div className="flex flex-wrap items-end justify-center gap-5">
          <canvas ref={canvasRef} tabIndex={0} role="img" aria-label={tr('头像取景：拖动调整位置，滚轮或双指缩放，方向键微调')}
            onKeyDown={onKey} onPointerDown={onDown} onPointerMove={onMove} onPointerUp={onUp} onPointerCancel={onUp}
            className="rounded-xl bg-[var(--lx-hover)] cursor-grab active:cursor-grabbing outline-none focus-visible:ring-2 focus-visible:ring-[var(--lx-accent)]"
            style={{ width: stage, height: stage, touchAction: 'none' }} />
          <div className="flex flex-col items-center gap-3 pb-1">
            <span className="text-xs text-[var(--lx-text-2)]">{tr('预览')}</span>
            <canvas ref={p64} className={cx('bg-[var(--lx-hover)]', round ? 'rounded-full' : 'rounded-lg')} style={{ width: 64, height: 64 }} aria-hidden="true" />
            <canvas ref={p32} className={cx('bg-[var(--lx-hover)]', round ? 'rounded-full' : 'rounded-md')} style={{ width: 32, height: 32 }} aria-hidden="true" />
          </div>
        </div>
        {!img && !err && <div className="text-sm text-[var(--lx-text-2)]">{tr('正在读取图片…')}</div>}
        <div className="w-full max-w-[340px] flex items-center gap-2">
          <button type="button" aria-label={tr('缩小')} className="grid place-items-center h-8 w-8 rounded-md hover:bg-[var(--lx-hover)] text-[var(--lx-text-2)]" onClick={() => zoomAt(view.zoom / 1.15)}><Minus size={16} /></button>
          <input type="range" aria-label={tr('缩放')} min={1} max={MAX_ZOOM} step={0.01} value={view.zoom} disabled={!img}
            onChange={e => zoomAt(Number(e.target.value))} className="flex-1 accent-[var(--lx-accent)]" />
          <button type="button" aria-label={tr('放大')} className="grid place-items-center h-8 w-8 rounded-md hover:bg-[var(--lx-hover)] text-[var(--lx-text-2)]" onClick={() => zoomAt(view.zoom * 1.15)}><Plus size={16} /></button>
        </div>
        <div className="flex flex-wrap items-center justify-center gap-2">
          <div className="inline-flex p-0.5 rounded-lg bg-[var(--lx-hover)]" role="radiogroup" aria-label={tr('取景框形状')}>
            {([[true, tr('圆形'), <Circle key="c" size={14} />], [false, tr('方形'), <Square key="s" size={14} />]] as const).map(([v, t, icon]) => (
              <button key={t} type="button" role="radio" aria-checked={round === v} onClick={() => setRound(v)}
                className={cx('inline-flex items-center gap-1.5 px-3 h-8 text-[13px] rounded-md', round === v ? 'bg-[var(--lx-surface)] shadow-sm' : 'text-[var(--lx-text-2)]')}>{icon}{t}</button>
            ))}
          </div>
          <Button size="sm" onClick={autoFit} disabled={!img}><RotateCcw size={14} />{tr('自动适配')}</Button>
        </div>
        <p className="text-xs text-[var(--lx-text-2)] text-center">{tr('拖动调整范围，滚轮、双指或滑块缩放。头像在各处以圆形显示，保存为 512×512 正方形。')}</p>
        {err && <div className="text-sm text-[var(--lx-danger)]" role="alert">{err}</div>}
        <div className="w-full flex justify-end gap-2">
          <Button onClick={onClose} disabled={busy}>{tr('取消')}</Button>
          <Button variant="primary" onClick={() => void save()} disabled={!img || busy}>{busy ? tr('上传中…') : tr('保存头像')}</Button>
        </div>
      </div>
    </Modal>
  );
}
