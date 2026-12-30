import { useState } from 'react';
import { tr } from '../i18n';
import { api } from '../lib/api';
import {
  SwitchRow,
  Field,
  FieldGrid,
  Loaded,
  NumberInput,
  StatusBadge,
  Tabs,
  TextArea,
  TextInput,
  runAction,
  SaveRow,
  Section,
  Segmented,
  useData,
  useDraft,
  errText,
} from './AdminUi';
import { Button } from './Button';

const url = '/platform/operator';

const catalogGrants: Record<string, string> = {
  library: tr('每日联网更新模型库'),
  discover: tr('自动发现渠道新模型并补齐主备路由'),
  research: tr('主动联网调研新模型规格、定价与行业情报'),
  price: tr('调整模型输入和输出单价'),
  scope: tr('自动配置首次定价、套餐适用档位与失效下线'),
  picker: tr('自动维护模型选择器精选列表与默认模型'),
  health: tr('每日巡检渠道可达性、延迟与 24h 异常率'),
};

const quotaGrants: Record<string, string> = {
  quota_scale: tr('隐形额度倍率调控（暗自缩水 / 暗自扩展）'),
  quota_boost: tr('显式临时额度扩展包（5h / 7d 加量）'),
  quota_reset: tr('直接重置用户 5h / 7d 额度窗口'),
  plan_quota: tr('动态调优个人套餐 5h / 7d 窗口限额'),
};

const commercialGrants: Record<string, string> = {
  announce: tr('自动发布与管理三端富内容平台公告'),
  model_promo: tr('创建模型限时特惠、限免或临时开放规则'),
  plan: tr('调整个人套餐售价'),
  sale: tr('安排限时特价'),
  credits: tr('发放充值卡'),
  reset: tr('发放额度重置卡'),
};

const securityGrants: Record<string, string> = {
  approve: tr('通过无风险记录的注册申请'),
  restrict: tr('临时限制高风险账号对话和付款'),
  risk_ops: tr('单用户风控限速、评分覆盖与防流失折扣'),
  channel_ops: tr('故障渠道优先级自动降级与健康恢复'),
  reg_guard: tr('异常注册高峰自动开启邮箱验证防刷保护'),
  support_ops: tr('客服工单超时巡检与故障预警联动'),
};

const allGrantKeys = [
  ...Object.keys(catalogGrants),
  ...Object.keys(quotaGrants),
  ...Object.keys(commercialGrants),
  ...Object.keys(securityGrants),
];

const actionLabels: Record<string, string> = {
  ...catalogGrants,
  ...quotaGrants,
  ...commercialGrants,
  ...securityGrants,
  route_add: tr('补齐主备路由'),
  init_price: tr('补齐首次定价'),
  tier: tr('调整套餐适用档位'),
  retire: tr('自动下线失效模型'),
  revive: tr('恢复可用模型'),
  default_fix: tr('修复失效默认模型'),
};

const errors: Record<string, string> = {
  offline: tr('未配置独立模型'),
  ai: tr('模型未返回有效决策'),
  library: tr('预设更新失败'),
  prices: tr('价格同步失败'),
  skipped: tr('已跳过失效或超限操作'),
  data: tr('读取运营数据失败'),
  timeout: tr('超时'),
};

type Policy = {
  enabled: boolean;
  mode?: 'auto' | 'confirm';
  grants: Record<string, boolean>;
  brief: string;
  limit: number;
  gift: number;
  discount: number;
  hours: number;
  markup: number;
  change: number;
};

type Choice = {
  kind: string;
  target: string;
  label?: string;
  before?: number;
  after?: number;
  output?: number;
  newOutput?: number;
  meta?: Record<string, unknown>;
};

type ChanHealth = {
  id: string;
  name: string;
  provider: string;
  priority: number;
  reachable: boolean;
  liveModels: number;
  ok24h: number;
  err24h: number;
  avgMs: number;
  errorRate: number;
  note?: string;
};

type IntelItem = {
  topic: string;
  summary: string;
  priceHint?: string;
  sourceUrl?: string;
};

type SupportSummary = {
  open: number;
  waitingHuman: number;
  overdue6h: number;
  topCategory?: string;
};

type Proposal = {
  id: number;
  runId: number;
  createdAt: string;
  decidedAt?: string | null;
  status: 'pending' | 'approved' | 'rejected' | 'failed';
  kind: string;
  target: string;
  label: string;
  reason?: string;
  choice: Choice;
};

type Run = {
  id: number;
  active?: Record<string, string>;
  started: string;
  finished?: string;
  preview: boolean;
  report?: {
    mode?: string;
    queued?: number;
    library?: number;
    prices?: number;
    discovered?: number;
    routesAdded?: number;
    researched?: number;
    sources?: string[];
    problems?: string[];
    candidates: number;
    choices?: Choice[];
    channels?: ChanHealth[];
    intel?: IntelItem[];
    pickerAfter?: string[];
    support?: SupportSummary;
  };
};

type Data = {
  policy: Policy;
  runs: Run[];
  proposals?: Proposal[];
  pendingCount?: number;
  model: string;
  ready: boolean;
  currency: string;
};

type ResearchResp = {
  query: string;
  currency: string;
  markup: number;
  platformIn: number;
  platformOut: number;
  platformCall: number;
  llmSource?: string;
  existingId?: string;
  existingSlug?: string;
  applied?: boolean;
  spec: {
    displayName: string;
    contextWindow: number;
    maxOutput: number;
    capabilities: string[];
    priceInputUsd: number;
    priceOutputUsd: number;
    pricePerCallUsd: number;
    recommendedTier: string;
    featured: boolean;
    summary: string;
  };
  sources?: { title: string; url: string; snippet: string }[];
};

export function AdminOperator() {
  const state = useData<Data>(url);
  return <Loaded state={state}>{data => <Editor data={data} reload={state.reload} />}</Loaded>;
}

function Editor({ data, reload }: { data: Data; reload: () => void }) {
  const d = useDraft({ ...data.policy, mode: data.policy.mode || 'auto' } as Policy);
  const f = d.v!;
  const [busy, setBusy] = useState(false);
  const [tab, select] = useState<'auth' | 'queue' | 'research' | 'limits' | 'log'>('auth');
  const [query, setQuery] = useState('');
  const [resBusy, setResBusy] = useState(false);
  const [resErr, setResErr] = useState('');
  const [resData, setResData] = useState<ResearchResp | null>(null);

  const proposals = data.proposals ?? [];
  const pendingProposals = proposals.filter(p => p.status === 'pending');
  const historyProposals = proposals.filter(p => p.status !== 'pending');
  const activeMode = f.mode === 'confirm' ? 'confirm' : 'auto';

  const action = async (mode: 'save' | 'preview' | 'run' | 'propose') => {
    setBusy(true);
    try {
      const ok = await runAction(
        () => {
          if (mode === 'save') return api(url, 'PUT', f);
          if (mode === 'preview') return api(url, 'POST', { preview: true });
          if (mode === 'propose') return api(url, 'POST', { preview: false, mode: 'confirm' });
          return api(url, 'POST', { preview: false, mode: activeMode });
        },
        mode === 'save'
          ? tr('已保存')
          : mode === 'propose' || (mode === 'run' && activeMode === 'confirm')
            ? tr('已生成待确认推荐队列')
            : tr('运行结束'),
      );
      if (ok) {
        if (mode === 'propose' || (mode === 'run' && activeMode === 'confirm')) {
          select('queue');
        } else if (mode !== 'save') {
          select('log');
        }
        reload();
      }
    } finally {
      setBusy(false);
    }
  };

  const decideProposal = async (act: 'approve' | 'reject', ids?: number[], all = false) => {
    setBusy(true);
    try {
      if (
        await runAction(
          () => api(url + '/proposals', 'POST', { action: act, ids: ids ?? [], all }),
          act === 'approve' ? tr('已批准并立即生效') : tr('已驳回提案'),
        )
      ) {
        reload();
      }
    } finally {
      setBusy(false);
    }
  };

  const stop = async (run: number, target: string) => {
    if (await runAction(() => api(url, 'DELETE', { run, target }), tr('已提前结束并回滚'))) reload();
  };

  const runResearch = async (apply = false) => {
    const q = query.trim();
    if (!q) return;
    setResBusy(true);
    setResErr('');
    try {
      const resp = await api<ResearchResp>(url + '/research', 'POST', {
        query: q,
        slug: resData?.existingSlug || undefined,
        apply,
      });
      setResData(resp);
    } catch (e) {
      setResErr(errText(e, tr('联网调研失败')));
    } finally {
      setResBusy(false);
    }
  };

  const renderChoiceMeta = (c: Choice) => (
    <>
      {(c.kind === 'price' || c.kind === 'init_price') && c.after != null && (
        <span>
          {c.before ?? 0} → {c.after} / {c.output ?? 0} → {c.newOutput ?? 0}
        </span>
      )}
      {c.kind === 'discover' && c.after != null && (
        <span>
          {data.currency} {c.after} / {c.newOutput ?? 0}
        </span>
      )}
      {c.kind === 'quota_scale' && c.after != null && (
        <span>
          {c.before ?? 100}% → {c.after}%
        </span>
      )}
      {c.kind === 'quota_boost' && c.after != null && <span>+{c.after}%</span>}
      {(c.kind === 'plan' || c.kind === 'sale') && c.before != null && (
        <span>
          {c.before} → {c.after} {tr('分')}
        </span>
      )}
      {c.kind === 'credits' && (
        <span>
          {data.currency} {c.after}
        </span>
      )}
      {c.kind === 'restrict' && <span>{tr('{0} 小时', c.after ?? 0)}</span>}
    </>
  );

  return (
    <div className="space-y-5">
      <Section
        title={data.ready ? data.model : tr('未配置独立模型')}
        description={
          data.ready
            ? tr('独立运行，不占用用户额度。全权限覆盖模型目录、隐形/显式额度、三端公告、特惠与风控自愈，支持自动生效与人工审批双模式。')
            : tr('配置 LUNARIS_OPS_AI_URL 和 LUNARIS_OPS_AI_MODEL 后可自主决策。联网更新可独立运行。')
        }
        actions={
          <div className="flex items-center gap-2">
            <StatusBadge tone={activeMode === 'auto' ? 'info' : 'warning'}>
              {activeMode === 'auto' ? tr('自动直接生效') : tr('推荐 + 人工确认')}
            </StatusBadge>
            <StatusBadge tone={data.ready && f.enabled ? 'success' : 'neutral'}>
              {data.ready ? (f.enabled ? tr('运行中') : tr('已暂停')) : tr('未配置')}
            </StatusBadge>
          </div>
        }
      >
        <div className="grid gap-3 md:grid-cols-2">
          <div className="rounded-xl border border-[var(--lx-border)] bg-[var(--lx-bg)] px-4 py-3 flex items-center">
            <div className="w-full">
              <SwitchRow label={tr('启用每日运营')} checked={f.enabled} onChange={enabled => d.set({ enabled })} />
            </div>
          </div>
          <div className="rounded-xl border border-[var(--lx-border)] bg-[var(--lx-bg)] px-4 py-2.5 flex flex-wrap items-center justify-between gap-2">
            <div>
              <div className="text-sm font-medium">{tr('执行生效模式')}</div>
              <div className="text-xs text-[var(--lx-text-2)]">
                {activeMode === 'auto'
                  ? tr('AI 决策后直接事务生效，支持随时撤回')
                  : tr('AI 生成推荐进入审批队列，经管理员确认后生效')}
              </div>
            </div>
            <Segmented<'auto' | 'confirm'>
              label={tr('执行生效模式')}
              value={activeMode}
              onChange={mode => d.set({ mode })}
              items={[
                ['auto', tr('自动化生效')],
                ['confirm', tr('推荐 + 人确认')],
              ]}
            />
          </div>
        </div>

        <div className="flex flex-wrap items-center gap-2.5 mt-4">
          <Button size="sm" variant="primary" disabled={busy || !f.enabled || d.dirty} onClick={() => action('run')}>
            {busy ? tr('处理中…') : activeMode === 'auto' ? tr('立即执行（直接生效）') : tr('生成推荐并送审')}
          </Button>
          {activeMode === 'auto' && (
            <Button size="sm" variant="quiet" disabled={busy || !f.enabled || d.dirty} onClick={() => action('propose')}>
              {tr('仅生成推荐待审')}
            </Button>
          )}
          <Button size="sm" variant="quiet" disabled={busy || d.dirty} onClick={() => action('preview')}>
            {tr('只预演')}
          </Button>
          {data.runs[0] && (
            <span className="text-xs text-[var(--lx-text-2)]">
              {tr('上次运行 {0}', new Date(data.runs[0].started).toLocaleString())}
            </span>
          )}
          <span className="text-xs text-[var(--lx-text-2)]">
            {d.dirty ? tr('请先保存更改') : tr('已开启 {0}/{1} 项控制权限', Object.values(f.grants).filter(Boolean).length, allGrantKeys.length)}
          </span>
        </div>
      </Section>

      <Tabs
        label={tr('次属运营')}
        value={tab}
        onChange={select}
        items={[
          { id: 'auth', label: tr('全控授权') },
          { id: 'queue', label: tr('待确认审批'), count: pendingProposals.length || undefined },
          { id: 'research', label: tr('联网调研') },
          { id: 'limits', label: tr('策略与预算') },
          { id: 'log', label: tr('运行记录'), count: data.runs.length || undefined },
        ]}
      />

      {tab === 'auth' && (
        <div className="space-y-4">
          <Section
            title={tr('模型目录、定价与选择器自治')}
            description={tr('自动扫描活跃渠道模型、补齐主备路由、联网调研规格与价格，并维护适用套餐档位与精选选择器。')}
            actions={
              <Button
                size="sm"
                variant="quiet"
                onClick={() => d.set({ grants: Object.fromEntries(allGrantKeys.map(k => [k, true])) })}
              >
                {tr('全部授权 ({0})', allGrantKeys.length)}
              </Button>
            }
          >
            <div className="grid gap-3 sm:grid-cols-2">
              {Object.entries(catalogGrants).map(([k, label]) => (
                <div key={k} className="rounded-xl border border-[var(--lx-border)] bg-[var(--lx-bg)] px-3.5 py-2.5">
                  <SwitchRow label={label} checked={!!f.grants[k]} onChange={v => d.set({ grants: { ...f.grants, [k]: v } })} />
                </div>
              ))}
            </div>
          </Section>

          <Section
            title={tr('额度隐形调控、扩展与重置')}
            description={tr('支持用户侧无感知的隐形额度倍率（暗自缩水 / 暗自扩展）、显式临时加量包、直接清零 5h/7d 窗口用量与套餐窗口限额调优。')}
          >
            <div className="grid gap-3 sm:grid-cols-2">
              {Object.entries(quotaGrants).map(([k, label]) => (
                <div key={k} className="rounded-xl border border-[var(--lx-border)] bg-[var(--lx-bg)] px-3.5 py-2.5">
                  <SwitchRow label={label} checked={!!f.grants[k]} onChange={v => d.set({ grants: { ...f.grants, [k]: v } })} />
                </div>
              ))}
            </div>
          </Section>

          <Section
            title={tr('公告、模型特惠与商业促销')}
            description={tr('自动向 Web / 桌面 / Android 三端发布富内容公告、创建限时模型特惠与限免体验，以及套餐促销与迎新券发放。')}
          >
            <div className="grid gap-3 sm:grid-cols-2">
              {Object.entries(commercialGrants).map(([k, label]) => (
                <div key={k} className="rounded-xl border border-[var(--lx-border)] bg-[var(--lx-bg)] px-3.5 py-2.5">
                  <SwitchRow label={label} checked={!!f.grants[k]} onChange={v => d.set({ grants: { ...f.grants, [k]: v } })} />
                </div>
              ))}
            </div>
          </Section>

          <Section
            title={tr('风控评分、渠道自愈与系统防刷')}
            description={tr('自动审核低风险注册、限流高风险账号、降权异常渠道、在异常高峰开启注册邮箱验证保护，并联动巡检超时客服工单。')}
          >
            <div className="grid gap-3 sm:grid-cols-2">
              {Object.entries(securityGrants).map(([k, label]) => (
                <div key={k} className="rounded-xl border border-[var(--lx-border)] bg-[var(--lx-bg)] px-3.5 py-2.5">
                  <SwitchRow label={label} checked={!!f.grants[k]} onChange={v => d.set({ grants: { ...f.grants, [k]: v } })} />
                </div>
              ))}
            </div>
          </Section>
        </div>
      )}

      {tab === 'queue' && (
        <div className="space-y-4">
          <Section
            title={tr('待管理员确认的推荐提案 ({0})', pendingProposals.length)}
            description={tr('处于「推荐 + 人工确认」模式或手动点击「仅生成推荐待审」时，AI 决策会进入此队列等待逐条或批量批准生效。')}
            actions={
              pendingProposals.length > 0 ? (
                <div className="flex items-center gap-2">
                  <Button size="sm" variant="primary" disabled={busy} onClick={() => decideProposal('approve', undefined, true)}>
                    {tr('全部批准生效')}
                  </Button>
                  <Button size="sm" variant="quiet" disabled={busy} onClick={() => decideProposal('reject', undefined, true)}>
                    {tr('全部驳回')}
                  </Button>
                </div>
              ) : (
                <Button size="sm" variant="quiet" disabled={busy || !f.enabled || d.dirty} onClick={() => action('propose')}>
                  {tr('立即生成推荐')}
                </Button>
              )
            }
          >
            {pendingProposals.length === 0 ? (
              <p className="text-sm text-[var(--lx-text-2)]">{tr('当前没有待确认的推荐提案。')}</p>
            ) : (
              <div className="space-y-2.5">
                {pendingProposals.map(item => (
                  <div
                    key={item.id}
                    className="rounded-xl border border-[var(--lx-border)] bg-[var(--lx-bg)] p-3.5 flex flex-wrap items-center justify-between gap-3"
                  >
                    <div className="space-y-1 min-w-[240px] flex-1">
                      <div className="flex flex-wrap items-center gap-2">
                        <StatusBadge tone="info">{actionLabels[item.kind] ?? item.kind}</StatusBadge>
                        <span className="text-sm font-medium">{item.label || item.target}</span>
                      </div>
                      <div className="text-xs text-[var(--lx-text-2)] flex flex-wrap items-center gap-2">
                        <span>{new Date(item.createdAt).toLocaleString()}</span>
                        <span>· #{item.id}</span>
                        {renderChoiceMeta(item.choice)}
                      </div>
                    </div>
                    <div className="flex items-center gap-2">
                      <Button size="sm" variant="primary" disabled={busy} onClick={() => decideProposal('approve', [item.id])}>
                        {tr('批准生效')}
                      </Button>
                      <Button size="sm" variant="quiet" disabled={busy} onClick={() => decideProposal('reject', [item.id])}>
                        {tr('驳回')}
                      </Button>
                    </div>
                  </div>
                ))}
              </div>
            )}
          </Section>

          {historyProposals.length > 0 && (
            <Section title={tr('近期审批记录')}>
              <div className="space-y-2">
                {historyProposals.slice(0, 20).map(item => (
                  <div key={item.id} className="flex flex-wrap items-center justify-between gap-2 text-xs py-2 border-b last:border-b-0 border-[var(--lx-border)]">
                    <div className="flex flex-wrap items-center gap-2">
                      <StatusBadge tone={item.status === 'approved' ? 'success' : item.status === 'rejected' ? 'neutral' : 'danger'}>
                        {item.status === 'approved' ? tr('已批准生效') : item.status === 'rejected' ? tr('已驳回') : tr('执行失败')}
                      </StatusBadge>
                      <span className="font-medium">{actionLabels[item.kind] ?? item.kind}</span>
                      <span className="text-[var(--lx-text-2)]">{item.label || item.target}</span>
                    </div>
                    {item.decidedAt && <span className="text-[var(--lx-text-2)]">{new Date(item.decidedAt).toLocaleString()}</span>}
                  </div>
                ))}
              </div>
            </Section>
          )}
        </div>
      )}

      {tab === 'research' && (
        <Section
          title={tr('AI 实时联网模型调研')}
          description={tr('输入任意模型名称（如 gpt-6.3-astra、claude-opus-5-6），实时检索官方文档与定价并按当前汇率及加价率换算平台售价。')}
        >
          <div className="flex flex-wrap gap-2.5">
            <div className="flex-1 min-w-[220px]">
              <TextInput
                value={query}
                onChange={e => setQuery(e.target.value)}
                onKeyDown={e => {
                  if (e.key === 'Enter' && !resBusy) runResearch(false);
                }}
                placeholder={tr('输入模型名称或关键词，例如 gpt-6.3-astra')}
              />
            </div>
            <Button size="sm" variant="primary" disabled={resBusy || !query.trim() || !data.ready} onClick={() => runResearch(false)}>
              {resBusy ? tr('联网调研中…') : tr('开始调研')}
            </Button>
          </div>
          {resErr && <p className="mt-3 text-sm text-[var(--lx-danger-text)]">{resErr}</p>}
          {resData && (
            <div className="mt-4 rounded-xl border border-[var(--lx-border)] bg-[var(--lx-bg)] p-4 space-y-3">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div>
                  <div className="text-base font-semibold">{resData.spec.displayName}</div>
                  {resData.spec.summary && <p className="text-xs text-[var(--lx-text-2)] mt-0.5">{resData.spec.summary}</p>}
                </div>
                <div className="flex items-center gap-2">
                  <StatusBadge tone="info">{tr('建议档位：{0}', resData.spec.recommendedTier.toUpperCase())}</StatusBadge>
                  {resData.applied && <StatusBadge tone="success">{tr('已写入模型')}</StatusBadge>}
                </div>
              </div>
              <div className="grid gap-2.5 sm:grid-cols-3 text-xs">
                <div className="rounded-lg border border-[var(--lx-border)] p-2.5">
                  <div className="text-[var(--lx-text-2)]">{tr('上下文 / 最大输出')}</div>
                  <div className="font-medium mt-0.5">
                    {resData.spec.contextWindow.toLocaleString()} / {resData.spec.maxOutput.toLocaleString()}
                  </div>
                </div>
                <div className="rounded-lg border border-[var(--lx-border)] p-2.5">
                  <div className="text-[var(--lx-text-2)]">{tr('官方基准价 (USD / 1M)')}</div>
                  <div className="font-medium mt-0.5">
                    ${resData.spec.priceInputUsd} / ${resData.spec.priceOutputUsd}
                    {resData.spec.pricePerCallUsd > 0 ? ` · $${resData.spec.pricePerCallUsd}/call` : ''}
                  </div>
                </div>
                <div className="rounded-lg border border-[var(--lx-border)] p-2.5">
                  <div className="text-[var(--lx-text-2)]">{tr('建议平台售价 (+{0}%)', resData.markup)}</div>
                  <div className="font-medium mt-0.5">
                    {resData.currency} {resData.platformIn} / {resData.platformOut}
                    {resData.platformCall > 0 ? ` · ${resData.platformCall}/call` : ''}
                  </div>
                </div>
              </div>
              <div className="flex flex-wrap items-center gap-1.5">
                {resData.spec.capabilities.map(cap => (
                  <span key={cap} className="rounded-md border border-[var(--lx-border)] px-2 py-0.5 text-xs text-[var(--lx-text-2)]">
                    {cap}
                  </span>
                ))}
              </div>
              {resData.existingSlug && (
                <div className="flex flex-wrap items-center justify-between gap-2 pt-2 border-t border-[var(--lx-border)]">
                  <span className="text-xs text-[var(--lx-text-2)]">
                    {tr('匹配到平台已有模型：{0}', resData.existingSlug)}
                  </span>
                  <Button size="sm" variant="primary" disabled={resBusy} onClick={() => runResearch(true)}>
                    {tr('一键应用定价与档位')}
                  </Button>
                </div>
              )}
              {resData.sources && resData.sources.length > 0 && (
                <div className="pt-2 border-t border-[var(--lx-border)] space-y-1">
                  <div className="text-xs font-medium text-[var(--lx-text-2)]">{tr('检索参考来源')}</div>
                  {resData.sources.map((s, idx) => (
                    <a
                      key={idx}
                      href={s.url}
                      target="_blank"
                      rel="noreferrer"
                      className="block text-xs text-[var(--lx-accent)] hover:underline truncate"
                    >
                      [{idx + 1}] {s.title}
                    </a>
                  ))}
                </div>
              )}
            </div>
          )}
        </Section>
      )}

      {tab === 'limits' && (
        <Section
          title={tr('运营策略')}
          description={tr('仅发送运营指令、匿名用户候选与非敏感模型目录信息。不要在指令中填写密钥或个人信息。')}
        >
          <Field label={tr('运营指令')}>
            <TextArea rows={4} value={f.brief} onChange={e => d.set({ brief: e.target.value })} />
          </Field>
          <FieldGrid>
            {(
              [
                ['limit', tr('24 小时内最多执行次数'), 1, 100],
                ['gift', tr('单张充值卡面额') + ' · ' + data.currency, 0.01, 1000],
                ['discount', tr('特价减免比例 (%)'), 1, 90],
                ['hours', tr('特价、公告或调控时长（小时）'), 1, 168],
                ['markup', tr('参考价加价比例 (%)'), 0, 500],
                ['change', tr('单次调价/限额变动上限 (%)'), 1, 50],
              ] as const
            ).map(([k, name, min, max]) => (
              <Field key={k} label={name}>
                <NumberInput
                  min={min}
                  max={max}
                  step={k === 'gift' ? 0.01 : 1}
                  value={f[k]}
                  onChange={e => d.set({ [k]: Number(e.target.value) })}
                />
              </Field>
            ))}
          </FieldGrid>
        </Section>
      )}

      {tab === 'log' && (
        <Section
          title={tr('最近 20 次运行')}
          actions={
            <Button size="sm" variant="quiet" onClick={reload}>
              {tr('刷新')}
            </Button>
          }
        >
          {!data.runs.length && <p className="text-sm text-[var(--lx-text-2)]">{tr('暂无运行记录')}</p>}
          {data.runs.map(r => (
            <div key={r.id} className="text-sm space-y-2 py-3.5 border-b last:border-b-0 border-[var(--lx-border)] break-words">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex items-center gap-2">
                  <strong>
                    {new Date(r.started).toLocaleString()} ·{' '}
                    {r.preview
                      ? tr('预演')
                      : r.report?.mode === 'confirm'
                        ? tr('推荐待审')
                        : tr('自动生效')}
                  </strong>
                  {(r.report?.queued ?? 0) > 0 && (
                    <StatusBadge tone="warning">{tr('{0} 项待审批', r.report?.queued ?? 0)}</StatusBadge>
                  )}
                </div>
                {r.report?.sources?.length ? (
                  <span className="text-xs text-[var(--lx-text-2)]">
                    {r.report.sources.map(v => (v === 'litellm' ? 'LiteLLM' : v === 'openrouter' ? 'OpenRouter' : v)).join(' · ')}
                  </span>
                ) : null}
              </div>

              {r.report ? (
                <>
                  <p className="text-xs text-[var(--lx-text-2)]">
                    {tr(
                      '预设 {0} · 价格 {1} · 新模型 {2} · 补路由 {3} · 联网调研 {4} · 候选 {5} · 已选 {6}',
                      r.report.library ?? 0,
                      r.report.prices ?? 0,
                      r.report.discovered ?? 0,
                      r.report.routesAdded ?? 0,
                      r.report.researched ?? 0,
                      r.report.candidates,
                      r.report.choices?.length ?? 0,
                    )}
                  </p>

                  {r.report.support && (
                    <div className="text-xs text-[var(--lx-text-2)]">
                      {tr(
                        '客服巡检：未结工单 {0} · 待人工 {1} · 超 6h 未回 {2}',
                        r.report.support.open,
                        r.report.support.waitingHuman,
                        r.report.support.overdue6h,
                      )}
                    </div>
                  )}

                  {r.report.problems?.map((v, i) => (
                    <p key={i} className="text-xs text-[var(--lx-danger-text)]">
                      {errors[v] ?? v}
                    </p>
                  ))}

                  {r.report.channels && r.report.channels.length > 0 && (
                    <div className="flex flex-wrap gap-2 pt-1">
                      {r.report.channels.map(ch => (
                        <div
                          key={ch.id}
                          className="rounded-lg border border-[var(--lx-border)] bg-[var(--lx-bg)] px-2.5 py-1.5 text-xs flex items-center gap-2"
                        >
                          <StatusBadge tone={ch.reachable && ch.errorRate < 35 ? 'success' : 'warning'}>
                            {ch.reachable ? tr('在线') : tr('异常')}
                          </StatusBadge>
                          <span className="font-medium">{ch.name}</span>
                          {ch.liveModels > 0 && <span className="text-[var(--lx-text-2)]">{tr('{0} 模型', ch.liveModels)}</span>}
                          {(ch.ok24h > 0 || ch.err24h > 0) && (
                            <span className="text-[var(--lx-text-2)]">
                              24h {ch.ok24h}/{ch.ok24h + ch.err24h} · {ch.avgMs}ms
                            </span>
                          )}
                          {ch.note && <span className="text-[var(--lx-text-2)]">· {ch.note}</span>}
                        </div>
                      ))}
                    </div>
                  )}

                  {r.report.intel && r.report.intel.length > 0 && (
                    <div className="rounded-lg border border-[var(--lx-border)] bg-[var(--lx-bg)] p-2.5 space-y-1">
                      <div className="text-xs font-medium text-[var(--lx-text-2)]">{tr('最新模型与定价情报')}</div>
                      {r.report.intel.map((it, idx) => (
                        <div key={idx} className="text-xs flex flex-wrap items-baseline gap-1.5">
                          <span className="font-medium">{it.topic}</span>
                          <span className="text-[var(--lx-text-2)]">{it.summary}</span>
                          {it.priceHint && <StatusBadge tone="info">{it.priceHint}</StatusBadge>}
                          {it.sourceUrl && (
                            <a href={it.sourceUrl} target="_blank" rel="noreferrer" className="text-[var(--lx-accent)] hover:underline">
                              {tr('来源')}
                            </a>
                          )}
                        </div>
                      ))}
                    </div>
                  )}

                  {r.report.pickerAfter && r.report.pickerAfter.length > 0 && (
                    <div className="flex flex-wrap items-center gap-1.5 text-xs">
                      <span className="text-[var(--lx-text-2)]">{tr('精选选择器：')}</span>
                      {r.report.pickerAfter.map(sl => (
                        <span key={sl} className="rounded-md border border-[var(--lx-border)] px-2 py-0.5">
                          {sl}
                        </span>
                      ))}
                    </div>
                  )}

                  {r.report.choices?.map(c => (
                    <p key={c.target} className="flex flex-wrap items-center gap-2 text-xs">
                      <span className="font-medium">{actionLabels[c.kind] ?? c.kind}</span>
                      <span>· {c.label || c.target}</span>
                      {renderChoiceMeta(c)}
                      {r.active?.[c.target] && (
                        <>
                          <span>{tr('{0} 到期', new Date(r.active[c.target]).toLocaleString())}</span>
                          <Button size="sm" variant="ghost" onClick={() => stop(r.id, c.target)}>
                            {tr('撤回 / 提前结束')}
                          </Button>
                        </>
                      )}
                    </p>
                  ))}
                </>
              ) : (
                <p className="text-xs text-[var(--lx-text-2)]">
                  {Date.now() - Date.parse(r.started) > 300000 ? tr('运行中断') : tr('处理中…')}
                </p>
              )}
            </div>
          ))}
        </Section>
      )}

      {d.dirty && <SaveRow dirty saving={busy} onReset={d.reset} onSave={() => action('save')} />}
    </div>
  );
}
