// 管理后台 → 功能：联网搜索服务、代码沙箱、平台技能。
import { tr } from '../i18n';
import { useRef, useState } from 'react';
import { Plus, Upload } from 'lucide-react';
import { api, apiUpload } from '../lib/api';
import { showToast } from '../lib/copy';
import {
  Banner, CheckRow, confirmAction, Copyable, count, DataTable, errText, Field, FieldGrid, Loaded, NumberInput, PageActions, RowMenu, runAction, SaveRow, Section, Select, Sheet,
  StatusBadge, TextInput, useData, useDraft, When, type Column,
} from './AdminUi';
import { Button } from './Button';

// ---------- 联网搜索 ----------

type Provider = { id: string; name: string; type: string; usedToday: number; dailyLimit: number; enabled: boolean };
const PROVIDER: Record<string, string> = { tavily: 'Tavily', brave: 'Brave Search', searxng: tr('SearXNG（自部署）') };
const blankProvider = { type: 'tavily', name: '', baseUrl: '', key: '', dailyLimit: '0' };

function AddProvider({ onClose, onDone }: { onClose: () => void; onDone: () => void }) {
  const [f, setF] = useState(blankProvider);
  const [err, setErr] = useState('');
  const [busy, setBusy] = useState(false);
  const set = (p: Partial<typeof f>) => setF(x => ({ ...x, ...p }));
  const self = f.type === 'searxng';
  async function save() {
    setErr(''); setBusy(true);
    try {
      await api('/platform/search-providers', 'POST', { type: f.type, name: f.name, baseUrl: f.baseUrl, keys: f.key && !self ? [f.key] : [], dailyLimit: Number(f.dailyLimit) });
      showToast(tr('已添加'), 'ok'); onDone();
    } catch (x) { setErr(errText(x)); setBusy(false); }
  }
  return (
    <Sheet title={tr('添加搜索服务')} onClose={onClose} onSubmit={save} dirty={!busy && JSON.stringify(f) !== JSON.stringify(blankProvider)}
      footer={<><Button size="sm" variant="ghost" onClick={onClose}>{tr('取消')}</Button><Button size="sm" variant="primary" type="submit" disabled={busy}>{tr('添加')}</Button></>}>
      <Field label={tr('服务')}><Select value={f.type} onChange={e => set({ type: e.target.value })} options={Object.entries(PROVIDER)} /></Field>
      <Field label={tr('名称')} optional help={tr('只在后台显示。')}><TextInput value={f.name} onChange={e => set({ name: e.target.value })} /></Field>
      <Field label={tr('服务地址')} required={self} optional={!self} help={self ? undefined : tr('留空使用官方地址。')}><TextInput value={f.baseUrl} onChange={e => set({ baseUrl: e.target.value })} required={self} placeholder="https://" /></Field>
      {!self && <Field label={tr('API 密钥')} required help={tr('加密保存，之后不再显示。')}><TextInput type="password" autoComplete="new-password" value={f.key} onChange={e => set({ key: e.target.value })} required /></Field>}
      <Field label={tr('每日上限')} help={tr('全平台每天最多调用的次数，0 表示不限。')}><NumberInput unit={tr('次')} min={0} value={f.dailyLimit} onChange={e => set({ dailyLimit: e.target.value })} /></Field>
      {err && <Banner tone="danger">{err}</Banner>}
    </Sheet>
  );
}

export function SearchProviders() {
  const { data, err, loading, reload } = useData<{ data: Provider[] }>('/platform/search-providers');
  const [adding, setAdding] = useState(false);
  const others = (p: Provider) => (data?.data ?? []).filter(x => x.enabled && x.id !== p.id).length;
  const lastOne = (p: Provider) => p.enabled && others(p) === 0;
  const effect = (p: Provider) => (lastOne(p) ? tr('没有其它已启用的搜索服务，用户将无法联网搜索。') : tr('搜索会改用其它已启用的服务。'));
  async function toggle(p: Provider) {
    if (p.enabled && !(await confirmAction({ action: tr('停用搜索服务'), target: p.name || PROVIDER[p.type], effects: [effect(p)] }))) return;
    if (await runAction(() => api(`/platform/search-providers/${p.id}`, 'PATCH', { enabled: !p.enabled }), p.enabled ? tr('已停用') : tr('已启用'))) reload();
  }
  async function remove(p: Provider) {
    if (!(await confirmAction({ action: tr('删除搜索服务'), target: p.name || PROVIDER[p.type], effects: [tr('保存的密钥会一起删除。'), ...(p.enabled ? [effect(p)] : [])] }))) return;
    if (await runAction(() => api(`/platform/search-providers/${p.id}`, 'DELETE'), tr('已删除'))) reload();
  }
  const columns: Column<Provider>[] = [
    { key: 'name', header: tr('名称'), mobile: 'title', cell: p => <span className="font-medium">{p.name || PROVIDER[p.type]}</span> },
    { key: 'type', header: tr('服务'), cell: p => PROVIDER[p.type] ?? p.type },
    { key: 'used', header: tr('今日调用'), align: 'right', cell: p => <>{count(p.usedToday)}<span className="text-[var(--lx-text-2)]"> / {p.dailyLimit ? count(p.dailyLimit) : tr('不限')}</span></> },
    { key: 'state', header: tr('状态'), mobile: 'badge', cell: p => <StatusBadge tone={p.enabled ? 'success' : 'neutral'}>{p.enabled ? tr('已启用') : tr('已停用')}</StatusBadge> },
  ];
  return (
    <>
      <PageActions><Button size="sm" variant="primary" onClick={() => setAdding(true)}><Plus size={15} />{tr('添加搜索服务')}</Button></PageActions>
      <Section flush className="overflow-hidden">
        <DataTable label={tr('搜索服务')} columns={columns} rows={data?.data} rowKey={p => p.id} loading={loading} error={err} onRetry={reload}
          empty={{ title: tr('还没有搜索服务'), hint: tr('添加并启用后，用户的输入框会出现“搜索”开关。') }}
          rowActions={p => <RowMenu items={[{ label: p.enabled ? tr('停用') : tr('启用'), onClick: () => toggle(p), danger: p.enabled }, { label: tr('删除'), danger: true, onClick: () => remove(p) }]} />} />
      </Section>
      {adding && <AddProvider onClose={() => setAdding(false)} onDone={() => { setAdding(false); reload(); }} />}
    </>
  );
}

// ---------- 代码沙箱 ----------

type SandboxNode = { id: string; name: string; endpoint: string; enabled: boolean; status: string; lastError?: string; running: number; sleeping: number; maxSandboxes: number; lastCheckedAt?: string | null };
type Box = { id: string; user: string; node: string; status: string; memMB: number; lastUsedAt?: string | null };

function AddNode({ onClose, onDone }: { onClose: () => void; onDone: (m: { name: string; token: string }) => void }) {
  const [f, setF] = useState({ name: '', endpoint: '', max: '15' });
  const [err, setErr] = useState('');
  const [busy, setBusy] = useState(false);
  const set = (p: Partial<typeof f>) => setF(x => ({ ...x, ...p }));
  async function save() {
    setErr(''); setBusy(true);
    try {
      const r = await api<{ token: string }>('/platform/sandbox-nodes', 'POST', { name: f.name, endpoint: f.endpoint, maxSandboxes: Number(f.max) });
      onDone({ name: f.name, token: r.token });
    } catch (x) { setErr(errText(x)); setBusy(false); }
  }
  return (
    <Sheet title={tr('添加沙箱节点')} onClose={onClose} onSubmit={save} dirty={!busy && !!(f.name || f.endpoint)}
      footer={<><Button size="sm" variant="ghost" onClick={onClose}>{tr('取消')}</Button><Button size="sm" variant="primary" type="submit" disabled={busy}>{tr('添加节点')}</Button></>}>
      <Field label={tr('名称')} required><TextInput value={f.name} onChange={e => set({ name: e.target.value })} required autoFocus /></Field>
      <Field label={tr('节点地址')} required help={tr('节点程序的内网地址，不要暴露到公网。')}><TextInput placeholder="http://192.0.2.10:7070" value={f.endpoint} onChange={e => set({ endpoint: e.target.value })} required /></Field>
      <Field label={tr('最多同时存在')}><NumberInput unit={tr('个沙箱')} min={1} value={f.max} onChange={e => set({ max: e.target.value })} /></Field>
      {err && <Banner tone="danger">{err}</Banner>}
    </Sheet>
  );
}

function SandboxSpec() {
  const cfg = useData<{ sandbox?: { image?: string; memMB?: number; network?: boolean } }>('/platform/settings');
  const v = cfg.data?.sandbox;
  const d = useDraft(cfg.data ? { image: v?.image ?? '', memMB: String(v?.memMB ?? 512), network: !!v?.network } : null);
  const [saving, setSaving] = useState(false);
  async function save() {
    if (!d.v) return;
    setSaving(true);
    if (await runAction(() => api('/platform/settings/sandbox', 'PUT', { image: d.v!.image, memMB: Number(d.v!.memMB), network: d.v!.network }), tr('已保存，沙箱下次使用时生效'))) d.commit();
    setSaving(false);
  }
  return (
    <Section title={tr('容器规格')} description={tr('保存后，已有沙箱会在下次使用时按新规格重建，用户文件会保留。')}>
      <Loaded state={cfg} lines={3}>{() => d.v && (
        <form className="flex flex-col gap-4 max-w-2xl" onSubmit={e => { e.preventDefault(); void save(); }}>
          <FieldGrid>
            <Field label={tr('镜像')} optional help={tr('留空使用节点自带的镜像。')}><TextInput value={d.v.image} onChange={e => d.set({ image: e.target.value })} /></Field>
            <Field label={tr('内存')} help={tr('128 到 4096 之间。')}><NumberInput unit="MB" min={128} max={4096} value={d.v.memMB} onChange={e => d.set({ memMB: e.target.value })} /></Field>
          </FieldGrid>
          <CheckRow label={tr('允许访问外网')} help={tr('只能访问公网地址，内网始终被屏蔽。')} checked={d.v.network} onChange={network => d.set({ network })} />
          <SaveRow dirty={d.dirty} saving={saving} onReset={d.reset} />
        </form>
      )}</Loaded>
    </Section>
  );
}

export function SandboxAdmin() {
  const nodes = useData<{ data: SandboxNode[] }>('/platform/sandbox-nodes');
  const boxes = useData<{ data: Box[] }>('/platform/sandboxes');
  const [adding, setAdding] = useState(false);
  const [made, setMade] = useState<{ name: string; token: string } | null>(null);
  const reloadAll = () => { nodes.reload(); boxes.reload(); };
  const act = async (fn: () => Promise<unknown>, ok?: string) => { await runAction(fn, ok); reloadAll(); };

  const nodeCols: Column<SandboxNode>[] = [
    { key: 'name', header: tr('节点'), mobile: 'title', cell: n => <><div className="font-medium">{n.name}</div><div className="text-xs text-[var(--lx-text-2)] font-mono font-normal">{n.endpoint}</div></> },
    { key: 'use', header: tr('运行 / 休眠 / 上限'), align: 'right', cell: n => `${n.running} / ${n.sleeping} / ${n.maxSandboxes}` },
    { key: 'at', header: tr('最近检测'), cell: n => <When at={n.lastCheckedAt} /> },
    { key: 'state', header: tr('状态'), mobile: 'badge', cell: n => (
      <StatusBadge title={n.lastError || undefined} tone={!n.enabled ? 'neutral' : n.status === 'ok' ? 'success' : n.status === 'down' ? 'danger' : 'warning'}>
        {!n.enabled ? tr('已停用') : n.status === 'ok' ? tr('正常') : n.status === 'down' ? tr('连不上') : tr('未检测')}
      </StatusBadge>) },
  ];
  const boxCols: Column<Box>[] = [
    { key: 'user', header: tr('用户'), mobile: 'title', cell: b => b.user },
    { key: 'node', header: tr('节点'), cell: b => b.node },
    { key: 'mem', header: tr('内存'), align: 'right', cell: b => `${b.memMB} MB` },
    { key: 'at', header: tr('最近使用'), cell: b => <When at={b.lastUsedAt} /> },
    { key: 'state', header: tr('状态'), mobile: 'badge', cell: b => <StatusBadge tone={b.status === 'running' ? 'success' : 'neutral'}>{b.status === 'running' ? tr('运行中') : tr('休眠')}</StatusBadge> },
  ];
  return (
    <>
      <PageActions><Button size="sm" variant="primary" onClick={() => setAdding(true)}><Plus size={15} />{tr('添加节点')}</Button></PageActions>
      {nodes.data?.data.filter(n => n.enabled && n.status === 'down').map(n => <Banner key={n.id} tone="danger" title={tr('节点“{0}”连不上。', n.name)}>{n.lastError}</Banner>)}
      <Section title={tr('节点')} flush>
        <DataTable label={tr('节点')} columns={nodeCols} rows={nodes.data?.data} rowKey={n => n.id} loading={nodes.loading} error={nodes.err} onRetry={nodes.reload}
          rowTone={n => (n.enabled && n.status === 'down' ? 'danger' : undefined)}
          empty={{ title: tr('还没有节点'), hint: tr('添加并启动节点后，用户的输入框会出现“沙箱”开关。') }}
          rowActions={n => <RowMenu items={[
            { label: tr('检测连接'), onClick: () => act(() => api(`/platform/sandbox-nodes/${n.id}/test`, 'POST'), tr('检测完成')) },
            { label: n.enabled ? tr('停用') : tr('启用'), danger: n.enabled, onClick: async () => { if (!n.enabled || await confirmAction({ action: tr('停用节点'), target: n.name, effects: [tr('新沙箱不再分配到这里。没有其它可用节点时，用户无法使用沙箱。')] })) await act(() => api(`/platform/sandbox-nodes/${n.id}`, 'PATCH', { enabled: !n.enabled })); } },
            { label: tr('删除节点'), danger: true, onClick: async () => { if (await confirmAction({ action: tr('删除节点'), target: n.name, effects: [tr('这个节点上的沙箱记录会一起清除。')] })) await act(() => api(`/platform/sandbox-nodes/${n.id}`, 'DELETE'), tr('已删除')); } },
          ]} />} />
      </Section>
      <Section title={tr('正在使用的沙箱')} flush>
        <DataTable label={tr('正在使用的沙箱')} columns={boxCols} rows={boxes.data?.data} rowKey={b => b.id} loading={boxes.loading} error={boxes.err} onRetry={boxes.reload}
          empty={{ title: tr('现在没有沙箱') }}
          rowActions={b => <RowMenu items={[{ label: tr('强制回收'), danger: true, onClick: async () => { if (await confirmAction({ action: tr('强制回收'), target: tr('{0} 的沙箱', b.user), effects: [tr('正在运行的程序会被中断，容器被删除。'), tr('用户放在 /workspace 的文件会保留。')] })) await act(() => api(`/platform/sandboxes/${b.id}/reclaim`, 'POST'), tr('已回收')); } }]} />} />
      </Section>
      <SandboxSpec />
      {adding && <AddNode onClose={() => setAdding(false)} onDone={m => { setAdding(false); setMade(m); reloadAll(); }} />}
      {made && (
        <Sheet title={tr('节点已添加')} subtitle={made.name} onClose={() => setMade(null)} footer={<Button size="sm" variant="primary" onClick={() => setMade(null)}>{tr('我已保存')}</Button>}>
          <Banner tone="warning" title={tr('令牌只显示这一次。')}>{tr('在节点上运行 infra/sandbox/install.sh，并把它传进去。')}</Banner>
          <Field label={tr('节点令牌')}><Copyable text={made.token} /></Field>
        </Sheet>
      )}
    </>
  );
}

// ---------- 平台技能 ----------

type Skill = { id: string; name: string; description: string; version: number | string; scope: string };

export function PlatformSkills() {
  const { data, err, loading, reload } = useData<{ data: Skill[] }>('/skills');
  const input = useRef<HTMLInputElement>(null);
  const [busy, setBusy] = useState(false);
  async function upload(e: React.ChangeEvent<HTMLInputElement>) {
    const file = e.target.files?.[0]; e.target.value = '';
    if (!file) return;
    const fd = new FormData(); fd.append('file', file);
    setBusy(true);
    try { const d = await apiUpload('/platform/skills', fd); showToast(tr('已发布“{0}”', d.name), 'ok'); reload(); } catch (x) { showToast(errText(x, tr('上传失败')), 'err'); } finally { setBusy(false); }
  }
  const columns: Column<Skill>[] = [
    { key: 'name', header: tr('名称'), mobile: 'title', cell: k => <span className="font-medium">{k.name}</span> },
    { key: 'desc', header: tr('说明'), wrap: true, cell: k => <span className="text-[var(--lx-text-2)] line-clamp-2">{k.description}</span> },
    { key: 'ver', header: tr('版本'), align: 'right', cell: k => `v${k.version}` },
  ];
  return (
    <>
      <PageActions>
        <input ref={input} type="file" accept=".zip" className="hidden" onChange={upload} tabIndex={-1} aria-hidden />
        <Button size="sm" variant="primary" disabled={busy} onClick={() => input.current?.click()}><Upload size={15} />{busy ? tr('正在上传…') : tr('上传技能')}</Button>
      </PageActions>
      <Section flush className="overflow-hidden">
        <DataTable label={tr('平台技能')} columns={columns} rows={data?.data.filter(k => k.scope === 'platform')} rowKey={k => k.id} loading={loading} error={err} onRetry={reload}
          empty={{ title: tr('还没有平台技能'), hint: tr('上传技能的 zip 文件即可发布；同名技能会更新版本。') }}
          rowActions={k => <RowMenu items={[{ label: tr('下架'), danger: true, onClick: async () => { if (await confirmAction({ action: tr('下架技能'), target: k.name, effects: [tr('所有用户都不能再使用，已启用的也会失效。')] }) && await runAction(() => api(`/skills/${k.id}`, 'DELETE'), tr('已下架'))) reload(); } }]} />} />
      </Section>
    </>
  );
}
