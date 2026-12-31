// 侧边栏里的“页面”：项目、产物（含图片与设计系统）、助手、个性化市场。版式参照 Claude：衬线大标题、胶囊标签、浅灰卡片。
import { locale, tr } from '../i18n';
import { useCallback, useEffect, useState, type ReactNode } from 'react';
import { AnimatePresence, motion } from 'motion/react';
import { BarChart3, FilePlus, FileText, Grid3X3, Layers, LayoutDashboard, PanelLeft, PenTool, Plus, Presentation, Search, Shapes, SlidersHorizontal, StickyNote, Store, Upload } from 'lucide-react';
import { api, ApiError } from '../lib/api';
import { confirmThen } from '../lib/dialogs';
import { EASE_OUT, useReducedMotion } from '../lib/overlay';
import { usePlan } from '../lib/plan';
import { previewDoc } from '../lib/artifacts';
import { ArtifactStudio, type StudioKind } from './ArtifactStudio';
import type { SpecialMode } from './Composer';
import { Button } from './Button';
import { Connectors, Skills } from './Settings';
import { AssistantsPanel } from './AssistantsPanel';
import { Market } from './Market';
import { PersonaMarket } from './PersonaMarket';
import { DesignPanel, PluginsPanel } from './SettingsPanels';
import { GalleryPage, type Generation } from './Gallery';
import { PersonalizationMarketMine } from './Personalization';
import { NewProjectModal } from './NewProject';
import { SitesGrid } from './HostedSites';
import { SandboxFrame } from './SandboxFrame';
import { SkillCreateModal, SkillUploadPage } from './SkillDialogs';
import { IconButton, MenuItem, Modal, Popover, cx, fieldCls } from './ui';

export function PageShell({ title, actions, onOpenSidebar, children }: { title: string; actions?: ReactNode; onOpenSidebar?: () => void; children: ReactNode }) {
  return (
    <div className="h-full overflow-y-auto overscroll-contain">
      {onOpenSidebar && (
        <div className="sticky top-0 z-10 flex items-center px-2.5 h-12 bg-[color-mix(in_srgb,var(--lx-bg)_88%,transparent)] backdrop-blur-sm lx-safe-top">
          <IconButton label={tr('展开侧边栏')} onClick={onOpenSidebar}><PanelLeft size={18} /></IconButton>
        </div>
      )}
      <div className={cx('mx-auto px-6 pb-16 lx-safe-bottom', onOpenSidebar ? 'pt-4' : 'pt-[56px] max-md:pt-12')} style={{ maxWidth: 'calc(var(--lx-page-max) + 48px)' }}>
        <div className="flex flex-wrap items-center gap-3 mb-6">
          <h1 className="lx-serif text-[32px] max-sm:text-[28px] leading-tight font-medium flex-1 min-w-[10rem] break-words">{title}</h1>
          {actions}
        </div>
        {children}
      </div>
    </div>
  );
}

export function Tabs<T extends string>({ tabs, value, onChange }: { tabs: [T, string][]; value: T; onChange: (v: T) => void }) {
  return (
    <div className="flex items-center gap-1 mb-6 max-w-full overflow-x-auto" role="tablist">
      {tabs.map(([k, label]) => (
        <button key={k} type="button" role="tab" aria-selected={value === k} onClick={() => onChange(k)}
          className={cx(
            'h-[32px] px-3 rounded-lg text-[14px] whitespace-nowrap shrink-0 transition-[background-color,color,transform] duration-150 ease-[var(--lx-ease-out)] active:scale-[0.97]',
            value === k ? 'bg-[var(--lx-selected)] font-medium text-[var(--lx-text)]' : 'text-[var(--lx-text-2)] hover:bg-[var(--lx-hover)] hover:text-[var(--lx-text)]',
          )}>{label}</button>
      ))}
    </div>
  );
}

/** 页面内的二级筛选（胶囊分段），和一级 Tabs 区分开 */
export function FilterSeg<T extends string>({ options, value, onChange, label }: { options: [T, string][]; value: T; onChange: (v: T) => void; label: string }) {
  return (
    <div className="inline-flex p-0.5 rounded-lg bg-[var(--lx-hover)] max-w-full overflow-x-auto mb-5" role="radiogroup" aria-label={label}>
      {options.map(([k, text]) => (
        <button key={k} type="button" role="radio" aria-checked={value === k} onClick={() => onChange(k)}
          className={cx(
            'px-3 h-8 text-[14px] rounded-md whitespace-nowrap transition-[background-color,color,box-shadow,transform] duration-150 ease-[var(--lx-ease-out)] active:scale-[0.97]',
            value === k ? 'bg-[var(--lx-surface)] text-[var(--lx-text)] font-medium shadow-sm' : 'text-[var(--lx-text-2)] hover:text-[var(--lx-text)]',
          )}>{text}</button>
      ))}
    </div>
  );
}

const fmtDate = (s: string) => new Date(s).toLocaleDateString(locale, { month: 'short', day: 'numeric' });

// ---------- 项目 ----------

type Project = { id: string; name: string; instructions: string; defaultModel: string; fileCount: number; chatCount?: number; goal?: string };

export function ProjectsPage({ onOpenSidebar, onEnter, onImport }: {
  models?: { id: string; displayName: string }[]; onOpenSidebar?: () => void; onChanged?: () => void; onEnter: (projectId: string) => void;
  onStartChat?: (projectId: string, text: string) => void; onOpenChat?: (chatId: string) => void; onImport?: () => void;
}) {
  const [list, setList] = useState<Project[] | null>(null);
  const [q, setQ] = useState('');
  const [searching, setSearching] = useState(false);
  const [creating, setCreating] = useState(false);
  const { full } = usePlan();
  const load = useCallback(() => { api<{ data: Project[] }>('/projects').then(r => setList(r.data)).catch(() => setList([])); }, []);
  useEffect(load, [load]);
  const shown = (list ?? []).filter(p => !q || p.name.toLowerCase().includes(q.toLowerCase()));

  return (
    <PageShell title={tr('项目')} onOpenSidebar={onOpenSidebar} actions={<>
      {searching
        ? <input autoFocus value={q} onChange={e => setQ(e.target.value)} onBlur={() => !q && setSearching(false)} placeholder={tr('搜索项目')} aria-label={tr('搜索项目')} className={cx(fieldCls, 'w-56 h-9')} />
        : <IconButton label={tr('搜索')} onClick={() => setSearching(true)} className="text-[var(--lx-text)]"><Search size={18} /></IconButton>}
      {onImport && <Button onClick={onImport}><Upload size={15} />{tr('导入项目 / 对话')}</Button>}
      <Button variant="primary" disabled={!!full('projects')} title={full('projects') ?? undefined} onClick={() => setCreating(true)}>{tr('新建项目')}</Button>
    </>}>
      {list && list.length === 0 && <p className="text-[var(--lx-text-2)]">{tr('项目把一个主题下的对话、资料和助手派出的子线程放在一起。点击右上角“新建项目”开始。')}</p>}
      <div className="grid gap-3 md:grid-cols-2">
        {shown.map(p => (
          <button key={p.id} type="button" onClick={() => onEnter(p.id)} className="flex items-center gap-3 p-4 rounded-xl bg-[var(--lx-card)] border border-[var(--lx-border)] hover:bg-[var(--lx-hover)] text-left transition-[background-color,border-color,transform] duration-150 ease-[var(--lx-ease-out)] active:scale-[0.985]">
            <span className="grid place-items-center h-10 w-10 shrink-0 rounded-lg bg-[color-mix(in_srgb,var(--lx-accent)_14%,transparent)] text-[var(--lx-accent)]"><Layers size={20} /></span>
            <span className="min-w-0 flex-1">
              <span className="block text-[15px] font-medium truncate">{p.name}</span>
              <span className="block text-[13px] text-[var(--lx-text-2)] truncate">{p.goal || p.instructions || tr('无目标')} · {p.chatCount ?? 0}{tr(' 个对话 · ')}{p.fileCount}{tr(' 个文件')}</span>
            </span>
          </button>
        ))}
      </div>
      <AnimatePresence>
        {creating && <NewProjectModal key="new-project" onClose={() => setCreating(false)} onCreated={id => { setCreating(false); onEnter(id); }} />}
      </AnimatePresence>
    </PageShell>
  );
}

// ---------- 产物 ----------

export type ArtifactEntry = { chatId: string; chatTitle: string; messageId: string; identifier: string; title: string; type: string; content: string; updatedAt: string };

export function ArtifactThumb({ a }: { a: ArtifactEntry }) {
  const doc = previewDoc({ identifier: a.identifier, type: a.type, title: a.title, content: a.content, partial: false }, { thumbnail: true });
  return (
    <div className="relative h-[112px] overflow-hidden rounded-lg bg-[var(--lx-card)] border border-[var(--lx-border)]" aria-hidden>
      {doc !== null ? (
        // 缩小的只读预览：无脚本权限，不响应鼠标
        <iframe title={a.title} tabIndex={-1} sandbox="" scrolling="no" srcDoc={doc} loading="lazy" className="absolute left-0 top-0 border-0 bg-white pointer-events-none"
          style={{ width: '400%', height: '400%', transform: 'scale(0.25)', transformOrigin: '0 0' }} />
      ) : (
        <pre className="p-2.5 text-[7px] leading-[1.35] font-mono text-[var(--lx-text-2)] overflow-hidden whitespace-pre-wrap break-all h-full">{a.content.slice(0, 700)}</pre>
      )}
    </div>
  );
}

export function ArtifactCard({ a, onOpen }: { a: ArtifactEntry; onOpen: (a: ArtifactEntry) => void }) {
  return (
    <button type="button" onClick={() => onOpen(a)} className="flex flex-col gap-2 p-2 rounded-xl border border-[var(--lx-border)] bg-[var(--lx-surface)] hover:bg-[var(--lx-card)] text-left transition-[background-color,border-color,transform] duration-150 ease-[var(--lx-ease-out)] active:scale-[0.985] min-w-0">
      <ArtifactThumb a={a} />
      <span className="px-1 pb-1 min-w-0">
        <span className="block text-[14px] truncate">{a.title}</span>
        <span className="block text-[13px] text-[var(--lx-text-3)]">{fmtDate(a.updatedAt)} · {a.type}</span>
      </span>
    </button>
  );
}

type ATab = 'all' | 'mine' | 'shared' | 'sites';
export type SharedEntry = ArtifactEntry & { id: string; sharedBy?: string };
const creators: { k: StudioKind; label: string; hint: string; bg: string; iconColor: string; badge?: string; icon: ReactNode }[] = [
  { k: 'doc', label: tr('文档'), hint: tr('计划、备忘录与简报'), bg: '#DBEAFE', iconColor: '#1D4ED8', icon: <FileText size={24} strokeWidth={1.6} /> },
  { k: 'slides', label: tr('幻灯片'), hint: tr('演示文稿与演讲稿'), bg: '#FCE0D2', iconColor: '#C2410C', icon: <Presentation size={24} strokeWidth={1.6} /> },
  { k: 'sheet', label: tr('电子表格'), hint: tr('公式计算与 CSV'), bg: '#DCFCE7', iconColor: '#15803D', badge: tr('测试版'), icon: <Grid3X3 size={24} strokeWidth={1.6} /> },
  { k: 'design', label: tr('设计'), hint: tr('界面与视觉原型'), bg: '#EDE9FE', iconColor: '#6D28D9', icon: <PenTool size={24} strokeWidth={1.6} /> },
  { k: 'data', label: tr('数据'), hint: tr('仪表板与图表分析'), bg: '#FEE2E2', iconColor: '#B91C1C', icon: <BarChart3 size={24} strokeWidth={1.6} /> },
  { k: 'whiteboard', label: tr('白板'), hint: tr('便签、图形与自由绘制'), bg: '#FCE7F3', iconColor: '#BE185D', badge: tr('测试版'), icon: <StickyNote size={24} strokeWidth={1.6} /> },
];

/** 产物页的一级标签：产物 / 图片（原“图库”）/ 设计系统（原 设置 → 设计系统） */
export type ArtifactSection = 'artifacts' | 'images' | 'design';

export function ArtifactsPage({ onOpenSidebar, onOpen, onCreate, initialSection = 'artifacts', onGoChat, onReuse, designSystems }: {
  onOpenSidebar?: () => void; onOpen: (a: ArtifactEntry) => void; onCreate: (prompt: string, designSystemId?: string, mode?: SpecialMode) => void;
  initialSection?: ArtifactSection; onGoChat?: () => void; onReuse?: (g: Generation) => void;
  designSystems?: { id: string; name: string }[];
}) {
  const [section, setSection] = useState<ArtifactSection>(initialSection);
  const [studio, setStudio] = useState<StudioKind | null>(null);
  useEffect(() => { setSection(initialSection); }, [initialSection]);
  const [tab, setTab] = useState<ATab>('all');
  const [mine, setMine] = useState<ArtifactEntry[] | null>(null);
  const [shared, setShared] = useState<SharedEntry[] | null>(null);
  const [q, setQ] = useState('');
  const [view, setView] = useState<SharedEntry | null>(null);
  const reduced = useReducedMotion();
  const loadShared = useCallback(() => { api<{ data: SharedEntry[] }>('/artifacts?scope=shared').then(r => setShared(r.data)).catch(() => setShared([])); }, []);
  useEffect(() => { api<{ data: ArtifactEntry[] }>('/artifacts').then(r => setMine(r.data)).catch(() => setMine([])); loadShared(); }, [loadShared]);
  const match = (a: ArtifactEntry) => !q || a.title.toLowerCase().includes(q.toLowerCase());
  const mineShown = tab === 'shared' ? [] : (mine ?? []).filter(match);
  const sharedShown = tab === 'mine' ? [] : (shared ?? []).filter(match);
  const none = mine && shared && mineShown.length + sharedShown.length === 0;
  const doc = view ? previewDoc({ identifier: view.identifier, type: view.type, title: view.title, content: view.content, partial: false }) : null;

  if (studio) {
    return (
      <ArtifactStudio
        kind={studio}
        designSystems={designSystems}
        onBack={() => setStudio(null)}
        onLaunchChat={(prompt, dsid, mode) => { setStudio(null); onCreate(prompt, dsid, mode); }}
      />
    );
  }

  return (
    <PageShell title={tr('产物')} onOpenSidebar={onOpenSidebar}
      actions={section === 'artifacts' ? <div className="relative max-sm:w-full"><Search size={15} className="absolute left-3 top-1/2 -translate-y-1/2 text-[var(--lx-text-2)]" /><input value={q} onChange={e => setQ(e.target.value)} placeholder={tr('搜索产物')} aria-label={tr('搜索产物')} className={cx(fieldCls, 'w-56 max-sm:w-full h-9 pl-9')} /></div> : undefined}>
      <Tabs<ArtifactSection> tabs={[['artifacts', tr('产物')], ['images', tr('图片')], ['design', tr('设计系统')]]} value={section} onChange={setSection} />
      <motion.div
        key={section}
        initial={reduced ? { opacity: 0 } : { opacity: 0, y: 5 }}
        animate={{ opacity: 1, y: 0 }}
        transition={{ duration: reduced ? 0.08 : 0.16, ease: EASE_OUT }}
      >
      {section === 'images' && <GalleryPage embedded onGoChat={onGoChat} onReuse={onReuse} />}
      {section === 'design' && <DesignPanel />}
      {section === 'artifacts' && <>
      <FilterSeg<ATab> label={tr('范围')} options={[['all', tr('全部')], ['mine', tr('我的')], ['shared', tr('与您共享')], ['sites', tr('站点')]]} value={tab} onChange={setTab} />
      {tab === 'sites' ? <SitesGrid q={q} /> : <>
      <section aria-label={tr('创建新内容')} className="mb-9">
        <h2 className="text-[14px] text-[var(--lx-text-2)] mb-3">{tr('创建新内容')}</h2>
        <div className="grid gap-3 grid-cols-2 sm:grid-cols-3 lg:grid-cols-6">
          {creators.map(c => (
            <button key={c.k} type="button" onClick={() => setStudio(c.k)} className="group flex flex-col gap-2 text-left transition-transform duration-150 ease-[var(--lx-ease-out)] active:scale-[0.97]">
              <span className="relative rounded-2xl h-[92px] grid place-items-center transition-[filter,transform] duration-150 group-hover:brightness-[0.97]" style={{ background: c.bg, color: c.iconColor }}>
                {c.badge && <span className="absolute left-2 top-2 px-1.5 h-[18px] grid place-items-center text-[10px] font-medium rounded-md bg-white/85 text-[#191919]">{c.badge}</span>}
                {c.icon}
              </span>
              <span className="px-0.5">
                <span className="block text-[14px] font-medium text-[var(--lx-text)]">{c.label}</span>
                <span className="block text-[12px] text-[var(--lx-text-3)] truncate">{c.hint}</span>
              </span>
            </button>
          ))}
        </div>
      </section>
      {none && (
        <div className="py-14 flex flex-col items-center gap-3 text-center text-[var(--lx-text-2)]">
          <Shapes size={36} strokeWidth={1.3} />
          <p>{tab === 'shared' ? tr('还没有人和你共享产物。') : tr('你生成的网页、文档和代码会列在这里。')}</p>
        </div>
      )}
      {mineShown.length + sharedShown.length > 0 && <h2 className="text-[14px] text-[var(--lx-text-2)] mb-3">{tab === 'shared' ? tr('与您共享') : tab === 'mine' ? tr('我的产物') : tr('最近')}</h2>}
      <div className="grid gap-4 grid-cols-2 lg:grid-cols-3">
        {mineShown.map(a => <ArtifactCard key={a.chatId + a.identifier} a={a} onOpen={onOpen} />)}
        {sharedShown.map(a => (
          <button key={a.id} type="button" onClick={() => setView(a)} className="flex flex-col gap-2 p-2 rounded-xl border border-[var(--lx-border)] bg-[var(--lx-surface)] hover:bg-[var(--lx-card)] text-left transition-[background-color,border-color,transform] duration-150 ease-[var(--lx-ease-out)] active:scale-[0.985] min-w-0">
            <ArtifactThumb a={a} />
            <span className="px-1 pb-1 min-w-0"><span className="block text-[14px] truncate">{a.title}</span><span className="block text-[13px] text-[var(--lx-text-3)] truncate">{tr('来自 ')}{a.sharedBy ?? tr('同事')} · {fmtDate(a.updatedAt)}</span></span>
          </button>
        ))}
      </div>
      <AnimatePresence>
        {view && (
          <Modal key={view.id} title={view.title} onClose={() => setView(null)} wide>
            {doc !== null
              ? <SandboxFrame title={view.title} sandbox="allow-scripts" doc={doc} className="w-full h-[60vh] rounded-lg border border-[var(--lx-border)] bg-white" />
              : <pre className="max-h-[60vh] overflow-auto p-3 rounded-lg bg-[var(--lx-card)] text-[13px] whitespace-pre-wrap">{view.content}</pre>}
            <div className="flex justify-between items-center mt-3 text-[13px] text-[var(--lx-text-2)]">
              <span>{tr('只读 · 来自 ')}{view.sharedBy ?? tr('同事')}</span>
              <Button size="sm" onClick={async () => { if (await confirmThen({ title: tr('移除共享产物'), message: tr('从共享列表移除「{0}」？团队成员将不再看到它。', view.title), confirmText: tr('移除') }, () => api(`/artifacts/shared/${view.id}`, 'DELETE'))) { setView(null); loadShared(); } }}>{tr('移除')}</Button>
            </div>
          </Modal>
        )}
      </AnimatePresence>
      </>}
      </>}
      </motion.div>
    </PageShell>
  );
}

// ---------- 助手 ----------

/** 侧边栏“助手”：我的助手（卡片列表 / 模板起步 / 弹窗创建编辑 / 一键开始对话）+ 助手市场入口 */
export function AssistantsPage({ models, onOpenSidebar, onChanged, onUse, onMarket }: { models: { id: string; displayName: string }[]; onOpenSidebar?: () => void; onChanged: () => void; onUse: (id: string) => void; onMarket: () => void }) {
  const [createSignal, setCreateSignal] = useState(0);
  return (
    <PageShell
      title={tr('助手')}
      onOpenSidebar={onOpenSidebar}
      actions={<>
        <Button onClick={onMarket}><Store size={15} />{tr('助手市场')}</Button>
        <Button variant="primary" onClick={() => setCreateSignal(n => n + 1)}><Plus size={15} />{tr('新建助手')}</Button>
      </>}
    >
      <p className="text-[14px] text-[var(--lx-text-2)] -mt-3 mb-6">{tr('将常用指令与默认模型保存为专属助手，新对话一键选用，也可以共享给团队。')}</p>
      <AssistantsPanel models={models} onChanged={onChanged} onUse={onUse} onMarket={onMarket} createSignal={createSignal} />
    </PageShell>
  );
}

// ---------- 个性化市场 ----------

export type MarketTab = 'persona' | 'assistant' | 'skill' | 'mcp';
const marketBanner: Record<MarketTab, { bg: string; kicker: string; title: string; body: string }> = {
  persona: { bg: '#F3DDE4', kicker: tr('账号级 · 所有对话'), title: tr('人格'), body: tr('选一个性格与说话方式——温柔学姐、傲娇、猫娘、英伦管家……设为“我的人格”后，所有对话都会用它交流，回答依然准确可靠。') },
  assistant: { bg: '#E4DEFF', kicker: tr('单一任务 · 我的助手'), title: tr('任务助手'), body: tr('面试官、代码评审、翻译审校、旅行规划师等面向某个任务的助手。创建后出现在侧边栏“助手”，开始新对话时选用，不影响你的全局人格。') },
  skill: { bg: '#CBD8C4', kicker: tr('关于技能'), title: tr('技能'), body: tr('把说明和脚本打包成技能，模型只在需要时才读取。安装时从 GitHub 按固定版本拉取并经过安全扫描。') },
  mcp: { bg: '#C5D3E0', kicker: tr('关于连接器'), title: tr('连接器'), body: tr('用 MCP 连接外部工具。每次调用前默认会请你确认，密钥只加密保存在服务器。') },
};

/** 每个标签下的视图：市场 / 我的（技能多一个“发现”，连接器多一个“插件”） */
export type MarketView = 'market' | 'mine' | 'discover' | 'plugins';
const MARKET_VIEWS: Record<MarketTab, [MarketView, string][]> = {
  persona: [['market', tr('市场')], ['mine', tr('我的人格')]],
  assistant: [],
  skill: [['mine', tr('我的')], ['discover', tr('发现')], ['market', tr('市场')]],
  mcp: [['mine', tr('我的')], ['market', tr('市场')], ['plugins', tr('插件')]],
};

/** 侧边栏“个性化市场”：一个入口，分标签页浏览 人格 / 任务助手 / 技能 / 连接器，每个标签有“市场”和“我的”两种视图。
 *  记忆已统一归入 设置 → 记忆，避免重复展示。 */
export function MarketPage({ isAdmin = false, initialTab = 'persona', initialView, onOpenSidebar, onChanged, onGoAssistants, onOpenMemory, onOpenPersonalization, onTry, onCreateWithAI }: {
  isAdmin?: boolean; initialTab?: MarketTab; initialView?: MarketView; section?: 'memory';
  onOpenSidebar?: () => void; onChanged: () => void; onGoAssistants: () => void; onOpenMemory?: () => void; onOpenPersonalization?: () => void; onTry?: (skill: string) => void; onCreateWithAI?: () => void;
}) {
  const [tab, setTab] = useState<MarketTab>(initialTab);
  const [view, setView] = useState<MarketView>(initialView ?? 'market');
  const [q, setQ] = useState('');
  const [adding, setAdding] = useState(false);
  const [dialog, setDialog] = useState<'upload' | 'create' | null>(null);
  const [rev, setRev] = useState(0);
  const reduced = useReducedMotion();
  if (dialog === 'upload') return <SkillUploadPage onClose={() => setDialog(null)} onDone={() => { setRev(n => n + 1); onChanged(); }} />;
  const b = marketBanner[tab];
  const views = MARKET_VIEWS[tab];
  const changed = () => { setRev(n => n + 1); onChanged(); };
  const actions = tab === 'skill' && view !== 'market' ? (
    <Popover align="right" width="w-56" trigger={({ open, toggle }) => <Button variant="primary" aria-expanded={open} onClick={toggle}>{tr('添加技能')}</Button>}>
      {close => (
        <div role="menu">
          <MenuItem icon={<Upload size={16} />} title={tr('上传技能')} onClick={() => { close(); setDialog('upload'); }} />
          <MenuItem icon={<FilePlus size={16} />} title={tr('创建技能')} onClick={() => { close(); setDialog('create'); }} />
          {onCreateWithAI && <MenuItem icon={<PenTool size={16} />} title={tr('让 AI 帮我创建')} onClick={() => { close(); onCreateWithAI(); }} />}
        </div>
      )}
    </Popover>
  ) : tab === 'mcp' && view === 'mine' ? <Button variant="primary" onClick={() => setAdding(!adding)}>{adding ? tr('取消') : tr('添加连接器')}</Button>
    : tab === 'assistant' ? <Button onClick={onGoAssistants}>{tr('我的助手')}</Button>
    : tab === 'persona' && onOpenPersonalization ? <Button onClick={onOpenPersonalization}><SlidersHorizontal size={15} />{tr('基础风格与称呼设置')}</Button>
    : undefined;
  return (
    <PageShell title={tr('个性化市场')} onOpenSidebar={onOpenSidebar} actions={actions}>
      <Tabs<MarketTab> tabs={[['persona', tr('人格')], ['assistant', tr('任务助手')], ['skill', tr('技能')], ['mcp', tr('连接器')]]} value={tab}
        onChange={t => { setTab(t); setView(t === 'assistant' ? 'market' : view === 'plugins' || view === 'discover' ? 'market' : view); setAdding(false); setQ(''); }} />
      <div className="rounded-xl p-5 mb-5 transition-[background-color] duration-200 ease-[var(--lx-ease-out)]" style={{ background: b.bg, color: '#191919' }}>
        <div className="text-[12px] opacity-70">{b.kicker}</div>
        <div className="lx-serif text-[24px] font-medium mt-0.5">{b.title}</div>
        <p className="text-[14px] mt-1 max-w-xl opacity-80 m-0">{b.body}</p>
      </div>
      {views.length > 0 && (
        <div className="flex flex-wrap items-center gap-3 mb-4">
          <div className="inline-flex p-0.5 rounded-lg bg-[var(--lx-hover)] max-w-full overflow-x-auto" role="radiogroup" aria-label={tr('视图')}>
            {views.map(([k, label]) => (
              <button key={k} type="button" role="radio" aria-checked={view === k} onClick={() => { setView(k); setAdding(false); }}
                className={cx('px-3 h-8 text-[14px] rounded-md whitespace-nowrap transition-[background-color,color,box-shadow,transform] duration-150 ease-[var(--lx-ease-out)] active:scale-[0.97]', view === k ? 'bg-[var(--lx-surface)] text-[var(--lx-text)] font-medium shadow-sm' : 'text-[var(--lx-text-2)] hover:text-[var(--lx-text)]')}>{label}</button>
            ))}
          </div>
          {(tab === 'skill' || tab === 'mcp') && (view === 'mine' || view === 'discover') && (
            <div className="relative flex-1 min-w-[160px] max-w-xs ml-auto">
              <Search size={15} className="absolute left-3 top-1/2 -translate-y-1/2 text-[var(--lx-text-2)]" />
              <input value={q} onChange={e => setQ(e.target.value)} placeholder={tr('搜索')} aria-label={tr('搜索')} className={cx(fieldCls, 'h-9 pl-9')} />
            </div>
          )}
        </div>
      )}
      <motion.div
        key={`${tab}:${view}`}
        initial={reduced ? { opacity: 0 } : { opacity: 0, y: 5 }}
        animate={{ opacity: 1, y: 0 }}
        transition={{ duration: reduced ? 0.08 : 0.16, ease: EASE_OUT }}
      >
      {tab === 'persona' && view === 'market' && <PersonaMarket kind="persona" onGoAssistants={onGoAssistants} onChanged={onChanged} />}
      {tab === 'persona' && view === 'mine' && (
        <div className="min-w-0">
          <PersonalizationMarketMine onOpenMarket={() => setView('market')} onOpenSettings={onOpenPersonalization} />
          {onOpenMemory && (
            <div className="mt-8 pt-5 border-t border-[var(--lx-border)] flex flex-wrap items-center justify-between gap-3">
              <div>
                <div className="text-[14px] font-medium">{tr('记忆管理')}</div>
                <div className="text-[12.5px] text-[var(--lx-text-2)]">{tr('对话记忆开关、历史检索与已保存记忆已整合至设置。')}</div>
              </div>
              <Button onClick={onOpenMemory}>{tr('前往设置 · 记忆')}</Button>
            </div>
          )}
        </div>
      )}
      {tab === 'assistant' && <PersonaMarket kind="assistant" onGoAssistants={onGoAssistants} onChanged={onChanged} />}
      {(tab === 'skill' || tab === 'mcp') && view === 'market' && <Market kind={tab} isAdmin={isAdmin} onChanged={changed} />}
      {tab === 'skill' && (view === 'mine' || view === 'discover') && <Skills key={rev} q={q} view={view} onTry={onTry} />}
      {tab === 'mcp' && view === 'mine' && <Connectors key={rev} q={q} adding={adding} onAdded={() => setAdding(false)} />}
      {tab === 'mcp' && view === 'plugins' && <PluginsPanel onChanged={onChanged} />}
      </motion.div>
      <AnimatePresence>
        {dialog === 'create' && <SkillCreateModal key="skill-create" onClose={() => setDialog(null)} onDone={changed} />}
      </AnimatePresence>
    </PageShell>
  );
}
