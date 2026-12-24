// 组织控制台：团队共享资产中心（组织插件、共享助手、组织技能、组织 MCP 连接器）
import { tr } from '../i18n';
import { useState } from 'react';
import { Bot, Layers, Plug, Plus, Puzzle, Trash2 } from 'lucide-react';
import { api, ApiError } from '../lib/api';
import { showToast } from '../lib/copy';
import { confirmDialog } from '../lib/dialogs';
import { Button } from './Button';
import { Card, fmt, Input, Link, useData } from './Admin';
import { RowList } from './TeamUi';
import { cx, fieldCls, Modal } from './ui';

type OrgAssistant = { id: string; name: string; description: string; defaultModel: string; ownerEmail: string; createdAt: string };
type OrgSkill = { id: string; name: string; description: string; ownerEmail: string; createdAt: string; enabledCount: number };
type OrgMCP = { id: string; name: string; url: string; enabled: boolean; toolCount: number; ownerEmail: string; createdAt: string };
type OrgPlugin = {
  id: string; name: string; description: string; icon: string; scope: string;
  mcpServers: { name: string; url: string; headerNames?: string[] }[];
  skillIds: string[]; createdAt: string; installCount?: number;
};

type AssetsResp = {
  assistants: OrgAssistant[];
  skills: OrgSkill[];
  mcp: OrgMCP[];
  plugins: OrgPlugin[];
};

const lbl = 'text-xs text-[var(--lx-text-2)] flex flex-col gap-1';
const alertErr = (e: unknown) => showToast(e instanceof ApiError ? e.message : tr('操作失败'), 'err');

export function ConsoleAssets({ canWrite }: { canWrite: boolean }) {
  const { data, reload } = useData<AssetsResp>('/console/assets');
  const [sub, setSub] = useState<'plugins' | 'assistants' | 'skills' | 'mcp'>('plugins');
  const [pluginModal, setPluginModal] = useState<{ mode: 'create' | 'edit'; item?: OrgPlugin } | null>(null);

  const act = async (fn: () => Promise<unknown>, okMsg: string) => {
    try { await fn(); showToast(okMsg); reload(); } catch (e) { alertErr(e); }
  };

  const tabs: { id: typeof sub; label: string; icon: React.ReactNode; count: number }[] = [
    { id: 'plugins', label: tr('团队插件'), icon: <Puzzle size={15} />, count: data?.plugins.length ?? 0 },
    { id: 'assistants', label: tr('共享助手'), icon: <Bot size={15} />, count: data?.assistants.length ?? 0 },
    { id: 'skills', label: tr('团队技能'), icon: <Layers size={15} />, count: data?.skills.length ?? 0 },
    { id: 'mcp', label: tr('团队连接器'), icon: <Plug size={15} />, count: data?.mcp.length ?? 0 },
  ];

  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="inline-flex flex-wrap gap-1 p-1 rounded-xl bg-[var(--lx-card)] border border-[var(--lx-border)]">
          {tabs.map(t => (
            <button
              key={t.id}
              type="button"
              onClick={() => setSub(t.id)}
              className={cx(
                'inline-flex items-center gap-1.5 px-3 h-8 rounded-lg text-sm transition-[background-color,color,transform] duration-150 ease-[var(--lx-ease-out)] active:scale-[var(--lx-press-scale)]',
                sub === t.id ? 'bg-[var(--lx-surface)] text-[var(--lx-text)] font-medium shadow-[0_1px_2px_rgba(0,0,0,0.06)]' : 'text-[var(--lx-text-2)] hover:text-[var(--lx-text)]',
              )}
            >
              {t.icon}
              <span>{t.label}</span>
              <span className="text-xs px-1.5 py-0.5 rounded-md bg-[var(--lx-hover)] lx-num">{t.count}</span>
            </button>
          ))}
        </div>
        {canWrite && sub === 'plugins' && (
          <Button variant="primary" onClick={() => setPluginModal({ mode: 'create' })}>
            <Plus size={15} />{tr('新建团队插件')}</Button>
        )}
      </div>

      {sub === 'plugins' && (
        <Card>
          <div className="text-xs text-[var(--lx-text-2)] mb-3">{tr('团队插件把一组团队常用的 MCP 连接器与团队技能打包，成员在「设置 → 插件」中可一键安装使用。')}</div>
        {data && <RowList rows={data.plugins} rowKey={x => x.id} empty={canWrite ? tr('还没有团队插件。可以把常用的连接器与技能打包，成员一键安装。') : tr('还没有团队插件。')} columns={[
          { title: tr('插件名称'), cell: x => <span className="font-medium">{x.name}</span> },
          { title: tr('简介'), cell: x => <span className="text-[var(--lx-text-2)] line-clamp-2 md:max-w-xs">{x.description || '—'}</span> },
          { title: tr('包含内容'), cell: x => tr('{0} 个连接器 · {1} 个技能', x.mcpServers.length, x.skillIds.length) },
          { title: tr('安装人数'), cell: x => x.installCount ?? 0 },
          { title: tr('创建时间'), cell: x => fmt(x.createdAt) },
        ]} actions={canWrite ? x => (
          <>
            <Link onClick={() => setPluginModal({ mode: 'edit', item: x })}>{tr('编辑')}</Link>
            <Link className="!text-[var(--lx-danger)]" onClick={async () => {
              if (await confirmDialog({ title: tr('删除团队插件'), message: tr('删除插件「{0}」？已安装的成员现有连接器不受影响，新成员将无法再安装。', x.name), confirmText: tr('删除'), danger: true })) await act(() => api(`/console/plugins/${x.id}`, 'DELETE'), tr('插件已删除'));
            }}>{tr('删除')}</Link>
          </>
        ) : undefined} />}
        </Card>
      )}

      {sub === 'assistants' && (
        <Card>
          <div className="text-xs text-[var(--lx-text-2)] mb-3">{tr('本团队内设为「团队共享」的助手，全部活跃成员均可在对话中直接选用。')}</div>
        {data && <RowList rows={data.assistants} rowKey={x => x.id} empty={tr('当前没有团队共享助手。成员在「助手」页面可将助手设为“团队共享”。')} columns={[
          { title: tr('名称'), cell: x => <span className="font-medium">{x.name}</span> },
          { title: tr('简介'), cell: x => <span className="text-[var(--lx-text-2)] line-clamp-2 md:max-w-xs">{x.description || '—'}</span> },
          { title: tr('默认模型'), cell: x => <span className="font-mono text-xs text-[var(--lx-text-2)] break-all">{x.defaultModel || tr('跟随默认')}</span> },
          { title: tr('创建者'), cell: x => <span className="break-all">{x.ownerEmail || '—'}</span> },
          { title: tr('创建时间'), cell: x => fmt(x.createdAt) },
        ]} actions={canWrite ? x => (
          <>
            <Link className="!text-[var(--lx-danger)]" onClick={async () => {
              if (await confirmDialog({ title: tr('取消团队共享'), message: tr('将助手「{0}」撤回为仅创建者私有？', x.name), confirmText: tr('撤回共享'), danger: true })) await act(() => api(`/console/assets/assistants/${x.id}`, 'DELETE'), tr('已撤回团队共享'));
            }}>{tr('撤回共享')}</Link>
          </>
        ) : undefined} />}
        </Card>
      )}

      {sub === 'skills' && (
        <Card>
          <div className="text-xs text-[var(--lx-text-2)] mb-3">{tr('团队级技能面向本团队全体成员开放，管理员也可从「个性化市场」安装到团队。')}</div>
        {data && <RowList rows={data.skills} rowKey={x => x.id} empty={tr('当前没有团队级技能。')} columns={[
          { title: tr('技能名'), cell: x => <span className="font-mono text-xs font-medium">{x.name}</span> },
          { title: tr('描述'), cell: x => <span className="text-[var(--lx-text-2)] line-clamp-2 md:max-w-xs">{x.description || '—'}</span> },
          { title: tr('上传者'), cell: x => <span className="break-all">{x.ownerEmail || '—'}</span> },
          { title: tr('启用人数'), cell: x => x.enabledCount },
          { title: tr('上传时间'), cell: x => fmt(x.createdAt) },
        ]} actions={canWrite ? x => (
          <>
            <Link className="!text-[var(--lx-danger)]" onClick={async () => {
              if (await confirmDialog({ title: tr('下架团队技能'), message: tr('永久下架团队技能「{0}」？', x.name), confirmText: tr('下架'), danger: true })) await act(() => api(`/console/assets/skills/${x.id}`, 'DELETE'), tr('技能已下架'));
            }}>{tr('下架')}</Link>
          </>
        ) : undefined} />}
        </Card>
      )}

      {sub === 'mcp' && (
        <Card>
          <div className="text-xs text-[var(--lx-text-2)] mb-3">{tr('团队共享的远程 MCP 连接器，成员在对话「+」菜单中可直接勾选启用。')}</div>
        {data && <RowList rows={data.mcp} rowKey={x => x.id} empty={tr('当前没有团队级 MCP 连接器。')} columns={[
          { title: tr('名称'), cell: x => <span className="font-medium">{x.name}</span> },
          { title: tr('地址'), cell: x => <span className="font-mono text-xs text-[var(--lx-text-2)] break-all">{x.url}</span> },
          { title: tr('工具数'), cell: x => x.toolCount },
          { title: tr('状态'), cell: x => (x.enabled ? <span className="text-[var(--lx-success)]">{tr('已启用')}</span> : <span className="text-[var(--lx-text-3)]">{tr('已停用')}</span>) },
          { title: tr('添加者'), cell: x => <span className="break-all">{x.ownerEmail || '—'}</span> },
        ]} actions={canWrite ? x => (
          <>
            <Link className="!text-[var(--lx-danger)]" onClick={async () => {
              if (await confirmDialog({ title: tr('移除团队连接器'), message: tr('移除团队连接器「{0}」？成员将无法继续调用其工具。', x.name), confirmText: tr('移除'), danger: true })) await act(() => api(`/console/assets/mcp/${x.id}`, 'DELETE'), tr('连接器已移除'));
            }}>{tr('移除')}</Link>
          </>
        ) : undefined} />}
        </Card>
      )}

      {pluginModal && (
        <OrgPluginModal
          mode={pluginModal.mode}
          item={pluginModal.item}
          orgSkills={data?.skills ?? []}
          onClose={() => setPluginModal(null)}
          onSaved={() => { setPluginModal(null); reload(); }}
        />
      )}
    </div>
  );
}

function OrgPluginModal({ mode, item, orgSkills, onClose, onSaved }: {
  mode: 'create' | 'edit';
  item?: OrgPlugin;
  orgSkills: OrgSkill[];
  onClose: () => void;
  onSaved: () => void;
}) {
  const [name, setName] = useState(item?.name ?? '');
  const [desc, setDesc] = useState(item?.description ?? '');
  const [servers, setServers] = useState<{ name: string; url: string }[]>(
    item?.mcpServers.map(s => ({ name: s.name, url: s.url })) ?? [],
  );
  const [skillIds, setSkillIds] = useState<string[]>(item?.skillIds ?? []);
  const [busy, setBusy] = useState(false);

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    setBusy(true);
    try {
      const payload = {
        name: name.trim(),
        description: desc.trim(),
        scope: 'org',
        mcpServers: servers.filter(s => s.name.trim() && s.url.trim()).map(s => ({ name: s.name.trim(), url: s.url.trim() })),
        skillIds,
      };
      if (mode === 'create') {
        await api('/console/plugins', 'POST', payload);
        showToast(tr('团队插件已创建'));
      } else if (item) {
        await api(`/console/plugins/${item.id}`, 'PUT', payload);
        showToast(tr('团队插件已更新'));
      }
      onSaved();
    } catch (x) {
      alertErr(x);
    } finally {
      setBusy(false);
    }
  }

  return (
    <Modal title={mode === 'create' ? tr('新建团队插件') : tr('编辑团队插件')} onClose={onClose}>
      <form onSubmit={submit} className="flex flex-col gap-3.5">
        <label className={lbl}>{tr('插件名称')}<Input value={name} onChange={e => setName(e.target.value)} required placeholder={tr('例如：研发工具包')} /></label>
        <label className={lbl}>{tr('简介')}<textarea className={`${fieldCls} text-sm min-h-[68px]`} value={desc} onChange={e => setDesc(e.target.value)} placeholder={tr('说明该插件为团队提供哪些工具与技能')} /></label>

        <div className="flex flex-col gap-2">
          <div className="flex items-center justify-between">
            <span className="text-xs text-[var(--lx-text-2)]">{tr('包含的远程 MCP 连接器')}</span>
            <Button type="button" size="sm" onClick={() => setServers(s => [...s, { name: '', url: '' }])}>
              <Plus size={14} />{tr('添加连接器')}</Button>
          </div>
          {servers.map((sv, i) => (
            <div key={i} className="flex gap-2 items-center">
              <Input value={sv.name} onChange={e => setServers(arr => arr.map((x, idx) => idx === i ? { ...x, name: e.target.value } : x))} placeholder={tr('英文名（如 jira）')} style={{ width: 140 }} />
              <Input value={sv.url} onChange={e => setServers(arr => arr.map((x, idx) => idx === i ? { ...x, url: e.target.value } : x))} placeholder="https://..." className="flex-1" />
              <button type="button" onClick={() => setServers(arr => arr.filter((_, idx) => idx !== i))} className="p-1.5 rounded-md text-[var(--lx-text-3)] hover:text-[var(--lx-danger)] hover:bg-[var(--lx-hover)]" aria-label={tr('删除连接器')}>
                <Trash2 size={15} />
              </button>
            </div>
          ))}
        </div>

        {orgSkills.length > 0 && (
          <div className="flex flex-col gap-1.5">
            <span className="text-xs text-[var(--lx-text-2)]">{tr('关联团队技能')}</span>
            <div className="flex flex-wrap gap-2">
              {orgSkills.map(k => (
                <label key={k.id} className="text-xs inline-flex items-center gap-1.5 px-2.5 py-1.5 rounded-lg border border-[var(--lx-border)] cursor-pointer hover:bg-[var(--lx-hover)]">
                  <input
                    type="checkbox"
                    checked={skillIds.includes(k.id)}
                    onChange={e => setSkillIds(e.target.checked ? [...skillIds, k.id] : skillIds.filter(x => x !== k.id))}
                  />
                  <span className="font-mono">{k.name}</span>
                </label>
              ))}
            </div>
          </div>
        )}

        <div className="flex justify-end gap-2 pt-2">
          <Button type="button" onClick={onClose}>{tr('取消')}</Button>
          <Button variant="primary" type="submit" disabled={busy}>{busy ? tr('保存中…') : tr('保存')}</Button>
        </div>
      </form>
    </Modal>
  );
}
