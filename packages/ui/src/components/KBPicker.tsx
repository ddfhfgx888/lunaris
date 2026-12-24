// 选择要引用的团队知识库：对话顶部、项目设置与助手表单共用。
import { tr } from '../i18n';
import { useEffect, useState } from 'react';
import { BookOpen, Check } from 'lucide-react';
import { api } from '../lib/api';
import { MenuItem, Popover, cx } from './ui';
import type { KB } from './TeamPage';

/** 当前团队的知识库；不在团队里时为空。refresh 变化时重新拉取（在团队页新建或上传后切回来能看到） */
export function useKBs(enabled = true, refresh = '') {
  const [list, setList] = useState<KB[]>([]);
  useEffect(() => {
    if (!enabled) { setList([]); return; }
    api<{ data: KB[] }>('/team/kbs').then(r => setList(r.data)).catch(() => setList([]));
  }, [enabled, refresh]);
  return list;
}

export function KBPicker({ list, value, onChange, align = 'right' }: { list: KB[]; value: string[]; onChange: (ids: string[]) => void; align?: 'left' | 'right' }) {
  if (!list.length) return null;
  const n = value.filter(id => list.some(k => k.id === id)).length;
  return (
    <Popover align={align} width="w-64" trigger={({ open, toggle }) => (
      <button type="button" aria-expanded={open} onClick={toggle}
        className={cx('inline-flex items-center gap-1.5 h-8 px-2.5 rounded-lg text-[13.5px] hover:bg-[var(--lx-hover)]', n ? 'text-[var(--lx-accent)]' : 'text-[var(--lx-text-2)]')}>
        <BookOpen size={15} />{tr('知识库')}{n ? ` ${n}` : ''}
      </button>
    )}>
      {() => (
        <div role="menu" aria-label={tr('引用的知识库')}>
          {list.map(k => {
            const on = value.includes(k.id);
            return <MenuItem key={k.id} title={k.name} hint={tr('{0} 个文档', k.readyCount)} right={on ? <Check size={16} /> : undefined}
              onClick={() => onChange(on ? value.filter(x => x !== k.id) : [...value, k.id])} />;
          })}
        </div>
      )}
    </Popover>
  );
}
