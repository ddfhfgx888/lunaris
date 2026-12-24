// 外部收款与发卡对接的订单：待处理核对、发放、收回、转交兑换码；以及配置检查结果。
import { useState } from 'react';
import { tr } from '../i18n';
import { api } from '../lib/api';
import { useAdminNav } from '../lib/adminNav';
import { copyText } from '../lib/copy';
import {
  Banner, confirmAction, Copyable, DataTable, Field, FieldGrid, FilterSelect, KeyValue, NumberInput, runAction, Section, Select, Sheet, SheetSection,
  StatusBadge, TextInput, Toolbar, useData, useDebounced, When, type Tone,
} from './AdminUi';
import { Button } from './Button';
import { Modal } from './ui';

export type ExtOrder = {
  id: string; integrationId: string; integrationName: string; kind: string; externalOrderId: string; paymentRef: string;
  state: 'pending_review' | 'fulfilled' | 'refunded' | 'revoked' | 'dismissed'; reviewReason: string; sku: string; productId: string; quantity: number;
  currency: string; total: string; refunded: string; email: string; hasCodes: boolean; effect: string; source: 'webhook' | 'pull'; mailedAt?: string | null; fulfilledAt?: string | null; createdAt: string;
};
const STATE: Record<ExtOrder['state'], [string, Tone]> = {
  pending_review: [tr('待核对，未发放'), 'warning'], fulfilled: [tr('已发放'), 'success'], refunded: [tr('已退款'), 'neutral'], revoked: [tr('已收回'), 'neutral'], dismissed: [tr('已关闭，未发放'), 'neutral'],
};

export function ExtOrders({ integrations }: { integrations: { id: string; skuMap: { sku: string; label: string }[] }[] }) {
  const nav = useAdminNav();
  const [review, setReview] = useState(nav.location.params.review === 'true' ? 'true' : '');
  const [state, setState] = useState('');
  const [q, setQ] = useState('');
  const [page, setPage] = useState(1);
  const [open, setOpen] = useState<ExtOrder | null>(null);
  const dq = useDebounced(q);
  const qs = new URLSearchParams({ page: String(page), pageSize: '20', ...(review ? { review } : {}), ...(state ? { state } : {}), ...(dq.trim() ? { q: dq.trim() } : {}) });
  const { data, err, loading, reload } = useData<{ data: ExtOrder[]; total: number }>(`/platform/integrations/orders?${qs}`);
  const first = (set: (v: string) => void) => (v: string) => { set(v); setPage(1); };
  return (
    <Section flush>
      <Toolbar search={{ value: q, onChange: first(setQ), placeholder: tr('外部单号或买家邮箱') }} onReset={q || review || state ? () => { setQ(''); setReview(''); setState(''); setPage(1); } : undefined}>
          <FilterSelect label={tr('处理')} value={review} onChange={first(setReview)} options={[['', tr('全部')], ['true', tr('需要处理')]]} />
          <FilterSelect label={tr('状态')} value={state} onChange={first(setState)} options={[['', tr('全部')], ...Object.entries(STATE).map(([k, v]) => [k, v[0]] as const)]} />
      </Toolbar>
      <DataTable
        label={tr('外部订单')} rows={data?.data} rowKey={o => o.id} loading={loading} error={err} onRetry={reload} onRowClick={setOpen}
        rowTone={o => (o.reviewReason ? 'warning' : undefined)}
        empty={review ? { title: tr('没有需要处理的订单') } : q || state ? { title: tr('没有符合条件的订单') } : { title: tr('还没有外部订单'), hint: tr('外部店铺发来付款通知后会显示在这里。') }}
        footer={tr('与商品配置对不上的付款不会自动发放，会留在这里等你核对。')}
        paging={{ page: page - 1, pageSize: 20, total: data?.total, onPage: p => setPage(p + 1) }}
        columns={[
          { key: 'no', header: tr('外部单号'), cell: o => <><span className="font-mono text-xs break-all">{o.externalOrderId}</span><div className="text-xs text-[var(--lx-text-2)]">{o.integrationName}</div></> },
          { key: 'sku', header: tr('商品'), cell: o => `${o.sku || o.productId || '—'} × ${o.quantity}` },
          { key: 'total', header: tr('实付'), cell: o => `${o.currency} ${o.total}` },
          { key: 'email', header: tr('买家'), cell: o => o.email || '—' },
          { key: 'state', header: tr('状态'), cell: o => <><StatusBadge tone={o.reviewReason ? 'warning' : STATE[o.state][1]}>{STATE[o.state][0]}</StatusBadge>{o.reviewReason && <div className="text-xs text-[var(--lx-text-2)] mt-0.5 max-w-[280px]">{o.reviewReason}</div>}</> },
          { key: 'at', header: tr('时间'), cell: o => <When at={o.createdAt} /> },
        ]}
      />
      {open && <ExtOrderSheet key={open.id} o={open} skus={integrations.find(i => i.id === open.integrationId)?.skuMap ?? []} onClose={() => setOpen(null)} onChanged={n => { setOpen(n); reload(); }} />}
    </Section>
  );
}

function ExtOrderSheet({ o, skus, onClose, onChanged }: { o: ExtOrder; skus: { sku: string; label: string }[]; onClose: () => void; onChanged: (o: ExtOrder) => void }) {
  const [sku, setSku] = useState(o.sku);
  const [qty, setQty] = useState(String(o.quantity));
  const [email, setEmail] = useState(o.email);
  const [note, setNote] = useState('');
  const [codes, setCodes] = useState<string[] | null>(null);
  const [busy, setBusy] = useState(false);
  const url = `/platform/integrations/orders/${o.id}`;
  const target = `${o.integrationName} · ${o.externalOrderId}`;
  async function act(action: string, title: string, effects: string[], body: Record<string, unknown> = {}) {
    if (!(await confirmAction({ action: title, target, effects, danger: action === 'revoke' || action === 'dismiss' }))) return;
    setBusy(true);
    await runAction(async () => { onChanged(await api<ExtOrder>(`${url}/action`, 'POST', { action, note: note.trim(), ...body })); setNote(''); setCodes(null); }, tr('已处理'));
    setBusy(false);
  }
  const pending = o.state === 'pending_review';
  return (
    <Sheet title={o.externalOrderId} subtitle={o.integrationName} badge={<StatusBadge tone={STATE[o.state][1]}>{STATE[o.state][0]}</StatusBadge>} onClose={onClose}>
      {o.reviewReason && <Banner tone="warning" title={tr('需要处理')}>{o.reviewReason}</Banner>}
      <SheetSection title={tr('付款')}>
        <KeyValue items={[
          [tr('实付'), `${o.currency} ${o.total}`],
          Number(o.refunded) > 0 && [tr('已退款'), `${o.currency} ${o.refunded}`],
          [tr('网关商品编号'), o.productId || '—'],
          [tr('发放商品'), o.sku ? `${o.sku} × ${o.quantity}` : '—'],
          [tr('买家邮箱'), o.email || '—'],
          !!o.paymentRef && [tr('付款编号'), <Copyable key="p" text={o.paymentRef} />],
          [tr('来源'), o.source === 'pull' ? tr('自动补查') : tr('网关通知')],
          [tr('收到时间'), <When key="c" at={o.createdAt} />],
          !!o.fulfilledAt && [tr('发放时间'), <When key="f" at={o.fulfilledAt} />],
          !!o.effect && [tr('发放结果'), o.effect],
          o.hasCodes && [tr('邮件'), o.mailedAt ? <When key="m" at={o.mailedAt} /> : tr('还没有发出')],
        ]} />
      </SheetSection>
      {pending && (
        <SheetSection title={tr('核对后发放')}>
          <div className="flex flex-col gap-3">
            <p className="text-[13px] text-[var(--lx-text-2)]">{tr('请先到网关后台确认这笔钱已经收到、金额正确，再选择要发放的商品。')}</p>
            <FieldGrid>
              <Field label={tr('商品')} required><Select value={sku} onChange={e => setSku(e.target.value)} options={[['', tr('请选择')], ...skus.map(s => [s.sku, s.label ? `${s.sku}（${s.label}）` : s.sku] as const)]} /></Field>
              <Field label={tr('数量')}><NumberInput min={1} max={100} step={1} value={qty} onChange={e => setQty(e.target.value)} /></Field>
            </FieldGrid>
            <Field label={tr('买家邮箱')} optional help={tr('按邮箱直充时充到这个邮箱的账号；否则把兑换码发到这个邮箱。')}><TextInput type="email" value={email} onChange={e => setEmail(e.target.value)} /></Field>
            <div><Button variant="primary" size="sm" disabled={busy || !sku || !(Number(qty) >= 1)} onClick={() => act('approve', tr('确认发放'), [tr('发放 {0} × {1}', sku, qty)], { sku, quantity: Math.trunc(Number(qty)), email: email.trim() })}>{tr('确认发放')}</Button></div>
          </div>
        </SheetSection>
      )}
      {o.hasCodes && (
        <SheetSection title={tr('兑换码')}>
          {codes ? (
            <div className="flex flex-col gap-2">
              {codes.length ? <pre className="font-mono text-xs whitespace-pre-wrap break-all">{codes.join('\n')}</pre> : <div className="text-sm">{tr('兑换码无法读取')}</div>}
              {codes.length > 0 && <div><Button size="sm" onClick={() => copyText(codes.join('\n'))}>{tr('复制')}</Button></div>}
            </div>
          ) : <Button size="sm" onClick={() => runAction(async () => setCodes((await api<{ codes: string[] }>(`${url}/codes`, 'POST')).codes))}>{tr('查看兑换码')}</Button>}
          {o.state === 'fulfilled' && (
            <div className="flex flex-wrap items-end gap-2 mt-3">
              <Field label={tr('发送到')} className="flex-1 min-w-[200px]"><TextInput type="email" value={email} onChange={e => setEmail(e.target.value)} /></Field>
              <Button size="sm" disabled={busy || !email.trim()} onClick={() => act('resend', tr('发送兑换码邮件'), [email.trim()], { email: email.trim() })}>{tr('发送邮件')}</Button>
            </div>
          )}
        </SheetSection>
      )}
      {(pending || o.state === 'fulfilled' || !!o.reviewReason) && (
        <SheetSection title={tr('其它处理')}>
          <div className="flex flex-col gap-3">
            <Field label={tr('处理说明')} required><TextInput value={note} maxLength={200} onChange={e => setNote(e.target.value)} /></Field>
            <div className="flex flex-wrap gap-2">
              {pending && <Button size="sm" disabled={busy || !note.trim()} onClick={() => act('dismiss', tr('关闭，不发放'), [tr('不会发放任何内容，也不会退钱；如需退款请到网关后台操作')])}>{tr('关闭，不发放')}</Button>}
              {!pending && o.reviewReason && <Button size="sm" disabled={busy || !note.trim()} onClick={() => act('resolve', tr('标记为处理完'), [tr('只清除提醒，不改动已发放的内容')])}>{tr('标记为处理完')}</Button>}
              {o.state === 'fulfilled' && <Button size="sm" disabled={busy || !note.trim()} onClick={() => act('revoke', tr('收回已发放的内容'), [tr('作废没用过的兑换码，收回还没用掉的额度，结束这笔订单开通的套餐'), tr('不会退钱；如需退款请到网关后台操作')])}>{tr('收回已发放的内容')}</Button>}
            </div>
          </div>
        </SheetSection>
      )}
    </Sheet>
  );
}

export type CheckResp = { ok: boolean; checks: { level: 'ok' | 'warn' | 'error'; message: string }[]; webhookUrl: string; sampleBody?: string; sampleSig?: string };

export function CheckResult({ name, res, onClose }: { name: string; res: CheckResp; onClose: () => void }) {
  const tone = { ok: 'success', warn: 'warning', error: 'danger' } as const;
  const text = { ok: tr('正常'), warn: tr('注意'), error: tr('有问题') };
  return (
    <Modal title={tr('检查配置：{0}', name)} onClose={onClose} wide>
      <div className="flex flex-col gap-3 text-sm">
        <Banner tone={res.ok ? 'success' : 'danger'} title={res.ok ? tr('没有发现配置问题') : tr('有配置问题需要修改')}>{tr('检查只读取配置，不会产生订单，也不会扣款。是否真的能收到付款，要用一笔真实或测试付款确认。')}</Banner>
        <ul className="flex flex-col gap-2">{res.checks.map((c, i) => <li key={i} className="flex items-start gap-2"><StatusBadge tone={tone[c.level]}>{text[c.level]}</StatusBadge><span>{c.message}</span></li>)}</ul>
        <Field label={tr('回调地址')}><Copyable text={res.webhookUrl} /></Field>
        {res.sampleBody && <>
          <Field label={tr('请求体示例')}><Copyable text={res.sampleBody} /></Field>
          <Field label={tr('对应的 X-Lunaris-Signature')} help={tr('把示例发到回调地址会真的发放一次，请只在测试时使用。')}><Copyable text={res.sampleSig ?? ''} /></Field>
        </>}
      </div>
    </Modal>
  );
}

/** Lemon Squeezy 官方公告的关闭日期 */
export const LemonNotice = () => (
  <Banner tone="warning" title={tr('Lemon Squeezy 将停止服务')}>{tr('官方已停止新注册，并公告将在 2027 年 3 月 31 日关闭。请提前改用其它收款方式。')}</Banner>
);
