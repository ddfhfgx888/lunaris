// 管理后台 → 站点托管：全局托管策略、分布式部署节点管理与全站托管站点审核。
import { tr } from '../i18n';
import { useState } from 'react';
import { ExternalLink, Globe, Pencil, Plus, Power, RefreshCw, Server, Trash2 } from 'lucide-react';
import { api } from '../lib/api';
import { showToast } from '../lib/copy';
import { useSubPage } from '../lib/adminNav';
import {
  CheckRow, confirmAction, count, DataTable, errText, Field, FieldGrid, FormSection, Loaded,
  NumberInput, PageActions, RowMenu, runAction, SaveBar, Section, Select, Sheet, SheetSection,
  StatRow, StatTile, StatusBadge, Tabs, Tag, TextArea, TextInput, Toolbar, useData, useDraft,
  useTextFilter, When, type Column,
} from './AdminUi';
import { Button } from './Button';

type SiteSettings = {
  enabled: boolean;
  allowPublic: boolean;
  allowCustomSlug: boolean;
  maxSitesPerUser: number;
  maxSizeKb: number;
  defaultBaseUrl: string;
  distributedStrategy: 'default' | 'weighted' | 'round_robin';
  autoPublishDefault: 'private' | 'link' | 'org' | 'users' | 'public';
  sandboxCsp: string;
};

type SiteNode = {
  id: string;
  name: string;
  region: string;
  publicBaseUrl: string;
  deployEndpoint: string;
  hasSecret: boolean;
  enabled: boolean;
  isDefault: boolean;
  weight: number;
  status: 'healthy' | 'degraded' | 'offline';
  lastCheckedAt?: string | null;
  lastError: string;
  siteCount?: number;
};

type AdminSiteRow = {
  id: string;
  slug: string;
  title: string;
  ownerEmail?: string;
  visibility: string;
  published: boolean;
  nodeName?: string;
  url: string;
  views: number;
  version: number;
  updatedAt: string;
};

export function AdminSites() {
  const [view, setView] = useSubPage(['nodes', 'sites', 'settings'] as const);
  return (
    <>
      <Tabs
        label={tr('站点托管')}
        value={view}
        onChange={setView}
        items={[
          { id: 'nodes', label: tr('分布式节点') },
          { id: 'sites', label: tr('全站站点') },
          { id: 'settings', label: tr('托管设置') },
        ]}
      />
      {view === 'nodes' && <NodesTab />}
      {view === 'sites' && <SitesTab />}
      {view === 'settings' && <SettingsTab />}
    </>
  );
}

function NodesTab() {
  const { data, err, loading, reload } = useData<{ data: SiteNode[] }>('/platform/sites/nodes');
  const [edit, setEdit] = useState<{ row?: SiteNode } | null>(null);
  const nodes = data?.data ?? [];
  const healthy = nodes.filter(n => n.enabled && n.status === 'healthy').length;
  const totalSites = nodes.reduce((sum, n) => sum + (n.siteCount ?? 0), 0);

  async function testNode(n: SiteNode) {
    await runAction(async () => {
      const r = await api<{ ok: boolean; latencyMs: number; error?: string }>(`/platform/sites/nodes/${n.id}/test`, 'POST', {});
      if (r.ok) showToast(tr('节点「{0}」连通正常（{1} ms）', n.name, r.latencyMs));
      else showToast(tr('节点探测失败：{0}', r.error || ''), 'err');
      reload();
    });
  }

  async function removeNode(n: SiteNode) {
    if (!(await confirmAction({ action: tr('删除节点'), target: n.name, effects: [tr('该节点上已有站点会回退到平台默认访问地址。')] }))) return;
    if (await runAction(() => api(`/platform/sites/nodes/${n.id}`, 'DELETE'), tr('已删除'))) reload();
  }

  const columns: Column<SiteNode>[] = [
    { key: 'name', header: tr('节点'), mobile: 'title', cell: n => <span className="inline-flex items-center gap-2"><Server size={14} />{n.name}{n.isDefault && <Tag>{tr('默认')}</Tag>}</span> },
    { key: 'region', header: tr('区域'), cell: n => n.region || '—' },
    { key: 'url', header: tr('对外访问地址'), cell: n => <span className="font-mono text-xs">{n.publicBaseUrl}</span> },
    { key: 'weight', header: tr('权重 / 站点'), align: 'right', cell: n => `${n.weight} / ${count(n.siteCount ?? 0)}` },
    { key: 'status', header: tr('状态'), mobile: 'badge', cell: n => !n.enabled ? <StatusBadge>{tr('已停用')}</StatusBadge> : n.status === 'healthy' ? <StatusBadge tone="success">{tr('健康')}</StatusBadge> : n.status === 'degraded' ? <StatusBadge tone="warning">{tr('降级')}</StatusBadge> : <StatusBadge tone="danger">{tr('离线')}</StatusBadge> },
  ];

  return (
    <>
      <PageActions><Button size="sm" variant="primary" onClick={() => setEdit({})}><Plus size={14} />{tr('添加分布式节点')}</Button></PageActions>
      <StatRow>
        <StatTile label={tr('配置节点')} value={count(nodes.length)} sub={tr('健康在线 {0} 个', count(healthy))} />
        <StatTile label={tr('分布式托管站点')} value={count(totalSites)} />
      </StatRow>
      <Section flush>
        <DataTable
          label={tr('分布式站点节点')}
          columns={columns}
          rows={nodes}
          rowKey={n => n.id}
          loading={loading}
          error={err}
          onRetry={reload}
          onRowClick={n => setEdit({ row: n })}
          empty={{ title: tr('暂未配置额外分布式节点'), hint: tr('未配置节点时，所有站点默认由主站 /s/{slug} 直接提供服务；可随时添加边缘节点或自定义域名节点实现分布式部署。') }}
          rowActions={n => (
            <RowMenu
              items={[
                { label: tr('探测连通性'), icon: <RefreshCw size={14} />, onClick: () => void testNode(n) },
                { label: tr('编辑'), icon: <Pencil size={14} />, onClick: () => setEdit({ row: n }) },
                { label: tr('删除'), icon: <Trash2 size={14} />, danger: true, onClick: () => void removeNode(n) },
              ]}
            />
          )}
        />
      </Section>
      {edit && <NodeEditor row={edit.row} onClose={() => setEdit(null)} onSaved={() => { setEdit(null); reload(); }} />}
    </>
  );
}

function NodeEditor({ row, onClose, onSaved }: { row?: SiteNode; onClose: () => void; onSaved: () => void }) {
  const [name, setName] = useState(row?.name ?? '');
  const [region, setRegion] = useState(row?.region ?? '');
  const [publicBaseUrl, setPublicBaseUrl] = useState(row?.publicBaseUrl ?? '');
  const [deployEndpoint, setDeployEndpoint] = useState(row?.deployEndpoint ?? '');
  const [apiSecret, setApiSecret] = useState('');
  const [weight, setWeight] = useState(row?.weight ?? 100);
  const [enabled, setEnabled] = useState(row?.enabled ?? true);
  const [isDefault, setIsDefault] = useState(row?.isDefault ?? false);
  const [saving, setSaving] = useState(false);
  const [err, setErr] = useState('');

  async function save() {
    if (!name.trim() || !publicBaseUrl.trim()) { setErr(tr('请填写节点名称与对外访问基础地址')); return; }
    setSaving(true); setErr('');
    try {
      const body: Record<string, any> = { name: name.trim(), region: region.trim(), publicBaseUrl: publicBaseUrl.trim(), deployEndpoint: deployEndpoint.trim(), weight: Number(weight) || 100, enabled, isDefault };
      if (apiSecret.trim()) body.apiSecret = apiSecret.trim();
      if (row) await api(`/platform/sites/nodes/${row.id}`, 'PATCH', body);
      else await api('/platform/sites/nodes', 'POST', body);
      showToast(tr('节点已保存'));
      onSaved();
    } catch (e) {
      setErr(errText(e, tr('保存失败')));
    } finally {
      setSaving(false);
    }
  }

  return (
    <Sheet open onClose={onClose} title={row ? tr('编辑节点：{0}', row.name) : tr('添加分布式部署节点')} footer={
      <div className="flex justify-end gap-2">
        <Button onClick={onClose}>{tr('取消')}</Button>
        <Button variant="primary" disabled={saving} onClick={() => void save()}>{saving ? tr('保存中…') : tr('保存')}</Button>
      </div>
    }>
      <SheetSection title={tr('节点配置')}>
        <Field label={tr('节点名称')}><TextInput value={name} onChange={e => setName(e.target.value)} placeholder={tr('例如：新加坡边缘节点')} /></Field>
        <Field label={tr('区域标识')} optional><TextInput value={region} onChange={e => setRegion(e.target.value)} placeholder="ap-southeast-1" /></Field>
        <Field label={tr('对外访问基础地址')} help={tr('支持路径模式（https://edge.example.com/s）或通配子域模板（https://{slug}.sites.example.com）。')}>
          <TextInput value={publicBaseUrl} onChange={e => setPublicBaseUrl(e.target.value)} placeholder="https://edge.lunariscloud.com/s" />
        </Field>
        <Field label={tr('远端同步 Webhook（可选）')} help={tr('配置后，站点发布/更新/删除时自动携带 HMAC-SHA256 签名推送到该节点。')} optional>
          <TextInput value={deployEndpoint} onChange={e => setDeployEndpoint(e.target.value)} placeholder="https://edge.lunariscloud.com/internal/sync" />
        </Field>
        <Field label={tr('同步签名密钥（HMAC Secret）')} help={row?.hasSecret ? tr('已配置，留空保持不变') : tr('用于 X-Lunaris-Site-Signature 验签')} optional>
          <TextInput type="password" value={apiSecret} onChange={e => setApiSecret(e.target.value)} placeholder={row?.hasSecret ? '••••••••' : ''} />
        </Field>
        <Field label={tr('调度权重')}><NumberInput min={1} max={10000} value={weight} onChange={e => setWeight(Number(e.target.value))} /></Field>
        <CheckRow label={tr('启用该节点')} checked={enabled} onChange={setEnabled} />
        <CheckRow label={tr('设为默认部署节点')} checked={isDefault} onChange={setIsDefault} />
        {err && <div className="text-xs text-[var(--lx-danger)]">{err}</div>}
      </SheetSection>
    </Sheet>
  );
}

function SitesTab() {
  const { data, err, loading, reload } = useData<{ data: AdminSiteRow[] }>('/platform/sites');
  const [q, setQ] = useState('');
  const rows = useTextFilter(data?.data, q, s => [s.title, s.slug, s.ownerEmail, s.nodeName]);

  async function toggle(s: AdminSiteRow) {
    if (await runAction(() => api(`/platform/sites/${s.id}`, 'PATCH', { published: !s.published }), !s.published ? tr('已重新上线') : tr('已强制下线'))) reload();
  }
  async function remove(s: AdminSiteRow) {
    if (!(await confirmAction({ action: tr('删除用户站点'), target: `${s.title} (${s.slug})`, effects: [tr('删除后链接立刻失效且无法恢复。')] }))) return;
    if (await runAction(() => api(`/platform/sites/${s.id}`, 'DELETE'), tr('已删除'))) reload();
  }

  const columns: Column<AdminSiteRow>[] = [
    { key: 'title', header: tr('站点'), mobile: 'title', cell: s => <span><span className="font-medium">{s.title}</span><span className="block text-xs font-mono text-[var(--lx-text-2)]">{s.url}</span></span> },
    { key: 'owner', header: tr('作者'), cell: s => s.ownerEmail || '—' },
    { key: 'node', header: tr('节点'), cell: s => s.nodeName || tr('主站默认') },
    { key: 'views', header: tr('访问量'), align: 'right', cell: s => count(s.views) },
    { key: 'updated', header: tr('更新时间'), cell: s => <When at={s.updatedAt} /> },
    { key: 'status', header: tr('状态'), mobile: 'badge', cell: s => s.published ? <StatusBadge tone="success">{tr('已上线')}</StatusBadge> : <StatusBadge>{tr('已下线')}</StatusBadge> },
  ];

  return (
    <Section flush>
      <Toolbar search={{ value: q, onChange: setQ, placeholder: tr('搜索站点标题、路径或作者邮箱') }} />
      <DataTable
        label={tr('全站托管站点')}
        columns={columns}
        rows={rows}
        rowKey={s => s.id}
        loading={loading}
        error={err}
        onRetry={reload}
        empty={{ title: tr('还没有用户托管的站点') }}
        rowActions={s => (
          <RowMenu
            items={[
              { label: tr('打开访问'), icon: <ExternalLink size={14} />, onClick: () => window.open(s.url, '_blank', 'noopener,noreferrer') },
              { label: s.published ? tr('强制下线') : tr('恢复上线'), icon: <Power size={14} />, onClick: () => void toggle(s) },
              { label: tr('删除'), icon: <Trash2 size={14} />, danger: true, onClick: () => void remove(s) },
            ]}
          />
        )}
      />
    </Section>
  );
}

function SettingsTab() {
  const state = useData<{ settings: SiteSettings; effectiveBaseUrl: string }>('/platform/sites/settings');
  const d = useDraft<SiteSettings>(state.data?.settings);
  const [saving, setSaving] = useState(false);
  const [err, setErr] = useState('');

  async function save() {
    if (!d.v) return;
    setSaving(true); setErr('');
    try {
      await api('/platform/sites/settings', 'PUT', d.v);
      d.commit();
      state.reload();
      showToast(tr('站点托管设置已保存'));
    } catch (e) {
      setErr(errText(e, tr('保存失败')));
    } finally {
      setSaving(false);
    }
  }

  return (
    <Loaded state={state} lines={8}>{() => {
      const c = d.v;
      if (!c) return null;
      return (
        <>
          <Section>
            <FormSection title={tr('全局托管策略')} description={tr('控制用户将 AI 产物一键发布为托管站点的能力与安全边界。')}>
              <CheckRow label={tr('启用站点托管功能')} checked={c.enabled} onChange={enabled => d.set({ enabled })} />
              <CheckRow label={tr('允许公开发布（全网可见）')} checked={c.allowPublic} onChange={allowPublic => d.set({ allowPublic })} />
              <CheckRow label={tr('允许用户自定义路径 Slug')} checked={c.allowCustomSlug} onChange={allowCustomSlug => d.set({ allowCustomSlug })} />
              <FieldGrid cols={2}>
                <Field label={tr('每用户最多站点数')}><NumberInput min={1} max={5000} value={c.maxSitesPerUser} onChange={e => d.set({ maxSitesPerUser: Number(e.target.value) })} /></Field>
                <Field label={tr('单站点内容上限 (KB)')}><NumberInput min={32} max={20480} value={c.maxSizeKb} onChange={e => d.set({ maxSizeKb: Number(e.target.value) })} /></Field>
              </FieldGrid>
              <Field label={tr('默认托管基础地址')} help={tr('留空时自动使用当前站点 {0}。支持 {slug} 通配域名模板。', state.data?.effectiveBaseUrl || '/s')} optional>
                <TextInput value={c.defaultBaseUrl} onChange={e => d.set({ defaultBaseUrl: e.target.value })} placeholder="https://www.lunariscloud.com/s" />
              </Field>
              <FieldGrid cols={2}>
                <Field label={tr('分布式节点调度策略')}>
                  <Select value={c.distributedStrategy} onChange={e => d.set({ distributedStrategy: e.target.value as SiteSettings['distributedStrategy'] })}>
                    <option value="weighted">{tr('按权重均衡分布')}</option>
                    <option value="round_robin">{tr('按负载最少轮询')}</option>
                    <option value="default">{tr('固定默认节点')}</option>
                  </Select>
                </Field>
                <Field label={tr('新建站点默认权限')}>
                  <Select value={c.autoPublishDefault} onChange={e => d.set({ autoPublishDefault: e.target.value as SiteSettings['autoPublishDefault'] })}>
                    <option value="link">{tr('持链接可见')}</option>
                    <option value="private">{tr('仅自己可见')}</option>
                    <option value="org">{tr('组织内可见')}</option>
                    <option value="public">{tr('公开可见')}</option>
                  </Select>
                </Field>
              </FieldGrid>
              <Field label={tr('沙箱 CSP 策略')} help={tr('默认启用无 allow-same-origin 的 sandbox 隔离，防止托管网页读取主站凭证。')}>
                <TextArea rows={3} value={c.sandboxCsp} onChange={e => d.set({ sandboxCsp: e.target.value })} />
              </Field>
            </FormSection>
          </Section>
          <SaveBar dirty={d.dirty} saving={saving} error={err} onSave={() => void save()} onReset={() => { d.reset(); setErr(''); }} />
        </>
      );
    }}</Loaded>
  );
}
