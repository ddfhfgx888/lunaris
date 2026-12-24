// 账户菜单里的账号区：当前账号 + 本机已登录过的其它账号（一键切换，不用重新输入密码）、添加账号、退出单个账号。
// 存储与切换流程见 lib/accounts.ts。
import { tr } from '../i18n';
import { useState } from 'react';
import { Check, Loader2, LogOut, Plus } from 'lucide-react';
import { beginAddAccount, EXPIRED_TEXT, signOutAccount, switchAccount, useAccounts, useProfile, type SavedAccount } from '../lib/accounts';
import { ApiError } from '../lib/api';
import { showToast } from '../lib/copy';
import { Avatar, cx } from './ui';

const label = (a: { displayName?: string | null; email: string }) => a.displayName?.trim() || a.email.split('@')[0];

export function AccountSection({ email, close }: { email: string; close: () => void }) {
  const { active, accounts } = useAccounts();
  const me = useProfile();
  const [busy, setBusy] = useState('');
  const others = accounts.filter(a => a.userId !== (me?.id ?? active));

  async function go(a: SavedAccount) {
    if (busy) return;
    if (a.expired) { showToast(EXPIRED_TEXT, 'err'); close(); beginAddAccount(a.email); return; }
    setBusy(a.userId);
    try { await switchAccount(a.userId); close(); showToast(tr('已切换到 {0}', a.email)); } catch (e) {
      showToast(e instanceof ApiError ? e.message : tr('切换失败'), 'err');
    } finally { setBusy(''); }
  }

  return (
    <div className="pb-1">
      <div className="flex items-center gap-2.5 px-2.5 py-2">
        <Avatar name={me ? label(me) : email} src={me?.avatarUrl} size={28} />
        <span className="min-w-0 flex-1">
          <span className="block truncate text-[14px]">{me ? label(me) : email.split('@')[0]}</span>
          <span className="block truncate text-[12px] text-[var(--lx-text-2)]">{email}</span>
        </span>
        <Check size={16} className="shrink-0 text-[var(--lx-accent)]" aria-label={tr('当前账号')} />
      </div>
      {others.map(a => (
        <div key={a.userId} className="group relative">
          <button type="button" role="menuitem" disabled={!!busy} onClick={() => go(a)} title={a.expired ? EXPIRED_TEXT : tr('切换到 {0}', a.email)}
            className="w-full flex items-center gap-2.5 px-2.5 py-2 pr-10 rounded-lg text-left hover:bg-[var(--lx-hover)] disabled:opacity-60 transition-[background-color,transform] duration-100 ease-[var(--lx-ease-out)] active:scale-[0.985]">
            <Avatar name={label(a)} src={a.avatarUrl} size={28} className={cx(a.expired && 'opacity-50')} />
            <span className="min-w-0 flex-1">
              <span className="block truncate text-[14px]">{label(a)}</span>
              <span className={cx('block truncate text-[12px]', a.expired ? 'text-[var(--lx-danger)]' : 'text-[var(--lx-text-2)]')}>{a.expired ? tr('登录已过期，点击重新登录') : a.email}</span>
            </span>
            {busy === a.userId && <Loader2 size={15} className="shrink-0 animate-spin text-[var(--lx-text-2)]" />}
          </button>
          <button type="button" aria-label={tr('退出 {0}', a.email)} title={tr('退出此账号（从本机移除）')} disabled={!!busy}
            onClick={() => { void signOutAccount(a.userId); showToast(tr('已退出 {0}', a.email)); }}
            className="lx-hover-reveal absolute right-1.5 top-1/2 -translate-y-1/2 grid place-items-center h-7 w-7 rounded-md text-[var(--lx-text-2)] hover:text-[var(--lx-text)] hover:bg-[var(--lx-selected)]">
            <LogOut size={14} />
          </button>
        </div>
      ))}
      <button type="button" role="menuitem" disabled={!!busy} onClick={() => { close(); beginAddAccount(); }}
        className="w-full flex items-center gap-2.5 px-2.5 py-2 rounded-lg text-left text-[14px] hover:bg-[var(--lx-hover)] transition-[background-color,transform] duration-100 ease-[var(--lx-ease-out)] active:scale-[0.985]">
        <span className="grid place-items-center h-7 w-7 rounded-full border border-dashed border-[var(--lx-border-strong)] text-[var(--lx-text-2)]"><Plus size={15} /></span>{tr('添加账号')}</button>
    </div>
  );
}

/** 登录页底部：本机保存的其它账号（当前会话过期、或正在“添加账号”时可直接切回） */
export function SavedAccountsOnLogin({ adding, onBack, onRelogin }: { adding: boolean; onBack: () => void; onRelogin: (email: string) => void }) {
  const { accounts } = useAccounts();
  const [busy, setBusy] = useState('');
  const [err, setErr] = useState('');
  if (!accounts.length && !adding) return null;
  return (
    <div className="w-full max-w-sm mx-auto mt-6 flex flex-col gap-1">
      {accounts.length > 0 && <div className="text-xs text-[var(--lx-text-2)] px-1 mb-1">{adding ? tr('已登录的账号') : tr('本机保存的账号')}</div>}
      {accounts.map(a => (
        <button key={a.userId} type="button" disabled={!!busy} title={a.expired ? EXPIRED_TEXT : tr('切换到 {0}', a.email)}
          onClick={async () => {
            if (a.expired) { onRelogin(a.email); return; }
            setBusy(a.userId); setErr('');
            try { await switchAccount(a.userId); } catch (e) {
              setErr(e instanceof ApiError ? e.message : tr('切换失败'));
              if (e instanceof ApiError && e.status === 401) onRelogin(a.email);
            } finally { setBusy(''); }
          }}
          className="flex items-center gap-2.5 px-2.5 py-2 rounded-lg text-left border border-[var(--lx-border)] hover:bg-[var(--lx-hover)] disabled:opacity-60">
          <Avatar name={label(a)} src={a.avatarUrl} size={28} className={cx(a.expired && 'opacity-50')} />
          <span className="min-w-0 flex-1">
            <span className="block truncate text-[14px]">{a.email}</span>
            {a.expired && <span className="block text-[12px] text-[var(--lx-danger)]">{EXPIRED_TEXT}{tr('（点击填入邮箱）')}</span>}
          </span>
          {busy === a.userId && <Loader2 size={15} className="animate-spin text-[var(--lx-text-2)]" />}
        </button>
      ))}
      {err && <div className="text-sm text-[var(--lx-danger)] px-1" role="alert">{err}</div>}
      {adding && <button type="button" className="mt-2 text-sm text-[var(--lx-text-2)] hover:text-[var(--lx-text)] underline underline-offset-4" onClick={onBack}>{tr('返回')}</button>}
    </div>
  );
}
