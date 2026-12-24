// 管理后台 → 路由 → 分流规则：按模型家族 / 类别，为“日常对话”和“Code 与长任务”各选一个渠道，预览后应用（见 api/CHANGES.md §58）。
import { tr } from '../i18n';
import { useEffect, useState } from 'react';
import { ArrowDown, ArrowUp, ChevronDown, Plus, Trash2 } from 'lucide-react';
import { api, ApiError } from '../lib/api';
import { showToast } from '../lib/copy';
import { Banner, CheckRow, confirmAction, errText, Field, FieldGrid, FormSection, MiniTable, Select, Sheet, Skeleton, Tag, TextInput, TextLink } from './AdminUi';
import { Button } from './Button';
import { ListInput, ProviderPrefsForm, cleanPrefs, prefsSummary, type ProviderPrefs } from './AdminOpenRouter';
import { IconButton, cx } from './ui';

type Match = { families?: string[]; classes?: string[]; excludeFamilies?: string[]; slugRegex?: string };
export type RoutingRule = {
  name: string; description?: string; enabled?: boolean; purpose: 'chat' | 'code'; match: Match;
  channelId: string; backupChannelId?: string; providerPrefs?: ProviderPrefs | null;
};
type Chan = { id: string; name: string; upstreamType?: string; status?: string };
type State = {
  rules: RoutingRule[]; saved: boolean; channels: { openrouter?: string; openlux?: string }; template: RoutingRule[];
  detected: { openrouter: Chan[]; openlux: Chan[] }; classes: string[]; families: string[];
};
type Side = {
  action: string; upstreamName?: string; channelId?: string; channelName?: string; rule?: string; reason?: string;
  fallbackToOtherChannel?: boolean; provider?: ProviderPrefs | null; purposes: string[]; priority?: number;
};
type Item = { modelId: string; slug: string; family: string; class: string; familyOverridden?: boolean; chat: Side; code: Side; backup?: Side };
type Result = {
  dryRun: boolean; items: Item[]; summary: Record<string, number>; missing: { slug: string; side: string; channelName: string; rule?: string }[];
  notFound: string[]; channels: Record<string, { id: string; name: string }>; warnings: string[]; rulesSource: string;
};

export const CLASS_TEXT: Record<string, string> = { closed: tr('闭源'), 'open-cn': tr('国产开源'), 'open-other': tr('其它开源'), unknown: tr('未知') };
const ACTION: Record<string, string> = {
  create: tr('新建'), update: tr('更新'), unchanged: tr('不变'), kept_manual: tr('保留手动路由'), missing: tr('渠道里没有'), no_rule: tr('没有规则，不改'), delete: tr('删除'), stale: tr('多余，保留'),
};
/** 预览 / 应用结果的数量汇总，只列非 0 项 */
export function summaryText(s: Record<string, number>): string {
  const parts = (['create', 'update', 'delete', 'unchanged', 'kept_manual', 'missing', 'no_rule'] as const).filter(k => s[k]).map(k => `${ACTION[k]} ${s[k]}`);
  return parts.join(tr('，')) || tr('没有变化');
}
const list = (s: string) => s.split(/[,，\s]+/).map(x => x.trim().toLowerCase()).filter(Boolean);
const chanOptions = (chans: Chan[]) => [['$openrouter', tr('OpenRouter（按上面的选择）')], ['$openlux', tr('New API（按上面的选择）')], ...chans.map(c => [c.id, c.name] as const)] as [string, string][];
const chanName = (id: string | undefined, chans: Chan[]) => (id === '$openrouter' ? 'OpenRouter' : id === '$openlux' ? 'New API' : chans.find(c => c.id === id)?.name ?? '—');

function matchText(m: Match): string {
  const parts = [m.families?.length && m.families.join(tr('、')), m.classes?.length && m.classes.map(c => CLASS_TEXT[c] ?? c).join(tr('、')), m.slugRegex && `/${m.slugRegex}/`].filter(Boolean);
  return (parts.join(' + ') || tr('所有模型')) + (m.excludeFamilies?.length ? tr('，除了 {0}', m.excludeFamilies.join(tr('、'))) : '');
}

function RuleRow({ r, i, n, chans, classes, families, open, onOpen, onChange, onMove, onDelete }: {
  r: RoutingRule; i: number; n: number; chans: Chan[]; classes: string[]; families: string[]; open: boolean; onOpen: () => void;
  onChange: (p: Partial<RoutingRule>) => void; onMove: (d: -1 | 1) => void; onDelete: () => void;
}) {
  const m = r.match ?? {};
  const setM = (p: Partial<Match>) => onChange({ match: { ...m, ...p } });
  const off = r.enabled === false;
  return (
    <li className="border-t border-[var(--lx-border)] first:border-t-0">
      <div className="flex items-center gap-2 py-2">
        <button type="button" aria-expanded={open} onClick={onOpen} className="flex-1 min-w-0 flex items-center gap-3 text-left min-h-11 rounded-lg px-1 -mx-1 hover:bg-[var(--lx-hover)]">
          <ChevronDown size={16} className={cx('shrink-0 transition-transform text-[var(--lx-text-2)]', !open && '-rotate-90')} />
          <span className={cx('min-w-0', off && 'opacity-60')}>
            <span className="flex items-center gap-2 text-sm font-medium"><span className="truncate">{i + 1}. {r.name}</span><Tag>{r.purpose === 'chat' ? tr('日常对话') : tr('Code 与长任务')}</Tag>{off && <Tag>{tr('停用')}</Tag>}</span>
            <span className="block text-xs text-[var(--lx-text-2)] truncate">{matchText(m)} → {chanName(r.channelId, chans)}{r.backupChannelId && tr('，备用 {0}', chanName(r.backupChannelId, chans))}</span>
          </span>
        </button>
        <IconButton label={tr('上移')} disabled={i === 0} onClick={() => onMove(-1)}><ArrowUp size={15} /></IconButton>
        <IconButton label={tr('下移')} disabled={i === n - 1} onClick={() => onMove(1)}><ArrowDown size={15} /></IconButton>
        <IconButton label={tr('删除规则')} onClick={onDelete}><Trash2 size={15} /></IconButton>
      </div>
      {open && (
        <div className="flex flex-col gap-4 pb-5 pl-8 max-sm:pl-0">
          {r.description && <p className="text-[13px] text-[var(--lx-text-2)]">{r.description}</p>}
          <FieldGrid>
            <Field label={tr('规则名称')}><TextInput value={r.name} onChange={e => onChange({ name: e.target.value })} maxLength={60} /></Field>
            <Field label={tr('用途')}><Select value={r.purpose} onChange={e => onChange({ purpose: e.target.value as 'chat' | 'code' })} options={[['chat', tr('日常对话（含辅助调用）')], ['code', tr('Code 与长任务')]]} /></Field>
            <Field label={tr('使用渠道')}><Select value={r.channelId} onChange={e => onChange({ channelId: e.target.value })} options={chanOptions(chans)} /></Field>
            <Field label={tr('备用渠道')} help={tr('首选渠道全部失败后才用。')}><Select value={r.backupChannelId ?? ''} onChange={e => onChange({ backupChannelId: e.target.value })} options={[['', tr('无')], ...chanOptions(chans)]} /></Field>
            <Field label={tr('模型家族')} help={tr('用逗号分隔，留空不限。可用：{0}', families.join(', '))}><ListInput parse={list}value={m.families ?? []} onChange={v => setM({ families: v })} /></Field>
            <Field label={tr('排除家族')} optional><ListInput parse={list}value={m.excludeFamilies ?? []} onChange={v => setM({ excludeFamilies: v })} /></Field>
            <Field label={tr('模型名正则')} optional help={tr('例如 ^gpt- 匹配以 gpt- 开头的模型。')}><TextInput value={m.slugRegex ?? ''} onChange={e => setM({ slugRegex: e.target.value })} spellCheck={false} /></Field>
            <fieldset><legend className="text-[13px] font-medium mb-1.5">{tr('模型类别')}</legend>
              <div className="flex flex-wrap gap-x-4 gap-y-1.5">{classes.map(c => <label key={c} className="inline-flex items-center gap-2 text-sm min-h-7"><input type="checkbox" className="accent-[var(--lx-accent)]" checked={(m.classes ?? []).includes(c)} onChange={e => setM({ classes: e.target.checked ? [...(m.classes ?? []), c] : (m.classes ?? []).filter(x => x !== c) })} />{CLASS_TEXT[c] ?? c}</label>)}</div>
              <p className="text-xs text-[var(--lx-text-2)] mt-1">{tr('都不选就是不限。')}</p></fieldset>
          </FieldGrid>
          <CheckRow label={tr('启用这条规则')} checked={!off} onChange={enabled => onChange({ enabled })} />
          <details className="group"><summary className="cursor-pointer text-[13px] font-medium">{tr('OpenRouter 上游偏好')}<span className="font-normal text-[var(--lx-text-2)] ml-2">{prefsSummary(r.providerPrefs) || tr('不设置')}</span></summary>
            <div className="pt-3"><ProviderPrefsForm value={r.providerPrefs ?? {}} onChange={v => onChange({ providerPrefs: cleanPrefs(v) })} /></div></details>
        </div>
      )}
    </li>
  );
}

const SideCell = ({ s }: { s: Side }) => (
  <span title={[s.rule && tr('规则：{0}', s.rule), s.reason, s.upstreamName && tr('上游名：{0}', s.upstreamName), prefsSummary(s.provider)].filter(Boolean).join('\n')}>
    {s.channelName ?? '—'}<span className={cx('block text-xs', s.action === 'missing' ? 'text-[var(--lx-danger-text)]' : 'text-[var(--lx-text-2)]')}>{ACTION[s.action] ?? s.action}{s.fallbackToOtherChannel && tr('（换渠道）')}</span>
  </span>
);

export function RoutingRulesDialog({ channels, onClose, onDone, onSimpleSplit }: { channels: Chan[]; onClose: () => void; onDone: () => void; onSimpleSplit: () => void }) {
  const [st, setSt] = useState<State | null>(null);
  const [rules, setRules] = useState<RoutingRule[]>([]);
  const [map, setMap] = useState<{ openrouter: string; openlux: string }>({ openrouter: '', openlux: '' });
  const [prune, setPrune] = useState(false);
  const [fallback, setFallback] = useState(true);
  const [res, setRes] = useState<Result | null>(null);
  const [busy, setBusy] = useState('');
  const [err, setErr] = useState('');
  const [open, setOpen] = useState<number | null>(null);
  const [base, setBase] = useState('');
  const snap = (r: RoutingRule[], m: typeof map) => JSON.stringify([r, m]);
  const accept = (s: State) => { const m = { openrouter: s.channels.openrouter ?? '', openlux: s.channels.openlux ?? '' }; setSt(s); setRules(s.rules); setMap(m); setBase(snap(s.rules, m)); };
  useEffect(() => { api<State>('/platform/routing/rules').then(accept).catch(e => setErr(errText(e))); }, []);
  const dirty = !!st && (snap(rules, map) !== base || !st.saved);

  const edit = (fn: (rs: RoutingRule[]) => RoutingRule[]) => { setRules(fn); setRes(null); };
  const move = (i: number, d: -1 | 1) => { edit(rs => { const x = [...rs]; [x[i], x[i + d]] = [x[i + d], x[i]]; return x; }); setOpen(o => (o === i ? i + d : o === i + d ? i : o)); };
  const body = () => ({ rules, channels: { openrouter: map.openrouter || undefined, openlux: map.openlux || undefined }, prune, fallbackToOtherChannel: fallback });

  async function save() {
    setBusy('save'); setErr('');
    try { accept(await api<State>('/platform/routing/rules', 'PUT', { rules, channels: body().channels })); showToast(tr('规则已保存。应用后才会改动模型的路由'), 'ok'); } catch (e) { setErr(errText(e)); } finally { setBusy(''); }
  }
  async function run(apply: boolean) {
    if (apply && !(await confirmAction({ action: tr('应用规则'), target: tr('{0} 个模型', res?.items.length ?? 0), danger: false, effects: [summaryText(res?.summary ?? {}), tr('立即影响之后的请求。手动添加的路由不变。')] }))) return;
    setBusy(apply ? 'apply' : 'preview'); setErr('');
    try {
      const r = await api<Result>(`/platform/routing/rules/${apply ? 'apply' : 'preview'}`, 'POST', body());
      setRes(r);
      if (apply) { showToast(tr('已应用：{0}', summaryText(r.summary)), 'ok'); onDone(); }
    } catch (e) {
      const c = e instanceof ApiError && e.code === 'rules.channel_ambiguous' ? (e.data?.candidates as Chan[] | undefined) : undefined;
      setErr(errText(e) + (c ? tr('（可选：{0}）', c.map(x => x.name).join(tr('、'))) : ''));
    } finally { setBusy(''); }
  }

  return (
    <Sheet title={tr('分流规则')} subtitle={tr('从上到下匹配，同一用途用第一条匹配的规则。')} size="xl" onClose={onClose} dirty={!!st && snap(rules, map) !== base}
      footer={<>
        <Button size="sm" className="mr-auto" onClick={save} disabled={!!busy || !dirty}>{busy === 'save' ? tr('正在保存…') : tr('保存规则')}</Button>
        <Button size="sm" onClick={() => run(false)} disabled={!!busy || !rules.length}>{busy === 'preview' ? tr('正在预览…') : tr('预览')}</Button>
        <Button size="sm" variant="primary" onClick={() => run(true)} disabled={!!busy || !res?.dryRun} title={res ? undefined : tr('先预览，再应用')}>{busy === 'apply' ? tr('正在应用…') : tr('应用')}</Button>
      </>}>
      {err && <Banner tone="danger">{err}</Banner>}
      {!st && !err && <Skeleton className="h-40 w-full" />}
      {st && <>
        {!st.saved && <Banner tone="info">{tr('还没有保存过规则，下面是默认模板。')}</Banner>}
        <FormSection title={tr('渠道对应')} description={tr('规则里的 OpenRouter 和 New API 指哪个渠道。')}>
          <FieldGrid>{(['openrouter', 'openlux'] as const).map(k => {
            const det = st.detected[k];
            return <Field key={k} label={k === 'openrouter' ? 'OpenRouter' : 'New API'}><Select value={map[k]} onChange={e => { setMap({ ...map, [k]: e.target.value }); setRes(null); }}
              options={[['', det.length === 1 ? tr('自动（{0}）', det[0].name) : det.length === 0 ? tr('自动（没找到）') : tr('有 {0} 个候选，请选择', det.length)], ...channels.map(c => [c.id, c.name] as const)]} /></Field>;
          })}</FieldGrid>
        </FormSection>
        <FormSection title={tr('规则')}>
          {rules.length === 0 ? <p className="text-sm text-[var(--lx-text-2)]">{tr('没有规则。可以载入默认模板。')}</p> : (
            <ol className="flex flex-col">{rules.map((r, i) => (
              <RuleRow key={i} r={r} i={i} n={rules.length} chans={channels} classes={st.classes} families={st.families} open={open === i} onOpen={() => setOpen(open === i ? null : i)}
                onChange={p => edit(rs => rs.map((x, j) => (j === i ? { ...x, ...p } : x)))} onMove={d => move(i, d)} onDelete={() => { edit(rs => rs.filter((_, j) => j !== i)); setOpen(null); }} />
            ))}</ol>
          )}
          <div className="flex flex-wrap gap-2">
            <Button size="sm" onClick={() => { edit(rs => [...rs, { name: tr('新规则'), enabled: true, purpose: 'chat', match: {}, channelId: '$openrouter' }]); setOpen(rules.length); }}><Plus size={14} />{tr('添加规则')}</Button>
            <Button size="sm" variant="ghost" onClick={async () => { if (!rules.length || await confirmAction({ action: tr('载入默认模板'), target: tr('当前 {0} 条规则', rules.length), effects: [tr('当前规则会被替换，保存前不生效。')] })) { edit(() => st.template); setOpen(null); } }}>{tr('载入默认模板')}</Button>
            <TextLink className="self-center ml-auto" onClick={onSimpleSplit}>{tr('只想用两个渠道分工？')}</TextLink>
          </div>
        </FormSection>
        <FormSection title={tr('应用方式')}>
          <CheckRow label={tr('首选渠道里没有这个模型时，换另一个渠道')} help={tr('避免某个用途没有可用路由。')} checked={fallback} onChange={v => { setFallback(v); setRes(null); }} />
          <CheckRow label={tr('删除不再匹配的自动路由')} help={tr('手动添加的路由不会删除。')} checked={prune} onChange={v => { setPrune(v); setRes(null); }} />
        </FormSection>
        {res && <FormSection title={res.dryRun ? tr('预览') : tr('应用结果')} description={summaryText(res.summary)}>
          {res.warnings.map(w => <Banner key={w} tone="warning">{w}</Banner>)}
          {res.notFound.length > 0 && <Banner tone="warning" title={tr('不存在的模型：')}>{res.notFound.join(tr('、'))}</Banner>}
          <MiniTable label={tr('预览')} head={[tr('模型'), tr('日常对话'), tr('Code 与长任务'), tr('备用')]} rows={res.items.map(it => [
            <span key="m">{it.slug}<span className="block text-xs text-[var(--lx-text-2)]">{it.family} · {CLASS_TEXT[it.class] ?? it.class}</span></span>, <SideCell key="a" s={it.chat} />, <SideCell key="b" s={it.code} />, it.backup ? <SideCell key="c" s={it.backup} /> : '—',
          ])} />
        </FormSection>}
      </>}
    </Sheet>
  );
}
