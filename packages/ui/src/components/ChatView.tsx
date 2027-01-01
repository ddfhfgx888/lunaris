import { tr } from '../i18n';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { AnimatePresence, motion } from 'motion/react';
import { ArrowDown, Blocks, History, Laptop, ListChecks, Check, ChevronDown, ChevronLeft, Ellipsis, FolderOpen, ListTree, ChevronRight, Copy, Volume2, Square, Pencil, PanelLeft, Pin, PinOff, RotateCcw, ScrollText, Share2, SquarePen, Trash2, Layers, UserRound, Users, X } from 'lucide-react';
import { money } from '../lib/money';
import { api, ApiError, apiRaw, apiUpload, hasTokens, isDesktopPlatform, prefs, stream } from '../lib/api';
import { artifactsOf, type Artifact } from '../lib/artifacts';
import { deepestLeaf, pathTo, siblings, type FileRef, type Msg } from '../lib/tree';
import { addPending, dropTemp, endStreaming, hasNew, isSettled, mergeServer, tempIds } from '../lib/chatSync';
import { SESSION_EXPIRED_EVENT, stashDraft, takeDraft } from '../lib/draft';
import { ErrorBoundary } from './ErrorBoundary';
import { ArtifactPanel } from './ArtifactPanel';
import { ProjectPage } from './ProjectPage';
import { LibraryPanel, ThreadsPanel } from './ProjectPanels';
import { Button } from './Button';
import { asSearchMode, isFreePlan, openUpgrade, UPGRADE_EVENT, useRefreshPlan, usePlan, type SearchMode } from '../lib/plan';
import { isPlanLimit, LimitNotice, UpgradeButton } from './PlanPanel';
import { ARCHIVE_MAX_MB, CodeGit, CodeSourceChip, codeErrorText, isArchiveName, repoShort, type CodeSource } from './Code';
import { Composer, effectiveEffort, effectiveLine, showLines, type Connector, type Model, type SpecialMode } from './Composer';
import type { PlusData } from './PlusMenu';
import type { OrgInfo } from './Console';
import { TeamChats, TeamPage, type TeamView } from './TeamPage';
import { openTeamSettings } from '../lib/team';
import { KBPicker, useKBs } from './KBPicker';
import { MessageBody } from './MessageBody';
import { AnnouncementHost } from './AnnouncementCenter';
import { RoutedCaption } from './RoutedCaption';
import { VideoAttachment, isVideoFile } from './VideoCards';
import { AttachmentCard } from './AttachmentPreview';
import { ArtifactCard, ArtifactsPage, AssistantsPage, MarketPage, ProjectsPage, type ArtifactEntry, type ArtifactSection, type MarketTab, type MarketView } from './Pages';
import { ImportModal } from './ImportCenter';
import { ChatShareModal } from './ChatShareModal';
import { ChatSummaryModal } from './ChatSummaryModal';
import { PersonaPicker } from './PersonaPicker';
import { favPersonas, recentPersonas, touchRecentPersona, type PersonaRef } from '../lib/personaPrefs';
import { TasksPage } from './Tasks';
import type { Generation } from './Gallery';
import { DEFAULTS_EVENT, ImageOptionsPopover, currentImageModel, notifyDefaultsChanged, imgParams, loadImgOpts, optsFromGeneration, saveImgOpts, useImageModels, type ImgOpts } from './ImageGen';
import { VideoOptionsPopover, currentVideoModel, vidParams, loadVidOpts, saveVidOpts, useVideoModels, type VidOpts } from './VideoGen';
import { SearchModal } from './SearchModal';
import { Settings } from './Settings';
import { SubscriptionPage } from './SubscriptionPage';
import { playSpeech, type SpeechHandle } from '../voice/speech';
import { defaultFocus, type Focus } from './SettingsPanels';
import { Sidebar, type ChatItem, type CodeInfo, type Mode, type Page, type Theme } from './Sidebar';
import { ClaudeSpark, IconButton, IncognitoIcon, MenuItem, Popover, cx } from './ui';
import { copyText, showToast } from '../lib/copy';
import { confirmDialog, promptDialog } from '../lib/dialogs';
import { EASE_DRAWER, EASE_OUT, useEscapeLayer, useMediaQuery, useReducedMotion } from '../lib/overlay';
import { useStickToBottom } from '../lib/stickBottom';
import { drainSmooth } from '../lib/smoothStream';
import { useProfile } from '../lib/accounts';
import { pickGreeting } from '../lib/greetings';
import { PERSONALIZATION_EVENT, type Persona } from './Personalization';

export type { Model };
type Meta = { id: string; name: string; defaultModel: string; instructions?: string; pinned?: boolean; code?: CodeInfo | null };

type ChatDetail = { title: string; pinned: boolean; messages: Msg[]; currentLeafId: string | null; projectId: string | null; assistantId: string | null; deviceId?: string | null; threadStatus?: string | null; code?: CodeInfo | null; team?: boolean; mine?: boolean; teamShared?: boolean; kbIds?: string[] | null; persona?: { mode: 'inherit' | 'off' | 'preset'; presetId: string; name: string } };
const leafOf = (c: Pick<ChatDetail, 'messages' | 'currentLeafId'>) => c.currentLeafId ?? c.messages[c.messages.length - 1]?.id ?? null;
/** 等服务端把一次生成的结果保存完：before 是发送前已有的消息，stopped 表示用户点了停止 */
type Settle = { id: string; before: Set<string>; stopped: boolean; until: number };

const narrow = () => typeof window !== 'undefined' && window.matchMedia('(max-width: 767px)').matches;

/** 输入框下方的小型选择器（项目 / 助手），样式是无边框的文字按钮 */
function MiniPicker({ icon, label, value, none, items, onPick }: { icon: React.ReactNode; label: string; value: string; none: string; items: { id: string; name: string }[]; onPick: (id: string) => void }) {
  const cur = items.find(i => i.id === value);
  return (
    <Popover width="w-64" trigger={({ open, toggle }) => (
      <button type="button" aria-label={label} aria-expanded={open} onClick={toggle} className={cx('inline-flex items-center gap-1.5 h-8 px-2 rounded-lg text-[14px] hover:bg-[var(--lx-hover)] transition-[background-color,transform] duration-150 ease-[var(--lx-ease-out)] active:scale-[0.97]', open && 'bg-[var(--lx-hover)]')}>
        <span className="text-[var(--lx-text-2)]">{icon}</span>{cur ? cur.name : label}<ChevronDown size={14} className={cx('text-[var(--lx-text-2)] transition-transform duration-150 ease-[var(--lx-ease-out)]', open && 'rotate-180')} />
      </button>
    )}>
      {close => (
        <div role="listbox" aria-label={label}>
          <MenuItem title={none} right={!value ? <Check size={16} /> : undefined} onClick={() => { onPick(''); close(); }} />
          {items.map(i => <MenuItem key={i.id} title={i.name} right={value === i.id ? <Check size={16} /> : undefined} onClick={() => { onPick(i.id); close(); }} />)}
        </div>
      )}
    </Popover>
  );
}

export function ChatView({ brand, logoUrl, email, displayName, personalizationPref, balance, plan, models, lockedModels, isAdmin, orgs, canCreateOrg, searchEnabled, searchPref: searchPref0, sandboxEnabled, codeEngines, theme, onTheme, focusPref, speechEnabled, transcribeEnabled, researchEnabled, allowAutoApproval, toolApproval, onConsole, onSwitchOrg, onRefresh, onLogout }: {
  brand: string; logoUrl?: string | null; email: string; displayName?: string | null;
  personalizationPref?: { nickname?: string; greetingName?: string; showGreetingName?: boolean; personaName?: string };
  balance: number; plan?: string; models: Model[]; lockedModels?: Model[]; isAdmin: boolean; orgs: OrgInfo[]; canCreateOrg?: boolean;
  searchEnabled: boolean; searchPref?: SearchMode; sandboxEnabled: boolean; codeEngines?: { pi?: { local: boolean; cloud: boolean }; opencode?: { local: boolean; cloud: boolean } }; theme: Theme; onTheme: (t: Theme) => void; focusPref?: Partial<Focus>; speechEnabled?: boolean;
  transcribeEnabled: boolean; researchEnabled: boolean; allowAutoApproval: boolean; toolApproval: 'ask' | 'auto' | 'turbo';
  onConsole: () => void; onSwitchOrg: (id: string) => void; onRefresh: () => void; onLogout: () => void;
}) {
  const { can, plan: planInfo } = usePlan();
  const refreshPlan = useRefreshPlan();
  const profile = useProfile();
  const [greetingSeed, setGreetingSeed] = useState(0);
  const lastGreetingRef = useRef('');
  const activeOrg = orgs.find(o => o.active);
  const canConsole = !!activeOrg && activeOrg.type === 'team' && activeOrg.permissions.length > 0;
  const inTeam = activeOrg?.type === 'team';
  const [kbIds, setKbIds] = useState<string[]>([]);
  /** 当前对话的团队状态：mine=false 是同事创建的对话 */
  const [share, setShare] = useState({ team: false, mine: true, shared: false });
  const annKey = activeOrg?.type === 'team' && activeOrg.announcement ? `lx_org_ann_${activeOrg.id}_${activeOrg.announcement.slice(0, 24)}` : '';
  const [annDismissed, setAnnDismissed] = useState(() => (annKey ? sessionStorage.getItem(annKey) === '1' : false));

  const [mode, setModeState] = useState<Mode>(() => (prefs.get('mode') === 'code' ? 'code' : 'chat'));
  const [liveBal, setLiveBal] = useState<number | null>(null);
  useEffect(() => { setLiveBal(null); }, [balance]);
  const [codeSetup, setCodeSetup] = useState<CodeInfo>(() => { try { return { environment: 'cloud', permission: 'ask', ...JSON.parse(prefs.get('code', '{}')) }; } catch { return { environment: 'cloud', permission: 'ask' }; } });
  const [chatCode, setChatCode] = useState<CodeInfo | null>(null);
  const [codeSource, setCodeSource] = useState<CodeSource | null>(null);
  const [archUp, setArchUp] = useState<{ name: string } | null>(null);
  const archCtl = useRef<AbortController | null>(null);
  const [focus, setFocus] = useState<Focus>({ ...defaultFocus, ...focusPref });
  const [nudge, setNudge] = useState('');
  const [skills, setSkills] = useState<{ id: string; name: string; enabled: boolean }[]>([]);
  const [designSystems, setDesignSystems] = useState<{ id: string; name: string }[]>([]);
  const [designId, setDesignId] = useState('');
  // 会话级人格：inherit 跟随账号；off 本会话关闭；preset 临时用某个人格。新对话先记在本地，创建后写入服务端
  const [chatPersona, setChatPersona] = useState<{ mode: 'inherit' | 'off' | 'preset'; presetId: string; name: string }>({ mode: 'inherit', presetId: '', name: '' });
  const [accountPersona, setAccountPersona] = useState(() => personalizationPref?.personaName ?? '');
  const [persGreeting, setPersGreeting] = useState<{ nickname: string; greetingName: string; showGreetingName: boolean }>(() => ({
    nickname: personalizationPref?.nickname ?? '',
    greetingName: personalizationPref?.greetingName ?? '',
    showGreetingName: personalizationPref?.showGreetingName !== false,
  }));
  useEffect(() => {
    if (!personalizationPref) return;
    setPersGreeting({
      nickname: personalizationPref.nickname ?? '',
      greetingName: personalizationPref.greetingName ?? '',
      showGreetingName: personalizationPref.showGreetingName !== false,
    });
    if (typeof personalizationPref.personaName === 'string') setAccountPersona(personalizationPref.personaName);
  }, [personalizationPref?.nickname, personalizationPref?.greetingName, personalizationPref?.showGreetingName, personalizationPref?.personaName]);
  const [pickPersona, setPickPersona] = useState(false);
  // 个性化市场的定位：标签 / 视图 / 分区；n 变化时重建页面，让从别处跳进来时回到指定位置
  const [marketNav, setMarketNav] = useState<{ tab: MarketTab; view?: MarketView; section?: 'memory'; n: number }>({ tab: 'persona', n: 0 });
  const [artSection, setArtSection] = useState<ArtifactSection>('artifacts');
  const [devices, setDevices] = useState<{ id: string; name: string; online?: boolean; selectable?: boolean }[]>([]);
  /** 选中的远程设备（GET /me/devices 的 id）；发送时作为 deviceId，服务端把对话绑定到这台电脑 */
  const [deviceId, setDeviceId] = useState('');
  const [memoryOn, setMemoryOn] = useState(true);
  const [pending, setPending] = useState<{ pid: string; text: string } | null>(null);
  type Proj = { id: string; name: string; goal?: string; mainChatId: string | null; deviceId?: string | null };
  const [proj, setProj] = useState<Proj | null>(null);
  const projRef = useRef<Proj | null>(null);
  projRef.current = proj;
  const [side, setSide] = useState<'threads' | 'library' | null>(null);
  const [sideKey, setSideKey] = useState(0);
  const [projSettings, setProjSettings] = useState(false);
  const [page, setPage] = useState<Page>(() => (inTeam && prefs.get('mode') !== 'code' ? 'team-home' : 'chat')); // 进团队先看首页
  const kbList = useKBs(inTeam, page);
  const [searchOpen, setSearchOpen] = useState(false);
  const [importOpen, setImportOpen] = useState(false);
  const [chats, setChats] = useState<ChatItem[]>([]);
  const [chatId, setChatId] = useState<string | null>(null);
  const chatIdRef = useRef<string | null>(null);
  chatIdRef.current = chatId;
  const [threadStatus, setThreadStatus] = useState<string | null>(null);
  const [chatTitle, setChatTitle] = useState('');
  const [chatPinned, setChatPinned] = useState(false);
  const [msgs, setMsgs] = useState<Msg[]>([]);
  const [leaf, setLeaf] = useState<string | null>(null);
  const [model, setModel] = useState(() => { const m = prefs.get('model'); return models.some(x => x.id === m) ? m : models[0]?.id ?? ''; });
  const [input, setInput] = useState(() => takeDraft(profile?.id));
  const draftRef = useRef(''); draftRef.current = input;
  useEffect(() => {
    const on = () => stashDraft(profile?.id, draftRef.current);
    window.addEventListener(SESSION_EXPIRED_EVENT, on);
    return () => window.removeEventListener(SESSION_EXPIRED_EVENT, on);
  }, [profile?.id]);
  const [settle, setSettle] = useState<Settle | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setErr0] = useState('');
  // 429 plan.limit_5h / plan.limit_7d / plan.image_quota、403 model.not_in_plan：保留完整错误体，用 LimitNotice 展示
  const [limitErr, setLimitErr] = useState<ApiError | null>(null);
  const setError = useCallback((m: string) => { setErr0(m); if (!m) setLimitErr(null); }, []);
  const errEl = (cls: string) => limitErr
    ? <LimitNotice className={cls} error={limitErr} onOpenSettings={tab => openSettings(tab)} onDismiss={() => setLimitErr(null)} />
    : error ? <div className={`${cls} text-sm text-[var(--lx-danger)]`} role="alert">{error}</div> : null;
  const isNarrow = useMediaQuery('(max-width: 767px)');
  const reduced = useReducedMotion();
  const [sidebar, setSidebar] = useState(() => !narrow() && prefs.get('sidebar', '1') !== '0');
  const toggleDesktopSidebar = useCallback((next: boolean) => {
    setSidebar(next);
    if (!narrow()) prefs.set('sidebar', next ? '1' : '0');
  }, []);
  const [specialMode, setSpecialMode] = useState<SpecialMode | null>(null);
  const lastSpecialRef = useRef<SpecialMode | null>(null);
  useEffect(() => { if (isNarrow) setSidebar(false); }, [isNarrow]);
  const [speakingId, setSpeakingId] = useState('');
  const audioRef = useRef<{ audio: HTMLAudioElement; url: string } | null>(null);
  useEscapeLayer(sidebar && isNarrow, useCallback(() => setSidebar(false), []));
  useEffect(() => () => {
    if (audioRef.current) { audioRef.current.audio.pause(); URL.revokeObjectURL(audioRef.current.url); audioRef.current = null; }
  }, []);
  const [editing, setEditing] = useState<{ id: string; text: string } | null>(null);
  // 联网搜索三态：默认跟随偏好（设置里改），+ 菜单里的选择只对当前会话生效，不改偏好
  const searchPref = asSearchMode(searchPref0);
  const [searchOverride, setSearchOverride] = useState<SearchMode | null>(null);
  const searchMode = searchOverride ?? searchPref;
  const [sandbox, setSandbox] = useState(() => prefs.get('sandbox') === '1');
  const [connectors, setConnectors] = useState<Connector[]>([]);
  const [mcpIds, setMcpIds] = useState<string[]>(() => { try { return JSON.parse(prefs.get('mcp', '[]')); } catch { return []; } });
  const [temporary, setTemporary] = useState(false);
  const [effort, setEffort] = useState(() => prefs.get('effort', 'auto'));
  // 线路：本次会话里按模型选过的线路（没选过就用 GET /models 的 defaultLine）；选择后写入偏好 modelLines，下次默认沿用
  const [lines, setLines] = useState<Record<string, string>>({});
  const pickLine = (id: string) => {
    const slug = model;
    setLines(l => ({ ...l, [slug]: id }));
    api('/me/preferences', 'PUT', { modelLines: { [slug]: id } }).catch(e => setError(e instanceof ApiError ? e.message : tr('保存线路偏好失败')));
  };
  const [research, setResearch] = useState(false);
  // 聊天里的“生图模式”（仿 ChatGPT）：参数默认折叠，发送走对话模型自动传导参数与附件参考图
  const [imgMode, setImgMode] = useState(false);
  const [imgOpts, setImgOptsState] = useState<ImgOpts>(loadImgOpts);
  const imgModels = useImageModels(mode === 'chat' && !temporary);
  const imgCur = currentImageModel(imgModels, imgOpts);
  const setImgOpts = (o: ImgOpts) => { setImgOptsState(o); saveImgOpts(o); };
  const [vidMode, setVidMode] = useState(false);
  const [vidOpts, setVidOptsState] = useState<VidOpts>(loadVidOpts);
  const vidModels = useVideoModels(mode === 'chat' && !temporary);
  const vidCur = currentVideoModel(vidModels, vidOpts);
  const setVidOpts = (o: VidOpts) => { setVidOptsState(o); saveVidOpts(o); };
  // 默认生图模型（服务端偏好，和 设置 → 默认模型 → 图片生成 是同一项）；主模型选择器里点选图像模型只改它，不动聊天模型
  const [defImage, setDefImage] = useState('');
  const [defImageNote, setDefImageNote] = useState('');
  const loadDefImage = useCallback(() => { api<{ image?: { model?: string } }>('/me/default-models').then(d => setDefImage(d.image?.model ?? '')).catch(() => {}); }, []);
  useEffect(() => {
    if (mode !== 'chat') return;
    loadDefImage();
    window.addEventListener(DEFAULTS_EVENT, loadDefImage);
    return () => window.removeEventListener(DEFAULTS_EVENT, loadDefImage);
  }, [mode, loadDefImage]);
  const pickDefaultImage = (id: string) => {
    api('/me/preferences', 'PUT', { defaultModels: { image: id } })
      .then(() => {
        setDefImage(id); notifyDefaultsChanged();
        setDefImageNote(tr('已设为默认生图模型：{0}。在对话里说想画图时会自动使用', imgModels?.find(m => m.id === id)?.displayName ?? id));
        if (imgMode) setImgOptsState(o => ({ ...o, model: id }));
      })
      .catch(e => setError(e instanceof ApiError ? e.message : tr('保存默认生图模型失败')));
  };
  const [files, setFiles] = useState<FileRef[]>([]);
  const [uploading, setUploading] = useState(false);
  const [projects, setProjects] = useState<Meta[]>([]);
  const [assistants, setAssistants] = useState<Meta[]>([]);
  const [projectId, setProjectId] = useState('');
  const [assistantId, setAssistantId] = useState('');
  const [chatProject, setChatProject] = useState<string | null>(null);
  const [chatAssistant, setChatAssistant] = useState<string | null>(null);
  const [settings, setSettings] = useState<{ tab?: string; n?: number } | null>(null);
  const [subPage, setSubPage] = useState<{ focus: 'buy' | 'redeem'; n: number } | null>(null);
  const [panel, setPanel] = useState<string | null>(null); // 打开的 artifact identifier
  const [summaryOpen, setSummaryOpen] = useState(false);
  const [shareOpen, setShareOpen] = useState(false);
  const [recent, setRecent] = useState<ArtifactEntry[]>([]);
  const [copied, setCopied] = useState('');
  const abort = useRef<AbortController | null>(null);
  /** 消息列表粘底：只有用户停在底部附近才跟随流式输出；往上滚后不再拉回（见 lib/stickBottom.ts） */
  const { scrollRef, contentRef, away, stickNow } = useStickToBottom();

  const loadChats = useCallback(async () => { setChats((await api<{ data: ChatItem[] }>(`/chats?mode=${mode}`)).data); }, [mode]);
  const loadMeta = useCallback(async () => {
    api<{ data: Meta[] }>('/projects').then(r => setProjects(r.data)).catch(() => {});
    api<{ data: Meta[] }>('/assistants').then(r => setAssistants(r.data)).catch(() => {});
    api<{ data: any[] }>('/skills').then(r => setSkills(r.data.map(k => ({ id: k.id, name: k.name, enabled: k.enabled })))).catch(() => {});
    api<{ data: { id: string; name: string }[] }>('/design-systems').then(r => setDesignSystems(r.data)).catch(() => {});
    // 服务端返回 id 与 deviceId（同值）；兼容只给 deviceId 的旧服务端
    api<{ data: { id?: string; deviceId?: string; name?: string; deviceName?: string; online?: boolean; selectable?: boolean }[] }>('/desktop/devices').then(r => setDevices(r.data.map(d => { const id = d.id ?? d.deviceId ?? ''; return { id, name: d.name ?? d.deviceName ?? id, online: d.online, selectable: d.selectable }; }).filter(d => d.id))).catch(() => {});
    api<{ preferences?: { memory?: boolean } }>('/me').then(m => setMemoryOn(m.preferences?.memory !== false)).catch(() => {});
    api<{ data: any[] }>('/mcp').then(r => setConnectors(r.data.filter(c => c.enabled && c.runMode === 'remote'))).catch(() => {});
  }, []);
  const loadRecent = useCallback(() => { api<{ data: ArtifactEntry[] }>('/artifacts').then(r => setRecent(r.data.slice(0, 3))).catch(() => {}); }, []);
  useEffect(() => { loadChats().catch(() => {}); loadMeta(); loadRecent(); }, [loadChats, loadMeta, loadRecent]);
  // 默认模型解析：没有记住用户主动选过的模型时，优先拉取服务端默认聊天模型，避免抢先选中列表首位高价模型
  useEffect(() => {
    if (!models.length) return;
    if (model && models.some(x => x.id === model)) return;
    const saved = prefs.get('model');
    if (saved && models.some(x => x.id === saved)) { setModel(saved); return; }
    let active = true;
    const pickFallback = () =>
      models.find(x => x.minTier === 'plus' && !/fable|astra/i.test(x.id))
      ?? models.find(x => x.minTier === 'free')
      ?? models.find(x => !/fable|astra/i.test(x.id))
      ?? models[0];
    api<{ chat?: { model?: string } }>('/me/default-models')
      .then(r => {
        if (!active) return;
        const m = r.chat?.model;
        if (m && models.some(x => x.id === m)) setModel(m);
        else { const fb = pickFallback(); if (fb) setModel(fb.id); }
      })
      .catch(() => {
        if (!active) return;
        const fb = pickFallback();
        if (fb) setModel(fb.id);
      });
    return () => { active = false; };
  }, [models, model]);
  // Ctrl/⌘+K 开关搜索，Ctrl/⌘+, 开关设置（排除 Ctrl+Shift+, 留给桌面端本地 Agent）
  useEffect(() => {
    const on = (e: KeyboardEvent) => {
      if ((e.ctrlKey || e.metaKey) && !e.shiftKey && e.key.toLowerCase() === 'k') { e.preventDefault(); setSearchOpen(o => !o); }
      else if ((e.ctrlKey || e.metaKey) && !e.shiftKey && e.key === ',') { e.preventDefault(); setSettings(s => (s ? null : {})); }
    };
    window.addEventListener('keydown', on);
    return () => window.removeEventListener('keydown', on);
  }, []);

  // 工作时段内按间隔提醒休息（仅在应用打开时）
  useEffect(() => {
    if (!focus.enabled || focus.breakEvery < 5) return;
    const t = setInterval(() => {
      const h = new Date().getHours();
      if (h >= focus.startHour && h < focus.endHour) setNudge(tr('你已经连续工作一阵了，起来活动一下、喝口水吧。'));
    }, focus.breakEvery * 60_000);
    return () => clearInterval(t);
  }, [focus]);

  const applyChat = useCallback((id: string, c: ChatDetail) => {
    setChatCode(c.code ?? null); setChatPersona(c.persona ?? { mode: 'inherit', presetId: '', name: '' });
    setDeviceId(c.deviceId ?? '');
    chatIdRef.current = id;
    setChatId(id); setChatTitle(c.title); setChatPinned(c.pinned); setThreadStatus(c.threadStatus ?? null);
    setMsgs(c.messages); setLeaf(leafOf(c));
    setChatProject(c.projectId); setChatAssistant(c.assistantId);
    setShare({ team: !!c.team, mine: c.mine !== false, shared: !!c.teamShared }); setKbIds(c.kbIds ?? []);
    // 打开的对话不属于当前项目时，退出项目页；项目的主对话和子线程属于它，留在项目页
    if (projRef.current && c.projectId !== projRef.current.id) { setProj(null); setSide(null); }
  }, []);
  const openSeq = useRef(0);
  const open = useCallback(async (id: string) => {
    const n = ++openSeq.current;
    const c = await api<ChatDetail>(`/chats/${id}`);
    if (n !== openSeq.current) return; // 已经又点开了别的对话
    applyChat(id, c); setTemporary(false); setError(''); setPage('chat');
    // 打开时还有回答在生成（刷新页面、别处发起）：等它结束后更新
    setSettle(c.threadStatus !== 'running' && c.messages.some(m => m.status === 'streaming') ? { id, before: new Set(), stopped: false, until: Date.now() + 15 * 60_000 } : null);
  }, [applyChat, setError]);

  // 停止、断线之后，服务端可能还要一会儿才存完结果：隔一段时间取一次，存完再替换本地内容
  useEffect(() => {
    if (!settle || busy || chatId !== settle.id) return;
    let alive = true, wait = 400;
    let t: ReturnType<typeof setTimeout>;
    const tick = async () => {
      try {
        const c = await api<ChatDetail>(`/chats/${settle.id}`);
        if (!alive) return;
        if (isSettled(c.messages, settle.before)) { applyChat(settle.id, c); setSettle(null); return; }
      } catch { /* 下次再试 */ }
      if (!alive) return;
      if (Date.now() > settle.until) { setMsgs(m => endStreaming(m, settle.stopped, tr('回答没有完成，请重新生成'))); setSettle(null); return; }
      wait = Math.min(5000, wait * 1.5);
      t = setTimeout(tick, wait);
    };
    t = setTimeout(tick, wait);
    return () => { alive = false; clearTimeout(t); };
  }, [settle, busy, chatId, applyChat]);

  // 打开正在后台运行的子线程时自动轮询最新进度，直到完成或切换对话
  useEffect(() => {
    if (!chatId || threadStatus !== 'running' || busy) return;
    let alive = true;
    const target = chatId;
    const t = setInterval(async () => {
      try {
        const c = await api<{ title: string; messages: Msg[]; currentLeafId: string | null; threadStatus?: string | null }>(`/chats/${target}`);
        if (!alive || chatIdRef.current !== target) return;
        setChatTitle(c.title);
        setMsgs(c.messages);
        setLeaf(c.currentLeafId ?? (c.messages.length ? c.messages[c.messages.length - 1].id : null));
        const st = c.threadStatus ?? null;
        setThreadStatus(st);
        if (st !== 'running') setSideKey(k => k + 1);
      } catch { /* 下次重试 */ }
    }, 2000);
    return () => { alive = false; clearInterval(t); };
  }, [chatId, threadStatus, busy]);

  const path = useMemo(() => pathTo(msgs, leaf), [msgs, leaf]);
  // 最后一条回答下面已经写了失败原因，就不在底部再显示一遍
  const shownInMessage = !limitErr && path.length > 0 && path[path.length - 1].status === 'error' && !!path[path.length - 1].content.error;
  // 打开 / 切换对话：回到底部并恢复跟随
  useEffect(() => { stickNow(); }, [chatId]); // eslint-disable-line react-hooks/exhaustive-deps

  // 当前分支里出现过的所有 artifact，按 identifier 归并成版本
  const artifactVersions = useMemo(() => {
    const map = new Map<string, Artifact[]>();
    for (const m of path) if (m.role === 'assistant') for (const a of artifactsOf(m.content.text)) map.set(a.identifier, [...(map.get(a.identifier) ?? []), a]);
    return map;
  }, [path]);
  const panelVersions = panel ? artifactVersions.get(panel) : undefined;
  useEffect(() => { if (panel && !artifactVersions.has(panel) && !busy) setPanel(null); }, [artifactVersions, panel, busy]);

  function patchLive(aId: string, fn: (c: Msg['content']) => Msg['content']) {
    setMsgs(m => m.map(x => (x.id === aId ? { ...x, content: fn(x.content) } : x)));
  }

  useEffect(() => {
    const refresh = () => {
      try {
        const patch = JSON.parse(prefs.get('code', '{}'));
        setCodeSetup(c => ({ ...c, ...patch }));
      } catch {}
    };
    window.addEventListener('lunaris-code-settings', refresh);
    return () => window.removeEventListener('lunaris-code-settings', refresh);
  }, []);
  const target = codeSource?.kind === 'dir' ? 'local' : 'cloud';
  const availableEngines = {
    pi: can('codeAgent') && !!codeEngines?.pi?.[target],
    opencode: can('codeAgent') && isDesktopPlatform() && target === 'local' && !!codeEngines?.opencode?.local,
  };
  const preferred = codeSetup.engine ?? 'opencode';
  const selectedEngine = preferred === 'pi' && availableEngines.pi ? 'pi'
    : preferred === 'opencode' && availableEngines.opencode ? 'opencode' : 'builtin';
  async function send(text: string, opts: { voice?:boolean; parentId?: string | null; root?: boolean; editId?: string } = {}) {
    if (busy) return;
    if (!model) { setInput(v => v || text); setError(tr('当前套餐没有可用的模型，请升级套餐后再试')); return; }
    setBusy(true); setError(''); setSettle(null);
    const before = new Set(dropTemp(msgs).map(m => m.id));
    const tmp = tempIds();
    let aId = tmp.assistant, failure = '', voiceReply = '';
    const ctl = new AbortController(); abort.current = ctl;
    stickNow(); // 用户自己发送 / 重新生成：回到底部并恢复跟随
    const sendFiles = opts.parentId !== undefined || opts.root ? [] : files;
    let id = chatId;
    try {
      if (!id) {
        const src = mode === 'code' ? codeSource : null;
        const code = mode === 'code' ? {
          environment: src?.kind === 'dir' ? 'local' : 'cloud', permission: codeSetup.permission,
          engine: selectedEngine,
          ...(src?.kind === 'archive' ? { archiveFileId: src.fileId } : {}),
          ...(src?.kind === 'repo' ? { repo: src.repo, ...(src.branch ? { branch: src.branch } : {}) } : {}),
          ...(src?.kind === 'dir' ? { dir: src.dir } : {}),
        } : null;
        try {
          const created = await api<{ id: string; code?: CodeInfo | null }>('/chats', 'POST', {
            isTemporary: temporary && mode === 'chat', projectId: projectId || undefined, assistantId: assistantId || undefined,
            ...(inTeam && kbIds.length ? { kbIds } : {}),
            ...(code ? { mode: 'code', code } : {}),
          });
          id = created.id;
          // 团队项目里新建的对话默认团队可见，以服务端为准
          if (inTeam) api<{ team?: boolean; mine?: boolean; teamShared?: boolean }>(`/chats/${id}`).then(c => setShare({ team: !!c.team, mine: c.mine !== false, shared: !!c.teamShared })).catch(() => {});
          if (code) { setChatCode(created.code ?? (code as CodeInfo)); setCodeSource(null); }
        } catch (x) {
          setInput(v => v || text); // 创建失败：把刚发的话放回输入框
          const friendly = codeErrorText(x);
          if (friendly) {
            if (x instanceof ApiError && ['code.archive_invalid', 'code.archive_too_large', 'file.not_found'].includes(x.code)) setCodeSource(null);
            throw new ApiError(x instanceof ApiError ? x.status : 400, x instanceof ApiError ? x.code : 'error', friendly);
          }
          throw x;
        }
        if (designId) api(`/chats/${id}/design-system`, 'PUT', { designSystemId: designId }).catch(() => {});
        if (chatPersona.mode !== 'inherit') await api(`/chats/${id}`, 'PATCH', { persona: { mode: chatPersona.mode, presetId: chatPersona.presetId || undefined } }).catch(() => {});
        setChatId(id); setChatProject(projectId || null); setChatAssistant(assistantId || null);
      }
      const regenerate = text === '' && sendFiles.length === 0;
      const parentId = opts.root ? null : (opts.parentId ?? (regenerate ? null : leaf));
      setMsgs(m => addPending(m, tmp, { text, files: sendFiles, parentId, regenerate }));
      setLeaf(tmp.assistant); setFiles([]);
      await stream(`/chats/${id}/messages`,
        {
          text, model, parentId: opts.parentId ?? null, root: opts.root ?? false,
          ...(searchEnabled ? { search: searchMode } : {}),
          // 生图 / 生视频模式开启时：通过对话模型传导提示词、附件参考图与可选的手动参数
          ...(imgMode && imgCur ? { imageModel: imgCur.id } : {}),
          ...(imgMode && imgCur && Object.keys(imgParams(imgOpts, imgCur)).length > 0 ? { imageParams: imgParams(imgOpts, imgCur) } : {}),
          ...(vidMode && vidCur ? { videoModel: vidCur.id } : {}),
          ...(vidMode && vidCur && Object.keys(vidParams(vidOpts, vidCur)).length > 0 ? { videoParams: vidParams(vidOpts, vidCur) } : {}),
          tools: [
            ...(searchMode === 'on' && searchEnabled ? ['web_search'] : []),
            ...(sandbox && sandboxEnabled ? ['sandbox'] : []),
            ...(imgMode ? ['generate_image'] : []),
            ...(vidMode ? ['generate_video'] : []),
          ],
          mcpIds: mcpIds.filter(i => connectors.some(c => c.id === i)), fileIds: sendFiles.map(f => f.id),
          ...(effectiveEffort(models.find(m => m.id === model), effort) ? { effort: effectiveEffort(models.find(m => m.id === model), effort) } : {}),
          // 线路：有两条及以上可选线路时显式带上本次的线路（"auto" = 自动）
          ...(showLines(models.find(m => m.id === model)) ? { routeGroupId: effectiveLine(models.find(m => m.id === model), lines[model]) } : {}),
          ...(research && researchEnabled ? { research: true } : {}),
          ...(deviceId ? { deviceId } : {}),
        },
        ({ event, data }) => {
          if (chatIdRef.current && chatIdRef.current !== id) return;
          if (event === 'message.start') {
            aId = data.assistantMessageId;
            setMsgs(m => {
              const seen = new Set<string>();
              const next: Msg[] = [];
              for (const x of m) {
                const mapped = x.id === tmp.user ? { ...x, id: data.userMessageId } : x.id === tmp.assistant ? { ...x, id: aId, parentId: data.userMessageId } : x;
                if (seen.has(mapped.id)) continue;
                seen.add(mapped.id);
                next.push(mapped);
              }
              return next;
            });
            setLeaf(aId);
          } else if (event === 'model.routed') {
            patchLive(aId, c => ({ ...c, routed: { model: data.model, displayName: data.displayName, slot: data.slot, reason: data.reason } }));
          } else if (event === 'reasoning.info') {
            patchLive(aId, c => ({ ...c, reasoningInfo: { visibility: data.visibility, used: !!data.used, effort: data.effort, auto: !!data.auto } }));
          } else if (event === 'reasoning.hidden') {
            patchLive(aId, c => ({ ...c, reasoningInfo: { visibility: c.reasoningInfo?.visibility ?? 'none', used: true, hidden: data.reason } }));
          } else if (event === 'delta.text' || event === 'delta.reasoning') {
            if(opts.voice && event==='delta.text') voiceReply += data.text;
            const key = event === 'delta.text' ? 'text' : 'reasoning';
            patchLive(aId, c => ({ ...c, [key]: (c[key] ?? '') + data.text }));
          } else if (event === 'tool.call') {
            if (data.name === 'spawn_thread') setSide('threads');
            patchLive(aId, c => ({ ...c, steps: [...(c.steps ?? []), { id: data.id, name: data.name, args: data.args, summary: '', running: true }] }));
          } else if (event === 'tool.confirm') {
            patchLive(aId, c => ({ ...c, steps: (c.steps ?? []).map(x => x.id === data.id ? { ...x, confirming: true, label: data.label } : x) }));
          } else if (event === 'media') {
            patchLive(aId, c => ({ ...c, media: [...(c.media ?? []).filter(x => x.generationId !== data.generationId), { generationId: data.generationId, kind: data.kind }] }));
          } else if (event === 'file.created') {
            // sandbox_export_file 交付的文件：渲染为文件卡片（落库后在 content.files 里，刷新仍在）
            patchLive(aId, c => ({ ...c, files: [...(c.files ?? []).filter(x => x.id !== data.id), { id: data.id, name: data.name, mime: data.mime, size: data.size, kind: data.kind }] }));
          } else if (event === 'tool.result') {
            if (projRef.current) setSideKey(k => k + 1);
            patchLive(aId, c => ({ ...c, steps: (c.steps ?? []).map(s => s.id === data.id ? { ...s, summary: data.summary, output: data.output, error: data.error || undefined, sourceUrl: data.sourceUrl, title: data.title, link: data.link, running: false } : s) }));
          } else if (event === 'citation') {
            patchLive(aId, c => ({ ...c, citations: [...(c.citations ?? []), ...data.items] }));
          } else if (event === 'message.end') {
            if(opts.voice && voiceReply && !ctl.signal.aborted) void speak(aId,voiceReply);
            // 标题模型较慢时先用首句，生成好后再取一次
            if (data.titlePending && id) { const cid = id; for (const ms of [6000, 24000]) setTimeout(() => { void refreshTitle(cid); }, ms); }
          } else if (event === 'usage') {
            if (typeof data.balanceAmount === 'number') setLiveBal(data.balanceAmount); // 本次扣费后的余额，侧边栏即时更新
          } else if (event === 'error') {
            if (data.code && isPlanLimit(new ApiError(data.status ?? 429, data.code, data.message ?? '', data))) setLimitErr(new ApiError(data.status ?? 429, data.code, data.message ?? '', data));
            setError(data.message);
          }
        }, ctl.signal);
    } catch (e) {
      if (isPlanLimit(e)) { setLimitErr(e); setErr0(e.message); if (e.code === 'model.not_in_plan') onRefresh(); } // 被挡的模型：刷新 /models 让它变成灰显
      else if (!(e instanceof DOMException && e.name === 'AbortError')) setError(e instanceof ApiError ? (e.code === 'billing.insufficient' ? tr('{0}（当前额外用量积分 {1}，可在“设置 → 套餐与账单”购买或兑换）', e.message, money(liveBal ?? balance)) : e.message) : tr('无法连接服务器，请检查网络后重试'));
      failure = e instanceof ApiError ? e.message : tr('连接中断，回答可能不完整');
      if (!hasTokens()) stashDraft(profile?.id, text); // 登录过期：界面会回到登录页，重新登录后放回输入框
    } finally {
      if (!ctl.signal.aborted) await drainSmooth(); // 流自然结束：把平滑渲染里还没显示的部分在 1 秒内追平；用户点停止则立刻显示全部
      if (abort.current === ctl) abort.current = null;
      refreshPlan(); // 对话结束后重读窗口用量与额外用量积分
      setSideKey(k => k + 1);
      if (id) await finishSend(id, { text, files: sendFiles, before, prevLeaf: leaf, started: aId !== tmp.assistant, stopped: ctl.signal.aborted, failure, editId: opts.editId, regenerate: opts.parentId !== undefined && !text });
      setBusy(false);
      if (id) {
        if (!temporary) { loadChats().catch(() => {}); loadRecent(); }
      }
    }
  }

  /** 一次发送结束（正常、停止、失败）后，把本地列表换成服务端的结果；服务端没收到这条消息时把内容还给用户。 */
  async function finishSend(id: string, x: { text: string; files: FileRef[]; before: Set<string>; prevLeaf: string | null; started: boolean; stopped: boolean; failure: string; editId?: string; regenerate: boolean }) {
    const current = () => !chatIdRef.current || chatIdRef.current === id;
    const c = current() && hasTokens() ? await api<ChatDetail>(`/chats/${id}`).catch(() => null) : null;
    if (c && current() && isSettled(c.messages, x.before)) return applyChat(id, c);
    if (x.started || (c && hasNew(c.messages, x.before))) {
      // 服务端收到了，只是还没存完（或现在连不上）：先显示已有内容和结束状态，稍后再取最终结果
      if (!current()) return;
      const ended = x.stopped || !!x.failure;
      setMsgs(m => {
        const next = c && hasNew(c.messages, x.before) ? mergeServer(m, c.messages) : m;
        return ended ? endStreaming(next, x.stopped, x.failure) : next;
      });
      if (c && hasNew(c.messages, x.before)) setLeaf(leafOf(c));
      setSettle({ id, before: x.before, stopped: x.stopped, until: Date.now() + (ended ? 60_000 : 15 * 60_000) });
      return;
    }
    // 没发出去：去掉临时消息，把文字和附件放回去
    if (!current()) return;
    setMsgs(dropTemp); setLeaf(x.prevLeaf);
    if (x.regenerate) return;
    if (x.editId) { setEditing({ id: x.editId, text: x.text }); return; }
    if (lastSpecialRef.current) {
      const sm = lastSpecialRef.current;
      lastSpecialRef.current = null;
      setSpecialMode(sm);
      const raw = x.text.startsWith(sm.promptPrefix) ? x.text.slice(sm.promptPrefix.length) : x.text;
      setInput(v => v || raw);
    } else {
      setInput(v => v || x.text);
    }
    setFiles(f => (f.length ? f : x.files));
  }

  async function refreshTitle(id: string) {
    if (!hasTokens()) return;
    const c = await api<ChatDetail>(`/chats/${id}`).catch(() => null);
    if (!c?.title) return;
    if (chatIdRef.current === id) setChatTitle(c.title);
    loadChats().catch(() => {});
  }

  async function approve(callId: string, allow: boolean) {
    if (!chatId) return;
    setMsgs(m => m.map(x => ({ ...x, content: { ...x.content, steps: x.content.steps?.map(st => st.id === callId ? { ...st, confirming: false } : st) } })));
    try { await api(`/chats/${chatId}/approvals`, 'POST', { callId, allow }); } catch (e) { setError(e instanceof ApiError ? e.message : tr('确认失败')); }
  }

  function submit(prefill?: string) {
    const t = (prefill ?? input).trim();
    if (!t && files.length === 0) return;
    const sm = !prefill ? specialMode : null;
    const payload = sm ? (sm.promptPrefix + t) : t;
    lastSpecialRef.current = sm;
    if (sm) setSpecialMode(null);
    setInput(''); send(payload);
  }

  /** 图库“用此提示词再生成”：回到聊天，提示词和参数带进生图模式，由用户确认后交由对话模型生成 */
  function reuseInChat(g: Generation) {
    setImgOptsState(o => { const n = optsFromGeneration(g, o); saveImgOpts(n); return n; });
    setImgMode(true); setInput(g.prompt); setPage('chat'); setError('');
    if (narrow()) setSidebar(false);
  }

  async function attach(list: File[]) {
    if (!list.length) return;
    setUploading(true); setError('');
    try {
      for (const f of list) {
        if (f.size > 20 * 1024 * 1024) { setError(tr('「{0}」超过 20MB，没有上传', f.name)); continue; }
        const fd = new FormData(); fd.append('file', f);
        const d = await apiUpload<{ id: string; name: string; mime: string; note?: string }>('/files', fd);
        let previewUrl: string | undefined;
        let previewText: string | undefined;
        if (f.type.startsWith('image/') && f.type !== 'image/svg+xml') {
          previewUrl = URL.createObjectURL(f);
        } else if ((f.type.startsWith('text/') || /\.(txt|md|markdown|json|csv|yaml|yml|log|py|js|ts|tsx|go|java|kt)$/i.test(f.name)) && f.size <= 512 * 1024) {
          try { previewText = (await f.text()).slice(0, 180).trim(); } catch { /* 忽略不可解码文本 */ }
        }
        setFiles(prev => [...prev, { id: d.id, name: d.name, mime: d.mime, size: f.size, previewUrl, previewText }]);
        if (d.note) setError(tr('模型读不到「{0}」的内容：{1}', d.name, d.note));
      }
    } catch (x) { setError(x instanceof ApiError ? x.message : tr('上传失败')); } finally { setUploading(false); }
  }

  /** Code：上传压缩包作为代码来源（≤20MB）；上传中可取消 */
  async function addArchive(f: File) {
    setError('');
    if (!isArchiveName(f.name)) { setError(tr('请选择 zip、tgz 或 tar.gz 压缩包')); return; }
    if (f.size > ARCHIVE_MAX_MB * 1024 * 1024) { setError(tr('压缩包最大 {0}MB。请删掉 node_modules、构建产物后重新打包，或改用 Git 仓库。', ARCHIVE_MAX_MB)); return; }
    const ctl = new AbortController(); archCtl.current = ctl;
    setArchUp({ name: f.name });
    try {
      const fd = new FormData(); fd.append('file', f);
      const r = await apiRaw('/files', { method: 'POST', body: fd, signal: ctl.signal });
      const d = await r.json().catch(() => ({}));
      if (!r.ok) throw new ApiError(r.status, d.code ?? 'error', d.message ?? tr('上传失败'), d);
      setCodeSource({ kind: 'archive', fileId: d.id, name: d.name ?? f.name });
    } catch (x) {
      if (!(x instanceof DOMException && x.name === 'AbortError')) setError(codeErrorText(x) ?? (x instanceof ApiError ? x.message : tr('上传失败，请检查网络后重试')));
    } finally { setArchUp(null); archCtl.current = null; }
  }

  async function switchVersion(m: Msg) {
    const l = deepestLeaf(msgs, m);
    setLeaf(l);
    if (chatId) api(`/chats/${chatId}`, 'PATCH', { currentLeafId: l }).catch(() => {});
  }

  const newChat = useCallback(() => {
    abort.current?.abort(); setPending(null); chatIdRef.current = null; setChatId(null); setChatTitle(''); setThreadStatus(null); setMsgs([]); setLeaf(null); setError(''); setFiles([]); setPanel(null); setImgMode(false); setTemporary(false);
    setGreetingSeed(s => s + 1);
    setChatPersona({ mode: 'inherit', presetId: '', name: '' });
    setShare({ team: false, mine: true, shared: false }); setKbIds([]);
    // 对话级开关回到“新对话默认值”（设置 → 常规）
    setSearchOverride(null); setSandbox(prefs.get('sandbox') === '1'); setResearch(false);
    setChatProject(null); setChatAssistant(null); setChatCode(null); setCodeSource(null); setDeviceId(''); setSpecialMode(null); lastSpecialRef.current = null; archCtl.current?.abort(); setPage('chat'); setProj(null); setSide(null); setProjSettings(false);
    if (narrow()) setSidebar(false);
  }, []);

  function pickMeta(kind: 'project' | 'assistant', id: string) {
    if (kind === 'project') setProjectId(id); else setAssistantId(id);
    const m = (kind === 'project' ? projects : assistants).find(x => x.id === id);
    // Code 模式选了关联了 Code 环境的项目：直接套用它的环境、仓库和权限
    if (kind === 'project' && mode === 'code' && m?.code) { setCodeSetup(c => ({ ...c, permission: m.code!.permission ?? c.permission })); setCodeSource(m.code.repo ? { kind: 'repo', repo: m.code.repo, branch: m.code.branch ?? '' } : null); }
    if (m?.defaultModel && models.some(x => x.id === m.defaultModel)) setModel(m.defaultModel);
  }

  async function openArtifact(a: ArtifactEntry) {
    await open(a.chatId).catch(() => {});
    setPanel(a.identifier);
    if (narrow()) setSidebar(false);
  }

  async function shareArtifact(identifier: string) {
    const to = await promptDialog({ title: tr('分享给同团队成员'), message: tr('输入对方的账号邮箱，分享后对方可在“产物 → 与您共享”中查看。'), placeholder: 'colleague@company.com', confirmText: tr('分享') });
    if (!to?.trim()) return;
    try { await api(`/artifacts/${chatId}/${encodeURIComponent(identifier)}/share`, 'POST', { email: to.trim() }); showToast(tr('已分享，对方可在“产物 → 与您共享”里看到')); }
    catch (e) { setError(e instanceof ApiError ? e.message : tr('分享失败')); }
  }

  const speechHandleRef = useRef<SpeechHandle | null>(null);
  async function speak(id: string, text: string) {
    if (speechHandleRef.current) {
      speechHandleRef.current.stop();
      speechHandleRef.current = null;
    }
    if (audioRef.current) {
      audioRef.current.audio.pause();
      URL.revokeObjectURL(audioRef.current.url);
      audioRef.current = null;
    }
    if (speakingId === id) { setSpeakingId(''); return; }
    setSpeakingId(id);
    try {
      const handle = await playSpeech(text.slice(0, 4000), {
        voice: prefs.get('voice', 'alloy'),
        onEnd: () => {
          speechHandleRef.current = null;
          setSpeakingId(cur => (cur === id ? '' : cur));
        },
      });
      speechHandleRef.current = handle;
    } catch (e) {
      setSpeakingId('');
      setError(e instanceof ApiError ? e.message : tr('朗读失败'));
    }
  }

  async function copyMsg(id: string, text: string) {
    if (await copyText(text)) { setCopied(id); setTimeout(() => setCopied(c => (c === id ? '' : c)), 1500); }
  }

  async function setApproval(a: 'ask' | 'auto' | 'turbo') {
    try { await api('/me/preferences', 'PUT', { toolApproval: a }); onRefresh(); } catch (e) { setError(e instanceof ApiError ? e.message : tr('设置失败')); }
  }

  async function setSearchPref(m: SearchMode) {
    try { await api('/me/preferences', 'PUT', { searchMode: m }); setSearchOverride(null); onRefresh(); } catch (e) { setError(e instanceof ApiError ? e.message : tr('设置失败')); }
  }

  function setMode(m: Mode) {
    if (m === mode) return;
    prefs.set('mode', m); setModeState(m); newChat();
    if (m === 'code' && (page === 'projects' || page === 'artifacts' || page === 'assistants')) setPage('chat');
  }
  useEffect(() => { loadChats().catch(() => {}); }, [mode, loadChats]);
  // 从项目页直接发起的对话：等界面切到新对话并选中项目后再发送
  useEffect(() => {
    if (pending && page === 'chat' && !chatId && !busy && projectId === pending.pid && model) { const t = pending.text; setPending(null); send(t); }
  }, [pending, page, chatId, busy, projectId, model]); // eslint-disable-line react-hooks/exhaustive-deps
  async function enterProject(id: string) {
    try {
      const d = await api<{ name: string; goal?: string; mainChatId?: string | null; deviceId?: string | null }>(`/projects/${id}`);
      const pr: Proj = { id, name: d.name, goal: d.goal, mainChatId: d.mainChatId ?? null, deviceId: d.deviceId ?? null };
      projRef.current = pr; setProj(pr); setSide(null); setProjSettings(false); setPage('chat'); setTemporary(false);
      if (pr.mainChatId) await open(pr.mainChatId);
      else { abort.current?.abort(); setChatId(null); setChatTitle(''); setMsgs([]); setLeaf(null); setProjectId(id); }
      if (narrow()) setSidebar(false);
    } catch (e) { setError(e instanceof ApiError ? e.message : tr('打不开项目')); }
  }

  async function selectChatDevice(id: string) {
    const prev = deviceId;
    const next = prev === id ? '' : id;
    setDeviceId(next);
    if (!chatId) return;
    try { await api(`/chats/${chatId}`, 'PATCH', { deviceId: next }); }
    catch (e) { setDeviceId(prev); setError(e instanceof ApiError ? e.message : tr('切换远程主机失败')); }
  }

  async function selectProjectDevice(id: string) {
    if (!proj) return;
    const prev = proj.deviceId ?? null;
    const next = prev === id ? null : (id || null);
    setProj(p => (p ? { ...p, deviceId: next } : p));
    try {
      await api(`/projects/${proj.id}`, 'PATCH', { deviceId: next });
      showToast(next ? tr('已绑定项目远程主机') : tr('已取消项目远程主机'));
    } catch (e) {
      setProj(p => (p ? { ...p, deviceId: prev } : p));
      setError(e instanceof ApiError ? e.message : tr('设置项目远程主机失败'));
    }
  }
  /** 切换侧边栏页面。旧页面名兼容：gallery → 产物 → 图片，customize → 个性化市场 → 技能 → 我的 */
  const goPage = (p: Page, section?: ArtifactSection) => {
    if (p === 'gallery') { setArtSection('images'); p = 'artifacts'; }
    else if (p === 'artifacts') setArtSection(section ?? 'artifacts');
    if (p === 'customize') { setMarketNav(m => ({ tab: 'skill', view: 'mine', n: m.n + 1 })); p = 'market'; }
    setPage(p); if (narrow()) setSidebar(false);
  };
  const goMarket = (tab: MarketTab, view?: MarketView, section?: 'memory') => { setMarketNav(m => ({ tab, view, section, n: m.n + 1 })); goPage('market'); };
  /** 打开设置；已移出设置的旧页签跳到新的位置（个性化市场 / 产物），保证“+”菜单、限额提示等旧入口不失效 */
  const openSettings = (tab?: string) => {
    const [base, sub] = (tab ?? '').split(':');
    if (base === 'personalization' && sub === 'market') { setSettings(null); goMarket('persona', 'market'); return; }
    if (base === 'skills') { setSettings(null); goMarket('skill', sub === 'market' ? 'market' : 'mine'); return; }
    if (base === 'connectors') { setSettings(null); goMarket('mcp', sub === 'market' ? 'market' : 'mine'); return; }
    if (base === 'plugins') { setSettings(null); goMarket('mcp', 'plugins'); return; }
    if (base === 'design') { setSettings(null); goPage('artifacts', 'design'); return; }
    if (base === 'gallery' || base === 'images') { setSettings(null); goPage('artifacts', 'images'); return; }
    if (base === 'assistants') { setSettings(null); goPage('assistants'); return; }
    setSettings(s => ({ tab, n: (s?.n ?? 0) + 1 }));
  };
  // 任何地方 openUpgrade()（侧边栏、账户菜单、限额提示、锁定模型、“+”菜单里套餐不含的功能、设置页升级按钮）→ 独立全屏订阅页
  useEffect(() => {
    const on = (e: Event) => {
      // 团队里只有能管理套餐的人可以买；其他人请联系所有者
      if (inTeam) { if (activeOrg!.permissions.includes('billing:manage')) openTeamSettings('billing'); else showToast(tr('团队套餐由所有者管理，请联系所有者。'), 'err'); return; }
      const f = (e as CustomEvent).detail === 'redeem' ? 'redeem' : 'buy';
      setSettings(null);
      setSubPage(s => ({ focus: f, n: (s?.n ?? 0) + 1 }));
      if (narrow()) setSidebar(false);
    };
    window.addEventListener(UPGRADE_EVENT, on);
    return () => window.removeEventListener(UPGRADE_EVENT, on);
  }, [inTeam, activeOrg]);
  // 网址里的页面定位（#gallery、#artifacts/images、#assistants、#market/skill、#settings/billing 等），旧“图库”链接跳到 产物 → 图片
  useEffect(() => {
    const h = decodeURIComponent(location.hash.replace(/^#\/?/, ''));
    if (!h) return;
    const [a, b] = h.split('/');
    const known = ['gallery', 'images', 'artifacts', 'assistants', 'market', 'projects', 'tasks', 'customize', 'settings', 'upgrade'];
    if (!known.includes(a)) return;
    history.replaceState(null, '', location.pathname + location.search);
    if (a === 'gallery' || a === 'images') goPage('artifacts', 'images');
    else if (a === 'artifacts') goPage('artifacts', b === 'images' || b === 'design' ? b : 'artifacts');
    else if (a === 'market') goMarket((['persona', 'assistant', 'skill', 'mcp'].includes(b) ? b : 'persona') as MarketTab);
    else if (a === 'settings') {
      if (b === 'billing:buy' || b === 'billing:redeem') setSubPage(s => ({ focus: b === 'billing:redeem' ? 'redeem' : 'buy', n: (s?.n ?? 0) + 1 }));
      else openSettings(b || undefined);
    }
    else if (a === 'upgrade') setSubPage(s => ({ focus: 'buy', n: (s?.n ?? 0) + 1 }));
    else goPage(a as Page);
  }, []); // eslint-disable-line react-hooks/exhaustive-deps
  const empty = path.length === 0;
  const lastId = path[path.length - 1]?.id;
  const openSidebar = isNarrow && !sidebar ? () => setSidebar(true) : undefined;

  useEffect(() => {
    api<Persona>('/me/personalization').then(r => {
      setAccountPersona(r.persona?.name ?? '');
      setPersGreeting({
        nickname: r.nickname ?? '',
        greetingName: r.greetingName ?? '',
        showGreetingName: r.showGreetingName !== false,
      });
    }).catch(() => {});
  }, [settings]);
  useEffect(() => {
    const onPers = (e: Event) => {
      const d = (e as CustomEvent<Partial<Persona>>).detail;
      if (!d) return;
      if ('persona' in d) setAccountPersona(d.persona?.name ?? '');
      if ('nickname' in d || 'greetingName' in d || 'showGreetingName' in d) {
        setPersGreeting(prev => ({
          nickname: typeof d.nickname === 'string' ? d.nickname : prev.nickname,
          greetingName: typeof d.greetingName === 'string' ? d.greetingName : prev.greetingName,
          showGreetingName: typeof d.showGreetingName === 'boolean' ? d.showGreetingName : prev.showGreetingName,
        }));
      }
    };
    window.addEventListener(PERSONALIZATION_EVENT, onPers);
    return () => window.removeEventListener(PERSONALIZATION_EVENT, onPers);
  }, []);
  async function setSessionPersona(mode: 'inherit' | 'off' | 'preset', ref?: PersonaRef) {
    const prev = chatPersona;
    setChatPersona({ mode, presetId: ref?.id ?? '', name: ref?.name ?? '' });
    if (ref) touchRecentPersona(ref);
    if (!chatId) return;
    try { await api(`/chats/${chatId}`, 'PATCH', { persona: { mode, presetId: ref?.id } }); }
    catch (e) { setChatPersona(prev); setError(e instanceof ApiError ? e.message : tr('切换人格失败')); }
  }

  const plus: PlusData = {
    persona: mode === 'chat' ? { ...chatPersona, accountName: accountPersona, recent: recentPersonas(), favs: favPersonas(), onSet: setSessionPersona, onPick: () => setPickPersona(true) } : undefined,
    skills: skills, onSkill: async (id, v) => { setSkills(list => list.map(s => (s.id === id ? { ...s, enabled: v } : s))); try { await api(`/skills/${id}/enabled`, 'PUT', { enabled: v }); } catch { loadMeta(); } },
    designSystems, designId, onDesign: setDesignId, devices, deviceId: deviceId || proj?.deviceId || '', onDevice: id => { void selectChatDevice(id); },
    memory: memoryOn, onMemory: async v => { setMemoryOn(v); try { await api('/me/preferences', 'PUT', { memory: v }); } catch { setMemoryOn(!v); } },
    temporary: mode === 'chat' && !chatId && !proj ? { on: temporary, onToggle: () => setTemporary(t => !t) } : undefined,
    onOpenSettings: openSettings,
  };

  const composer = (large: boolean, ph?: string) => (
    <Composer large={large} autoFocus={large}
      value={input} onChange={setInput} onSubmit={() => submit()} busy={busy} onStop={() => abort.current?.abort()}
      models={models} lockedModels={lockedModels} model={model} onModel={id => { setModel(id); prefs.set('model', id); }}
      files={files} onRemoveFile={id => setFiles(files.filter(f => f.id !== id))} onAttach={attach} uploading={uploading}
      searchEnabled={searchEnabled} searchMode={searchMode} onSearchMode={m => setSearchOverride(m === searchPref ? null : m)}
      sandboxEnabled={sandboxEnabled} sandbox={sandbox} onSandbox={setSandbox}
      connectors={connectors} mcpIds={mcpIds} onMcp={ids => { setMcpIds(ids); prefs.set('mcp', JSON.stringify(ids)); }}
      placeholder={ph ?? (large ? (mode === 'code' ? tr('描述你想让我完成的编码任务') : tr('有什么可以帮你？')) : tr('回复…'))}
      effort={effort} onEffort={e => { setEffort(e); prefs.set('effort', e); }}
      line={lines[model]} onLine={pickLine}
      researchEnabled={researchEnabled} research={research} onResearch={setResearch}
      onVoice={speechEnabled ? t=>{if(chatIdRef.current===chatId) void send(t,{voice:true});} : undefined} transcribeEnabled={transcribeEnabled} onDictated={t => setInput(v => (v ? v + ' ' : '') + t)} onError={setError}
      approvalAllowed={allowAutoApproval} approval={toolApproval} onApproval={setApproval}
      temporary={temporary && mode === 'chat'}
      specialMode={specialMode} onClearSpecialMode={() => setSpecialMode(null)}
      plus={plus}
      code={mode === 'code' ? {
        started: !!chatId, source: codeSource, uploading: !!archUp, desktop: isDesktopPlatform(),
        onArchive: addArchive, onRepo: (repo, branch) => setCodeSource({ kind: 'repo', repo, branch }), onDir: dir => setCodeSource({ kind: 'dir', dir }),
        onRemove: () => setCodeSource(null),
        permission: chatId && chatCode ? chatCode.permission : codeSetup.permission, onPermission: pm => { const c = { ...codeSetup, permission: pm }; setCodeSetup(c); prefs.set('code', JSON.stringify(c)); },
        engines: availableEngines,
        engine: selectedEngine, onEngine: en => { const c = { ...codeSetup, engine: en }; setCodeSetup(c); prefs.set('code', JSON.stringify(c)); },
        chip: archUp ? <CodeSourceChip uploading name={archUp.name} onRemove={() => archCtl.current?.abort()} />
          : chatId ? (chatCode && (chatCode.archive || chatCode.repo || chatCode.dir) ? <CodeSourceChip name={chatCode.archive ?? (chatCode.repo ? repoShort(chatCode.repo) + (chatCode.branch ? `@${chatCode.branch}` : '') : chatCode.dir ?? '')} source={chatCode.archive ? { kind: 'archive', fileId: '', name: chatCode.archive } : chatCode.repo ? { kind: 'repo', repo: chatCode.repo, branch: chatCode.branch ?? '' } : null} /> : null)
          : codeSource ? <CodeSourceChip source={codeSource} onRemove={() => setCodeSource(null)} /> : null,
      } : undefined}
      imageGen={mode === 'chat' && !temporary ? {
        models: imgModels, currentId: defImage, onPick: pickDefaultImage, note: defImageNote,
        active: imgMode,
        onOpen: () => { setVidMode(false); setImgMode(true); if (defImage && imgModels?.some(m => m.id === defImage && !m.locked)) setImgOptsState(o => ({ ...o, model: defImage })); },
        onClose: () => setImgMode(false),
        optionsTrigger: <ImageOptionsPopover list={imgModels} opts={imgOpts} onChange={setImgOpts} />,
      } : undefined}
      videoGen={mode === 'chat' && !temporary && (vidModels?.length ?? 0) > 0 ? {
        active: vidMode,
        onOpen: () => { setImgMode(false); setVidMode(true); },
        onClose: () => setVidMode(false),
        optionsTrigger: <VideoOptionsPopover list={vidModels} opts={vidOpts} onChange={setVidOpts} />,
      } : undefined}
      below={large && !chatId && !temporary ? (
        <div className="flex items-center gap-1">
          {projects.length > 0 && <MiniPicker icon={<Layers size={15} />} label={tr('项目')} value={projectId} none={tr('不使用项目')} items={projects} onPick={id => pickMeta('project', id)} />}
          {assistants.length > 0 && <MiniPicker icon={<UserRound size={15} />} label={tr('助手')} value={assistantId} none={tr('不使用助手')} items={assistants} onPick={id => pickMeta('assistant', id)} />}
        </div>
      ) : undefined}
    />
  );

  const userName = (email.split('@')[0] || '').trim();
  const starters: [string, string][] = [[tr('接着最近的工作'), tr('请看看这个项目里最近的对话和文件，告诉我上次做到哪里、接下来该做什么。')], [tr('做个计划'), tr('请根据项目目标和资料，为这个项目做一个分步骤的计划，需要并行调研的部分请派出子线程。')]];
  const projEmpty = proj ? (
    <>
      <div className="flex-1 overflow-y-auto">
        <div className="mx-auto px-4 pt-2" style={{ maxWidth: 'var(--lx-chat-max)' }}>
          <div className="flex items-center gap-3 text-[13px] text-[var(--lx-text-3)] my-2"><span className="flex-1 border-t border-dashed border-[var(--lx-border-strong)]" />{tr('今天')}<span className="flex-1 border-t border-dashed border-[var(--lx-border-strong)]" /></div>
          <div className="mt-7 text-[16px] leading-[1.6]">
            <p>{tr('你好，')}{userName}{tr('，')}</p>
            <p>{tr('期待开始「')}{proj.name}{tr('」的工作，下面是几种开始的方式。')}</p>
            {proj.goal && <p className="mt-2 text-[14px] text-[var(--lx-text-3)]">{tr('目标：')}{proj.goal}</p>}
          </div>
          <div className="mt-3 flex flex-wrap gap-2">
            {([[<History size={15} key="h" />, tr('接着最近的工作'), tr('请看看这个项目里最近的对话和文件，告诉我上次做到哪里、接下来该做什么。')],
              [<ListChecks size={15} key="l" />, tr('做个计划'), tr('请根据项目目标和资料，为这个项目做一个分步骤的计划，需要并行调研的部分请派出子线程。')]] as const).map(([icon, label, text]) => (
              <button key={label} type="button" onClick={() => submit(text)} className="inline-flex items-center gap-2 h-9 px-3 rounded-lg bg-[var(--lx-hover)] text-[14px] hover:bg-[var(--lx-selected)] transition-[background-color,transform] duration-150 ease-[var(--lx-ease-out)] active:scale-[0.97]">{icon}{label}</button>
            ))}
            <button type="button" onClick={() => openSettings('connectors')} className="inline-flex items-center gap-2 h-9 px-3 rounded-lg bg-[var(--lx-hover)] text-[14px] hover:bg-[var(--lx-selected)] transition-[background-color,transform] duration-150 ease-[var(--lx-ease-out)] active:scale-[0.97]"><Blocks size={15} />{tr('连接工具')}</button>
          </div>
          {inTeam && <div className="mt-6"><TeamChats projectId={proj.id} onOpen={id => { open(id).catch(() => {}); }} /></div>}
          {errEl('mt-4')}
        </div>
      </div>
      <div className="shrink-0 px-4 pb-2 pt-1 flex justify-center"><div className="w-full" style={{ maxWidth: 'var(--lx-chat-max)' }}>{composer(false, tr('向助手提问或开始一项任务…'))}</div></div>
    </>
  ) : null;

  const greetingText = useMemo(() => {
    const next = pickGreeting({
      mode,
      temporary,
      greetingName: persGreeting.greetingName,
      nickname: persGreeting.nickname,
      showGreetingName: persGreeting.showGreetingName,
      displayName: profile?.displayName ?? displayName,
      email,
      avoid: lastGreetingRef.current,
    });
    lastGreetingRef.current = next;
    return next;
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [greetingSeed, mode, temporary, persGreeting.greetingName, persGreeting.nickname, persGreeting.showGreetingName, profile?.displayName, displayName, email]);

  const chatBody = empty && proj ? projEmpty : empty ? (
    <div className="h-full overflow-y-auto">
      <div className="min-h-full flex flex-col items-center px-4">
        {isFreePlan(planInfo) && !inTeam && !temporary && (
          <div className="pt-3 pb-1">
            <button
              type="button"
              onClick={() => openUpgrade('buy')}
              className="inline-flex items-center gap-1.5 h-7 px-3 rounded-full text-[12px] bg-[var(--lx-card)] border border-[var(--lx-border)] text-[var(--lx-text-2)] hover:border-[var(--lx-border-strong)] hover:text-[var(--lx-text)] transition-[border-color,color,transform] duration-150 ease-[var(--lx-ease-out)] active:scale-[0.97]"
            >
              <span>{tr('Free 套餐')}</span>
              <span className="text-[var(--lx-text-3)]">·</span>
              <span className="font-medium text-[var(--lx-link)]">{tr('升级')}</span>
            </button>
          </div>
        )}
        <div className="flex-[4.5] min-h-[8vh]" />
        <div className={cx('flex flex-col items-center text-center max-w-[min(640px,92vw)]', temporary ? 'mb-6' : 'mb-6')}>
          <AnimatePresence initial={false}>
            {temporary && (
              <motion.div
                key="temp-emblem"
                initial={reduced ? { opacity: 0 } : { opacity: 0, scale: 0.9, y: 4 }}
                animate={reduced ? { opacity: 1 } : { opacity: 1, scale: 1, y: 0 }}
                exit={reduced ? { opacity: 0 } : { opacity: 0, scale: 0.92, y: -2 }}
                transition={{ duration: reduced ? 0.1 : 0.2, ease: EASE_OUT }}
                className="mb-3 text-[var(--lx-text)]"
              >
                <IncognitoIcon size={44} strokeWidth={1.6} />
              </motion.div>
            )}
          </AnimatePresence>
          <motion.h1
            key={`${temporary ? 'temp' : mode}:${greetingText}`}
            initial={reduced ? { opacity: 0 } : { opacity: 0, y: 4 }}
            animate={{ opacity: 1, y: 0 }}
            transition={{ duration: reduced ? 0.1 : 0.2, ease: EASE_OUT }}
            className="lx-greeting inline-flex items-center justify-center gap-3 text-[32px] max-sm:text-[24px] leading-tight text-center text-balance"
          >
            {!temporary && <ClaudeSpark size={30} className="max-sm:w-6 max-sm:h-6" />}
            <span>{greetingText}</span>
          </motion.h1>
          <AnimatePresence initial={false}>
            {temporary && (
              <motion.p
                key="temp-sub"
                initial={{ opacity: 0, y: reduced ? 0 : 4 }}
                animate={{ opacity: 1, y: 0 }}
                exit={{ opacity: 0 }}
                transition={{ duration: reduced ? 0.1 : 0.18, ease: EASE_OUT }}
                className="mt-2 text-[14px] text-[var(--lx-text-2)]"
              >{tr('不保存历史，也不读写记忆')}</motion.p>
            )}
          </AnimatePresence>
        </div>
        <div className="w-full" style={{ maxWidth: 'var(--lx-composer-max)' }}>
          {composer(true)}
          {mode === 'code' && !temporary && (
            <>
              <div className="mt-3 flex flex-wrap justify-center gap-2">
                {([
                  { label: tr('Code · 写脚本'), title: tr('写脚本'), prefix: tr('写一个脚本，自动完成以下任务：\n'), ph: tr('描述要自动化的任务、输入输出或语言偏好…') },
                  { label: tr('Code · 修 Bug'), title: tr('修 Bug'), prefix: tr('帮我定位并修复以下代码的 bug：\n'), ph: tr('粘贴报错信息或描述异常现象…') },
                  { label: tr('Code · 做原型'), title: tr('做原型'), prefix: tr('做一个简洁、可交互的网页原型：\n'), ph: tr('描述页面功能、布局与视觉风格…') },
                  { label: tr('Code · 读代码'), title: tr('读代码'), prefix: tr('解释以下逻辑并给出重构改进建议：\n'), ph: tr('粘贴代码或说明要分析的文件路径…') },
                ]).map(item => (
                  <button
                    key={item.title}
                    type="button"
                    onClick={() => setSpecialMode({ kind: 'code', label: item.label, promptPrefix: item.prefix, placeholder: item.ph })}
                    className="inline-flex items-center h-8 px-3 rounded-full text-[13px] border border-[var(--lx-border)] bg-[var(--lx-surface)] text-[var(--lx-text-2)] hover:text-[var(--lx-text)] hover:border-[var(--lx-border-strong)] hover:bg-[var(--lx-hover)] transition-[background-color,border-color,color,transform] duration-150 active:scale-[0.97]"
                  >
                    {item.title}
                  </button>
                ))}
              </div>
              <p className="mt-3 px-3 text-[13px] text-[var(--lx-text-3)] text-center">{tr('在云端沙箱里写代码、运行并迭代。要用已有代码，点输入栏的 + 选“添加代码”。')}</p>
            </>
          )}
          {errEl('mt-3')}
        </div>
        <div className="flex-[3] min-h-10" />
        {mode === 'chat' && !temporary && recent.length > 0 && (
          <section className="w-full mt-auto pb-8" style={{ maxWidth: 'var(--lx-composer-max)' }} aria-label={tr('最近的产物')}>
            <div className="flex items-center justify-between px-1 mb-3 text-[14px] text-[var(--lx-text-2)]">
              <span>{tr('最近的产物')}</span>
              <button type="button" className="hover:text-[var(--lx-text)]" onClick={() => goPage('artifacts')}>{tr('查看全部')}</button>
            </div>
            <div className="grid grid-cols-3 max-sm:grid-cols-2 gap-3.5">{recent.map(a => <ArtifactCard key={a.chatId + a.identifier} a={a} onOpen={openArtifact} />)}</div>
          </section>
        )}
        {(temporary || recent.length === 0) && <div className="flex-[4] min-h-10" />}
      </div>
    </div>
  ) : (
    <>
      <div ref={scrollRef} className="flex-1 min-h-0 overflow-y-auto lx-scroll">
        <div ref={contentRef} className="mx-auto px-4 pt-4 pb-10 flex flex-col gap-8" style={{ maxWidth: 'var(--lx-chat-max)' }}>
          {path.map(m => {
            const sibs = siblings(msgs, m);
            const idx = sibs.findIndex(s => s.id === m.id);
            const switcher = sibs.length > 1 && !busy && (
              <span className="inline-flex items-center text-xs text-[var(--lx-text-2)]">
                <IconButton label={tr('上一个版本')} className="!h-7 !w-7" disabled={idx === 0} onClick={() => switchVersion(sibs[idx - 1])}><ChevronLeft size={15} /></IconButton>
                {idx + 1}/{sibs.length}
                <IconButton label={tr('下一个版本')} className="!h-7 !w-7" disabled={idx === sibs.length - 1} onClick={() => switchVersion(sibs[idx + 1])}><ChevronRight size={15} /></IconButton>
              </span>
            );
            if (m.role === 'user') {
              return (
                <div key={m.id} className="self-end max-w-[85%] flex flex-col items-end gap-1 group">
                  {share.shared && m.author && <span className="text-[12px] text-[var(--lx-text-3)] px-1">{m.author}</span>}
                  {m.content.files && m.content.files.length > 0 && (
                    <div className="flex flex-wrap gap-2 justify-end">
                      {m.content.files.map(f => isVideoFile(f) && !m.id.startsWith('tmp') ? <VideoAttachment key={f.id} file={f} /> : <AttachmentCard key={f.id} f={f} compact />)}
                    </div>
                  )}
                  {editing?.id === m.id ? (
                    <div className="w-[min(560px,80vw)] flex flex-col gap-2 p-3 rounded-xl border border-[var(--lx-border-strong)] bg-[var(--lx-surface)]">
                      <textarea className="w-full bg-transparent outline-none resize-none text-[16px]" rows={3} value={editing.text} onChange={e => setEditing({ id: m.id, text: e.target.value })} autoFocus />
                      <div className="flex gap-2 justify-end">
                        <Button size="sm" onClick={() => setEditing(null)}>{tr('取消')}</Button>
                        <Button size="sm" variant="primary" onClick={() => { const t = editing.text.trim(); setEditing(null); if (t) send(t, { ...(m.parentId ? { parentId: m.parentId } : { root: true }), editId: m.id }); }}>{tr('保存并重新生成')}</Button>
                      </div>
                    </div>
                  ) : m.content.text && (
                    <div className="px-4 py-2.5 whitespace-pre-wrap break-words rounded-xl bg-[var(--lx-bubble)] text-[16px] leading-[1.55]">{m.content.text}</div>
                  )}
                  <div className={cx('flex items-center h-8 gap-0.5', !switcher && 'lx-hover-reveal')}>
                    {switcher}
                    {!busy && editing?.id !== m.id && m.content.text && !m.id.startsWith('gen-') && <>
                      <IconButton label={copied === m.id ? tr('已复制') : tr('复制')} className="!h-7 !w-7" onClick={() => copyMsg(m.id, m.content.text)}>{copied === m.id ? <Check size={15} /> : <Copy size={15} />}</IconButton>
                      {share.mine && <IconButton label={tr('编辑')} className="!h-7 !w-7" onClick={() => setEditing({ id: m.id, text: m.content.text })}><Pencil size={15} /></IconButton>}
                    </>}
                  </div>
                </div>
              );
            }
            const parent = msgs.find(x => x.id === m.parentId);
            const showActions = !busy && m.status !== 'streaming';
            return (
              <div key={m.id} className="group flex flex-col gap-1">
                <ErrorBoundary fallback={<div className="text-sm text-[var(--lx-danger)]" role="alert">{tr('这条消息无法显示')}</div>}>
                <MessageBody m={m} live={busy || threadStatus === 'running'} activeArtifact={panel ?? undefined} onOpenArtifact={a => { setSide(null); setPanel(a.identifier); }} onOpenThread={tid => { open(tid).catch(e => setError(e instanceof ApiError ? e.message : tr('打不开子线程'))); }} onApprove={approve} onReuseImage={reuseInChat} />
                </ErrorBoundary>
                {/* 所有模型都失败、没有内容时，不能说是谁回答的 */}
                {m.content.routed && !(m.status === 'error' && !m.content.text) && <RoutedCaption r={m.content.routed} name={models.find(x => x.hybrid)?.displayName} />}
                {m.status === 'error' && <div className="text-sm text-[var(--lx-danger)]">{tr('生成失败：')}{m.content.error}</div>}
                {m.status === 'stopped' && <div className="text-xs text-[var(--lx-text-3)]">{tr('已停止生成')}</div>}
                {m.status === 'done' && m.content.truncated && (
                  <div className="text-xs text-[var(--lx-text-3)] flex items-center gap-1.5">{tr('回答因长度被截断')}{showActions && m.id === lastId && <>· <button type="button" className="text-[var(--lx-accent)] hover:underline" onClick={() => send(tr('请接着上面的内容继续'))}>{tr('继续生成')}</button></>}
                  </div>
                )}
                {showActions && (
                  <div className={cx('flex items-center h-8 gap-0.5 -ml-2', m.id !== lastId && !switcher && 'lx-hover-reveal')}>
                    <IconButton label={copied === m.id ? tr('已复制') : tr('复制')} className="!h-7 !w-7" onClick={() => copyMsg(m.id, m.content.text)}>{copied === m.id ? <Check size={15} className="text-[var(--lx-success)]" /> : <Copy size={15} />}</IconButton>
                    {speechEnabled && can('speech') && m.content.text && (
                      <IconButton label={speakingId === m.id ? tr('停止朗读') : tr('朗读')} className={cx('!h-7 !w-7', speakingId === m.id && '!text-[var(--lx-accent)] bg-[var(--lx-hover)]')} onClick={() => speak(m.id, m.content.text)}>
                        {speakingId === m.id ? <Square size={12} fill="currentColor" /> : <Volume2 size={15} />}
                      </IconButton>
                    )}
                    {parent && !m.id.startsWith('gen-') && <IconButton label={tr('重新生成')} className="!h-7 !w-7" onClick={() => send('', { parentId: parent.id })}><RotateCcw size={15} /></IconButton>}
                    {switcher}
                  </div>
                )}
              </div>
            );
          })}
          {!shownInMessage && errEl('mt-2')}
        </div>
      </div>
      <div className="shrink-0 px-4 pb-2 pt-1 flex justify-center relative lx-safe-bottom">
        <AnimatePresence>
          {away && (
            <motion.button
              type="button"
              key="jump-bottom"
              onClick={stickNow}
              aria-label={busy ? tr('回到底部，查看新内容') : tr('回到底部')}
              initial={reduced ? { opacity: 0 } : { opacity: 0, y: 8, scale: 0.94 }}
              animate={reduced ? { opacity: 1 } : { opacity: 1, y: 0, scale: 1 }}
              exit={reduced ? { opacity: 0 } : { opacity: 0, y: 6, scale: 0.94 }}
              transition={{ duration: reduced ? 0.1 : 0.16, ease: EASE_OUT }}
              className={cx(
                'lx-nosel absolute -top-11 z-10 inline-flex items-center justify-center gap-1.5 h-9 rounded-full text-[13.5px] shadow-[0_6px_20px_rgba(0,0,0,0.12)] border border-[var(--lx-border-strong)] bg-[var(--lx-surface)] text-[var(--lx-text)] hover:bg-[var(--lx-hover)] transition-[background-color,transform] duration-150 ease-[var(--lx-ease-out)] active:scale-[0.94]',
                busy ? 'px-3.5' : 'w-9',
              )}
            >
              <ArrowDown size={15} />{busy && tr('有新内容')}
            </motion.button>
          )}
        </AnimatePresence>
        <div className="w-full" style={{ maxWidth: 'var(--lx-chat-max)' }}>{composer(false)}</div>
      </div>
    </>
  );

  const changeKbs = (ids: string[]) => {
    const prev = kbIds;
    setKbIds(ids);
    if (chatId) api(`/chats/${chatId}`, 'PATCH', { kbIds: ids }).catch(e => { setKbIds(prev); setError(e instanceof ApiError ? e.message : tr('设置知识库失败')); });
  };
  const toggleShare = async () => {
    const next = !share.shared;
    if (next && !(await confirmDialog(tr('设为团队可见后，团队成员可以查看整段对话（包括此前的内容和附件）并接着发言。继续吗？')))) return;
    try { await api(`/chats/${chatId}`, 'PATCH', { teamShared: next }); setShare(s => ({ ...s, shared: next })); }
    catch (e) { setError(e instanceof ApiError ? e.message : tr('设置失败')); }
  };
  const teamBar = inTeam && mode === 'chat' && !temporary && (
    <div className="flex items-center gap-1 shrink-0">
      {share.mine && <KBPicker list={kbList} value={kbIds} onChange={changeKbs} />}
      {chatId && share.team && share.mine && chatId !== proj?.mainChatId && (
        <button type="button" aria-pressed={share.shared} onClick={toggleShare} title={share.shared ? tr('团队成员可见，点击收回') : tr('仅自己可见，点击共享给团队')}
          className={cx('inline-flex items-center gap-1.5 h-8 px-2.5 rounded-lg text-[13.5px] hover:bg-[var(--lx-hover)]', share.shared ? 'text-[var(--lx-accent)]' : 'text-[var(--lx-text-2)]')}>
          <Users size={15} />{share.shared ? tr('团队可见') : tr('仅自己')}
        </button>
      )}
      {chatId && share.shared && <IconButton label={tr('刷新对话')} disabled={busy} onClick={() => open(chatId).catch(() => {})}><RotateCcw size={16} /></IconButton>}
    </div>
  );

  const chatMenu = chatId && !share.mine ? <span className="inline-block max-w-full truncate px-2.5 text-[15px]">{chatTitle || tr('团队对话')}<span className="ml-2 text-[13px] text-[var(--lx-text-3)]">{tr('同事的对话')}</span></span> : chatId && (
    <Popover width="w-44" trigger={({ open, toggle }) => (
      <button type="button" aria-expanded={open} aria-label={tr('对话菜单')} onClick={toggle} className={cx('inline-flex items-center gap-1.5 h-9 px-2.5 rounded-lg text-[15px] max-w-full hover:bg-[var(--lx-hover)] transition-[background-color,transform] duration-150 ease-[var(--lx-ease-out)] active:scale-[0.98]', open && 'bg-[var(--lx-hover)]')}>
        <span className="truncate">{chatTitle || tr('新对话')}</span><ChevronDown size={15} className={cx('shrink-0 text-[var(--lx-text-2)] transition-transform duration-150 ease-[var(--lx-ease-out)]', open && 'rotate-180')} />
      </button>
    )}>
      {close => (
        <div role="menu">
          {!temporary && !empty && <MenuItem icon={<ScrollText size={16} />} title={tr('对话概要')} onClick={() => { close(); setSummaryOpen(true); }} />}
          {!temporary && !empty && <MenuItem icon={<Share2 size={16} />} title={tr('分享对话')} onClick={() => { close(); setShareOpen(true); }} />}
          <MenuItem icon={chatPinned ? <PinOff size={16} /> : <Pin size={16} />} title={chatPinned ? tr('取消置顶') : tr('置顶')} onClick={async () => { close(); await api(`/chats/${chatId}`, 'PATCH', { pinned: !chatPinned }); setChatPinned(!chatPinned); loadChats(); }} />
          <MenuItem icon={<Pencil size={16} />} title={tr('重命名')} onClick={async () => { close(); const t = await promptDialog({ title: tr('重命名对话'), defaultValue: chatTitle, confirmText: tr('保存') }); if (t?.trim()) { await api(`/chats/${chatId}`, 'PATCH', { title: t.trim() }); setChatTitle(t.trim()); loadChats(); } }} />
          <MenuItem icon={<Trash2 size={16} />} title={tr('删除')} danger onClick={async () => { close(); if (!(await confirmDialog({ title: tr('删除对话'), message: tr('删除后无法恢复该对话的历史消息，确定删除吗？'), confirmText: tr('删除'), danger: true }))) return; await api(`/chats/${chatId}`, 'DELETE'); newChat(); loadChats(); }} />
        </div>
      )}
    </Popover>
  );

  const sidebarNode = (
    <Sidebar
      brand={brand} logoUrl={logoUrl} email={email} balance={liveBal ?? balance} plan={plan} mode={mode} onMode={setMode} pinnedProjects={projects.filter(x => x.pinned)} activeProjectId={proj?.id ?? null} onProject={enterProject}
      page={page} onPage={goPage} onSearch={() => setSearchOpen(true)}
      chats={chats} activeId={chatId} orgs={orgs} onSwitchOrg={onSwitchOrg}
      onOpen={id => { open(id); if (isNarrow) setSidebar(false); }} onNew={newChat}
      onPin={async c => { await api(`/chats/${c.id}`, 'PATCH', { pinned: !c.pinned }); loadChats(); }}
      onRename={async c => { const t = await promptDialog({ title: tr('重命名对话'), defaultValue: c.title, confirmText: tr('保存') }); if (t?.trim()) { await api(`/chats/${c.id}`, 'PATCH', { title: t.trim() }); loadChats(); if (c.id === chatId) setChatTitle(t.trim()); } }}
      onDelete={async c => { if (!(await confirmDialog({ title: tr('删除对话'), message: tr('确定删除「{0}」吗？删除后无法恢复。', c.title || tr('新对话')), confirmText: tr('删除'), danger: true }))) return; await api(`/chats/${c.id}`, 'DELETE'); if (c.id === chatId) newChat(); loadChats(); }}
      canConsole={canConsole} canCreateOrg={canCreateOrg}
      onSettings={openSettings} onAccount={() => openSettings('profile')} onConsole={onConsole} onImport={() => setImportOpen(true)} onLogout={onLogout}
      theme={theme} onTheme={onTheme} onClose={() => toggleDesktopSidebar(false)}
      collapsed={!isNarrow && !sidebar} onExpand={() => toggleDesktopSidebar(true)}
    />
  );

  return (
    <div className="h-full flex bg-[var(--lx-bg)] relative overflow-hidden">
      {!isNarrow && <div className="h-full shrink-0">{sidebarNode}</div>}
      <AnimatePresence>
        {isNarrow && sidebar && (
          <motion.div
            key="mobile-sidebar-backdrop"
            initial={{ opacity: 0 }}
            animate={{ opacity: 1 }}
            exit={{ opacity: 0 }}
            transition={{ duration: reduced ? 0.12 : 0.22, ease: EASE_OUT }}
            className="fixed inset-0 z-20 bg-black/40"
            onPointerDown={() => setSidebar(false)}
            aria-hidden
          />
        )}
      </AnimatePresence>
      <AnimatePresence>
        {isNarrow && sidebar && (
          <motion.div
            key="mobile-sidebar-drawer"
            initial={reduced ? { opacity: 0 } : { x: '-100%' }}
            animate={reduced ? { opacity: 1 } : { x: 0 }}
            exit={reduced ? { opacity: 0 } : { x: '-100%' }}
            drag={reduced ? false : 'x'}
            dragConstraints={{ left: -320, right: 0 }}
            dragElastic={{ left: 0.05, right: 0.12 }}
            onDragEnd={(_, info) => { if (info.offset.x < -80 || info.velocity.x < -400) setSidebar(false); }}
            transition={{ duration: reduced ? 0.12 : 0.3, ease: EASE_DRAWER }}
            className="fixed inset-y-0 left-0 z-30 h-full touch-pan-y shadow-[0_12px_40px_rgba(0,0,0,0.25)]"
          >
            {sidebarNode}
          </motion.div>
        )}
      </AnimatePresence>

      <main className="flex-1 min-w-0 flex flex-col relative">
        {activeOrg?.type === 'team' && activeOrg.announcement && !annDismissed && (
          <div className="px-4 py-2 bg-[var(--lx-card)] border-b border-[var(--lx-border)] text-xs text-[var(--lx-text)] flex items-center gap-2 shrink-0">
            <span className="px-1.5 py-0.5 rounded bg-[color-mix(in_srgb,var(--lx-accent)_14%,transparent)] text-[var(--lx-accent)] font-medium shrink-0">{activeOrg.name}{tr(' 公告')}</span>
            <span className="flex-1 min-w-0 truncate" title={activeOrg.announcement}>{activeOrg.announcement}</span>
            <button type="button" onClick={() => { if (annKey) sessionStorage.setItem(annKey, '1'); setAnnDismissed(true); }} className="p-0.5 rounded hover:bg-[var(--lx-hover)] text-[var(--lx-text-3)]" aria-label={tr('关闭公告')}><X size={14} /></button>
          </div>
        )}
        {page === 'chat' && (
          <AnnouncementHost
            onSelectModel={slug => {
              if (models.some(m => m.id === slug)) {
                setModel(slug);
                showToast(tr('已切换至 {0}', models.find(m => m.id === slug)?.displayName ?? slug));
              } else {
                showToast(tr('当前账号暂不可用该模型'), 'err');
              }
            }}
            onOpenSettings={tab => openSettings(tab)}
          />
        )}
        {page === 'chat' && proj && (
          <header className="flex items-center gap-1 px-3 h-[52px] shrink-0 lx-safe-top">
            {isNarrow && !sidebar && <IconButton label={tr('展开侧边栏')} onClick={() => setSidebar(true)}><PanelLeft size={18} /></IconButton>}
            {proj.mainChatId && chatId && chatId !== proj.mainChatId && (
              <button type="button" onClick={() => open(proj.mainChatId!)} className="inline-flex shrink-0 whitespace-nowrap items-center gap-1 h-8 px-2 rounded-lg text-[14px] text-[var(--lx-text-2)] hover:bg-[var(--lx-hover)]"><ChevronLeft size={15} />{tr('总对话')}</button>
            )}
            <Popover width="w-52" trigger={({ open: o, toggle }) => (
              <button type="button" aria-expanded={o} onClick={toggle} className={cx('inline-flex items-center gap-2 h-9 px-2.5 rounded-lg text-[15px] max-w-[min(22rem,32vw)] hover:bg-[var(--lx-hover)]', o && 'bg-[var(--lx-hover)]')}>
                <Layers size={17} className="text-[var(--lx-text-2)] shrink-0" /><span className="truncate">{proj.name}</span><ChevronDown size={14} className={cx('shrink-0 text-[var(--lx-text-2)] transition-transform duration-150 ease-[var(--lx-ease-out)]', o && 'rotate-180')} />
              </button>
            )}>
              {close => (
                <div role="menu">
                  <MenuItem title={projects.find(x => x.id === proj.id)?.pinned ? tr('取消置顶项目') : tr('置顶项目')} onClick={async () => { close(); const cur = !!projects.find(x => x.id === proj.id)?.pinned; try { await api(`/projects/${proj.id}`, 'PATCH', { pinned: !cur }); loadMeta(); } catch { /* 忽略 */ } }} />
                  <MenuItem title={tr('项目设置')} onClick={() => { close(); setProjSettings(true); }} />
                  <MenuItem title={tr('所有项目')} onClick={() => { close(); setProj(null); setSide(null); goPage('projects'); }} />
                </div>
              )}
            </Popover>
            {chatId && proj.mainChatId && chatId !== proj.mainChatId && <span className="min-w-0 truncate text-[14px] text-[var(--lx-text-2)] px-1">{chatTitle || tr('子线程')}</span>}
            <span className="flex-1" />
            {teamBar}
            {proj.mainChatId && <>
            {devices.length > 0 && (
              <Popover align="right" width="w-60" trigger={({ open: o, toggle }) => {
                const curDev = devices.find(d => d.id === proj.deviceId);
                return (
                  <button type="button" aria-expanded={o} onClick={toggle} title={tr('项目远程主机（总对话与子线程默认继承）')}
                    className={cx('inline-flex items-center gap-1.5 h-8 px-2.5 rounded-lg text-[13px] transition-colors', curDev ? 'bg-[color-mix(in_srgb,var(--lx-accent)_12%,transparent)] text-[var(--lx-accent)]' : 'text-[var(--lx-text-2)] hover:bg-[var(--lx-hover)]')}>
                    <Laptop size={15} /><span className="max-w-[110px] truncate max-sm:hidden">{curDev ? curDev.name : tr('远程主机')}</span>
                  </button>
                );
              }}>
                {close => (
                  <div role="menu" aria-label={tr('项目远程主机')}>
                    <div className="px-2.5 py-1.5 text-[11px] text-[var(--lx-text-3)]">{tr('项目内总对话与子线程默认使用')}</div>
                    <MenuItem title={tr('不使用远程主机')} right={!proj.deviceId ? <Check size={15} /> : undefined} onClick={() => { close(); void selectProjectDevice(''); }} />
                    {devices.map(d => (
                      <MenuItem key={d.id} title={d.name}
                        hint={d.online === false ? tr('离线') : d.selectable === false ? tr('在线 · 未开远程') : tr('在线 · 可远程')}
                        right={proj.deviceId === d.id ? <Check size={15} /> : undefined}
                        onClick={() => { close(); void selectProjectDevice(d.id); }} />
                    ))}
                  </div>
                )}
              </Popover>
            )}
            <IconButton label={tr('子线程')} aria-pressed={side === 'threads'} onClick={() => { setPanel(null); setSide(side === 'threads' ? null : 'threads'); }} className={side === 'threads' ? 'bg-[var(--lx-hover)]' : ''}><ListTree size={18} /></IconButton>
            <IconButton label={tr('文件库')} aria-pressed={side === 'library'} onClick={() => { setPanel(null); setSide(side === 'library' ? null : 'library'); }} className={side === 'library' ? 'bg-[var(--lx-hover)]' : ''}><FolderOpen size={18} /></IconButton></>}
            <Popover align="right" width="w-44" trigger={({ open: o, toggle }) => <IconButton label={tr('更多')} aria-expanded={o} onClick={toggle}><Ellipsis size={18} /></IconButton>}>
              {close => (
                <div role="menu">
                  {chatId && !empty && <MenuItem icon={<ScrollText size={16} />} title={tr('对话概要')} onClick={() => { close(); setSummaryOpen(true); }} />}
                  {chatId && !empty && <MenuItem icon={<Share2 size={16} />} title={tr('分享对话')} onClick={() => { close(); setShareOpen(true); }} />}
                  <MenuItem title={tr('项目设置')} onClick={() => { close(); setProjSettings(true); }} />
                  {chatId && chatId !== proj.mainChatId && <MenuItem title={chatPinned ? tr('取消置顶') : tr('置顶')} onClick={async () => { close(); await api(`/chats/${chatId}`, 'PATCH', { pinned: !chatPinned }); setChatPinned(!chatPinned); }} />}
                </div>
              )}
            </Popover>
          </header>
        )}
        {page === 'chat' && !proj && (
          <header className="flex items-center gap-1 px-3 h-[52px] shrink-0 lx-safe-top">
            {isNarrow && !sidebar && <>
              <IconButton label={tr('展开侧边栏')} onClick={() => setSidebar(true)}><PanelLeft size={18} /></IconButton>
              <IconButton label={tr('新对话')} onClick={newChat}><SquarePen size={18} /></IconButton>
            </>}
            <div className="min-w-0 flex-1 px-1">
              {!empty && (temporary ? (
                <span className="inline-flex items-center gap-1.5 h-8 px-2.5 rounded-lg text-[14px] text-[var(--lx-text)] select-none">
                  <IncognitoIcon size={16} className="text-[var(--lx-accent)] shrink-0" />
                  <span className="font-medium">{tr('临时对话')}</span>
                  <span className="text-[12px] text-[var(--lx-text-3)] max-sm:hidden">{tr('· 不保存历史')}</span>
                </span>
              ) : chatMenu)}
            </div>
            {isFreePlan(planInfo) && !inTeam && !deviceId && <UpgradeButton variant="quiet" className="shrink-0 rounded-full" />}
            {deviceId && (() => {
              const curDev = devices.find(d => d.id === deviceId);
              return (
                <button type="button" onClick={() => void selectChatDevice(deviceId)} title={tr('当前对话已绑定远程主机，点击取消绑定')}
                  className="inline-flex items-center gap-1.5 h-8 px-2.5 rounded-lg text-[12.5px] bg-[color-mix(in_srgb,var(--lx-accent)_12%,transparent)] text-[var(--lx-accent)] hover:bg-[color-mix(in_srgb,var(--lx-accent)_18%,transparent)] transition-colors">
                  <Laptop size={14} /><span className="max-w-[120px] truncate">{curDev?.name ?? tr('远程主机')}</span><X size={12} />
                </button>
              );
            })()}
            {chatId && chatCode?.environment === 'cloud' && <CodeGit chatId={chatId} />}
            {teamBar}
            {!empty && !temporary && chatId && share.mine && (
              <div className="inline-flex items-center gap-0.5">
                <IconButton label={tr('对话概要')} onClick={() => setSummaryOpen(true)}><ScrollText size={17} /></IconButton>
                <IconButton label={tr('分享对话')} onClick={() => setShareOpen(true)}><Share2 size={17} /></IconButton>
              </div>
            )}
            {empty ? (
              <IconButton
                label={temporary ? tr('关闭临时对话') : tr('开启临时对话（不保存历史、不读写记忆）')}
                aria-pressed={temporary}
                onClick={() => {
                  if (!temporary && mode === 'code') setMode('chat');
                  setTemporary(t => !t);
                }}
                className={temporary ? '!text-[var(--lx-accent)] bg-[color-mix(in_srgb,var(--lx-accent)_12%,transparent)] hover:bg-[color-mix(in_srgb,var(--lx-accent)_18%,transparent)]' : ''}
              >
                <IncognitoIcon size={19} />
              </IconButton>
            ) : temporary ? (
              <IconButton label={tr('结束临时对话并新建')} onClick={newChat}><SquarePen size={18} /></IconButton>
            ) : null}
          </header>
        )}
        <AnimatePresence>
          {projSettings && proj && (
            <motion.div
              key="proj-settings"
              initial={reduced ? { opacity: 0 } : { opacity: 0, x: 14 }}
              animate={{ opacity: 1, x: 0 }}
              exit={reduced ? { opacity: 0 } : { opacity: 0, x: 14 }}
              transition={{ duration: reduced ? 0.1 : 0.2, ease: EASE_OUT }}
              className="absolute inset-0 z-20 bg-[var(--lx-bg)]"
            >
              <ProjectPage id={proj.id} assistants={assistants} models={models.filter(x => !x.hybrid)} onBack={() => { setProjSettings(false); api<{ name: string; goal?: string; deviceId?: string | null }>(`/projects/${proj.id}`).then(d => setProj(p => (p ? { ...p, name: d.name, goal: d.goal, deviceId: d.deviceId ?? null } : p))).catch(() => {}); }}
                onOpenChat={id => { setProjSettings(false); open(id); }} onStartChat={(pid, text, assistant) => {
                  newChat(); projRef.current = proj; setProj(proj);
                  pickMeta('project', pid); pickMeta('assistant', assistant);
                  if (busy || !model) setInput(text); else setPending({pid, text});
                }} onChanged={loadMeta} />
            </motion.div>
          )}
        </AnimatePresence>
        <AnimatePresence>
          {nudge && (
            <motion.div
              key="nudge"
              role="status"
              initial={reduced ? { opacity: 0 } : { opacity: 0, y: -10, scale: 0.97 }}
              animate={reduced ? { opacity: 1 } : { opacity: 1, y: 0, scale: 1 }}
              exit={reduced ? { opacity: 0 } : { opacity: 0, y: -8, scale: 0.97 }}
              transition={{ duration: reduced ? 0.1 : 0.18, ease: EASE_OUT }}
              className="absolute top-3 left-1/2 -translate-x-1/2 z-20 flex items-center gap-3 px-4 py-2 rounded-xl border border-[var(--lx-border-strong)] bg-[var(--lx-surface)] shadow-md text-[14px]"
            >
              {nudge}<button type="button" className="text-[var(--lx-text-2)] hover:text-[var(--lx-text)] font-medium" onClick={() => setNudge('')}>{tr('知道了')}</button>
            </motion.div>
          )}
        </AnimatePresence>
        <motion.div
          key={page}
          initial={reduced ? { opacity: 0 } : { opacity: 0, y: 5 }}
          animate={{ opacity: 1, y: 0 }}
          transition={{ duration: reduced ? 0.08 : 0.16, ease: EASE_OUT }}
          className="flex-1 min-h-0 flex flex-col"
        >
          {page === 'chat' && <div className="flex-1 min-h-0 flex flex-col">{chatBody}</div>}
          {page.startsWith('team') && <TeamPage key={page} view={(page.slice(5) || 'home') as TeamView} orgs={orgs} canCreate={canCreateOrg} onOpenSidebar={openSidebar} onSwitchOrg={onSwitchOrg} onNavigate={v => goPage(`team-${v}`)}
            onNewChat={newChat} onOpenProject={enterProject} onUseAssistant={id => { newChat(); pickMeta('assistant', id); }} onManageAssistants={() => goPage('assistants')} onOpenChat={id => { setProj(null); setSide(null); open(id).catch(e => setError(e instanceof ApiError ? e.message : tr('打不开对话'))); }} />}
          {page === 'projects' && <ProjectsPage onOpenSidebar={openSidebar} onEnter={enterProject} onImport={() => setImportOpen(true)} />}
          {page === 'artifacts' && <ArtifactsPage onOpenSidebar={openSidebar} onOpen={openArtifact} designSystems={designSystems} onCreate={(t, dsid, sm) => { newChat(); if (dsid) setDesignId(dsid); if (sm) setSpecialMode(sm); setInput(t); }} initialSection={artSection} onGoChat={() => goPage('chat')} onReuse={reuseInChat} />}
          {page === 'assistants' && <AssistantsPage models={models.filter(x => !x.hybrid)} onOpenSidebar={openSidebar} onChanged={loadMeta} onUse={id => { newChat(); pickMeta('assistant', id); }} onMarket={() => goMarket('assistant')} />}
          {page === 'tasks' && <TasksPage models={models.filter(x => !x.hybrid)} searchEnabled={searchEnabled} onOpenSidebar={openSidebar} onOpenChat={id => { open(id); loadChats(); }} />}
          {page === 'market' && <MarketPage key={marketNav.n} isAdmin={isAdmin} initialTab={marketNav.tab} initialView={marketNav.view} section={marketNav.section} onOpenSidebar={openSidebar} onChanged={loadMeta} onGoAssistants={() => goPage('assistants')} onOpenMemory={() => openSettings('memory')} onOpenPersonalization={() => openSettings('personalization')}
            onCreateWithAI={() => { newChat(); setSpecialMode({ kind: 'skill', label: tr('设计技能'), promptPrefix: tr('请帮我设计一个技能（Agent Skill），用 Markdown 给出完整的 SKILL.md，开头必须有包含 name（小写字母和连字符）和 description 的 YAML 前置信息。我想要的技能是：\n'), placeholder: tr('描述你想要的技能用途、触发场景与输出格式…') }); }} onTry={name => { newChat(); setSpecialMode({ kind: 'skill', label: tr('技能 · {0}', name), promptPrefix: tr('使用技能「{0}」帮我：\n', name), placeholder: tr('描述你想用「{0}」完成的任务…', name) }); }} />}
        </motion.div>
      </main>

      <AnimatePresence>
        {page === 'chat' && proj && side === 'threads' && <ThreadsPanel key="threads-panel" projectId={proj.id} activeId={chatId} refreshKey={sideKey} onClose={() => setSide(null)} onSwarmPrompt={p => { setInput(p); if (isNarrow) setSide(null); }} onOpen={id => { open(id).catch(e => setError(e instanceof ApiError ? e.message : tr('打不开子线程'))); if (isNarrow) setSide(null); }} />}
        {page === 'chat' && proj && side === 'library' && <LibraryPanel key="library-panel" projectId={proj.id} refreshKey={sideKey} onClose={() => setSide(null)} onOpenArtifact={async (cid, ident) => { await open(cid).catch(() => {}); setSide(null); setPanel(ident); }} />}
        {page === 'chat' && panelVersions && <ArtifactPanel key="artifact-panel" versions={panelVersions} chatId={chatId ?? undefined} onClose={() => setPanel(null)} onShare={chatId && can('artifactShare') ? shareArtifact : undefined} />}
      </AnimatePresence>
      <AnimatePresence>
        {pickPersona && <PersonaPicker key="persona-picker" onClose={() => setPickPersona(false)} onPick={p => { setPickPersona(false); setSessionPersona('preset', p); }} />}
      </AnimatePresence>
      <AnimatePresence>
        {settings && <Settings key={`settings-${settings.n ?? 0}`} isAdmin={isAdmin} email={email} displayName={profile?.displayName ?? displayName} theme={theme} onTheme={onTheme} focus={focus} onFocus={setFocus} allowAuto={allowAutoApproval} approval={toolApproval} onApproval={setApproval} searchMode={searchPref} onSearchMode={setSearchPref} initialTab={settings.tab} onClose={() => setSettings(null)} onChanged={() => { onRefresh(); loadMeta(); }} onOpenMarket={() => { setSettings(null); goMarket('persona', 'market'); }} projects={projects} onImported={res => { loadChats(); loadMeta(); if (res.firstChatId) { goPage('chat'); void open(res.firstChatId); } else if (res.firstProjectId) { void enterProject(res.firstProjectId); } }} />}
      </AnimatePresence>
      {subPage && (
        <SubscriptionPage
          key={`sub-${subPage.n}`}
          focus={subPage.focus}
          onBack={() => setSubPage(null)}
          onChanged={() => { onRefresh(); loadMeta(); }}
        />
      )}
      {searchOpen && <SearchModal chats={chats} onClose={() => setSearchOpen(false)} onNew={newChat}
        onOpenChat={id => open(id)} onOpenArtifact={openArtifact} onOpenProject={() => goPage('projects')} />}
      {summaryOpen && chatId && (
        <ChatSummaryModal chatId={chatId} chatTitle={chatTitle} onClose={() => setSummaryOpen(false)} />
      )}
      {shareOpen && chatId && (
        <ChatShareModal chatId={chatId} chatTitle={chatTitle} path={path} onClose={() => setShareOpen(false)} />
      )}
      <AnimatePresence>
        {importOpen && (
          <ImportModal
            key="import-modal"
            projects={projects}
            onClose={() => setImportOpen(false)}
            onImported={res => {
              loadChats();
              loadMeta();
              if (res.firstChatId) { goPage('chat'); void open(res.firstChatId); }
              else if (res.firstProjectId) { void enterProject(res.firstProjectId); }
            }}
          />
        )}
      </AnimatePresence>
    </div>
  );
}
