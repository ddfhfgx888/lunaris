import {AdminOperator} from './AdminOperator';
import { LanguageSelect } from './LanguageSelect';
import { lang, locale, tr } from '../i18n';
import { Fragment, useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import { BarChart3, Blocks, Cpu, CreditCard, ExternalLink, Headphones, LayoutDashboard, ShieldAlert, Sliders, Users } from 'lucide-react';
import { AdminNavContext, confirmDiscard, formatAdminTarget, hasUnsaved, parseAdminHash, parseAdminTarget, type AdminLocation, type AdminNav } from '../lib/adminNav';
import { AdminProtection, ReviewQueue } from './AdminProtection';
import { AuditAdmin, OrgsAdmin, SystemAdmin, UsersAdmin } from './AdminOps';
import { SubscriptionsAdmin } from './AdminSubs';
import { BillingAdmin } from './AdminBilling';
import { RevenueAdmin } from './AdminRevenue';
import { OverviewAdmin } from './AdminOverview';
import { UsageStatsAdmin } from './AdminUsage';
import { CustomerOpsAdmin } from './AdminCustomerOps';
import { InvitesAdmin } from './AdminInvites';
import { PaymentsAdmin } from './AdminPayments';
import { MediaAdmin } from './AdminMedia';
import { GenerationsAdmin } from './AdminGenerations';
import { AdminStorage } from './AdminStorage';
import { AdminSites } from './AdminSites';
import { AdminCluster } from './AdminCluster';
import { Models } from './AdminModels';
import { RoutingAdmin } from './AdminRouting';
import { PlansAdmin } from './AdminPlans';
import { PluginsAdmin } from './AdminPlugins';
import { ReleasesAdmin } from './AdminReleases';
import { AdjustmentsAdmin } from './AdminAdjustments';
import { AnnouncementsAdmin } from './AdminAnnouncements';
import { AdminProfitability } from './AdminProfitability';
import { AdminIntegrations } from './AdminIntegrations';
import { AdminBrand, type BrandConfig } from './AdminBrand';
import { AdminSupport } from './AdminSupport';
import { CodesAdmin } from './AdminCodes';
import { SettingsAdmin } from './AdminSettings';
import { PlatformSkills, SandboxAdmin, SearchProviders } from './AdminCapabilities';
import { ConsoleShell, type ConsoleNavGroup } from './Shell';
import { fieldCls } from './ui';

export { useData } from './AdminUi';

/** 同一个中文词在字段里译成单数，菜单里要用复数 */
const plural = (zh: string, en: string) => (lang === 'en' ? en : zh);

const NAV_GROUPS: readonly ConsoleNavGroup[] = [
  { id: 'home', label: '', items: [
    { id: 'overview', label: tr('概览'), icon: <LayoutDashboard size={16} />, description: tr('有没有问题要处理，以及最近的经营情况。'), keywords: 'home dashboard' },
  ] },
  { id: 'people', label: tr('用户与团队'), icon: <Users size={16} />, items: [
    { id: 'users', label: tr('用户'), description: tr('查找用户，查看套餐与用量，处理账号问题。'), keywords: 'password account member credits' },
    { id: 'orgs', label: tr('团队'), description: tr('团队的套餐、席位与额度，以及新团队的默认设置。'), keywords: 'organization team seat trial' },
    { id: 'support', label: tr('客服与工单'), description: tr('工单一览、客服账号与权限、快捷回复、AI 客服与独立客服工作台入口。'), keywords: 'agent ticket desk support' },
    { id: 'ops', label: tr('客户运营'), description: tr('找出即将到期、流失或有价值的客户，并跟进。'), keywords: 'crm churn' },
    { id: 'announcements', label: tr('公告'), description: tr('在用户端显示的通知与活动。'), keywords: 'banner notice' },
    { id: 'invites', label: tr('邀请'), description: tr('邀请码、邀请奖励与邀请记录。'), keywords: 'referral invitation' },
  ] },
  { id: 'security-group', label: tr('风控与权限'), icon: <ShieldAlert size={16} />, items: [
    { id: 'protection', label: tr('风控与权限值'), description: tr('多维加权风控分、使用权限分、逐用户分值查看与修改、隐式额度调控与下单风控。'), keywords: 'risk score trust quota protection permissions' },
    { id: 'review', label: tr('账号审核'), description: tr('通过或拒绝待审核的注册申请。'), keywords: 'approval review' },
  ] },
  { id: 'sales', label: tr('套餐与订单'), icon: <CreditCard size={16} />, items: [
    { id: 'plans', label: plural(tr('套餐'), 'Plans'), description: tr('每档套餐的价格、额度与可用功能，以及官网上怎么展示。'), keywords: 'plan price quota website seat' },
    { id: 'subs', label: tr('订阅'), description: tr('谁在用哪档套餐，什么时候到期。'), keywords: 'subscription expiry' },
    { id: 'payments', label: tr('订单与支付'), description: tr('在线订单、退款、商品与收款渠道。'), keywords: 'refund order gateway' },
    { id: 'integrations', label: tr('外部店铺'), description: tr('在发卡网、Stripe 等平台收款，付款后自动发货。'), keywords: 'webhook epay' },
    { id: 'codes', label: plural(tr('兑换码'), 'Redemption codes'), description: tr('套餐激活码、积分码与重置卡。'), keywords: 'redeem code' },
  ] },
  { id: 'models-group', label: plural(tr('模型'), 'Models'), icon: <Cpu size={16} />, items: [
    { id: 'models', label: tr('渠道与模型'), description: tr('上游渠道、模型目录与单价。'), keywords: 'channel key price' },
    { id: 'routing', label: tr('路由'), description: tr('请求走哪个渠道，出错时怎么切换。'), keywords: 'route group' },
    { id: 'adjustments', label: tr('临时调整'), description: tr('限时调整模型的价格、额度倍率或开放范围。'), keywords: 'discount' },
    { id: 'generations', label: tr('图片与视频'), description: tr('图片和视频生成的任务记录与开关。'), keywords: 'image video' },
  ] },
  { id: 'analytics', label: tr('用量与收益'), icon: <BarChart3 size={16} />, items: [
    { id: 'revenue', label: tr('收入与成本'), description: tr('收了多少钱、花了多少上游成本。'), keywords: 'revenue cost' },
    { id: 'profitability', label: tr('盈亏分析'), description: tr('每档套餐、每个用户是赚是亏。'), keywords: 'profit margin' },
    { id: 'usage', label: tr('用量明细'), description: tr('按用户、按模型查看请求与 token。'), keywords: 'token usage' },
    { id: 'billing', label: tr('计费对账'), description: tr('平台计费金额与上游实际花费的差异。'), keywords: 'reconcile balance' },
  ] },
  { id: 'capabilities', label: tr('功能'), icon: <Blocks size={16} />, items: [
    { id: 'search', label: tr('联网搜索'), description: tr('对话里“搜索”功能使用的服务。'), keywords: 'tavily brave searxng web' },
    { id: 'media', label: tr('视频理解'), description: tr('用户上传视频或发视频链接后，由服务器截取画面和声音交给模型。'), keywords: 'video media ffmpeg yt-dlp' },
    { id: 'sandbox', label: tr('代码沙箱'), description: tr('运行代码的节点与容器规格。'), keywords: 'node container' },
    { id: 'sites', label: tr('站点托管'), description: tr('AI 网页托管策略、分布式边缘节点与全站发布审核。'), keywords: 'site host preview deploy domain edge distributed' },
    { id: 'skills', label: tr('平台技能'), description: tr('对所有用户可见的内置技能，由用户自行启用。'), keywords: 'skill zip' },
    { id: 'plugins', label: tr('插件与市场'), description: tr('用户可以安装的插件、技能、连接器、人格和助手。'), keywords: 'mcp plugin market' },
  ] },
  { id: 'system-group', label: tr('系统'), icon: <Sliders size={16} />, items: [
    { id: 'settings', label: tr('设置'), description: tr('注册登录、邮件、安全策略与计费口径。'), keywords: tr('邮件 验证码 登录 权限 风控 钉钉 SMTP OAuth Google GitHub 微信 QQ') },
    { id:'operator', label:tr('次属运营'),description:tr('独立 AI 的运营权限、预算与执行记录。'),keywords:'AI operator' },
    { id: 'brand',  label: tr('品牌'), description: tr('名称、图标、配色与版权信息。'), keywords: 'logo theme' },
    { id: 'storage', label: tr('对象存储'), description: tr('配置本地磁盘、Amazon S3、Cloudflare R2、阿里云 OSS、腾讯云 COS 或 MinIO。'), keywords: 's3 r2 cloudflare oss cos minio b2 storage bucket cdn' },
    { id: 'cluster', label: tr('集群与队列'), description: tr('多集群节点拓扑、负载均衡健康状态与分布式异步任务队列。'), keywords: 'cluster worker queue async loadbalance ha' },
    { id: 'releases', label: tr('客户端版本'), description: tr('桌面与手机客户端的更新发布。'), keywords: 'android windows release' },
    { id: 'status', label: tr('运行状态'), description: tr('服务、数据库、节点与备份是否正常。'), keywords: 'health backup' },
    { id: 'audit', label: tr('审计日志'), description: tr('谁在什么时候改了什么。'), keywords: 'log history' },
  ] },
];
const PAGES = new Set(NAV_GROUPS.flatMap(g => g.items.map(i => i.id)));

/** 旧版页面名与分区名，仍可作为 goto / initialTab 的目标 */
const ALIASES: Record<string, string> = {
  routegroups: 'routing', system: 'status', analytics: 'overview', ai: 'models', commerce: 'plans', community: 'users', capabilities: 'search', risk: 'protection',
};
function resolve(target: string): AdminLocation | null {
  const l = parseAdminTarget(target);
  const page = ALIASES[l.page] ?? l.page;
  return PAGES.has(page) ? { ...l, page } : null;
}
function current(): AdminLocation | null {
  const l = parseAdminHash(location.hash);
  return l && resolve(formatAdminTarget(l));
}

// ---------- 尚未换成 AdminUi 的页面用的基础件（组织控制台也在用） ----------
export const Card = ({ children, className = '' }: { children: ReactNode; className?: string }) => (
  <div className={`p-5 max-md:p-4 border border-[var(--lx-border)] bg-[var(--lx-surface)] ${className}`} style={{ borderRadius: 'var(--lx-radius-card)' }}>
    {children}
  </div>
);
export const Th = ({ children, className = '' }: { children?: ReactNode; className?: string }) => (
  <th className={`text-left font-medium text-xs text-[var(--lx-text-2)] py-2 pr-4 whitespace-nowrap ${className}`}>{children}</th>
);
export const Td = ({ children, className = '', colSpan }: { children?: ReactNode; className?: string; colSpan?: number }) => (
  <td colSpan={colSpan} className={`py-2.5 pr-4 text-[13.5px] border-t border-[var(--lx-border)] ${className}`}>{children}</td>
);
export const Link = ({ className = '', ...p }: React.ButtonHTMLAttributes<HTMLButtonElement>) => (
  <button type="button" {...p} className={`text-[var(--lx-text-2)] hover:text-[var(--lx-text)] underline-offset-4 hover:underline text-[13px] mr-3 ${className}`} />
);
export const Input = ({ className = '', ...p }: React.InputHTMLAttributes<HTMLInputElement>) => (
  <input {...p} className={`${fieldCls} ${className}`} />
);
export const fmt = (s?: string | null) => (s ? new Date(s).toLocaleString(locale, { hour12: false }) : '—');

export function Admin({ onBack, backLabel, onAddChannel, onOpenSupportDesk, brandName, onBrandUpdated, initialTab }: {
  onBack: () => void;
  backLabel?: string;
  onAddChannel: () => void;
  onOpenSupportDesk?: () => void;
  brandName?: string;
  onBrandUpdated?: (b: BrandConfig) => void;
  /** 打开后先显示哪一页（页面名或旧名称，如 models）；默认取地址里的页面，再默认概览 */
  initialTab?: string;
}) {
  const [loc, setLoc] = useState<AdminLocation>(() => (initialTab ? resolve(initialTab) : null) ?? current() ?? { page: 'overview', sub: '', params: {} });
  // 每次 goto / 后退都算一次新的打开：同一页面换了参数也会按地址重新读取筛选
  const [visit, setVisit] = useState(0);
  const latest = useRef({ loc, onBack });
  latest.current = { loc, onBack };

  const write = useCallback((next: AdminLocation, push: boolean) => {
    const url = `#admin/${formatAdminTarget(next)}`;
    if (location.hash !== url) history[push ? 'pushState' : 'replaceState'](null, '', url);
    latest.current.loc = next;
    setLoc(next);
    if (push) setVisit(v => v + 1);
  }, []);

  useEffect(() => {
    write(latest.current.loc, !parseAdminHash(location.hash));
    // 浏览器后退 / 前进；退到后台之外的地址就离开后台
    const onPop = async () => {
      if (hasUnsaved()) {
        const to = location.hash;
        history.pushState(null, '', `#admin/${formatAdminTarget(latest.current.loc)}`);
        if (!(await confirmDiscard())) return;
        history.replaceState(null, '', to || location.pathname + location.search);
      }
      const next = current();
      if (next) { latest.current.loc = next; setLoc(next); setVisit(v => v + 1); } else latest.current.onBack();
    };
    window.addEventListener('popstate', onPop);
    return () => window.removeEventListener('popstate', onPop);
  }, [write]);

  const goto = useCallback((target: string) => {
    const next = resolve(target);
    if (!next) return;
    if (!hasUnsaved()) { write(next, true); return; }
    void confirmDiscard().then(ok => { if (ok) write(next, true); });
  }, [write]);
  const replace = useCallback<AdminNav['replace']>(p => {
    const l = latest.current.loc;
    write({ ...l, sub: p.sub ?? l.sub, params: p.params ?? l.params }, false);
  }, [write]);
  const nav = useMemo<AdminNav>(() => ({ location: loc, goto, replace }), [loc, goto, replace]);

  const leave = async () => {
    if (hasUnsaved() && !(await confirmDiscard())) return;
    history.replaceState(null, '', location.pathname + location.search);
    onBack();
  };

  const pages: Record<string, () => ReactNode> = {
    overview: () => <OverviewAdmin goto={goto} />,
    protection: () => <AdminProtection />,
    operator:()=> <AdminOperator/>, review:()=> <ReviewQueue/>, users: () => <UsersAdmin />, orgs: () => <OrgsAdmin />, support: () => <AdminSupport />, ops: () => <CustomerOpsAdmin />,
    announcements: () => <AnnouncementsAdmin />, invites: () => <InvitesAdmin />,
    plans: () => <PlansAdmin />, subs: () => <SubscriptionsAdmin />, payments: () => <PaymentsAdmin />,
    integrations: () => <AdminIntegrations onGotoEpay={() => goto('payments/channels')} />, codes: () => <CodesAdmin />,
    models: () => <Models onAddChannel={onAddChannel} />, routing: () => <RoutingAdmin />, adjustments: () => <AdjustmentsAdmin />, generations: () => <GenerationsAdmin />,
    revenue: () => <RevenueAdmin />, profitability: () => <AdminProfitability onGotoPlans={() => goto('plans')} />, usage: () => <UsageStatsAdmin />, billing: () => <BillingAdmin />,
    search: () => <SearchProviders />, media: () => <MediaAdmin />, sandbox: () => <SandboxAdmin />, sites: () => <AdminSites />, skills: () => <PlatformSkills />, plugins: () => <PluginsAdmin />,
    brand: () => <AdminBrand onBrandUpdated={onBrandUpdated} />, storage: () => <AdminStorage />, cluster: () => <AdminCluster />, settings: () => <SettingsAdmin />, releases: () => <ReleasesAdmin />, status: () => <SystemAdmin />, audit: () => <AuditAdmin />,
  };

  return (
    <AdminNavContext.Provider value={nav}>
      <ConsoleShell
        title={tr('管理后台')}
        subtitle={brandName}
        groups={NAV_GROUPS}
        tab={loc.page}
        onTab={id => { if (id !== loc.page || loc.sub || Object.keys(loc.params).length) goto(id); }}
        onBack={leave}
        backLabel={backLabel}
        footer={
          <div className="flex flex-col gap-1">
            {onOpenSupportDesk ? (
              <button
                type="button"
                onClick={onOpenSupportDesk}
                className="w-full flex items-center gap-2.5 h-8.5 px-2.5 rounded-lg text-[13px] font-medium text-[var(--lx-link)] bg-[color-mix(in_srgb,var(--lx-link)_8%,transparent)] hover:bg-[color-mix(in_srgb,var(--lx-link)_14%,transparent)] transition-colors"
              >
                <Headphones size={15} className="shrink-0" />
                <span className="truncate flex-1 text-left">{tr('客服工作台')}</span>
              </button>
            ) : (
              <a
                href="/app/support-desk"
                target="_blank"
                rel="noopener noreferrer"
                className="w-full flex items-center gap-2.5 h-8.5 px-2.5 rounded-lg text-[13px] font-medium text-[var(--lx-link)] bg-[color-mix(in_srgb,var(--lx-link)_8%,transparent)] hover:bg-[color-mix(in_srgb,var(--lx-link)_14%,transparent)] transition-colors"
              >
                <Headphones size={15} className="shrink-0" />
                <span className="truncate flex-1">{tr('独立客服工作台')}</span>
                <ExternalLink size={12} className="shrink-0 opacity-70" />
              </a>
            )}
            <LanguageSelect scope="admin" className="w-full h-8 px-2 rounded-full text-[13px] bg-transparent text-[var(--lx-text-2)]" />
          </div>
        }
      >
        <Fragment key={visit}>{pages[loc.page]?.()}</Fragment>
      </ConsoleShell>
    </AdminNavContext.Provider>
  );
}
