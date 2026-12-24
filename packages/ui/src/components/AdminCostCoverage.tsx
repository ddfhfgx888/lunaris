// 上游实际花费的读取情况：从概览、收入与成本打开的抽屉。
// 数据来自 GET /platform/revenue/cost-coverage?from=&to=；“重新读取”调用 POST /platform/channels/{id}/upstream/costs/sync?days=N。
import { tr } from '../i18n';
import { useState } from 'react';
import { api } from '../lib/api';
import { showToast } from '../lib/copy';
import { day, nf } from './AdminRevenue';
import { Banner, count, errText, FilterSelect, Loaded, MiniTable, moneyBrief, percent, Segmented, Sheet, SheetSection, StatRow, StatTile, Tag, useData, When } from './AdminUi';
import { Button } from './Button';

type Reason = { reason: string; label: string; group: 'supported' | 'excluded'; count: number; consumedAmount: number; estimateAmount: number; suggestion: string; fixable: boolean };
type Summary = { total: number; supported: number; matched: number; unmatched: number; coverage: number | null; excluded: number; unsupported: number; free: number; pending: number; unmatchedEstimateAmount: number };
type Chan = Summary & {
  channelId: string; channelName: string; upstreamType: string; costSupported: boolean; canResync: boolean; hasAdminToken: boolean; hasUserId: boolean; status: string;
  lastCostResult?: { at?: string; error?: string; note?: string; matched?: number; unmatched?: number } | null;
  reasons: { reason: string; label: string; group: string; count: number }[];
};
type Item = { channelId: string; channelName: string; upstreamType: string; model: string; reason: string; label: string; group: string; count: number; estimateAmount: number; suggestion: string; fixable: boolean };
type Coverage = { from: string; to: string; summary: Summary; reasons: Reason[]; channels: Chan[]; items: Item[]; note: string };

const TYPE: Record<string, string> = { newapi: 'New API', oneapi: 'One API', openrouter: 'OpenRouter', openai: tr('OpenAI 兼容') };

/** days：统计最近几天（默认 7）。 */
export function CostCoverageDialog({ onClose, days: initDays = 7 }: { onClose: () => void; days?: number }) {
  const [days, setDays] = useState(String(initDays));
  const to = new Date(), from = new Date(Date.now() - (Number(days) - 1) * 86400000);
  const state = useData<Coverage>(`/platform/revenue/cost-coverage?from=${day(from)}&to=${day(to)}`);
  const [busy, setBusy] = useState('');
  const [err, setErr] = useState('');
  const [syncDays, setSyncDays] = useState('7');
  const [tab, setTab] = useState<'supported' | 'excluded'>('supported');

  const resync = async (c: Chan) => {
    setBusy(c.channelId); setErr('');
    try {
      const r = await api<{ matched: number; unmatched: number; pending: number; note?: string }>(`/platform/channels/${c.channelId}/upstream/costs/sync?days=${syncDays}`, 'POST');
      showToast(tr('{0}：补回 {1} 条，还有 {2} 条没读到', c.channelName, r.matched, r.unmatched), 'ok');
    } catch (e) { setErr(errText(e, tr('重新读取失败'))); } finally { setBusy(''); state.reload(); }
  };
  return (
    <Sheet title={tr('上游实际花费')} subtitle={tr('读到的越多，成本和利润越准。没读到的用估算。')} size="xl" onClose={onClose}>
      <div className="flex flex-wrap items-center gap-2">
        <Segmented label={tr('时间范围')} value={days} onChange={setDays} items={[['1', tr('今天')], ['7', tr('近 7 天')], ['30', tr('近 30 天')]]} />
        <span className="ml-auto"><FilterSelect label={tr('重新读取')} value={syncDays} onChange={setSyncDays} options={['1', '3', '7', '14', '30'].map(n => [n, tr('最近 {0} 天', n)] as const)} /></span>
      </div>
      {err && <Banner tone="danger">{err}</Banner>}
      <Loaded state={state} lines={8}>{d => <>
        <StatRow>
          <StatTile label={tr('已读到')} value={percent(d.summary.coverage)} sub={tr('{0} / {1} 条', nf(d.summary.matched), nf(d.summary.supported))} />
          <StatTile label={tr('还没读到')} value={count(d.summary.unmatched)} unit={tr('条')} sub={tr('估算成本 {0}', moneyBrief(d.summary.unmatchedEstimateAmount))} />
          <StatTile label={tr('不支持读取')} value={count(d.summary.unsupported)} unit={tr('条')} sub={tr('不计入比例')} />
          <StatTile label={tr('0 元记录')} value={count(d.summary.free)} unit={tr('条')} sub={tr('不计入比例')} />
        </StatRow>
        {d.reasons.length > 0 && <SheetSection title={tr('原因与建议')}>
          <ul className="flex flex-col">
            {d.reasons.map(r => (
              <li key={r.reason} className="py-2.5 border-t border-[var(--lx-border)] first:border-t-0">
                <div className="flex flex-wrap items-center gap-2 text-sm"><span className="font-medium">{r.label}</span>{r.group !== 'supported' && <Tag>{tr('不计入比例')}</Tag>}{r.fixable && <Tag>{tr('可重新读取')}</Tag>}
                  <span className="ml-auto lx-num text-[var(--lx-text-2)]">{tr('{0} 条', count(r.count))}{r.estimateAmount > 0 && tr('，估算 {0}', moneyBrief(r.estimateAmount))}</span></div>
                <p className="text-[13px] text-[var(--lx-text-2)] mt-0.5 leading-relaxed">{r.suggestion}</p>
              </li>
            ))}
          </ul>
        </SheetSection>}
        {d.channels.length > 0 && <SheetSection title={tr('按渠道')}>
          <MiniTable label={tr('按渠道')} head={[tr('渠道'), { text: tr('已读到'), right: true }, { text: tr('没读到'), right: true }, { text: tr('不支持'), right: true }, tr('上次读取'), '']}
            rows={d.channels.map(c => [
              <span key="n">{c.channelName}{c.status === 'disabled' && <span className="text-[var(--lx-text-2)]">{tr('（已停用）')}</span>}<span className="block text-xs text-[var(--lx-text-2)]">{TYPE[c.upstreamType] ?? c.upstreamType}{(c.upstreamType === 'newapi' || c.upstreamType === 'oneapi') && !(c.hasAdminToken && c.hasUserId) && tr('，缺少管理令牌或用户 ID')}</span></span>,
              c.costSupported ? percent(c.coverage) : '—', count(c.unmatched), count(c.unsupported),
              <span key="l"><When at={c.lastCostResult?.at} />{c.lastCostResult?.error && <span className="block text-xs text-[var(--lx-danger-text)] max-w-[220px] break-words">{c.lastCostResult.error}</span>}</span>,
              c.canResync && c.costSupported ? <Button key="b" size="sm" onClick={() => resync(c)} disabled={!!busy}>{busy === c.channelId ? tr('正在读取…') : tr('重新读取')}</Button> : null,
            ])} />
        </SheetSection>}
        {d.items.length > 0 && <SheetSection title={tr('明细')} actions={<Segmented label={tr('明细范围')} value={tab} onChange={setTab} items={[['supported', tr('计入比例')], ['excluded', tr('不计入')]]} />}>
          <MiniTable label={tr('明细')} empty={tr('没有记录')} head={[tr('渠道'), tr('模型'), tr('原因'), { text: tr('数量'), right: true }]} rows={d.items.filter(i => i.group === tab).map(i => [i.channelName, i.model, <span key="r" title={i.suggestion}>{i.label}</span>, count(i.count)])} />
        </SheetSection>}
      </>}</Loaded>
    </Sheet>
  );
}
