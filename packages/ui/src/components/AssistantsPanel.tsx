// 我的助手：卡片网格 + 一键起步模板 + 结构化创建 / 编辑弹窗（替代原裸表单与原生下拉框）。
import { tr } from '../i18n';
import { useCallback, useEffect, useMemo, useState, type ReactNode } from 'react';
import {
  ArrowRight, BookOpen, Check, ChevronDown, Code2, Cpu, Globe, Languages, Lock,
  MessageSquarePlus, Pencil, PenLine, Plus, Search, SlidersHorizontal, Store, Trash2, Users,
} from 'lucide-react';
import { api, ApiError } from '../lib/api';
import { showToast } from '../lib/copy';
import { confirmDialog } from '../lib/dialogs';
import { Button } from './Button';
import { KBPicker, useKBs } from './KBPicker';
import { IconButton, Modal, Popover, cx, fieldCls } from './ui';

export type AssistantItem = {
  id: string;
  name: string;
  description: string;
  instructions: string;
  defaultModel: string;
  visibility: 'private' | 'org';
  mine?: boolean;
  kbIds?: string[];
};

type Draft = {
  id?: string;
  name: string;
  description: string;
  instructions: string;
  defaultModel: string;
  visibility: 'private' | 'org';
  kbIds?: string[];
};

const EMPTY_DRAFT: Draft = { name: '', description: '', instructions: '', defaultModel: '', visibility: 'private' };

const STARTERS: { name: string; description: string; instructions: string; icon: ReactNode }[] = [
  {
    name: tr('代码评审专家'),
    description: tr('聚焦架构隐患、边界条件与性能瓶颈'),
    instructions: tr('你是一位严谨的资深软件工程师。请针对我提供的代码，按“高危缺陷 → 逻辑与边界 → 可读性与性能”的顺序给出具体修改建议，并附上可直接落地的精简代码片段，避免空泛表扬。'),
    icon: <Code2 size={18} strokeWidth={1.6} />,
  },
  {
    name: tr('中英润色翻译'),
    description: tr('信达雅地道改写，保留专业术语与语气'),
    instructions: tr('你是精通中英双语的资深技术与商业编辑。自动识别输入语种并互译：保证专业术语准确、句式地道自然；若原文有歧义或可更精炼，在译文后简短列出 1–2 条可选表达。'),
    icon: <Languages size={18} strokeWidth={1.6} />,
  },
  {
    name: tr('结构化写作助手'),
    description: tr('把零散想法整理成清晰方案与文档'),
    instructions: tr('你擅长将零散要点整理为结构严谨、克制精炼的中文文档。先提炼核心结论，再分点展开，避免套话与堆砌形容词；必要时用表格对比关键方案。'),
    icon: <PenLine size={18} strokeWidth={1.6} />,
  },
];

const fail = (e: unknown) => showToast(e instanceof ApiError ? e.message : tr('操作失败'), 'err');

function modelLabel(models: { id: string; displayName: string }[], id: string) {
  if (!id) return '';
  return models.find(m => m.id === id)?.displayName ?? id;
}

/** 助手创建 / 编辑弹窗：自定义模型选择器 + 可见范围分段控件 + 清晰表单层级 */
export function AssistantEditorModal({
  initial,
  models,
  onClose,
  onSaved,
}: {
  initial: Draft;
  models: { id: string; displayName: string }[];
  onClose: () => void;
  onSaved: () => void;
}) {
  const [f, setF] = useState<Draft>(initial);
  const [busy, setBusy] = useState(false);
  const [mq, setMq] = useState('');
  const teamKbs = useKBs(); // 不在团队里时为空，选择器不显示

  const editing = !!f.id;
  const filteredModels = useMemo(() => {
    const q = mq.trim().toLowerCase();
    if (!q) return models;
    return models.filter(m => m.displayName.toLowerCase().includes(q) || m.id.toLowerCase().includes(q));
  }, [models, mq]);

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    if (!f.name.trim() || busy) return;
    setBusy(true);
    try {
      const payload = {
        name: f.name.trim(),
        description: f.description.trim(),
        instructions: f.instructions,
        defaultModel: f.defaultModel,
        visibility: f.visibility,
        ...(f.kbIds !== initial.kbIds ? { kbIds: f.kbIds } : {}), // 没动过就不传，避免覆盖
      };
      if (editing) {
        await api(`/assistants/${f.id}`, 'PATCH', payload);
        showToast(tr('已更新助手'));
      } else {
        await api('/assistants', 'POST', payload);
        showToast(tr('已创建助手'));
      }
      onSaved();
    } catch (x) {
      fail(x);
    } finally {
      setBusy(false);
    }
  }

  const chosenModel = modelLabel(models, f.defaultModel);

  return (
    <Modal title={editing ? tr('编辑助手') : tr('新建助手')} onClose={onClose} wide>
      <form onSubmit={submit} className="flex flex-col gap-5">
        {/* 名称 + 简介 */}
        <div className="grid gap-4 sm:grid-cols-2">
          <label className="flex flex-col gap-1.5">
            <span className="text-[13px] font-medium text-[var(--lx-text)]">{tr('名称 ')}<span className="text-[var(--lx-accent)]">*</span>
            </span>
            <input
              autoFocus
              required
              maxLength={60}
              placeholder={tr('例如：代码评审专家、产品文案编辑')}
              value={f.name}
              onChange={e => setF({ ...f, name: e.target.value })}
              className={cx(fieldCls, 'h-10 rounded-xl bg-[var(--lx-surface)]')}
            />
          </label>
          <label className="flex flex-col gap-1.5">
            <span className="text-[13px] font-medium text-[var(--lx-text)]">{tr('一句话简介')}</span>
            <input
              maxLength={120}
              placeholder={tr('说明这个助手擅长做什么（可选）')}
              value={f.description}
              onChange={e => setF({ ...f, description: e.target.value })}
              className={cx(fieldCls, 'h-10 rounded-xl bg-[var(--lx-surface)]')}
            />
          </label>
        </div>

        {/* 默认模型（自定义弹层） + 可见范围（分段控件） */}
        <div className="grid gap-4 sm:grid-cols-2">
          <div className="flex flex-col gap-1.5">
            <span className="text-[13px] font-medium text-[var(--lx-text)]">{tr('默认模型')}</span>
            <Popover
              width="280px"
              trigger={({ open, toggle }) => (
                <button
                  type="button"
                  onClick={() => { if (!open) setMq(''); toggle(); }}
                  aria-expanded={open}
                  className={cx(
                    'h-10 w-full px-3 rounded-xl border border-[var(--lx-border)] bg-[var(--lx-surface)] text-[14px]',
                    'flex items-center justify-between gap-2 text-left transition-[border-color,background-color] duration-150',
                    'hover:border-[color-mix(in_srgb,var(--lx-text)_28%,transparent)] hover:bg-[var(--lx-hover)]',
                  )}
                >
                  <span className="inline-flex items-center gap-2 min-w-0">
                    <Cpu size={15} className="shrink-0 text-[var(--lx-text-3)]" />
                    <span className={cx('truncate', !chosenModel && 'text-[var(--lx-text-2)]')}>
                      {chosenModel || tr('跟随对话默认模型')}
                    </span>
                  </span>
                  <ChevronDown size={15} className={cx('shrink-0 text-[var(--lx-text-3)] transition-transform duration-150', open && 'rotate-180')} />
                </button>
              )}
            >
              {(close) => (
                <>
                  <div className="p-1.5 border-b border-[var(--lx-border)]">
                    <div className="relative">
                      <Search size={13} className="absolute left-2.5 top-1/2 -translate-y-1/2 text-[var(--lx-text-3)]" />
                      <input
                        autoFocus
                        value={mq}
                        onChange={e => setMq(e.target.value)}
                        placeholder={tr('筛选模型…')}
                        className="w-full h-8 pl-7 pr-2 rounded-lg bg-[var(--lx-card)] text-[13px] outline-none placeholder:text-[var(--lx-text-3)]"
                      />
                    </div>
                  </div>
                  <div className="max-h-60 overflow-y-auto p-1 flex flex-col gap-0.5">
                    <button
                      type="button"
                      onClick={() => { setF({ ...f, defaultModel: '' }); close(); }}
                      className={cx(
                        'w-full flex items-center justify-between gap-2 px-2.5 h-8 rounded-lg text-[13px] text-left transition-colors',
                        !f.defaultModel ? 'bg-[var(--lx-selected)] font-medium text-[var(--lx-text)]' : 'text-[var(--lx-text-2)] hover:bg-[var(--lx-hover)] hover:text-[var(--lx-text)]',
                      )}
                    >
                      <span>{tr('跟随对话默认模型')}</span>
                      {!f.defaultModel && <Check size={14} className="text-[var(--lx-accent)] shrink-0" />}
                    </button>
                    {filteredModels.map(m => (
                      <button
                        key={m.id}
                        type="button"
                        onClick={() => { setF({ ...f, defaultModel: m.id }); close(); }}
                        className={cx(
                          'w-full flex items-center justify-between gap-2 px-2.5 h-8 rounded-lg text-[13px] text-left transition-colors',
                          f.defaultModel === m.id ? 'bg-[var(--lx-selected)] font-medium text-[var(--lx-text)]' : 'text-[var(--lx-text)] hover:bg-[var(--lx-hover)]',
                        )}
                      >
                        <span className="truncate">{m.displayName}</span>
                        {f.defaultModel === m.id && <Check size={14} className="text-[var(--lx-accent)] shrink-0" />}
                      </button>
                    ))}
                    {filteredModels.length === 0 && (
                      <div className="px-2.5 py-4 text-center text-[12px] text-[var(--lx-text-3)]">{tr('没有匹配的模型')}</div>
                    )}
                  </div>
                </>
              )}
            </Popover>
          </div>

          <div className="flex flex-col gap-1.5">
            <span className="text-[13px] font-medium text-[var(--lx-text)]">{tr('可见范围')}</span>
            <div className="grid grid-cols-2 p-1 h-10 rounded-xl bg-[var(--lx-hover)] border border-[var(--lx-border)]" role="radiogroup" aria-label={tr('可见范围')}>
              {([
                ['private', tr('仅自己'), <Lock key="l" size={13} />],
                ['org', tr('团队共享'), <Users key="u" size={13} />],
              ] as const).map(([val, label, icon]) => {
                const active = f.visibility === val;
                return (
                  <button
                    key={val}
                    type="button"
                    role="radio"
                    aria-checked={active}
                    onClick={() => setF({ ...f, visibility: val })}
                    className={cx(
                      'inline-flex items-center justify-center gap-1.5 rounded-lg text-[13px] transition-[background-color,color,box-shadow] duration-150',
                      active
                        ? 'bg-[var(--lx-surface)] text-[var(--lx-text)] font-medium shadow-sm'
                        : 'text-[var(--lx-text-2)] hover:text-[var(--lx-text)]',
                    )}
                  >
                    {icon}{label}
                  </button>
                );
              })}
            </div>
          </div>
        </div>

        {teamKbs.length > 0 && <div className="-ml-2.5"><KBPicker align="left" list={teamKbs} value={f.kbIds ?? []} onChange={kbIds => setF({ ...f, kbIds })} /></div>}

        {/* 系统指令 */}
        <label className="flex flex-col gap-1.5">
          <div className="flex items-baseline justify-between gap-2">
            <span className="text-[13px] font-medium text-[var(--lx-text)]">{tr('系统指令')}</span>
            <span className="text-[12px] text-[var(--lx-text-3)] tabular-nums">{f.instructions.length}{tr(' 字')}</span>
          </div>
          <textarea
            rows={6}
            placeholder={tr('定义助手的角色、语气、输出结构与约束条件，例如：总是先给结论再展开分析，使用简体中文回答…')}
            value={f.instructions}
            onChange={e => setF({ ...f, instructions: e.target.value })}
            className={cx(
              fieldCls,
              'h-auto py-3 px-3.5 rounded-xl bg-[var(--lx-surface)] text-[14px] leading-relaxed resize-y min-h-[140px]',
            )}
          />
          <span className="text-[12px] text-[var(--lx-text-3)]">{tr('使用该助手新建对话时，这些指令会自动作为系统提示注入。')}</span>
        </label>

        {/* 底部操作栏 */}
        <div className="flex items-center justify-end gap-2.5 pt-2 border-t border-[var(--lx-border)]">
          <Button type="button" onClick={onClose}>{tr('取消')}</Button>
          <Button type="submit" variant="primary" disabled={busy || !f.name.trim()}>
            {busy ? tr('保存中…') : editing ? tr('保存修改') : tr('创建助手')}
          </Button>
        </div>
      </form>
    </Modal>
  );
}

/** 助手管理主体：卡片网格 + 空态起步模板 + 弹窗编辑 */
export function AssistantsPanel({
  models,
  onChanged,
  onUse,
  onMarket,
  createSignal = 0,
}: {
  models: { id: string; displayName: string }[];
  onChanged: () => void;
  onUse?: (id: string) => void;
  onMarket?: () => void;
  /** 外部点击右上角“新建助手”时递增，用于触发打开弹窗 */
  createSignal?: number;
}) {
  const [list, setList] = useState<AssistantItem[] | null>(null);
  const [q, setQ] = useState('');
  const [draft, setDraft] = useState<Draft | null>(null);

  const reload = useCallback(() => {
    api<{ data: AssistantItem[] }>('/assistants')
      .then(r => setList(r.data))
      .catch(() => setList([]));
  }, []);

  useEffect(reload, [reload]);
  useEffect(() => {
    if (createSignal > 0) setDraft({ ...EMPTY_DRAFT });
  }, [createSignal]);

  const done = () => { reload(); onChanged(); };

  const shown = useMemo(() => {
    const items = list ?? [];
    const term = q.trim().toLowerCase();
    if (!term) return items;
    return items.filter(a =>
      a.name.toLowerCase().includes(term)
      || a.description?.toLowerCase().includes(term)
      || a.instructions?.toLowerCase().includes(term),
    );
  }, [list, q]);

  const remove = async (a: AssistantItem) => {
    if (!(await confirmDialog({ title: tr('删除助手'), message: tr('删除助手「{0}」？已有对话不受影响。', a.name), confirmText: tr('删除'), danger: true }))) return;
    try {
      await api(`/assistants/${a.id}`, 'DELETE');
      showToast(tr('已删除助手'));
      done();
    } catch (x) {
      fail(x);
    }
  };

  const openStarter = (s: typeof STARTERS[number]) => {
    setDraft({
      name: s.name,
      description: s.description,
      instructions: s.instructions,
      defaultModel: '',
      visibility: 'private',
    });
  };

  if (list === null) {
    return (
      <div className="grid gap-3.5 md:grid-cols-2">
        {[0, 1].map(i => (
          <div key={i} className="h-[138px] rounded-2xl border border-[var(--lx-border)] bg-[var(--lx-card)] animate-pulse" />
        ))}
      </div>
    );
  }

  return (
    <div className="flex flex-col gap-6">
      {list.length === 0 ? (
        <>
          {/* 克制温润的空状态卡片 */}
          <div className="rounded-2xl border border-[var(--lx-border)] bg-[var(--lx-card)] px-6 py-10 flex flex-col items-center text-center">
            <span className="grid place-items-center h-12 w-12 rounded-2xl bg-[color-mix(in_srgb,var(--lx-accent)_12%,transparent)] text-[var(--lx-accent)] mb-4">
              <SlidersHorizontal size={22} strokeWidth={1.6} />
            </span>
            <h2 className="lx-serif text-[22px] font-medium text-[var(--lx-text)]">{tr('创建你的第一个助手')}</h2>
            <p className="text-[14px] text-[var(--lx-text-2)] mt-1.5 max-w-md leading-relaxed">{tr('将高频使用的提示词、回答风格和默认模型固化为助手；随时一键开启对话，或分享给团队成员。')}</p>
            <div className="flex items-center justify-center gap-2.5 mt-5 flex-wrap">
              <Button variant="primary" onClick={() => setDraft({ ...EMPTY_DRAFT })}>
                <Plus size={15} />{tr('新建助手')}</Button>
              {onMarket && (
                <Button onClick={onMarket}>
                  <Store size={15} />{tr('逛逛助手市场')}</Button>
              )}
            </div>
          </div>

          {/* 三个即用起步模板 */}
          <div>
            <div className="flex items-center justify-between mb-3">
              <h3 className="text-[13px] font-medium text-[var(--lx-text-2)]">{tr('从常用模板快速开始')}</h3>
            </div>
            <div className="grid gap-3 md:grid-cols-3">
              {STARTERS.map(s => (
                <button
                  key={s.name}
                  type="button"
                  onClick={() => openStarter(s)}
                  className={cx(
                    'group text-left p-4 rounded-2xl border border-[var(--lx-border)] bg-[var(--lx-surface)]',
                    'hover:bg-[var(--lx-card)] hover:border-[color-mix(in_srgb,var(--lx-text)_20%,transparent)]',
                    'transition-[background-color,border-color,transform] duration-150 ease-[var(--lx-ease-out)] active:scale-[0.985]',
                    'flex flex-col gap-2.5',
                  )}
                >
                  <div className="flex items-center justify-between">
                    <span className="grid place-items-center h-9 w-9 rounded-xl bg-[var(--lx-card)] border border-[var(--lx-border)] text-[var(--lx-text)] group-hover:text-[var(--lx-accent)] transition-colors">
                      {s.icon}
                    </span>
                    <ArrowRight size={15} className="text-[var(--lx-text-3)] opacity-0 -translate-x-1 group-hover:opacity-100 group-hover:translate-x-0 transition-[opacity,transform] duration-150" />
                  </div>
                  <div>
                    <div className="text-[14.5px] font-medium text-[var(--lx-text)]">{s.name}</div>
                    <div className="text-[12.5px] text-[var(--lx-text-2)] mt-0.5 leading-snug">{s.description}</div>
                  </div>
                </button>
              ))}
            </div>
          </div>
        </>
      ) : (
        <>
          {list.length > 3 && (
            <div className="relative max-w-xs">
              <Search size={15} className="absolute left-3 top-1/2 -translate-y-1/2 text-[var(--lx-text-3)]" />
              <input
                value={q}
                onChange={e => setQ(e.target.value)}
                placeholder={tr('搜索助手名称或指令…')}
                aria-label={tr('搜索助手')}
                className={cx(fieldCls, 'h-9 pl-9 rounded-xl bg-[var(--lx-surface)]')}
              />
            </div>
          )}

          {shown.length === 0 ? (
            <div className="py-10 text-center text-[14px] text-[var(--lx-text-2)]">{tr('没有匹配的助手。')}</div>
          ) : (
            <div className="grid gap-3.5 md:grid-cols-2">
              {shown.map(a => {
                const mName = modelLabel(models, a.defaultModel);
                const initialChar = (a.name.trim()[0] || 'A').toUpperCase();
                return (
                  <article
                    key={a.id}
                    className={cx(
                      'group rounded-2xl border border-[var(--lx-border)] bg-[var(--lx-card)] p-4 flex flex-col gap-3',
                      'hover:border-[color-mix(in_srgb,var(--lx-text)_22%,transparent)] transition-[border-color,background-color] duration-150',
                    )}
                  >
                    <div className="flex items-start gap-3">
                      <span className="grid place-items-center h-10 w-10 shrink-0 rounded-xl bg-[color-mix(in_srgb,var(--lx-accent)_12%,transparent)] text-[var(--lx-accent)] font-serif text-[17px] font-medium select-none">
                        {initialChar}
                      </span>
                      <div className="flex-1 min-w-0">
                        <div className="flex items-center gap-2 flex-wrap">
                          <h3 className="text-[15px] font-medium text-[var(--lx-text)] truncate">{a.name}</h3>
                          <span className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded-md text-[11px] bg-[var(--lx-surface)] border border-[var(--lx-border)] text-[var(--lx-text-2)]">
                            {a.visibility === 'org' ? <><Globe size={10} />{tr('团队共享')}</> : <><Lock size={10} />{tr('仅自己')}</>}
                          </span>
                        </div>
                        <p className="text-[13px] text-[var(--lx-text-2)] mt-1 line-clamp-2 leading-relaxed">
                          {a.description || a.instructions || tr('暂无说明与指令')}
                        </p>
                      </div>
                    </div>

                    <div className="mt-auto pt-2.5 border-t border-[var(--lx-border)] flex items-center justify-between gap-2">
                      <span className="inline-flex items-center gap-1.5 text-[12px] text-[var(--lx-text-3)] min-w-0">
                        {mName ? <><Cpu size={12} className="shrink-0" /><span className="truncate">{mName}</span></> : <><BookOpen size={12} className="shrink-0" /><span>{tr('默认模型')}</span></>}
                      </span>
                      <div className="flex items-center gap-1 shrink-0">
                        {a.mine && (
                          <>
                            <IconButton
                              label={tr('编辑助手')}
                              onClick={() => setDraft({
                                id: a.id,
                                name: a.name,
                                description: a.description ?? '',
                                instructions: a.instructions ?? '',
                                defaultModel: a.defaultModel ?? '',
                                visibility: a.visibility === 'org' ? 'org' : 'private',
                                kbIds: a.kbIds ?? [],
                              })}
                            >
                              <Pencil size={15} />
                            </IconButton>
                            <IconButton label={tr('删除助手')} onClick={() => void remove(a)}>
                              <Trash2 size={15} />
                            </IconButton>
                          </>
                        )}
                        {onUse && (
                          <Button size="sm" onClick={() => onUse(a.id)} className="ml-1">
                            <MessageSquarePlus size={14} />{tr('开始对话')}</Button>
                        )}
                      </div>
                    </div>
                  </article>
                );
              })}
            </div>
          )}
        </>
      )}

      {draft && (
        <AssistantEditorModal
          initial={draft}
          models={models}
          onClose={() => setDraft(null)}
          onSaved={() => { setDraft(null); done(); }}
        />
      )}
    </div>
  );
}
