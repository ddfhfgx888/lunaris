// 管理后台的页面定位：#admin/页面/子视图?参数。刷新、后退与分享链接都能回到同一页；离开未保存的表单前先确认。
import { tr } from '../i18n';
import { createContext, useCallback, useContext, useEffect, useMemo, useState } from 'react';
import { confirmDialog } from './dialogs';

export type AdminLocation = { page: string; sub: string; params: Record<string, string> };

const PREFIX = '#admin/';

export function parseAdminHash(hash: string): AdminLocation | null {
  if (!hash.startsWith(PREFIX)) return null;
  return parseAdminTarget(hash.slice(PREFIX.length));
}

/** 'payments/orders?status=failed' → { page, sub, params } */
export function parseAdminTarget(target: string): AdminLocation {
  const [path, query = ''] = target.split('?');
  const [page = '', sub = ''] = path.split('/');
  return { page, sub, params: Object.fromEntries(new URLSearchParams(query)) };
}

export function formatAdminTarget(l: AdminLocation): string {
  const q = new URLSearchParams(Object.entries(l.params).filter(([, v]) => v !== '')).toString();
  return l.page + (l.sub ? `/${l.sub}` : '') + (q ? `?${q}` : '');
}

// ---------- 未保存的改动 ----------
const dirtyForms = new Set<symbol>();

/** 有未保存改动时登记；切换页面、关闭抽屉或刷新前会提醒 */
export function useUnsavedGuard(dirty: boolean) {
  useEffect(() => {
    if (!dirty) return;
    const id = Symbol('dirty');
    dirtyForms.add(id);
    const warn = (e: BeforeUnloadEvent) => { e.preventDefault(); };
    window.addEventListener('beforeunload', warn);
    return () => { dirtyForms.delete(id); window.removeEventListener('beforeunload', warn); };
  }, [dirty]);
}

export const confirmDiscard = () => confirmDialog({
  title: tr('放弃未保存的修改？'),
  message: tr('这里有还没有保存的修改，离开后会丢失。'),
  confirmText: tr('放弃修改'),
  cancelText: tr('继续编辑'),
  danger: true,
});

export const hasUnsaved = () => dirtyForms.size > 0;

// ---------- 上下文 ----------
export type AdminNav = {
  location: AdminLocation;
  /** 跳转：页面名，或 'payments/orders?status=failed' 这样的完整目标 */
  goto: (target: string) => void;
  /** 只改当前页的子视图或参数，不新增历史记录 */
  replace: (patch: { sub?: string; params?: Record<string, string> }) => void;
};

export const AdminNavContext = createContext<AdminNav | null>(null);

/** 在管理后台之外（如组织控制台）返回一个只存内存的替身，组件可以放心共用 */
export function useAdminNav(): AdminNav {
  const ctx = useContext(AdminNavContext);
  const [local, setLocal] = useState<AdminLocation>({ page: '', sub: '', params: {} });
  const fallback = useMemo<AdminNav>(() => ({
    location: local,
    goto: t => setLocal(parseAdminTarget(t)),
    replace: p => setLocal(l => ({ ...l, sub: p.sub ?? l.sub, params: p.params ?? l.params })),
  }), [local]);
  return ctx ?? fallback;
}

/** 页内标签与地址同步；ids 的第一项是默认值 */
export function useSubPage<T extends string>(ids: readonly T[]): [T, (id: T) => void] {
  const nav = useAdminNav();
  const cur = (ids as readonly string[]).includes(nav.location.sub) ? (nav.location.sub as T) : ids[0];
  const { replace } = nav;
  const set = useCallback((id: T) => {
    if (!hasUnsaved()) { replace({ sub: id, params: {} }); return; }
    void confirmDiscard().then(ok => { if (ok) replace({ sub: id, params: {} }); });
  }, [replace]);
  return [cur, set];
}
