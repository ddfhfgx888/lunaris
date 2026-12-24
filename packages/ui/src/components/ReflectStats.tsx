// 设置 → 回顾：对话统计、活跃时段、主题占比与能力画像，版式参照 Claude 的 Reflect 页。
import { tr } from '../i18n';
import { useEffect, useState } from 'react';
import { api, ApiError } from '../lib/api';
import { H } from './SettingsPanels';
import { cx } from './ui';

type Stats = {
  range: string; summary: string;
  totals: { chats: number; messages: number; activeDays: number; minutes: number };
  busiestDay?: { date: string; chats: number } | null;
  peakHours: { hour: number; count: number }[];
  daily: { date: string; chats: number; minutes: number }[];
  quietHours?: { start: number; end: number; suggestion?: string } | null;
  topics: { label: string; share: number; count: number }[];
  profile: { key: string; label: string; score: number; hint: string }[];
};

const RANGES: [string, string][] = [['7d', tr('近 7 天')], ['30d', tr('近 30 天')], ['90d', tr('近 90 天')], ['all', tr('全部')]];
const hh = (h: number) => `${String(h).padStart(2, '0')}:00`;
const dur = (m: number) => (m >= 60 ? tr('{0} 小时 {1} 分', Math.floor(m / 60), m % 60) : tr('{0} 分钟', m));

function LineChart({ data }: { data: Stats['daily'] }) {
  const W = 600, Ht = 150, P = 8;
  const max = Math.max(1, ...data.map(d => d.chats));
  const x = (i: number) => P + (data.length <= 1 ? 0 : (i / (data.length - 1)) * (W - P * 2));
  const y = (v: number) => Ht - P - (v / max) * (Ht - P * 2);
  const pts = data.map((d, i) => `${x(i)},${y(d.chats)}`).join(' ');
  return (
    <svg viewBox={`0 0 ${W} ${Ht}`} className="w-full h-[150px]" role="img" aria-label={tr('每日对话数')}>
      {[0.25, 0.5, 0.75].map(t => <line key={t} x1={P} x2={W - P} y1={Ht * t} y2={Ht * t} stroke="var(--lx-border)" strokeDasharray="3 4" />)}
      {data.length > 0 && <polyline points={`${x(0)},${Ht - P} ${pts} ${x(data.length - 1)},${Ht - P}`} fill="var(--lx-accent)" opacity="0.12" stroke="none" />}
      <polyline points={pts} fill="none" stroke="var(--lx-accent)" strokeWidth="2" strokeLinejoin="round" strokeLinecap="round" />
      {data.map((d, i) => d.chats > 0 && data.length <= 40 ? <circle key={d.date} cx={x(i)} cy={y(d.chats)} r="2.5" fill="var(--lx-accent)"><title>{tr('{0}：{1} 次对话，{2} 分钟', d.date, d.chats, d.minutes)}</title></circle> : null)}
    </svg>
  );
}

export function ReflectStatsPanel({ onFocus }: { onFocus: () => void }) {
  const [range, setRange] = useState('30d');
  const [s, setS] = useState<Stats | null>(null);
  const [err, setErr] = useState('');
  const tz = (() => { try { return Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'; } catch { return 'UTC'; } })();
  useEffect(() => {
    setErr(''); setS(null);
    api<Stats>(`/me/reflect/stats?range=${range}&tz=${encodeURIComponent(tz)}`).then(setS).catch(e => setErr(e instanceof ApiError ? e.message : tr('加载失败')));
  }, [range, tz]);
  const maxHour = Math.max(1, ...(s?.peakHours ?? []).map(h => h.count));
  const card = 'p-4 rounded-xl bg-[var(--lx-card)]';
  return (
    <div>
      <div className="flex items-center gap-1 mb-4" role="tablist" aria-label={tr('时间范围')}>
        {RANGES.map(([k, label]) => (
          <button key={k} type="button" role="tab" aria-selected={range === k} onClick={() => setRange(k)}
            className={cx('h-[30px] px-3 rounded-lg text-[14px]', range === k ? 'bg-[var(--lx-selected)]' : 'hover:bg-[var(--lx-hover)]')}>{label}</button>
        ))}
      </div>
      {err && <div className="text-sm text-[var(--lx-danger)]" role="alert">{err}</div>}
      {s && (
        <>
          <p className="lx-serif text-[22px] leading-snug mb-5">{s.summary}</p>
          <div className="grid grid-cols-2 md:grid-cols-4 gap-3 mb-6">
            {([[tr('对话总数'), String(s.totals.chats)], [tr('消息数'), String(s.totals.messages)], [tr('活跃天数'), String(s.totals.activeDays)], [tr('估算时长'), dur(s.totals.minutes)]] as const).map(([k, v]) => (
              <div key={k} className={card}><div className="text-xs text-[var(--lx-text-2)]">{k}</div><div className="lx-serif text-2xl mt-1">{v}</div></div>
            ))}
          </div>
          {s.busiestDay && <p className="text-sm text-[var(--lx-text-2)] mb-4">{tr('最活跃的一天是 ')}<b className="text-[var(--lx-text)] font-medium">{s.busiestDay.date}</b>{tr('，共 ')}{s.busiestDay.chats}{tr(' 次对话。')}</p>}

          <H>{tr('对话数')}</H>
          <div className={cx(card, 'mt-2')}><LineChart data={s.daily} /></div>

          <H>{tr('高峰时段')}</H>
          <div className={cx(card, 'mt-2')}>
            <div className="flex items-end gap-[3px] h-24" role="img" aria-label={tr('各小时对话数')}>
              {s.peakHours.map(h => <div key={h.hour} title={tr('{0}：{1} 次', hh(h.hour), h.count)} className="flex-1 rounded-sm bg-[var(--lx-accent)]" style={{ height: `${Math.max(3, (h.count / maxHour) * 100)}%`, opacity: h.count ? 0.85 : 0.25 }} />)}
            </div>
            <div className="flex justify-between text-[11px] text-[var(--lx-text-3)] mt-1"><span>{tr('0 点')}</span><span>6</span><span>12</span><span>18</span><span>24</span></div>
          </div>

          {s.quietHours && (
            <div className={cx(card, 'mt-4 flex items-center gap-4')}>
              <div className="flex-1 min-w-0">
                <div className="text-[15px]">{tr('安静时段 ')}{hh(s.quietHours.start)} – {hh(s.quietHours.end)}</div>
                <div className="text-[13px] text-[var(--lx-text-2)]">{s.quietHours.suggestion ?? tr('这段时间你很少使用，可以把它设为休息时间。')}</div>
              </div>
              <button type="button" onClick={onFocus} className="h-9 px-3 rounded-lg border border-[var(--lx-border-strong)] bg-[var(--lx-surface)] text-[14px] hover:bg-[var(--lx-hover)] shrink-0">{tr('设置休息提醒')}</button>
            </div>
          )}

          <H>{tr('对话主题')}</H>
          <div className="mt-2 flex flex-col gap-2">
            {s.topics.length === 0 && <div className="text-sm text-[var(--lx-text-2)]">{tr('这段时间没有对话。')}</div>}
            {s.topics.map(t => (
              <div key={t.label} className="flex items-center gap-3 text-sm">
                <span className="w-16 shrink-0">{t.label}</span>
                <span className="flex-1 h-2 rounded-full bg-[var(--lx-hover)] overflow-hidden"><span className="block h-full rounded-full bg-[var(--lx-accent)]" style={{ width: `${Math.round(t.share * 100)}%` }} /></span>
                <span className="w-24 text-right text-[var(--lx-text-2)]">{Math.round(t.share * 100)}% · {t.count}{tr(' 次')}</span>
              </div>
            ))}
          </div>

          <H>{tr('能力画像')}</H>
          <div className="grid grid-cols-2 md:grid-cols-4 gap-3 mt-2">
            {s.profile.map(p => (
              <div key={p.key} className={card}>
                <div className="flex items-baseline justify-between"><span className="text-[15px]">{p.label}</span><span className="lx-serif text-xl">{p.score}</span></div>
                <div className="h-1.5 rounded-full bg-[var(--lx-hover)] mt-2 overflow-hidden"><div className="h-full bg-[var(--lx-accent)]" style={{ width: `${Math.min(100, Math.max(0, p.score))}%` }} /></div>
                <div className="text-[12px] text-[var(--lx-text-2)] mt-2">{p.hint}</div>
              </div>
            ))}
          </div>
        </>
      )}
    </div>
  );
}
