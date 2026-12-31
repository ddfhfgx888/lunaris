import { tr } from '../i18n';
import { useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react';
import { supportBottom } from '../lib/supportBottom';
import { AnimatePresence, motion } from 'motion/react';
import { AudioLines, ArrowUp, Check, ChevronDown, Code2, FileText, Globe, Image as ImageIcon, Loader2, Lock, Maximize2, Mic, Minimize2, Paperclip, Plug, Plus, Route, Shapes, Sparkles, Square, Telescope, Terminal, Video, X } from 'lucide-react';
import { ApiError, apiUpload, prefs } from '../lib/api';
import { EASE_OUT, useReducedMotion } from '../lib/overlay';
import { TIER_NAME, usePlan, type SearchMode } from '../lib/plan';
import type { FileRef } from '../lib/tree';
import { CHAT_PERMISSIONS, PERMISSIONS, PermissionMenuList, isArchiveName, permIconSmall } from './Code';
import type { MediaModel } from './ImageGen';
import { EffortPopoverCard, ModelListBackHeader, ModelPickerBody, PromoBadge, recordRecent, type ModelPromo } from './ModelPicker';
import { PlusMenu, type CodePlus, type PlusData } from './PlusMenu';
import { AttachmentCard } from './AttachmentPreview';
import { MenuItem, Popover, cx } from './ui';

export type Level = { id: string; label: string };
export type Model = {
  id: string; displayName: string; capabilities?: string[]; efforts?: string[];
  reasoning?: { type: string; default?: string; levels: Level[] }; thinkingVisibility?: 'full' | 'summary' | 'none' | 'encrypted';
  maxOutput?: number; inputModalities?: string[]; supportsStreaming?: boolean;
  /** 档位：locked 为 true 表示当前套餐用不了（GET /models?includeLocked=1），needPlan 是满足档位的最低档套餐 */
  minTier?: string; locked?: boolean; needTier?: string; needPlan?: { id: string; name: string; tier: number };
  lockReason?: string;
  promo?: ModelPromo;
  /** 线路（GET /models）：该用户对这个模型可选的线路；defaultLine 是生效的默认（用户偏好 > 管理员默认 > "auto"）。管理员关闭线路选择时不返回 */
  lines?: ModelLine[]; defaultLine?: string;
  /** 默认思考档位（GET /models）："auto" = 自动；空 = 不支持思考档位 */
  defaultEffort?: string; vendor?: string; vendorLabel?: string; featured?: boolean; pickerRank?: number | null;
  /** 混合模式虚拟模型（id="auto"）：服务端按任务自动分工，description 是一句说明 */
  hybrid?: boolean; description?: string;
};
export type ModelLine = { id: string; label: string; description?: string; available: boolean; isDefault: boolean };
/** 当前模型生效的线路：本地选过的优先，其次服务端给的 defaultLine；不在可选清单里就当作自动 */
export function effectiveLine(m: Model | undefined, picked?: string): string {
  const ls = m?.lines ?? [];
  const want = picked ?? m?.defaultLine ?? 'auto';
  return want === 'auto' || ls.some(l => l.id === want) ? want : 'auto';
}
/** 有两条及以上可选线路时才显示线路选项 */
export const showLines = (m?: Model) => (m?.lines?.length ?? 0) >= 2;
/** 当前模型可选的思考档位：优先用管理员配置的 reasoning.levels，没有就退回旧的 efforts */
export const levelsOf = (m?: Model): Level[] =>
  m?.reasoning?.levels?.length ? m.reasoning.levels : (m?.efforts ?? []).map(id => ({ id, label: effortLabel[id] ?? id }));
/** 把用户上次选的档位对到当前模型上：不在清单里就用模型默认档，再不行取中间那档 */
export function effectiveEffort(m: Model | undefined, pref: string): string {
  const ls = levelsOf(m);
  if (ls.length === 0) return '';
  if (pref === 'auto') return 'auto'; // 自动：由服务端按问题难度在该模型的档位里挑
  if (ls.some(l => l.id === pref)) return pref;
  const d = m?.reasoning?.default;
  if (d && ls.some(l => l.id === d)) return d;
  return ls.some(l => l.id === 'medium') ? 'medium' : ls[Math.floor((ls.length - 1) / 2)].id;
}
export const visibilityNote = (v?: string) => v === 'none' ? tr('该模型不展示思考过程') : v === 'encrypted' ? tr('该模型的思考内容已加密，不可查看') : v === 'summary' ? tr('该模型只展示思考摘要') : '';
export const effortLabel: Record<string, string> = { none: tr('关闭'), minimal: tr('极低'), low: tr('低'), medium: tr('中'), high: tr('高'), xhigh: tr('极高'), max: tr('最大') };
export type Connector = { id: string; name: string; tools: unknown[] };

/** 聊天里的生图模式：开启后输入框的文字就是提示词，发送走生图（参数在 panel 里），拖入/粘贴/选择的图片作为参考图 */
export type ImageGenMode = {
  active: boolean; onOpen: () => void; onClose: () => void;
  /** 折叠在输入框工具栏里的生图参数浮层触发器（默认收起） */
  optionsTrigger: React.ReactNode;
  /** 主模型选择器里的“图像生成”分组（与 Android 一致）：可选的生图模型（含被档位锁定的，灰显）、当前默认生图模型 id；
   *  点选 = 设为默认生图模型（不改聊天模型、不进入生图模式）；note 是设置成功后的提示 */
  models?: MediaModel[] | null; currentId?: string; onPick?: (id: string) => void; note?: string;
};

export type SpecialMode = {
  kind: 'artifact' | 'code' | 'skill';
  label: string;
  promptPrefix: string;
  placeholder?: string;
};

export type ComposerProps = {
  value: string; onChange: (v: string) => void; onSubmit: () => void; busy: boolean; onStop: () => void;
  models: Model[]; model: string; onModel: (id: string) => void;
  /** 被套餐档位挡住的模型：灰显并标“升级到 XX 档可用”，不能选 */
  lockedModels?: Model[];
  files: FileRef[]; onRemoveFile: (id: string) => void; onAttach: (files: File[]) => void; uploading: boolean;
  searchEnabled: boolean; searchMode: SearchMode; onSearchMode: (m: SearchMode) => void;
  sandboxEnabled: boolean; sandbox: boolean; onSandbox: (v: boolean) => void;
  connectors: Connector[]; mcpIds: string[]; onMcp: (ids: string[]) => void;
  placeholder?: string; autoFocus?: boolean; large?: boolean;
  /** 输入框下方一行的左侧内容（如项目选择） */
  below?: React.ReactNode;
  /** 思考强度：当前模型支持时显示在模型胶囊里 */
  effort: string; onEffort: (e: string) => void;
  /** 线路：当前模型有两条及以上可选线路时显示在模型菜单里；line 为线路 id 或 "auto" */
  line?: string; onLine?: (id: string) => void;
  /** 研究模式（需要已配置搜索服务） */
  researchEnabled: boolean; research: boolean; onResearch: (v: boolean) => void;
  /** 语音听写（需要管理员配置带转写能力的模型）；识别出的文字追加到输入框 */
  realtimeModel?: string; onOpenLive?: () => void; liveActive?: boolean; onVoice?: (text:string)=>void; transcribeEnabled: boolean; onDictated: (text: string) => void; onError: (msg: string) => void;
  /** 临时对话（无痕模式）：启用虚线外框视觉提示（与 Android 端保持一致） */
  temporary?: boolean;
  /** 特殊模式 / 模板胶囊：显示在输入框上方，发送时自动拼接隐藏提示词，避免把长预提示词塞进输入框 */
  specialMode?: SpecialMode | null; onClearSpecialMode?: () => void;
  /** 工具调用确认模式；管理员禁用自动时 approvalAllowed 为 false，不显示选择器 */
  approvalAllowed: boolean; approval: 'ask' | 'auto' | 'turbo'; onApproval: (a: 'ask' | 'auto' | 'turbo') => void;
  /** “+”菜单里的技能、设计系统、设备、记忆等 */
  plus: PlusData;
  imageGen?: ImageGenMode;
  videoGen?: { active: boolean; onOpen: () => void; onClose: () => void; optionsTrigger: React.ReactNode };
  /** Code 模式：添加代码（压缩包 / Git）与权限；chip 显示在输入框上方 */
  code?: Omit<CodePlus, 'onPickArchive'> & { chip: React.ReactNode; onArchive: (f: File) => void };
};

/** 麦克风按钮：点一下开始录音，再点一下结束并上传转写 */
function MicButton({ onText, onError, onVoice }: { onVoice?:(text:string)=>void; onText: (t: string) => void; onError: (m: string) => void }) {
  const [state, setState] = useState<'idle' | 'rec' | 'busy'>('idle');
  const rec = useRef<MediaRecorder | null>(null);
  const chunks = useRef<Blob[]>([]);

  const alive = useRef(true);
  useEffect(() => {
    alive.current = true;
    return () => {
      alive.current = false;
      const mr = rec.current;
      if(mr){ mr.onstop = null; mr.stream.getTracks().forEach(t=>t.stop()); }
    };
  },[]);
  async function start(deliver: (text:string)=>void) {
    setState('busy');
    try {
      const stream = await navigator.mediaDevices.getUserMedia({ audio: true });
      if(!alive.current){stream.getTracks().forEach(t=>t.stop());return}
      let mr: MediaRecorder;
      try { mr=new MediaRecorder(stream); } catch(e) {stream.getTracks().forEach(t=>t.stop());throw e}
      chunks.current = [];
      mr.ondataavailable = e => { if (e.data.size) chunks.current.push(e.data); };
      mr.onstop = async () => {
        stream.getTracks().forEach(t => t.stop());
        setState('busy');
        try {
          const type = mr.mimeType || 'audio/webm';
          const fd = new FormData();
          const lang = prefs.get('dictationLang', 'auto');
          if (lang && lang !== 'auto') fd.append('language', lang);
          fd.append('file', new Blob(chunks.current, { type }), 'speech.' + (type.includes('mp4') ? 'm4a' : type.includes('ogg') ? 'ogg' : 'webm'));
          const r = await apiUpload<{ text: string }>('/transcribe', fd);
          if (alive.current && r.text?.trim()) deliver(r.text.trim());
        } catch (e) { onError(e instanceof ApiError ? e.message : tr('语音识别失败')); } finally { setState('idle'); }
      };
      mr.start();
      rec.current = mr; setState('rec');
    } catch { setState('idle'); onError(tr('无法使用麦克风，请检查浏览器的麦克风权限')); }
  }

  return (
    <>
    {onVoice && state==='idle' && <button type="button" className="grid place-items-center h-9 w-9 rounded-full hover:bg-[var(--lx-hover)]" title={tr('语音对话，结束录音后发送并朗读')} aria-label={tr('语音对话')} onClick={()=>start(onVoice)}><AudioLines size={20}/></button>}
    <button type="button" aria-label={state === 'rec' ? tr('结束录音并识别') : tr('语音输入')} title={state === 'rec' ? tr('结束录音并识别') : tr('语音输入')} disabled={state === 'busy'}
      onClick={() => (state === 'rec' ? rec.current?.stop() : start(onText))}
      className={cx(
        'grid place-items-center h-9 w-9 rounded-lg hover:bg-[var(--lx-hover)] transition-[background-color,color,transform] duration-150 ease-[var(--lx-ease-out)] active:scale-[0.94]',
        state === 'rec' ? 'text-[var(--lx-danger)] bg-[color-mix(in_srgb,var(--lx-danger)_10%,transparent)] animate-pulse' : 'text-[var(--lx-text-2)] hover:text-[var(--lx-text)]',
      )}>
      {state === 'busy' ? <Loader2 size={18} className="animate-spin" /> : state === 'rec' ? <Square size={14} fill="currentColor" /> : <Mic size={19} strokeWidth={1.6} />}
    </button></>
  );
}

const EMPTY_MEDIA: MediaModel[] = [];

export function Composer(p: ComposerProps) {
  const { can } = usePlan();
  const fileRef = useRef<HTMLInputElement>(null);
  const archRef = useRef<HTMLInputElement>(null);
  const [dragging, setDragging] = useState(false);
  const depth = useRef(0);
  const img = p.imageGen?.active ? p.imageGen : null;
  const vid = p.videoGen?.active ? p.videoGen : null;
  const onAttach = useRef(p.onAttach);
  const code = p.code;
  // 输入框高度：自动增高到视口 40% 后内部滚动；手动“放大编辑”占视口约 60%；发送后恢复
  const taRef = useRef<HTMLTextAreaElement>(null);
  const [expanded, setExpanded] = useState(false);
  const expandedRef = useRef(false);
  expandedRef.current = expanded;
  const animNext = useRef(false);
  const reduced = useReducedMotion();
  const vh = () => window.visualViewport?.height || window.innerHeight || 800;
  const fit = useCallback((animate: boolean) => {
    const el = taRef.current; if (!el) return;
    const prev = el.offsetHeight;
    el.style.transition = 'none'; el.style.height = 'auto';
    const natural = el.scrollHeight;
    const max = Math.max(96, Math.round(vh() * (expandedRef.current ? 0.6 : 0.4)));
    const target = expandedRef.current ? max : Math.min(natural, max);
    el.style.overflowY = natural > target + 1 ? 'auto' : 'hidden';
    const reduce = document.documentElement.dataset.motion === 'reduce' || !!window.matchMedia?.('(prefers-reduced-motion: reduce)').matches;
    if (animate && !reduce && prev > 0 && prev !== target) {
      el.style.height = prev + 'px'; void el.offsetHeight;
      el.style.transition = 'height var(--lx-dur-normal) var(--lx-ease-out)';
    }
    el.style.height = target + 'px';
  }, []);
  // 值变化（输入 / 粘贴 / 输入法 / 发送后清空 / 外部写入）与展开状态变化都重新量一次，所以清空后一定会缩回
  useLayoutEffect(() => { const a = animNext.current; animNext.current = false; fit(a); }, [p.value, expanded, p.large, !!img, fit]); // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(() => {
    const el = taRef.current; if (!el) return;
    let w = el.clientWidth;
    const ro = new ResizeObserver(() => { if (el.clientWidth !== w) { w = el.clientWidth; fit(false); } });
    ro.observe(el);
    const onWin = () => fit(false);
    window.addEventListener('resize', onWin); window.visualViewport?.addEventListener('resize', onWin);
    return () => { ro.disconnect(); window.removeEventListener('resize', onWin); window.visualViewport?.removeEventListener('resize', onWin); };
  }, [fit]);
  // 右下角的客服按钮要让开输入框：输入框会变高、新对话页里还居中，固定的距离总有挡住发送按钮的时候
  const rootRef = useRef<HTMLDivElement>(null);
  const dodge = useCallback(() => {
    const el = rootRef.current; if (!el) return;
    const r = el.getBoundingClientRect(), v = supportBottom(r, window.innerWidth, window.innerHeight) + 'px';
    const st = document.documentElement.style;
    if (st.getPropertyValue('--lx-support-bottom') !== v) st.setProperty('--lx-support-bottom', v);
  }, []);
  useLayoutEffect(dodge);
  useEffect(() => {
    const el = rootRef.current; if (!el) return;
    const ro = new ResizeObserver(dodge);
    ro.observe(el); if (el.parentElement) ro.observe(el.parentElement);
    window.addEventListener('resize', dodge);
    return () => { ro.disconnect(); window.removeEventListener('resize', dodge); document.documentElement.style.removeProperty('--lx-support-bottom'); };
  }, [dodge]);
  const toggleExpand = () => { animNext.current = true; setExpanded(v => !v); };
  // Code 模式空会话：把单个压缩包拖进来就当作代码来源，不当附件；生图模式同样走主附件栏（自动作为参考图）
  onAttach.current = code && !code.started && !code.source && !code.uploading
    ? (fs => (fs.length === 1 && isArchiveName(fs[0].name) ? code.onArchive(fs[0]) : p.onAttach(fs)))
    : p.onAttach;
  // 把文件拖到页面任意位置都能上传；Ctrl/⌘+U 打开文件选择
  useEffect(() => {
    const hasFiles = (e: DragEvent) => [...(e.dataTransfer?.types ?? [])].includes('Files');
    const enter = (e: DragEvent) => { if (hasFiles(e)) { depth.current++; setDragging(true); } };
    const leave = (e: DragEvent) => { if (hasFiles(e) && --depth.current <= 0) { depth.current = 0; setDragging(false); } };
    const over = (e: DragEvent) => { if (hasFiles(e)) e.preventDefault(); };
    const drop = (e: DragEvent) => {
      if (!hasFiles(e)) return;
      e.preventDefault(); depth.current = 0; setDragging(false);
      const fs = [...(e.dataTransfer?.files ?? [])];
      if (fs.length) onAttach.current(fs);
    };
    const key = (e: KeyboardEvent) => {
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'u' && !document.querySelector('[role="dialog"],[role="alertdialog"]')) {
        e.preventDefault(); fileRef.current?.click();
      }
    };
    window.addEventListener('dragenter', enter); window.addEventListener('dragleave', leave); window.addEventListener('dragover', over); window.addEventListener('drop', drop); window.addEventListener('keydown', key);
    return () => { window.removeEventListener('dragenter', enter); window.removeEventListener('dragleave', leave); window.removeEventListener('dragover', over); window.removeEventListener('drop', drop); window.removeEventListener('keydown', key); };
  }, []);
  const activeMcp = p.connectors.filter(c => p.mcpIds.includes(c.id));
  const canSend = (p.value.trim() !== '' || p.files.length > 0) && !!p.model && !p.uploading && !p.code?.uploading;
  const doSend = () => { if (expanded) { animNext.current = true; setExpanded(false); } return p.onSubmit(); };
  const imgList = p.imageGen?.models ?? EMPTY_MEDIA;
  const modelName = p.models.find(m => m.id === p.model)?.displayName ?? tr('选择模型');

  const chip = (key: string, icon: React.ReactNode, text: string, off: () => void) => (
    <motion.span
      key={key}
      layout={!reduced}
      initial={reduced ? { opacity: 0 } : { opacity: 0, scale: 0.92 }}
      animate={reduced ? { opacity: 1 } : { opacity: 1, scale: 1 }}
      exit={reduced ? { opacity: 0 } : { opacity: 0, scale: 0.92 }}
      transition={{ duration: reduced ? 0.08 : 0.15, ease: EASE_OUT }}
      className="inline-flex items-center gap-1.5 h-7 pl-2 pr-1 text-[13px] rounded-full text-[var(--lx-accent)] bg-[color-mix(in_srgb,var(--lx-accent)_12%,transparent)]"
    >
      {icon}{text}
      <button type="button" aria-label={tr('关闭 {0}', text)} onClick={off} className="grid place-items-center h-5 w-5 rounded-full hover:bg-[color-mix(in_srgb,var(--lx-accent)_18%,transparent)] transition-[background-color,transform] duration-100 ease-[var(--lx-ease-out)] active:scale-[0.9]"><X size={12} /></button>
    </motion.span>
  );

  const cur = p.models.find(m => m.id === p.model);
  const levels = levelsOf(cur);
  const effortNow = effectiveEffort(cur, p.effort);
  const effortText = effortNow === 'auto' ? tr('自动') : levels.find(l => l.id === effortNow)?.label ?? effortNow;
  const stops = [{ id: 'auto', label: tr('自动') }, ...levels];
  const visNote = levels.length > 0 ? visibilityNote(cur?.thinkingVisibility) : "";
  const lineList = showLines(cur) && p.onLine ? cur!.lines! : [];
  const lineNow = effectiveLine(cur, p.line);
  const lineText = lineNow === 'auto' ? '' : lineList.find(l => l.id === lineNow)?.label ?? '';

  const lineSection = lineList.length > 0 ? (
    <div className="mt-2 pt-2 border-t border-[var(--lx-border)]">
      <div className="text-xs text-[var(--lx-text-2)] mb-1 px-1">{tr('线路')}</div>
      <div role="listbox" aria-label={tr('线路')}>
        <MenuItem title={tr('自动')} hint={tr('按任务类型自动选择')} role="option" aria-selected={lineNow === 'auto'}
          right={lineNow === 'auto' ? <Check size={16} /> : undefined} onClick={() => p.onLine?.('auto')} />
        {lineList.map(l => (
          <MenuItem key={l.id} title={l.label} hint={l.available ? (l.description || undefined) : tr('暂不可用')} role="option" aria-selected={lineNow === l.id}
            aria-disabled={!l.available || undefined} disabled={!l.available} className={l.available ? undefined : 'opacity-50 cursor-not-allowed'}
            right={lineNow === l.id ? <Check size={16} /> : undefined} onClick={() => p.onLine?.(l.id)} />
        ))}
      </div>
    </div>
  ) : null;

  const modelPicker = (
    <Popover up align="right" width="w-72" trigger={({ open, toggle }) => (
      <button type="button" aria-label={tr('选择模型')} aria-expanded={open} onClick={toggle}
        className={cx('inline-flex items-center gap-1.5 h-8 px-2 rounded-lg text-[13.5px] hover:bg-[var(--lx-hover)] max-w-[310px] max-sm:max-w-[200px] transition-[background-color,transform] duration-150 ease-[var(--lx-ease-out)] active:scale-[0.97]', open && 'bg-[var(--lx-hover)]')}>
        {!img && cur?.hybrid && <Route size={14} className="shrink-0 text-[var(--lx-accent)]" aria-hidden />}
        <span className="truncate font-medium text-[var(--lx-text)] min-w-0">{modelName}</span>
        {cur?.promo?.badge && <span className="max-sm:hidden shrink-0"><PromoBadge text={cur.promo.badge} /></span>}
        {effortNow && <span className="text-[var(--lx-text-2)] shrink-0">{effortText}</span>}
        {lineText && <span className="text-[var(--lx-text-2)] shrink-0 truncate max-w-[90px] max-sm:hidden" title={tr('线路：{0}', lineText)}>· {lineText}</span>}
        <ChevronDown size={13} className={cx('shrink-0 text-[var(--lx-text-2)] transition-transform duration-150 ease-[var(--lx-ease-out)]', open && 'rotate-180')} />
      </button>
    )}>
      {close => (
        <ModelPopoverContent
          canEffort={levels.length > 0}
          modelName={modelName}
          promoBadge={cur?.promo?.badge}
          effortText={effortText}
          effortNow={effortNow}
          stops={stops}
          note={effortNow === 'auto' ? tr('按问题难度自动选择') : visNote}
          onEffort={p.onEffort}
          models={p.models}
          locked={p.lockedModels ?? []}
          imgModels={imgList}
          currentId={p.model}
          imgCurrentId={p.imageGen?.currentId}
          imgActive={false}
          imgNote={p.imageGen?.note}
          onPickImg={p.imageGen?.onPick ? id => { recordRecent(id, 'image'); p.imageGen!.onPick!(id); close(); } : undefined}
          onPickModel={id => {
            recordRecent(id);
            p.onModel(id);
            const next = p.models.find(m => m.id === id);
            return levelsOf(next).length > 0;
          }}
          lineSection={lineSection}
          onClose={close}
        />
      )}
    </Popover>
  );

  const useCodePerm = !!code && !code.started;
  const codeLockedPerm = !!code && code.started;
  const activePermKey = code ? code.permission : p.approval;
  const activePermItem = (code ? PERMISSIONS : CHAT_PERMISSIONS).find(x => x.k === activePermKey) ?? CHAT_PERMISSIONS[0];
  const approvalPicker = codeLockedPerm ? (
    <span
      title={tr('当前编码会话的权限模式（会话开始后不可更改）')}
      className="inline-flex items-center gap-1.5 h-7 px-2 rounded-lg text-[12.5px] text-[var(--lx-text-2)] select-none"
    >
      <span className="shrink-0">{permIconSmall(activePermItem.k)}</span>
      <span className="font-medium text-[var(--lx-text-2)]">{activePermItem.shortLabel}</span>
    </span>
  ) : (useCodePerm || p.approvalAllowed) ? (
    <Popover up align="right" width="w-[224px]" panelClass="p-1 lx-perm-pop" trigger={({ open, toggle }) => (
      <button type="button" aria-label={tr('权限模式')} aria-expanded={open} onClick={toggle}
        className={cx(
          'inline-flex items-center gap-1.5 h-7 px-2 rounded-lg text-[12.5px] text-[var(--lx-text-2)] hover:text-[var(--lx-text)] hover:bg-[var(--lx-hover)] transition-[background-color,color,transform] duration-150 ease-[var(--lx-ease-out)] active:scale-[0.97]',
          open && 'bg-[var(--lx-hover)] text-[var(--lx-text)]',
        )}>
        <span className="shrink-0">{permIconSmall(activePermItem.k)}</span>
        <span className="font-medium text-[var(--lx-text)]">{activePermItem.shortLabel}</span>
        <ChevronDown size={11.5} className={cx('shrink-0 text-[var(--lx-text-2)] transition-transform duration-150 ease-[var(--lx-ease-out)]', open && 'rotate-180')} />
      </button>
    )}>
      {close => useCodePerm ? (
        <PermissionMenuList
          title={tr('本地权限')}
          items={PERMISSIONS}
          value={code.permission}
          defaultValue={p.approval}
          onSelect={k => { code.onPermission(k); close(); }}
        />
      ) : (
        <PermissionMenuList
          title={tr('本地权限')}
          items={CHAT_PERMISSIONS}
          value={p.approval}
          defaultValue={p.approval}
          onSelect={k => { p.onApproval(k); close(); }}
        />
      )}
    </Popover>
  ) : null;

  return (
    <div ref={rootRef} className="w-full">
    <AnimatePresence>
      {dragging && (
        <motion.div
          initial={{ opacity: 0 }}
          animate={{ opacity: 1 }}
          exit={{ opacity: 0 }}
          transition={{ duration: reduced ? 0.1 : 0.15, ease: EASE_OUT }}
          className="fixed inset-0 z-50 grid place-items-center bg-[color-mix(in_srgb,var(--lx-bg)_82%,transparent)] pointer-events-none"
          aria-hidden
        >
          <motion.div
            initial={reduced ? { opacity: 0 } : { opacity: 0, scale: 0.96 }}
            animate={reduced ? { opacity: 1 } : { opacity: 1, scale: 1 }}
            exit={reduced ? { opacity: 0 } : { opacity: 0, scale: 0.96 }}
            transition={{ duration: reduced ? 0.1 : 0.16, ease: EASE_OUT }}
            className="px-10 py-8 rounded-2xl border-2 border-dashed border-[var(--lx-accent)] bg-[var(--lx-surface)] text-[16px] shadow-lg"
          >{tr('松开鼠标，把文件添加到对话')}</motion.div>
        </motion.div>
      )}
    </AnimatePresence>
    <div className={cx('lx-composer w-full px-3 pt-3 pb-2.5', p.temporary && 'lx-composer-temp')} style={{ borderRadius: 'var(--lx-radius-input)' }}>
      {(code?.chip || p.specialMode) && (
        <div className="flex flex-wrap gap-2 px-1 pb-2 pt-1">
          {p.specialMode && (
            <motion.span
              key={`sm-${p.specialMode.kind}-${p.specialMode.label}`}
              layout={!reduced}
              initial={reduced ? { opacity: 0 } : { opacity: 0, scale: 0.92 }}
              animate={reduced ? { opacity: 1 } : { opacity: 1, scale: 1 }}
              exit={reduced ? { opacity: 0 } : { opacity: 0, scale: 0.92 }}
              transition={{ duration: reduced ? 0.08 : 0.15, ease: EASE_OUT }}
              className="inline-flex items-center gap-1.5 h-7 pl-2.5 pr-1 text-[12.5px] font-medium rounded-full border border-[color-mix(in_srgb,var(--lx-accent)_28%,transparent)] text-[var(--lx-accent)] bg-[color-mix(in_srgb,var(--lx-accent)_10%,transparent)]"
            >
              {p.specialMode.kind === 'artifact' ? <Shapes size={13} /> : p.specialMode.kind === 'code' ? <Code2 size={13} /> : <Sparkles size={13} />}
              <span className="max-w-[220px] truncate">{p.specialMode.label}</span>
              {p.onClearSpecialMode && (
                <button type="button" aria-label={tr('关闭 {0}', p.specialMode.label)} onClick={p.onClearSpecialMode}
                  className="grid place-items-center h-5 w-5 rounded-full hover:bg-[color-mix(in_srgb,var(--lx-accent)_18%,transparent)] transition-[background-color,transform] duration-100 active:scale-[0.9]">
                  <X size={12} />
                </button>
              )}
            </motion.span>
          )}
          {code?.chip}
        </div>
      )}
      {p.files.length > 0 && (
        <div className="flex flex-wrap gap-2.5 px-1 pb-2.5 pt-1" aria-label={tr('已添加的附件')}>
          <AnimatePresence mode="popLayout" initial={false}>
            {p.files.map(f => (
              <motion.div
                key={f.id}
                layout={!reduced}
                initial={reduced ? { opacity: 0 } : { opacity: 0, scale: 0.94 }}
                animate={reduced ? { opacity: 1 } : { opacity: 1, scale: 1 }}
                exit={reduced ? { opacity: 0 } : { opacity: 0, scale: 0.94 }}
                transition={{ duration: reduced ? 0.08 : 0.15, ease: EASE_OUT }}
              >
                <AttachmentCard f={f} onRemove={() => p.onRemoveFile(f.id)} />
              </motion.div>
            ))}
          </AnimatePresence>
        </div>
      )}
      <div className="relative">
        <textarea ref={taRef}
          className={cx('block w-full bg-transparent outline-none resize-none pl-1.5 pr-8 py-0.5 text-[16px] leading-[1.5]', p.large ? 'min-h-[48px]' : '')}
          rows={p.large ? 2 : 1} value={p.value} placeholder={img ? tr('描述你想生成的图片，或通过 + 添加参考图…') : (p.specialMode?.placeholder ?? p.placeholder ?? tr('有什么可以帮你？'))} aria-label={tr('消息')} enterKeyHint="send" autoFocus={p.autoFocus}
          onChange={e => p.onChange(e.target.value)}
          onKeyDown={e => {
            if ((e.ctrlKey || e.metaKey) && e.shiftKey && e.key.toLowerCase() === 'e') { e.preventDefault(); toggleExpand(); return; }
            if (e.key === 'Enter' && !e.shiftKey && !e.nativeEvent.isComposing) { e.preventDefault(); if (canSend && !p.busy) doSend(); }
          }}
          onPaste={e => { const fs = [...e.clipboardData.files]; if (fs.length) { e.preventDefault(); p.onAttach(fs); } }}
        />
        <button type="button" aria-label={expanded ? tr('收起输入框') : tr('放大输入框')} aria-pressed={expanded} title={(expanded ? tr('收起输入框') : tr('放大输入框')) + '（Ctrl/⌘+Shift+E）'} onClick={toggleExpand}
          className="absolute right-0 top-0 grid place-items-center h-7 w-7 rounded-md text-[var(--lx-text-3)] hover:bg-[var(--lx-hover)] hover:text-[var(--lx-text)] transition-[background-color,color,transform] duration-150 ease-[var(--lx-ease-out)] active:scale-[0.92]">
          {expanded ? <Minimize2 size={15} /> : <Maximize2 size={15} />}
        </button>
      </div>
      <div className="flex items-center gap-1.5 pt-1">
        <input ref={fileRef} type="file" multiple className="hidden" onChange={e => { p.onAttach([...(e.target.files ?? [])]); e.target.value = ''; }} />
        {code && <input ref={archRef} type="file" accept=".zip,.tgz,.gz,.tar.gz,application/zip,application/gzip" className="hidden" aria-label={tr('选择压缩包')}
          onChange={e => { const f = e.target.files?.[0]; e.target.value = ''; if (f) code.onArchive(f); }} />}
        <PlusMenu data={p.plus} uploading={p.uploading} onPickFile={() => fileRef.current?.click()}
          connectors={p.connectors} mcpIds={p.mcpIds} onMcp={p.onMcp}
          searchEnabled={p.searchEnabled} searchMode={p.searchMode} onSearchMode={p.onSearchMode}
          researchEnabled={p.researchEnabled} research={p.research} onResearch={p.onResearch}
          sandboxEnabled={p.sandboxEnabled} sandbox={p.sandbox} onSandbox={p.onSandbox}
          imageGen={p.imageGen ? { active: !!img, onOpen: p.imageGen.onOpen } : undefined}
          videoGen={p.videoGen ? { active: !!vid, onOpen: p.videoGen.onOpen } : undefined}
          code={code ? { ...code, onPickArchive: () => archRef.current?.click() } : undefined} />

        <div className="flex flex-wrap items-center gap-1.5 min-w-0">
          <AnimatePresence mode="popLayout" initial={false}>
            {p.searchEnabled && p.searchMode !== 'auto' && chip('search', <Globe size={13} />, p.searchMode === 'on' ? tr('搜索') : tr('不联网'), () => p.onSearchMode('auto'))}
            {img && chip('imagegen', <ImageIcon size={13} />, tr('生图'), img.onClose)}
            {img && <motion.span key="img-opts" layout={!reduced} initial={{ opacity: 0 }} animate={{ opacity: 1 }} exit={{ opacity: 0 }} transition={{ duration: 0.14, ease: EASE_OUT }}>{img.optionsTrigger}</motion.span>}
            {vid && chip('videogen', <Video size={13} />, tr('生视频'), vid.onClose)}
            {vid && <motion.span key="vid-opts" layout={!reduced} initial={{ opacity: 0 }} animate={{ opacity: 1 }} exit={{ opacity: 0 }} transition={{ duration: 0.14, ease: EASE_OUT }}>{vid.optionsTrigger}</motion.span>}
            {p.research && p.researchEnabled && chip('research', <Telescope size={13} />, tr('研究'), () => p.onResearch(false))}
            {p.sandbox && p.sandboxEnabled && chip('sandbox', <Terminal size={13} />, tr('沙箱'), () => p.onSandbox(false))}
            {activeMcp.map(c => chip(c.id, <Plug size={13} />, c.name, () => p.onMcp(p.mcpIds.filter(x => x !== c.id))))}
          </AnimatePresence>
        </div>
        <div className="flex-1" />

        {(p.realtimeModel || p.onOpenLive) && !p.code && (
          <button
            type="button"
            title={tr('Live 实时对话 ({0})', p.realtimeModel || modelName)}
            aria-label={p.liveActive ? tr('打开实时对话') : tr('Live 实时对话')}
            className={cx(
              'grid h-9 w-9 place-items-center rounded-full transition',
              p.liveActive
                ? 'bg-emerald-500/20 text-emerald-500 ring-1 ring-emerald-500/50 hover:bg-emerald-500/30'
                : 'text-[var(--lx-text-2)] hover:bg-[var(--lx-hover)] hover:text-[var(--lx-text)]',
            )}
            onClick={p.onOpenLive}
          >
            <AudioLines size={18} />
          </button>
        )}
        {p.transcribeEnabled && can('transcribe') && !p.busy && <MicButton onVoice={!(p.realtimeModel || p.onOpenLive) && !p.value && !p.files.length && !img && !p.code && can('speech') ? p.onVoice : undefined} onError={p.onError} onText={t => p.onDictated(t)} />}
        <button
          type="button"
          aria-label={p.busy ? tr('停止生成') : img ? tr('生成图片') : tr('发送')}
          title={p.busy ? tr('停止生成') : img ? tr('生成图片') : tr('发送')}
          disabled={!p.busy && !canSend}
          onClick={p.busy ? p.onStop : doSend}
          className={cx(
            'grid place-items-center h-9 w-9 rounded-full transition-[transform,opacity,background-color,color] duration-150 ease-[var(--lx-ease-out)] active:scale-[0.92] disabled:opacity-35 disabled:pointer-events-none',
            p.busy ? 'bg-[var(--lx-text)] text-[var(--lx-bg)] hover:opacity-85' : 'bg-[var(--lx-accent)] text-[var(--lx-accent-fg)] hover:opacity-90',
          )}
        >
          <AnimatePresence mode="popLayout" initial={false}>
            {p.busy ? (
              <motion.span key="stop" initial={reduced ? { opacity: 0 } : { opacity: 0, scale: 0.85 }} animate={{ opacity: 1, scale: 1 }} exit={reduced ? { opacity: 0 } : { opacity: 0, scale: 0.85 }} transition={{ duration: 0.13, ease: EASE_OUT }} className="grid place-items-center">
                <Square size={14} fill="currentColor" />
              </motion.span>
            ) : (
              <motion.span key="send" initial={reduced ? { opacity: 0 } : { opacity: 0, scale: 0.85 }} animate={{ opacity: 1, scale: 1 }} exit={reduced ? { opacity: 0 } : { opacity: 0, scale: 0.85 }} transition={{ duration: 0.13, ease: EASE_OUT }} className="grid place-items-center">
                <ArrowUp size={18} strokeWidth={2.5} />
              </motion.span>
            )}
          </AnimatePresence>
        </button>
      </div>
    </div>
    <div className="flex items-center justify-between gap-2 px-1.5 pt-1.5 min-h-9">
      <div className="min-w-0 flex items-center">{p.below}</div>
      <div className="flex items-center gap-0.5 shrink-0">{approvalPicker}{modelPicker}</div>
    </div>
    </div>
  );
}

const MODEL_VIEW_VARIANTS = {
  initial: (d: number) => ({ opacity: 0, x: d * 12 }),
  animate: { opacity: 1, x: 0, transition: { duration: 0.19, ease: EASE_OUT } },
  exit: (d: number) => ({ opacity: 0, x: d * -12, transition: { duration: 0.11, ease: EASE_OUT } }),
};

/** 模型选择器弹层内容：思考强度 <-> 模型列表使用同源高度平滑插值 + 方向感知轻滑交叉淡入（popLayout 零停顿、可中断）。 */
function ModelPopoverContent(p: {
  canEffort: boolean; modelName: string; promoBadge?: string; effortText: string; effortNow: string;
  stops: { id: string; label: string }[]; note?: string;
  onEffort: (id: string) => void;
  models: Model[]; locked: Model[]; imgModels: MediaModel[];
  currentId: string; imgCurrentId?: string; imgActive: boolean; imgNote?: string;
  onPickImg?: (id: string) => void;
  onPickModel: (id: string) => boolean;
  lineSection?: React.ReactNode;
  onClose: () => void;
}) {
  const reduced = useReducedMotion();
  const [{ view, dir }, setNav] = useState<{ view: 'effort' | 'models'; dir: 1 | -1 | 0 }>(() => ({
    view: p.canEffort ? 'effort' : 'models',
    dir: 0,
  }));
  const activeView: 'effort' | 'models' = view === 'effort' && p.canEffort ? 'effort' : 'models';
  const measureRef = useRef<HTMLDivElement>(null);
  const [height, setHeight] = useState<number | null>(null);
  const [animateHeight, setAnimateHeight] = useState(false);

  useLayoutEffect(() => {
    const el = measureRef.current;
    if (!el) return;
    let mounted = false;
    const sync = () => {
      const next = Math.ceil(el.getBoundingClientRect().height);
      if (next <= 0) return;
      setHeight(prev => {
        if (prev != null && prev !== next && mounted) setAnimateHeight(true);
        return next;
      });
    };
    sync();
    mounted = true;
    const ro = new ResizeObserver(sync);
    ro.observe(el);
    return () => ro.disconnect();
  }, []);

  const go = (next: 'effort' | 'models', nextDir: 1 | -1) => {
    setAnimateHeight(true);
    setNav({ view: next, dir: nextDir });
  };

  return (
    <div
      style={{
        height: height ?? undefined,
        overflow: 'hidden',
        transition: !reduced && animateHeight ? 'height 230ms cubic-bezier(0.22, 1, 0.36, 1)' : undefined,
      }}
      className="relative"
    >
      <div ref={measureRef} className="relative overflow-x-clip">
        <AnimatePresence mode="popLayout" initial={false} custom={dir}>
          {activeView === 'effort' ? (
            <motion.div
              key="effort"
              custom={dir}
              variants={reduced ? undefined : MODEL_VIEW_VARIANTS}
              initial={reduced ? { opacity: 0 } : 'initial'}
              animate={reduced ? { opacity: 1, transition: { duration: 0.09 } } : 'animate'}
              exit={reduced ? { opacity: 0, transition: { duration: 0.06 } } : 'exit'}
            >
              <EffortPopoverCard
                modelName={p.modelName}
                promoBadge={p.promoBadge}
                effortLabel={p.effortText}
                stops={p.stops}
                value={p.effortNow}
                note={p.note}
                onEffort={p.onEffort}
                onSwitchModel={() => go('models', 1)}
                extra={p.lineSection}
              />
            </motion.div>
          ) : (
            <motion.div
              key="models"
              custom={dir}
              variants={reduced ? undefined : MODEL_VIEW_VARIANTS}
              initial={reduced ? { opacity: 0 } : 'initial'}
              animate={reduced ? { opacity: 1, transition: { duration: 0.09 } } : 'animate'}
              exit={reduced ? { opacity: 0, transition: { duration: 0.06 } } : 'exit'}
            >
              {p.canEffort && <ModelListBackHeader onBack={() => go('effort', -1)} />}
              <ModelPickerBody
                models={p.models}
                locked={p.locked}
                imgModels={p.imgModels}
                currentId={p.currentId}
                imgCurrentId={p.imgCurrentId}
                imgActive={p.imgActive}
                imgNote={p.imgNote}
                onPickImg={p.onPickImg}
                onPick={id => {
                  const hasEffort = p.onPickModel(id);
                  if (hasEffort) go('effort', -1);
                  else p.onClose();
                }}
              >
                {!p.canEffort && p.lineSection}
              </ModelPickerBody>
            </motion.div>
          )}
        </AnimatePresence>
      </div>
    </div>
  );
}
