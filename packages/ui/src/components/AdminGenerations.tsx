// 管理后台 → 图片与视频：全站生成任务、按天统计、视频生成开关。
import { tr } from '../i18n';
import { useState } from 'react';
import { api } from '../lib/api';
import { confirmAction, count, DangerButton, DataTable, FilterSelect, KeyValue, Money, moneyBrief, percent, runAction, Section, Sheet, SheetSection, StatRow, StatTile, StatusBadge, SwitchRow, Toolbar, useData, useTextFilter, When, type Column, type Tone } from './AdminUi';
import { TrendChart } from './AdminCharts';

type Row = { id: string; kind: 'image' | 'video'; model: string; prompt: string; status: string; progress?: number; error?: string; credits?: number; costAmount?: number; createdAt: string; finishedAt?: string | null; userEmail?: string; outputs?: unknown[] };
type Stats = { totals?: { total: number; succeeded: number; failed: number; credits: number; costAmount?: number }; /** 每天、每个模型一行 */ data?: { date: string; total: number; succeeded: number }[] };
type Settings = { video_generation?: { enabled?: boolean } };

const STATUS: Record<string, readonly [Tone, string]> = { queued: ['neutral', tr('排队')], running: ['info', tr('生成中')], succeeded: ['success', tr('成功')], failed: ['danger', tr('失败')], canceled: ['neutral', tr('已取消')] };
const cost = (r: Row) => r.costAmount ?? r.credits ?? 0;

/** 视频生成总开关的当前值（平台管理员读 settings）；默认关闭 */
export function useVideoEnabled() {
  const { data } = useData<Settings>('/platform/settings');
  return data?.video_generation?.enabled === true;
}

export function GenerationsAdmin() {
  const settings = useData<Settings>('/platform/settings');
  const videoOn = settings.data?.video_generation?.enabled === true;
  const [kind, setKind] = useState('');
  const [status, setStatus] = useState('');
  const [q, setQ] = useState('');
  const [open, setOpen] = useState<Row | null>(null);
  const { data, err, loading, reload } = useData<{ data: Row[] }>(`/platform/generations?limit=100${kind ? `&kind=${kind}` : ''}${status ? `&status=${status}` : ''}`);
  const stats = useData<Stats>('/platform/generations/stats?days=14');
  const t = stats.data?.totals, days = new Map<string, { date: string; succeeded: number; other: number }>();
  for (const r of stats.data?.data ?? []) { const x = days.get(r.date) ?? { date: r.date, succeeded: 0, other: 0 }; x.succeeded += r.succeeded; x.other += r.total - r.succeeded; days.set(r.date, x); }
  const daily = [...days.values()].sort((a, b) => a.date.localeCompare(b.date));
  const rows = useTextFilter(data?.data, q, r => [r.userEmail, r.model, r.prompt]);

  async function setVideo(on: boolean) {
    if (!on && !(await confirmAction({ action: tr('关闭视频生成'), target: tr('用户端和后台都不再出现视频相关的选项。'), effects: [tr('已有的视频会保留。')], danger: false }))) return;
    if (await runAction(() => api('/platform/settings/video_generation', 'PUT', { enabled: on }), on ? tr('已打开视频生成') : tr('已关闭视频生成'))) settings.reload();
  }
  async function remove(r: Row) {
    if (!(await confirmAction({ action: tr('删除记录'), target: r.prompt.slice(0, 80) || r.model, effects: [tr('生成的文件会一起删除，用户的图库里也看不到了。'), tr('不会退还费用。')] }))) return;
    if (await runAction(() => api(`/platform/generations/${r.id}`, 'DELETE'), tr('已删除'))) { setOpen(null); reload(); stats.reload(); }
  }
  const state = (r: Row) => { const s = STATUS[r.status] ?? ['neutral', r.status]; return <StatusBadge tone={s[0]} title={r.error}>{s[1]}{r.status === 'running' && r.progress ? ` ${r.progress}%` : ''}</StatusBadge>; };
  const columns: Column<Row>[] = [
    { key: 'prompt', header: tr('提示词'), mobile: 'title', cell: r => <span className="block max-w-[320px] truncate" title={r.prompt}>{r.prompt || '—'}</span> },
    { key: 'model', header: tr('模型'), cell: r => <>{r.model}<span className="text-[var(--lx-text-2)]">{r.kind === 'video' ? tr('，视频') : ''}</span></> },
    { key: 'user', header: tr('用户'), hideBelow: 'lg', cell: r => r.userEmail ?? '—' },
    { key: 'cost', header: tr('费用'), align: 'right', cell: r => <Money v={cost(r)} /> },
    { key: 'at', header: tr('时间'), cell: r => <When at={r.createdAt} /> },
    { key: 'status', header: tr('状态'), mobile: 'badge', cell: state },
  ];
  return (
    <>
      {t && <StatRow><StatTile label={tr('近 14 天生成')} value={count(t.total)} unit={tr('次')} /><StatTile label={tr('成功率')} value={percent(t.succeeded + t.failed ? t.succeeded / (t.succeeded + t.failed) : null)} /><StatTile label={tr('失败')} value={count(t.failed)} unit={tr('次')} tone={t.failed ? 'danger' : undefined} onClick={t.failed ? () => setStatus('failed') : undefined} /><StatTile label={tr('费用')} value={moneyBrief(t.costAmount ?? t.credits)} /></StatRow>}
      {daily.length > 1 && <Section><TrendChart label={tr('每天生成次数')} data={daily} x="date" format={count} height={170} series={[{ key: 'succeeded', label: tr('成功') }, { key: 'other', label: tr('没有成功') }]} /></Section>}
      <Section flush>
        <Toolbar search={{ value: q, onChange: setQ, placeholder: tr('在下面的记录里搜索') }} onReset={q || kind || status ? () => { setQ(''); setKind(''); setStatus(''); } : undefined}>
          {videoOn && <FilterSelect label={tr('类型')} value={kind} onChange={setKind} options={[['', tr('全部')], ['image', tr('图片')], ['video', tr('视频')]]} />}
          <FilterSelect label={tr('状态')} value={status} onChange={setStatus} options={[['', tr('全部')], ...Object.entries(STATUS).map(([k, v]) => [k, v[1]] as const)]} />
        </Toolbar>
        <DataTable label={tr('生成记录')} columns={columns} rows={rows} rowKey={r => r.id} loading={loading} error={err} onRetry={reload} onRowClick={setOpen} empty={{ title: q || kind || status ? tr('没有符合条件的记录') : tr('还没有生成记录') }} footer={tr('只列出最近 100 条。')} />
      </Section>
      <Section title={tr('视频生成')}>
        <SwitchRow label={tr('让用户生成视频')} help={tr('关闭时，图库、对话、套餐和模型设置里都不出现视频。')} checked={videoOn} disabled={!settings.data} onChange={v => void setVideo(v)} />
      </Section>
      {open && <Sheet title={open.kind === 'video' ? tr('视频') : tr('图片')} subtitle={open.model} badge={state(open)} onClose={() => setOpen(null)} footer={<DangerButton onClick={() => void remove(open)}>{tr('删除记录')}</DangerButton>}>
        <SheetSection title={tr('提示词')}><p className="text-sm whitespace-pre-wrap break-words leading-relaxed">{open.prompt || '—'}</p></SheetSection>
        {open.error && <SheetSection title={tr('失败原因')}><p className="text-sm text-[var(--lx-danger-text)] break-words">{open.error}</p></SheetSection>}
        <KeyValue items={[[tr('用户'), open.userEmail ?? '—'], [tr('费用'), <Money key="c" v={cost(open)} />], open.outputs ? [tr('生成了'), tr('{0} 个文件', open.outputs.length)] : null, [tr('开始'), <When key="s" at={open.createdAt} />], [tr('完成'), <When key="f" at={open.finishedAt} />]]} />
      </Sheet>}
    </>
  );
}
