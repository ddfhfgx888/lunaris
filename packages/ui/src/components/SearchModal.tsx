import { tr } from '../i18n';
import { useEffect, useMemo, useRef, useState } from 'react';
import { createPortal } from 'react-dom';
import { CornerDownLeft, Layers, MessageCircle, Search, Shapes, SquarePen, X } from 'lucide-react';
import { api } from '../lib/api';
import { useEscapeLayer, useFocusTrap, useScrollLock } from '../lib/overlay';
import type { ArtifactEntry } from './Pages';
import type { ChatItem } from './Sidebar';
import { IconButton, cx } from './ui';

type Kind = 'all' | 'chats' | 'artifacts' | 'projects';
type Hit = { key: string; kind: 'chat' | 'artifact' | 'project' | 'action'; title: string; sub?: string; run: () => void };

const kinds: [Kind, string][] = [['all', tr('全部')], ['chats', tr('对话')], ['artifacts', tr('产物')], ['projects', tr('项目')]];

/** 命令面板（Ctrl/⌘+K 高频键盘入口）：零开关动画，即按即现；支持全局栈顶 Esc、焦点陷阱、方向键导航 */
export function SearchModal({ chats, onOpenChat, onOpenArtifact, onOpenProject, onNew, onClose }: {
  chats: ChatItem[]; onOpenChat: (id: string) => void; onOpenArtifact: (a: ArtifactEntry) => void; onOpenProject: (id: string) => void; onNew: () => void; onClose: () => void;
}) {
  const [q, setQ] = useState('');
  const [kind, setKind] = useState<Kind>('all');
  const [sel, setSel] = useState(0);
  const [artifacts, setArtifacts] = useState<ArtifactEntry[]>([]);
  const [projects, setProjects] = useState<{ id: string; name: string }[]>([]);
  const listRef = useRef<HTMLDivElement>(null);
  const boxRef = useRef<HTMLDivElement>(null);

  useEscapeLayer(true, onClose);
  useScrollLock(true);
  useFocusTrap(boxRef, true);

  useEffect(() => {
    api<{ data: ArtifactEntry[] }>('/artifacts').then(r => setArtifacts(r.data)).catch(() => {});
    api<{ data: { id: string; name: string }[] }>('/projects').then(r => setProjects(r.data)).catch(() => {});
  }, []);

  const hits = useMemo<Hit[]>(() => {
    const m = (s: string) => !q || s.toLowerCase().includes(q.toLowerCase());
    const out: Hit[] = [];
    if (kind === 'all' || kind === 'chats') chats.filter(c => m(c.title || tr('新对话'))).slice(0, kind === 'all' && !q ? 7 : 30)
      .forEach(c => out.push({ key: 'c' + c.id, kind: 'chat', title: c.title || tr('新对话'), run: () => onOpenChat(c.id) }));
    if (kind === 'all' || kind === 'artifacts') artifacts.filter(a => m(a.title)).slice(0, kind === 'all' ? 5 : 30)
      .forEach(a => out.push({ key: 'a' + a.chatId + a.identifier, kind: 'artifact', title: a.title, sub: a.type, run: () => onOpenArtifact(a) }));
    if (kind === 'all' || kind === 'projects') projects.filter(p => m(p.name)).slice(0, kind === 'all' ? 5 : 30)
      .forEach(p => out.push({ key: 'p' + p.id, kind: 'project', title: p.name, run: () => onOpenProject(p.id) }));
    if (kind === 'all' && !q) out.push({ key: 'new', kind: 'action', title: tr('新对话'), run: onNew });
    return out;
  }, [q, kind, chats, artifacts, projects, onOpenChat, onOpenArtifact, onOpenProject, onNew]);

  useEffect(() => setSel(0), [q, kind]);
  useEffect(() => { listRef.current?.querySelector('[aria-selected=true]')?.scrollIntoView({ block: 'nearest' }); }, [sel]);

  function onKey(e: React.KeyboardEvent) {
    if (e.key === 'ArrowDown') { e.preventDefault(); setSel(s => Math.min(hits.length - 1, s + 1)); }
    else if (e.key === 'ArrowUp') { e.preventDefault(); setSel(s => Math.max(0, s - 1)); }
    else if (e.key === 'Enter' && hits[sel]) { e.preventDefault(); const h = hits[sel]; onClose(); h.run(); }
    else if ((e.key === 'ArrowLeft' || e.key === 'ArrowRight') && !q) {
      e.preventDefault();
      const i = kinds.findIndex(k => k[0] === kind);
      setKind(kinds[(i + (e.key === 'ArrowRight' ? 1 : kinds.length - 1)) % kinds.length][0]);
    }
  }

  const icon = (k: Hit['kind']) => k === 'chat' ? <MessageCircle size={18} strokeWidth={1.5} /> : k === 'artifact' ? <Shapes size={18} strokeWidth={1.5} /> : k === 'project' ? <Layers size={18} strokeWidth={1.5} /> : <SquarePen size={18} strokeWidth={1.5} />;
  const kbd = (t: string) => <kbd className="px-1.5 h-5 grid place-items-center rounded border border-[var(--lx-border-strong)] bg-[var(--lx-surface)] text-[11px] leading-none">{t}</kbd>;
  const recents = hits.filter(h => h.kind !== 'action');
  const actions = hits.filter(h => h.kind === 'action');

  if (typeof document === 'undefined') return null;

  return createPortal(
    <div
      className="fixed inset-0 z-50 flex justify-center items-start pt-[12dvh] px-4 bg-black/35"
      onPointerDown={e => { if (e.target === e.currentTarget) onClose(); }}
      role="dialog"
      aria-modal="true"
      aria-label={tr('搜索')}
    >
      <div
        ref={boxRef}
        tabIndex={-1}
        className="lx-pop w-full max-w-[680px] flex flex-col overflow-hidden outline-none"
        style={{ borderRadius: 'var(--lx-radius-dialog)' }}
        onKeyDown={onKey}
      >
        <div className="flex items-center gap-2.5 px-4 pt-3.5 pb-1">
          <Search size={18} className="text-[var(--lx-text-3)] shrink-0 ml-1" aria-hidden />
          <input
            autoFocus
            value={q}
            onChange={e => setQ(e.target.value)}
            placeholder={tr('搜索对话、产物与项目…')}
            aria-label={tr('搜索')}
            enterKeyHint="search"
            className="flex-1 h-9 bg-transparent outline-none text-[16px]"
          />
          <IconButton label={tr('关闭')} className="!h-8 !w-8" onClick={onClose}><X size={18} /></IconButton>
        </div>
        <div className="flex gap-1 px-4 pt-2 pb-2.5 border-b border-[var(--lx-border)]" role="tablist">
          {kinds.map(([k, label]) => (
            <button
              key={k}
              type="button"
              role="tab"
              aria-selected={kind === k}
              onClick={() => setKind(k)}
              className={cx(
                'h-8 px-3 rounded-lg text-[14px] transition-colors duration-100 ease-[var(--lx-ease-out)]',
                kind === k ? 'bg-[var(--lx-selected)] font-medium text-[var(--lx-text)]' : 'text-[var(--lx-text-2)] hover:bg-[var(--lx-hover)]',
              )}
            >
              {label}
            </button>
          ))}
        </div>
        <div ref={listRef} className="max-h-[52dvh] min-h-[220px] overflow-y-auto p-2 overscroll-contain" role="listbox">
          {recents.length > 0 && <div className="px-3 pt-2 pb-1.5 text-[12px] text-[var(--lx-text-2)]">{q ? tr('结果') : tr('最近')}</div>}
          {recents.map(h => {
            const i = hits.indexOf(h);
            return (
              <button
                key={h.key}
                type="button"
                role="option"
                aria-selected={sel === i}
                onMouseMove={() => setSel(i)}
                onClick={() => { onClose(); h.run(); }}
                className={cx('w-full flex items-center gap-3 h-10 px-3 rounded-lg text-left text-[15px]', sel === i && 'bg-[var(--lx-selected)]')}
              >
                <span className="text-[var(--lx-text-2)]">{icon(h.kind)}</span>
                <span className="flex-1 min-w-0 truncate">{h.title}</span>
                {h.sub && <span className="text-[12px] text-[var(--lx-text-3)]">{h.sub}</span>}
                {sel === i && <CornerDownLeft size={15} className="text-[var(--lx-text-2)]" />}
              </button>
            );
          })}
          {actions.length > 0 && <div className="px-3 pt-4 pb-1.5 text-[12px] text-[var(--lx-text-2)]">{tr('操作')}</div>}
          {actions.map(h => {
            const i = hits.indexOf(h);
            return (
              <button
                key={h.key}
                type="button"
                role="option"
                aria-selected={sel === i}
                onMouseMove={() => setSel(i)}
                onClick={() => { onClose(); h.run(); }}
                className={cx('w-full flex items-center gap-3 h-10 px-3 rounded-lg text-left text-[15px]', sel === i && 'bg-[var(--lx-selected)]')}
              >
                <span className="text-[var(--lx-text-2)]">{icon(h.kind)}</span><span className="flex-1">{h.title}</span>
                {sel === i && <CornerDownLeft size={15} className="text-[var(--lx-text-2)]" />}
              </button>
            );
          })}
          {hits.length === 0 && <div className="py-12 text-center text-[var(--lx-text-2)]">{tr('没有找到结果')}</div>}
        </div>
        <div className="flex items-center gap-5 px-5 h-11 border-t border-[var(--lx-border)] text-[12px] text-[var(--lx-text-2)] max-sm:hidden">
          <span className="flex items-center gap-1.5">{tr('关闭 ')}{kbd('Esc')}</span>
          <span className="flex items-center gap-1.5">{tr('切换类型 ')}{kbd('←')}{kbd('→')}</span>
          <span className="flex items-center gap-1.5">{tr('打开 ')}{kbd('↵')}</span>
        </div>
      </div>
    </div>,
    document.body,
  );
}
