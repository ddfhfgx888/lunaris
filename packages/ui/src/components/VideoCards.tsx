// 聊天里的视频附件卡片（处理中 / 完成 / 失败、时长、帧缩略图与时间戳）与 media_link 的链接卡片（标题、作者、封面、时长）。
import { tr } from '../i18n';
import { useEffect, useState } from 'react';
import { AlertTriangle, Film, Link2, Loader2 } from 'lucide-react';
import { api, getHost } from '../lib/api';
import type { FileRef, LinkCard } from '../lib/tree';
import { useAuthedUrl } from './Gallery';

export const isVideoFile = (f: FileRef) => /^video\//i.test(f.mime || '');

/** 毫秒 → mm:ss / h:mm:ss（与服务端时间戳写法一致） */
export function fmtTS(ms?: number | null) {
  if (ms == null || ms < 0) return '';
  const s = Math.floor(ms / 1000), h = Math.floor(s / 3600), m = Math.floor((s % 3600) / 60), sec = s % 60;
  return h > 0 ? `${h}:${String(m).padStart(2, '0')}:${String(sec).padStart(2, '0')}` : `${String(m).padStart(2, '0')}:${String(sec).padStart(2, '0')}`;
}

type VideoJob = {
  id: string; status: 'queued' | 'running' | 'done' | 'failed' | 'canceled'; stage: string; progress: number; duration?: string; durationMs?: number | null;
  frames: { n: number; t: number; ts: string; url: string }[]; transcript?: { chars: number; source?: string } | null;
  error?: { code: string; message: string } | null; warnings?: string[];
};

const STAGE: Record<string, string> = { probe: tr('读取信息'), media: tr('抽取画面与音轨'), transcribe: tr('转写语音'), summary: tr('生成摘要'), link: tr('解析链接') };

function Thumb({ url, ts }: { url: string; ts: string }) {
  const src = useAuthedUrl(url);
  return (
    <figure className="shrink-0 flex flex-col items-center gap-0.5">
      <div className="w-[88px] h-[50px] rounded-md overflow-hidden bg-[var(--lx-hover)]">{src && <img src={src} alt={tr('视频画面 {0}', ts)} className="w-full h-full object-cover" />}</div>
      <figcaption className="text-[10px] text-[var(--lx-text-3)] tabular-nums">{ts}</figcaption>
    </figure>
  );
}

/** 用户消息里的视频附件：按文件查视频任务，处理中每 2 秒刷新一次 */
export function VideoAttachment({ file }: { file: FileRef }) {
  const [job, setJob] = useState<VideoJob | null>(null);
  const [off, setOff] = useState(false);
  useEffect(() => {
    let alive = true, timer: ReturnType<typeof setTimeout> | undefined;
    let emptyTries = 0, errTries = 0;
    const tick = () => {
      api<{ data: VideoJob[]; available: boolean }>(`/videos?fileId=${encodeURIComponent(file.id)}`).then(r => {
        if (!alive) return;
        errTries = 0;
        const j = r.data[0] ?? null;
        const isOff = !j && !r.available;
        setJob(j); setOff(isOff);
        // 视频理解未开启（总开关关闭或媒体组件不可用）或连续多次无任务：停止轮询避免后台空转
        if (!isOff && j && (j.status === 'queued' || j.status === 'running')) {
          emptyTries = 0;
          timer = setTimeout(tick, 2000);
        } else if (!isOff && !j && ++emptyTries <= 5) {
          timer = setTimeout(tick, 4000);
        }
      }).catch(() => {
        if (alive && ++errTries <= 5) timer = setTimeout(tick, Math.min(30000, 5000 * errTries));
      });
    };
    tick();
    return () => { alive = false; if (timer) clearTimeout(timer); };
  }, [file.id]);
  const st = job?.status;
  return (
    <div className="flex flex-col gap-2 p-2.5 rounded-xl border border-[var(--lx-border)] bg-[var(--lx-surface)] max-w-[min(440px,80vw)]" aria-label={tr('视频 {0}', file.name)}>
      <div className="flex items-center gap-2 text-sm min-w-0">
        <Film size={15} className="shrink-0 text-[var(--lx-text-2)]" aria-hidden />
        <span className="truncate font-medium">{file.name}</span>
        {job?.duration && <span className="text-xs text-[var(--lx-text-3)] tabular-nums shrink-0">{job.duration}</span>}
      </div>
      <div className="text-xs text-[var(--lx-text-2)] flex items-center gap-1.5" role="status">
        {off ? tr('视频理解未开启，模型只能看到文件名')
          : !job ? <><Loader2 size={12} className="animate-spin" />{tr('等待处理…')}</>
          : st === 'queued' ? <><Loader2 size={12} className="animate-spin" />{tr('排队中…')}</>
          : st === 'running' ? <><Loader2 size={12} className="animate-spin" />{STAGE[job.stage] ?? tr('处理中')} {job.progress}%</>
          : st === 'done' ? tr('已就绪 · {0} 帧{1}', job.frames.length, job.transcript ? tr(' · 转写 {0} 字', job.transcript.chars) : tr(' · 无字幕'))
          : <><AlertTriangle size={12} className="text-[var(--lx-warning)]" />{job.error?.message ?? tr('处理失败')}</>}
      </div>
      {st === 'done' && job && job.frames.length > 0 && (
        <div className="flex gap-1.5 overflow-x-auto pb-0.5">{job.frames.slice(0, 12).map(f => <Thumb key={f.n} url={f.url} ts={f.ts} />)}</div>
      )}
      {st === 'done' && job?.warnings && job.warnings.length > 0 && <div className="text-[11px] text-[var(--lx-text-3)]">{job.warnings.join(tr('；'))}</div>}
    </div>
  );
}

/** media_link 的链接卡片：封面、标题、作者、时长、平台；点击用系统浏览器打开原链接 */
export function LinkCardView({ link }: { link: LinkCard }) {
  const url = /^https?:\/\//i.test(link.url ?? '') ? link.url! : '';
  const cover = /^https:\/\//i.test(link.cover ?? '') ? link.cover : '';
  const dur = link.durationSec ? fmtTS(link.durationSec * 1000) : '';
  return (
    <a href={url || undefined} onClick={e => { e.preventDefault(); if (url) getHost().openExternal(url); }}
      className="flex gap-3 p-2.5 max-w-[min(440px,85vw)] border border-[var(--lx-border)] bg-[var(--lx-surface)] hover:bg-[var(--lx-hover)] transition"
      style={{ borderRadius: 'var(--lx-radius-card)' }} title={link.title || url}>
      <div className="relative shrink-0 w-[112px] h-[63px] rounded-md overflow-hidden bg-[var(--lx-hover)] grid place-items-center">
        {cover ? <img src={cover} alt="" referrerPolicy="no-referrer" loading="lazy" className="w-full h-full object-cover" /> : <Link2 size={20} className="text-[var(--lx-text-3)]" aria-hidden />}
        {dur && <span className="absolute right-1 bottom-1 text-[10px] px-1 rounded bg-black/70 text-white tabular-nums">{dur}</span>}
      </div>
      <div className="min-w-0 flex flex-col gap-0.5">
        <span className="text-sm font-medium line-clamp-2">{link.title || url || tr('链接')}</span>
        <span className="text-xs text-[var(--lx-text-2)] truncate">{[link.platformName ?? link.platform, link.author, link.published].filter(Boolean).join(' · ')}</span>
        {link.status && link.status !== 'done' && <span className="text-[11px] text-[var(--lx-text-3)]">{link.status === 'failed' ? tr('画面处理失败') : tr('画面处理中…')}</span>}
      </div>
    </a>
  );
}
