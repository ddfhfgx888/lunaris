// 管理后台 → 路由：线路与分组；按用途分流（用途判断、分流规则、按两个渠道批量分流）。
import { tr } from '../i18n';
import { useState } from 'react';
import { useSubPage } from '../lib/adminNav';
import { AutoSplitDialog, RoutingPurposeCard } from './AdminOpenRouter';
import { RouteGroupsAdmin } from './AdminRouteGroups';
import { RoutingRulesDialog } from './AdminRoutingRules';
import { DangerRow, Section, Tabs, useData } from './AdminUi';
import { Button } from './Button';

type Chan = { id: string; name: string; upstreamType?: string; status?: string };
type Model = { id: string; slug: string; displayName: string; capabilities: string[] };

function Purposes() {
  const chans = useData<{ data: Chan[] }>('/platform/channels');
  const models = useData<{ data: Model[] }>('/platform/models');
  const [open, setOpen] = useState<'rules' | 'split' | null>(null);
  const channels = chans.data?.data ?? [];
  const done = () => { chans.reload(); models.reload(); };
  return (
    <>
      <Section title={tr('怎么判断用途')} description={tr('每次请求按用途选路由。Code 会话、使用工具的长任务算“Code 与长任务”，起标题和做摘要算“辅助调用”，其余算“日常对话”。')}><RoutingPurposeCard /></Section>
      <Section title={tr('批量设置模型的路由')} description={tr('给模型按用途配置渠道。手动添加的路由不会被改动，应用前可以预览。')}>
        <div className="flex flex-col divide-y divide-[var(--lx-border)] [&>*]:py-3 -my-3">
          <DangerRow title={tr('分流规则')} help={tr('按模型家族和类别决定走哪个渠道，适合模型多、要长期维护的情况。')} action={<Button size="sm" disabled={!chans.data} onClick={() => setOpen('rules')}>{tr('编辑规则')}</Button>} />
          <DangerRow title={tr('两个渠道分工')} help={tr('选一个日常渠道和一个长任务渠道，一次给多个模型配好。')} action={<Button size="sm" disabled={!models.data || !chans.data} onClick={() => setOpen('split')}>{tr('开始设置')}</Button>} />
        </div>
      </Section>
      {open === 'rules' && <RoutingRulesDialog channels={channels} onClose={() => setOpen(null)} onDone={done} onSimpleSplit={() => setOpen('split')} />}
      {open === 'split' && <AutoSplitDialog channels={channels} models={models.data?.data ?? []} onClose={() => setOpen(null)} onDone={done} />}
    </>
  );
}

export function RoutingAdmin() {
  const [sub, setSub] = useSubPage(['groups', 'purposes'] as const);
  return (
    <>
      <Tabs label={tr('路由')} value={sub} onChange={setSub} items={[{ id: 'groups', label: tr('线路与分组') }, { id: 'purposes', label: tr('按用途分流') }]} />
      {sub === 'groups' ? <RouteGroupsAdmin /> : <Purposes />}
    </>
  );
}
