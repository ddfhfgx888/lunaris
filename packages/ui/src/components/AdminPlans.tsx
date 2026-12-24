// 管理后台 → 套餐：档位、5 小时 / 7 天金额限额、图片额度、可用模型、速率与并发、功能开关、容量与数量上限。
import { locale, tr } from '../i18n';
import { useEffect, useRef, useState } from 'react';
import { Plus } from 'lucide-react';
import { api } from '../lib/api';
import { currencySymbol, money } from '../lib/money';
import { useAdminNav } from '../lib/adminNav';
import {
  Banner, CheckRow, confirmAction, count, DataTable, errText, Field, FieldGrid, FormSection, NumberInput, PageActions, RowMenu, runAction, Section, Select, Sheet, Tag, TextArea, TextInput, TextLink, useData, type Column,
} from './AdminUi';
import { showToast } from '../lib/copy';
import { useVideoEnabled } from './AdminGenerations';
import { PickChips } from './AdminOpenRouter';
import { PlanSite, type SitePlanSource } from './AdminPlanSite';
import { isTeamPlan, planSeatText, planTeamBody, PlanTeamSection, type PlanTeamFields } from './AdminTeams';
import { Button } from './Button';

type Limits = { maxProjects: number; maxStorageMB: number; maxFileMB: number; maxScheduledTasks: number; maxApiKeys: number; maxGenerationsPerDay: number; maxMediaStorageMB: number; maxSearchesPerDay: number; maxVideoMinutes: number; maxDevices: number; remoteCallsPerDay: number };
type Features = Record<string, boolean>;
/** 图片额度（张）：0 = 不限，-1 = 套餐不含；每天、每 7 天都是滚动窗口 */
type ImageQuota = { basicPerDay: number; basicPer7d: number; advancedPerDay: number; advancedPer7d: number };
type Plan = {
  site?: SitePlanSource['site'];
  id: string; name: string; description: string; isDefault: boolean; slug?: string; tier: number;
  limit5hAmount: number; limit7dAmount: number; monthlyPriceAmount?: number; imageQuota: ImageQuota;
  /** 已废弃：保留只为兼容，quotaAmount 仅在兑换套餐激活码时一次性发放到额外用量积分 */
  quotaAmount: number; creditsPerCycle?: number; cycleDays: number;
  subscribers?: number; teams?: number;
  allowedModels: string[]; rateLimitRpm: number; concurrency: number; limits: Limits; features: Features;
} & PlanTeamFields;

/** 有多少用户或团队在用 */
const inUse = (p: Plan) => (isTeamPlan(p) ? p.teams : p.subscribers) ?? 0;

const imgNum = (n: number) => (n < 0 ? tr('不含') : n === 0 ? tr('不限') : tr('{0} 张', n));
type Ref = { name: string; limit5hAmount: number; limit7dAmount: number };
/** 倍率提示：相对 Pro（slug=pro，没有就取 tier 2）的 5 小时 / 7 天限额 */
function ratioText(p: { limit5hAmount: number; limit7dAmount: number }, ref?: Ref) {
  if (!ref) return '';
  const a = p.limit5hAmount > 0 && ref.limit5hAmount > 0 ? p.limit5hAmount / ref.limit5hAmount : 0;
  const b = p.limit7dAmount > 0 && ref.limit7dAmount > 0 ? p.limit7dAmount / ref.limit7dAmount : 0;
  const n = (x: number) => (Math.round(x * 100) / 100).toString();
  if (!a && !b) return '';
  if (a && b && n(a) === n(b)) return tr('{0} 的 {1} 倍', ref.name, n(a));
  return [a && tr('{0} 的 {1} 倍（5 小时）', ref.name, n(a)), b && tr('{0} 的 {1} 倍（7 天）', ref.name, n(b))].filter(Boolean).join(tr('，'));
}

const FEATURES: [string, string][] = [
  ['webSearch', tr('联网搜索')], ['research', tr('研究')], ['sandbox', tr('云端沙箱')], ['code', tr('Code 会话')], ['mcp', tr('连接器（MCP）')], ['skills', tr('技能')],
  ['transcribe', tr('听写')], ['speech', tr('朗读')], ['artifactShare', tr('分享作品')], ['imageGen', tr('生成图片')], ['videoGen', tr('生成视频')], ['memory', tr('记忆')], ['apiAccess', tr('开放 API')], ['scheduledTasks', tr('定时任务')],
  ['remoteControl', tr('远程控制电脑')], ['remoteWrite', tr('远程写入与命令')], ['codeAgent', tr('高级编码代理')],
];
const LIMITS: [keyof Limits, string, string, string?][] = [
  ['maxProjects', tr('项目'), tr('个')], ['maxScheduledTasks', tr('定时任务'), tr('个')], ['maxApiKeys', tr('API Key'), tr('个')],
  ['maxStorageMB', tr('文件总容量'), 'MB'], ['maxFileMB', tr('单个文件'), 'MB', tr('最大 20 MB。')], ['maxMediaStorageMB', tr('生成作品总容量'), 'MB'],
  ['maxGenerationsPerDay', tr('每天生成图片和视频'), tr('次')], ['maxSearchesPerDay', tr('每天联网搜索'), tr('次')], ['maxVideoMinutes', tr('单个视频时长'), tr('分钟')],
  ['maxDevices', tr('远程控制的电脑'), tr('台'), tr('0 是默认的 10 台。')], ['remoteCallsPerDay', tr('每天远程操作'), tr('次')],
];
const DEFAULTS: [string, string, string][] = [['chat', tr('对话'), ''], ['title', tr('起标题'), ''], ['summary', tr('回顾与摘要'), ''], ['research', tr('研究'), ''], ['subagent', tr('项目子任务'), ''], ['transcribe', tr('听写'), 'transcription'], ['speech', tr('朗读'), 'tts'], ['image', tr('生成图片'), 'image_gen']];
const blank = (): Plan => ({
  id: '', name: '', description: '', isDefault: false, slug: '', tier: 2, limit5hAmount: 0, limit7dAmount: 0, monthlyPriceAmount: 0,
  imageQuota: { basicPerDay: 0, basicPer7d: 0, advancedPerDay: 0, advancedPer7d: 0 }, quotaAmount: 0, cycleDays: 30, allowedModels: [], rateLimitRpm: 0, concurrency: 0,
  limits: { maxProjects: 0, maxStorageMB: 0, maxFileMB: 0, maxScheduledTasks: 0, maxApiKeys: 0, maxGenerationsPerDay: 0, maxMediaStorageMB: 0, maxSearchesPerDay: 0, maxVideoMinutes: 0, maxDevices: 0, remoteCallsPerDay: 0 },
  features: Object.fromEntries(FEATURES.map(([k]) => [k, k !== 'remoteWrite'])),
});

function PlanEditor({ plan, models, ref5, onClose, onSaved }: { plan: Plan; models: { slug: string; displayName: string }[]; ref5?: Ref; onClose: () => void; onSaved: () => void }) {
  const videoOn = useVideoEnabled();
  const [init] = useState<Plan>(() => ({ ...blank(), ...plan, allowedModels: plan.allowedModels ?? [], imageQuota: { ...blank().imageQuota, ...plan.imageQuota }, limits: { ...blank().limits, ...plan.limits }, features: { ...blank().features, ...plan.features } }));
  const [p, setP] = useState<Plan>(init);
  const [err, setErr] = useState('');
  const [busy, setBusy] = useState(false);
  const [defs, setDefs] = useState<Record<string, string>>({});
  const [defs0, setDefs0] = useState<Record<string, string>>({});
  const [defsLoaded, setDefsLoaded] = useState(!plan.id);
  const savedId = useRef(plan.id); // 新建成功、默认模型没存上时再点保存，继续改这一个
  const [defsErr, setDefsErr] = useState(false); // 没读到就不写回，避免把已有的设置清空
  const allModels = useData<{ data: { slug: string; displayName: string; enabled: boolean; capabilities: string[] }[] }>('/platform/models');
  useEffect(() => { if (plan.id) api<Record<string, string>>(`/platform/plans/${plan.id}/default-models`).then(d => { setDefs(d); setDefs0(d); setDefsLoaded(true); }).catch(() => setDefsErr(true)); }, [plan.id]);
  const num = (v: string) => Math.max(0, Math.floor(Number(v) || 0));
  const amt = (v: string) => Math.max(0, Number(v) || 0);
  const sym = currencySymbol();
  const dirty = JSON.stringify([p, defs]) !== JSON.stringify([init, defs0]);
  async function save() {
    setErr(''); setBusy(true);
    const body = { ...(plan.id ? {} : { slug: p.slug?.trim() || undefined }), name: p.name, description: p.description, isDefault: p.isDefault, tier: p.tier, limit5hAmount: p.limit5hAmount, limit7dAmount: p.limit7dAmount, monthlyPriceAmount: Math.max(0, Number(p.monthlyPriceAmount) || 0), imageQuota: p.imageQuota, quotaAmount: p.quotaAmount, cycleDays: p.cycleDays, allowedModels: p.allowedModels, rateLimitRpm: p.rateLimitRpm, concurrency: p.concurrency, limits: p.limits, features: p.features, ...planTeamBody(p, !plan.id) };
    try {
      let id = savedId.current;
      if (id) await api(`/platform/plans/${id}`, 'PATCH', body); else { id = (await api<{ id: string }>('/platform/plans', 'POST', body)).id; savedId.current = id; }
      if (defsLoaded) await api(`/platform/plans/${id}/default-models`, 'PUT', Object.fromEntries(Object.entries(defs).filter(([, v]) => v)));
      showToast(plan.id ? tr('套餐已保存') : tr('套餐已新建'), 'ok'); onSaved(); onClose();
    } catch (x) { setErr(errText(x, tr('保存失败'))); if (savedId.current) onSaved(); setBusy(false); }
  }
  const noWindow = !p.limit5hAmount && !p.limit7dAmount;
  return (
    <Sheet title={plan.id ? plan.name : tr('新建套餐')} subtitle={plan.id ? (!inUse(plan) ? tr('还没有人订阅。') : isTeamPlan(plan) ? tr('{0} 个团队正在使用，保存后立即对他们生效。', count(inUse(plan))) : tr('{0} 人正在使用，保存后立即对他们生效。', count(inUse(plan)))) : undefined} size="xl" onClose={onClose} onSubmit={save} dirty={!busy && dirty}
      footer={<><Button size="sm" variant="ghost" onClick={onClose}>{tr('取消')}</Button><Button size="sm" type="submit" variant="primary" disabled={busy || (!!plan.id && !dirty)}>{busy ? tr('正在保存…') : plan.id ? tr('保存') : tr('新建套餐')}</Button></>}>
      {err && <Banner tone="danger">{err}</Banner>}

      <FormSection id="plan-basics" title={tr('基本信息')}>
        <FieldGrid>
          <Field label={tr('名称')} required><TextInput value={p.name} onChange={e => setP({ ...p, name: e.target.value })} required maxLength={60} /></Field>
          <Field label={tr('标识')} optional help={plan.id ? tr('建好后不能改。') : tr('小写字母、数字和连字符，例如 team-basic。建好后不能改。')}><TextInput value={p.slug ?? ''} onChange={e => setP({ ...p, slug: e.target.value })} disabled={!!plan.id} maxLength={32} pattern="[a-z0-9\-]*" /></Field>
        </FieldGrid>
        <Field label={tr('说明')} optional><TextArea rows={2} value={p.description} onChange={e => setP({ ...p, description: e.target.value })} /></Field>
        <FieldGrid>
          <Field label={tr('档位')} help={tr('0 到 100，越大越高。Free 0、Plus 1、Pro 2、Elite 3、Ultra 4、Max 5。模型要求的档位不高于它时才能用。')}><NumberInput min={0} max={100} value={p.tier} onChange={e => setP({ ...p, tier: Math.min(100, num(e.target.value)) })} /></Field>
          {!isTeamPlan(p) && <Field label={tr('参考月价')} help={tr('官网默认显示这个价格，也用来计算盈亏。0 表示没有填。')}><NumberInput prefix={sym} unit={tr('/ 月')} min={0} step="0.01" value={p.monthlyPriceAmount ?? 0} onChange={e => setP({ ...p, monthlyPriceAmount: amt(e.target.value) })} /></Field>}
        </FieldGrid>
        {!isTeamPlan(p) && <CheckRow label={tr('设为默认套餐')} help={tr('没有订阅的用户按这个套餐使用。')} checked={p.isDefault} onChange={v => setP({ ...p, isDefault: v })} />}
      </FormSection>

      <PlanTeamSection value={p} isNew={!plan.id} onChange={patch => setP(x => ({ ...x, ...patch, ...(patch.audience === 'team' ? { isDefault: false } : {}) }))} />

      <FormSection id="plan-usage" title={tr('用量限额')} description={tr('按用户过去 5 小时和 7 天实际花费的金额计算，随时间滚动。0 就是不限。')}>
        {noWindow && <Banner tone="warning">{tr('两项都是 0 时，这个套餐改为直接扣用户余额，余额用完就不能继续。')}</Banner>}
        <FieldGrid>
          <Field label={tr('5 小时限额')}><NumberInput prefix={sym} min={0} step="any" value={p.limit5hAmount} onChange={e => setP({ ...p, limit5hAmount: amt(e.target.value) })} /></Field>
          <Field label={tr('7 天限额')}><NumberInput prefix={sym} min={0} step="any" value={p.limit7dAmount} onChange={e => setP({ ...p, limit7dAmount: amt(e.target.value) })} /></Field>
        </FieldGrid>
        <p className="text-xs text-[var(--lx-text-2)] leading-relaxed">{ratioText(p, ref5) && <>{tr('现在相当于 {0}。', ratioText(p, ref5))} </>}{tr('用满后，开启了“额外用量”的用户改扣积分，其他用户要等额度恢复。切换平台币种时，这些数字不会自动换算。')}</p>
        <FieldGrid>
          <Field label={tr('每分钟请求')}><NumberInput unit={tr('次')} min={0} value={p.rateLimitRpm} onChange={e => setP({ ...p, rateLimitRpm: num(e.target.value) })} /></Field>
          <Field label={tr('同时生成')}><NumberInput unit={tr('个')} min={0} value={p.concurrency} onChange={e => setP({ ...p, concurrency: num(e.target.value) })} /></Field>
        </FieldGrid>
      </FormSection>

      <FormSection id="plan-images" title={tr('图片额度')} description={tr('按成功生成的张数计算，随时间滚动。0 是不限，-1 是套餐不含。图片费用也计入上面的限额。')}>
        <FieldGrid>
          {([['basicPerDay', tr('基础图片，每天')], ['basicPer7d', tr('基础图片，每 7 天')], ['advancedPerDay', tr('高级图片，每天')], ['advancedPer7d', tr('高级图片，每 7 天')]] as const).map(([k, label]) => (
            <Field key={k} label={label} help={p.imageQuota[k] <= 0 ? imgNum(p.imageQuota[k]) : undefined}><NumberInput unit={tr('张')} min={-1} value={p.imageQuota[k]} onChange={e => setP({ ...p, imageQuota: { ...p.imageQuota, [k]: Math.max(-1, Math.floor(Number(e.target.value) || 0)) } })} /></Field>
          ))}
        </FieldGrid>
      </FormSection>

      <FormSection id="plan-features" title={tr('功能')} description={tr('取消勾选后，用户看不到或不能用这个功能。')}>
        <div className="grid sm:grid-cols-2 lg:grid-cols-3 gap-x-4 gap-y-3">
          {FEATURES.filter(f => videoOn || f[0] !== 'videoGen').map(([k, label]) => <CheckRow key={k} label={label} checked={p.features[k] !== false} onChange={v => setP({ ...p, features: { ...p.features, [k]: v } })} />)}
        </div>
      </FormSection>

      <FormSection id="plan-limits" title={tr('数量和容量')} description={tr('0 就是不限。')}>
        <FieldGrid cols={3}>{LIMITS.filter(l => videoOn || l[0] !== 'maxVideoMinutes').map(([k, label, unit, help]) => <Field key={k} label={label} help={help}><NumberInput unit={unit} min={0} value={p.limits[k]} onChange={e => setP({ ...p, limits: { ...p.limits, [k]: num(e.target.value) } })} /></Field>)}</FieldGrid>
      </FormSection>

      <FormSection id="plan-models" title={tr('模型')} description={tr('都不选时，档位够的模型都能用。')}>
        <div><div className="text-[13px] font-medium mb-1.5">{tr('只允许这些模型')}</div>
          {models.length ? <PickChips label={tr('只允许这些模型')} options={models.map(m => [m.slug, m.displayName] as const)} value={p.allowedModels} onChange={v => setP({ ...p, allowedModels: v })} /> : <p className="text-[13px] text-[var(--lx-text-2)]">{tr('还没有模型')}</p>}</div>
        {defsErr ? <Banner tone="warning">{tr('没能读取这个套餐的默认模型，保存时不会改动它们。')}</Banner> : <FieldGrid>
          {DEFAULTS.map(([k, label, cap]) => (
            <Field key={k} label={tr('默认模型：{0}', label)}><Select value={defs[k] ?? ''} onChange={e => setDefs({ ...defs, [k]: e.target.value })}
              options={[['', tr('跟随平台设置')], ...(allModels.data?.data ?? []).filter(m => m.enabled && (cap ? m.capabilities.includes(cap) : !['transcription', 'tts', 'image_gen', 'video_gen'].some(c => m.capabilities.includes(c)))).map(m => [m.slug, m.displayName] as const)]} /></Field>
          ))}
        </FieldGrid>}
      </FormSection>

      <FormSection id="plan-code" title={tr('兑换码赠送')} description={tr('用户用兑换码激活这个套餐时，一次性送的额外用量积分。')}>
        <FieldGrid>
          <Field label={tr('赠送积分')} help={tr('0 就是不送。')}><NumberInput prefix={sym} min={0} step="0.01" value={p.quotaAmount} onChange={e => setP({ ...p, quotaAmount: amt(e.target.value) })} /></Field>
          <Field label={tr('显示的周期')} help={tr('只用于显示，不影响计费。')}><NumberInput unit={tr('天')} min={1} value={p.cycleDays} onChange={e => setP({ ...p, cycleDays: Math.max(1, num(e.target.value)) })} /></Field>
        </FieldGrid>
      </FormSection>
    </Sheet>
  );
}

export function PlansAdmin() {
  const videoOn = useVideoEnabled();
  const nav = useAdminNav();
  const { data, reload, loading, err } = useData<{ data: Plan[] }>('/platform/plans');
  const models = useData<{ data: { slug: string; displayName: string }[] }>('/platform/models');
  const [edit, setEdit] = useState<Plan | null>(null);
  const plans = data && [...data.data].sort((a, b) => (a.tier ?? 0) - (b.tier ?? 0) || a.name.localeCompare(b.name, locale));
  const ref5 = plans?.find(p => p.slug === 'pro') ?? plans?.find(p => p.tier === 2 && p.limit5hAmount > 0);
  const list = models.data?.data ?? [];
  const off = (p: Plan) => FEATURES.filter(([k]) => (videoOn || k !== 'videoGen') && p.features?.[k] === false).map(([, l]) => l);
  const two = (a: React.ReactNode, b?: React.ReactNode) => <><div>{a}</div>{b && <div className="text-xs text-[var(--lx-text-2)]">{b}</div>}</>;
  const lim = (n: number) => (n > 0 ? money(n) : tr('不限'));
  const columns: Column<Plan>[] = [
    { key: 'name', header: tr('套餐'), mobile: 'title', cell: p => <><span className="inline-flex items-center gap-1.5">{p.name}{isTeamPlan(p) && <Tag>{tr('团队')}</Tag>}{p.isDefault && <Tag title={tr('没有订阅的用户按这个套餐使用')}>{tr('默认')}</Tag>}</span>{p.description && <div className="text-xs font-normal text-[var(--lx-text-2)] max-w-[240px] truncate" title={p.description}>{p.description}</div>}</> },
    { key: 'tier', header: tr('档位'), align: 'right', cell: p => p.tier ?? '—' },
    { key: 'subs', header: tr('订阅人数'), align: 'right', cell: p => (isTeamPlan(p) ? <TextLink onClick={() => nav.goto('orgs')}>{tr('{0} 个团队', count(p.teams ?? 0))}</TextLink> : p.subscribers == null ? '—' : p.subscribers ? <TextLink onClick={() => nav.goto('subs')}>{count(p.subscribers)}</TextLink> : 0) },
    { key: 'price', header: tr('参考月价'), align: 'right', cell: p => (isTeamPlan(p) ? planSeatText(p) : (p.monthlyPriceAmount ?? 0) > 0 ? money(p.monthlyPriceAmount!) : <span className="text-[var(--lx-text-2)]">{tr('未填')}</span>) },
    { key: 'limit', header: tr('5 小时 / 7 天限额'), align: 'right', cell: p => (p.limit5hAmount > 0 || p.limit7dAmount > 0 ? two(`${lim(p.limit5hAmount)} / ${lim(p.limit7dAmount)}`, p === ref5 ? '' : ratioText(p, ref5)) : <span className="text-[var(--lx-text-2)]">{tr('扣余额')}</span>) },
    { key: 'img', header: tr('图片（每天 / 7 天）'), hideBelow: 'xl', cell: p => { const q = p.imageQuota; return q ? two(tr('基础 {0} / {1}', imgNum(q.basicPerDay), imgNum(q.basicPer7d)), tr('高级 {0} / {1}', imgNum(q.advancedPerDay), imgNum(q.advancedPer7d))) : '—'; } },
    { key: 'rate', header: tr('速率'), hideBelow: '2xl', cell: p => two(p.rateLimitRpm ? tr('{0} 次/分钟', p.rateLimitRpm) : tr('不限速'), p.concurrency ? tr('同时 {0} 个', p.concurrency) : tr('不限并发')) },
    { key: 'limits', header: tr('限制'), hideBelow: 'lg', cell: p => { const o = off(p); return <span title={o.length ? tr('不含：{0}', o.join(tr('、'))) : undefined}>{two(o.length ? tr('不含 {0} 项功能', o.length) : tr('全部功能'), p.allowedModels?.length ? tr('只能用 {0} 个模型', p.allowedModels.length) : '')}</span>; } },
  ];
  return (
    <>
      <PageActions><Button size="sm" variant="primary" onClick={() => setEdit(blank())}><Plus size={15} />{tr('新建套餐')}</Button></PageActions>
      <Section flush className="overflow-hidden">
        <div className="-mt-px"><DataTable label={tr('套餐')} columns={columns} rows={plans} rowKey={p => p.id} loading={loading} error={err} onRetry={reload} onRowClick={setEdit}
          empty={{ title: tr('还没有套餐'), hint: tr('新建一个套餐，设置用户能用多少、用哪些模型。'), action: <Button size="sm" onClick={() => setEdit(blank())}>{tr('新建套餐')}</Button> }}
          rowActions={p => <RowMenu items={[
            { label: tr('编辑'), onClick: () => setEdit(p) },
            { label: tr('复制'), hint: tr('建一个内容相同的新套餐'), onClick: async () => { if (await runAction(() => api(`/platform/plans/${p.id}/duplicate`, 'POST'), tr('已复制“{0}”', p.name))) reload(); } },
            { label: tr('删除'), danger: true, disabled: p.isDefault || !!inUse(p), hint: p.isDefault ? tr('默认套餐不能删除') : inUse(p) ? tr('还有人在用') : undefined, onClick: async () => { if (await confirmAction({ action: tr('删除套餐'), target: p.name, effects: [tr('无法恢复。有订阅或兑换码用到它时不能删除。')] }) && await runAction(() => api(`/platform/plans/${p.id}`, 'DELETE'), tr('套餐已删除'))) reload(); } },
          ]} />} /></div>
      </Section>
      {data && data.data.length > 0 && <PlanSite plans={data.data} reload={reload} />}
      {edit && <PlanEditor key={edit.id || 'new'} plan={edit} models={list} ref5={ref5} onClose={() => setEdit(null)} onSaved={reload} />}
    </>
  );
}
