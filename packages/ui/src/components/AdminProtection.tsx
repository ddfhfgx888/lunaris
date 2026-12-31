import { UpdatePanel } from './AdminOps';
import { useState, type ReactNode } from 'react';
import {
  ArrowLeft,
  Bell,
  Clock,
  CreditCard,
  Eye,
  Gauge,
  Globe,
  Mail,
  Plus,
  RefreshCw,
  RotateCcw,
  Scale,
  Search,
  ShieldAlert,
  ShieldCheck,
  ShieldOff,
  SlidersHorizontal,
  Sparkles,
  Trash2,
  UserCheck,
  UserCog,
  Users,
  Zap,
} from 'lucide-react';
import { tr } from '../i18n';
import { api } from '../lib/api';
import { currencySymbol } from '../lib/money';
import { useAdminNav, useSubPage } from '../lib/adminNav';
import {
  Banner,
  CheckRow,
  count,
  DataTable,
  EmptyState,
  Field,
  FieldGrid,
  FilterSelect,
  Loaded,
  NumberInput,
  runAction,
  SaveRow,
  Section,
  Sheet,
  SheetSection,
  StatRow,
  StatTile,
  StatusBadge,
  SwitchRow,
  Tag,
  TextArea,
  TextInput,
  Toolbar,
  useData,
  useDebounced,
  useDraft,
  When,
  type Column,
} from './AdminUi';
import { Button } from './Button';
import { Avatar, cx, fieldCls, Switch } from './ui';

type Benefit = {
  discount: number;
  until: number;
  chatRpm: number;
  paymentBlocked: boolean;
  chatBlocked: boolean;
  riskOverride?: number | null;
  trustOverride?: number | null;
  quotaScale?: number;
  note?: string;
};

type ScoringConfig = {
  unverifiedRisk: number;
  triggerRiskEach: number;
  newAccountRisk: number;
  disabledRisk: number;
  autoThrottleAt: number;
  autoBlockAt: number;
  verifiedTrust: number;
  ageTrustPer30d: number;
  paidTrust: number;
  expiringSoonBonus: number;
  riskPenaltyRatio: number;
  highTrustScale: number;
  lowTrustScale: number;
};

type Policy = {
  benefits: Record<string, Benefit> | null;
  scoring?: ScoringConfig;
  maxOrder: number;
  maxDaily: number;
  paymentAge: number;
  requireVerified: boolean;
  requireVerifiedChat: boolean;
  loginNotices: boolean;
  blockedMethods: string;
  timeOffset: number;
  enabled: boolean;
  observe: boolean;
  notices: boolean;
  grants: Record<string, string[]> | null;
  languages: string;
  platforms: string;
  blocked: string;
  words: string;
  start: number;
  end: number;
  chat: number;
  payment: number;
  register: number;
  login: number;
};

type UserScoreRow = {
  id: string;
  email: string;
  status: string;
  platformRole: string;
  emailVerified: boolean;
  createdAt: string;
  ageDays: number;
  planName: string;
  planEndsAt: string | null;
  expiringSoon: boolean;
  triggers24h: number;
  boost5h: number;
  boost7d: number;
  boostUntil: string | null;
  autoRisk: number;
  riskScore: number;
  riskOverridden: boolean;
  autoTrust: number;
  trustScore: number;
  trustOverridden: boolean;
  effectiveQuotaScale: number;
  riskFactors: string[];
  trustFactors: string[];
  benefit: Benefit;
};

type UserScoresResp = {
  data: UserScoreRow[];
  total: number;
  scoring: ScoringConfig;
  summary: {
    totalUsers: number;
    highRisk: number;
    highTrust: number;
    overridden: number;
    restricted: number;
  };
};

const DEFAULT_SCORING: ScoringConfig = {
  unverifiedRisk: 20,
  triggerRiskEach: 18,
  newAccountRisk: 15,
  disabledRisk: 40,
  autoThrottleAt: 65,
  autoBlockAt: 90,
  verifiedTrust: 20,
  ageTrustPer30d: 8,
  paidTrust: 25,
  expiringSoonBonus: 10,
  riskPenaltyRatio: 60,
  highTrustScale: 120,
  lowTrustScale: 75,
};

const READ_PERMISSIONS = [
  ['finance', tr('财报')],
  ['stats', tr('统计')],
  ['usage', tr('用量排行')],
  ['users', tr('用户列表')],
  ['support', tr('客服概览')],
  ['system', tr('系统状态')],
  ['audit', tr('审计日志')],
] as const;

const WRITE_PERMISSIONS = [
  ['review', tr('账号审核')],
  ['updates', tr('安装服务端更新')],
] as const;

const permissions: Record<string, string> = Object.fromEntries([...READ_PERMISSIONS, ...WRITE_PERMISSIONS]);

const COMMON_PLATFORMS = ['web', 'windows', 'macos', 'android', 'ios', 'cli'] as const;
const COMMON_LANGUAGES = ['zh-CN', 'en-US', 'ja-JP', 'ko-KR', 'zh-TW'] as const;

const FACTOR_LABELS: Record<string, string> = {
  unverified_email: tr('邮箱未验证'),
  risk_triggers_24h: tr('24h 命中风控'),
  new_account: tr('新注册账号'),
  account_disabled: tr('账号已停用'),
  manual_restriction: tr('人工限制中'),
  verified_email: tr('邮箱已验证'),
  loyal_tenure: tr('老用户时长'),
  paid_customer: tr('付费会员'),
  expiring_soon: tr('即将到期挽留'),
};

const url = '/platform/protection';

function splitTokens(raw: string): string[] {
  return raw
    .split(/\s+/)
    .map(s => s.trim())
    .filter(Boolean);
}

function toggleToken(raw: string, token: string): string {
  const list = splitTokens(raw);
  const exists = list.some(x => x.toLowerCase() === token.toLowerCase());
  const next = exists ? list.filter(x => x.toLowerCase() !== token.toLowerCase()) : [...list, token];
  return next.join(' ');
}

function countLines(raw: string): number {
  return raw
    .split(/\r?\n/)
    .map(s => s.trim())
    .filter(Boolean).length;
}

function formatOffset(offset: number): string {
  if (!Number.isFinite(offset) || offset === 0) return 'UTC+0';
  return `UTC${offset > 0 ? '+' : ''}${offset}`;
}

function pad2(n: number): string {
  return String(Math.max(0, Math.min(23, Math.trunc(n || 0)))).padStart(2, '0');
}

function centsPreview(cents: number): string {
  if (!Number.isFinite(cents) || cents <= 0) return tr('不限');
  return `${currencySymbol()}${(cents / 100).toFixed(2)}`;
}

function toLocalDatetimeValue(unixSec: number): string {
  if (!unixSec) return '';
  const d = new Date(unixSec * 1000);
  return new Date(d.getTime() - d.getTimezoneOffset() * 60000).toISOString().slice(0, 16);
}

function ScoreBar({ value, kind, overridden }: { value: number; kind: 'risk' | 'trust'; overridden?: boolean }) {
  const color =
    kind === 'risk'
      ? value >= 65
        ? 'var(--lx-danger)'
        : value >= 35
          ? 'var(--lx-warning)'
          : 'var(--lx-success)'
      : value >= 75
        ? 'var(--lx-success)'
        : value >= 45
          ? 'var(--lx-link)'
          : 'var(--lx-danger)';
  return (
    <div className="min-w-[104px]">
      <div className="flex items-center justify-between gap-1.5 text-xs">
        <span className="font-semibold lx-num" style={{ color }}>
          {value}
        </span>
        {overridden && <span className="px-1 rounded text-[10px] bg-[color-mix(in_srgb,var(--lx-accent)_14%,transparent)] text-[var(--lx-accent)]">{tr('手动')}</span>}
      </div>
      <div className="mt-1 h-1.5 w-full rounded-full bg-[var(--lx-hover)] overflow-hidden">
        <div className="h-full rounded-full transition-all" style={{ width: `${Math.max(3, Math.min(100, value))}%`, background: color }} />
      </div>
    </div>
  );
}

export function AdminProtection() {
  const state = useData<Policy>(url);
  return <Loaded state={state}>{p => <Editor initial={p} reload={state.reload} />}</Loaded>;
}

function Editor({ initial, reload }: { initial: Policy; reload: () => void }) {
  const nav = useAdminNav();
  const [part, show] = useSubPage(['scores', 'quota', 'scoring', 'risk', 'orders', 'staff', 'mail'] as const);
  const d = useDraft({ ...initial, scoring: { ...DEFAULT_SCORING, ...(initial.scoring ?? {}) } });
  const f = d.v!;
  const sc = f.scoring ?? DEFAULT_SCORING;
  const setSc = (patch: Partial<ScoringConfig>) => d.set({ scoring: { ...sc, ...patch } });
  const [saving, setSaving] = useState(false);
  const benefits = f.benefits ?? {};
  const grants = f.grants ?? {};
  const [names, setNames] = useState<Record<string, string>>({});

  const namesById = (id: string) => names[id] || id;

  const rpmActiveCount = [f.login, f.register, f.chat, f.payment].filter(v => v > 0).length;
  const ipCount = countLines(f.blocked);
  const wordCount = countLines(f.words);
  const benefitCount = Object.keys(benefits).length;
  const grantCount = Object.keys(grants).length;
  const blockedMethods = splitTokens(f.blockedMethods);
  const platformTokens = splitTokens(f.platforms);
  const languageTokens = splitTokens(f.languages);
  const quietActive = f.start !== f.end;
  const quietCrossesMidnight = f.start > f.end;
  const quietSummary = !quietActive
    ? tr('未启用静默窗口')
    : quietCrossesMidnight
      ? tr('每日 {0}:00 至次日 {1}:00 ({2})', pad2(f.start), pad2(f.end), formatOffset(f.timeOffset))
      : tr('每日 {0}:00 至 {1}:00 ({2})', pad2(f.start), pad2(f.end), formatOffset(f.timeOffset));

  const heroTone = !f.enabled ? 'neutral' : f.observe ? 'warning' : 'success';
  const HeroIcon = !f.enabled ? ShieldOff : f.observe ? Eye : ShieldCheck;
  const heroTitle = !f.enabled
    ? tr('访问风控已关闭')
    : f.observe
      ? tr('影子观察模式运行中')
      : tr('访问风控实时拦截中');
  const heroDesc = !f.enabled
    ? tr('全局限流、静默窗口、IP/词库与下单门槛暂不拦截请求；个人策略中的套餐优惠与手动额度系数仍独立生效。')
    : f.observe
      ? tr('命中规则的请求仅写入审计日志（按 risk.trigger 检索），不会阻断真实用户请求，适合上线前灰度验证。')
      : tr('多维加权风控分、使用权限分、隐式额度调控与全部访问/下单规则正在实时保护平台。');

  const navItems: { id: typeof part; label: string; icon: ReactNode; badge?: number }[] = [
    { id: 'scores', label: tr('用户风控与权限值'), icon: <Users size={15} />, badge: benefitCount || undefined },
    { id: 'quota', label: tr('额度翻倍与重置'), icon: <Zap size={15} /> },
    { id: 'scoring', label: tr('加权打分模型'), icon: <Scale size={15} /> },
    { id: 'risk', label: tr('访问风控规则'), icon: <ShieldAlert size={15} /> },
    { id: 'orders', label: tr('下单与支付风控'), icon: <CreditCard size={15} /> },
    { id: 'staff', label: tr('运营人员权限'), icon: <UserCog size={15} />, badge: grantCount || undefined },
    { id: 'mail', label: tr('账户安全通知'), icon: <Bell size={15} /> },
  ];

  async function savePolicy() {
    setSaving(true);
    try {
      if (await runAction(() => api(url, 'PUT', f), tr('已保存'))) reload();
    } finally {
      setSaving(false);
    }
  }

  return (
    <div className="flex flex-col gap-5">
      {/* 顶部风控与权限态势总览 */}
      <div
        className="border bg-[var(--lx-surface)] shadow-[0_1px_2px_rgba(0,0,0,0.03)] overflow-hidden"
        style={{
          borderRadius: 'var(--lx-radius-card)',
          borderColor:
            heroTone === 'success'
              ? 'color-mix(in srgb, var(--lx-success) 28%, var(--lx-border))'
              : heroTone === 'warning'
                ? 'color-mix(in srgb, var(--lx-warning) 35%, var(--lx-border))'
                : 'var(--lx-border)',
        }}
      >
        <div
          className="px-5 max-md:px-4 py-4 flex flex-wrap items-start justify-between gap-4"
          style={{
            background:
              heroTone === 'success'
                ? 'color-mix(in srgb, var(--lx-success) 7%, var(--lx-surface))'
                : heroTone === 'warning'
                  ? 'color-mix(in srgb, var(--lx-warning) 8%, var(--lx-surface))'
                  : 'var(--lx-surface)',
          }}
        >
          <div className="flex items-start gap-3.5 min-w-0 flex-1">
            <div
              className="grid place-items-center h-10 w-10 rounded-xl shrink-0"
              style={{
                background:
                  heroTone === 'success'
                    ? 'color-mix(in srgb, var(--lx-success) 15%, transparent)'
                    : heroTone === 'warning'
                      ? 'color-mix(in srgb, var(--lx-warning) 18%, transparent)'
                      : 'var(--lx-hover)',
                color:
                  heroTone === 'success'
                    ? 'var(--lx-success)'
                    : heroTone === 'warning'
                      ? 'var(--lx-warning)'
                      : 'var(--lx-text-2)',
              }}
            >
              <HeroIcon size={20} />
            </div>
            <div className="min-w-0">
              <div className="flex flex-wrap items-center gap-2.5">
                <h2 className="text-[15px] font-semibold tracking-[-0.01em]">{heroTitle}</h2>
                <StatusBadge tone={heroTone}>
                  {!f.enabled ? tr('已关闭') : f.observe ? tr('仅记录') : tr('已启用')}
                </StatusBadge>
              </div>
              <p className="text-[13px] text-[var(--lx-text-2)] mt-1 leading-relaxed max-w-3xl">{heroDesc}</p>
            </div>
          </div>
          <div className="flex flex-wrap items-center gap-3 shrink-0 self-center">
            <Button size="sm" variant="quiet" onClick={() => nav.goto('audit?action=risk.trigger')}>
              {tr('查看命中日志')}
            </Button>
            <label className="inline-flex items-center gap-2.5 text-sm font-medium cursor-pointer select-none">
              <span>{tr('风控总开关')}</span>
              <Switch checked={f.enabled} onChange={enabled => d.set({ enabled })} label={tr('启用访问风控')} />
            </label>
          </div>
        </div>

        <div className="grid grid-cols-2 lg:grid-cols-4 border-t border-[var(--lx-border)] divide-y lg:divide-y-0 lg:divide-x divide-[var(--lx-border)] bg-[var(--lx-surface)]">
          <div className="px-4 py-3">
            <div className="text-xs text-[var(--lx-text-2)]">{tr('自动限流 / 拦截阈值')}</div>
            <div className="mt-1 text-sm font-semibold lx-num">
              {tr('风控 ≥ {0} 降额 · ≥ {1} 拦截', sc.autoThrottleAt, sc.autoBlockAt)}
            </div>
          </div>
          <div className="px-4 py-3">
            <div className="text-xs text-[var(--lx-text-2)]">{tr('隐式额度自动系数')}</div>
            <div className="mt-1 text-sm font-semibold lx-num">
              {tr('高信任 {0}% · 高风险 {1}%', sc.highTrustScale || 100, sc.lowTrustScale || 100)}
            </div>
          </div>
          <div className="px-4 py-3">
            <div className="text-xs text-[var(--lx-text-2)]">{tr('规则与黑名单')}</div>
            <div className="mt-1 text-sm font-semibold lx-num">
              {tr('{0} 项 RPM · {1} 条 IP · {2} 个词', rpmActiveCount, ipCount, wordCount)}
            </div>
          </div>
          <div className="px-4 py-3">
            <div className="text-xs text-[var(--lx-text-2)]">{tr('定时静默与定向策略')}</div>
            <div className="mt-1 text-sm font-semibold truncate" title={quietSummary}>
              {quietActive ? `${pad2(f.start)}:00–${pad2(f.end)}:00` : tr('全天开放')} · {tr('{0} 位覆盖', benefitCount)}
            </div>
          </div>
        </div>
      </div>

      {/* 子分区胶囊导航 */}
      <nav
        aria-label={tr('风控与权限分类')}
        className="flex flex-wrap items-center gap-1.5 p-1 rounded-xl border border-[var(--lx-border)] bg-[var(--lx-surface)] self-start max-w-full"
      >
        {navItems.map(item => {
          const active = part === item.id;
          return (
            <button
              type="button"
              key={item.id}
              aria-pressed={active}
              onClick={() => show(item.id)}
              className={cx(
                'inline-flex items-center gap-1.5 h-8 px-3 rounded-lg text-[13.5px] transition-[background-color,color,box-shadow] duration-150',
                active
                  ? 'bg-[color-mix(in_srgb,var(--lx-accent)_12%,var(--lx-bg))] text-[var(--lx-text)] font-semibold shadow-[inset_0_0_0_1px_color-mix(in_srgb,var(--lx-accent)_26%,transparent)]'
                  : 'text-[var(--lx-text-2)] hover:bg-[var(--lx-hover)] hover:text-[var(--lx-text)]',
              )}
            >
              <span className={active ? 'text-[var(--lx-accent)]' : ''}>{item.icon}</span>
              <span>{item.label}</span>
              {item.badge != null && (
                <span className="ml-0.5 px-1.5 h-4.5 min-w-[18px] inline-flex items-center justify-center rounded-full text-[11px] lx-num bg-[var(--lx-hover)] text-[var(--lx-text-2)]">
                  {item.badge}
                </span>
              )}
            </button>
          );
        })}
      </nav>

      {/* 1. 用户风控与使用权限值总表（独立拉取与逐人编辑） */}
      {part === 'scores' && <UserScoresPanel onPolicyChanged={reload} />}

      {/* 1.5. 临时额度翻倍、定向加成与批量重置管理 */}
      {part === 'quota' && <QuotaGrantsPanel />}

      {/* 2–6. 策略表单区 */}
      {part !== 'scores' && part !== 'quota' && (
        <form
          className="flex flex-col gap-5"
          onSubmit={e => {
            e.preventDefault();
            void savePolicy();
          }}
        >
          {/* 2. 加权打分模型 */}
          {part === 'scoring' && (
            <div className="flex flex-col gap-5">
              <Section
                title={
                  <span className="inline-flex items-center gap-2">
                    <ShieldAlert size={16} className="text-[var(--lx-danger)]" />
                    {tr('多维风控分值权重（0–100，越高越危险）')}
                  </span>
                }
                description={tr('系统按账号验证状态、近 24 小时风控命中次数、注册时长与状态加权计算自动风控分；可在「用户风控与权限值」里对单人手动覆盖。')}
                actions={
                  <Button size="sm" variant="quiet" onClick={() => d.set({ scoring: { ...DEFAULT_SCORING } })}>
                    <RotateCcw size={13} />
                    {tr('恢复默认权重')}
                  </Button>
                }
              >
                <FieldGrid cols={3}>
                  <Field label={tr('未验证邮箱风险分')} help={tr('邮箱未验证时叠加的风险权值')}>
                    <NumberInput unit={tr('分')} min={0} max={100} value={sc.unverifiedRisk} onChange={e => setSc({ unverifiedRisk: Number(e.target.value) || 0 })} />
                  </Field>
                  <Field label={tr('每次风控命中加分（24h）')} help={tr('每次 risk.trigger 叠加，最高累计 60 分')}>
                    <NumberInput unit={tr('分/次')} min={0} max={100} value={sc.triggerRiskEach} onChange={e => setSc({ triggerRiskEach: Number(e.target.value) || 0 })} />
                  </Field>
                  <Field label={tr('新注册账号风险分（<7天）')} help={tr('降低批量新号刷量滥用风险')}>
                    <NumberInput unit={tr('分')} min={0} max={100} value={sc.newAccountRisk} onChange={e => setSc({ newAccountRisk: Number(e.target.value) || 0 })} />
                  </Field>
                  <Field label={tr('停用账号基础风险分')}>
                    <NumberInput unit={tr('分')} min={0} max={100} value={sc.disabledRisk} onChange={e => setSc({ disabledRisk: Number(e.target.value) || 0 })} />
                  </Field>
                  <Field label={tr('高风险自动降额阈值')} help={tr('风控分 ≥ 此值时自动套用低信任隐式额度系数并收紧 RPM（1/3 上限，最低 1 次/分）')}>
                    <NumberInput unit={tr('分')} min={0} max={100} value={sc.autoThrottleAt} onChange={e => setSc({ autoThrottleAt: Number(e.target.value) || 0 })} />
                  </Field>
                  <Field label={tr('极高风险自动拦截阈值')} help={tr('自动或手动风控分 ≥ 此值且开启风控时直接拦截请求（管理员仅受手动覆盖约束）')}>
                    <NumberInput unit={tr('分')} min={0} max={100} value={sc.autoBlockAt} onChange={e => setSc({ autoBlockAt: Number(e.target.value) || 0 })} />
                  </Field>
                </FieldGrid>
              </Section>

              <Section
                title={
                  <span className="inline-flex items-center gap-2">
                    <Sparkles size={16} className="text-[var(--lx-accent)]" />
                    {tr('使用权限分值权重与隐式额度调控（0–100，越高越优待）')}
                  </span>
                }
                description={tr('结合邮箱验证、老用户时长、历史付费、即将到期挽留与风控扣分计算综合权限值，自动调控用户端不可见的隐式额度倍率。')}
              >
                <FieldGrid cols={3}>
                  <Field label={tr('邮箱已验证加分')}>
                    <NumberInput unit={tr('分')} min={0} max={100} value={sc.verifiedTrust} onChange={e => setSc({ verifiedTrust: Number(e.target.value) || 0 })} />
                  </Field>
                  <Field label={tr('老用户每满 30 天加分')} help={tr('最多累计 4 个月（4 倍）')}>
                    <NumberInput unit={tr('分/月')} min={0} max={100} value={sc.ageTrustPer30d} onChange={e => setSc({ ageTrustPer30d: Number(e.target.value) || 0 })} />
                  </Field>
                  <Field label={tr('付费会员 / 历史付费加分')}>
                    <NumberInput unit={tr('分')} min={0} max={100} value={sc.paidTrust} onChange={e => setSc({ paidTrust: Number(e.target.value) || 0 })} />
                  </Field>
                  <Field label={tr('订阅 7 天内到期挽留加分')} help={tr('方便运营筛选高价值即将到期客户发放续费优惠')}>
                    <NumberInput unit={tr('分')} min={0} max={100} value={sc.expiringSoonBonus} onChange={e => setSc({ expiringSoonBonus: Number(e.target.value) || 0 })} />
                  </Field>
                  <Field label={tr('风控分折算扣减比例')} help={tr('使用权限分扣除「风控分 × 该比例%」')}>
                    <NumberInput unit="%" min={0} max={100} value={sc.riskPenaltyRatio} onChange={e => setSc({ riskPenaltyRatio: Number(e.target.value) || 0 })} />
                  </Field>
                </FieldGrid>

                <div className="mt-5 pt-5 border-t border-[var(--lx-border)]">
                  <FieldGrid>
                    <Field
                      label={tr('高权限用户隐式额度倍率（权限分 ≥ 80）')}
                      help={tr('用户端不显示具体倍率；120% 表示静默多给 20% 窗口额度，填 0 或 100 表示不自动调整')}
                    >
                      <NumberInput
                        unit="%"
                        min={0}
                        max={300}
                        value={sc.highTrustScale}
                        onChange={e => setSc({ highTrustScale: Number(e.target.value) || 0 })}
                      />
                    </Field>
                    <Field
                      label={tr('高风险用户隐式额度倍率（风控分 ≥ 降额阈值）')}
                      help={tr('用户端不显示具体倍率；75% 表示静默收紧 25% 窗口额度，填 0 或 100 表示不自动调整')}
                    >
                      <NumberInput
                        unit="%"
                        min={0}
                        max={300}
                        value={sc.lowTrustScale}
                        onChange={e => setSc({ lowTrustScale: Number(e.target.value) || 0 })}
                      />
                    </Field>
                  </FieldGrid>
                </div>
              </Section>
            </div>
          )}

          {/* 3. 访问风控规则 */}
          {part === 'risk' && (
            <div className="flex flex-col gap-5">
              <Section
                title={tr('运行模式与准入门槛')}
                description={tr('审计日志按 risk.trigger 搜索所有命中事件。建议调整严格规则前先开启影子观察模式验证误杀率。')}
              >
                <div className="grid gap-3 md:grid-cols-2">
                  <div className="rounded-xl border border-[var(--lx-border)] bg-[var(--lx-bg)] px-4 py-3">
                    <SwitchRow
                      label={tr('启用访问风控')}
                      help={tr('关闭后仅暂停自动拦截与记账审计，已保存的规则参数仍会保留。')}
                      checked={f.enabled}
                      onChange={enabled => d.set({ enabled })}
                    />
                  </div>
                  <div
                    className="rounded-xl border px-4 py-3 transition-colors"
                    style={{
                      background: f.observe
                        ? 'color-mix(in srgb, var(--lx-warning) 7%, var(--lx-bg))'
                        : 'var(--lx-bg)',
                      borderColor: f.observe
                        ? 'color-mix(in srgb, var(--lx-warning) 32%, var(--lx-border))'
                        : 'var(--lx-border)',
                    }}
                  >
                    <SwitchRow
                      label={tr('影子观察模式（只记录，不拦截）')}
                      help={tr('开启后命中规则只写入审计日志，不阻断实际访问，便于评估阈值是否过严。')}
                      checked={f.observe}
                      onChange={observe => d.set({ observe })}
                    />
                  </div>
                </div>
                <div className="mt-3 rounded-xl border border-[var(--lx-border)] bg-[var(--lx-bg)] px-4 py-3">
                  <SwitchRow
                    label={tr('验证邮箱后才能对话')}
                    help={tr('拦截未完成邮箱验证的新账号直接发起对话，防止批量脚本白嫖免费额度。')}
                    checked={f.requireVerifiedChat}
                    onChange={requireVerifiedChat => d.set({ requireVerifiedChat })}
                  />
                </div>
              </Section>

              <Section
                title={
                  <span className="inline-flex items-center gap-2">
                    <Gauge size={16} className="text-[var(--lx-accent)]" />
                    {tr('每分钟频率限制（RPM）')}
                  </span>
                }
                description={tr('按来源 IP 和登录账号分别统计每分钟请求次数，任一维度超过阈值即触发风控。填 0 表示不追加限制。')}
              >
                <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
                  {(
                    [
                      ['login', tr('登录'), tr('防暴力撞库')],
                      ['register', tr('注册'), tr('防批量注册')],
                      ['chat', tr('对话'), tr('防并发刷量')],
                      ['payment', tr('创建订单'), tr('防恶意锁单')],
                    ] as const
                  ).map(([k, label, hint]) => (
                    <div
                      key={k}
                      className="rounded-xl border border-[var(--lx-border)] bg-[var(--lx-bg)] p-3.5 flex flex-col gap-2"
                    >
                      <div className="flex items-center justify-between gap-2">
                        <span className="text-[13px] font-medium">{label}</span>
                        <Tag>{f[k] > 0 ? tr('已限流') : tr('不限')}</Tag>
                      </div>
                      <NumberInput
                        aria-label={label}
                        min={0}
                        max={100000}
                        step={1}
                        unit={tr('次/分')}
                        value={f[k]}
                        onChange={e => d.set({ [k]: Math.max(0, Number(e.target.value) || 0) })}
                      />
                      <span className="text-xs text-[var(--lx-text-2)]">{hint}</span>
                    </div>
                  ))}
                </div>
              </Section>

              <Section
                title={
                  <span className="inline-flex items-center gap-2">
                    <Clock size={16} className="text-[var(--lx-accent)]" />
                    {tr('定时静默窗口')}
                  </span>
                }
                description={tr('在指定时段内统一暂停对话与下单（支持跨午夜，例如 23 点至次日 7 点）。起始与结束小时相同则不限时。')}
              >
                <FieldGrid cols={3}>
                  <Field label={tr('暂停起始小时')} help={tr('0–23，整点生效')}>
                    <NumberInput
                      min={0}
                      max={23}
                      step={1}
                      unit={tr('点')}
                      value={f.start}
                      onChange={e => d.set({ start: Math.max(0, Math.min(23, Number(e.target.value) || 0)) })}
                    />
                  </Field>
                  <Field label={tr('恢复结束小时')} help={tr('与起始相同时表示关闭静默窗口')}>
                    <NumberInput
                      min={0}
                      max={23}
                      step={1}
                      unit={tr('点')}
                      value={f.end}
                      onChange={e => d.set({ end: Math.max(0, Math.min(23, Number(e.target.value) || 0)) })}
                    />
                  </Field>
                  <Field label={tr('时区偏移')} help={tr('北京时间请填 8')}>
                    <NumberInput
                      min={-12}
                      max={14}
                      step={1}
                      prefix="UTC"
                      value={f.timeOffset}
                      onChange={e => d.set({ timeOffset: Math.max(-12, Math.min(14, Number(e.target.value) || 0)) })}
                    />
                  </Field>
                </FieldGrid>
                <div className="mt-4">
                  <Banner
                    tone={quietActive ? 'warning' : 'neutral'}
                    title={quietActive ? tr('当前静默排期') : tr('静默窗口未启用')}
                  >
                    {quietActive
                      ? tr('{0}期间将暂停所有用户的对话与下单请求。', quietSummary)
                      : tr('起始与结束小时均为 {0}:00，全天 24 小时正常开放服务。', pad2(f.start))}
                  </Banner>
                </div>
              </Section>

              <Section
                title={
                  <span className="inline-flex items-center gap-2">
                    <Globe size={16} className="text-[var(--lx-accent)]" />
                    {tr('客户端、语言与黑名单拦截')}
                  </span>
                }
                description={tr('可快速点选要拦截的客户端或语言标签，也可直接在输入框里按空格增减自定义标识。')}
              >
                <div className="grid gap-5 lg:grid-cols-2">
                  <div className="flex flex-col gap-2.5">
                    <Field label={tr('限制对话与下单的客户端')} help={tr('按空格分隔，支持 web / windows / macos / android / ios / cli，命中后禁止对话、CLI 授权与下单')}>
                      <TextInput
                        placeholder="web android windows cli"
                        value={f.platforms}
                        onChange={e => d.set({ platforms: e.target.value })}
                      />
                    </Field>
                    <div className="flex flex-wrap gap-1.5">
                      {COMMON_PLATFORMS.map(p => {
                        const on = platformTokens.some(x => x.toLowerCase() === p);
                        return (
                          <button
                            key={p}
                            type="button"
                            aria-pressed={on}
                            onClick={() => d.set({ platforms: toggleToken(f.platforms, p) })}
                            className={cx(
                              'h-7 px-2.5 rounded-full text-xs border transition-colors font-mono',
                              on
                                ? 'border-[var(--lx-danger)] bg-[color-mix(in_srgb,var(--lx-danger)_12%,var(--lx-surface))] text-[var(--lx-danger-text)] font-medium'
                                : 'border-[var(--lx-border)] bg-[var(--lx-bg)] text-[var(--lx-text-2)] hover:text-[var(--lx-text)] hover:border-[var(--lx-border-strong)]',
                            )}
                          >
                            {on ? `× ${p}` : `+ ${p}`}
                          </button>
                        );
                      })}
                    </div>
                  </div>

                  <div className="flex flex-col gap-2.5">
                    <Field label={tr('限制对话与下单的语言')} help={tr('匹配浏览器 Accept-Language，按空格分隔')}>
                      <TextInput
                        placeholder="en-US zh-CN"
                        value={f.languages}
                        onChange={e => d.set({ languages: e.target.value })}
                      />
                    </Field>
                    <div className="flex flex-wrap gap-1.5">
                      {COMMON_LANGUAGES.map(l => {
                        const on = languageTokens.some(x => x.toLowerCase() === l.toLowerCase());
                        return (
                          <button
                            key={l}
                            type="button"
                            aria-pressed={on}
                            onClick={() => d.set({ languages: toggleToken(f.languages, l) })}
                            className={cx(
                              'h-7 px-2.5 rounded-full text-xs border transition-colors font-mono',
                              on
                                ? 'border-[var(--lx-danger)] bg-[color-mix(in_srgb,var(--lx-danger)_12%,var(--lx-surface))] text-[var(--lx-danger-text)] font-medium'
                                : 'border-[var(--lx-border)] bg-[var(--lx-bg)] text-[var(--lx-text-2)] hover:text-[var(--lx-text)] hover:border-[var(--lx-border-strong)]',
                            )}
                          >
                            {on ? `× ${l}` : `+ ${l}`}
                          </button>
                        );
                      })}
                    </div>
                  </div>
                </div>

                <div className="grid gap-5 lg:grid-cols-2 mt-5 pt-5 border-t border-[var(--lx-border)]">
                  <Field
                    label={
                      <span className="inline-flex items-center gap-2">
                        <span>{tr('拦截 IP 或 CIDR')}</span>
                        <Tag>{tr('{0} 条', ipCount)}</Tag>
                      </span>
                    }
                    help={tr('每行一个单个 IP 或网段（支持 IPv4 / IPv6 CIDR）')}
                  >
                    <TextArea
                      rows={5}
                      className="font-mono text-[13px]"
                      placeholder={'198.51.100.24\n203.0.113.0/24'}
                      value={f.blocked}
                      onChange={e => d.set({ blocked: e.target.value })}
                    />
                  </Field>
                  <Field
                    label={
                      <span className="inline-flex items-center gap-2">
                        <span>{tr('对话限制词')}</span>
                        <Tag>{tr('{0} 个', wordCount)}</Tag>
                      </span>
                    }
                    help={tr('每行一个关键词，用户输入命中时按当前风控模式记录或拦截')}
                  >
                    <TextArea
                      rows={5}
                      className="font-mono text-[13px]"
                      placeholder={tr('每行填写一个敏感词或违禁短语')}
                      value={f.words}
                      onChange={e => d.set({ words: e.target.value })}
                    />
                  </Field>
                </div>
              </Section>
            </div>
          )}

          {/* 4. 下单与支付风控 */}
          {part === 'orders' && (
            <div className="flex flex-col gap-5">
              <Section
                title={tr('金额上限与冷静期门槛')}
                description={tr('金额以“分”为单位配置，下方实时换算为元。过去 24 小时累计包含已支付及未过期的待支付订单，0 表示不限。')}
              >
                <FieldGrid cols={3}>
                  <Field label={tr('单笔上限')} help={tr('折合：{0}', centsPreview(f.maxOrder))}>
                    <NumberInput
                      unit={tr('分')}
                      value={f.maxOrder}
                      min={0}
                      step={1}
                      max={1000000000}
                      onChange={e => d.set({ maxOrder: Math.max(0, Number(e.target.value) || 0) })}
                    />
                  </Field>
                  <Field label={tr('24 小时累计上限')} help={tr('折合：{0}', centsPreview(f.maxDaily))}>
                    <NumberInput
                      unit={tr('分')}
                      value={f.maxDaily}
                      min={0}
                      step={1}
                      max={1000000000}
                      onChange={e => d.set({ maxDaily: Math.max(0, Number(e.target.value) || 0) })}
                    />
                  </Field>
                  <Field label={tr('注册冷静期')} help={tr('注册满指定小时后才允许下单，0 表示立即可下单')}>
                    <NumberInput
                      unit={tr('小时')}
                      value={f.paymentAge}
                      min={0}
                      step={1}
                      max={8760}
                      onChange={e => d.set({ paymentAge: Math.max(0, Number(e.target.value) || 0) })}
                    />
                  </Field>
                </FieldGrid>

                <div className="mt-4 rounded-xl border border-[var(--lx-border)] bg-[var(--lx-bg)] px-4 py-3">
                  <SwitchRow
                    label={tr('验证邮箱后才能下单')}
                    help={tr('未完成邮箱验证的账号不可创建支付订单，降低拒付与异常订单风险。')}
                    checked={f.requireVerified}
                    onChange={requireVerified => d.set({ requireVerified })}
                  />
                </div>
              </Section>

              <Section
                title={tr('支付通道应急熔断')}
                description={tr('当某个支付渠道出现通道故障或风控异常时，可一键临时暂停新订单拉起。')}
              >
                <div className="grid gap-3 sm:grid-cols-2">
                  {(
                    [
                      ['alipay', tr('支付宝'), tr('暂停后用户在收银台无法选择支付宝发起新订单')],
                      ['wxpay', tr('微信支付'), tr('暂停后用户在收银台无法选择微信支付发起新订单')],
                    ] as const
                  ).map(([k, label, help]) => {
                    const paused = blockedMethods.includes(k);
                    return (
                      <div
                        key={k}
                        className="rounded-xl border px-4 py-3.5 transition-colors"
                        style={{
                          background: paused
                            ? 'color-mix(in srgb, var(--lx-danger) 6%, var(--lx-bg))'
                            : 'var(--lx-bg)',
                          borderColor: paused
                            ? 'color-mix(in srgb, var(--lx-danger) 30%, var(--lx-border))'
                            : 'var(--lx-border)',
                        }}
                      >
                        <div className="flex items-center justify-between gap-3">
                          <div className="min-w-0">
                            <div className="flex items-center gap-2">
                              <span className="text-sm font-medium">{label}</span>
                              <StatusBadge tone={paused ? 'danger' : 'success'}>
                                {paused ? tr('已暂停') : tr('正常开放')}
                              </StatusBadge>
                            </div>
                            <p className="text-xs text-[var(--lx-text-2)] mt-1 leading-relaxed">{help}</p>
                          </div>
                          <Switch
                            checked={paused}
                            label={k === 'alipay' ? tr('暂停支付宝') : tr('暂停微信支付')}
                            onChange={on =>
                              d.set({
                                blockedMethods: [...blockedMethods.filter(v => v !== k), ...(on ? [k] : [])].join(' '),
                              })
                            }
                          />
                        </div>
                      </div>
                    );
                  })}
                </div>
              </Section>
            </div>
          )}

          {/* 5. 运营人员权限 */}
          {part === 'staff' && (
            <Section
              title={tr('运营人员权限')}
              description={tr('仅对角色为运营（ops）的账号生效。可将只读报表权限与敏感写操作精细化分离授予。')}
            >
              <FindAccount
                ops
                add={(id, email) => {
                  setNames(prev => ({ ...prev, [id]: email }));
                  if (!grants[id]) d.set({ grants: { ...grants, [id]: [] } });
                }}
              />

              {Object.keys(grants).length === 0 ? (
                <EmptyState
                  title={tr('暂未配置运营授权')}
                  hint={tr('搜索并添加角色为运营（ops）的账号，为其分配细粒度的报表查看或审核权限。')}
                />
              ) : (
                <div className="mt-5 flex flex-col gap-4">
                  {Object.entries(grants).map(([id, keys]) => (
                    <div
                      key={id}
                      className="rounded-xl border border-[var(--lx-border)] bg-[var(--lx-bg)] p-4 flex flex-col gap-4"
                    >
                      <div className="flex flex-wrap items-center justify-between gap-2 pb-3 border-b border-[var(--lx-border)]">
                        <div className="flex flex-wrap items-center gap-2 min-w-0">
                          <span className="font-semibold text-sm break-all">{namesById(id)}</span>
                          <Tag>{tr('已授 {0} 项', keys.length)}</Tag>
                        </div>
                        <div className="flex flex-wrap items-center gap-1.5">
                          <Button
                            size="sm"
                            variant="ghost"
                            onClick={() => {
                              const readKeys = READ_PERMISSIONS.map(([k]) => k);
                              const merged = Array.from(new Set([...keys, ...readKeys]));
                              d.set({ grants: { ...grants, [id]: merged } });
                            }}
                          >
                            {tr('全选只读')}
                          </Button>
                          <Button size="sm" variant="ghost" onClick={() => d.set({ grants: { ...grants, [id]: [] } })}>
                            {tr('清空')}
                          </Button>
                          <Button
                            size="sm"
                            variant="ghost"
                            className="!text-[var(--lx-danger-text)]"
                            onClick={() => {
                              const rest = { ...grants };
                              delete rest[id];
                              d.set({ grants: rest });
                            }}
                          >
                            <Trash2 size={14} />
                            {tr('移除')}
                          </Button>
                        </div>
                      </div>

                      <div className="grid gap-4 lg:grid-cols-2">
                        <div className="rounded-lg border border-[var(--lx-border)] bg-[var(--lx-surface)] p-3.5">
                          <div className="text-xs font-semibold text-[var(--lx-text-2)] mb-2.5">{tr('只读查看与导出')}</div>
                          <div className="grid grid-cols-2 gap-2.5">
                            {READ_PERMISSIONS.map(([k, label]) => (
                              <CheckRow
                                key={k}
                                label={label}
                                checked={keys.includes(k)}
                                onChange={on =>
                                  d.set({
                                    grants: {
                                      ...grants,
                                      [id]: on ? [...keys, k] : keys.filter(x => x !== k),
                                    },
                                  })
                                }
                              />
                            ))}
                          </div>
                        </div>

                        <div
                          className="rounded-lg border p-3.5"
                          style={{
                            background: 'color-mix(in srgb, var(--lx-warning) 5%, var(--lx-surface))',
                            borderColor: 'color-mix(in srgb, var(--lx-warning) 26%, var(--lx-border))',
                          }}
                        >
                          <div className="flex items-center gap-2 mb-2.5">
                            <span className="text-xs font-semibold text-[var(--lx-text)]">{tr('敏感写操作')}</span>
                            <StatusBadge tone="warning">{tr('谨慎授予')}</StatusBadge>
                          </div>
                          <div className="flex flex-col gap-2.5">
                            {WRITE_PERMISSIONS.map(([k, label]) => (
                              <CheckRow
                                key={k}
                                label={label}
                                help={
                                  k === 'review'
                                    ? tr('允许通过或拒绝新用户注册申请')
                                    : tr('允许在后台拉取并安装服务端更新包')
                                }
                                checked={keys.includes(k)}
                                onChange={on =>
                                  d.set({
                                    grants: {
                                      ...grants,
                                      [id]: on ? [...keys, k] : keys.filter(x => x !== k),
                                    },
                                  })
                                }
                              />
                            ))}
                          </div>
                        </div>
                      </div>
                    </div>
                  ))}
                </div>
              )}
            </Section>
          )}

          {/* 6. 账户安全通知 */}
          {part === 'mail' && (
            <Section
              title={
                <span className="inline-flex items-center gap-2">
                  <Mail size={16} className="text-[var(--lx-accent)]" />
                  {tr('账户安全与事件通知')}
                </span>
              }
              description={tr('配置关键账号安全与账务事件的邮件提醒策略。登录与找回密码验证码独立发送，不受此开关影响。')}
            >
              <div className="flex flex-col gap-3 max-w-3xl">
                <div className="rounded-xl border border-[var(--lx-border)] bg-[var(--lx-bg)] px-4 py-3.5">
                  <SwitchRow
                    label={tr('密码登录成功时通知')}
                    help={tr('用户通过账号密码登录成功后，向其已验证邮箱发送一封登录提醒邮件。')}
                    checked={f.loginNotices}
                    onChange={loginNotices => d.set({ loginNotices })}
                  />
                </div>
                <div className="rounded-xl border border-[var(--lx-border)] bg-[var(--lx-bg)] px-4 py-3.5">
                  <SwitchRow
                    label={tr('通过 SMTP 通知已验证邮箱')}
                    help={tr('包括注册、密码、绑定、停用、恢复、支付、调账和订阅变更。验证码独立发送。')}
                    checked={f.notices}
                    onChange={notices => d.set({ notices })}
                  />
                </div>
              </div>
            </Section>
          )}

          <SaveRow dirty={d.dirty} saving={saving} onReset={d.reset} />
        </form>
      )}
    </div>
  );
}

// ---------- 逐用户风控值 & 使用权限值面板 ----------

const SCORE_PAGE_SIZE = 30;

function UserScoresPanel({ onPolicyChanged }: { onPolicyChanged: () => void }) {
  const [q, setQ] = useState('');
  const [filter, setFilter] = useState('');
  const [sort, setSort] = useState('risk_desc');
  const [page, setPage] = useState(0);
  const [editing, setEditing] = useState<UserScoreRow | null>(null);
  const query = useDebounced(q.trim());

  const reqUrl = `/platform/protection/users?q=${encodeURIComponent(query)}&filter=${encodeURIComponent(filter)}&sort=${encodeURIComponent(sort)}&limit=${SCORE_PAGE_SIZE}&offset=${page * SCORE_PAGE_SIZE}`;
  const state = useData<UserScoresResp>(reqUrl);
  const sum = state.data?.summary;

  const columns: Column<UserScoreRow>[] = [
    {
      key: 'user',
      header: tr('用户'),
      mobile: 'title',
      cell: u => (
        <div className="flex items-center gap-2.5 min-w-0">
          <Avatar name={u.email} size={26} />
          <div className="min-w-0">
            <div className="flex items-center gap-1.5">
              <span className="truncate max-w-[220px] font-medium" title={u.email}>{u.email}</span>
              {!u.emailVerified && <Tag>{tr('未验邮')}</Tag>}
              {u.expiringSoon && <StatusBadge tone="warning">{tr('将到期')}</StatusBadge>}
            </div>
            <div className="text-xs text-[var(--lx-text-2)]">
              {u.planName || tr('免费')} · {tr('注册 {0} 天', u.ageDays)}
              {u.triggers24h > 0 && <span className="ml-1.5 text-[var(--lx-danger-text)]">{tr('24h 命中 {0} 次', u.triggers24h)}</span>}
            </div>
          </div>
        </div>
      ),
    },
    {
      key: 'risk',
      header: tr('风控值'),
      cell: u => <ScoreBar value={u.riskScore} kind="risk" overridden={u.riskOverridden} />,
    },
    {
      key: 'trust',
      header: tr('使用权限值'),
      cell: u => <ScoreBar value={u.trustScore} kind="trust" overridden={u.trustOverridden} />,
    },
    {
      key: 'scale',
      header: tr('隐式额度 / 加成'),
      hideBelow: 'lg',
      cell: u => (
        <div className="flex flex-wrap items-center gap-1.5 text-xs lx-num">
          <Tag title={tr('用户端隐藏的隐式窗口额度倍率')}>
            {u.effectiveQuotaScale === 100 ? '100%' : `${u.effectiveQuotaScale}%`}
          </Tag>
          {(u.boost5h > 0 || u.boost7d > 0) && (
            <StatusBadge tone="success">
              +{u.boost5h}% / +{u.boost7d}%
            </StatusBadge>
          )}
          {u.benefit.discount > 0 && <Tag>{tr('立减 {0}%', u.benefit.discount)}</Tag>}
        </div>
      ),
    },
    {
      key: 'status',
      header: tr('限制状态'),
      mobile: 'badge',
      cell: u => {
        if (u.benefit.chatBlocked || u.benefit.paymentBlocked) {
          return (
            <StatusBadge tone="danger">
              {u.benefit.chatBlocked && u.benefit.paymentBlocked
                ? tr('停对话与下单')
                : u.benefit.chatBlocked
                  ? tr('已停对话')
                  : tr('已停下单')}
            </StatusBadge>
          );
        }
        if (u.status === 'disabled') return <StatusBadge tone="danger">{tr('已停用')}</StatusBadge>;
        return <StatusBadge tone="success">{tr('正常')}</StatusBadge>;
      },
    },
  ];

  return (
    <div className="flex flex-col gap-5">
      {sum && (
        <StatRow cols={4}>
          <StatTile label={tr('当前筛选用户')} value={count(sum.totalUsers)} onClick={() => { setFilter(''); setPage(0); }} />
          <StatTile label={tr('高风险关注')} value={count(sum.highRisk)} tone={sum.highRisk ? 'danger' : undefined} sub={tr('达到降额或拦截阈值')} onClick={() => { setFilter('high_risk'); setPage(0); }} />
          <StatTile label={tr('高权限优质用户')} value={count(sum.highTrust)} tone="success" sub={tr('使用权限值 ≥ 75')} onClick={() => { setFilter('high_trust'); setPage(0); }} />
          <StatTile label={tr('已手动调整 / 受限')} value={`${count(sum.overridden)} / ${count(sum.restricted)}`} sub={tr('覆盖分值、折扣或限制')} onClick={() => { setFilter('overridden'); setPage(0); }} />
        </StatRow>
      )}

      <Section
        title={tr('每位用户的风控值与使用权限值')}
        description={tr('点击任意用户行或右侧「调整」按钮，即可查看评分依据并直接修改该用户的风控值、使用权限值、隐式额度系数、临时额度加成与折扣/封禁策略。')}
        flush
      >
        <Toolbar
          search={{ value: q, onChange: v => { setQ(v); setPage(0); }, placeholder: tr('按邮箱搜索用户') }}
          onReset={q || filter ? () => { setQ(''); setFilter(''); setPage(0); } : undefined}
          summary={state.data && tr('共 {0} 位用户', count(state.data.total))}
          actions={
            <Button size="sm" variant="quiet" onClick={state.reload}>
              <RefreshCw size={14} />
              {tr('刷新')}
            </Button>
          }
        >
          <FilterSelect
            label={tr('筛选')}
            value={filter}
            onChange={v => { setFilter(v); setPage(0); }}
            options={[
              ['', tr('全部用户')],
              ['high_risk', tr('高风险账号')],
              ['high_trust', tr('高权限用户（≥75）')],
              ['overridden', tr('已手动调整')],
              ['restricted', tr('受限 / 封禁')],
              ['expiring', tr('7 天内订阅到期')],
            ]}
          />
          <FilterSelect
            label={tr('排序')}
            value={sort}
            onChange={v => { setSort(v); setPage(0); }}
            options={[
              ['risk_desc', tr('风控值：高 → 低')],
              ['trust_desc', tr('权限值：高 → 低')],
              ['trust_asc', tr('权限值：低 → 高')],
              ['risk_asc', tr('风控值：低 → 高')],
            ]}
          />
        </Toolbar>

        <DataTable
          label={tr('用户风控与使用权限值')}
          columns={columns}
          rows={state.data?.data}
          rowKey={u => u.id}
          loading={state.loading}
          error={state.err}
          onRetry={state.reload}
          onRowClick={u => setEditing(u)}
          rowTone={u => (u.riskScore >= 65 || u.benefit.chatBlocked ? 'danger' : u.expiringSoon ? 'warning' : undefined)}
          empty={{ title: tr('没有符合条件的用户'), hint: tr('尝试放宽搜索词或切换筛选条件。') }}
          rowActions={u => (
            <Button size="sm" variant="quiet" onClick={() => setEditing(u)}>
              <SlidersHorizontal size={13} />
              {tr('调整')}
            </Button>
          )}
          paging={{ page, pageSize: SCORE_PAGE_SIZE, total: state.data?.total ?? 0, onPage: setPage }}
        />
      </Section>

      {editing && (
        <UserScoreDrawer
          user={editing}
          onClose={() => setEditing(null)}
          onSaved={() => {
            setEditing(null);
            state.reload();
            onPolicyChanged();
          }}
        />
      )}
    </div>
  );
}

function UserScoreDrawer({ user, onClose, onSaved }: { user: UserScoreRow; onClose: () => void; onSaved: () => void }) {
  const b = user.benefit ?? {};
  const [riskOv, setRiskOv] = useState(b.riskOverride != null ? String(b.riskOverride) : '');
  const [trustOv, setTrustOv] = useState(b.trustOverride != null ? String(b.trustOverride) : '');
  const [quotaScale, setQuotaScale] = useState(b.quotaScale ? String(b.quotaScale) : '');
  const [discount, setDiscount] = useState(b.discount ?? 0);
  const [chatRpm, setChatRpm] = useState(b.chatRpm ?? 0);
  const [until, setUntil] = useState(b.until ?? 0);
  const [chatBlocked, setChatBlocked] = useState(!!b.chatBlocked);
  const [paymentBlocked, setPaymentBlocked] = useState(!!b.paymentBlocked);
  const [note, setNote] = useState(b.note ?? '');
  const [saving, setSaving] = useState(false);

  async function save(clear = false) {
    setSaving(true);
    try {
      const payload = clear
        ? { clear: true }
        : {
            clear: false,
            riskOverride: riskOv.trim() === '' ? null : Math.max(0, Math.min(100, Number(riskOv) || 0)),
            trustOverride: trustOv.trim() === '' ? null : Math.max(0, Math.min(100, Number(trustOv) || 0)),
            quotaScale: quotaScale.trim() === '' ? 0 : Math.max(20, Math.min(300, Number(quotaScale) || 100)),
            discount: Math.max(0, Math.min(90, Number(discount) || 0)),
            chatRpm: Math.max(0, Math.min(100000, Number(chatRpm) || 0)),
            until,
            chatBlocked,
            paymentBlocked,
            note,
          };
      if (await runAction(() => api(`/platform/protection/users/${user.id}`, 'PUT', payload), clear ? tr('已恢复自动评分') : tr('已保存用户分值与策略'))) {
        onSaved();
      }
    } finally {
      setSaving(false);
    }
  }

  async function grantQuickBoost() {
    setSaving(true);
    try {
      const untilIso = new Date(Date.now() + 7 * 86400 * 1000).toISOString();
      if (
        await runAction(
          () => api(`/platform/users/${user.id}/quota-boost`, 'PUT', { boost5h: 50, boost7d: 50, until: untilIso }),
          tr('已发放 +50% 临时额度加成（7 天有效）'),
        )
      ) {
        onSaved();
      }
    } finally {
      setSaving(false);
    }
  }

  return (
    <Sheet title={tr('风控与权限值 · {0}', user.email)} onClose={onClose}>
      <div className="flex flex-col gap-5">
        {/* 当前评分卡与因子 */}
        <div className="grid grid-cols-2 gap-3">
          <div className="rounded-xl border border-[var(--lx-border)] bg-[var(--lx-bg)] p-3.5">
            <div className="flex items-center justify-between text-xs text-[var(--lx-text-2)]">
              <span>{tr('风控值（0–100）')}</span>
              <span>{tr('自动 {0}', user.autoRisk)}</span>
            </div>
            <div className="mt-2">
              <ScoreBar value={user.riskScore} kind="risk" overridden={user.riskOverridden} />
            </div>
            <div className="mt-2.5 flex flex-wrap gap-1">
              {user.riskFactors.length ? (
                user.riskFactors.map(k => <Tag key={k}>{FACTOR_LABELS[k] ?? k}</Tag>)
              ) : (
                <span className="text-xs text-[var(--lx-text-2)]">{tr('无风险命中项')}</span>
              )}
            </div>
          </div>

          <div className="rounded-xl border border-[var(--lx-border)] bg-[var(--lx-bg)] p-3.5">
            <div className="flex items-center justify-between text-xs text-[var(--lx-text-2)]">
              <span>{tr('使用权限值（0–100）')}</span>
              <span>{tr('自动 {0}', user.autoTrust)}</span>
            </div>
            <div className="mt-2">
              <ScoreBar value={user.trustScore} kind="trust" overridden={user.trustOverridden} />
            </div>
            <div className="mt-2.5 flex flex-wrap gap-1">
              {user.trustFactors.length ? (
                user.trustFactors.map(k => <Tag key={k}>{FACTOR_LABELS[k] ?? k}</Tag>)
              ) : (
                <span className="text-xs text-[var(--lx-text-2)]">{tr('基础新用户')}</span>
              )}
            </div>
          </div>
        </div>

        {/* 快捷处置模板 */}
        <SheetSection title={tr('快捷处置与权益发放')}>
          <div className="flex flex-wrap gap-2">
            <Button size="sm" variant="quiet" disabled={saving} onClick={() => void grantQuickBoost()}>
              <Zap size={13} />
              {tr('发 +50% 临时额度（7 天）')}
            </Button>
            <Button
              size="sm"
              variant="quiet"
              disabled={saving}
              onClick={() => {
                setRiskOv('5');
                setTrustOv('92');
                setQuotaScale('130');
                setDiscount(15);
                setChatBlocked(false);
                setPaymentBlocked(false);
              }}
            >
              <Sparkles size={13} />
              {tr('套用 VIP 优待预设')}
            </Button>
            <Button
              size="sm"
              variant="quiet"
              className="!text-[var(--lx-danger-text)]"
              disabled={saving}
              onClick={() => {
                setRiskOv('95');
                setTrustOv('10');
                setQuotaScale('50');
                setChatBlocked(true);
                setPaymentBlocked(true);
              }}
            >
              <ShieldAlert size={13} />
              {tr('套用高风险隔离预设')}
            </Button>
          </div>
          {user.boostUntil && (user.boost5h > 0 || user.boost7d > 0) && (
            <p className="mt-2 text-xs text-[var(--lx-text-2)]">
              {tr('当前生效中的临时额度加成：5h +{0}% / 7d +{1}%，到期：', user.boost5h, user.boost7d)}
              <When at={user.boostUntil} />
            </p>
          )}
        </SheetSection>

        {/* 手动修改分值与额度系数 */}
        <SheetSection title={tr('手动修改分值与隐式额度系数')}>
          <FieldGrid>
            <Field label={tr('风控值覆盖（0–100）')} help={tr('留空表示跟随系统自动打分（当前自动：{0}）', user.autoRisk)}>
              <NumberInput
                min={0}
                max={100}
                step={1}
                placeholder={String(user.autoRisk)}
                value={riskOv}
                onChange={e => setRiskOv(e.target.value)}
              />
            </Field>
            <Field label={tr('使用权限值覆盖（0–100）')} help={tr('留空表示跟随系统自动打分（当前自动：{0}）', user.autoTrust)}>
              <NumberInput
                min={0}
                max={100}
                step={1}
                placeholder={String(user.autoTrust)}
                value={trustOv}
                onChange={e => setTrustOv(e.target.value)}
              />
            </Field>
          </FieldGrid>
          <div className="mt-4">
            <Field
              label={tr('隐式额度系数（20–300%，用户端不显示）')}
              help={tr('留空跟随自动模型（当前生效：{0}%）；例如填 150 表示静默给 1.5 倍额度，填 60 表示静默降至 0.6 倍', user.effectiveQuotaScale)}
            >
              <NumberInput
                unit="%"
                min={20}
                max={300}
                step={5}
                placeholder={String(user.effectiveQuotaScale)}
                value={quotaScale}
                onChange={e => setQuotaScale(e.target.value)}
              />
            </Field>
          </div>
        </SheetSection>

        {/* 优惠、限速与封禁控制 */}
        <SheetSection title={tr('专属优惠、速率与访问控制')}>
          <FieldGrid>
            <Field label={tr('套餐优惠百分比（0–90）')} help={tr('仅个人套餐商品生效，与首单价取低')}>
              <NumberInput unit="%" min={0} max={90} step={1} value={discount} onChange={e => setDiscount(Number(e.target.value) || 0)} />
            </Field>
            <Field label={tr('每分钟对话上限')} help={tr('0 表示跟随全局风控')}>
              <NumberInput unit={tr('次/分')} min={0} max={100000} step={1} value={chatRpm} onChange={e => setChatRpm(Number(e.target.value) || 0)} />
            </Field>
          </FieldGrid>
          <div className="mt-4">
            <Field label={tr('策略到期时间（本地）')} help={tr('留空表示长期持续生效')}>
              <input
                className={cx(fieldCls, 'h-9 text-sm')}
                type="datetime-local"
                value={toLocalDatetimeValue(until)}
                onChange={e => setUntil(e.target.value ? Math.floor(new Date(e.target.value).getTime() / 1000) : 0)}
              />
            </Field>
          </div>
          <div className="grid gap-3 sm:grid-cols-2 mt-4">
            <div className="rounded-lg border border-[var(--lx-border)] bg-[var(--lx-bg)] px-3.5 py-2.5">
              <SwitchRow label={tr('暂停对话')} checked={chatBlocked} onChange={setChatBlocked} />
            </div>
            <div className="rounded-lg border border-[var(--lx-border)] bg-[var(--lx-bg)] px-3.5 py-2.5">
              <SwitchRow label={tr('暂停下单')} checked={paymentBlocked} onChange={setPaymentBlocked} />
            </div>
          </div>
          <div className="mt-4">
            <Field label={tr('管理员备注')} optional>
              <TextArea rows={2} value={note} onChange={e => setNote(e.target.value)} placeholder={tr('记录调整分值或限制的原因（仅后台可见）')} />
            </Field>
          </div>
        </SheetSection>

        <div className="flex flex-wrap items-center justify-between gap-2 pt-3 border-t border-[var(--lx-border)]">
          <Button size="sm" variant="ghost" className="!text-[var(--lx-danger-text)]" disabled={saving} onClick={() => void save(true)}>
            <RotateCcw size={13} />
            {tr('恢复自动评分')}
          </Button>
          <div className="flex items-center gap-2">
            <Button size="sm" variant="quiet" disabled={saving} onClick={onClose}>
              {tr('取消')}
            </Button>
            <Button size="sm" variant="primary" disabled={saving} onClick={() => void save(false)}>
              {saving ? tr('正在保存…') : tr('保存修改')}
            </Button>
          </div>
        </div>
      </div>
    </Sheet>
  );
}

// ---------- 运营工作台与账号审核 ----------

export function OpsPanel({ back }: { back: () => void }) {
  const state = useData<string[]>('/me/ops-access');
  const [path, setPath] = useState('');
  return (
    <main className="p-6 max-md:p-4 h-full overflow-auto bg-[var(--lx-bg)]">
      <div className="mx-auto max-w-[1160px] flex flex-col gap-5">
        <div className="flex items-center justify-between gap-3">
          <Button size="sm" variant="ghost" onClick={back}>
            <ArrowLeft size={15} />
            {tr('返回')}
          </Button>
          <span className="text-xs text-[var(--lx-text-2)]">{tr('运营工作台')}</span>
        </div>
        <Loaded state={state}>
          {keys => (
            <nav className="flex flex-wrap gap-2">
              {Object.entries(permissions)
                .filter(([k]) => keys.includes(k))
                .map(([k, label]) => {
                  const target =
                    ({ usage: 'usage/ranking', support: 'support/overview', finance: 'revenue/overview' } as Record<
                      string,
                      string
                    >)[k] ?? k;
                  const active = path === target;
                  return (
                    <Button key={k} size="sm" variant={active ? 'primary' : 'quiet'} onClick={() => setPath(target)}>
                      {label}
                    </Button>
                  );
                })}
              {!keys.length && (
                <EmptyState
                  title={tr('尚未分配权限')}
                  hint={tr('请联系超级管理员在“风控与权限 → 运营人员权限”中分配运营权限。')}
                />
              )}
            </nav>
          )}
        </Loaded>
        {path === 'review' ? (
          <ReviewQueue />
        ) : path === 'updates' ? (
          <UpdatePanel />
        ) : (
          path && <ReadReport key={path} path={path} />
        )}
      </div>
    </main>
  );
}

function ReadReport({ path }: { path: string }) {
  const state = useData<Record<string, unknown>>('/platform/' + path);
  return (
    <Loaded state={state}>
      {result => (
        <div className="grid gap-5">
          {Object.entries(result).map(([key, value]) => (
            <Section key={key} title={key}>
              <div className="overflow-x-auto">
                <ReportValue value={value} />
              </div>
            </Section>
          ))}
        </div>
      )}
    </Loaded>
  );
}

function ReportValue({ value }: { value: unknown }): ReactNode {
  if (Array.isArray(value)) {
    if (!value.length) return <span className="text-[var(--lx-text-2)]">—</span>;
    if (!value.every(item => item && typeof item === 'object')) return value.join(', ');
    const columns = Array.from(new Set(value.flatMap(row => Object.keys(row as Record<string, unknown>))));
    return (
      <table className="w-full text-[13px] text-left">
        <thead>
          <tr className="border-b border-[var(--lx-border)]">
            {columns.map(k => (
              <th key={k} className="p-2.5 text-xs font-medium text-[var(--lx-text-2)] whitespace-nowrap">
                {k}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {value.map((row, i) => (
            <tr key={i} className="border-t border-[var(--lx-border)] hover:bg-[var(--lx-hover)]">
              {columns.map(k => (
                <td key={k} className="p-2.5 align-top">
                  <ReportValue value={(row as Record<string, unknown>)[k]} />
                </td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
    );
  }
  if (value && typeof value === 'object') {
    return (
      <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-2 text-[13px]">
        {Object.entries(value).map(([k, v]) => (
          <div key={k} className="contents">
            <dt className="text-[var(--lx-text-2)]">{k}</dt>
            <dd>
              <ReportValue value={v} />
            </dd>
          </div>
        ))}
      </dl>
    );
  }
  return <span className="break-words">{String(value ?? '—')}</span>;
}

export function ReviewQueue() {
  const state = useData<{ email: string; code: string }[]>('/me/reviews');
  const [busy, lock] = useState(false);
  async function decide(email: string, code: string, status: string) {
    if (!window.confirm(status === 'active' ? tr('通过 {0} 的注册申请？', email) : tr('拒绝并停用 {0}？', email)))
      return;
    lock(true);
    try {
      await runAction(() => api('/me/reviews', 'POST', { code, status }), tr('审核完成'));
      state.reload();
    } finally {
      lock(false);
    }
  }
  return (
    <Section
      title={
        <span className="inline-flex items-center gap-2">
          <UserCheck size={16} className="text-[var(--lx-accent)]" />
          {tr('账号审核')}
        </span>
      }
      description={tr('每次列出最早的十条申请。审批码在十分钟后过期。')}
      actions={
        <Button size="sm" variant="quiet" onClick={state.reload}>
          <RefreshCw size={14} />
          {tr('刷新')}
        </Button>
      }
    >
      <Loaded state={state}>
        {items => (
          <div>
            {!items.length && <EmptyState title={tr('暂无待审核账号')} hint={tr('所有注册申请均已处理完毕。')} />}
            {items.map(v => (
              <div
                key={v.code}
                className="flex flex-wrap items-center gap-3 py-3 border-b last:border-b-0 border-[var(--lx-border)]"
              >
                <span className="flex-1 text-sm font-medium break-all">{v.email}</span>
                <div className="flex items-center gap-2">
                  <Button size="sm" variant="primary" disabled={busy} onClick={() => decide(v.email, v.code, 'active')}>
                    {tr('通过')}
                  </Button>
                  <Button
                    size="sm"
                    variant="quiet"
                    className="!text-[var(--lx-danger-text)]"
                    disabled={busy}
                    onClick={() => decide(v.email, v.code, 'disabled')}
                  >
                    {tr('拒绝')}
                  </Button>
                </div>
              </div>
            ))}
          </div>
        )}
      </Loaded>
    </Section>
  );
}

function FindAccount({ add, ops = false }: { add: (id: string, email: string) => void; ops?: boolean }) {
  const [q, set] = useState('');
  const [searching, setSearching] = useState(false);
  const [items, results] = useState<{ id: string; email: string; platformRole: string }[] | null>(null);
  const search = async () => {
    setSearching(true);
    try {
      await runAction(async () => {
        const { data } = await api<{ data: NonNullable<typeof items> }>(
          '/platform/users?limit=20&q=' + encodeURIComponent(q.trim()),
        );
        results(data.filter(i => !ops || i.platformRole === 'ops'));
      }, '');
    } finally {
      setSearching(false);
    }
  };
  return (
    <div className="flex flex-col gap-2">
      <div className="flex gap-2">
        <div className="relative flex-1 min-w-0">
          <Search
            size={15}
            aria-hidden
            className="absolute left-3 top-1/2 -translate-y-1/2 text-[var(--lx-text-2)] pointer-events-none"
          />
          <TextInput
            className="pl-9 w-full"
            placeholder={ops ? tr('输入邮箱查找运营账号') : tr('输入邮箱查找账号')}
            value={q}
            onChange={e => {
              set(e.target.value);
              results(null);
            }}
            onKeyDown={e => {
              if (e.key === 'Enter' && !e.nativeEvent.isComposing) {
                e.preventDefault();
                void search();
              }
            }}
          />
        </div>
        <Button size="sm" variant="quiet" disabled={searching} onClick={() => void search()}>
          {searching ? tr('查找中…') : tr('查找')}
        </Button>
      </div>
      {items?.length === 0 && <p className="text-xs text-[var(--lx-text-2)] px-1">{tr('没有符合条件的账号')}</p>}
      {items && items.length > 0 && (
        <div className="rounded-xl border border-[var(--lx-border)] bg-[var(--lx-bg)] divide-y divide-[var(--lx-border)] overflow-hidden">
          {items.map(i => (
            <button
              key={i.id}
              type="button"
              className="w-full flex items-center justify-between gap-3 px-3.5 py-2.5 text-sm break-all hover:bg-[var(--lx-hover)] transition-colors text-left"
              onClick={() => {
                add(i.id, i.email);
                results(null);
                set('');
              }}
            >
              <span className="flex items-center gap-2 min-w-0">
                <span className="truncate">{i.email}</span>
                {i.platformRole && i.platformRole !== 'user' && <Tag>{i.platformRole}</Tag>}
              </span>
              <span className="inline-flex items-center gap-1 text-xs font-medium text-[var(--lx-accent)] shrink-0">
                <Plus size={13} />
                {tr('添加')}
              </span>
            </button>
          ))}
        </div>
      )}
    </div>
  );
}

// ---------- 临时额度翻倍、定向加成与批量重置管理 ----------

type QuotaGrantsResp = {
  activeBoosts: {
    userId: string;
    email: string;
    planName: string;
    boost5h: number;
    boost7d: number;
    boostUntil: string;
    limitsResetAt: string | null;
  }[];
  recentResets: {
    userId: string;
    email: string;
    resetAt: string;
  }[];
  plans: { id: string; name: string; slug: string; tier: number; isDefault: boolean }[];
  totalActiveUsers: number;
};

function QuotaGrantsPanel() {
  const state = useData<QuotaGrantsResp>('/platform/quota/grants');
  const [scope, setScope] = useState<'all' | 'plan' | 'users'>('all');
  const [planId, setPlanId] = useState('');
  const [emailsText, setEmailsText] = useState('');
  const [boost5h, setBoost5h] = useState(100);
  const [boost7d, setBoost7d] = useState(100);
  const [durationHours, setDurationHours] = useState(24);
  const [reason, setReason] = useState('');
  const [busy, setBusy] = useState(false);

  const [resetScope, setResetScope] = useState<'all' | 'plan' | 'users'>('users');
  const [resetPlanId, setResetPlanId] = useState('');
  const [resetEmails, setResetEmails] = useState('');
  const [resetReason, setResetReason] = useState('');
  const [resetting, setResetting] = useState(false);

  const plans = state.data?.plans ?? [];
  const activeBoosts = state.data?.activeBoosts ?? [];
  const recentResets = state.data?.recentResets ?? [];

  async function applyBoost(e: React.FormEvent) {
    e.preventDefault();
    setBusy(true);
    try {
      const payload = {
        scope,
        planId: scope === 'plan' ? planId : '',
        emails: scope === 'users' ? [emailsText] : [],
        boost5h,
        boost7d,
        durationHours,
        reason,
      };
      const res = await runAction(
        () => api<{ updated: number }>('/platform/quota/boost', 'POST', payload),
        tr('已发放临时额度翻倍 / 加成'),
      );
      if (res) {
        setReason('');
        state.reload();
      }
    } finally {
      setBusy(false);
    }
  }

  async function applyReset(e: React.FormEvent) {
    e.preventDefault();
    setResetting(true);
    try {
      const payload = {
        scope: resetScope,
        planId: resetScope === 'plan' ? resetPlanId : '',
        emails: resetScope === 'users' ? [resetEmails] : [],
        reason: resetReason,
      };
      const res = await runAction(
        () => api<{ updated: number }>('/platform/quota/reset', 'POST', payload),
        tr('已完成配额窗口重置'),
      );
      if (res) {
        setResetReason('');
        state.reload();
      }
    } finally {
      setResetting(false);
    }
  }

  async function revoke(userId: string) {
    if (await runAction(() => api(`/platform/quota/boost/${userId}`, 'DELETE'), tr('已撤销该用户的临时额度加成'))) {
      state.reload();
    }
  }

  const boostColumns: Column<QuotaGrantsResp['activeBoosts'][number]>[] = [
    {
      key: 'email',
      header: tr('用户'),
      mobile: 'title',
      cell: r => (
        <div className="min-w-0">
          <div className="font-medium truncate max-w-[240px]">{r.email}</div>
          <div className="text-xs text-[var(--lx-text-2)]">{r.planName || tr('默认套餐')}</div>
        </div>
      ),
    },
    {
      key: 'boost5h',
      header: tr('5 小时加成'),
      cell: r => (
        <StatusBadge tone={r.boost5h >= 100 ? 'success' : 'neutral'}>
          {r.boost5h > 0 ? `+${r.boost5h}% (${((100 + r.boost5h) / 100).toFixed(r.boost5h % 100 === 0 ? 0 : 1)}×)` : '—'}
        </StatusBadge>
      ),
    },
    {
      key: 'boost7d',
      header: tr('7 天加成'),
      cell: r => (
        <StatusBadge tone={r.boost7d >= 100 ? 'success' : 'neutral'}>
          {r.boost7d > 0 ? `+${r.boost7d}% (${((100 + r.boost7d) / 100).toFixed(r.boost7d % 100 === 0 ? 0 : 1)}×)` : '—'}
        </StatusBadge>
      ),
    },
    {
      key: 'until',
      header: tr('到期时间'),
      cell: r => <When at={r.boostUntil} />,
    },
    {
      key: 'act',
      header: '',
      align: 'right',
      cell: r => (
        <Button size="sm" variant="ghost" className="!text-[var(--lx-danger-text)]" onClick={() => void revoke(r.userId)}>
          {tr('撤销')}
        </Button>
      ),
    },
  ];

  return (
    <div className="flex flex-col gap-5">
      <Banner tone="neutral" title={tr('显式翻倍加成 vs 隐式额度调控')}>
        {tr('此处发放的临时翻倍（如 2× / +100%）会在所有用户端的 5 小时 / 7 天配额条中以「原有 + 翻倍」双段进度条与到期提示高亮展示；后台静默隐式额度缩放仍在「加权打分模型」与单人设置中独立生效，对用户完全不可见。')}
      </Banner>

      <StatRow cols={3}>
        <StatTile label={tr('生效中临时加成用户')} value={count(activeBoosts.length)} tone={activeBoosts.length > 0 ? 'success' : undefined} />
        <StatTile label={tr('全站活跃账号')} value={count(state.data?.totalActiveUsers ?? 0)} />
        <StatTile label={tr('近期人工重置记录')} value={count(recentResets.length)} />
      </StatRow>

      <div className="grid gap-5 lg:grid-cols-2">
        {/* 发放临时额度翻倍 / 加成 */}
        <Section
          title={
            <span className="inline-flex items-center gap-2">
              <Sparkles size={16} className="text-[var(--lx-accent)]" />
              {tr('发放临时额度翻倍 / 加成')}
            </span>
          }
          description={tr('支持全站活动、按套餐档位或按用户邮箱批量发放，客户端立即刷新为双段「原有 + 翻倍」配额条。')}
        >
          <form onSubmit={applyBoost} className="flex flex-col gap-4">
            <Field label={tr('适用范围')}>
              <div className="flex flex-wrap gap-1.5">
                {(
                  [
                    ['all', tr('全部活跃用户')],
                    ['plan', tr('指定套餐')],
                    ['users', tr('指定用户邮箱')],
                  ] as const
                ).map(([k, label]) => (
                  <button
                    key={k}
                    type="button"
                    onClick={() => setScope(k)}
                    className={cx(
                      'h-8 px-3 rounded-lg text-xs border transition-colors',
                      scope === k
                        ? 'border-[var(--lx-accent)] bg-[color-mix(in_srgb,var(--lx-accent)_12%,var(--lx-surface))] font-medium text-[var(--lx-text)]'
                        : 'border-[var(--lx-border)] bg-[var(--lx-bg)] text-[var(--lx-text-2)] hover:text-[var(--lx-text)]',
                    )}
                  >
                    {label}
                  </button>
                ))}
              </div>
            </Field>

            {scope === 'plan' && (
              <Field label={tr('选择套餐')}>
                <select className={fieldCls} value={planId} onChange={e => setPlanId(e.target.value)} required>
                  <option value="">{tr('请选择套餐…')}</option>
                  {plans.map(p => (
                    <option key={p.id} value={p.id}>
                      {p.name} {p.isDefault ? `(${tr('默认')})` : ''}
                    </option>
                  ))}
                </select>
              </Field>
            )}

            {scope === 'users' && (
              <Field label={tr('目标用户邮箱')} help={tr('支持多个邮箱，用逗号、空格或换行分隔')}>
                <TextArea rows={3} placeholder="user1@example.com, user2@example.com" value={emailsText} onChange={e => setEmailsText(e.target.value)} required />
              </Field>
            )}

            <Field label={tr('快捷倍率预设')}>
              <div className="flex flex-wrap gap-1.5">
                {(
                  [
                    [50, '1.5× (+50%)'],
                    [100, tr('2× 翻倍 (+100%)')],
                    [200, '3× (+200%)'],
                    [400, '5× (+400%)'],
                  ] as const
                ).map(([pct, label]) => (
                  <Button
                    key={pct}
                    size="sm"
                    variant={boost5h === pct && boost7d === pct ? 'primary' : 'quiet'}
                    onClick={() => {
                      setBoost5h(pct);
                      setBoost7d(pct);
                    }}
                  >
                    {label}
                  </Button>
                ))}
              </div>
            </Field>

            <FieldGrid cols={3}>
              <Field label={tr('5 小时增幅')}>
                <NumberInput unit="%" min={0} max={500} value={boost5h} onChange={e => setBoost5h(Math.max(0, Math.min(500, Number(e.target.value) || 0)))} />
              </Field>
              <Field label={tr('7 天增幅')}>
                <NumberInput unit="%" min={0} max={500} value={boost7d} onChange={e => setBoost7d(Math.max(0, Math.min(500, Number(e.target.value) || 0)))} />
              </Field>
              <Field label={tr('有效时长')}>
                <NumberInput unit={tr('小时')} min={1} max={8760} value={durationHours} onChange={e => setDurationHours(Math.max(1, Math.min(8760, Number(e.target.value) || 24)))} />
              </Field>
            </FieldGrid>

            <div className="flex flex-wrap gap-1.5">
              {(
                [
                  [6, tr('6 小时')],
                  [24, tr('24 小时')],
                  [72, tr('3 天')],
                  [168, tr('7 天')],
                ] as const
              ).map(([h, label]) => (
                <button
                  key={h}
                  type="button"
                  onClick={() => setDurationHours(h)}
                  className={cx(
                    'h-7 px-2.5 rounded-full text-xs border transition-colors',
                    durationHours === h
                      ? 'border-[var(--lx-accent)] text-[var(--lx-accent)] font-medium'
                      : 'border-[var(--lx-border)] text-[var(--lx-text-2)] hover:text-[var(--lx-text)]',
                  )}
                >
                  {label}
                </button>
              ))}
            </div>

            <Field label={tr('备注说明（写入审计日志）')}>
              <TextInput placeholder={tr('例如：节假日全站双倍额度活动 / 故障补偿')} value={reason} onChange={e => setReason(e.target.value)} />
            </Field>

            <div>
              <Button type="submit" variant="primary" disabled={busy}>
                <Zap size={14} />
                {busy ? tr('发放中…') : tr('立即发放临时额度加成')}
              </Button>
            </div>
          </form>
        </Section>

        {/* 批量 / 定向立即重置配额窗口 */}
        <Section
          title={
            <span className="inline-flex items-center gap-2">
              <RefreshCw size={16} className="text-[var(--lx-accent)]" />
              {tr('立即重置配额窗口')}
            </span>
          }
          description={tr('将目标用户的 5 小时与 7 天滚动窗口起点设为当前时刻，已用进度立即清零恢复至 100% 剩余。')}
        >
          <form onSubmit={applyReset} className="flex flex-col gap-4">
            <Field label={tr('重置范围')}>
              <div className="flex flex-wrap gap-1.5">
                {(
                  [
                    ['users', tr('指定用户邮箱')],
                    ['plan', tr('指定套餐')],
                    ['all', tr('全部活跃用户')],
                  ] as const
                ).map(([k, label]) => (
                  <button
                    key={k}
                    type="button"
                    onClick={() => setResetScope(k)}
                    className={cx(
                      'h-8 px-3 rounded-lg text-xs border transition-colors',
                      resetScope === k
                        ? 'border-[var(--lx-accent)] bg-[color-mix(in_srgb,var(--lx-accent)_12%,var(--lx-surface))] font-medium text-[var(--lx-text)]'
                        : 'border-[var(--lx-border)] bg-[var(--lx-bg)] text-[var(--lx-text-2)] hover:text-[var(--lx-text)]',
                    )}
                  >
                    {label}
                  </button>
                ))}
              </div>
            </Field>

            {resetScope === 'plan' && (
              <Field label={tr('选择套餐')}>
                <select className={fieldCls} value={resetPlanId} onChange={e => setResetPlanId(e.target.value)} required>
                  <option value="">{tr('请选择套餐…')}</option>
                  {plans.map(p => (
                    <option key={p.id} value={p.id}>
                      {p.name} {p.isDefault ? `(${tr('默认')})` : ''}
                    </option>
                  ))}
                </select>
              </Field>
            )}

            {resetScope === 'users' && (
              <Field label={tr('目标用户邮箱')} help={tr('支持多个邮箱，用逗号、空格或换行分隔')}>
                <TextArea rows={3} placeholder="user1@example.com" value={resetEmails} onChange={e => setResetEmails(e.target.value)} required />
              </Field>
            )}

            <Field label={tr('重置原因（写入审计日志）')}>
              <TextInput placeholder={tr('例如：上游故障补偿一键重置 / 客服工单处理')} value={resetReason} onChange={e => setResetReason(e.target.value)} />
            </Field>

            <div>
              <Button type="submit" variant="quiet" disabled={resetting}>
                <RefreshCw size={14} />
                {resetting ? tr('重置中…') : tr('立即清零重置 5h / 7d 配额')}
              </Button>
            </div>

            {recentResets.length > 0 && (
              <div className="pt-3 border-t border-[var(--lx-border)]">
                <div className="text-xs font-medium text-[var(--lx-text-2)] mb-2">{tr('最近配额重置记录')}</div>
                <div className="flex flex-col gap-1.5 max-h-44 overflow-y-auto">
                  {recentResets.slice(0, 8).map(r => (
                    <div key={r.userId} className="flex items-center justify-between gap-2 text-xs py-1 px-2 rounded-lg bg-[var(--lx-bg)]">
                      <span className="truncate">{r.email}</span>
                      <span className="text-[var(--lx-text-3)] shrink-0"><When at={r.resetAt} /></span>
                    </div>
                  ))}
                </div>
              </div>
            )}
          </form>
        </Section>
      </div>

      {/* 当前生效中的临时额度加成列表 */}
      <Section
        title={tr('当前生效中的临时额度翻倍 / 加成')}
        description={tr('到期后将自动恢复至套餐基准配额，也可随时点击「撤销」提前结束。')}
        actions={
          <Button size="sm" variant="ghost" onClick={state.reload}>
            <RefreshCw size={13} />
            {tr('刷新')}
          </Button>
        }
      >
        <Loaded state={state}>
          {() => (
            <DataTable
              label={tr('当前生效中的临时额度翻倍 / 加成')}
              rows={activeBoosts}
              columns={boostColumns}
              rowKey={r => r.userId}
              empty={{ title: tr('当前没有生效中的临时额度加成'), hint: tr('可在上方表单一键发放 2× 翻倍或定向加成。') }}
            />
          )}
        </Loaded>
      </Section>
    </div>
  );
}
