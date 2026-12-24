// 管理后台 → 渠道与模型 → 按官方价填写：从厂商官网价的公开汇总表预览差异，按“只补空 / 覆盖”写入模型单价。
import { tr } from '../i18n';
import { useEffect, useState } from 'react';
import { api } from '../lib/api';
import { showToast } from '../lib/copy';
import { PriceText } from './AdminChannels';
import { Banner, CheckRow, confirmAction, count, errText, FormSection, KeyValue, MiniTable, Segmented, Sheet, Skeleton, StatusBadge, When } from './AdminUi';
import { Button } from './Button';

type P = { inputPerM: number; outputPerM: number; cacheReadPerM?: number | null; cacheWritePerM?: number | null; unitPrice?: number };
type Row = {
  id: string; slug: string; displayName: string; kind: string; enabled: boolean; matchedName: string; current: P; official: P;
  diff: { inputPerM: number; outputPerM: number; inputPct: number | null; outputPct: number | null };
  changed: boolean; action: 'update' | 'unchanged'; fields: string[]; priceSource: string; referenceSource: string; unpriced: boolean;
};
type Missing = { id: string; slug: string; displayName: string; kind: string; enabled: boolean; unpriced: boolean; reason: string };
type Table = { updatedAt: string | null; lastAttemptAt: string | null; count: number; label: string; sources: { name: string; ok: boolean; count: number; error?: string }[] };
type Resp = { dryRun: boolean; mode: string; currency: string; usdRate: number; usdRateMode: string; priceTable: Table; data: Row[]; missing: Missing[]; summary: { total: number; update: number; unchanged: number; missing: number } };

const KIND: Record<string, string> = { chat: tr('对话'), image: tr('图片'), video: tr('视频'), speech: tr('朗读'), transcribe: tr('听写') };
const pct = (v: number | null) => (v == null ? '—' : `${v > 0 ? '+' : ''}${(v * 100).toFixed(1)}%`);

export function OfficialPriceDialog({ onClose, onDone }: { onClose: () => void; onDone: () => void }) {
  const [mode, setMode] = useState<'fill' | 'overwrite'>('fill');
  const [pv, setPv] = useState<Resp | null>(null);
  const [busy, setBusy] = useState('');
  const [err, setErr] = useState('');
  const [onlyChanged, setOnlyChanged] = useState(true);

  async function load(m: 'fill' | 'overwrite') {
    setBusy('load'); setErr('');
    try { setPv(await api<Resp>('/platform/models/prices/official', 'POST', { mode: m, dryRun: true })); } catch (e) { setErr(errText(e)); } finally { setBusy(''); }
  }
  useEffect(() => { void load(mode); }, [mode]);
  async function refreshTable() {
    setBusy('table'); setErr('');
    try { const t = await api<Table>('/platform/models/prices/table/refresh', 'POST'); showToast(tr('价格表已更新，共 {0} 个模型', count(t.count)), 'ok'); await load(mode); } catch (e) { setErr(errText(e)); setBusy(''); }
  }
  async function apply() {
    const n = pv!.summary.update;
    if (!(await confirmAction({ action: mode === 'overwrite' ? tr('改成官方价') : tr('填写官方价'), target: tr('{0} 个模型', n), danger: mode === 'overwrite', effects: [tr('用户之后按新价格扣费，已有余额不变。')] }))) return;
    setBusy('apply'); setErr('');
    try { const r = await api<Resp>('/platform/models/prices/official', 'POST', { mode, dryRun: false }); showToast(tr('已更新 {0} 个模型的价格', r.summary.update), 'ok'); onDone(); await load(mode); } catch (e) { setErr(errText(e)); setBusy(''); }
  }
  const rows = (pv?.data ?? []).filter(r => !onlyChanged || r.changed);
  const t = pv?.priceTable;
  return (
    <Sheet title={tr('按官方价填写')} subtitle={tr('用模型厂商的官方标价设置用户价格。')} size="xl" onClose={onClose}
      footer={<><span className="mr-auto text-[13px] text-[var(--lx-text-2)]">{pv && tr('会更新 {0} 个，不变 {1} 个，要手动填 {2} 个', pv.summary.update, pv.summary.unchanged, pv.summary.missing)}</span><Button size="sm" variant="ghost" onClick={onClose}>{tr('关闭')}</Button><Button size="sm" variant="primary" disabled={!!busy || !pv?.summary.update} onClick={apply}>{busy === 'apply' ? tr('正在更新…') : tr('更新 {0} 个模型', pv?.summary.update ?? 0)}</Button></>}>
      {err && <Banner tone="danger">{err}</Banner>}
      <Segmented label={tr('范围')} value={mode} onChange={setMode} items={[['fill', tr('只填还没定价的')], ['overwrite', tr('全部改成官方价')]]} />
      {pv && t && <KeyValue items={[
        [tr('价格表'), <span key="t">{t.count ? tr('{0} 个模型，更新于 ', count(t.count)) : tr('还没有数据 ')}{t.updatedAt && <When at={t.updatedAt} />} <button type="button" className="underline underline-offset-2 ml-1" disabled={!!busy} onClick={refreshTable}>{busy === 'table' ? tr('正在更新…') : tr('现在更新')}</button></span>],
        [tr('汇率'), tr('1 美元 = {0} {1}（{2}）', pv.usdRate, pv.currency, pv.usdRateMode === 'auto' ? tr('实时') : tr('固定'))],
      ]} />}
      {!pv && !err && <Skeleton className="h-40 w-full" />}
      {pv && <FormSection title={tr('价格对比')} description={tr('单位：每百万 token。')}>
        <CheckRow label={tr('只看会变的')} checked={onlyChanged} onChange={setOnlyChanged} />
        <MiniTable label={tr('价格对比')} empty={pv.data.length ? tr('没有要更新的模型') : tr('价格表里没有匹配的模型')} head={[tr('模型'), tr('现在'), tr('官方价'), { text: tr('变化'), right: true }]} rows={rows.map(r => [
          <span key="m" title={r.matchedName !== r.slug ? tr('按 {0} 匹配', r.matchedName) : undefined}>{r.slug}{!r.enabled && <span className="block text-xs text-[var(--lx-text-2)]">{tr('已停用')}</span>}</span>,
          <PriceText key="c" p={r.current} />, <PriceText key="o" p={r.official} />, r.unpriced ? tr('新定价') : !r.changed ? tr('不变') : <span key="d" className="lx-num"><span className="block">{pct(r.diff.inputPct)}</span><span className="block">{pct(r.diff.outputPct)}</span></span>,
        ])} />
      </FormSection>}
      {!!pv?.missing.length && <FormSection title={tr('要手动填写')} description={tr('没有官方标价，或者按张、按次计价。请在模型里填写价格。')}>
        <MiniTable label={tr('要手动填写')} head={[tr('模型'), tr('类型'), tr('状态')]} rows={pv.missing.map(m => [m.slug, KIND[m.kind] ?? m.kind, <StatusBadge key="s" tone={m.unpriced ? 'warning' : 'neutral'}>{m.unpriced ? tr('未定价') : tr('已有价格')}</StatusBadge>])} />
      </FormSection>}
    </Sheet>
  );
}
