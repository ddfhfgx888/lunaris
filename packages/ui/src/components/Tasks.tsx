// 定时任务页：版式参照 Claude 的 Scheduled tasks——“我的 / 模板”标签、空状态、模板卡片。
import { locale, tr } from '../i18n';
import { useCallback, useEffect, useState } from 'react';
import { CalendarDays, Laptop, Mail, Clock, History, Lightbulb, Newspaper, Pencil, Play, Radar, Timer, Trash2, ListChecks } from 'lucide-react';
import { api, ApiError } from '../lib/api';
import { showToast } from '../lib/copy';
import { confirmDialog } from '../lib/dialogs';
import { usePlan } from '../lib/plan';
import { Button } from './Button';
import { PageShell, Tabs } from './Pages';
import { IconButton, Modal, Switch, cx, fieldCls } from './ui';

type Schedule = { kind: 'hourly' | 'daily' | 'weekdays' | 'weekly'; time: string; dow?: number; tz: string };
type DeviceOpt = { id: string; name: string; online?: boolean; selectable?: boolean };
type Task = { id: string; name: string; prompt: string; model: string; schedule: Schedule; tools: string[]; enabled: boolean; lastRunAt?: string | null; nextRunAt?: string | null; lastStatus?: string; deviceId?: string | null };
type Template = { needsConnector?: boolean; id: string; name: string; description: string; prompt: string; schedule: Schedule; tools: string[] };
type Run = { id: string; status: 'running' | 'ok' | 'error'; chatId?: string | null; startedAt: string; finishedAt?: string | null; error?: string };

const DOW = [tr('日'), tr('一'), tr('二'), tr('三'), tr('四'), tr('五'), tr('六')];
const localTz = () => { try { return Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'; } catch { return 'UTC'; } };

export function scheduleText(s: Schedule) {
  const [h, m] = (s.time || '08:00').split(':');
  switch (s.kind) {
    case 'hourly': return tr('每小时的第 {0} 分', Number(m));
    case 'daily': return tr('每天 {0}:{1}', h, m);
    case 'weekdays': return tr('工作日 {0}:{1}', h, m);
    default: return tr('每周{0} {1}:{2}', DOW[s.dow ?? 1], h, m);
  }
}
const fmt = (s?: string | null) => (s ? new Date(s).toLocaleString(locale, { hour12: false, month: 'numeric', day: 'numeric', hour: '2-digit', minute: '2-digit' }) : '—');
const tplIcon = (id: string) => /daily-briefing/.test(id) ? <Newspaper size={20} /> : /inbox/.test(id) ? <Mail size={20} /> : /meeting/.test(id) ? <CalendarDays size={20} /> : /weekly/.test(id) ? <ListChecks size={20} /> : /content/.test(id) ? <Lightbulb size={20} /> : <Radar size={20} />;

function TaskForm({ initial, models, devices, searchEnabled, onClose, onSaved }: {
  initial: Partial<Task>; models: { id: string; displayName: string }[]; devices: DeviceOpt[]; searchEnabled: boolean; onClose: () => void; onSaved: () => void;
}) {
  const [f, setF] = useState({
    name: initial.name ?? '', prompt: initial.prompt ?? '', model: initial.model ?? models[0]?.id ?? '',
    kind: initial.schedule?.kind ?? 'daily', time: initial.schedule?.time ?? '08:00', dow: initial.schedule?.dow ?? 1,
    tz: initial.schedule?.tz ?? localTz(), search: initial.tools?.includes('web_search') ?? false,
    deviceId: initial.deviceId ?? '',
  });
  const [err, setErr] = useState('');
  const [busy, setBusy] = useState(false);
  async function save(e: React.FormEvent) {
    e.preventDefault(); setErr(''); setBusy(true);
    const body = {
      name: f.name, prompt: f.prompt, model: f.model, tools: f.search ? ['web_search'] : [],
      schedule: { kind: f.kind, time: f.time, ...(f.kind === 'weekly' ? { dow: f.dow } : {}), tz: f.tz },
      deviceId: f.deviceId || null,
    };
    try {
      if (initial.id) await api(`/tasks/${initial.id}`, 'PATCH', body); else await api('/tasks', 'POST', { ...body, enabled: true });
      onSaved(); onClose();
    } catch (x) { setErr(x instanceof ApiError ? x.message : tr('保存失败')); } finally { setBusy(false); }
  }
  const lbl = 'flex flex-col gap-1.5 text-sm';
  return (
    <Modal title={initial.id ? tr('编辑定时任务') : tr('新建定时任务')} onClose={onClose}>
      <form onSubmit={save} className="flex flex-col gap-4">
        <label className={lbl}>{tr('名称')}<input className={fieldCls} value={f.name} onChange={e => setF({ ...f, name: e.target.value })} required autoFocus /></label>
        <label className={lbl}>{tr('要让模型做什么')}<textarea className={cx(fieldCls, 'h-auto py-2')} rows={5} maxLength={4000} value={f.prompt} onChange={e => setF({ ...f, prompt: e.target.value })} required placeholder={tr('例如：搜索今天的科技新闻，挑出最重要的 5 条并简要总结')} /></label>
        <div className="grid grid-cols-2 gap-3">
          <label className={lbl}>{tr('频率')}<select className={fieldCls} value={f.kind} onChange={e => setF({ ...f, kind: e.target.value as Schedule['kind'] })}>
              <option value="hourly">{tr('每小时')}</option><option value="daily">{tr('每天')}</option><option value="weekdays">{tr('工作日')}</option><option value="weekly">{tr('每周')}</option></select></label>
          {f.kind === 'weekly' ? (
            <label className={lbl}>{tr('星期')}<select className={fieldCls} value={f.dow} onChange={e => setF({ ...f, dow: Number(e.target.value) })}>{DOW.map((d, i) => <option key={i} value={i}>{tr('周')}{d}</option>)}</select></label>
          ) : <span />}
          <label className={lbl}>{f.kind === 'hourly' ? tr('每小时的第几分钟') : tr('时间')}
            {f.kind === 'hourly'
              ? <select className={fieldCls} value={f.time.split(':')[1]} onChange={e => setF({ ...f, time: `00:${e.target.value}` })}>{Array.from({ length: 12 }, (_, i) => String(i * 5).padStart(2, '0')).map(m => <option key={m}>{m}</option>)}</select>
              : <input type="time" className={fieldCls} value={f.time} onChange={e => setF({ ...f, time: e.target.value })} required />}</label>
          <label className={lbl}>{tr('时区')}<input className={fieldCls} value={f.tz} onChange={e => setF({ ...f, tz: e.target.value })} required /></label>
        </div>
        <label className={lbl}>{tr('模型')}<select className={fieldCls} value={f.model} onChange={e => setF({ ...f, model: e.target.value })}>{models.map(m => <option key={m.id} value={m.id}>{m.displayName}</option>)}</select></label>
        <label className={lbl}>{tr('远程主机（可选）')}<select className={fieldCls} value={f.deviceId} onChange={e => setF({ ...f, deviceId: e.target.value })}>
            <option value="">{tr('不使用远程主机')}</option>
            {devices.map(d => (
              <option key={d.id} value={d.id}>{d.name}{d.online === false ? tr('（离线）') : d.selectable === false ? tr('（未开远程）') : tr('（在线）')}</option>
            ))}
          </select>
        </label>
        {searchEnabled && <label className="flex items-center gap-2 text-sm"><input type="checkbox" checked={f.search} onChange={e => setF({ ...f, search: e.target.checked })} />{tr('允许联网搜索')}</label>}
        <p className="text-[13px] text-[var(--lx-text-2)]">{tr('任务在后台运行，结果会作为一个新对话出现在侧边栏。绑定远程主机后，任务到点可自动远程读取该主机已授权目录中的文件（主机需在线且已开启远程控制）。')}</p>
        {err && <div className="text-sm text-[var(--lx-danger)]" role="alert">{err}</div>}
        <div className="flex justify-end gap-2"><Button onClick={onClose}>{tr('取消')}</Button><Button variant="primary" type="submit" disabled={busy}>{tr('保存')}</Button></div>
      </form>
    </Modal>
  );
}

function RunsModal({ task, onClose, onOpenChat }: { task: Task; onClose: () => void; onOpenChat: (id: string) => void }) {
  const [runs, setRuns] = useState<Run[] | null>(null);
  useEffect(() => { api<{ data: Run[] }>(`/tasks/${task.id}/runs`).then(r => setRuns(r.data)).catch(() => setRuns([])); }, [task.id]);
  const label = { running: tr('运行中'), ok: tr('成功'), error: tr('失败') } as const;
  return (
    <Modal title={tr('{0} · 运行记录', task.name)} onClose={onClose}>
      {runs?.length === 0 && <p className="text-sm text-[var(--lx-text-2)]">{tr('还没有运行过。')}</p>}
      <ul className="flex flex-col">
        {runs?.map(r => (
          <li key={r.id} className="flex items-center gap-3 py-2.5 border-b border-[var(--lx-border)] last:border-0 text-sm">
            <span className={cx('w-12', r.status === 'error' ? 'text-[var(--lx-danger)]' : r.status === 'ok' ? 'text-[var(--lx-success)]' : 'text-[var(--lx-text-2)]')}>{label[r.status]}</span>
            <span className="flex-1 min-w-0"><span className="text-[var(--lx-text-2)]">{fmt(r.startedAt)}</span>{r.error && <span className="block text-[13px] text-[var(--lx-danger)] truncate">{r.error}</span>}</span>
            {r.chatId && <button type="button" className="underline underline-offset-4 text-[var(--lx-text-2)] hover:text-[var(--lx-text)]" onClick={() => { onClose(); onOpenChat(r.chatId!); }}>{tr('查看对话')}</button>}
          </li>
        ))}
      </ul>
    </Modal>
  );
}

export function TasksPage({ models, searchEnabled, onOpenSidebar, onOpenChat }: {
  models: { id: string; displayName: string }[]; searchEnabled: boolean; onOpenSidebar?: () => void; onOpenChat: (id: string) => void;
}) {
  const { full } = usePlan();
  const [tab, setTab] = useState<'mine' | 'templates'>('mine');
  const [tasks, setTasks] = useState<Task[] | null>(null);
  const [devices, setDevices] = useState<DeviceOpt[]>([]);
  const [templates, setTemplates] = useState<Template[]>([]);
  const [form, setForm] = useState<Partial<Task> | null>(null);
  const [runsOf, setRunsOf] = useState<Task | null>(null);
  const [note, setNote] = useState('');
  const load = useCallback(() => { api<{ data: Task[] }>('/tasks').then(r => setTasks(r.data)).catch(() => setTasks([])); }, []);
  useEffect(() => {
    load();
    api<{ data: Template[] }>('/tasks/templates').then(r => setTemplates(r.data)).catch(() => {});
    api<{ data: { id?: string; deviceId?: string; name?: string; deviceName?: string; online?: boolean; selectable?: boolean }[] }>('/me/devices')
      .then(r => setDevices(r.data.map(d => ({ id: d.id ?? d.deviceId ?? '', name: d.name ?? d.deviceName ?? '', online: d.online, selectable: d.selectable })).filter(d => d.id)))
      .catch(() => {});
  }, [load]);

  const act = async (fn: () => Promise<unknown>, ok?: string) => {
    try { await fn(); if (ok) { setNote(ok); setTimeout(() => setNote(''), 2500); } load(); } catch (e) { showToast(e instanceof ApiError ? e.message : tr('操作失败'), 'err'); }
  };

  return (
    <PageShell title={tr('定时任务')} onOpenSidebar={onOpenSidebar} actions={<Button variant="primary" disabled={!!full('scheduledTasks')} title={full('scheduledTasks') ?? undefined} onClick={() => setForm({})}>{tr('新建任务')}</Button>}>
      <Tabs<'mine' | 'templates'> tabs={[['mine', tr('我的')], ['templates', tr('模板')]]} value={tab} onChange={setTab} />
      {note && <div className="mb-4 text-sm text-[var(--lx-success)]" role="status">{note}</div>}

      {tab === 'mine' && tasks && tasks.length === 0 && (
        <div className="py-14 flex flex-col items-center gap-4 text-center text-[var(--lx-text-2)]">
          <Timer size={64} strokeWidth={1.1} className="text-[var(--lx-text)]" />
          <p>{tr('还没有定时任务')}</p>
          <Button variant="primary" disabled={!!full('scheduledTasks')} onClick={() => setForm({})}>{tr('手动设置')}</Button>
          <button type="button" className="text-sm underline underline-offset-4" onClick={() => setTab('templates')}>{tr('或者从模板开始')}</button>
        </div>
      )}
      {tab === 'mine' && (
        <ul className="flex flex-col gap-3">
          {tasks?.map(t => (
            <li key={t.id} className="flex items-center gap-3 p-4 rounded-xl bg-[var(--lx-card)]">
              <span className="grid place-items-center h-10 w-10 shrink-0 rounded-lg bg-[var(--lx-surface)] border border-[var(--lx-border)] text-[var(--lx-text-2)]"><Clock size={20} /></span>
              <div className="flex-1 min-w-0">
                <div className="flex items-center gap-2 min-w-0">
                  <span className="text-[15px] font-medium truncate">{t.name}</span>
                  {t.deviceId && (
                    <span className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded-md bg-[var(--lx-surface)] border border-[var(--lx-border)] text-[11px] text-[var(--lx-text-2)] shrink-0">
                      <Laptop size={11} />{devices.find(d => d.id === t.deviceId)?.name ?? tr('远程主机')}
                    </span>
                  )}
                </div>
                <div className="text-[13px] text-[var(--lx-text-2)] truncate">{scheduleText(t.schedule)} · {t.enabled ? tr('下次 {0}', fmt(t.nextRunAt)) : tr('已暂停')}{t.lastStatus ? tr(' · 上次{0}', t.lastStatus === 'ok' ? tr('成功') : t.lastStatus === 'error' ? tr('失败') : tr('运行中')) : ''}</div>
              </div>
              <IconButton label={tr('立即运行')} onClick={() => act(() => api(`/tasks/${t.id}/run`, 'POST'), tr('已开始运行，结果会出现在侧边栏的对话列表里'))}><Play size={17} /></IconButton>
              <IconButton label={tr('运行记录')} onClick={() => setRunsOf(t)}><History size={17} /></IconButton>
              <IconButton label={tr('编辑')} onClick={() => setForm(t)}><Pencil size={17} /></IconButton>
              <IconButton label={tr('删除')} onClick={async () => { if (await confirmDialog({ title: tr('删除任务'), message: tr('删除任务「{0}」？', t.name), danger: true })) act(() => api(`/tasks/${t.id}`, 'DELETE')); }}><Trash2 size={17} /></IconButton>
              <Switch checked={t.enabled} label={tr('{0} 启用', t.name)} onChange={v => act(() => api(`/tasks/${t.id}`, 'PATCH', { enabled: v }))} />
            </li>
          ))}
        </ul>
      )}

      {(tab === 'templates' || (tab === 'mine' && tasks?.length === 0)) && (
        <div className={cx('grid gap-x-10 gap-y-8 md:grid-cols-2', tab === 'mine' && 'mt-6 pt-10 border-t border-dashed border-[var(--lx-border-strong)]')}>
          {templates.map(t => (
            <button key={t.id} type="button" onClick={() => setForm({ name: t.name, prompt: t.prompt, schedule: t.schedule, tools: t.tools })} className="flex items-start gap-4 text-left p-2 -m-2 rounded-xl hover:bg-[var(--lx-card)]">
              <span className="grid place-items-center h-10 w-10 shrink-0 rounded-lg bg-[var(--lx-card)] border border-[var(--lx-border)] text-[var(--lx-text-2)]">{tplIcon(t.id + t.name)}</span>
              <span className="min-w-0">
                <span className="block text-[15px] font-medium">{t.name}</span>
                <span className="block text-[14px] text-[var(--lx-text-2)] mt-0.5">{t.description}</span>
                <span className="mt-1.5 flex items-center gap-1.5 text-[13px] text-[var(--lx-text-2)]"><Clock size={14} />{scheduleText(t.schedule)}{t.needsConnector && <span className="ml-1 px-1.5 rounded-md border border-[var(--lx-border-strong)] text-[12px]">{tr('需要连接器')}</span>}</span>
              </span>
            </button>
          ))}
        </div>
      )}

      {form && <TaskForm initial={form} models={models} devices={devices} searchEnabled={searchEnabled} onClose={() => setForm(null)} onSaved={() => { load(); setTab('mine'); }} />}
      {runsOf && <RunsModal task={runsOf} onClose={() => setRunsOf(null)} onOpenChat={onOpenChat} />}
    </PageShell>
  );
}
