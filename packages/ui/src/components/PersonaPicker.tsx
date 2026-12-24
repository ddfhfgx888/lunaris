import { tr } from '../i18n';
import { useEffect, useRef, useState } from 'react';
import { Search } from 'lucide-react';
import { api, ApiError } from '../lib/api';
import type { PersonaRef } from '../lib/personaPrefs';
import { Modal, cx, fieldCls, fieldStyle } from './ui';

/** 对话里“选择人格…”：搜索并挑一个，仅本会话临时使用（不改变账号人格）。 */
export function PersonaPicker({ onClose, onPick }: { onClose: () => void; onPick: (p: PersonaRef) => void }) {
  const [q, setQ] = useState('');
  const [items, setItems] = useState<{ id: string; name: string; description: string; sample?: string[] }[]>([]);
  const [loading, setLoading] = useState(true);
  const [err, setErr] = useState('');
  const seq = useRef(0);
  useEffect(() => {
    const my = ++seq.current;
    const t = setTimeout(() => {
      setLoading(true); setErr('');
      const p = new URLSearchParams({ pageSize: '40' });
      if (q.trim()) p.set('q', q.trim());
      api<{ data: typeof items }>(`/catalog/personas?${p}`).then(r => { if (my === seq.current) setItems(r.data); })
        .catch(e => { if (my === seq.current) setErr(e instanceof ApiError ? e.message : tr('加载失败')); })
        .finally(() => { if (my === seq.current) setLoading(false); });
    }, 200);
    return () => clearTimeout(t);
  }, [q]);
  return (
    <Modal title={tr('选择人格（仅本会话）')} onClose={onClose}>
      <div className="flex flex-col gap-3 min-w-0">
        <div className="relative">
          <Search size={15} className="absolute left-3 top-1/2 -translate-y-1/2 text-[var(--lx-text-2)]" />
          <input autoFocus value={q} onChange={e => setQ(e.target.value)} placeholder={tr('搜索人格：猫娘、傲娇、温柔……')} aria-label={tr('搜索人格')} className={cx(fieldCls, 'h-9 pl-9')} style={fieldStyle} />
        </div>
        {err && <div className="text-sm text-[var(--lx-danger)]">{err}</div>}
        <div className="flex flex-col gap-1.5 max-h-[52vh] overflow-y-auto -mx-1 px-1">
          {!loading && items.length === 0 && !err && <div className="text-sm text-[var(--lx-text-2)] py-4 text-center">{tr('没有符合条件的人格。')}</div>}
          {items.map(it => (
            <button key={it.id} type="button" onClick={() => onPick({ id: it.id, name: it.name })}
              className="text-left p-3 rounded-lg border border-[var(--lx-border)] hover:bg-[var(--lx-hover)] min-w-0">
              <div className="text-[14.5px] font-medium break-words">{it.name}</div>
              <div className="text-[13px] text-[var(--lx-text-2)] line-clamp-2 break-words">{it.description}</div>
              {it.sample?.[0] && <div className="text-[12.5px] text-[var(--lx-text-2)] mt-0.5 truncate">“{it.sample[0]}”</div>}
            </button>
          ))}
        </div>
        <p className="text-[12.5px] text-[var(--lx-text-2)] m-0">{tr('只对当前对话生效，不会改变你账号里的“我的人格”。')}</p>
      </div>
    </Modal>
  );
}
