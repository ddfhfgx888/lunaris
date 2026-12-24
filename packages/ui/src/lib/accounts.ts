// 本机多账号（仿 Claude 的账号切换）。约定见 api/CHANGES.md 第 76 节，Android / Windows 按同一字段实现。
//
// - 每个账号只保存：用户 ID、邮箱、显示名、头像地址、套餐名、刷新令牌（不存密码，也不长期保存访问令牌）。
// - 当前账号的令牌仍在 'lunaris.tokens'（api.ts）；刷新轮换后由 onTokens 同步回列表。
// - 切换：用目标账号的刷新令牌换一对新令牌 → 设为当前 → 通知 App 整棵界面重新挂载（对话、缓存、草稿、轮询、流式连接随之清掉）。
// - 刷新被拒（401/403）= 该账号登录已过期：标记 expired，保留在列表里，提示“登录已过期，请重新登录该账号”，其它账号不受影响。
// - 网页端存 localStorage；关闭“在此设备记住账号”后改存 sessionStorage（api.ts secretStore）。
import { tr } from '../i18n';
import { useEffect, useState } from 'react';
import { SESSION_EXPIRED_EVENT } from './draft';
import { ACCOUNTS_KEY, ApiError, exchangeRefresh, getRefreshToken, onSessionExpired, onTokens, revokeRefresh, secretStore, setTokens, tokenUserId, type Tokens } from './api';

export type SavedAccount = {
  userId: string;
  email: string;
  displayName?: string | null;
  avatarUrl?: string | null;
  plan?: string | null;
  refreshToken: string;
  addedAt: number;
  lastUsedAt: number;
  /** 刷新令牌已失效，需要重新登录该账号 */
  expired?: boolean;
};
type Store = { v: 1; active: string | null; accounts: SavedAccount[] };

/** 最多保存的账号数（与 Claude 相近，避免列表无限增长） */
export const MAX_ACCOUNTS = 8;
export const EXPIRED_TEXT = tr('登录已过期，请重新登录该账号');

function read(): Store {
  try {
    const s = JSON.parse(secretStore().get(ACCOUNTS_KEY) ?? 'null');
    if (s && s.v === 1 && Array.isArray(s.accounts)) {
      return { v: 1, active: typeof s.active === 'string' ? s.active : null, accounts: s.accounts.filter((a: SavedAccount) => a && typeof a.userId === 'string' && typeof a.email === 'string') };
    }
  } catch { /* 损坏就当没有 */ }
  return { v: 1, active: null, accounts: [] };
}
const EVT = 'lx:accounts';
function write(s: Store) {
  secretStore().set(ACCOUNTS_KEY, JSON.stringify(s));
  window.dispatchEvent(new Event(EVT));
}

export const savedAccounts = () => read().accounts;
export const activeAccountId = () => read().active;

/** 账号列表（当前账号排第一，其余按最近使用） */
export function useAccounts(): { active: string | null; accounts: SavedAccount[] } {
  const [s, setS] = useState(read);
  useEffect(() => {
    const on = () => setS(read());
    window.addEventListener(EVT, on);
    window.addEventListener('storage', on); // 其它标签页登录 / 退出
    return () => { window.removeEventListener(EVT, on); window.removeEventListener('storage', on); };
  }, []);
  const accounts = [...s.accounts].sort((a, b) => (a.userId === s.active ? -1 : b.userId === s.active ? 1 : b.lastUsedAt - a.lastUsedAt));
  return { active: s.active, accounts };
}

/** 读到 /me 后调用：把当前账号写进列表并设为当前（“添加账号”登录成功即在这里加入，不替换其它账号） */
export function rememberCurrent(me: { id: string; email: string; displayName?: string | null; avatarUrl?: string | null; plan?: string | null }) {
  const rt = getRefreshToken();
  if (!me.id || !rt) return;
  const s = read();
  const now = Date.now();
  const old = s.accounts.find(a => a.userId === me.id);
  const acc: SavedAccount = { ...old, userId: me.id, email: me.email, displayName: me.displayName ?? null, avatarUrl: me.avatarUrl ?? null, plan: me.plan ?? null, refreshToken: rt, addedAt: old?.addedAt ?? now, lastUsedAt: now, expired: false };
  const rest = s.accounts.filter(a => a.userId !== me.id);
  // 超出上限时丢掉最久没用的（不吊销：只是不再显示）
  while (rest.length >= MAX_ACCOUNTS) rest.splice(rest.reduce((m, a, i) => (a.lastUsedAt < rest[m].lastUsedAt ? i : m), 0), 1);
  write({ v: 1, active: me.id, accounts: [acc, ...rest] });
}

/** 资料变化（改名、换头像、套餐变化）时更新列表里的展示信息 */
export function updateSavedProfile(userId: string, p: Partial<Pick<SavedAccount, 'email' | 'displayName' | 'avatarUrl' | 'plan'>>) {
  const s = read();
  const a = s.accounts.find(x => x.userId === userId);
  if (!a) return;
  Object.assign(a, p);
  write(s);
}

// 令牌轮换（刷新、切换组织、改密）后同步当前账号的刷新令牌。按访问令牌里的用户 ID 匹配，不会写错账号。
onTokens(t => {
  if (!t) return;
  const uid = tokenUserId(t.accessToken);
  const s = read();
  const a = s.accounts.find(x => x.userId === uid);
  if (!a || a.refreshToken === t.refreshToken) return;
  a.refreshToken = t.refreshToken; a.expired = false;
  write(s);
});
// 当前账号刷新失败：标记过期，回到登录页时列表里仍能看到其它账号
onSessionExpired(() => {
  const s = read();
  const a = s.accounts.find(x => x.userId === s.active);
  if (a) { a.expired = true; s.active = null; write(s); }
  window.dispatchEvent(new CustomEvent(SESSION_EXPIRED_EVENT, { detail: a?.email ?? '' })); // App 据此回到登录页
});

type Listener = (reason: 'switched' | 'signed-out' | 'add') => void;
const listeners = new Set<Listener>();
/** App 订阅：账号变化后重新挂载整个界面 */
export function onAccountChange(fn: Listener) { listeners.add(fn); return () => { listeners.delete(fn); }; }
const emit = (r: Parameters<Listener>[0]) => {
  window.dispatchEvent(new Event('lx:account-reset')); // 各模块清理按账号的内存缓存（图片 blob 等）
  listeners.forEach(fn => fn(r));
};

function markExpired(userId: string) {
  const s = read();
  const a = s.accounts.find(x => x.userId === userId);
  if (a) { a.expired = true; if (s.active === userId) s.active = null; write(s); }
}

/** 切换到已保存的账号。成功返回 true；该账号登录已过期时标记并抛出 ApiError(401, EXPIRED_TEXT)，当前账号保持不变 */
export async function switchAccount(userId: string): Promise<void> {
  const s = read();
  const target = s.accounts.find(a => a.userId === userId);
  if (!target) throw new ApiError(404, 'account.not_saved', tr('这个账号已不在本机列表里'));
  if (userId === s.active && getRefreshToken()) return;
  if (target.expired) throw new ApiError(401, 'auth.invalid_token', EXPIRED_TEXT);
  let t: Tokens;
  try { t = await exchangeRefresh(target.refreshToken); } catch (e) {
    if (e instanceof ApiError && (e.status === 401 || e.status === 403)) { markExpired(userId); throw new ApiError(401, 'auth.invalid_token', EXPIRED_TEXT); }
    throw e instanceof ApiError ? e : new ApiError(0, 'network', tr('网络错误，请稍后再试'));
  }
  const s2 = read();
  const a = s2.accounts.find(x => x.userId === userId);
  if (a) { a.refreshToken = t.refreshToken; a.lastUsedAt = Date.now(); a.expired = false; }
  s2.active = userId;
  write(s2);
  setTokens(t);
  emit('switched');
}

/** “添加账号”：保留当前账号（含刷新令牌）在列表里，清掉当前令牌进入登录页；登录成功后 rememberCurrent 把新账号加入列表 */
export function beginAddAccount(reloginEmail?: string) {
  const s = read();
  try {
    if (s.active) sessionStorage.setItem('lx.addFrom', s.active);
    if (reloginEmail) sessionStorage.setItem('lx.reloginEmail', reloginEmail);
  } catch { /* 无存储 */ }
  s.active = null;
  write(s);
  setTokens(null);
  emit('add');
}
/** 添加账号时点“返回”：回到原来的账号 */
export async function cancelAddAccount(): Promise<boolean> {
  let from = '';
  try { from = sessionStorage.getItem('lx.addFrom') ?? ''; } catch { /* 无存储 */ }
  clearAddingFlag();
  const cand = from || savedAccounts().filter(a => !a.expired).sort((a, b) => b.lastUsedAt - a.lastUsedAt)[0]?.userId;
  if (!cand) return false;
  await switchAccount(cand);
  return true;
}
/** 重新登录过期账号时预填的邮箱（登录成功或返回时由 clearAddingFlag 清除） */
export function takeReloginEmail(): string {
  try { return sessionStorage.getItem('lx.reloginEmail') ?? ''; } catch { return ''; }
}
export const addingAccount = () => { try { return !!sessionStorage.getItem('lx.addFrom'); } catch { return false; } };
export const clearAddingFlag = () => { try { sessionStorage.removeItem('lx.addFrom'); sessionStorage.removeItem('lx.reloginEmail'); } catch { /* 无存储 */ } };

/** 退出某个账号：吊销其刷新令牌并从列表移除。退出的是当前账号时，自动切到最近使用的其它可用账号（没有则回登录页） */
export async function signOutAccount(userId: string): Promise<void> {
  const s = read();
  const a = s.accounts.find(x => x.userId === userId);
  const isActive = userId === s.active;
  const rt = isActive ? getRefreshToken() || a?.refreshToken || '' : a?.refreshToken ?? '';
  write({ ...s, active: isActive ? null : s.active, accounts: s.accounts.filter(x => x.userId !== userId) });
  void revokeRefresh(rt);
  if (!isActive) return;
  setTokens(null);
  const next = read().accounts.filter(x => !x.expired).sort((x, y) => y.lastUsedAt - x.lastUsedAt);
  for (const n of next) {
    try { await switchAccount(n.userId); return; } catch { /* 这个也过期了，试下一个 */ }
  }
  emit('signed-out');
}

/** 退出所有账号：逐个吊销刷新令牌，清空列表与当前令牌 */
export async function signOutAll(): Promise<void> {
  const s = read();
  const rts = new Set(s.accounts.map(a => a.refreshToken));
  const cur = getRefreshToken();
  if (cur) rts.add(cur);
  write({ v: 1, active: null, accounts: [] });
  setTokens(null);
  emit('signed-out');
  await Promise.all([...rts].map(rt => revokeRefresh(rt)));
}

// ---------- 当前账号资料（头像、显示名）：设置页改动后侧边栏、账户菜单等处立即刷新 ----------

export type Profile = { id: string; email: string; displayName?: string | null; avatarUrl?: string | null; plan?: string | null };
let profile: Profile | null = null;
const PEVT = 'lx:profile';
export function setProfile(p: Profile | null) {
  profile = p;
  window.dispatchEvent(new Event(PEVT));
}
/** 局部更新（如上传头像后只改 avatarUrl），同时更新本机账号列表里的展示信息 */
export function patchProfile(p: Partial<Omit<Profile, 'id'>>) {
  if (!profile) return;
  profile = { ...profile, ...p };
  updateSavedProfile(profile.id, p);
  window.dispatchEvent(new Event(PEVT));
}
export function useProfile(): Profile | null {
  const [p, setP] = useState(profile);
  useEffect(() => {
    const on = () => setP(profile);
    on();
    window.addEventListener(PEVT, on);
    return () => window.removeEventListener(PEVT, on);
  }, []);
  return p;
}
