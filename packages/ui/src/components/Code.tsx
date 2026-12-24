import { tr } from '../i18n';
import { useState } from 'react';
import { Check, ChevronDown, Cloud, Eye, FileArchive, GitBranch, Info, Laptop, Loader2, Lock, Shield, ShieldAlert, X } from 'lucide-react';
import { api, ApiError } from '../lib/api';
import type { CodeInfo } from './Sidebar';
import { MenuItem, Popover, cx } from './ui';

export type PermOption<K extends string = CodeInfo['permission']> = {
  k: K;
  label: string;
  shortLabel: string;
  hint: string;
  icon: React.ReactNode;
};

export const PERMISSIONS: PermOption[] = [
  { k: 'plan', label: tr('先出计划'), shortLabel: tr('计划'), hint: tr('仅出方案，不修改或执行命令'), icon: <Eye size={13.5} strokeWidth={1.6} /> },
  { k: 'ask', label: tr('手动询问'), shortLabel: tr('手动'), hint: tr('写入与敏感操作前先询问确认'), icon: <Lock size={13.5} strokeWidth={1.6} /> },
  { k: 'auto', label: tr('自动'), shortLabel: tr('自动'), hint: tr('自动判断命令与工具是否执行'), icon: <Shield size={13.5} strokeWidth={1.6} /> },
  { k: 'turbo', label: 'Turbo', shortLabel: 'Turbo', hint: tr('放行非高危操作，高危仍确认'), icon: <ShieldAlert size={13.5} strokeWidth={1.6} /> },
];

export const CHAT_PERMISSIONS: PermOption<'ask' | 'auto' | 'turbo'>[] = [
  { k: 'ask', label: tr('手动询问'), shortLabel: tr('手动'), hint: tr('写入与敏感操作前先询问确认'), icon: <Lock size={13.5} strokeWidth={1.6} /> },
  { k: 'auto', label: tr('自动'), shortLabel: tr('自动'), hint: tr('自动判断命令与工具是否执行'), icon: <Shield size={13.5} strokeWidth={1.6} /> },
  { k: 'turbo', label: 'Turbo', shortLabel: 'Turbo', hint: tr('放行非高危操作，高危仍确认'), icon: <ShieldAlert size={13.5} strokeWidth={1.6} /> },
];

export function permIconSmall(k: string) {
  switch (k) {
    case 'plan': return <Eye size={13} strokeWidth={1.65} />;
    case 'ask': return <Lock size={13} strokeWidth={1.65} />;
    case 'turbo': return <ShieldAlert size={13} strokeWidth={1.65} />;
    default: return <Shield size={13} strokeWidth={1.65} />;
  }
}

/** 精致紧凑两行式权限选择列表（图标 + 标题 + 单行说明 + 勾选），用于输入框底栏、项目设置与 + 菜单 */
export function PermissionMenuList<K extends string>({
  title = tr('本地权限'),
  items,
  value,
  defaultValue,
  onSelect,
}: {
  title?: string;
  items: PermOption<K>[];
  value: K;
  defaultValue?: K;
  onSelect: (k: K) => void;
}) {
  return (
    <div>
      {title && (
        <div className="px-2 pt-1 pb-0.5 text-[10.5px] leading-[14px] font-medium tracking-[0.01em] text-[var(--lx-text-3)] select-none">
          {title}
        </div>
      )}
      <div role="listbox" aria-label={title || tr('本地权限')} className="flex flex-col">
        {items.map(item => {
          const active = item.k === value;
          return (
            <button
              key={item.k}
              type="button"
              role="option"
              aria-selected={active}
              onClick={() => onSelect(item.k)}
              className="group w-full flex items-center gap-2 px-2 py-[4.5px] rounded-[7px] text-left transition-[background-color,transform] duration-100 hover:bg-[var(--lx-hover)] focus-visible:outline-none focus-visible:bg-[var(--lx-hover)] active:scale-[0.99]"
            >
              <span className={cx(
                'w-3.5 h-3.5 grid place-items-center shrink-0 transition-colors duration-100',
                active ? 'text-[var(--lx-text)]' : 'text-[var(--lx-text-2)] group-hover:text-[var(--lx-text)]',
              )}>
                {item.icon}
              </span>
              <span className="flex-1 min-w-0">
                <span className="flex items-center gap-1.5">
                  <span className="text-[12px] font-[480] text-[var(--lx-text)] leading-[15px]">
                    {item.label}
                  </span>
                  {defaultValue === item.k && (
                    <span
                      title={tr('来自账号设置中的默认权限')}
                      className="inline-flex items-center gap-[2.5px] px-1.5 h-[15px] rounded-[4px] text-[9.5px] leading-none font-normal bg-[var(--lx-hover)] text-[var(--lx-text-2)] shrink-0"
                    >{tr('来自设置')}<Info size={9.5} strokeWidth={1.7} className="opacity-65" />
                    </span>
                  )}
                </span>
                <span className="block text-[10.5px] text-[var(--lx-text-3)] leading-[13.5px] mt-[1px] truncate">
                  {item.hint}
                </span>
              </span>
              <span className="w-3.5 shrink-0 flex items-center justify-end">
                {active && <Check size={12.5} strokeWidth={1.9} className="text-[var(--lx-text)]" />}
              </span>
            </button>
          );
        })}
      </div>
    </div>
  );
}
export const ENVIRONMENTS: { k: CodeInfo['environment']; label: string; hint: string; icon: React.ReactNode }[] = [
  { k: 'cloud', label: tr('云端沙箱'), hint: tr('在你专属的沙箱里运行，可克隆仓库'), icon: <Cloud size={15} /> },
  { k: 'local', label: tr('本机'), hint: tr('通过桌面客户端在本机目录里运行'), icon: <Laptop size={15} /> },
];

const chip = (open: boolean) => cx('inline-flex items-center gap-1.5 h-8 px-2.5 rounded-lg text-[14px] border border-[var(--lx-border-strong)] bg-[var(--lx-surface)] hover:bg-[var(--lx-hover)]', open && 'bg-[var(--lx-hover)]');

/** Code 模式新建会话页上方的“环境 / 仓库 / 分支 / 权限”栏 */
export function CodeSetup({ value, onChange, desktop }: { value: CodeInfo; onChange: (c: CodeInfo) => void; desktop: boolean }) {
  const env = ENVIRONMENTS.find(e => e.k === value.environment) ?? ENVIRONMENTS[0];
  const perm = PERMISSIONS.find(p => p.k === value.permission) ?? PERMISSIONS[0];
  const [showRepo, setShowRepo] = useState(!!value.repo);
  const envs = ENVIRONMENTS.filter(e => e.k === 'cloud' || desktop);
  return (
    <div className="flex flex-wrap items-center gap-2 mb-3">
      <Popover width="w-72" trigger={({ open, toggle }) => (
        <button type="button" aria-expanded={open} aria-label={tr('运行环境')} onClick={toggle} className={chip(open)}>{env.icon}{env.label}<ChevronDown size={14} className="text-[var(--lx-text-2)]" /></button>
      )}>
        {close => <div role="listbox" aria-label={tr('运行环境')}>{envs.map(e => (
          <MenuItem key={e.k} icon={e.icon} title={e.label} hint={e.hint} right={e.k === value.environment ? <Check size={16} /> : undefined} onClick={() => { onChange({ ...value, environment: e.k }); close(); }} />
        ))}</div>}
      </Popover>
      {value.environment === 'cloud' && (showRepo ? (
        <>
          <input aria-label={tr('Git 仓库地址')} value={value.repo ?? ''} onChange={e => onChange({ ...value, repo: e.target.value })} placeholder="https://github.com/owner/repo.git"
            className="h-8 w-[300px] max-w-full px-3 rounded-lg border border-[var(--lx-border-strong)] bg-[var(--lx-surface)] text-[14px] outline-none" />
          <label className="inline-flex items-center gap-1.5 h-8 px-2.5 rounded-lg border border-[var(--lx-border-strong)] bg-[var(--lx-surface)] text-[14px]">
            <GitBranch size={14} className="text-[var(--lx-text-2)]" />
            <input aria-label={tr('分支')} value={value.branch ?? ''} onChange={e => onChange({ ...value, branch: e.target.value })} placeholder={tr('分支（可选）')} className="w-24 bg-transparent outline-none" />
          </label>
        </>
      ) : (
        <button type="button" onClick={() => setShowRepo(true)} className={chip(false)}><GitBranch size={14} className="text-[var(--lx-text-2)]" />{tr('选择仓库')}</button>
      ))}
      {value.environment === 'local' && (
        <input aria-label={tr('本机目录')} value={value.dir ?? ''} onChange={e => onChange({ ...value, dir: e.target.value })} placeholder={tr('本机项目目录')}
          className="h-8 w-[300px] max-w-full px-3 rounded-lg border border-[var(--lx-border-strong)] bg-[var(--lx-surface)] text-[14px] outline-none" />
      )}
      <Popover width="w-[224px]" panelClass="p-1 lx-perm-pop" trigger={({ open, toggle }) => (
        <button type="button" aria-expanded={open} aria-label={tr('权限模式')} onClick={toggle} className={chip(open)}>{permIconSmall(perm.k)}{perm.label}<ChevronDown size={14} className="text-[var(--lx-text-2)]" /></button>
      )}>
        {close => (
          <PermissionMenuList
            title={tr('本地权限')}
            items={PERMISSIONS}
            value={value.permission}
            onSelect={k => { onChange({ ...value, permission: k }); close(); }}
          />
        )}
      </Popover>
    </div>
  );
}

type GitRes = { ok?: boolean; output?: string; diff?: string; status?: string; truncated?: boolean };

/** Code 会话顶部的 Git 面板：查看变更、提交、推送（仅云端会话） */
export function CodeGit({ chatId }: { chatId: string }) {
  const [out, setOut] = useState('');
  const [msg, setMsg] = useState('');
  const [busy, setBusy] = useState(false);
  async function run(action: 'status' | 'diff' | 'commit' | 'push') {
    setBusy(true);
    try {
      const r = await api<GitRes>(`/chats/${chatId}/git`, 'POST', { action, ...(action === 'commit' ? { message: msg } : {}) });
      setOut((r.output ?? r.diff ?? r.status ?? '').trim() || (r.ok === false ? tr('失败') : tr('完成')));
      if (action === 'commit' && r.ok !== false) setMsg('');
    } catch (e) { setOut(e instanceof ApiError ? e.message : tr('操作失败')); } finally { setBusy(false); }
  }
  return (
    <Popover width="w-[360px]" trigger={({ open, toggle }) => (
      <button type="button" aria-expanded={open} aria-label="Git" onClick={() => { toggle(); if (!open) run('status'); }} className={chip(open)}><GitBranch size={14} />Git</button>
    )}>
      {() => (
        <div className="p-2 flex flex-col gap-2">
          <pre className="max-h-40 overflow-auto text-[12px] p-2 rounded-lg bg-[var(--lx-card)] whitespace-pre-wrap">{out || tr('加载中…')}</pre>
          <input value={msg} onChange={e => setMsg(e.target.value)} placeholder={tr('提交说明')} aria-label={tr('提交说明')} className="h-8 px-3 rounded-lg border border-[var(--lx-border-strong)] bg-[var(--lx-surface)] text-[14px] outline-none" />
          <div className="flex gap-2 justify-end">
            <button type="button" disabled={busy} className={chip(false)} onClick={() => run('diff')}>{tr('差异')}</button>
            <button type="button" disabled={busy || !msg.trim()} className={chip(false)} onClick={() => run('commit')}>{tr('提交')}</button>
            <button type="button" disabled={busy} className={chip(false)} onClick={() => run('push')}>{tr('推送')}</button>
          </div>
        </div>
      )}
    </Popover>
  );
}

/** Code 会话的代码来源：压缩包（已上传）/ Git 仓库 / 本机目录（仅桌面端） */
export type CodeSource =
  | { kind: 'archive'; fileId: string; name: string }
  | { kind: 'repo'; repo: string; branch: string }
  | { kind: 'dir'; dir: string };

export const ARCHIVE_MAX_MB = 20;
export const isArchiveName = (n: string) => /\.(zip|tgz|tar\.gz)$/i.test(n.trim());

/** 仓库地址显示成 owner/repo */
export function repoShort(url: string) {
  const t = url.trim().replace(/\.git$/i, '').replace(/\/+$/, '');
  const m = t.match(/([^/:]+\/[^/:]+)$/);
  return m ? m[1] : t;
}
export function sourceLabel(s: CodeSource) {
  return s.kind === 'archive' ? s.name : s.kind === 'repo' ? repoShort(s.repo) + (s.branch.trim() ? `@${s.branch.trim()}` : '') : s.dir;
}

/** 新建 Code 会话 / 上传压缩包时的错误：给出友好中文提示（没有认识的错误码就用后端给的 message） */
export function codeErrorText(e: unknown): string | null {
  if (!(e instanceof ApiError)) return null;
  switch (e.code) {
    case 'code.archive_invalid': return tr('这个压缩包无法使用：请确认是未加密的 zip 或 tar.gz，且不含符号链接、非法路径或损坏文件，重新打包后再试。');
    case 'code.archive_too_large': return tr('压缩包解压后太大（文件数、单文件或总大小超限）。请删掉 node_modules、构建产物等再重新打包，或改用 Git 仓库。');
    case 'code.sandbox_unavailable': return tr('云端沙箱暂时不可用，会话没有创建。请稍后重试，或联系管理员检查沙箱服务。');
    case 'file.not_found': return tr('上传的压缩包已失效或找不到了，请重新添加。');
    default: return null;
  }
}

/** 输入栏上方的代码来源 chip：上传中（可取消）/ 已添加（可移除）；onRemove 不传表示只读（会话已开始） */
export function CodeSourceChip({ source, uploading, name, onRemove }: { source?: CodeSource | null; uploading?: boolean; name?: string; onRemove?: () => void }) {
  const icon = uploading ? <Loader2 size={14} className="animate-spin" /> : source?.kind === 'archive' ? <FileArchive size={14} /> : <GitBranch size={14} />;
  const text = uploading ? tr('上传中… {0}', name ?? '') : source ? sourceLabel(source) : name ?? '';
  return (
    <span className="inline-flex items-center gap-2 h-8 pl-2.5 pr-1 text-sm rounded-lg border border-[var(--lx-border)] bg-[var(--lx-bg)] max-w-full" title={text}>
      {icon}
      <span className="max-w-56 max-sm:max-w-40 truncate">{text}</span>
      {onRemove
        ? <button type="button" aria-label={uploading ? tr('取消上传') : tr('移除 {0}', text)} onClick={onRemove} className="grid place-items-center h-6 w-6 rounded-md text-[var(--lx-text-3)] hover:bg-[var(--lx-hover)]"><X size={14} /></button>
        : <span className="w-1" />}
    </span>
  );
}
