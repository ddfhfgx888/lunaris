// 平台控制台 → 套餐 → 官网展示：官网上出现哪些套餐、顺序、突出、价格方式，以及中英文文案。
// 数据就在套餐本身（site 字段），官网每次打开都读 GET /site/plans，保存后刷新官网即可看到。
import { tr } from '../i18n';
import { useState } from 'react';
import { ArrowDown, ArrowUp, ExternalLink } from 'lucide-react';
import { api } from '../lib/api';
import { showToast } from '../lib/copy';
import { currencySymbol, money } from '../lib/money';
import {
  Banner, DataTable, errText, Field, FieldGrid, FormSection, NumberInput, runAction, Section, Select, Sheet, StatusBadge, SwitchRow, Tag, TextArea, TextInput, TextLink, useData, type Column,
} from './AdminUi';
import { Button } from './Button';
import { IconButton, Switch } from './ui';

type SiteText = { name?: string; tagline?: string; badge?: string; cta?: string; features?: string[] };
type Lang = 'zh' | 'en';
type Site = { visible: boolean; highlight: boolean; sort: number; price: 'auto' | 'free' | 'contact'; ctaUrl: string; text: Partial<Record<Lang, SiteText>> };
export type SitePlanSource = {
  id: string; name: string; description: string; isDefault: boolean; tier: number; monthlyPriceAmount?: number; site?: Site;
  audience?: string; seatMin?: number; seatMax?: number; seatPriceAmount?: number; billingPeriod?: string;
  allowedModels: string[]; features: Record<string, boolean>; imageQuota: { basicPerDay: number; basicPer7d: number; advancedPerDay: number; advancedPer7d: number };
};

const LANGS: [Lang, string][] = [['zh', tr('中文文案')], ['en', tr('英文文案')]];
const NO_SITE: Site = { visible: false, highlight: false, sort: 0, price: 'auto', ctaUrl: '', text: {} };

/** 团队套餐的席位价在套餐表单里改，这里只读；团队订单按人民币结算，与站点币种无关 */
function seatPriceText(p: SitePlanSource) {
  if (!((p.seatPriceAmount ?? 0) > 0)) return tr('联系我们（没有填席位价）');
  const v = money(p.seatPriceAmount!, { sym: '¥' });
  return p.billingPeriod === 'year' ? tr('{0}/席位/年', v) : tr('{0}/席位/月', v);
}

function priceText(p: SitePlanSource) {
  const mode = p.site?.price ?? 'auto';
  if (p.audience === 'team') return mode === 'contact' ? tr('联系我们') : seatPriceText(p);
  if (mode === 'free') return tr('免费');
  if (mode === 'contact') return tr('联系我们');
  if ((p.monthlyPriceAmount ?? 0) > 0) return tr('{0}/月', money(p.monthlyPriceAmount!));
  return p.isDefault ? tr('免费') : tr('联系我们（没有填月价）');
}

/** 按套餐现在的设置写出几行说明，作为起点；套餐以后改了设置不会跟着变。官网文案按目标语言写，不走界面词典 */
function draftLines(p: SitePlanSource, lang: Lang): string[] {
  const on = (k: string) => p.features[k] !== false;
  const no = (a: number, b: number) => a < 0 || b < 0;
  const q = p.imageQuota;
  const basic = on('imageGen') && !no(q.basicPerDay, q.basicPer7d);
  const adv = on('imageGen') && !no(q.advancedPerDay, q.advancedPer7d);
  const listed = p.allowedModels.length > 0;
  const out: [boolean, string, string][] = [
    [listed, '指定的一组模型', 'A selected set of models'], // i18n-ignore
    [!listed && p.tier <= 0, '基础档模型', 'Basic models'], // i18n-ignore
    [!listed && p.tier === 1, '基础档与主力档模型', 'Basic and standard models'], // i18n-ignore
    [!listed && p.tier > 1, '全部模型', 'All models'], // i18n-ignore
    [adv, '基础与高级图片', 'Basic and advanced images'], // i18n-ignore
    [basic && !adv, '基础图片', 'Basic images'], // i18n-ignore
    [on('webSearch') && on('research'), '联网搜索与研究模式', 'Web search and research mode'], // i18n-ignore
    [on('mcp') && on('skills'), '技能与 MCP 连接器', 'Skills and MCP connectors'], // i18n-ignore
    [on('code'), 'Code 会话', 'Code sessions'], // i18n-ignore
    [on('scheduledTasks'), '定时任务', 'Scheduled tasks'], // i18n-ignore
    [on('apiAccess'), '开放 API', 'API access'], // i18n-ignore
  ];
  return out.filter(x => x[0]).map(x => (lang === 'zh' ? x[1] : x[2]));
}

function SiteEditor({ plan, onClose, onSaved }: { plan: SitePlanSource; onClose: () => void; onSaved: () => void }) {
  const team = plan.audience === 'team';
  const [init] = useState(() => {
    const site = plan.site ?? NO_SITE;
    const lines = (l: Lang) => (site.text[l]?.features ?? []).join('\n');
    return { name: plan.name, month: String(plan.monthlyPriceAmount ?? 0), s: team && site.price === 'free' ? { ...site, price: 'auto' as const } : site, lines: { zh: lines('zh'), en: lines('en') } as Record<Lang, string> };
  });
  const [f, setF] = useState<{ name: string; month: string; s: Site; lines: Record<Lang, string> }>(init);
  const [err, setErr] = useState('');
  const [busy, setBusy] = useState(false);
  const { s } = f;
  const setS = (p: Partial<Site>) => setF(x => ({ ...x, s: { ...x.s, ...p } }));
  const setText = (l: Lang, k: 'name' | 'tagline' | 'badge' | 'cta', v: string) => setS({ text: { ...s.text, [l]: { ...s.text[l], [k]: v } } });
  const setLines = (l: Lang, v: string) => setF(x => ({ ...x, lines: { ...x.lines, [l]: v } }));
  const dirty = JSON.stringify(f) !== JSON.stringify(init);
  async function save() {
    setErr(''); setBusy(true);
    const text = Object.fromEntries(LANGS.map(([l]) => [l, { ...s.text[l], features: f.lines[l].split('\n') }]));
    try {
      await api(`/platform/plans/${plan.id}`, 'PATCH', { name: f.name, ...(team ? {} : { monthlyPriceAmount: Math.max(0, Number(f.month) || 0) }), site: { visible: s.visible, highlight: s.highlight, price: s.price, ctaUrl: s.ctaUrl, text } });
      showToast(tr('已保存，刷新官网即可看到'), 'ok'); onSaved(); onClose();
    } catch (x) { setErr(errText(x, tr('保存失败'))); setBusy(false); }
  }
  return (
    <Sheet title={tr('官网展示：{0}', plan.name)} size="xl" onClose={onClose} onSubmit={save} dirty={!busy && dirty}
      footer={<><Button size="sm" variant="ghost" onClick={onClose}>{tr('取消')}</Button><Button size="sm" type="submit" variant="primary" disabled={busy || !dirty}>{busy ? tr('正在保存…') : tr('保存')}</Button></>}>
      {err && <Banner tone="danger">{err}</Banner>}
      <FormSection title={tr('显示')}>
        <SwitchRow label={tr('在官网显示')} checked={s.visible} onChange={v => setS({ visible: v })} />
        <SwitchRow label={tr('突出显示')} help={tr('用边框和角标让访客先看到它。')} checked={s.highlight} onChange={v => setS({ highlight: v })} />
        <Field label={tr('套餐名称')} required help={tr('应用内也用这个名称。')}><TextInput value={f.name} onChange={e => setF({ ...f, name: e.target.value })} required maxLength={60} /></Field>
      </FormSection>
      <FormSection title={tr('价格和按钮')} description={team ? tr('没有席位价时显示“联系我们”，不会显示成免费。') : tr('没有月价时，默认套餐显示“免费”，其他显示“联系我们”。')}>
        <FieldGrid>
          <Field label={tr('价格显示')}><Select value={s.price} onChange={e => setS({ price: e.target.value as Site['price'] })}
            options={[['auto', team ? tr('按席位价显示') : tr('按月价显示')], ...(team ? [] : [['free', tr('免费')] as const]), ['contact', tr('联系我们')]]} /></Field>
          {team
            ? <div className="flex flex-col gap-1.5"><span className="text-[13px] font-medium">{tr('席位价')}</span><span className="min-h-9 flex items-center text-sm lx-num">{tr('{0}，{1} 到 {2} 席', seatPriceText(plan), plan.seatMin ?? 1, plan.seatMax ?? 1)}</span><span className="text-xs text-[var(--lx-text-2)]">{tr('在套餐表单里修改。')}</span></div>
            : <Field label={tr('月价')} help={tr('也用来计算盈亏。0 表示没有填。')}><NumberInput prefix={currencySymbol()} min={0} step="0.01" value={f.month} onChange={e => setF({ ...f, month: e.target.value })} disabled={s.price !== 'auto'} /></Field>}
        </FieldGrid>
        <Field label={tr('按钮链接')} optional help={team ? tr('留空时：有价格就进入应用，在团队里开通；“联系我们”用品牌设置里的客服链接。') : tr('留空时：免费套餐进入应用；有在售商品就去购买，否则去兑换码页面；“联系我们”用品牌设置里的客服链接。')}>
          <TextInput value={s.ctaUrl} onChange={e => setS({ ctaUrl: e.target.value })} placeholder="https://shop.example.com" /></Field>
      </FormSection>
      {LANGS.map(([l, title]) => (
        <FormSection key={l} title={title} description={l === 'en' ? tr('没填的项用中文文案代替。') : tr('没填的项用套餐名称和说明代替。')}>
          <FieldGrid>
            <Field label={tr('官网名称')} optional><TextInput value={s.text[l]?.name ?? ''} onChange={e => setText(l, 'name', e.target.value)} maxLength={60} placeholder={f.name} /></Field>
            <Field label={tr('角标')} optional><TextInput value={s.text[l]?.badge ?? ''} onChange={e => setText(l, 'badge', e.target.value)} maxLength={20} /></Field>
          </FieldGrid>
          <Field label={tr('一句话简介')} optional><TextInput value={s.text[l]?.tagline ?? ''} onChange={e => setText(l, 'tagline', e.target.value)} maxLength={200} placeholder={plan.description} /></Field>
          <div className="flex flex-col gap-1.5">
            <Field label={tr('功能说明')} optional help={tr('每行一条。以冒号结尾的行显示为小标题。')}><TextArea rows={7} value={f.lines[l]} onChange={e => setLines(l, e.target.value)} /></Field>
            <div><TextLink onClick={() => setLines(l, draftLines(plan, l).join('\n'))}>{tr('按当前套餐设置填写')}</TextLink></div>
          </div>
          <Field label={tr('按钮文字')} optional><TextInput value={s.text[l]?.cta ?? ''} onChange={e => setText(l, 'cta', e.target.value)} maxLength={30} /></Field>
        </FormSection>
      ))}
    </Sheet>
  );
}

export function PlanSite({ plans, reload }: { plans: SitePlanSource[]; reload: () => void }) {
  const settings = useData<Record<string, unknown>>('/platform/settings');
  const [edit, setEdit] = useState<SitePlanSource | null>(null);
  const [busy, setBusy] = useState(false);
  const siteOn = (settings.data?.website as { enabled?: boolean } | undefined)?.enabled !== false;
  const list = [...plans].sort((a, b) => (a.site?.sort ?? 0) - (b.site?.sort ?? 0) || a.tier - b.tier);
  const run = async (fn: () => Promise<unknown>) => { setBusy(true); if (await runAction(fn)) reload(); setBusy(false); };
  const move = (i: number, d: number) => {
    const ids = list.map(p => p.id);
    [ids[i], ids[i + d]] = [ids[i + d], ids[i]];
    void run(() => api('/platform/plans/site-order', 'PUT', { ids }));
  };
  const columns: Column<SitePlanSource>[] = [
    { key: 'name', header: tr('套餐'), mobile: 'title', cell: p => <span className="inline-flex items-center gap-1.5">{p.name}{p.audience === 'team' && <Tag>{tr('团队')}</Tag>}{p.site?.highlight && <Tag>{tr('突出')}</Tag>}</span> },
    { key: 'price', header: tr('官网价格'), align: 'right', cell: priceText },
    { key: 'on', header: tr('状态'), mobile: 'badge', cell: p => <StatusBadge tone={p.site?.visible ? 'success' : 'neutral'}>{p.site?.visible ? tr('显示中') : tr('未显示')}</StatusBadge> },
  ];
  return (
    <Section flush title={tr('官网展示')} description={tr('官网的套餐页按这里的顺序和文案显示。关闭官网后，打开网站根地址会直接进入应用。')}
      actions={<>
        {siteOn && <a href="/plans/" target="_blank" rel="noopener" className="inline-flex items-center gap-1.5 text-[13px] text-[var(--lx-link)] underline-offset-4 hover:underline">{tr('查看官网套餐页')}<ExternalLink size={14} aria-hidden="true" /></a>}
        <span className="text-[13px] inline-flex items-center gap-2 h-8"><Switch label={tr('开启官网')} checked={siteOn}
          onChange={async v => { if (await runAction(() => api('/platform/settings/website', 'PUT', { enabled: v }), v ? tr('官网已开启') : tr('官网已关闭'))) settings.reload(); }} />{tr('开启官网')}</span>
      </>}>
      <DataTable label={tr('官网展示')} columns={columns} rows={list} rowKey={p => p.id} onRowClick={setEdit}
        rowActions={p => { const i = list.indexOf(p); return <span className="inline-flex items-center">
          <IconButton label={tr('上移 {0}', p.name)} disabled={busy || i === 0} onClick={() => move(i, -1)}><ArrowUp size={15} /></IconButton>
          <IconButton label={tr('下移 {0}', p.name)} disabled={busy || i === list.length - 1} onClick={() => move(i, 1)}><ArrowDown size={15} /></IconButton>
          <TextLink className="ml-2" onClick={() => setEdit(p)}>{tr('编辑')}</TextLink>
        </span>; }} />
      {edit && <SiteEditor key={edit.id} plan={edit} onClose={() => setEdit(null)} onSaved={reload} />}
    </Section>
  );
}
