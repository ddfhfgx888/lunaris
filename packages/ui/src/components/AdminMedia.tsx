// 管理后台 → 视频理解：开关与组件状态、处理任务、处理位置 / 单价 / 参数 / 链接网站。单个视频时长在“套餐”里设置。
import { tr } from '../i18n';
import { safeHttpUrl } from '../lib/safeUrl';
import { useState } from 'react';
import { RefreshCw } from 'lucide-react';
import { api } from '../lib/api';
import { showToast } from '../lib/copy';
import { currencySymbol } from '../lib/money';
import { useSubPage } from '../lib/adminNav';
import {
  Banner, CheckRow, confirmAction, Copyable, count, DangerButton, DataTable, errText, Field, FieldGrid, FilterSelect, FormSection, KeyValue, Loaded, MiniTable, Money, moneyBrief, NumberInput, PageActions, runAction, SaveBar, SaveRow, Section, Segmented, Sheet, StatRow, StatTile, StatusBadge, SwitchRow, Tabs, TextInput, Toolbar, useData, useDraft, When, type Column, type Tone,
} from './AdminUi';
import { Button } from './Button';

type Tool = { path: string; version: string; ok: boolean };
type MediaStatus = {
  enabled: boolean; runtimeReady: boolean; linkRuntimeReady: boolean; available: boolean; unavailableReason: string; mode: 'local' | 'remote'; linkAvailable: boolean; detectedAt: string; ffmpeg: Tool; ffprobe: Tool; ytdlp: Tool;
  worker: { mode: string; tokenSet: boolean; tokenHint?: string; tokenAt?: string; lastSeenAt?: string | null; lastWorker?: string }; settings: Record<string, unknown>; pricing: { pricePerMinute: number; currency: string; default: number };
  platforms: { id: string; name: string; hosts: string[]; enabled: boolean; defaultOn: boolean; kind: string }[]; queue: { queued: number; running: number; done24h: number; failed24h: number };
};
type Job = { id: string; createdAt: string; email: string; sourceKind: string; platform?: string; url?: string; title?: string; durationMs?: number; status: string; progress?: number; attempts: number; costAmount?: number; workerId?: string; error?: { message: string; code: string } | null };

const STATUS: Record<string, readonly [Tone, string]> = { queued: ['neutral', tr('排队')], running: ['info', tr('处理中')], done: ['success', tr('完成')], failed: ['danger', tr('失败')], canceled: ['neutral', tr('已取消')] };
const KIND: Record<string, string> = { upload: tr('上传'), file: tr('对话附件'), link: tr('链接') };
const length = (v?: number) => (v ? `${Math.floor(v / 60000)}:${String(Math.floor(v / 1000) % 60).padStart(2, '0')}` : '—');

export function MediaAdmin() {
  const [view, setView] = useSubPage(['status', 'jobs', 'settings'] as const);
  const state = useData<MediaStatus>('/platform/media');
  return (
    <>
      <Tabs label={tr('视频理解')} value={view} onChange={setView} items={[{ id: 'status', label: tr('状态') }, { id: 'jobs', label: tr('处理记录') }, { id: 'settings', label: tr('处理设置') }]} />
      <Loaded state={state} lines={8}>{st => (view === 'status' ? <Status st={st} reload={state.reload} /> : view === 'jobs' ? <Jobs queue={st.queue} /> : <SettingsView st={st} reload={state.reload} />)}</Loaded>
    </>
  );
}

function Status({ st, reload }: { st: MediaStatus; reload: () => void }) {
  const [busy, setBusy] = useState(false);
  async function toggle(on: boolean) {
    const ok = await confirmAction(on ? { action: tr('打开视频理解'), target: tr('用户可以上传视频，对话里的视频附件和视频链接也会自动处理。'), effects: [tr('按视频时长收费，现在是每分钟 {0}。', moneyBrief(st.pricing.pricePerMinute))], danger: false }
      : { action: tr('关闭视频理解'), target: tr('用户不能再上传视频，对话里的视频附件只显示文件名。'), effects: [tr('已经处理好的内容会保留。')], danger: false });
    if (ok && await runAction(() => api('/platform/settings/video_understanding', 'PUT', { enabled: on }), on ? tr('已打开') : tr('已关闭'))) reload();
  }
  async function detect() { setBusy(true); if (await runAction(() => api('/platform/media/detect', 'POST'), tr('已重新检查'))) reload(); setBusy(false); }
  const ok = (v: boolean, yes = tr('可以使用'), no = tr('不能使用')) => <StatusBadge tone={v ? 'success' : 'danger'}>{v ? yes : no}</StatusBadge>;
  return (
    <>
      {st.enabled && !st.available && <Banner tone="danger" title={tr('已经打开，但还不能处理视频。')}>{st.unavailableReason}</Banner>}
      {!st.enabled && st.runtimeReady && <Banner tone="info" title={tr('服务器已经准备好。')}>{tr('打开下面的开关，用户就能使用。')}</Banner>}
      <Section><SwitchRow label={tr('让用户使用视频理解')} help={tr('包括上传视频、对话里的视频附件和视频链接。和“生成视频”是两个功能。')} checked={st.enabled} onChange={v => void toggle(v)} /></Section>
      <Section title={tr('需要的程序')} actions={<Button size="sm" disabled={busy} onClick={() => void detect()}><RefreshCw size={14} />{busy ? tr('正在检查…') : tr('重新检查')}</Button>}>
        <MiniTable label={tr('需要的程序')} head={[tr('程序'), tr('用途'), tr('状态'), tr('版本'), tr('位置')]} rows={([['ffmpeg', tr('截取画面和声音'), st.ffmpeg], ['ffprobe', tr('读取时长和格式'), st.ffprobe], ['yt-dlp', tr('读取视频链接'), st.ytdlp]] as const).map(([n, use, t]) => [<span key="n" className="font-mono">{n}</span>, use, ok(t.ok, tr('已找到'), tr('没找到')), t.version || '—', <span key="p" className="font-mono text-xs break-all">{t.path || '—'}</span>])} />
        <p className="text-xs text-[var(--lx-text-2)] mt-3 leading-relaxed">{tr('没有 yt-dlp 时，只有视频链接不能用。')} {st.mode === 'remote' && tr('现在由另一台服务器处理，ffmpeg 要装在那台服务器上。')} {tr('检查时间：')}<When at={st.detectedAt} /></p>
      </Section>
    </>
  );
}

function Jobs({ queue }: { queue: MediaStatus['queue'] }) {
  const [status, setStatus] = useState('');
  const [open, setOpen] = useState<Job | null>(null);
  const { data, err, loading, reload } = useData<{ data: Job[] }>(`/platform/media/jobs${status ? `?status=${status}` : ''}`);
  const badge = (j: Job) => { const s = STATUS[j.status] ?? ['neutral', j.status]; return <StatusBadge tone={s[0]} title={j.error?.message}>{s[1]}{j.status === 'running' && ` ${j.progress ?? 0}%`}</StatusBadge>; };
  const columns: Column<Job>[] = [
    { key: 't', header: tr('视频'), mobile: 'title', cell: j => <span className="block max-w-[320px] truncate" title={j.title || j.url}>{j.title || j.url || tr('没有标题')}</span> },
    { key: 'k', header: tr('来源'), hideBelow: 'lg', cell: j => [KIND[j.sourceKind] ?? j.sourceKind, j.platform].filter(Boolean).join(tr('，')) },
    { key: 'u', header: tr('用户'), cell: j => j.email || '—' },
    { key: 'd', header: tr('时长'), align: 'right', cell: j => length(j.durationMs) },
    { key: 'c', header: tr('费用'), align: 'right', cell: j => <Money v={j.costAmount ?? 0} /> },
    { key: 'at', header: tr('时间'), cell: j => <When at={j.createdAt} /> },
    { key: 's', header: tr('状态'), mobile: 'badge', cell: badge },
  ];
  return (
    <>
      <PageActions><Button size="sm" onClick={reload}><RefreshCw size={14} />{tr('刷新')}</Button></PageActions>
      <StatRow><StatTile label={tr('排队')} value={count(queue.queued)} /><StatTile label={tr('处理中')} value={count(queue.running)} /><StatTile label={tr('24 小时内完成')} value={count(queue.done24h)} /><StatTile label={tr('24 小时内失败')} value={count(queue.failed24h)} tone={queue.failed24h ? 'danger' : undefined} onClick={queue.failed24h ? () => setStatus('failed') : undefined} /></StatRow>
      <Section flush>
        <Toolbar><FilterSelect label={tr('状态')} value={status} onChange={setStatus} options={[['', tr('全部')], ...Object.entries(STATUS).map(([k, v]) => [k, v[1]] as const)]} /></Toolbar>
        <DataTable label={tr('处理记录')} columns={columns} rows={data?.data} rowKey={j => j.id} loading={loading} error={err} onRetry={reload} onRowClick={setOpen} empty={{ title: status ? tr('没有符合条件的记录') : tr('还没有处理过视频') }} />
      </Section>
      {open && <Sheet title={open.title || tr('没有标题')} badge={badge(open)} onClose={() => setOpen(null)}>
        {open.error && <Banner tone="danger" title={open.error.message}>{tr('错误代码：{0}', open.error.code)}</Banner>}
        <KeyValue items={[[tr('用户'), open.email || '—'], [tr('来源'), [KIND[open.sourceKind] ?? open.sourceKind, open.platform].filter(Boolean).join(tr('，'))], !!open.url && [tr('链接'), safeHttpUrl(open.url) ? <a key="l" href={safeHttpUrl(open.url)} target="_blank" rel="noopener noreferrer" className="text-[var(--lx-link)] underline-offset-4 hover:underline break-all">{open.url}</a> : <span key="l" className="break-all">{open.url}</span>], [tr('时长'), length(open.durationMs)], [tr('费用'), <Money key="c" v={open.costAmount ?? 0} />], [tr('尝试次数'), count(open.attempts)], !!open.workerId && [tr('处理的服务器'), open.workerId], [tr('时间'), <When key="t" at={open.createdAt} />]]} />
      </Sheet>}
    </>
  );
}

// ---------- 处理设置 ----------

type Num = readonly [key: string, label: string, unit: string, fallback: string, help?: string];
const QUALITY: Num[] = [
  ['maxFrames', tr('每个视频最多截几张画面'), tr('张'), '32', tr('8 到 96。越多越准，也越贵。')], ['frameLongEdge', tr('画面长边'), tr('像素'), '768'],
  ['sceneThreshold', tr('换场景的灵敏度'), '', '0.3', tr('越小截得越多，填 -1 关闭。')], ['waitSeconds', tr('对话里最多等多久'), tr('秒'), '60', tr('0 到 300。超过后先回答，处理继续进行。')], ['hardMaxMinutes', tr('视频最长'), tr('分钟'), '240', tr('任何套餐都不能超过它。')],
];
const LOAD: Num[] = [['concurrency', tr('同时处理几个视频'), tr('个'), '1'], ['threads', tr('每个视频用几个线程'), tr('个'), '2'], ['linkConcurrency', tr('同一网站同时读几个链接'), tr('个'), '1']];
const KEEP: Num[] = [['sourceRetentionHours', tr('原视频'), tr('小时'), '24'], ['assetRetentionDays', tr('画面和文字稿'), tr('天'), '30'], ['linkCacheDays', tr('链接信息'), tr('天'), '7']];
const PATHS = [['ffmpegPath', 'ffmpeg'], ['ffprobePath', 'ffprobe'], ['ytdlpPath', 'yt-dlp']] as const;
type Draft = { nums: Record<string, string>; paths: Record<string, string>; summary: boolean; platforms: Record<string, boolean> };

function SettingsView({ st, reload }: { st: MediaStatus; reload: () => void }) {
  const s = st.settings;
  const d = useDraft<Draft>({
    nums: Object.fromEntries([...QUALITY, ...LOAD, ...KEEP].map(([k]) => [k, s[k] == null ? '' : String(s[k])])), paths: Object.fromEntries(PATHS.map(([k]) => [k, String(s[k] ?? '')])), summary: !!s.summary, platforms: Object.fromEntries(st.platforms.map(p => [p.id, p.enabled])),
  });
  const [saving, setSaving] = useState(false);
  const [err, setErr] = useState('');
  async function save() {
    if (!d.v) return;
    setSaving(true); setErr('');
    const body = { summary: d.v.summary, platforms: d.v.platforms, ...Object.fromEntries(PATHS.map(([k]) => [k, d.v!.paths[k].trim()])), ...Object.fromEntries(Object.entries(d.v.nums).filter(([, v]) => v !== '').map(([k, v]) => [k, Number(v)])) };
    try { await api('/platform/media/settings', 'PUT', body); d.commit(); reload(); } catch (e) { setErr(errText(e, tr('保存失败'))); } finally { setSaving(false); }
  }
  const v = d.v;
  if (!v) return null;
  const fields = (list: Num[]) => <FieldGrid>{list.map(([k, label, unit, fallback, help]) => <Field key={k} label={label} help={help}><NumberInput unit={unit || undefined} step="any" placeholder={fallback} value={v.nums[k]} onChange={e => d.set({ nums: { ...v.nums, [k]: e.target.value } })} /></Field>)}</FieldGrid>;
  return (
    <>
      <Price st={st} reload={reload} />
      <Worker st={st} reload={reload} />
      <Section>
        <FormSection title={tr('处理效果')}>
          {fields(QUALITY)}
          <CheckRow label={tr('同时写摘要和章节')} help={tr('用“标题生成”的默认模型，另外按 token 收费。')} checked={v.summary} onChange={summary => d.set({ summary })} />
        </FormSection>
        <FormSection title={tr('视频链接')} description={tr('只处理勾选的网站。抖音、小红书、微博、X 经常要登录才能看，容易失败。')}>
          {st.platforms.map(p => <CheckRow key={p.id} label={tr(p.name)} help={p.hosts.join(tr('、'))} checked={!!v.platforms[p.id]} onChange={on => d.set({ platforms: { ...v.platforms, [p.id]: on } })} />)}
        </FormSection>
        <FormSection title={tr('保留多久')} description={tr('到时间后自动删除。')}>{fields(KEEP)}</FormSection>
        <FormSection title={tr('服务器负载')} description={tr('配置低的服务器请保持较小的数。')}>{fields(LOAD)}</FormSection>
        <FormSection title={tr('程序位置')} description={tr('不填就自动查找。')}>{PATHS.map(([k, n]) => <Field key={k} label={n} optional><TextInput className="font-mono" value={v.paths[k]} onChange={e => d.set({ paths: { ...v.paths, [k]: e.target.value } })} placeholder={k === 'ytdlpPath' ? '/usr/local/bin/yt-dlp' : `/usr/bin/${n}`} /></Field>)}</FormSection>
      </Section>
      <SaveBar dirty={d.dirty} saving={saving} error={err} onSave={() => void save()} onReset={() => { d.reset(); setErr(''); }} />
    </>
  );
}

function Price({ st, reload }: { st: MediaStatus; reload: () => void }) {
  const d = useDraft({ price: String(st.pricing.pricePerMinute) });
  const [saving, setSaving] = useState(false);
  async function save() { if (!d.v?.price.trim()) { showToast(tr('请填写单价；要免费请填 0'), 'err'); return; } setSaving(true); if (await runAction(() => api('/platform/media/pricing', 'PUT', { pricePerMinute: Number(d.v?.price) }), tr('已保存'))) { d.commit(); reload(); } setSaving(false); }
  return (
    <Section title={tr('价格')} description={tr('按视频时长从用户额度里扣。语音转文字和摘要另外收费，只读取链接的标题和字幕不收费。')}>
      <form className="flex flex-col gap-3" onSubmit={e => { e.preventDefault(); void save(); }}>
        <Field label={tr('每分钟')} help={tr('默认 {0}{1}。', currencySymbol(), st.pricing.default)} className="max-w-xs"><NumberInput prefix={currencySymbol()} min={0} step="any" required value={d.v?.price ?? ''} onChange={e => d.set({ price: e.target.value })} /></Field>
        <SaveRow dirty={d.dirty} saving={saving} onReset={d.reset} />
      </form>
    </Section>
  );
}

function Worker({ st, reload }: { st: MediaStatus; reload: () => void }) {
  const [token, setToken] = useState('');
  async function setMode(mode: 'local' | 'remote') {
    if (mode === st.mode) return;
    if (!(await confirmAction({ action: tr('更换处理位置'), target: mode === 'remote' ? tr('改由另一台服务器处理视频。') : tr('改由本站所在的服务器处理视频。'), effects: [mode === 'remote' ? tr('那台服务器连上之前，新视频会一直排队。') : tr('本站服务器要装好 ffmpeg，处理时会占用较多 CPU。')], danger: false }))) return;
    if (await runAction(() => api('/platform/media/worker', 'PUT', { mode }), tr('已更换'))) reload();
  }
  async function newToken() {
    if (st.worker.tokenSet && !(await confirmAction({ action: tr('更换令牌'), target: tr('处理视频的那台服务器'), effects: [tr('旧令牌马上失效，换上新令牌之前不能处理视频。')] }))) return;
    if (await runAction(async () => setToken((await api<{ token: string }>('/platform/media/worker/token', 'POST')).token))) reload();
  }
  const w = st.worker;
  return (
    <Section title={tr('在哪里处理')} description={tr('处理视频很占 CPU。配置低的服务器，建议交给另一台。')}>
      <Segmented label={tr('在哪里处理')} value={st.mode} onChange={m => void setMode(m)} items={[['local', tr('本站服务器')], ['remote', tr('另一台服务器')]]} />
      {st.mode === 'remote' && <div className="mt-4 flex flex-col gap-3">
        <KeyValue items={[[tr('令牌'), w.tokenSet ? tr('已设置，末 4 位是 {0}', w.tokenHint ?? '') : tr('没有设置')], w.tokenSet && [tr('生成时间'), <When key="a" at={w.tokenAt} />], [tr('最近连接'), w.lastSeenAt ? <>{w.lastWorker} <When at={w.lastSeenAt} /></> : tr('还没有连接过')]]} />
        {token && <Banner tone="warning" title={tr('新令牌（只显示这一次）：')} onClose={() => setToken('')}><Copyable text={token} /><span className="block">{tr('在那台服务器上运行 lunaris-media-worker，把令牌填到环境变量 LUNARIS_MEDIA_TOKEN。')}</span></Banner>}
        <div>{w.tokenSet ? <DangerButton onClick={() => void newToken()}>{tr('更换令牌')}</DangerButton> : <Button size="sm" onClick={() => void newToken()}>{tr('生成令牌')}</Button>}</div>
        <p className="text-xs text-[var(--lx-text-2)]">{tr('视频链接目前只能由本站服务器处理。')}</p>
      </div>}
    </Section>
  );
}
