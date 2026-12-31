// 当前套餐：登录、切换组织、兑换后从 GET /me/plan 读取，界面据此隐藏/置灰被关闭的功能，并在达到上限时禁用“新建”。
import { tr } from '../i18n';
import { createContext, useContext } from 'react';
import { billingOn } from './money';

export type LimitWindow = { bonusAmount?: number; boostPercent?: number; bonusUntil?: string | null; limitAmount: number; usedAmount: number; remainingAmount: number | null; percent: number; unlimited: boolean; exceeded: boolean; resetAt: string | null; currency?: string };
export type ImageWindow = { limit: number; used: number; remaining: number | null; unlimited: boolean; unavailable: boolean; resetAt: string | null };
export type ImageState = { perDay: ImageWindow; per7d: ImageWindow };
export type LockedModel = { id: string; displayName: string; minTier: string; needTier?: string; needPlan?: { id: string; name: string; tier: number } };

export type PlanInfo = {
  endsAt?: string | null; isDefault?: boolean;
  name?: string;
  /** 档位序号（free0 … max5）与固定 slug（自建套餐可能为空） */
  tier?: number; slug?: string;
  /** 已废弃：每周期发放额度，仅兼容 */
  quotaAmount?: number; balanceAmount?: number; currency?: string;
  /** 套餐是否启用了窗口限额（false = 旧的余额计费） */
  limited?: boolean; limit5hAmount?: number; limit7dAmount?: number;
  windows?: { fiveHour?: LimitWindow; sevenDay?: LimitWindow };
  limitsResetAt?: string | null;
  usageRegion?: string;
  extraUsage?: { enabled: boolean; creditsAmount: number; currency?: string };
  extraCreditsAmount?: number;
  images?: { basic?: ImageState; advanced?: ImageState };
  lockedModels?: LockedModel[];
  limits?: { maxProjects?: number; maxStorageMB?: number; maxFileMB?: number; maxScheduledTasks?: number; maxApiKeys?: number; maxSearchesPerDay?: number };
  features?: Record<string, boolean>;
  /** 当前空间是团队时才有：用量与权限按团队套餐计算 */
  team?: { orgId: string; locked: boolean; seats: number; members: number; quotaMode: 'member' | 'shared'; sharedMemberPercent?: number | null; extraEnabled: boolean; creditUsedMonthAmount?: number; creditCapAmount?: number | null; memberWindows?: { fiveHour: LimitWindow; sevenDay: LimitWindow } };
  usage?: { projects?: number; storageMB?: number; scheduledTasks?: number; apiKeys?: number; concurrent?: number; searchesToday?: number };
};

/** 联网搜索三态：自动（模型自行判断）/ 始终开启 / 关闭（见 api/CHANGES.md 第 45 节） */
export type SearchMode = 'auto' | 'on' | 'off';
export const SEARCH_MODES: SearchMode[] = ['auto', 'on', 'off'];
export const SEARCH_MODE_LABEL: Record<SearchMode, string> = { auto: tr('自动'), on: tr('始终开启'), off: tr('关闭') };
export const asSearchMode = (v: unknown): SearchMode => (v === 'on' || v === 'off' ? v : 'auto');
/** 点击循环：自动 → 开启 → 关闭 → 自动 */
export const nextSearchMode = (m: SearchMode): SearchMode => SEARCH_MODES[(SEARCH_MODES.indexOf(m) + 1) % SEARCH_MODES.length];

/** 模型的最低档位（minTier）选项与名称 */
export const TIER_OPTIONS: [string, string][] = [['free', tr('Free（所有套餐可用）')], ['plus', tr('Plus 及以上')], ['pro', tr('Pro 及以上')]];
export const TIER_NAME: Record<string, string> = { free: 'Free', plus: 'Plus', pro: 'Pro' };

/** 模型最低档位徽标（管理端模型列表等处） */
export function TierBadge({ tier }: { tier: string }) {
  const hi = tier !== 'free';
  return <span className={'ml-1.5 px-1.5 rounded text-[11px] border ' + (hi ? 'border-[var(--lx-accent)] text-[var(--lx-accent)]' : 'border-[var(--lx-border-strong)] text-[var(--lx-text-2)]')} title={tr('最低档位：{0}', TIER_NAME[tier] ?? tier)}>{TIER_NAME[tier] ?? tier}</span>;
}

/** 窗口占用里“较紧张”的那条（百分比较大者；不限的忽略） */
export function tightestWindow(p?: PlanInfo | null): { label: string; w: LimitWindow } | null {
  const c: { label: string; w: LimitWindow }[] = [];
  if (p?.windows?.fiveHour && !p.windows.fiveHour.unlimited) c.push({ label: tr('5 小时'), w: p.windows.fiveHour });
  if (p?.windows?.sevenDay && !p.windows.sevenDay.unlimited) c.push({ label: tr('7 天'), w: p.windows.sevenDay });
  if (!c.length) return null;
  return c.reduce((a, b) => (b.w.percent > a.w.percent ? b : a));
}

// ---------- 升级 / 购买入口 ----------

/** 最高档（max = 档位 5）：不再显示“升级套餐”，只显示“购买额度” */
export const TOP_TIER = 5;
export const isTopPlan = (p?: PlanInfo | null) => !!p && (p.slug === 'max' || (p.tier ?? -1) >= TOP_TIER);
export const isFreePlan = (p?: PlanInfo | null) => billingOn() && !!p && !p.team && (p.slug === 'free' || p.tier === 0);
/** 任何地方要“去升级”都派发这个事件；ChatView 监听后打开 设置 → 套餐与账单 并滚到购买（buy）或兑换码（redeem） */
export const UPGRADE_EVENT = 'lx:upgrade';
export function openUpgrade(focus: 'buy' | 'redeem' = 'buy') {
  if (billingOn() && typeof window !== 'undefined') window.dispatchEvent(new CustomEvent(UPGRADE_EVENT, { detail: focus }));
}
/** 套餐不含某功能 / 模型被锁定时，菜单行右侧的“升级”小标记 */
export const UpgradeChip = ({ label = tr('升级') }: { label?: string }) => billingOn() && (
  <span className="shrink-0 px-1.5 h-[18px] grid place-items-center text-[11px] leading-none rounded-md border border-[var(--lx-accent)] text-[var(--lx-accent)]">{label}</span>
);

export const PlanCtx = createContext<PlanInfo | null>(null);
/** 重新读取 GET /me/plan（切换额外用量、对话结束后调用）；没有提供者时是空操作 */
export const PlanRefreshCtx = createContext<() => void>(() => {});
export const useRefreshPlan = () => useContext(PlanRefreshCtx);

const limitKey = { projects: 'maxProjects', scheduledTasks: 'maxScheduledTasks', apiKeys: 'maxApiKeys' } as const;
const label = { projects: tr('项目数'), scheduledTasks: tr('定时任务数'), apiKeys: tr('API Key 数') } as const;
export const featureName: Record<string, string> = {
  webSearch: tr('联网搜索'), research: tr('研究模式'), sandbox: tr('云端沙箱'), code: tr('Code 会话'), mcp: tr('连接器'), skills: tr('技能'), transcribe: tr('语音听写'),
  speech: tr('语音朗读'), artifactShare: tr('产物分享'), imageGen: tr('图片生成'), videoGen: tr('视频生成'), memory: tr('记忆'), apiAccess: tr('开放 API'), scheduledTasks: tr('定时任务'),
  remoteControl: tr('远程控制电脑'), remoteWrite: tr('远程修改文件'), codeAgent: tr('高级编码'),
};

export function usePlan() {
  const p = useContext(PlanCtx);
  return {
    plan: p,
    /** 功能是否可用（没有套餐信息时一律可用，由服务端兜底） */
    can: (f: string) => p?.features?.[f] !== false,
    /** 严格判断：功能项必须明确为 true（视频生成总开关关闭时服务端不返回 videoGen，界面据此整块隐藏） */
    has: (f: string) => p?.features?.[f] === true,
    /** 被关闭时给界面用的提示文字 */
    offText: (f: string) => p?.team ? tr('团队没有开放{0}', featureName[f] ?? f) : billingOn() ? tr('当前套餐不包含{0}', featureName[f] ?? f) : tr('管理员未开放{0}', featureName[f] ?? f),
    /** 数量类上限是否已到；返回 null 表示没到，否则是提示文字 */
    full: (k: keyof typeof limitKey): string | null => {
      const max = p?.limits?.[limitKey[k]] ?? 0;
      const used = p?.usage?.[k] ?? 0;
      return max > 0 && used >= max ? tr('已达到当前套餐的{0}上限（{1}/{2}）', label[k], used, max) : null;
    },
  };
}
