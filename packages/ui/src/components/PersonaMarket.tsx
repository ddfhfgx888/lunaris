import { tr } from '../i18n';
import { useCallback, useEffect, useRef, useState } from 'react';
import { Check, Search, Star, X } from 'lucide-react';
import { api, ApiError } from '../lib/api';
import { Button } from './Button';
import { Drawer as SlideDrawer, IconButton, cx, fieldCls, fieldStyle } from './ui';
import { isFavPersona, toggleFavPersona, touchRecentPersona } from '../lib/personaPrefs';
import { notifyPersonalizationChanged, type Persona } from './Personalization';

/** 个性化市场里的“人格”与“任务助手”两个标签页。
 *  人格 = 账号级通用性格，作用于所有对话（设为我的人格）；任务助手 = 面试官、代码评审等单一任务，创建为“我的助手”，不写入全局。 */

export type PersonaDef = { traits: string; speech: string; address: string; emotion: string; boundaries?: string };
export type MarketItem = {
  id: string; kind: 'persona' | 'assistant'; name: string; description: string; category: string; tags: string[]; author: string; license: string; licenseNote?: string;
  origin?: 'builtin' | 'custom'; applied?: boolean; installed?: boolean; installedId?: string;
  persona?: PersonaDef; sample?: string[]; instructions?: string; assistant?: { instructions: string };
};
type Facet = { id: string; name: string; count: number };
type ListResp = { data: MarketItem[]; total: number; page: number; pageSize: number; facets: { categories: Facet[] }; appliedId?: string };
export type MyPersona = { presetId?: string; name: string } & PersonaDef;

const PAGE = 24;
const noteCls = 'text-[12.5px] text-[var(--lx-text-2)]';
export const PERSONA_FIELDS: [keyof PersonaDef, string][] = [['traits', tr('性格')], ['speech', tr('说话方式与口癖')], ['address', tr('对你的称呼')], ['emotion', tr('情绪表达')], ['boundaries', tr('边界')]];

export function PersonaMarket({ kind, onGoAssistants, onChanged }: { kind: 'persona' | 'assistant'; onGoAssistants?: () => void; onChanged?: () => void }) {
  const isP = kind === 'persona';
  const [q, setQ] = useState('');
  const [dq, setDq] = useState('');
  const [cat, setCat] = useState('');
  const [page, setPage] = useState(1);
  const [items, setItems] = useState<MarketItem[]>([]);
  const [total, setTotal] = useState(0);
  const [cats, setCats] = useState<Facet[]>([]);
  const [loading, setLoading] = useState(false);
  const [err, setErr] = useState('');
  const [open, setOpen] = useState<MarketItem | null>(null);
  const [notes, setNotes] = useState<Record<string, { ok: boolean; text: string }>>({});
  const [busy, setBusy] = useState('');
  const seq = useRef(0);

  useEffect(() => { const t = setTimeout(() => setDq(q.trim()), 250); return () => clearTimeout(t); }, [q]);
  useEffect(() => { setPage(1); }, [dq, cat, kind]);
  useEffect(() => { setCat(''); setQ(''); setNotes({}); setOpen(null); }, [kind]);
  useEffect(() => {
    const my = ++seq.current;
    setLoading(true); setErr('');
    const p = new URLSearchParams({ page: String(page), pageSize: String(PAGE) });
    if (dq) p.set('q', dq);
    if (cat) p.set('category', cat);
    api<ListResp>(`/catalog/${isP ? 'personas' : 'assistants'}?${p}`).then(r => {
      if (my !== seq.current) return;
      setItems(prev => page === 1 ? r.data : [...prev, ...r.data]);
      setTotal(r.total); setCats(r.facets.categories);
    }).catch(e => { if (my === seq.current) setErr(e instanceof ApiError ? e.message : tr('加载失败')); })
      .finally(() => { if (my === seq.current) setLoading(false); });
  }, [dq, cat, page, kind, isP]);

  const mark = useCallback((id: string, patch: Partial<MarketItem>) => {
    setItems(list => list.map(i => (i.id === id ? { ...i, ...patch } : isP && patch.applied ? { ...i, applied: false } : i)));
    setOpen(o => (o && o.id === id ? { ...o, ...patch } : o));
  }, [isP]);

  async function install(it: MarketItem) {
    setBusy(it.id); setNotes(n => ({ ...n, [it.id]: { ok: true, text: isP ? tr('正在设置…') : tr('正在创建…') } }));
    try {
      if (isP) {
        const res = await api<Partial<Persona>>(`/catalog/personas/${it.id}/install`, 'POST', { target: 'global' });
        touchRecentPersona({ id: it.id, name: it.name });
        mark(it.id, { applied: true });
        notifyPersonalizationChanged({ ...res, persona: res?.persona ?? { presetId: it.id, name: it.name, ...(it.persona ?? { traits: '', speech: '', address: '', emotion: '' }) } });
        setNotes(n => ({ ...n, [it.id]: { ok: true, text: tr('已设为我的人格，所有对话都会用这个性格说话') } }));
      } else {
        const r = await api<{ assistantId: string; existing: boolean }>(`/catalog/assistants/${it.id}/install`, 'POST', { target: 'assistant' });
        mark(it.id, { installed: true, installedId: r.assistantId });
        setNotes(n => ({ ...n, [it.id]: { ok: true, text: r.existing ? tr('你已经有这个助手了') : tr('已创建，可在侧边栏“助手”里查看，开始新对话时选用') } }));
      }
      onChanged?.();
    } catch (x) {
      setNotes(n => ({ ...n, [it.id]: { ok: false, text: x instanceof ApiError ? x.message : tr('操作失败') } }));
    } finally { setBusy(''); }
  }

  const catName = (id: string) => cats.find(c => c.id === id)?.name ?? id;
  return (
    <div className="flex flex-col gap-3 min-w-0">
      <div className="relative">
        <Search size={15} className="absolute left-3 top-1/2 -translate-y-1/2 text-[var(--lx-text-2)]" />
        <input value={q} onChange={e => setQ(e.target.value)} placeholder={isP ? tr('搜索人格：名称、说明、标签（如 猫娘、傲娇、温柔）') : tr('搜索任务助手：名称、说明、标签')} aria-label={isP ? tr('搜索人格') : tr('搜索任务助手')} className={cx(fieldCls, 'h-9 pl-9')} style={fieldStyle} />
      </div>
      <div className="flex gap-2 overflow-x-auto pb-1 -mx-1 px-1" role="tablist" aria-label={tr('分类')}>
        {[{ id: '', name: tr('全部'), count: cats.reduce((s, c) => s + c.count, 0) }, ...cats].map(c => (
          <button key={c.id} type="button" role="tab" aria-selected={cat === c.id} onClick={() => setCat(c.id)}
            className={cx('shrink-0 h-8 px-3 rounded-full text-[13.5px] border whitespace-nowrap', cat === c.id ? 'bg-[var(--lx-text)] text-[var(--lx-bg)] border-transparent' : 'border-[var(--lx-border)] hover:bg-[var(--lx-hover)]')}>
            {c.name}<span className="opacity-60 ml-1">{c.count}</span>
          </button>
        ))}
      </div>
      {err && <div className="text-sm text-[var(--lx-danger)]">{err}</div>}
      {!err && !loading && items.length === 0 && <div className="text-sm text-[var(--lx-text-2)] py-6 text-center">{tr('没有符合条件的条目')}{dq ? tr('，换个关键词试试') : ''}{tr('。')}</div>}
      <div className="grid gap-3 grid-cols-1 min-[620px]:grid-cols-2">
        {items.map(it => {
          const note = notes[it.id];
          const done = isP ? it.applied : it.installed;
          return (
            <div key={it.id} className="flex flex-col gap-2 p-4 rounded-xl border border-[var(--lx-border)] bg-[var(--lx-surface)] min-w-0">
              <div className="flex items-start gap-2 min-w-0">
                <div className="flex-1 min-w-0">
                  <div className="text-[15px] font-medium break-words">{it.name}</div>
                  <div className="text-[12.5px] text-[var(--lx-text-2)] truncate">{catName(it.category)}</div>
                </div>
                {done && <span className="inline-flex items-center gap-1 text-[12.5px] text-[var(--lx-success)] shrink-0"><Check size={13} />{isP ? tr('我的人格') : tr('已创建')}</span>}
              </div>
              <p className="text-[13.5px] text-[var(--lx-text-2)] line-clamp-2 break-words">{it.description}</p>
              {isP && it.sample?.[0] && (
                <blockquote className="m-0 pl-2.5 border-l-2 border-[var(--lx-border-strong)] text-[13px] text-[var(--lx-text)] line-clamp-2 break-words">“{it.sample[0]}”</blockquote>
              )}
              {it.tags.length > 0 && <div className="flex flex-wrap gap-1">{it.tags.slice(0, 4).map(t => <span key={t} className="px-1.5 h-5 inline-flex items-center rounded bg-[var(--lx-hover)] text-[11.5px] text-[var(--lx-text-2)]">{t}</span>)}</div>}
              <div className="flex items-center gap-2 mt-auto pt-1">
                <div className={cx('flex-1 min-w-0 text-[12.5px]', note?.ok === false ? 'text-[var(--lx-danger)]' : 'text-[var(--lx-text-2)]')} role={note ? 'status' : undefined}>
                  {note?.text}
                  {note?.ok && !isP && onGoAssistants && it.installed && <> <button type="button" className="underline" onClick={onGoAssistants}>{tr('去看看')}</button></>}
                </div>
                <Button size="sm" className="shrink-0" onClick={() => setOpen(it)}>{tr('详情')}</Button>
                {!done && <Button size="sm" variant="primary" className="shrink-0" disabled={busy === it.id} onClick={() => install(it)}>{busy === it.id ? tr('处理中…') : isP ? tr('设为我的人格') : tr('创建为我的助手')}</Button>}
              </div>
            </div>
          );
        })}
      </div>
      {items.length < total && (
        <div className="flex justify-center py-2"><Button onClick={() => setPage(p => p + 1)} disabled={loading}>{loading ? tr('加载中…') : tr('加载更多（{0}/{1}）', items.length, total)}</Button></div>
      )}
      {loading && items.length === 0 && <div className="text-sm text-[var(--lx-text-2)] py-6 text-center">{tr('加载中…')}</div>}
      <p className={cx(noteCls, 'pt-1')}>
        {isP
          ? tr('人格由 Lunaris 原创编写，只决定性格与说话方式，作用于你的所有对话；不会改变模型身份与安全规则，也不会影响回答的准确性。情绪陪伴类不替代专业心理咨询。单个对话可在输入框“+”菜单里临时切换。')
          : tr('任务助手面向单一任务（面试、代码评审、翻译审校等），创建后出现在侧边栏“助手”，开始新对话时选用；不会改变你的全局人格。')}
      </p>
      <Drawer item={open} busy={open ? busy === open.id : false} note={open ? notes[open.id] : undefined} onClose={() => setOpen(null)} onInstall={() => open && install(open)} />
    </div>
  );
}

function Drawer({ item, busy, note, onClose, onInstall }: { item: MarketItem | null; busy: boolean; note?: { ok: boolean; text: string }; onClose: () => void; onInstall: () => void }) {
  const isP = item?.kind === 'persona';
  const [fav, setFav] = useState(() => (item ? isFavPersona(item.id) : false));
  useEffect(() => { setFav(item ? isFavPersona(item.id) : false); }, [item?.id]); // eslint-disable-line react-hooks/exhaustive-deps
  const done = item ? (isP ? item.applied : item.installed) : false;
  return (
    <SlideDrawer open={!!item} onClose={onClose} side="right" title={item?.name ?? ''} bare width="w-[min(460px,92vw)]">
      {item && (
        <>
          <div className="flex items-center gap-2 px-5 h-14 shrink-0 border-b border-[var(--lx-border)] lx-safe-top">
            <h3 className="font-semibold text-[16px] flex-1 min-w-0 truncate">{item.name}</h3>
            {done && <span className="inline-flex items-center gap-1 text-[12.5px] text-[var(--lx-success)] shrink-0"><Check size={13} />{isP ? tr('我的人格') : tr('已创建')}</span>}
            {isP && <IconButton label={fav ? tr('取消收藏') : tr('收藏')} onClick={() => setFav(toggleFavPersona({ id: item.id, name: item.name }))}><Star size={18} fill={fav ? 'currentColor' : 'none'} /></IconButton>}
            <IconButton label={tr('关闭')} onClick={onClose}><X size={18} /></IconButton>
          </div>
          <div className="flex-1 min-h-0 overflow-y-auto overscroll-contain p-5 flex flex-col gap-4">
          <p className="text-[14px] text-[var(--lx-text-2)] break-words">{item.description}</p>
          {isP && item.persona && (
            <>
              <dl className="m-0 flex flex-col gap-3">
                {PERSONA_FIELDS.map(([k, label]) => item.persona![k] ? (
                  <div key={k} className="min-w-0"><dt className="text-[12.5px] text-[var(--lx-text-2)]">{label}</dt><dd className="m-0 text-[14px] break-words leading-relaxed">{item.persona![k]}</dd></div>
                ) : null)}
              </dl>
              {item.sample && item.sample.length > 0 && (
                <div>
                  <div className="text-[12.5px] text-[var(--lx-text-2)] mb-1.5">{tr('示例口吻')}</div>
                  <div className="flex flex-col gap-2">{item.sample.map(s => <div key={s} className="p-3 rounded-lg bg-[var(--lx-hover)] text-[14px] break-words">“{s}”</div>)}</div>
                </div>
              )}
              <p className={noteCls}>{tr('称呼里的 ')}{'{nickname}'}{tr(' 会替换成你在个性化里设置的昵称；没有昵称时自动忽略。设为我的人格后，所有对话都按这个性格说话，不影响回答的准确与安全。')}</p>
            </>
          )}
          {!isP && item.assistant && (
            <div className="min-w-0">
              <div className="text-[12.5px] text-[var(--lx-text-2)] mb-1.5">{tr('助手指令（')}{[...item.assistant.instructions].length}{tr(' 字）')}</div>
              <pre className="whitespace-pre-wrap break-words text-[13.5px] leading-relaxed p-3 rounded-lg border border-[var(--lx-border)] bg-[var(--lx-bg)] font-sans m-0">{item.assistant.instructions}</pre>
            </div>
          )}
          <div className={noteCls}>{item.author} · {item.license === 'LicenseRef-Lunaris-original' ? tr('原创（Lunaris）') : item.license}</div>
        </div>
          <div className="shrink-0 border-t border-[var(--lx-border)] p-4 flex flex-col gap-2 lx-safe-bottom">
            {note && <div className={cx('text-sm', note.ok ? 'text-[var(--lx-success)]' : 'text-[var(--lx-danger)]')} role="status">{note.text}</div>}
            <div className="flex flex-wrap gap-2 justify-end">
              <Button onClick={onClose}>{tr('关闭')}</Button>
              {!done && <Button variant="primary" disabled={busy} onClick={onInstall}>{busy ? tr('处理中…') : isP ? tr('设为我的人格') : tr('创建为我的助手')}</Button>}
            </div>
          </div>
        </>
      )}
    </SlideDrawer>
  );
}
