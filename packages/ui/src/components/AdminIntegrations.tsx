// 管理后台 → 外部店铺：发卡网、Stripe、Lemon Squeezy、Paddle、码支付等在别处收款后，通过回调通知本站自动发货。
import { tr } from '../i18n';
import { useState } from 'react';
import { FlaskConical, Pencil, Plus, Power, ScrollText, Trash2 } from 'lucide-react';
import { api } from '../lib/api';
import { useSubPage } from '../lib/adminNav';
import { currencySymbol } from '../lib/money';
import {
  Banner, CheckRow, confirmAction, Copyable, DataTable, errText, Field, FieldGrid, FormSection, KeyValue, Loaded, MiniTable, NumberInput, PageActions, RowMenu, runAction, Section, Select, Sheet, SheetSection, StatusBadge, Tabs, TextInput, useData, When, type Column,
} from './AdminUi';
import { CheckResult, ExtOrders, LemonNotice, type CheckResp } from './AdminExtOrders';
import { Button } from './Button';
import { IconButton } from './ui';

type AdapterSpec = { kind: string; category: 'card_platform' | 'payment_aggregator'; name: string; shortDesc: string; status: 'built_in' | 'webhook_ready'; signMethod: string; webhookPath: string; fields: string[]; sampleJson: string };
type SKU = { sku: string; label: string; kind: 'plan' | 'credits' | 'reset'; planId: string; planDays: number; amount: number; paidAmount: number; productId?: string; currency?: string; price?: string; allowDiscount?: boolean };
type Integration = {
  id: string; kind: string; category: AdapterSpec['category']; name: string; enabled: boolean; endpointUrl: string; merchantId: string; hasSecret: boolean; hasWebhookSecret: boolean; fulfillMode: 'issue_code' | 'credit_user';
  config: Record<string, unknown>; skuMap: SKU[]; problems?: string[]; webhookUrl: string; lastEventAt?: string | null; lastStatus?: string; createdAt: string;
};
type EventRow = { id: number; externalOrderId: string; eventType: string; status: string; verified: boolean; result: string; createdAt: string };
type Resp = { data: Integration[]; adapters: AdapterSpec[]; baseUrl: string };
type Plan = { id: string; name: string; audience?: string };

/** 接口只给中文名称和说明，这里按 kind 提供可翻译的文案；没有收录的原样显示 */
const KINDS: Record<string, readonly [string, string]> = {
  card_dujiaoka: [tr('独角数卡'), tr('开源发卡网。付款后自动发兑换码，或直接给用户充值。')],
  card_acg: [tr('异次元发卡'), tr('按商品对应关系，付款后自动发兑换码或充值。')],
  card_generic: [tr('其他发卡网或自建商店'), tr('能发送 HTTP 回调的发卡平台都可以接。')],
  epay: [tr('易支付'), tr('支付宝、微信收款。在“订单与支付”里设置，不用在这里接。')],
  codepay: [tr('码支付、V 免签'), tr('用个人收款码收款，付款后回调本站。')],
  stripe: ['Stripe', tr('海外信用卡收款和订阅。')],
  lemonsqueezy: ['Lemon Squeezy', tr('海外收款，由对方代缴税。')],
  paddle: ['Paddle', tr('海外收款，由对方代缴税。')],
  custom_webhook: [tr('自己的收款系统'), tr('按本站的签名格式发送回调就能接。')],
};
const kindName = (kind: string, adapters: AdapterSpec[]) => KINDS[kind]?.[0] ?? adapters.find(a => a.kind === kind)?.name ?? kind;

export function AdminIntegrations({ onGotoEpay }: { onGotoEpay?: () => void }) {
  const state = useData<Resp>('/platform/integrations');
  const plans = useData<{ data: Plan[] }>('/platform/plans');
  const [sub, setSub] = useSubPage(['stores', 'orders'] as const);
  const [choose, setChoose] = useState(false);
  const [edit, setEdit] = useState<{ spec: AdapterSpec; row?: Integration } | null>(null);
  const [secret, setSecret] = useState('');
  const [test, setTest] = useState<{ name: string; res: CheckResp } | null>(null);
  const [logOf, setLogOf] = useState<Integration | null>(null);
  const { data, err, loading, reload } = state;
  const adapters = data?.adapters ?? [];
  const openEdit = (row: Integration) => { const spec = adapters.find(a => a.kind === row.kind); if (spec) setEdit({ spec, row }); };

  const runTest = (row: Integration) => runAction(async () => { const res = await api<CheckResp>(`/platform/integrations/${row.id}/test`, 'POST'); setTest({ name: row.name, res }); reload(); });
  async function toggle(row: Integration) {
    if (row.enabled && !(await confirmAction({ action: tr('停用'), target: row.name, effects: [tr('对方发来的付款通知不再处理，用户付了款也不会自动发货。')] }))) return;
    if (await runAction(() => api(`/platform/integrations/${row.id}`, 'PATCH', { enabled: !row.enabled }), row.enabled ? tr('已停用') : tr('已启用'))) reload();
  }
  async function remove(row: Integration) {
    if (!(await confirmAction({ action: tr('删除'), target: row.name, effects: [tr('对方发来的付款通知不再处理，用户付了款也不会自动发货。'), tr('通知记录会一起删除，不能恢复。')] }))) return;
    if (await runAction(() => api(`/platform/integrations/${row.id}`, 'DELETE'), tr('已删除'))) reload();
  }
  const columns: Column<Integration>[] = [
    { key: 'name', header: tr('名称'), mobile: 'title', cell: r => <>{r.name}<div className="text-xs font-normal text-[var(--lx-text-2)]">{kindName(r.kind, adapters)}</div>{(r.problems ?? []).map(p => <div key={p} className="text-xs font-normal text-[var(--lx-warning)] max-w-[320px] whitespace-normal">{p}</div>)}</> },
    { key: 'mode', header: tr('付款后'), cell: r => (r.fulfillMode === 'issue_code' ? tr('发兑换码') : tr('按邮箱充值')) },
    { key: 'sku', header: tr('商品'), align: 'right', cell: r => (r.skuMap.length ? tr('{0} 个', r.skuMap.length) : <span className="text-[var(--lx-warning)]">{tr('没有设置')}</span>) },
    { key: 'last', header: tr('最近通知'), hideBelow: 'lg', cell: r => (r.lastEventAt ? <When at={r.lastEventAt} /> : tr('还没收到')) },
    { key: 'status', header: tr('状态'), mobile: 'badge', cell: r => <StatusBadge tone={r.enabled ? 'success' : 'neutral'}>{r.enabled ? tr('已启用') : tr('已停用')}</StatusBadge> },
  ];
  return (
    <>
      <Tabs label={tr('外部店铺')} value={sub} onChange={setSub} items={[{ id: 'stores', label: tr('店铺') }, { id: 'orders', label: tr('外部订单') }]} />
      {sub === 'orders' && <ExtOrders integrations={data?.data ?? []} />}
      {sub === 'stores' && <>
      <PageActions><Button size="sm" variant="primary" disabled={!data} onClick={() => setChoose(true)}><Plus size={15} />{tr('接入店铺')}</Button></PageActions>
      {secret && <Banner tone="warning" title={tr('回调签名密钥（只显示这一次）：')} onClose={() => setSecret('')}><Copyable text={secret} /><span className="block">{tr('填到对方后台的回调设置里。丢了可以在编辑里换一个。')}</span></Banner>}
      {data?.data.some(r => r.kind === 'lemonsqueezy') && <LemonNotice />}
      <Section flush>
        <DataTable label={tr('外部店铺')} columns={columns} rows={data?.data} rowKey={r => r.id} loading={loading} error={err} onRetry={reload} onRowClick={openEdit}
          empty={{ title: tr('还没有接入外部店铺'), hint: tr('在发卡网、Stripe 等平台收款时，可以让它们通知本站自动发货。'), action: <Button size="sm" onClick={() => setChoose(true)}>{tr('接入店铺')}</Button> }}
          footer={tr('每条通知都会核对签名，同一个订单只发一次货。收到的钱会算进收入。')}
          rowActions={r => <RowMenu items={[
            { label: tr('编辑'), icon: <Pencil size={15} />, onClick: () => openEdit(r) }, { label: tr('检查配置'), icon: <FlaskConical size={15} />, onClick: () => void runTest(r) }, { label: tr('通知记录'), icon: <ScrollText size={15} />, onClick: () => setLogOf(r) },
            { label: r.enabled ? tr('停用') : tr('启用'), icon: <Power size={15} />, onClick: () => void toggle(r) }, { label: tr('删除'), icon: <Trash2 size={15} />, danger: true, onClick: () => void remove(r) },
          ]} />} />
      </Section>
      </>}
      {choose && <Sheet title={tr('接入哪个平台')} onClose={() => setChoose(false)}>
        {([['card_platform', tr('发卡网')], ['payment_aggregator', tr('支付平台')]] as const).map(([cat, title]) => <SheetSection key={cat} title={title}><ul className="-mx-3">{adapters.filter(a => a.category === cat).map(a => {
          const builtIn = a.status === 'built_in';
          return <li key={a.kind}><button type="button" disabled={builtIn && !onGotoEpay} onClick={() => { setChoose(false); if (builtIn) onGotoEpay?.(); else setEdit({ spec: a }); }} className="w-full text-left px-3 py-2.5 rounded-lg hover:bg-[var(--lx-hover)] transition-colors duration-150"><span className="block text-sm font-medium">{kindName(a.kind, adapters)}</span><span className="block text-xs text-[var(--lx-text-2)] mt-0.5">{KINDS[a.kind]?.[1] ?? a.shortDesc}</span></button></li>;
        })}</ul></SheetSection>)}
      </Sheet>}
      {edit && <Editor {...edit} title={edit.row?.name ?? tr('接入 {0}', kindName(edit.spec.kind, adapters))} plans={(plans.data?.data ?? []).filter(p => p.audience !== 'team')} onClose={() => setEdit(null)} onSaved={s => { setEdit(null); if (s) setSecret(s); reload(); }} />}
      {logOf && <Events row={logOf} onClose={() => setLogOf(null)} />}
      {test && <CheckResult name={test.name} res={test.res} onClose={() => setTest(null)} />}
    </>
  );
}

const newSku = (plans: Plan[], currency: string): SKU => ({ sku: '', label: '', kind: 'plan', planId: plans[0]?.id ?? '', planDays: 30, amount: 10, paidAmount: 0, productId: '', currency, price: '', allowDiscount: false });

function Editor({ spec, row, title, plans, onClose, onSaved }: { spec: AdapterSpec; row?: Integration; title: string; plans: Plan[]; onClose: () => void; onSaved: (secret?: string) => void }) {
  const [base] = useState(() => ({ name: row?.name ?? KINDS[spec.kind]?.[0] ?? spec.name, enabled: row?.enabled ?? true, endpointUrl: row?.endpointUrl ?? '', merchantId: row?.merchantId ?? '', secret: '', webhookSecret: '', fulfillMode: row?.fulfillMode ?? (spec.category === 'card_platform' ? 'issue_code' : 'credit_user') as Integration['fulfillMode'], skuMap: row?.skuMap ?? [] as SKU[], config: (row?.config ?? {}) as Record<string, unknown> }));
  const direct = ['stripe', 'lemonsqueezy', 'paddle', 'codepay'].includes(spec.kind); // 由网关直接回调：必须核对商品、价格和币种
  const byApi = direct && spec.kind !== 'codepay';
  const [f, setF] = useState(base);
  const [err, setErr] = useState('');
  const [busy, setBusy] = useState(false);
  const set = (p: Partial<typeof base>) => setF(x => ({ ...x, ...p }));
  const setSku = (i: number, p: Partial<SKU>) => set({ skuMap: f.skuMap.map((s, j) => (j === i ? { ...s, ...p } : s)) });
  async function save() {
    setBusy(true); setErr('');
    const body: Record<string, unknown> = { kind: spec.kind, name: f.name.trim(), enabled: f.enabled, endpointUrl: f.endpointUrl.trim(), merchantId: f.merchantId.trim(), fulfillMode: f.fulfillMode, config: f.config, skuMap: f.skuMap };
    if (f.secret.trim()) body.secret = f.secret.trim();
    if (f.webhookSecret.trim()) body.webhookSecret = f.webhookSecret.trim();
    try {
      if (row) { await api(`/platform/integrations/${row.id}`, 'PATCH', body); onSaved(); } else onSaved((await api<{ generatedWebhookSecret?: string }>('/platform/integrations', 'POST', body)).generatedWebhookSecret);
    } catch (e) { setErr(errText(e, tr('保存失败'))); } finally { setBusy(false); }
  }
  return (
    <Sheet title={title} subtitle={KINDS[spec.kind]?.[1] ?? spec.shortDesc} size="xl" onClose={onClose} dirty={!busy && JSON.stringify(f) !== JSON.stringify(base)} onSubmit={() => void save()}
      footer={<>{err && <span role="alert" className="flex-1 text-sm text-[var(--lx-danger-text)]">{err}</span>}<Button variant="ghost" onClick={onClose}>{tr('取消')}</Button><Button type="submit" variant="primary" disabled={busy}>{busy ? tr('正在保存…') : tr('保存')}</Button></>}>
      {spec.kind === 'lemonsqueezy' && <LemonNotice />}
      {!!row?.problems?.length && <Banner tone="warning" title={tr('有配置问题需要修改')}><ul className="list-disc pl-4">{row.problems.map(p => <li key={p}>{p}</li>)}</ul></Banner>}
      <div>
        <FormSection title={tr('基本设置')}>
          <Field label={tr('名称')} required><TextInput value={f.name} onChange={e => set({ name: e.target.value })} required maxLength={80} /></Field>
          <Field label={tr('付款后')} help={f.fulfillMode === 'issue_code' ? tr('把兑换码返回给对方平台，由它交给买家。') : tr('按买家的邮箱找到用户，直接加套餐或积分。没有注册的会改为发兑换码。')}><Select value={f.fulfillMode} onChange={e => set({ fulfillMode: e.target.value as Integration['fulfillMode'] })} options={[['issue_code', tr('发兑换码')], ['credit_user', tr('按邮箱充值')]]} /></Field>
          <CheckRow label={tr('启用')} help={tr('停用后，对方发来的通知不再处理。')} checked={f.enabled} onChange={enabled => set({ enabled })} />
          {byApi && <CheckRow label={tr('只接收测试付款')} help={tr('正式付款会转为待处理，不会自动发货。')} checked={!!f.config.testMode} onChange={testMode => set({ config: { ...f.config, testMode } })} />}
        </FormSection>
        <FormSection title={tr('连接')} description={row ? undefined : tr('保存后会生成回调地址，填到对方后台。')}>
          {row && <KeyValue items={[[tr('回调地址'), <Copyable key="u" text={row.webhookUrl} />]]} />}
          <Field label={spec.kind === 'codepay' ? tr('通讯密钥（填 V免签 后台的密钥）') : byApi ? tr('Webhook 签名密钥（从网关后台复制）') : tr('回调签名密钥')} help={tr('签名方式：{0}', spec.signMethod)}><TextInput type="password" autoComplete="new-password" value={f.webhookSecret} onChange={e => set({ webhookSecret: e.target.value })} placeholder={row?.hasWebhookSecret ? tr('已设置，不填就不改') : direct ? tr('可以先保存拿到回调地址，再回来填写') : tr('不填就自动生成')} /></Field>
          <FieldGrid>
            {spec.fields.includes('merchantId') && (spec.kind === 'lemonsqueezy' ? <Field label={tr('店铺编号')} required help={tr('只填数字，用来确认付款来自你的店铺。')}><TextInput inputMode="numeric" required value={f.merchantId} onChange={e => set({ merchantId: e.target.value })} /></Field>
              : <Field label={tr('商户号')} optional help={tr('只作记录，方便以后查找。')}><TextInput value={f.merchantId} onChange={e => set({ merchantId: e.target.value })} /></Field>)}
            {byApi && <Field label={tr('API 密钥')} optional help={tr('用于核对商品和补查漏掉的付款，建议只给读取权限。')}><TextInput type="password" autoComplete="new-password" value={f.secret} onChange={e => set({ secret: e.target.value })} placeholder={row?.hasSecret ? tr('已设置，不填就不改') : ''} /></Field>}
          </FieldGrid>
          {!direct && <CheckRow label={tr('允许在请求头里直接传密钥')} help={tr('用 X-Webhook-Secret 或 Bearer 传。不如签名安全，不建议打开。')} checked={!!f.config.allowPlainSecret} onChange={allowPlainSecret => set({ config: { ...f.config, allowPlainSecret } })} />}
          <Field label={tr('对方后台地址')} help={tr('只作记录，方便以后查找。')} optional><TextInput type="url" value={f.endpointUrl} onChange={e => set({ endpointUrl: e.target.value })} placeholder="https://…" /></Field>
        </FormSection>
        <FormSection title={tr('商品')} description={direct ? tr('商品、单价和币种都与网关一致才会自动发放，否则转为待处理。单价填不含另加的税、没有打折的价格。') : tr('对方的每个商品，对应本站发什么。填了单价，会核对通知里的实付金额。')}>
          {f.skuMap.map((s, i) => (
            <fieldset key={i} className="border border-[var(--lx-border)] rounded-xl p-4 flex flex-col gap-3 min-w-0">
              <div className="flex items-center"><span className="flex-1 text-[13px] font-medium">{tr('商品 {0}', i + 1)}</span><IconButton label={tr('移除这个商品')} onClick={() => set({ skuMap: f.skuMap.filter((_, j) => j !== i) })}><Trash2 size={15} /></IconButton></div>
              <FieldGrid>
                <Field label={tr('对方的商品编号')} required><TextInput className="font-mono" value={s.sku} onChange={e => setSku(i, { sku: e.target.value })} required /></Field>
                <Field label={tr('发什么')}><Select value={s.kind} onChange={e => setSku(i, { kind: e.target.value as SKU['kind'] })} options={[['plan', tr('套餐')], ['credits', tr('积分')], ['reset', tr('重置卡')]]} /></Field>
                {s.kind === 'plan' && <><Field label={tr('套餐')} required><Select value={s.planId} required onChange={e => setSku(i, { planId: e.target.value })} options={[['', tr('选择套餐')], ...plans.map(p => [p.id, p.name] as const)]} /></Field><Field label={tr('时长')}><NumberInput unit={tr('天')} min={1} step={1} required value={s.planDays || ''} onChange={e => setSku(i, { planDays: Number(e.target.value) })} /></Field></>}
                {s.kind === 'credits' && <Field label={tr('到账积分')}><NumberInput prefix={currencySymbol()} min={0.01} step="any" required value={s.amount || ''} onChange={e => setSku(i, { amount: Number(e.target.value) })} /></Field>}
                {byApi && <Field label={tr('网关商品编号')} required><TextInput className="font-mono" required value={s.productId ?? ''} onChange={e => setSku(i, { productId: e.target.value })} placeholder={spec.kind === 'stripe' ? tr('price_… 或付款链接 plink_…') : spec.kind === 'paddle' ? 'pri_…' : tr('variant 编号（数字）')} /></Field>}
                <Field label={tr('单价')} required={direct} optional={!direct}><TextInput inputMode="decimal" required={direct} value={s.price ?? ''} onChange={e => setSku(i, { price: e.target.value })} placeholder="9.90" /></Field>
                <Field label={tr('币种')} required={byApi} optional={!direct}><TextInput maxLength={3} required={byApi} disabled={spec.kind === 'codepay'} value={s.currency ?? ''} onChange={e => setSku(i, { currency: e.target.value.toUpperCase() })} placeholder={byApi ? 'USD' : 'CNY'} /></Field>
                <Field label={tr('折合实收')} help={tr('每份折合本站币种的收款，只用于收入统计。通知里没有金额或付的是外币时用它。')}><NumberInput prefix={currencySymbol()} min={0} step="any" value={String(s.paidAmount)} onChange={e => setSku(i, { paidAmount: Math.max(0, Number(e.target.value) || 0) })} /></Field>
              </FieldGrid>
              {byApi && <CheckRow label={tr('允许折扣')} help={tr('买家用了优惠码、实付低于单价时，也自动发放。')} checked={!!s.allowDiscount} onChange={allowDiscount => setSku(i, { allowDiscount })} />}
              {s.kind === 'reset' && <p className="text-xs text-[var(--lx-text-2)]">{tr('重置卡可以把 5 小时和 7 天的已用量清零一次。')}</p>}
            </fieldset>
          ))}
          <div><Button size="sm" onClick={() => set({ skuMap: [...f.skuMap, newSku(plans, byApi ? 'USD' : 'CNY')] })}><Plus size={14} />{tr('添加商品')}</Button></div>
        </FormSection>
      </div>
    </Sheet>
  );
}

function Events({ row, onClose }: { row: Integration; onClose: () => void }) {
  const state = useData<{ data: EventRow[] }>(`/platform/integrations/${row.id}/events`);
  return (
    <Sheet title={tr('通知记录')} subtitle={row.name} size="xl" onClose={onClose} footer={<Button size="sm" onClick={state.reload}>{tr('刷新')}</Button>}>
      <Loaded state={state}>{d => <MiniTable label={tr('通知记录')} empty={tr('还没有收到通知。可以先用“检查配置”看看设置对不对。')} head={[tr('时间'), tr('对方订单号'), tr('签名'), tr('结果')]}
        rows={d.data.map(e => [<When key="t" at={e.createdAt} />, <span key="o" className="font-mono text-xs break-all">{e.externalOrderId || '—'}</span>, <StatusBadge key="v" tone={e.verified ? 'success' : 'danger'}>{e.verified ? tr('正确') : tr('不正确')}</StatusBadge>, e.result || e.status || '—'])} />}</Loaded>
    </Sheet>
  );
}
