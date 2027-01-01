// 输入框“+”菜单，条目和顺序对照 Claude：上传文件、技能、连接器、设计系统、添加插件、设备，分隔线后是研究与记忆。
// 带箭头的条目向旁边弹出子菜单；窗口太窄时子菜单贴在条目下方，整体尺寸随可用空间收缩。
import { tr } from '../i18n';
import { useEffect, useLayoutEffect, useRef, useState } from 'react';
import { createPortal } from 'react-dom';
import { AnimatePresence, motion } from 'motion/react';
import { ArrowLeft, Brain, Check, ChevronRight, Code2, FileArchive, GitBranch, Globe, ImagePlus, Laptop, Layers, Palette, Paperclip, Smile, Plug, Plus, Puzzle, ShieldCheck, Telescope, Terminal, Video } from 'lucide-react';
import { getHost } from '../lib/api';
import { EASE_OUT, useReducedMotion } from '../lib/overlay';
import { nextSearchMode, openUpgrade, SEARCH_MODE_LABEL, UpgradeChip, usePlan, type SearchMode } from '../lib/plan';
import { PERMISSIONS, PermissionMenuList, type CodeSource } from './Code';
import type { CodeInfo } from './Sidebar';
import type { PersonaRef } from '../lib/personaPrefs';
import { cx, IncognitoIcon, MenuItem, Popover } from './ui';

const ENGINES: { k: 'builtin' | 'pi' | 'opencode'; label: string; hint: string }[] = [
  { k: 'opencode', label: 'OpenCode', hint: tr('OpenCode 完整引擎（推荐）') },
  { k: 'builtin', label: tr('内置'), hint: tr('默认引擎，网页、手机、桌面都能用') },
  { k: 'pi', label: tr('高级编码'), hint: tr('更擅长长程任务：精确编辑、上下文压缩') },
];

/** Code 模式的“添加代码”与“权限”（不传就不显示） */
export type CodePlus = {
  /** 会话已经创建：代码来源与权限不能再改 */
  started: boolean; source: CodeSource | null; uploading: boolean;
  onPickArchive: () => void; onRepo: (repo: string, branch: string) => void; onDir: (dir: string) => void; onRemove: () => void;
  permission: CodeInfo['permission']; onPermission: (p: CodeInfo['permission']) => void; desktop: boolean;
  /** 执行引擎：只有后端 / 套餐可用时传 engines（pi = 当前环境下能否选“高级编码”） */
  engines?: { pi?: boolean; opencode?: boolean }; engine?: 'builtin' | 'pi' | 'opencode'; onEngine?: (e: 'builtin' | 'pi' | 'opencode') => void;
};

export type PlusData = {
  skills: { id: string; name: string; enabled: boolean }[]; onSkill: (id: string, v: boolean) => void;
  designSystems: { id: string; name: string }[]; designId: string; onDesign: (id: string) => void;
  devices: { id: string; name: string; online?: boolean; selectable?: boolean }[];
  /** 选中的远程设备 id（空 = 不使用）；再点一次取消 */
  deviceId?: string; onDevice?: (id: string) => void;
  memory: boolean; onMemory: (v: boolean) => void;
  /** 临时对话（不保存历史、不读写记忆）：只在还没开始的新对话里传 */
  temporary?: { on: boolean; onToggle: () => void };
  /** 打开设置页签；已移出设置的页签（memory、skills、connectors、plugins、design、personalization）由调用方跳到对应页面 */
  onOpenSettings: (tab: string) => void;
  /** 会话级人格：跟随账号 / 本会话关闭 / 临时选用某个人格（不传就不显示） */
  persona?: {
    mode: 'inherit' | 'off' | 'preset'; presetId: string; name: string; accountName: string;
    recent: PersonaRef[]; favs: PersonaRef[];
    onSet: (mode: 'inherit' | 'off' | 'preset', ref?: PersonaRef) => void; onPick: () => void;
  };
};

type Props = {
  data: PlusData; uploading: boolean; onPickFile: () => void;
  connectors: { id: string; name: string; tools: unknown[] }[]; mcpIds: string[]; onMcp: (ids: string[]) => void;
  searchEnabled: boolean; searchMode: SearchMode; onSearchMode: (m: SearchMode) => void;
  researchEnabled: boolean; research: boolean; onResearch: (v: boolean) => void;
  sandboxEnabled: boolean; sandbox: boolean; onSandbox: (v: boolean) => void;
  /** “生成图片”：进入聊天里的生图选项（不传就不显示这一项，例如 Code / 临时对话） */
  imageGen?: { active: boolean; onOpen: () => void };
  /** “生成视频”：进入聊天里的视频生成选项（开启视频生成时展示） */
  videoGen?: { active: boolean; onOpen: () => void };
  code?: CodePlus;
};

const row = '!py-1.5 !gap-2.5 text-[13.5px] leading-5';
const FLY_W = 232;

/** 带箭头的一行：悬停或点击后在旁边弹出子菜单（共享防抖定时器 + 透明悬停桥接，彻底杜绝跨行移动时旧定时器误关） */
function Sub({ id, sub, openSub, cancelClose, scheduleClose, icon, title, count, children }: {
  id: string;
  sub: string;
  openSub: (id: string) => void;
  cancelClose: () => void;
  scheduleClose: (expectedId?: string, delay?: number) => void;
  icon: React.ReactNode;
  title: string;
  count?: string;
  children: React.ReactNode;
}) {
  const ref = useRef<HTMLDivElement>(null);
  const flyRef = useRef<HTMLDivElement>(null);
  const openedByHover = useRef(false);
  const [pos, setPos] = useState<{ style: React.CSSProperties; origin: string; narrow: boolean; flip: boolean }>({ style: {}, origin: 'top left', narrow: false, flip: false });
  const open = sub === id;
  const reduced = useReducedMotion();

  useLayoutEffect(() => {
    const el = flyRef.current;
    if (!open || !el) return;
    const vh = window.visualViewport?.height || window.innerHeight, h = el.scrollHeight + 2;
    const top = Math.max(8, Math.min(el.getBoundingClientRect().top, vh - h - 8));
    el.style.top = top + 'px'; el.style.maxHeight = (vh - top - 8) + 'px';
  }, [open, children]);

  const show = (viaHover = false) => {
    cancelClose();
    openedByHover.current = viaHover;
    const r = ref.current?.getBoundingClientRect();
    if (!r) return;
    const vw = window.innerWidth, vh = window.visualViewport?.height || window.innerHeight;
    if (vw < 520) {
      setPos({
        style: { left: 8, width: vw - 16, top: Math.min(r.bottom + 4, vh - 180), maxHeight: Math.max(160, vh - r.bottom - 16) },
        origin: 'top center',
        narrow: true,
        flip: false,
      });
    } else {
      const flip = r.right + FLY_W + 8 > vw && r.left - FLY_W - 8 > 0;
      const top = Math.max(8, Math.min(r.top - 6, vh - 160));
      setPos({
        style: { left: flip ? r.left - FLY_W - 4 : Math.min(r.right + 4, vw - FLY_W - 8), width: FLY_W, top, maxHeight: vh - top - 12 },
        origin: flip ? 'top right' : 'top left',
        narrow: false,
        flip,
      });
    }
    openSub(id);
  };
  const hide = () => {
    openedByHover.current = false;
    scheduleClose(id, 260);
  };
  const canHover = () => typeof window !== 'undefined' && window.matchMedia('(hover: hover) and (pointer: fine)').matches;

  return (
    <div ref={ref} onMouseEnter={() => { if (canHover()) show(true); }} onMouseLeave={() => { if (canHover()) hide(); }}>
      <MenuItem className={row} icon={icon} title={title} aria-expanded={open} onClick={() => {
        if (open && !openedByHover.current) { openSub(''); }
        else { show(false); }
      }}
        right={<span className="inline-flex items-center gap-1 text-xs text-[var(--lx-text-3)]">{count}<ChevronRight size={14} /></span>} />
      {typeof document !== 'undefined' && createPortal(
        <AnimatePresence>
          {open && (
            <motion.div
              ref={flyRef}
              key={id}
              data-lx-fly
              role="menu"
              aria-label={title}
              initial={reduced ? { opacity: 0 } : { opacity: 0, scale: 0.96 }}
              animate={reduced ? { opacity: 1 } : { opacity: 1, scale: 1 }}
              exit={reduced ? { opacity: 0 } : { opacity: 0, scale: 0.97 }}
              transition={{ duration: reduced ? 0.1 : 0.14, ease: EASE_OUT }}
              onMouseEnter={() => cancelClose()}
              onMouseLeave={() => { if (canHover()) hide(); }}
              className="fixed z-[65]"
              style={{ ...pos.style, transformOrigin: pos.origin }}
            >
              {/* 透明桥接层：覆盖父菜单与弹出子菜单之间的间隙，防止鼠标横移/斜移穿过空隙时误触发关闭 */}
              {!pos.narrow && (
                <div
                  aria-hidden
                  onMouseEnter={() => cancelClose()}
                  className={cx('absolute top-0 bottom-0 w-3', pos.flip ? '-right-3' : '-left-3')}
                />
              )}
              <div
                className="lx-pop p-1.5 overflow-y-auto overscroll-contain max-h-full"
                style={{ borderRadius: 'var(--lx-radius-card)', maxHeight: pos.style.maxHeight }}
              >
                {pos.narrow && (
                  <button
                    type="button"
                    onClick={() => openSub('')}
                    className="w-full flex items-center gap-2 px-2 py-1.5 mb-1 border-b border-[var(--lx-border)] text-[13px] font-medium text-[var(--lx-text-2)] hover:text-[var(--lx-text)]"
                  >
                    <ArrowLeft size={14} />{title}
                  </button>
                )}
                {children}
              </div>
            </motion.div>
          )}
        </AnimatePresence>,
        document.body,
      )}
    </div>
  );
}
const Empty = ({ children }: { children: React.ReactNode }) => <div className="px-2.5 py-1.5 text-[13px] text-[var(--lx-text-3)]">{children}</div>;
const Sep = () => <div className="my-1 border-t border-[var(--lx-border)]" />;
const Soon = () => <span className="text-xs text-[var(--lx-text-3)]">{tr('暂未开放')}</span>;

export function PlusMenu(p: Props) {
  const d = p.data;
  const { can, offText } = usePlan();
  const [sub, setSub] = useState('');
  const closeTimer = useRef<number | undefined>(undefined);
  const cancelClose = () => { window.clearTimeout(closeTimer.current); };
  const openSub = (id: string) => { cancelClose(); setSub(id); };
  const scheduleClose = (expectedId?: string, delay = 260) => {
    cancelClose();
    closeTimer.current = window.setTimeout(() => {
      setSub(cur => (!expectedId || cur === expectedId ? '' : cur));
    }, delay);
  };
  useEffect(() => () => cancelClose(), []);
  const enabledSkills = d.skills.filter(s => s.enabled).length;
  const onConnectors = p.connectors.filter(c => p.mcpIds.includes(c.id)).length;
  const subProps = { sub, openSub, cancelClose, scheduleClose };
  const cp = p.code;
  const [gitOpen, setGitOpen] = useState(false);
  const [repo, setRepo] = useState('');
  const [branch, setBranch] = useState('');
  const [dir, setDir] = useState('');
  const repoOk = /^https:\/\/\S+$/.test(repo.trim());
  /** 套餐不含的功能：灰字 + “升级”标记，点一下直达 设置 → 套餐与账单 → 购买 */
  const Off = ({ icon, title, f }: { icon: React.ReactNode; title: string; f: string }) => (
    <MenuItem className={cx(row, 'text-[var(--lx-text-2)]')} icon={icon} title={title} hint={offText(f)} aria-disabled="true" onMouseEnter={() => scheduleClose(undefined, 140)}
      onClick={() => { openSub(''); openUpgrade(); }} right={<UpgradeChip />} />
  );
  const inp = 'h-8 w-full px-2.5 rounded-lg border border-[var(--lx-border-strong)] bg-[var(--lx-surface)] text-[13.5px] outline-none focus:border-[var(--lx-accent)]';
  return (
    <Popover up width="w-[248px]" trigger={({ open, toggle }) => (
      <button type="button" aria-label={tr('添加内容与工具')} aria-expanded={open} onClick={() => { openSub(''); toggle(); }}
        className={cx(
          'grid place-items-center h-9 w-9 rounded-lg text-[var(--lx-text-2)] hover:bg-[var(--lx-hover)] hover:text-[var(--lx-text)] transition-[background-color,color,transform] duration-150 ease-[var(--lx-ease-out)] active:scale-[0.94]',
          open && 'bg-[var(--lx-hover)] text-[var(--lx-text)]',
        )}>
        {p.uploading
          ? <span className="h-4 w-4 rounded-full border-2 border-current border-t-transparent animate-spin" />
          : <Plus size={20} strokeWidth={1.6} className={cx('transition-transform duration-150 ease-[var(--lx-ease-out)]', open && 'rotate-45')} />}
      </button>
    )}>
      {close => (
        <div role="menu" onMouseLeave={() => undefined}>
          <MenuItem className={row} icon={<Paperclip size={17} />} title={tr('上传或添加文件')} right={<span className="text-xs text-[var(--lx-text-3)]">Ctrl+U</span>} onMouseEnter={() => scheduleClose(undefined, 140)} onClick={() => { close(); p.onPickFile(); }} />
          {cp && !cp.started && (can('code')
            ? <Sub id="code" {...subProps} icon={<Code2 size={17} />} title={tr('添加代码')} count={cp.source ? '1' : undefined}>
              <MenuItem className={row} icon={<FileArchive size={16} />} title={tr('上传压缩包')} hint={cp.uploading ? tr('上传中…') : undefined} disabled={cp.uploading}
                right={cp.source?.kind === 'archive' ? <Check size={15} /> : undefined} onClick={() => { close(); cp.onPickArchive(); }} />
              <div className="px-2.5 -mt-1 pb-1 text-xs text-[var(--lx-text-3)]">{tr('zip / tgz / tar.gz，最大 20MB；也可直接拖进输入框')}</div>
              <MenuItem className={row} icon={<GitBranch size={16} />} title={tr('Git 仓库')} aria-expanded={gitOpen}
                right={cp.source?.kind === 'repo' ? <Check size={15} /> : <ChevronRight size={14} className={cx('text-[var(--lx-text-3)] transition-transform duration-150 ease-[var(--lx-ease-out)]', gitOpen && 'rotate-90')} />}
                onClick={() => { setGitOpen(v => !v); if (cp.source?.kind === 'repo') { setRepo(cp.source.repo); setBranch(cp.source.branch); } }} />
              {gitOpen && (
                <form className="px-2.5 pb-2 pt-1 flex flex-col gap-2" onSubmit={e => { e.preventDefault(); if (!repoOk) return; cp.onRepo(repo.trim(), branch.trim()); setGitOpen(false); close(); }}>
                  <input className={inp} aria-label={tr('Git 仓库地址')} value={repo} onChange={e => setRepo(e.target.value)} placeholder={tr('https://github.com/用户/仓库.git')} autoFocus inputMode="url" />
                  <input className={inp} aria-label={tr('分支（可选）')} value={branch} onChange={e => setBranch(e.target.value)} placeholder={tr('分支（可选，默认主分支）')} />
                  <div className="text-xs text-[var(--lx-text-3)]">{tr('开始时会克隆到云端沙箱')}</div>
                  <button type="submit" disabled={!repoOk} className="h-8 rounded-lg bg-[var(--lx-accent)] text-[var(--lx-accent-fg)] text-[13.5px] disabled:opacity-40">{tr('使用这个仓库')}</button>
                </form>
              )}
              {cp.desktop && <>
                <MenuItem className={row} icon={<Laptop size={16} />} title={tr('本机目录')} right={cp.source?.kind === 'dir' ? <Check size={15} /> : undefined} onClick={() => setGitOpen(false)} />
                {getHost().pickFolder && <div className="px-2.5 pb-1.5"><button type="button" onClick={async () => { const p = await getHost().pickFolder?.(); if (p) { setDir(p); cp.onDir(p); close(); } }} className="w-full h-8 rounded-lg border border-[var(--lx-border-strong)] text-[13.5px] hover:bg-[var(--lx-hover)]">{tr('选择文件夹…')}</button></div>}
                <form className="px-2.5 pb-2 flex gap-1.5" onSubmit={e => { e.preventDefault(); if (!dir.trim()) return; cp.onDir(dir.trim()); close(); }}>
                  <input className={inp} aria-label={tr('本机目录')} value={dir} onChange={e => setDir(e.target.value)} placeholder={tr('本机项目目录')} />
                  <button type="submit" disabled={!dir.trim()} className="shrink-0 h-8 px-3 rounded-lg bg-[var(--lx-accent)] text-[var(--lx-accent-fg)] text-[13.5px] disabled:opacity-40">{tr('确定')}</button>
                </form>
              </>}
              {cp.source && <><Sep /><MenuItem className={row} title={tr('移除当前代码')} danger onClick={() => { cp.onRemove(); close(); }} /></>}
            </Sub>
            : <Off icon={<Code2 size={17} />} title={tr('添加代码')} f="code" />)}
          {cp && !cp.started && can('code') && (
            <Sub id="codeperm" {...subProps} icon={<ShieldCheck size={17} />} title={tr('权限')} count={PERMISSIONS.find(x => x.k === cp.permission)?.shortLabel}>
              <PermissionMenuList title="" items={PERMISSIONS} value={cp.permission} onSelect={k => cp.onPermission(k)} />
            </Sub>
          )}
          {cp && !cp.started && (cp.engines?.pi || cp.engines?.opencode) && cp.onEngine && (
            <Sub id="codeengine" {...subProps} icon={<Terminal size={17} />} title={tr('引擎')} count={ENGINES.find(x => x.k === cp.engine)?.label}>
              {ENGINES.filter(x => x.k === 'builtin' || cp.engines?.[x.k]).map(x => <MenuItem key={x.k} className={row} title={x.label} hint={x.hint} right={x.k === (cp.engine ?? 'builtin') ? <Check size={15} /> : undefined} onClick={() => cp.onEngine?.(x.k)} />)}
            </Sub>
          )}
          <Sep />
          {can('skills') ? <Sub id="skills" {...subProps} icon={<Puzzle size={17} />} title={tr('技能')} count={enabledSkills ? String(enabledSkills) : undefined}>
            {d.skills.length === 0 && <Empty>{tr('还没有技能')}</Empty>}
            {d.skills.map(s => <MenuItem key={s.id} className={row} title={s.name} checked={s.enabled} onClick={() => d.onSkill(s.id, !s.enabled)} />)}
            <Sep />
            <MenuItem className={row} icon={<Layers size={16} />} title={tr('管理技能')} onClick={() => { close(); d.onOpenSettings('skills'); }} />
            <MenuItem className={row} icon={<Plus size={16} />} title={tr('浏览技能')} onClick={() => { close(); d.onOpenSettings('skills:market'); }} />
          </Sub> : <Off icon={<Puzzle size={17} />} title={tr('技能')} f="skills" />}
          {can('mcp') ? <Sub id="connectors" {...subProps} icon={<Plug size={17} />} title={tr('连接器')} count={onConnectors ? String(onConnectors) : undefined}>
            <MenuItem className={row} icon={<Plus size={16} />} title={tr('浏览连接器')} onClick={() => { close(); d.onOpenSettings('connectors:market'); }} />
            <MenuItem className={row} icon={<Plus size={16} />} title={tr('添加连接器')} onClick={() => { close(); d.onOpenSettings('connectors'); }} />
            <MenuItem className={row} icon={<Layers size={16} />} title={tr('管理连接器')} onClick={() => { close(); d.onOpenSettings('connectors'); }} />
            {p.connectors.length > 0 && <Sep />}
            {p.connectors.map(c => {
              const on = p.mcpIds.includes(c.id);
              const set = (v: boolean) => p.onMcp(v ? [...p.mcpIds, c.id] : p.mcpIds.filter(x => x !== c.id));
              return <MenuItem key={c.id} className={row} title={c.name} checked={on} onClick={() => set(!on)} />;
            })}
          </Sub> : <Off icon={<Plug size={17} />} title={tr('连接器')} f="mcp" />}
          <Sub id="design" {...subProps} icon={<Palette size={17} />} title={tr('设计系统')}>
            <MenuItem className={row} title={tr('不使用')} right={!d.designId ? <Check size={15} /> : undefined} onClick={() => d.onDesign('')} />
            {d.designSystems.map(s => <MenuItem key={s.id} className={row} title={s.name} right={d.designId === s.id ? <Check size={15} /> : undefined} onClick={() => d.onDesign(s.id)} />)}
            <Sep />
            <MenuItem className={row} icon={<Layers size={16} />} title={tr('管理设计系统')} onClick={() => { close(); d.onOpenSettings('design'); }} />
          </Sub>
          <MenuItem className={row} icon={<Puzzle size={17} />} title={tr('添加插件')} onMouseEnter={() => scheduleClose(undefined, 140)} onClick={() => { close(); d.onOpenSettings('plugins'); }} />
          {d.persona && (() => {
            const ps = d.persona;
            const label = ps.mode === 'off' ? tr('关闭') : ps.mode === 'preset' ? ps.name : ps.accountName ? tr('跟随账号') : '';
            const seen = new Set<string>();
            const quick = [...ps.favs, ...ps.recent].filter(x => (seen.has(x.id) ? false : (seen.add(x.id), true))).slice(0, 5);
            return (
              <Sub id="persona" {...subProps} icon={<Smile size={17} />} title={tr('人格')} count={label || undefined}>
                <MenuItem className={row} title={tr('跟随账号')} hint={ps.accountName ? tr('当前：{0}', ps.accountName) : tr('账号还没有设置人格')} right={ps.mode === 'inherit' ? <Check size={15} /> : undefined} onClick={() => { ps.onSet('inherit'); close(); }} />
                <MenuItem className={row} title={tr('本会话关闭')} right={ps.mode === 'off' ? <Check size={15} /> : undefined} onClick={() => { ps.onSet('off'); close(); }} />
                {quick.length > 0 && <><Sep />{quick.map(x => <MenuItem key={x.id} className={row} title={x.name} right={ps.mode === 'preset' && ps.presetId === x.id ? <Check size={15} /> : undefined} onClick={() => { ps.onSet('preset', x); close(); }} />)}</>}
                <Sep />
                <MenuItem className={row} icon={<Plus size={16} />} title={tr('选择人格…')} onClick={() => { close(); ps.onPick(); }} />
                <MenuItem className={row} icon={<Layers size={16} />} title={tr('管理我的人格')} onClick={() => { close(); d.onOpenSettings('personalization'); }} />
              </Sub>
            );
          })()}
          <Sub id="devices" {...subProps} icon={<Laptop size={17} />} title={tr('远程主机')} count={d.devices.find(x => x.id === d.deviceId)?.name || (d.devices.some(x => x.online !== false && x.selectable !== false) ? tr('自动') : undefined)}>
            {d.devices.length === 0 && <Empty>{tr('没有已连接的桌面主机。在电脑上登录桌面客户端并开启「远程控制」即可。')}</Empty>}
            {d.devices.length > 0 && (
              <MenuItem className={row} title={tr('自动（模型可按需调用）')} hint={tr('不固定单台主机，在线设备可自动调用')} right={!d.deviceId ? <Check size={15} /> : undefined} onClick={() => { if (d.deviceId) d.onDevice?.(d.deviceId); close(); }} />
            )}
            {d.devices.map(x => <MenuItem key={x.id} className={row} title={x.name} disabled={x.selectable === false && d.deviceId !== x.id}
              hint={x.online === false ? tr('离线') : x.selectable === false ? tr('在线 · 未开启远程控制') : tr('在线 · 可远程访问')}
              onClick={() => { d.onDevice?.(x.id); close(); }}
              right={d.deviceId === x.id ? <Check size={15} /> : undefined} />)}
          </Sub>

          {p.imageGen && (can('imageGen') ? <MenuItem className={row} icon={<ImagePlus size={17} />} title={tr('生成图片')} onMouseEnter={() => scheduleClose(undefined, 140)} onClick={() => { close(); p.imageGen!.onOpen(); }} right={p.imageGen.active ? <Check size={15} /> : undefined} />
            : <Off icon={<ImagePlus size={17} />} title={tr('生成图片')} f="imageGen" />)}
          {p.videoGen && (can('videoGen') ? <MenuItem className={row} icon={<Video size={17} />} title={tr('生成视频')} onMouseEnter={() => scheduleClose(undefined, 140)} onClick={() => { close(); p.videoGen!.onOpen(); }} right={p.videoGen.active ? <Check size={15} /> : undefined} />
            : <Off icon={<Video size={17} />} title={tr('生成视频')} f="videoGen" />)}

          <Sep />
          {p.searchEnabled && (can('webSearch') ? <MenuItem className={row} icon={<Globe size={17} />} title={tr('联网搜索')} hint={tr('本对话')} onMouseEnter={() => scheduleClose(undefined, 140)} onClick={() => p.onSearchMode(nextSearchMode(p.searchMode))} right={<span className="text-xs text-[var(--lx-text-3)]" aria-label={tr('联网搜索：{0}', SEARCH_MODE_LABEL[p.searchMode])}>{SEARCH_MODE_LABEL[p.searchMode]}</span>} />
            : <Off icon={<Globe size={17} />} title={tr('联网搜索')} f="webSearch" />)}

          <Sep />
          {can('research') || !p.researchEnabled ? <MenuItem className={row} icon={<Telescope size={17} />} title={tr('研究')} hint={p.researchEnabled ? tr('本对话') : undefined} onMouseEnter={() => scheduleClose(undefined, 140)} onClick={() => p.researchEnabled && p.onResearch(!p.research)}
            right={p.researchEnabled ? (p.research ? <Check size={15} /> : undefined) : <Soon />} />
            : <Off icon={<Telescope size={17} />} title={tr('研究')} f="research" />}
          <Sub id="memory" {...subProps} icon={<Brain size={17} />} title={tr('记忆')} count={d.temporary?.on ? tr('临时对话') : d.memory ? tr('开') : tr('关')}>
            <MenuItem className={row} title={tr('使用记忆')} hint={tr('账号级')} checked={d.memory} onClick={() => d.onMemory(!d.memory)} />
            {d.temporary && <MenuItem className={row} icon={<IncognitoIcon size={16} />} title={tr('临时对话')} hint={tr('不保存历史，也不读写记忆')} checked={d.temporary.on} onClick={() => d.temporary!.onToggle()} />}
            {!d.temporary && <Empty>{tr('只想让某次对话不读写记忆：开始新对话时打开“临时对话”。')}</Empty>}
            <Sep />
            <MenuItem className={row} icon={<Layers size={16} />} title={tr('管理记忆')} onClick={() => { close(); d.onOpenSettings('memory'); }} />
          </Sub>
        </div>
      )}
    </Popover>
  );
}
