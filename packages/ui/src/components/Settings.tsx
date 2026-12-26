import { locale, tr } from '../i18n';
import { useCallback, useEffect, useRef, useState } from 'react';
import { motion } from 'motion/react';
import { copyText, showToast } from '../lib/copy';
import { attempt, confirmDialog, confirmThen, promptDialog } from '../lib/dialogs';
import { EASE_OUT, useReducedMotion } from '../lib/overlay';
import { AudioLines,BarChart3, Brain, Code2, CreditCard, Download, FileUp, Gift, KeyRound, Layers, Lock, Plus, Search, SlidersHorizontal, Trash2, Settings as SettingsIcon, Tag, User } from 'lucide-react';
import { api, ApiError, apiUpload } from '../lib/api';
import { KBPicker, useKBs } from './KBPicker';
import { isFreePlan, usePlan, type SearchMode } from '../lib/plan';
import { VoicePanel,BillingPanel, CodePanel, FocusPanel, General, H, PricingPanel, PrivacyPanel, ProfilePanel, ReflectPanel, UsagePanel, type Focus } from './SettingsPanels';
import type { Theme } from './Sidebar';
import { DefaultModelsPanel } from './DefaultModels';
import { ReflectStatsPanel } from './ReflectStats';
import { Button } from './Button';
import { OfficeBinding } from './OfficeBinding';
import { SecurityPanel } from './PasswordUi';
import { DownloadsPanel } from './ClientDownloads';
import { AssistantsPanel } from './AssistantsPanel';
import { Market } from './Market';
import { MemorySettings } from './MemorySettings';
import { PersonalizationSettings } from './Personalization';
import { ImportPanel } from './ImportCenter';
import { AgentTokensPanel } from './AgentTokens';
import { billingOn } from '../lib/money';
import { InviteFriendsPanel } from './InviteFriends';
import { IconButton, Modal, Switch, cx, fieldCls, fieldStyle } from './ui';



function useList<T>(path: string) {
  const [data, setData] = useState<T | null>(null);
  const reload = useCallback(() => { api<T>(path).then(setData).catch(() => {}); }, [path]);
  useEffect(reload, [reload]);
  return { data, reload };
}
const fail = (e: unknown) => showToast(e instanceof ApiError ? e.message : tr('操作失败'), 'err');
const lbl = 'text-xs text-[var(--lx-text-2)] flex flex-col gap-1';
const Field = (p: React.InputHTMLAttributes<HTMLInputElement>) => <input {...p} className={`${fieldCls} ${p.className ?? ''}`} style={{ ...fieldStyle, height: 38 }} />;
const Area = (p: React.TextareaHTMLAttributes<HTMLTextAreaElement>) => <textarea {...p} className={`${fieldCls} py-2 h-auto ${p.className ?? ''}`} style={fieldStyle} />;
const Row = ({ children }: { children: React.ReactNode }) => (
  <div className="p-4 flex items-start gap-3 bg-[var(--lx-card)]" style={{ borderRadius: 'var(--lx-radius-card)' }}>{children}</div>
);
const Act = (p: React.ButtonHTMLAttributes<HTMLButtonElement>) => <button type="button" {...p} className="text-[var(--lx-text-2)] hover:text-[var(--lx-text)] underline-offset-4 hover:underline text-sm shrink-0" />;

/** 设置集中管理“全局与账号级配置”（含个性化基础预设、记忆、导入数据与开发者附加功能 API Key / 代理令牌）。
 *  对话级开关在输入栏“+”菜单与模型选择器里；高级人格 / 技能 / 连接器在侧边栏“个性化市场”，与设置里的个性化实时同步。 */
export type SettingsTab = 'voice' | 'general' | 'personalization' | 'profile' | 'memory' | 'import' | 'privacy' | 'billing' | 'pricing' | 'usage' | 'defaults' | 'code' | 'keys' | 'agents' | 'downloads' | 'invite';
/** 旧页签 → 现在所在的设置页签（移出设置的页签由 ChatView 的 openSettings 跳到对应页面） */
const LEGACY_TAB: Record<string, SettingsTab> = { features: 'general', focus: 'general', reflect: 'usage', account: 'profile', security: 'profile' };
/** 这些旧页签已移出设置：ChatView 据此跳到侧边栏页面 */
export const MOVED_TABS = ['skills', 'connectors', 'plugins', 'design', 'assistants', 'gallery', 'images'];
const sz = { size: 18, strokeWidth: 1.6 };
declare const __BUILD_ID__: string | undefined;
/** 构建标识（git 短提交号 + 构建时间，由 web/vite.config.ts 注入；桌面端等未注入时不显示） */
const buildId = typeof __BUILD_ID__ === 'string' ? __BUILD_ID__ : '';
const groups: { title: string; items: { k: SettingsTab; label: string; icon: React.ReactNode }[] }[] = [
  { title:tr('常规'), items:[
    { k: 'general', label: tr('常规'), icon: <SettingsIcon {...sz} /> },
    { k: 'downloads', label: tr('下载客户端'), icon: <Download {...sz} /> },
  ] },
  { title:tr('个性化'), items:[
    { k: 'personalization', label: tr('个性化'), icon: <SlidersHorizontal {...sz} /> },
    { k: 'memory', label: tr('记忆'), icon: <Brain {...sz} /> },
  ] },
  { title:tr('模型与语音'), items:[
    { k: 'defaults', label: tr('默认模型'), icon: <Layers {...sz} /> },
    { k:'voice', label:tr('语音与角色'), icon:<AudioLines {...sz}/> },
  ] },
  { title:tr('账号与安全'), items:[
    { k: 'profile', label: tr('账号与安全'), icon: <User {...sz} /> },
    { k: 'invite', label: tr('邀请好友'), icon: <Gift {...sz} /> },
  ] },
  { title:tr('数据与隐私'), items:[
    { k: 'privacy', label: tr('数据与隐私'), icon: <Lock {...sz} /> },
    { k: 'import', label: tr('导入对话与项目'), icon: <FileUp {...sz} /> },
  ] },
  { title:tr('套餐与用量'), items:[
    { k: 'billing', label: tr('套餐与账单'), icon: <CreditCard {...sz} /> },
    { k: 'usage', label: tr('使用情况'), icon: <BarChart3 {...sz} /> },
    { k: 'pricing', label: tr('价目表'), icon: <Tag {...sz} /> },
  ] },
  { title:tr('开发者'), items:[
    { k: 'code', label: 'Code', icon: <Code2 {...sz} /> },
    { k:'keys', label:'API Key',icon:<KeyRound {...sz}/> },
    { k:'agents',label:tr('代理令牌'),icon:<Code2 {...sz}/> },
  ] },
];

export function Settings({ email, displayName, theme, onTheme, allowAuto, approval, onApproval, searchMode, onSearchMode, focus, onFocus, initialTab, onClose, onChanged, projects, onImported, onOpenMarket }: {
  isAdmin?: boolean; email: string; displayName?: string | null; theme: Theme; onTheme: (t: Theme) => void; allowAuto: boolean; approval: 'ask' | 'auto' | 'turbo'; onApproval: (a: 'ask' | 'auto' | 'turbo') => void;
  searchMode?: SearchMode; onSearchMode?: (m: SearchMode) => void;
  focus: Focus; onFocus: (f: Focus) => void; initialTab?: string; onClose: () => void; onChanged: () => void;
  projects?: { id: string; name: string }[];
  onImported?: (result: { firstChatId?: string; firstProjectId?: string }) => void;
  onOpenMarket?: () => void;
}) {
  const {plan: currentPlan} = usePlan();
  const shown = billingOn() ? groups : groups.map(g => ({ ...g, items: g.items.filter(i => i.k !== 'billing' && i.k !== 'pricing') }));
  const all = shown.flatMap(g => g.items);
  // initialTab 可写成 'billing:buy' / 'billing:redeem'，打开套餐与账单并滚到购买 / 兑换码
  const [baseTab, sub] = (initialTab ?? '').split(':');
  const first = LEGACY_TAB[baseTab] ?? baseTab;
  const [tab, setTab] = useState<SettingsTab>((all.some(t => t.k === first) ? first : 'general') as SettingsTab);
  const [usageView, setUsageView] = useState<'usage' | 'reflect'>(baseTab === 'reflect' ? 'reflect' : 'usage');
  const [q, setQ] = useState('');
  const [menu,openMenu]=useState(false);
  const reduced = useReducedMotion();
  const query=q.trim().toLowerCase();
  const terms:Partial<Record<SettingsTab,string>>={
    profile:tr('密码 登录 安全 验证码 绑定 钉钉 OAuth'),
    general:tr('语言 外观 主题 深色 字体 搜索 专注'),
    voice:tr('朗读 听写 音色 人格'),
    billing:tr('管理订阅与账单')+' '+tr('续费 兑换 支付 升级'),
    memory:tr('长期记忆 编辑 删除'),usage:tr('额度 用量 限额'),
    personalization:tr('称呼 偏好 自定义指令')
  };
  const matches=(i:typeof all[number])=>query.split(/\s+/).every(word=>(i.label+' '+i.k+' '+(terms[i.k]??'')).toLowerCase().includes(word));
  function go(k:SettingsTab){setTab(k);setQ('');openMenu(false)}
  const section=shown.find(g=>g.items.some(i=>i.k===tab))??shown[0];
  const title=section.items.length===1?section.items[0].label:section.title;
  const subTitle=(i:typeof all[number])=>i.k==='billing'&&currentPlan&&!currentPlan.team&&!isFreePlan(currentPlan)?tr('管理订阅与账单'):i.label;
  return (
    <Modal title={tr('设置')} onClose={onClose} wide bare>
      <div className="flex max-md:flex-col h-[min(720px,82dvh)]">
        <button type="button" className="md:hidden mx-4 mt-3 mb-1 flex items-center gap-3 rounded-xl px-3 h-10 shrink-0 text-sm font-medium bg-[var(--lx-hover)]" aria-expanded={menu} onClick={()=>{openMenu(!menu);setQ('')}}>{all.find(i=>i.k===tab)?.icon}{title}<span className="ml-auto">{menu?'▴':'▾'}</span></button>
        <aside className={cx('md:w-[198px] shrink-0 md:border-r border-[var(--lx-border)] bg-[var(--lx-sidebar)] p-3 flex flex-col gap-1 overflow-y-auto max-md:min-h-0 max-md:shrink max-md:grow',!menu&&'max-md:hidden')} aria-label={tr('设置分类')}>
          <div className="relative mb-3">
            <Search size={15} className="absolute left-3 top-1/2 -translate-y-1/2 text-[var(--lx-text-2)]" />
            <input type="search" value={q} onKeyDown={e=>{if(e.key==="Enter"&&!e.nativeEvent.isComposing){const first=all.find(matches);if(first)go(first.k)}}} onChange={e => setQ(e.target.value)} placeholder={tr('搜索')} aria-label={tr('搜索设置')} className="w-full h-9 pl-9 pr-2 rounded-full outline-none focus-visible:ring-2 focus-visible:ring-[var(--lx-accent)] text-[14px] bg-[var(--lx-hover)]" />
          </div>
          {!all.some(matches)&&<p className="text-sm px-2 text-[var(--lx-text-2)]">{tr('没有匹配的设置')}</p>}
          {shown.map(g=>{
            const items=query?g.items.filter(matches):g.items.slice(0,1);
            return items.map(i=>{
              const active=query?i.k===tab:g===section;
              return <button key={i.k} type="button" onClick={()=>go(i.k)} aria-current={active?'page':undefined}
                className={cx('w-full flex items-center gap-3 h-10 shrink-0 px-3 rounded-xl text-sm text-left transition-colors',active?'bg-[var(--lx-selected)] font-medium text-[var(--lx-text)]':'text-[var(--lx-text-2)] hover:bg-[var(--lx-hover)]')}>
                <span className={active?'text-[var(--lx-accent)]':''}>{i.icon}</span>
                {query||g.items.length===1?subTitle(i):g.title}
              </button>
            })
          })}
        </aside>
        <section key={tab} className={cx("flex-1 min-h-0 min-w-0 overflow-y-auto p-6 max-md:p-4",menu&&"max-md:hidden")}>
          <motion.div
            key={tab}
            initial={reduced ? { opacity: 0 } : { opacity: 0, y: 5 }}
            animate={{ opacity: 1, y: 0 }}
            transition={{ duration: reduced ? 0.08 : 0.16, ease: EASE_OUT }}
          >
          {section.items.length===1&&<h2 className="text-[18px] font-medium mb-4 max-md:hidden">{title}</h2>}
          {section.items.length>1&&<nav aria-label={title} className="flex flex-wrap gap-1 mb-5 border-b border-[var(--lx-border)]">
            {section.items.map(i=><button key={i.k} type="button" onClick={()=>go(i.k)} aria-current={i.k===tab?'page':undefined} className={cx('px-2.5 py-2 text-[13px] border-b-2',tab===i.k?'font-medium border-[var(--lx-accent)]':'border-transparent text-[var(--lx-text-2)] hover:text-[var(--lx-text)]')}>{subTitle(i)}</button>)}
          </nav>}
          {tab==='voice'&&<VoicePanel/>}
          {tab === 'general' && <>
            <General theme={theme} onTheme={onTheme} allowAuto={allowAuto} approval={approval} onApproval={onApproval} searchMode={searchMode} onSearchMode={onSearchMode} />
            <H>{tr('时间与专注')}</H>
            <FocusPanel focus={focus} onSaved={onFocus} />
          </>}
          {tab === 'personalization' && <PersonalizationSettings displayName={displayName} email={email} onOpenMarket={onOpenMarket} onSaved={onChanged} />}
          {tab === 'profile' && <><ProfilePanel email={email} onChanged={onChanged} /><SecurityPanel /><OfficeBinding/></>}
          {tab === 'memory' && <MemorySettings />}
          {tab === 'import' && (
            <ImportPanel
              embedded
              projects={projects}
              onImported={res => {
                onClose();
                onImported?.(res);
              }}
            />
          )}
          {tab === 'privacy' && <PrivacyPanel onChanged={onChanged} />}
          {tab === 'billing' && <BillingPanel onChanged={onChanged} focus={sub === 'buy' || sub === 'redeem' ? sub : undefined} />}
          {tab === 'pricing' && <PricingPanel />}
          {tab === 'usage' && <>
            <div className="inline-flex p-0.5 rounded-lg bg-[var(--lx-hover)] mb-4" role="radiogroup" aria-label={tr('视图')}>
              {([['usage', tr('用量')], ['reflect', tr('回顾')]] as const).map(([k, label]) => (
                <button key={k} type="button" role="radio" aria-checked={usageView === k} onClick={() => setUsageView(k)}
                  className={cx('px-3 h-8 text-[14px] rounded-md transition-[background-color,color,box-shadow,transform] duration-150 ease-[var(--lx-ease-out)] active:scale-[0.97]', usageView === k ? 'bg-[var(--lx-surface)] text-[var(--lx-text)] font-medium shadow-sm' : 'text-[var(--lx-text-2)] hover:text-[var(--lx-text)]')}>{label}</button>
              ))}
            </div>
            <motion.div
              key={usageView}
              initial={reduced ? { opacity: 0 } : { opacity: 0, y: 4 }}
              animate={{ opacity: 1, y: 0 }}
              transition={{ duration: reduced ? 0.08 : 0.14, ease: EASE_OUT }}
            >
              {usageView === 'usage' ? <UsagePanel /> : <><ReflectStatsPanel onFocus={() => setTab('general')} /><H>{tr('文字回顾')}</H><ReflectPanel /></>}
            </motion.div>
          </>}
          {tab === 'invite' && <InviteFriendsPanel />}
          {tab === 'defaults' && <DefaultModelsPanel />}
          {tab === 'code' && <CodePanel />}
          {tab === 'keys' && <KeysTab />}
          {tab === 'agents' && <AgentTokensPanel />}
          {tab === 'downloads' && <DownloadsPanel />}
          {buildId && <div className="mt-8 pt-3 border-t border-[var(--lx-border)] text-[12px] text-[var(--lx-text-3)] select-text" data-testid="build-id">{tr('Lunaris 构建 ')}{buildId}</div>}
          </motion.div>
        </section>
      </div>
    </Modal>
  );
}

/** 技能 / 连接器页的“我的 / 浏览市场”切换 */
export function WithMarket({ kind, isAdmin, startMarket, mine }: { kind: 'skill' | 'mcp'; isAdmin?: boolean; startMarket?: boolean; mine: () => React.ReactNode }) {
  const [view, setView] = useState<'mine' | 'market'>(startMarket ? 'market' : 'mine');
  const [rev, setRev] = useState(0);
  return (
    <div className="flex flex-col gap-3 min-w-0">
      <div className="inline-flex self-start p-0.5 rounded-lg bg-[var(--lx-hover)]" role="radiogroup" aria-label={tr('视图')}>
        {([['mine', kind === 'skill' ? tr('我的技能') : tr('我的连接器')], ['market', tr('浏览市场')]] as const).map(([k, label]) => (
          <button key={k} type="button" role="radio" aria-checked={view === k} onClick={() => { setView(k); if (k === 'mine') setRev(n => n + 1); }}
            className={cx('px-3 h-8 text-[14px] rounded-md', view === k ? 'bg-[var(--lx-surface)] shadow-sm' : 'text-[var(--lx-text-2)]')}>{label}</button>
        ))}
      </div>
      {view === 'market' ? <Market kind={kind} isAdmin={isAdmin} /> : <div key={rev}>{mine()}</div>}
    </div>
  );
}

// API Key 需要可选模型列表来限定范围
function KeysTab() {
  const [models, setModels] = useState<{ id: string; displayName: string }[]>([]);
  useEffect(() => { api<{ data: { id: string; displayName: string; hybrid?: boolean }[] }>('/models').then(r => setModels(r.data.filter(m => !m.hybrid))).catch(() => {}); }, []);
  return <Keys models={models} />;
}

const MEM_SOURCE: Record<string, string> = { 'import:chatgpt': 'ChatGPT', 'import:claude': 'Claude', 'import:gemini': 'Gemini', 'import:claude_code': 'Claude Code', 'import:codex': 'Codex', 'import:other': tr('导入') };

export function Memory({ source = '' }: { source?: string }) {
  const { data, reload } = useList<{ data: { id: string; content: string; projectName: string; editedAt?:string; createdAt:string; source?: string | null }[]; enabled: boolean }>(source ? `/memories?source=${encodeURIComponent(source)}` : '/memories');
  const [text, setText] = useState('');
  const [filter,setFilter]=useState('');
  const matches=data?.data.filter(m=>[m.content,m.projectName].join(' ').toLowerCase().includes(filter.trim().toLowerCase()));
  return (
    <div className="flex flex-col gap-3">
      <Field type="search" value={filter} placeholder={tr('搜索记忆或项目')} aria-label={tr('搜索记忆或项目')} onChange={e=>setFilter(e.target.value)}/>
      <form className="flex gap-2" onSubmit={async e => { e.preventDefault(); if (!text.trim()) return; try { await api('/memories', 'POST', { content: text }); setText(''); reload(); } catch (x) { fail(x); } }}>
        <Field maxLength={500} placeholder={tr('手动添加一条记忆')} value={text} onChange={e => setText(e.target.value)} />
        <Button type="submit" className="shrink-0">{tr('添加')}</Button>
      </form>
      {data?.data.length === 0 && <div className="text-sm text-[var(--lx-text-2)]">{source ? tr('这个来源下没有记忆。') : tr('还没有记忆。')}</div>}
      {!!data?.data.length && matches?.length===0 && <p className="text-sm">{tr('没有匹配的记忆')}</p>}
      {matches?.map(m => (
        <Row key={m.id}>
          <div className="min-w-0 flex-1 text-sm [overflow-wrap:anywhere]"><div className="text-xs text-[var(--lx-text-2)] mb-1">{m.editedAt?tr('更新于 {0}',new Date(m.editedAt).toLocaleString(locale)):new Date(m.createdAt).toLocaleDateString(locale)}</div>{m.content}{m.projectName && <span className="text-xs text-[var(--lx-text-3)] ml-2">{tr('项目：')}{m.projectName}</span>}{m.source && <span className="text-xs text-[var(--lx-text-3)] ml-2">{tr('来自 ')}{MEM_SOURCE[m.source] ?? m.source}</span>}</div>
          <Act onClick={async () => { const v = await promptDialog({ title: tr('编辑记忆'), defaultValue: m.content, multiline: true, confirmText: tr('保存') }); if (v?.trim() && await attempt(() => api(`/memories/${m.id}`, 'PATCH', { content: v }))) reload(); }}>{tr('编辑')}</Act>
          <Act onClick={async () => { if (await confirmThen({ title: tr('删除记忆'), message: tr('删除这条记忆？\n{0}', m.content.slice(0, 120)), confirmText: tr('删除') }, () => api(`/memories/${m.id}`, 'DELETE'))) reload(); }}>{tr('删除')}</Act>
        </Row>
      ))}
      {!source && !filter && !!data?.data.length && <div><Button onClick={async () => { if (await confirmDialog({ title: tr('清空全部记忆'), message: tr('清空后无法恢复，确定清空全部记忆吗？'), danger: true }) && await attempt(() => api('/memories/all', 'DELETE'))) reload(); }}>{tr('清空全部')}</Button></div>}
    </div>
  );
}

export function Projects({ models, onChanged }: { models: { id: string; displayName: string }[]; onChanged: () => void }) {
  const { data, reload } = useList<{ data: any[] }>('/projects');
  const [openId, setOpenId] = useState<string | null>(null);
  const [f, setF] = useState({ name: '', instructions: '', defaultModel: '' });
  const done = () => { reload(); onChanged(); };
  return (
    <div className="flex flex-col gap-3">
      <form className="flex flex-col gap-2" onSubmit={async e => { e.preventDefault(); try { await api('/projects', 'POST', f); setF({ name: '', instructions: '', defaultModel: '' }); done(); } catch (x) { fail(x); } }}>
        <div className="flex gap-2">
          <Field placeholder={tr('新项目名称')} value={f.name} onChange={e => setF({ ...f, name: e.target.value })} required />
          <select className={fieldCls} style={{ ...fieldStyle, height: 38, width: 180 }} value={f.defaultModel} onChange={e => setF({ ...f, defaultModel: e.target.value })} aria-label={tr('默认模型')}>
            <option value="">{tr('默认模型：不指定')}</option>{models.map(m => <option key={m.id} value={m.id}>{m.displayName}</option>)}
          </select>
          <Button type="submit" className="shrink-0">{tr('创建')}</Button>
        </div>
        <Area rows={2} placeholder={tr('项目指令（可选）：这个项目里的所有对话都会遵循')} value={f.instructions} onChange={e => setF({ ...f, instructions: e.target.value })} />
      </form>
      {data?.data.map(p => (
        <div key={p.id} className="flex flex-col gap-2">
          <Row>
            <div className="flex-1 min-w-0"><div className="font-medium">{p.name}</div><div className="text-xs text-[var(--lx-text-2)] truncate">{p.instructions || tr('无指令')} · {p.fileCount}{tr(' 个文件')}</div></div>
            <Act onClick={() => setOpenId(openId === p.id ? null : p.id)}>{openId === p.id ? tr('收起') : tr('编辑')}</Act>
            <Act onClick={async () => { if (await confirmDialog({ title: tr('删除项目'), message: tr('删除项目「{0}」及其文件？对话会保留。', p.name), danger: true })) { await api(`/projects/${p.id}`, 'DELETE'); done(); } }}>{tr('删除')}</Act>
          </Row>
          {openId === p.id && <ProjectEditor id={p.id} onSaved={done} />}
        </div>
      ))}
    </div>
  );
}

export function ProjectEditor({ id, onSaved }: { id: string; onSaved: () => void }) {
  const { data, reload } = useList<{ name: string; instructions: string; files: { id: string; name: string; size: number; readable: boolean }[] }>(`/projects/${id}`);
  const [ins, setIns] = useState<string | null>(null);
  async function upload(e: React.ChangeEvent<HTMLInputElement>) {
    const file = e.target.files?.[0]; e.target.value = '';
    if (!file) return;
    const fd = new FormData(); fd.append('file', file);
    try { await apiUpload(`/projects/${id}/files`, fd); } catch (x) { fail(x); return; }
    reload(); onSaved();
  }
  if (!data) return null;
  return (
    <div className="ml-4 flex flex-col gap-2">
      <label className={lbl}>{tr('项目指令')}<Area rows={3} value={ins ?? data.instructions} onChange={e => setIns(e.target.value)} /></label>
      <div><Button onClick={async () => { if (await attempt(() => api(`/projects/${id}`, 'PATCH', { instructions: ins ?? data.instructions }))) onSaved(); }}>{tr('保存指令')}</Button></div>
      <div className="text-xs text-[var(--lx-text-2)]">{tr('资料文件（文本类文件会作为背景资料提供给模型；PDF / Office 的解析将在后续版本支持）')}</div>
      {data.files.map(f => (
        <Row key={f.id}><div className="flex-1 text-sm truncate">{f.name} <span className="text-xs text-[var(--lx-text-3)]">{(f.size / 1024).toFixed(1)} KB{f.readable ? '' : tr(' · 暂不可读取')}</span></div>
          <Act onClick={async () => { if (await confirmThen({ title: tr('删除文件'), message: tr('从项目里删除「{0}」？', f.name), confirmText: tr('删除') }, () => api(`/projects/${id}/files/${f.id}`, 'DELETE'))) { reload(); onSaved(); } }}>{tr('删除')}</Act></Row>
      ))}
      <label className="text-sm underline underline-offset-4 cursor-pointer w-fit">{tr('＋ 上传文件')}<input type="file" className="hidden" onChange={upload} /></label>
    </div>
  );
}

export function Assistants({ models, onChanged, onUse }: { models: { id: string; displayName: string }[]; onChanged: () => void; onUse?: (id: string) => void }) {
  return <AssistantsPanel models={models} onChanged={onChanged} onUse={onUse} />;
}

export function Keys({ models }: { models: { id: string; displayName: string }[] }) {
  const { full, can, offText } = usePlan();
  const { data, reload } = useList<{ data: any[] }>('/api-keys');
  const [name, setName] = useState('');
  const [sel, setSel] = useState<string[]>([]);
  const [made, setMade] = useState('');
  return (
    <div className="flex flex-col gap-3">
      <div className="text-sm text-[var(--lx-text-2)]">{tr('用个人 API Key 在其他应用里调用本平台的模型（OpenAI 兼容格式），用量与网页端合并计算。Base URL：')}<code>{location.origin}/v1</code></div>
      <form className="flex flex-wrap gap-2 items-end" onSubmit={async e => { e.preventDefault(); try { const r = await api<{ key: string }>('/api-keys', 'POST', { name, models: sel }); setMade(r.key); setName(''); setSel([]); reload(); } catch (x) { fail(x); } }}>
        <label className={lbl}>{tr('名称')}<Field value={name} onChange={e => setName(e.target.value)} placeholder={tr('例如：笔记本')} required /></label>
        <label className={lbl}>{tr('限定模型（不选 = 全部）')}<select multiple className="lx-glass lx-glass-thin px-2 py-1 text-sm" style={fieldStyle} value={sel} onChange={e => setSel([...e.target.selectedOptions].map(o => o.value))}>
            {models.map(m => <option key={m.id} value={m.id}>{m.displayName}</option>)}</select></label>
        <Button variant="primary" type="submit" disabled={!!full('apiKeys') || !can('apiAccess')} title={full('apiKeys') ?? (can('apiAccess') ? undefined : offText('apiAccess'))}>{tr('创建 Key')}</Button>
      </form>
      {made && (
        <div className="lx-glass lx-glass-thin p-3" style={{ borderRadius: 'var(--lx-radius-card)' }}>
          <div className="text-xs text-[var(--lx-warning)] mb-1">{tr('Key 只显示这一次，请立即复制保存。')}</div>
          <div className="flex gap-2"><input readOnly className="flex-1 bg-transparent font-mono text-sm outline-none" value={made} /><Button onClick={() => copyText(made)}>{tr('复制')}</Button></div>
        </div>
      )}
      {data?.data.map(k => (
        <Row key={k.id}>
          <div className="flex-1 min-w-0"><div className="font-medium">{k.name} <span className="font-mono text-xs text-[var(--lx-text-3)]">{k.prefix}…</span></div>
            <div className="text-xs text-[var(--lx-text-2)]">{k.models.length ? tr('限定：{0}', k.models.join(tr('、'))) : tr('全部模型')} · {k.lastUsedAt ? tr('最近使用 {0}', new Date(k.lastUsedAt).toLocaleString(locale, { hour12: false })) : tr('从未使用')}</div></div>
          <Act onClick={async () => { if (await confirmDialog({ title: tr('撤销 API Key'), message: tr('撤销「{0}」？使用它的应用将立即失效。', k.name), confirmText: tr('撤销'), danger: true })) { await api(`/api-keys/${k.id}`, 'DELETE'); reload(); } }}>{tr('撤销')}</Act>
        </Row>
      ))}
    </div>
  );
}

export function Connectors({ q = '', adding = false, onAdded }: { q?: string; adding?: boolean; onAdded?: () => void } = {}) {
  const { data, reload } = useList<{ data: any[] }>('/mcp');
  const [f, setF] = useState({ name: '', url: '', headers: '' });
  const [msg, setMsg] = useState('');
  const [busy, setBusy] = useState(false);
  async function add(e: React.FormEvent) {
    e.preventDefault(); setMsg(''); setBusy(true);
    const headers: Record<string, string> = {};
    for (const line of f.headers.split('\n')) {
      const i = line.indexOf(':');
      if (i > 0) headers[line.slice(0, i).trim()] = line.slice(i + 1).trim();
    }
    try {
      const r = await api<{ warning?: string }>('/mcp', 'POST', { name: f.name, url: f.url, headers });
      setMsg(r.warning ?? tr('已添加')); setF({ name: '', url: '', headers: '' }); reload(); onAdded?.();
    } catch (x) { setMsg(x instanceof ApiError ? x.message : tr('失败')); } finally { setBusy(false); }
  }
  return (
    <div className="flex flex-col gap-3">
      {adding && <form onSubmit={add} className="flex flex-col gap-2 p-4 rounded-xl bg-[var(--lx-card)]">
        <div className="flex gap-2">
          <Field placeholder={tr('名称（字母数字，如 notes）')} value={f.name} onChange={e => setF({ ...f, name: e.target.value })} required style={{ maxWidth: 220 }} />
          <Field placeholder={tr('服务器地址 https://…/mcp')} value={f.url} onChange={e => setF({ ...f, url: e.target.value })} required />
        </div>
        <Area rows={2} placeholder={tr('请求头（可选，每行一个，例如 Authorization: Bearer xxx）。保存后不会再显示。')} value={f.headers} onChange={e => setF({ ...f, headers: e.target.value })} />
        <div className="flex items-center gap-3"><Button variant="primary" type="submit" disabled={busy}>{busy ? tr('连接中…') : tr('添加并连接')}</Button><span className="text-sm text-[var(--lx-text-2)]">{msg}</span></div>
      </form>}
      {data?.data.length === 0 && !adding && <div className="text-sm text-[var(--lx-text-2)]">{tr('还没有连接器。点右上角“添加”接入一个 MCP 服务。')}</div>}
      {data?.data.filter(c => !q || c.name.toLowerCase().includes(q.toLowerCase())).map(c => (
        <div key={c.id} className="flex flex-col gap-2">
          <Row>
            <div className="flex-1 min-w-0">
              <div className="font-medium">{c.name}{c.scope === 'org' && <span className="text-xs text-[var(--lx-text-3)] ml-2">{tr('团队共享')}</span>}</div>
              <div className="text-xs text-[var(--lx-text-2)] truncate">{c.url} · {c.tools.length}{tr(' 个工具')}{c.headerNames?.length ? tr(' · 请求头：{0}', c.headerNames.join(tr('、'))) : ''}</div>
              {c.lastError && <div className="text-xs text-[var(--lx-danger)]">{tr('连接失败：')}{c.lastError}</div>}
            </div>
            {c.mine && <>
              <Act onClick={async () => { try { await api(`/mcp/${c.id}/test`, 'POST'); } catch (x) { fail(x); } reload(); }}>{tr('刷新工具')}</Act>
              <Switch label={tr('{0} 启用', c.name)} checked={c.enabled} onChange={async v => { await attempt(() => api(`/mcp/${c.id}`, 'PATCH', { enabled: v })); reload(); }} />
              <IconButton label={tr('删除连接器')} className="!h-8 !w-8" onClick={async () => { if (await confirmDialog({ title: tr('删除连接器'), message: tr('删除连接器「{0}」？', c.name), danger: true }) && await attempt(() => api(`/mcp/${c.id}`, 'DELETE'))) reload(); }}><Trash2 size={16} /></IconButton></>}
          </Row>
          {c.mine && c.tools.length > 0 && (
            <div className="ml-4 flex flex-col gap-1">
              {c.tools.map((t: any) => (
                <div key={t.name} className="flex items-center gap-2 text-sm">
                  <span className="font-mono text-xs">{t.name}</span><span className="text-xs text-[var(--lx-text-3)] truncate flex-1">{t.description}</span>
                  <select value={c.toolPolicies?.[t.name] ?? 'ask'} aria-label={tr('{0} 的权限', t.name)} className="bg-transparent text-xs cursor-pointer"
                    onChange={async e => { const v = e.target.value; await attempt(() => api(`/mcp/${c.id}`, 'PATCH', { toolPolicies: { ...(c.toolPolicies ?? {}), [t.name]: v } })); reload(); }}>
                    <option value="ask">{tr('每次询问')}</option><option value="allow">{tr('始终允许')}</option><option value="deny">{tr('禁用')}</option>
                  </select>
                </div>))}
            </div>
          )}
        </div>
      ))}
    </div>
  );
}

export function Skills({ q = '', view = 'mine', uploadRef, onTry }: { q?: string; view?: 'mine' | 'discover'; uploadRef?: React.MutableRefObject<(() => void) | null>; onTry?: (name: string) => void } = {}) {
  const { data, reload } = useList<{ data: any[] }>('/skills');
  const [msg, setMsg] = useState('');
  const input = useRef<HTMLInputElement>(null);
  if (uploadRef) uploadRef.current = () => input.current?.click();
  async function upload(e: React.ChangeEvent<HTMLInputElement>) {
    const file = e.target.files?.[0]; e.target.value = '';
    if (!file) return;
    setMsg(tr('上传中…'));
    const fd = new FormData(); fd.append('file', file);
    try { const d = await apiUpload('/skills', fd); setMsg(tr('已安装「{0}」', d.name)); } catch (x) { setMsg(x instanceof ApiError ? x.message : tr('上传失败')); }
    reload();
  }
  const scopeName: Record<string, string> = { user: tr('个人'), org: tr('团队'), platform: tr('内置') };
  const toggle = async (k: any, v: boolean) => { await attempt(() => api(`/skills/${k.id}/enabled`, 'PUT', { enabled: v })); reload(); };
  const all = (data?.data ?? []).filter(k => !q || k.name.toLowerCase().includes(q.toLowerCase()) || (k.description ?? '').toLowerCase().includes(q.toLowerCase()));
  const list = view === 'mine' ? all.filter(k => k.enabled || k.mine) : all.filter(k => !k.enabled && !k.mine);
  return (
    <div className="flex flex-col gap-2">
      <input ref={input} type="file" accept=".zip,application/zip" className="hidden" onChange={upload} />
      {msg && <div className="text-sm text-[var(--lx-text-2)]">{msg}</div>}
      {data && list.length === 0 && <div className="text-sm text-[var(--lx-text-2)] py-2">{view === 'mine' ? tr('还没有技能。点右上角“添加”上传一个技能 zip。') : tr('没有更多可发现的技能。')}</div>}
      {view === 'discover' && list.length > 0 && <div className="text-[14px] text-[var(--lx-text-2)] mb-1">{tr('新技能')}</div>}
      {list.map(k => (
        <div key={k.id} className="flex items-center gap-3 p-4 rounded-xl border border-[var(--lx-border)] bg-[var(--lx-surface)]">
          <div className="flex-1 min-w-0">
            <div className="text-[15px] font-medium truncate">{k.name} <span className="text-xs font-normal text-[var(--lx-text-3)] ml-1">{scopeName[k.scope]} · v{k.version}</span></div>
            <div className="text-[13px] text-[var(--lx-text-2)] truncate">{k.description}</div>
          </div>
          {view === 'discover' ? (
            <>
              {onTry && <button type="button" className="h-8 px-3 rounded-lg border border-[var(--lx-border-strong)] text-[14px] hover:bg-[var(--lx-hover)]" onClick={async () => { await toggle(k, true); onTry(k.name); }}>{tr('试用')}</button>}
              <IconButton label={tr('添加 {0}', k.name)} className="!h-8 !w-8" onClick={() => toggle(k, true)}><Plus size={16} /></IconButton>
            </>
          ) : (
            <>
              <Switch label={tr('{0} 启用', k.name)} checked={k.enabled} onChange={v => toggle(k, v)} />
              {k.mine && k.scope !== 'platform' && (
                <IconButton label={tr('删除技能')} className="!h-8 !w-8" onClick={async () => { if (await confirmDialog({ title: tr('删除技能'), message: tr('删除技能「{0}」？', k.name), danger: true })) { await api(`/skills/${k.id}`, 'DELETE'); reload(); } }}><Trash2 size={16} /></IconButton>
              )}
            </>
          )}
        </div>
      ))}
    </div>
  );
}
