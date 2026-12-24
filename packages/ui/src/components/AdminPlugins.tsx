// 管理后台 → 插件与市场：平台插件（一组 MCP 连接器，用户一键安装）和市场目录。
import { tr } from '../i18n';
import { useState } from 'react';
import { Pencil, Plus, Trash2 } from 'lucide-react';
import { api } from '../lib/api';
import { useSubPage } from '../lib/adminNav';
import { confirmAction, DataTable, errText, Field, FieldGrid, KeyValue, PageActions, RowMenu, runAction, Section, Sheet, SheetSection, Tabs, Tag, TextArea, TextInput, useData, type Column } from './AdminUi';
import { CatalogAdmin } from './CatalogAdmin';
import { Button } from './Button';

type Plugin = { id: string; name: string; description: string; scope: 'platform' | 'org'; mcpServers: { name: string; url: string; headerNames?: string[] }[] };

export function PluginsAdmin() {
  const [view, setView] = useSubPage(['plugins', 'catalog'] as const);
  return (
    <>
      <Tabs label={tr('插件与市场')} value={view} onChange={setView} items={[{ id: 'plugins', label: tr('插件') }, { id: 'catalog', label: tr('市场目录') }]} />
      {view === 'plugins' ? <Plugins /> : <CatalogAdmin />}
    </>
  );
}

function Plugins() {
  const { data, err, loading, reload } = useData<{ data: Plugin[] }>('/console/plugins');
  const [edit, setEdit] = useState<{ row?: Plugin } | null>(null);
  async function remove(p: Plugin) {
    if (!(await confirmAction({ action: tr('删除插件'), target: p.name, effects: [tr('所有用户从它得到的连接器会一起删除，不能恢复。')] }))) return;
    if (await runAction(() => api(`/console/plugins/${p.id}`, 'DELETE'), tr('已删除'))) reload();
  }
  const columns: Column<Plugin>[] = [
    { key: 'name', header: tr('名称'), mobile: 'title', cell: p => <span className="inline-flex items-center gap-2">{p.name}{p.scope === 'org' && <Tag>{tr('团队')}</Tag>}</span> },
    { key: 'desc', header: tr('说明'), wrap: true, cell: p => <span className="line-clamp-2 max-w-[480px]">{p.description || '—'}</span> },
    { key: 'mcp', header: tr('连接器'), cell: p => p.mcpServers.map(m => m.name).join(tr('、')) || tr('没有') },
  ];
  return (
    <>
      <PageActions><Button size="sm" variant="primary" onClick={() => setEdit({})}><Plus size={15} />{tr('新建插件')}</Button></PageActions>
      <Section flush><DataTable label={tr('插件')} columns={columns} rows={data?.data} rowKey={p => p.id} loading={loading} error={err} onRetry={reload} onRowClick={row => setEdit({ row })}
        empty={{ title: tr('还没有插件'), hint: tr('把一个 MCP 连接器做成插件，用户在设置里点一下就能装上。') }}
        rowActions={p => <RowMenu items={[{ label: tr('编辑'), icon: <Pencil size={15} />, onClick: () => setEdit({ row: p }) }, { label: tr('删除'), icon: <Trash2 size={15} />, danger: true, onClick: () => void remove(p) }]} />} /></Section>
      {edit && <Editor row={edit.row} onClose={() => setEdit(null)} onSaved={() => { setEdit(null); reload(); }} />}
    </>
  );
}

/** 编辑时只能改名称与说明；连接器地址和请求头含密钥，不回显也不在这里改 */
function Editor({ row, onClose, onSaved }: { row?: Plugin; onClose: () => void; onSaved: () => void }) {
  const [base] = useState(() => ({ name: row?.name ?? '', description: row?.description ?? '', mcpName: '', url: '', headers: '' }));
  const [f, setF] = useState(base);
  const [err, setErr] = useState('');
  const [busy, setBusy] = useState(false);
  const set = (p: Partial<typeof base>) => setF(x => ({ ...x, ...p }));
  const bad = f.headers.split('\n').some(l => l.trim() && l.indexOf(':') <= 0);
  async function save() {
    if (bad) return;
    setBusy(true); setErr('');
    const headers = Object.fromEntries(f.headers.split('\n').filter(l => l.includes(':')).map(l => [l.slice(0, l.indexOf(':')).trim(), l.slice(l.indexOf(':') + 1).trim()]));
    try {
      if (row) await api(`/console/plugins/${row.id}`, 'PUT', { name: f.name.trim(), description: f.description.trim() });
      else await api('/console/plugins', 'POST', { name: f.name.trim(), description: f.description.trim(), scope: 'platform', mcpServers: [{ name: f.mcpName.trim(), url: f.url.trim(), headers }] });
      onSaved();
    } catch (e) { setErr(errText(e, tr('保存失败'))); } finally { setBusy(false); }
  }
  return (
    <Sheet title={row ? tr('编辑插件') : tr('新建插件')} onClose={onClose} dirty={!busy && JSON.stringify(f) !== JSON.stringify(base)} onSubmit={() => void save()}
      footer={<>{err && <span role="alert" className="flex-1 text-sm text-[var(--lx-danger-text)]">{err}</span>}<Button variant="ghost" onClick={onClose}>{tr('取消')}</Button><Button type="submit" variant="primary" disabled={busy}>{busy ? tr('正在保存…') : row ? tr('保存') : tr('创建')}</Button></>}>
      <Field label={tr('名称')} required><TextInput value={f.name} onChange={e => set({ name: e.target.value })} required maxLength={60} /></Field>
      <Field label={tr('说明')} help={tr('用户安装前会看到。')} optional><TextArea rows={2} value={f.description} onChange={e => set({ description: e.target.value })} /></Field>
      {row ? <SheetSection title={tr('连接器')}>{row.mcpServers.length ? row.mcpServers.map(m => <KeyValue key={m.name + m.url} items={[[tr('名称'), m.name], [tr('地址'), m.url], !!m.headerNames?.length && [tr('请求头'), m.headerNames.join(tr('、'))]]} />) : <p className="text-sm text-[var(--lx-text-2)]">{tr('没有')}</p>}<p className="text-xs text-[var(--lx-text-2)] mt-2">{tr('要改地址或请求头，请删除后重新创建。')}</p></SheetSection>
        : <SheetSection title={tr('MCP 连接器')}><div className="flex flex-col gap-4">
          <FieldGrid><Field label={tr('连接器名称')} help={tr('只用字母和数字。')} required><TextInput value={f.mcpName} onChange={e => set({ mcpName: e.target.value })} required /></Field><Field label={tr('地址')} required><TextInput type="url" value={f.url} onChange={e => set({ url: e.target.value })} required placeholder="https://…/mcp" /></Field></FieldGrid>
          <Field label={tr('请求头')} help={tr('每行一个，保存后不再显示。')} error={bad && tr('每行要写成“名称: 内容”')} optional><TextArea rows={3} className="font-mono" value={f.headers} onChange={e => set({ headers: e.target.value })} placeholder="Authorization: Bearer …" /></Field>
        </div></SheetSection>}
    </Sheet>
  );
}
