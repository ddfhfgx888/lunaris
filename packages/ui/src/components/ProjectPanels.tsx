// 项目页右侧的两个面板：子线程（Threads）和文件库（Library）。
import { locale, tr } from '../i18n';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { AnimatePresence, motion } from 'motion/react';
import { SearchCheck, ChevronDown, ChevronRight, Ellipsis, FileCode2, Maximize2, Minimize2, FileText, Filter, Folder, FolderUp, LayoutGrid, List, ListTree, Lightbulb, Plus, Search, Square, Trash2, X } from 'lucide-react';
import { api, ApiError, apiRaw, apiUpload } from '../lib/api';
import { confirmDialog } from '../lib/dialogs';
import { showToast } from '../lib/copy';
import { EASE_DRAWER, EASE_OUT, useEscapeLayer, useReducedMotion } from '../lib/overlay';
import { Button } from './Button';
import { IconButton, MenuItem, Popover, cx } from './ui';

// ---------- Threads ----------

type ThreadStatus = 'running' | 'idle' | 'waiting' | 'resolved';
export type Thread = {
  id: string;
  title: string;
  status: ThreadStatus;
  updatedAt: string;
  summary?: string;
  mode?: string;
  engine?: string;
  environment?: string;
  decision?: { question: string; options?: string[] } | null;
};

const ago = (s: string) => {
  const m = Math.max(0, Math.round((Date.now() - new Date(s).getTime()) / 60000));
  return m < 1 ? tr('刚刚') : m < 60 ? tr('{0} 分钟', m) : m < 1440 ? tr('{0} 小时', Math.round(m / 60)) : tr('{0} 天', Math.round(m / 1440));
};
const dot: Record<ThreadStatus, string> = { waiting: 'bg-[var(--lx-accent)]', running: 'bg-[#4F9D69] animate-pulse', idle: 'bg-[var(--lx-text-3)]', resolved: 'bg-[var(--lx-border-strong)]' };

export function PanelShell({ title, onClose, actions, children, wide }: { title: string; onClose: () => void; actions?: React.ReactNode; children: React.ReactNode; wide?: boolean }) {
  const [big, setBig] = useState(false);
  const reduced = useReducedMotion();
  useEscapeLayer(true, onClose);
  return (
    <motion.aside
      initial={reduced ? { opacity: 0 } : { opacity: 0, x: 24 }}
      animate={reduced ? { opacity: 1 } : { opacity: 1, x: 0 }}
      exit={reduced ? { opacity: 0 } : { opacity: 0, x: 24 }}
      transition={{ duration: reduced ? 0.12 : 0.22, ease: EASE_DRAWER }}
      className={cx('fixed inset-0 z-30 md:static md:z-auto shrink-0 flex flex-col bg-[var(--lx-surface)] border-l border-[var(--lx-border)] lx-safe-top lx-safe-bottom', big ? 'md:w-[min(720px,60vw)]' : wide ? 'md:w-[420px]' : 'md:w-[340px]')}
      aria-label={title}
    >
      <div className="flex items-center gap-1 px-4 h-[52px] shrink-0">
        <h2 className="flex-1 text-[15px] text-[var(--lx-text-2)]">{title}</h2>
        {actions}
        <IconButton label={big ? tr('还原') : tr('放大')} onClick={() => setBig(!big)} className="max-md:hidden">{big ? <Minimize2 size={16} /> : <Maximize2 size={16} />}</IconButton>
        <IconButton label={tr('关闭面板')} onClick={onClose}><X size={17} /></IconButton>
      </div>
      <div className="flex-1 min-h-0 overflow-y-auto overscroll-contain">{children}</div>
    </motion.aside>
  );
}

export function ThreadsPanel({ projectId, activeId, onOpen, onClose, refreshKey, onSwarmPrompt }: { projectId: string; activeId: string | null; onOpen: (id: string) => void; onClose: () => void; refreshKey: number; onSwarmPrompt?: (prompt: string) => void }) {
  const [list, setList] = useState<Thread[] | null>(null);
  const [q, setQ] = useState('');
  const [searching, setSearching] = useState(false);
  const [showResolved, setShowResolved] = useState(false);
  const [showIdle, setShowIdle] = useState(true);
  const [only, setOnly] = useState<'all' | 'running' | 'idle'>('all');
  const load = useCallback(() => { api<{ data: Thread[] }>(`/projects/${projectId}/threads`).then(r => setList(r.data)).catch(() => setList([])); }, [projectId]);
  useEffect(load, [load, refreshKey]);
  // 有子线程在跑时定时刷新
  useEffect(() => {
    if (!list?.some(t => t.status === 'running')) return;
    const t = setInterval(load, 4000);
    return () => clearInterval(t);
  }, [list, load]);

  const match = (t: Thread) => (!q || t.title.toLowerCase().includes(q.toLowerCase())) && (only === 'all' || (only === 'running' ? t.status === 'running' : t.status === 'idle'));
  const waiting = (list ?? []).filter(t => t.status === 'waiting' && match(t));
  const running = (list ?? []).filter(t => t.status === 'running' && match(t));
  const idle = (list ?? []).filter(t => t.status === 'idle' && match(t));
  const resolved = (list ?? []).filter(t => t.status === 'resolved' && match(t));
  const resolve = async (t: Thread, v: boolean) => { try { await api(`/chats/${t.id}/resolve`, 'POST', { resolved: v }); load(); } catch { /* 忽略 */ } };

  const stop = async (t: Thread) => {
    try { await api(`/chats/${t.id}/stop`, 'POST'); } catch (e) { if (!(e instanceof ApiError && e.code === 'thread.not_running')) showToast(e instanceof Error ? e.message : tr('操作失败'), 'err'); }
    setTimeout(load, 600); // 服务端收尾需要一点时间
  };

  const row = (t: Thread) => {
    const sub = t.status === 'running'
      ? tr('正在执行…')
      : t.status === 'waiting'
        ? (t.decision?.question ?? tr('等待你的决定'))
        : (t.summary?.trim() || '');
    return (
      <div key={t.id} className={cx('group flex items-start gap-3 px-3 py-2.5 rounded-lg cursor-pointer hover:bg-[var(--lx-hover)] transition-colors duration-100 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--lx-accent)]/35', activeId === t.id && 'bg-[var(--lx-selected)]')}
        onClick={() => onOpen(t.id)} role="button" tabIndex={0} onKeyDown={e => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); onOpen(t.id); } }}>
        <span className={cx('mt-[3px] grid place-items-center h-4 w-4 rounded-full border shrink-0', t.status === 'running' ? 'border-[#4F9D69]' : t.status === 'waiting' ? 'border-[var(--lx-accent)]' : 'border-[var(--lx-border-strong)]')} aria-hidden><span className={cx('h-1.5 w-1.5 rounded-full', dot[t.status])} /></span>
        <span className="flex-1 min-w-0">
          <span className="flex items-center gap-1.5 min-w-0">
            <span className="text-[14px] font-medium truncate">{t.title || tr('子线程')}</span>
            {(t.engine === 'pi' || t.mode === 'code') && (
              <span className="shrink-0 px-1.5 py-0.5 rounded-full text-[10px] font-medium bg-[var(--lx-accent)]/12 text-[var(--lx-accent)]">
                {t.engine === 'opencode' ? 'OpenCode' : t.engine === 'pi' ? (t.environment === 'local' ? tr('Pi 本机') : tr('Pi 云端')) : tr('编码')}
              </span>
            )}
          </span>
          {sub && <span className="block text-[12px] text-[var(--lx-text-3)] line-clamp-2 mt-0.5 leading-snug">{sub}</span>}
        </span>
        {t.status === 'running'
          ? <button type="button" title={tr('停止')} aria-label={tr('停止子线程「{0}」', t.title || tr('子线程'))} onClick={e => { e.stopPropagation(); void stop(t); }} onKeyDown={e => e.stopPropagation()}
              className="grid place-items-center h-6 w-6 -my-0.5 shrink-0 rounded-md text-[var(--lx-text-2)] hover:bg-[var(--lx-selected)]"><Square size={12} fill="currentColor" /></button>
          : <span className="text-[12px] text-[var(--lx-text-3)] shrink-0 mt-px">{ago(t.updatedAt)}</span>}
        <span onClick={e => e.stopPropagation()}>
          <Popover align="right" width="w-40" trigger={({ open, toggle }) => (
            <button type="button" aria-label={tr('子线程菜单')} aria-expanded={open} onClick={toggle} className="lx-hover-reveal grid place-items-center h-6 w-6 rounded-md text-[var(--lx-text-2)] hover:bg-[var(--lx-selected)]"><Ellipsis size={15} /></button>
          )}>
            {close => (
              <div role="menu">
                {(t.status === 'running' || t.status === 'waiting') && <MenuItem title={tr('停止')} onClick={() => { close(); void stop(t); }} />}
                <MenuItem title={t.status === 'resolved' ? tr('重新打开') : tr('标记为已解决')} onClick={() => { close(); resolve(t, t.status !== 'resolved'); }} />
                <MenuItem title={tr('删除')} danger onClick={async () => { close(); if (await confirmDialog({ title: tr('删除子线程'), message: tr('删除这个子线程？'), danger: true })) { await api(`/chats/${t.id}`, 'DELETE'); load(); } }} />
              </div>
            )}
          </Popover>
        </span>
      </div>
    );
  };

  return (
    <PanelShell title={tr('蜂群协同 · 子线程')} onClose={onClose} actions={<>
      <IconButton label={tr('搜索')} onClick={() => setSearching(!searching)}><Search size={16} /></IconButton>
      <Popover align="right" width="w-40" trigger={({ open, toggle }) => <IconButton label={tr('筛选')} aria-expanded={open} onClick={toggle}><Filter size={16} /></IconButton>}>
        {close => (
          <div role="menu">
            {([['all', tr('全部')], ['running', tr('进行中')], ['idle', tr('空闲')]] as const).map(([k, l]) => <MenuItem key={k} title={l} right={only === k ? '✓' : undefined} onClick={() => { setOnly(k); close(); }} />)}
          </div>
        )}
      </Popover>
    </>}>
      {/* 蜂群协同总览条 */}
      <div className="mx-4 mb-3 rounded-xl border border-[var(--lx-border)] bg-[var(--lx-card)] p-3">
        <div className="grid grid-cols-3 gap-2 text-center">
          <div className="rounded-lg bg-[var(--lx-surface)] py-1.5">
            <div className="text-[15px] font-semibold text-[#4F9D69] tabular-nums">{(list ?? []).filter(t => t.status === 'running').length}</div>
            <div className="text-[11px] text-[var(--lx-text-2)]">{tr('执行中')}</div>
          </div>
          <div className="rounded-lg bg-[var(--lx-surface)] py-1.5">
            <div className="text-[15px] font-semibold text-[var(--lx-accent)] tabular-nums">{(list ?? []).filter(t => t.status === 'waiting').length}</div>
            <div className="text-[11px] text-[var(--lx-text-2)]">{tr('待决策')}</div>
          </div>
          <div className="rounded-lg bg-[var(--lx-surface)] py-1.5">
            <div className="text-[15px] font-semibold text-[var(--lx-text)] tabular-nums">{(list ?? []).filter(t => t.status === 'idle' || t.status === 'resolved').length}</div>
            <div className="text-[11px] text-[var(--lx-text-2)]">{tr('已完成')}</div>
          </div>
        </div>
        {onSwarmPrompt && (
          <div className="mt-2.5 flex gap-2">
            <Button
              size="sm"
              className="flex-1"
              onClick={() => onSwarmPrompt(tr('请将以下复杂目标拆解为多个独立子任务，使用 spawn_thread 并行派发给多个子智能体协同执行，并在完成后汇总结果：\n'))}
            >
              <Plus size={13} className="mr-1" />{tr('并行派生子任务')}
            </Button>
            {(list?.length ?? 0) > 0 && (
              <Button
                size="sm"
                variant="primary"
                className="flex-1"
                onClick={() => onSwarmPrompt(tr('请使用 list_threads 和 thread_result 汇总当前项目所有子线程的产出与结论，指出未决风险并给出统一的最终方案。'))}
              >
                {tr('汇总全部结果')}
              </Button>
            )}
          </div>
        )}
      </div>
      {searching && <div className="px-4 pb-2"><input autoFocus value={q} onChange={e => setQ(e.target.value)} placeholder={tr('搜索子线程')} aria-label={tr('搜索子线程')} className="w-full h-9 px-3 rounded-lg border border-[var(--lx-border)] bg-[var(--lx-surface)] outline-none text-[14px]" /></div>}
      {list && list.length === 0 && (
        <div className="h-full min-h-[320px] grid place-items-center px-6 text-center text-[14px] text-[var(--lx-text-2)]">
          <div><SearchCheck size={26} strokeWidth={1.3} className="mx-auto mb-3 text-[var(--lx-text-2)]" />{tr('助手工作时，它派出的子线程会显示在这里。')}</div>
        </div>
      )}
      {list && list.length > 0 && (
        <div className="px-4 pb-6">
          <section aria-label={tr('等你处理')}>
            <div className="py-2 text-[14px] text-[var(--lx-text-2)]">{tr('等你处理 · ')}{waiting.length}</div>
            {waiting.length === 0
              ? <div className="rounded-xl border border-dashed border-[var(--lx-border-strong)] py-4 text-center text-[13px] text-[var(--lx-text-2)]">{tr('需要你做决定、审核或授权的事项会出现在这里。')}</div>
              : waiting.map(row)}
          </section>
          {running.length > 0 && (
            <section aria-label={tr('进行中')} className="mt-4">
              <div className="py-2 text-[14px] text-[var(--lx-text-2)]">{tr('进行中 · ')}{running.length}</div>
              {running.map(row)}
            </section>
          )}
          <section aria-label={tr('空闲')} className="mt-4">
            <button type="button" aria-expanded={showIdle} onClick={() => setShowIdle(!showIdle)} className="flex items-center gap-1 py-2 text-[14px] text-[var(--lx-text-2)] hover:text-[var(--lx-text)] transition-colors duration-150">{tr('空闲 · ')}{idle.length}<ChevronDown size={13} className={cx('transition-transform duration-150 ease-[var(--lx-ease-out)]', !showIdle && '-rotate-90')} /></button>
            <AnimatePresence initial={false}>
              {showIdle && (
                <motion.div initial={{ opacity: 0, height: 0 }} animate={{ opacity: 1, height: 'auto' }} exit={{ opacity: 0, height: 0 }} transition={{ duration: 0.18, ease: EASE_OUT }} className="overflow-hidden">
                  {idle.map(row)}
                </motion.div>
              )}
            </AnimatePresence>
          </section>
          <section aria-label={tr('已解决')} className="mt-4">
            <button type="button" aria-expanded={showResolved} onClick={() => setShowResolved(!showResolved)} className="flex items-center gap-1 py-2 text-[14px] text-[var(--lx-text-2)] hover:text-[var(--lx-text)] transition-colors duration-150">{tr('已解决 · ')}{resolved.length}<ChevronRight size={13} className={cx('transition-transform duration-150 ease-[var(--lx-ease-out)]', showResolved && 'rotate-90')} />
            </button>
            <AnimatePresence initial={false}>
              {showResolved && (
                <motion.div initial={{ opacity: 0, height: 0 }} animate={{ opacity: 1, height: 'auto' }} exit={{ opacity: 0, height: 0 }} transition={{ duration: 0.18, ease: EASE_OUT }} className="overflow-hidden">
                  {resolved.map(row)}
                </motion.div>
              )}
            </AnimatePresence>
          </section>
        </div>
      )}
    </PanelShell>
  );
}

// ---------- Library ----------

type Entry = { id: string; kind: 'file' | 'artifact'; name: string; mime?: string; size: number; updatedAt: string; chatId?: string; identifier?: string };
type FNode = { name: string; path: string; dirs: Map<string, FNode>; files: Entry[] };
const SKIP = /(^|\/)(node_modules|\.git|\.next|dist|build|target|__pycache__|\.venv)(\/|$)/;
const sz = (n: number) => (n >= 1 << 20 ? `${(n / (1 << 20)).toFixed(1)} MB` : n >= 1024 ? `${Math.round(n / 1024)} KB` : `${n} B`);
const day = (s: string) => new Date(s).toLocaleDateString(locale, { month: 'numeric', day: 'numeric' });

function tree(entries: Entry[]): FNode {
  const root: FNode = { name: '', path: '', dirs: new Map(), files: [] };
  for (const e of entries) {
    const parts = e.name.split('/');
    let n = root;
    parts.slice(0, -1).forEach((d, i) => {
      if (!n.dirs.has(d)) n.dirs.set(d, { name: d, path: parts.slice(0, i + 1).join('/'), dirs: new Map(), files: [] });
      n = n.dirs.get(d)!;
    });
    n.files.push(e);
  }
  if (!root.dirs.has('Artifacts')) root.dirs.set('Artifacts', { name: 'Artifacts', path: 'Artifacts', dirs: new Map(), files: [] });
  return root;
}

export function LibraryPanel({ projectId, onClose, onOpenArtifact, refreshKey }: { projectId: string; onClose: () => void; onOpenArtifact: (chatId: string, identifier: string) => void; refreshKey: number }) {
  const [entries, setEntries] = useState<Entry[] | null>(null);
  const [type, setType] = useState<'all' | 'file' | 'artifact'>('all');
  const [view, setView] = useState<'list' | 'grid' | 'tree'>('list');
  const [open, setOpen] = useState<Set<string>>(new Set(['Artifacts']));
  const [msg, setMsg] = useState('');
  const [tipGone, setTipGone] = useState(() => { try { return localStorage.getItem('lx.libTip') === '1'; } catch { return false; } });
  const [busy, setBusy] = useState('');
  const fileIn = useRef<HTMLInputElement>(null);
  const dirIn = useRef<HTMLInputElement>(null);
  const load = useCallback(() => { api<{ data: Entry[] }>(`/projects/${projectId}/library`).then(r => setEntries(r.data)).catch(() => setEntries([])); }, [projectId]);
  useEffect(load, [load, refreshKey]);

  const shown = useMemo(() => (entries ?? []).filter(e => type === 'all' || e.kind === type), [entries, type]);
  const root = useMemo(() => tree(shown), [shown]);

  async function upload(list: File[]) {
    const files = list.filter(f => !SKIP.test(f.webkitRelativePath || f.name)).slice(0, 200);
    let bad = 0;
    for (let i = 0; i < files.length; i++) {
      setBusy(tr('正在上传 {0} / {1}', i + 1, files.length));
      const fd = new FormData(); fd.append('file', files[i]);
      if (files[i].webkitRelativePath) fd.append('path', files[i].webkitRelativePath);
      try { await apiUpload(`/projects/${projectId}/files`, fd); } catch { bad++; }
    }
    setBusy(''); setMsg(tr('已添加 {0} 个文件{1}', files.length - bad, bad ? tr('，{0} 个失败', bad) : '')); load();
  }
  const del = async (e: Entry) => { if (e.kind !== 'file' || !(await confirmDialog({ title: tr('删除文件'), message: tr('确定删除「{0}」吗？', e.name), danger: true }))) return; try { await api(`/projects/${projectId}/files/${e.id}`, 'DELETE'); load(); } catch (x) { setMsg(x instanceof ApiError ? x.message : tr('删除失败')); } };
  const openEntry = (e: Entry) => {
    if (e.kind === 'artifact' && e.chatId && e.identifier) {
      onOpenArtifact(e.chatId, e.identifier);
      return;
    }
    if (e.kind === 'file') {
      void apiRaw(`/files/${e.id}`).then(async r => {
        if (!r.ok) return;
        const blob = await r.blob();
        const url = URL.createObjectURL(blob);
        const a = document.createElement('a');
        a.href = url;
        a.download = e.name.split('/').pop() || 'file';
        a.click();
        window.setTimeout(() => URL.revokeObjectURL(url), 10000);
      }).catch(() => {});
    }
  };
  const toggle = (p: string) => setOpen(s => { const x = new Set(s); if (x.has(p)) x.delete(p); else x.add(p); return x; });

  const fileRow = (e: Entry, depth: number) => (
    <div key={e.id} className="group/f grid grid-cols-[1fr_64px_56px_24px] items-center gap-2 h-9 pr-2 rounded-md text-[14px] hover:bg-[var(--lx-hover)] cursor-pointer" style={{ paddingLeft: depth * 16 + 24 }} onClick={() => openEntry(e)}>
      <span className="flex items-center gap-2 min-w-0">{e.kind === 'artifact' ? <FileCode2 size={15} className="shrink-0 text-[var(--lx-text-2)]" /> : <FileText size={15} className="shrink-0 text-[var(--lx-text-2)]" />}<span className="truncate" title={e.name}>{e.name.split('/').pop()}</span></span>
      <span className="text-xs text-[var(--lx-text-3)]">{day(e.updatedAt)}</span>
      <span className="text-xs text-[var(--lx-text-3)]">{sz(e.size)}</span>
      {e.kind === 'file' ? <button type="button" aria-label={tr('删除 {0}', e.name)} onClick={ev => { ev.stopPropagation(); void del(e); }} className="lx-hover-reveal text-[var(--lx-text-3)] hover:text-[var(--lx-danger)]"><Trash2 size={14} /></button> : <span />}
    </div>
  );
  const renderNode = (n: FNode, depth: number): React.ReactNode => (
    <>
      {[...n.dirs.values()].sort((a, b) => a.name.localeCompare(b.name)).map(d => (
        <div key={d.path}>
          <button type="button" aria-expanded={open.has(d.path)} onClick={() => toggle(d.path)} className="w-full flex items-center gap-1.5 h-9 pr-2 rounded-md text-[14px] hover:bg-[var(--lx-hover)] text-left" style={{ paddingLeft: depth * 16 + 4 }}>
            {open.has(d.path) ? <ChevronDown size={14} className="text-[var(--lx-text-3)]" /> : <ChevronRight size={14} className="text-[var(--lx-text-3)]" />}<Folder size={15} className="text-[var(--lx-text-2)]" />{d.name}
          </button>
          {open.has(d.path) && renderNode(d, depth + 1)}
        </div>
      ))}
      {n.files.sort((a, b) => a.name.localeCompare(b.name)).map(e => fileRow(e, depth))}
    </>
  );

  return (
    <PanelShell title={tr('文件库')} wide onClose={onClose}>
      <div className="flex items-center gap-2 px-4 pb-3">
        <Popover width="w-36" trigger={({ open: o, toggle: t }) => (
          <button type="button" aria-expanded={o} onClick={t} className="inline-flex items-center gap-1 h-8 px-2.5 rounded-lg border border-[var(--lx-border-strong)] text-[13px] hover:bg-[var(--lx-hover)]">
            {type === 'all' ? tr('类型') : type === 'file' ? tr('文件') : tr('产物')}<ChevronDown size={13} />
          </button>
        )}>
          {close => <div role="menu">{([['all', tr('全部')], ['file', tr('文件')], ['artifact', tr('产物')]] as const).map(([k, l]) => <MenuItem key={k} title={l} right={type === k ? '✓' : undefined} onClick={() => { setType(k); close(); }} />)}</div>}
        </Popover>
        <div className="inline-flex p-0.5 rounded-lg bg-[var(--lx-hover)]" role="radiogroup" aria-label={tr('视图')}>
          {([['list', <List size={14} key="l" />, tr('列表')], ['grid', <LayoutGrid size={14} key="g" />, tr('网格')], ['tree', <ListTree size={14} key="t" />, tr('树')]] as const).map(([k, icon, l]) => (
            <button key={k} type="button" role="radio" aria-checked={view === k} aria-label={l} title={l} onClick={() => setView(k)} className={cx('grid place-items-center h-7 w-8 rounded-md', view === k ? 'bg-[var(--lx-surface)] shadow-sm' : 'text-[var(--lx-text-2)]')}>{icon}</button>
          ))}
        </div>
        <span className="flex-1" />
        <Popover align="right" width="w-44" trigger={({ open: o, toggle: t }) => <Button variant="primary" size="sm" aria-expanded={o} onClick={t}><Plus size={14} />{tr('添加')}</Button>}>
          {close => (
            <div role="menu">
              <MenuItem icon={<FileText size={16} />} title={tr('上传文件')} onClick={() => { close(); fileIn.current?.click(); }} />
              <MenuItem icon={<FolderUp size={16} />} title={tr('上传文件夹')} onClick={() => { close(); dirIn.current?.click(); }} />
            </div>
          )}
        </Popover>
        <input ref={fileIn} type="file" multiple className="hidden" onChange={e => { upload([...(e.target.files ?? [])]); e.target.value = ''; }} />
        <input ref={dirIn} type="file" multiple className="hidden" onChange={e => { upload([...(e.target.files ?? [])]); e.target.value = ''; }} {...({ webkitdirectory: '', directory: '' } as Record<string, string>)} />
      </div>
      {(busy || msg) && <div className="px-4 pb-2 text-[13px] text-[var(--lx-text-2)]" role="status">{busy || msg}</div>}

      <div className="px-3">
        {view !== 'grid' && (
          <div className="grid grid-cols-[1fr_64px_56px_24px] gap-2 px-1 pb-1 text-[12px] text-[var(--lx-text-3)] border-b border-[var(--lx-border)]"><span className="pl-6">{tr('名称')}</span><span>{tr('修改日期')}</span><span>{tr('大小')}</span><span /></div>
        )}
        {view === 'tree' ? renderNode(root, 0) : view === 'list' ? (
          <div className="flex flex-col">
            {shown.map(e => fileRow(e, 0))}
          </div>
        ) : (
          <div className="grid grid-cols-2 gap-3 pt-3">
            {shown.map(e => (
              <button key={e.id} type="button" onClick={() => openEntry(e)} className="flex flex-col gap-1 p-3 rounded-xl border border-[var(--lx-border)] hover:bg-[var(--lx-card)] text-left min-w-0">
                {e.kind === 'artifact' ? <FileCode2 size={22} strokeWidth={1.4} className="text-[var(--lx-text-2)]" /> : <FileText size={22} strokeWidth={1.4} className="text-[var(--lx-text-2)]" />}
                <span className="text-[13px] truncate" title={e.name}>{e.name.split('/').pop()}</span>
                <span className="text-[11px] text-[var(--lx-text-3)]">{day(e.updatedAt)} · {sz(e.size)}</span>
              </button>
            ))}
          </div>
        )}
        {entries && shown.length === 0 && <div className="py-6 text-center text-[14px] text-[var(--lx-text-2)]">{tr('还没有文件。')}</div>}
      </div>

      {!tipGone && (
        <div className="m-4 mt-6 rounded-xl border border-[var(--lx-border)] p-4 text-[13px] text-[var(--lx-text-2)] flex gap-3">
          <FileText size={30} strokeWidth={1.2} className="shrink-0 text-[var(--lx-text-2)]" />
          <div className="flex-1"><div className="text-[var(--lx-text)] font-medium mb-0.5">{tr('助手可以创建文件')}</div>{tr('在任何对话里让它写文档、文件、产物或新建文件夹，助手会把它们整理在这个面板里。')}</div>
          <button type="button" aria-label={tr('关闭提示')} className="self-start text-[var(--lx-text-3)] hover:text-[var(--lx-text)]" onClick={() => { setTipGone(true); try { localStorage.setItem('lx.libTip', '1'); } catch { /* 无存储 */ } }}><X size={16} /></button>
        </div>
      )}
    </PanelShell>
  );
}
