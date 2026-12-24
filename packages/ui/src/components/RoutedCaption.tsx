import { tr } from '../i18n';
import { Route } from 'lucide-react';
import type { Routed } from '../lib/tree';

const slotName: Record<string, string> = { fast: tr('快速'), standard: tr('日常'), strong: tr('强推理'), code: tr('编程'), vision: tr('看图') };

/** 混合模式回答下方的一行小字：本条实际由哪个模型回答、为什么 */
export function RoutedCaption({ r, name = tr('混合模式') }: { r: Routed; name?: string }) {
  return (
    <div className="flex items-center gap-1.5 text-xs text-[var(--lx-text-3)]" title={tr('槽位：{0}', slotName[r.slot] ?? r.slot)}>
      <Route size={12} className="shrink-0" aria-hidden />
      <span className="min-w-0 truncate">{name}{tr(' · 由 ')}{r.displayName}{tr(' 回答 · ')}{r.reason}</span>
    </div>
  );
}
