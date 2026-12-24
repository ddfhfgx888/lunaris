// Team 版：团队空间的数据类型、跨页面入口（团队设置、开通引导）与“需要开通套餐”的统一提示。
import { useCallback, useEffect, useState } from 'react';
import { tr } from '../i18n';
import { api, ApiError, getHost, onTeamLocked } from './api';
import { billingOn } from './money';
import type { LimitWindow } from './plan';

export type SpacePlan = { name: string; endsAt: string | null; locked: boolean; trial?: boolean; seats?: number };

export type TeamPlan = {
  id: string; name: string; seatMin: number; seatMax: number; seatPriceCents: number; billingPeriod: 'month' | 'year'; periodDays: number;
  description?: string; onSale?: boolean; limit5hAmount?: number; limit7dAmount?: number; limits?: Record<string, number>; features?: Record<string, boolean>;
};
export type TeamPeriod = { id: string; plan?: string; source: string; seats: number; startsAt: string; endsAt: string; note?: string; canceledAt?: string | null };
export type TeamBillingState = {
  billingDisabled: boolean; locked: boolean; plan: TeamPlan | null;
  period: { id: string; source: string; free: boolean; seats: number; startsAt: string; endsAt: string; paidThrough: string } | null;
  seats: { total: number; used: number; pending: number; available: number | null };
  quotaMode: 'member' | 'shared'; sharedMemberPercent: number | null; extraEnabled: boolean; defaultMemberCapAmount?: number | null; nextSeats?: number | null;
  creditAmount?: number; creditUsedMonthAmount?: number; creditResetAt: string; currency: string; purchasable: boolean;
  periods?: TeamPeriod[]; addons?: TeamPeriod[]; canManage: boolean;
};
export type SetupStep = 'plan' | 'invite' | 'instructions' | 'knowledge';
export type TeamHomeData = {
  id: string; name: string; icon: string; description: string; announcement: string; permissions: string[]; billingDisabled: boolean; locked: boolean;
  counts: { members: number; invites: number; chats: number; projects: number; assistants: number; knowledge: number };
  recent: { kind: 'chat' | 'project' | 'assistant'; id: string; name: string; at: string; author: string }[];
  quota: {
    limited: boolean; windows: { fiveHour: LimitWindow; sevenDay: LimitWindow }; memberWindows?: { fiveHour: LimitWindow; sevenDay: LimitWindow };
    seats: number; members: number; quotaMode: 'member' | 'shared'; extraEnabled: boolean; creditUsedMonthAmount: number; creditCapAmount: number | null;
  };
  setup: { steps: { id: SetupStep; done: boolean; skipped: boolean }[]; dismissed: boolean };
};
export type InviteCard = {
  id: string; orgId: string; orgName: string; icon: string; description: string; role: string; invitedBy: string; expiresAt: string; memberCount: number;
  alreadyMember: boolean; linkRequired: boolean;
};

export const teamErr = (e: unknown, fallback = tr('操作失败')) => (e instanceof ApiError ? e.message : fallback);
export const isTeamLocked = (e: unknown) => e instanceof ApiError && e.code === 'team.plan_required';

// ---------- 跨页面入口 ----------

export type TeamTab = 'overview' | 'members' | 'billing' | 'usage' | 'features' | 'security';
export const TEAM_NAV_EVENT = 'lx:team-nav';
export type TeamNav = { to: 'settings'; tab: TeamTab; sub?: string } | { to: 'setup'; orgId?: string; step?: SetupStep };
const nav = (d: TeamNav) => { if (typeof window !== 'undefined') window.dispatchEvent(new CustomEvent(TEAM_NAV_EVENT, { detail: d })); };
/** 打开团队设置的某一页 */
export const openTeamSettings = (tab: TeamTab = 'overview', sub?: string) => nav({ to: 'settings', tab, sub });
/** 打开开通引导；不带 orgId 时从“创建团队”开始 */
export const openTeamSetup = (orgId?: string, step?: SetupStep) => nav({ to: 'setup', orgId, step });

export const SPACE_EVENT = 'lx:spaces';
/** 打开空间切换面板（快捷键与手机端共用） */
export const openSpaces = () => { if (typeof window !== 'undefined') window.dispatchEvent(new Event(SPACE_EVENT)); };

/** 服务端以 team.plan_required 拒绝时触发；全站只在一处显示统一的提示 */
export function useTeamLockedPrompt() {
  const [open, setOpen] = useState(false);
  useEffect(() => onTeamLocked(() => setOpen(true)), []);
  return { open, close: useCallback(() => setOpen(false), []) };
}

// ---------- 小工具 ----------

/** 读取一个接口；path 为空时不请求 */
export function useApi<T>(path: string | null) {
  const [data, setData] = useState<T | null>(null);
  const [err, setErr] = useState('');
  const reload = useCallback(async () => {
    if (!path) return;
    try { setData(await api<T>(path)); setErr(''); } catch (e) { setErr(teamErr(e, tr('加载失败'))); }
  }, [path]);
  useEffect(() => { setData(null); void reload(); }, [reload]);
  return { data, err, reload, setData };
}

/** 邀请链接：服务端返回完整地址；旧服务端只有路径时按当前站点补全 */
export function inviteUrl(r: { link?: string; path: string }) {
  if (r.link) return r.link;
  const base = getHost().apiBase;
  return (/^https?:/.test(base) ? new URL(base).origin : location.origin) + r.path;
}

/** 从一段粘贴的文字里取出邮箱（逗号、空格、换行、分号都可以） */
export function parseEmails(text: string): { ok: string[]; bad: string[] } {
  const ok: string[] = [], bad: string[] = [];
  for (const raw of text.split(/[\s,;，；、]+/)) {
    const v = raw.trim().replace(/^<|>$/g, '').toLowerCase();
    if (!v) continue;
    const list = /^[^@\s]+@[^@\s]+\.[^@\s]+$/.test(v) ? ok : bad;
    if (!list.includes(v)) list.push(v);
  }
  return { ok, bad };
}

/** 剩余天数（向上取整，过期为 0） */
export const daysLeft = (iso?: string | null) => (iso ? Math.max(0, Math.ceil((new Date(iso).getTime() - Date.now()) / 86_400_000)) : 0);

export const cents = (v: number) => `¥${(v / 100).toLocaleString('en-US', { minimumFractionDigits: v % 100 ? 2 : 0, maximumFractionDigits: 2 })}`;

export const PERIOD_SOURCE: Record<string, string> = {
  order: tr('在线购买'), redeem: tr('兑换码'), admin: tr('平台开通'), trial: tr('试用'), migration: tr('升级赠送'),
};

/** 套餐徽标上的文字：计费关闭时为空 */
export const planBadge = (p?: SpacePlan | null) => (!billingOn() || !p ? '' : p.locked ? tr('未开通') : p.trial ? tr('{0} 试用', p.name) : p.name);
