// 管理后台 → 客户端版本：登记新版本、上传安装包、发布 / 下线。客户端通过公开接口 /updates/... 检查更新。
import { tr } from '../i18n';
import { useRef, useState } from 'react';
import { Pencil, Plus, Power, Trash2, Upload } from 'lucide-react';
import { api, ApiError, apiRaw } from '../lib/api';
import {
  Banner, CheckRow, confirmAction, Copyable, DataTable, errText, Field, FieldGrid, FilterSelect, KeyValue, PageActions, RowMenu, runAction, Section, Select, Sheet, SheetSection, StatusBadge, TextArea, TextInput, Toolbar, useData, When, type Column, type Option,
} from './AdminUi';
import { Button } from './Button';

type Rel = { id: string; platform: 'windows' | 'macos' | 'android'; channel: string; version: string; notes: string; force: boolean; minSupported: string; downloadUrl: string; fileName: string; size: number; sha256: string; published: boolean; publishedAt?: string | null; hasFile: boolean };

const PLATFORMS: Option[] = [['windows', 'Windows'], ['macos', 'macOS'], ['android', 'Android']];
const mb = (n: number) => (n ? `${(n / (1 << 20)).toFixed(1)} MB` : '—');
const platformName = (r: Rel) => (PLATFORMS.find(p => p[0] === r.platform)?.[1] ?? r.platform) + (r.channel === 'intel' ? ' (Intel)' : '');
const policy = (r: Rel) => (r.force ? tr('旧版本都必须更新') : r.minSupported ? tr('低于 {0} 必须更新', r.minSupported) : tr('可以不更新'));

export function ReleasesAdmin() {
  const { data, err, loading, reload } = useData<{ data: Rel[] }>('/platform/releases');
  const [plat, setPlat] = useState('');
  const [add, setAdd] = useState(false);
  const [openId, setOpenId] = useState('');
  const [busy, setBusy] = useState('');
  const pick = useRef<HTMLInputElement>(null);
  const target = useRef('');
  const open = data?.data.find(r => r.id === openId);

  async function upload(file: File) {
    setBusy(tr('正在上传 {0}（{1}）…', file.name, mb(file.size)));
    if (await runAction(async () => {
      const r = await apiRaw(`/platform/releases/${target.current}/file?name=${encodeURIComponent(file.name)}`, { method: 'PUT', body: file, headers: { 'Content-Type': 'application/octet-stream' } });
      if (!r.ok) throw new ApiError(r.status, 'upload', (await r.json().catch(() => ({}))).message ?? tr('上传失败'));
    }, tr('安装包已上传'))) reload();
    setBusy('');
  }
  const choose = (r: Rel) => { target.current = r.id; pick.current?.click(); };
  async function publish(r: Rel) {
    const name = `${platformName(r)} ${r.version}`;
    const ok = r.published ? await confirmAction({ action: tr('下线版本'), target: name, effects: [tr('客户端不再收到这个版本的更新，已经装好的不受影响。')], danger: false })
      : await confirmAction({ action: tr('发布版本'), target: name, effects: [tr('{0} 用户检查更新时会看到它。', platformName(r)), policy(r)], danger: false });
    if (ok && await runAction(() => api(`/platform/releases/${r.id}`, 'PATCH', { published: !r.published }), r.published ? tr('已下线') : tr('已发布'))) reload();
  }
  async function remove(r: Rel) {
    if (!(await confirmAction({ action: tr('删除版本'), target: `${platformName(r)} ${r.version}`, effects: [tr('上传的安装包会一起删除，不能恢复。'), r.published ? tr('客户端不再收到这个版本的更新。') : ''].filter(Boolean) }))) return;
    if (await runAction(() => api(`/platform/releases/${r.id}`, 'DELETE'), tr('已删除'))) { setOpenId(''); reload(); }
  }
  const badge = (r: Rel) => (r.published ? <StatusBadge tone="success">{tr('已发布')}</StatusBadge> : <StatusBadge>{r.hasFile || r.downloadUrl ? tr('没有发布') : tr('缺少安装包')}</StatusBadge>);
  const columns: Column<Rel>[] = [
    { key: 'v', header: tr('版本'), mobile: 'title', cell: r => r.version },
    { key: 'p', header: tr('平台'), cell: platformName },
    { key: 'f', header: tr('安装包'), cell: r => (r.hasFile ? tr('{0}，{1}', r.fileName, mb(r.size)) : r.downloadUrl ? tr('外部下载地址') : '—') },
    { key: 'u', header: tr('更新要求'), hideBelow: 'lg', cell: policy },
    { key: 'at', header: tr('发布时间'), cell: r => <When at={r.publishedAt} /> },
    { key: 's', header: tr('状态'), mobile: 'badge', cell: badge },
  ];
  return (
    <>
      <PageActions><Button size="sm" variant="primary" onClick={() => setAdd(true)}><Plus size={15} />{tr('登记新版本')}</Button></PageActions>
      <input ref={pick} type="file" className="hidden" aria-label={tr('选择安装包')} onChange={e => { const file = e.target.files?.[0]; e.target.value = ''; if (file) void upload(file); }} />
      {busy && <Banner title={busy}>{tr('上传完之前请不要关闭页面。')}</Banner>}
      <Section flush>
        <Toolbar><FilterSelect label={tr('平台')} value={plat} onChange={setPlat} options={[['', tr('全部')], ...PLATFORMS]} /></Toolbar>
        <DataTable label={tr('客户端版本')} columns={columns} rows={data?.data.filter(r => !plat || r.platform === plat)} rowKey={r => r.id} loading={loading} error={err} onRetry={reload} onRowClick={r => setOpenId(r.id)}
          empty={{ title: tr('还没有版本'), hint: tr('先登记版本，再上传安装包，最后发布。') }}
          rowActions={r => <RowMenu items={[
            { label: tr('上传安装包'), icon: <Upload size={15} />, disabled: !!busy, onClick: () => choose(r) }, { label: tr('编辑更新说明'), icon: <Pencil size={15} />, onClick: () => setOpenId(r.id) },
            { label: r.published ? tr('下线') : tr('发布'), icon: <Power size={15} />, disabled: !r.published && !r.hasFile && !r.downloadUrl, onClick: () => void publish(r) }, { label: tr('删除'), icon: <Trash2 size={15} />, danger: true, onClick: () => void remove(r) },
          ]} />} />
      </Section>
      {add && <Create onClose={() => setAdd(false)} onSaved={id => { setAdd(false); reload(); setOpenId(id); }} />}
      {open && <Detail key={open.id} r={open} badge={badge(open)} busy={!!busy} onClose={() => setOpenId('')} onChanged={reload} onUpload={() => choose(open)} onPublish={() => void publish(open)} />}
    </>
  );
}

function Detail({ r, badge, busy, onClose, onChanged, onUpload, onPublish }: { r: Rel; badge: React.ReactNode; busy: boolean; onClose: () => void; onChanged: () => void; onUpload: () => void; onPublish: () => void }) {
  const [notes, setNotes] = useState(r.notes);
  const dirty = notes !== r.notes, ready = r.hasFile || !!r.downloadUrl;
  return (
    <Sheet title={`${platformName(r)} ${r.version}`} badge={badge} size="lg" onClose={onClose} dirty={dirty}
      footer={<>{!r.published && <Button variant="quiet" disabled={busy} onClick={onUpload}><Upload size={15} />{r.hasFile ? tr('换一个安装包') : tr('上传安装包')}</Button>}{dirty ? <Button variant="primary" onClick={async () => { if (await runAction(() => api(`/platform/releases/${r.id}`, 'PATCH', { notes }), tr('已保存'))) onChanged(); }}>{tr('保存说明')}</Button> : !r.published && <Button variant="primary" disabled={!ready || busy} onClick={onPublish}>{tr('发布')}</Button>}</>}>
      {!ready && <Banner tone="warning" title={tr('还没有安装包。')}>{tr('上传后才能发布。')}</Banner>}
      <Field label={tr('更新说明')} help={tr('用户更新时会看到。')}><TextArea rows={7} value={notes} onChange={e => setNotes(e.target.value)} /></Field>
      <SheetSection title={tr('安装包')}><KeyValue items={[
        r.hasFile && [tr('文件'), r.fileName], r.hasFile && [tr('大小'), mb(r.size)], !!r.sha256 && ['SHA-256', <Copyable key="h" text={r.sha256} />], !!r.downloadUrl && [tr('下载地址'), <Copyable key="u" text={r.downloadUrl} />],
        [tr('更新要求'), policy(r)], [tr('发布时间'), <When key="t" at={r.publishedAt} />],
      ]} /></SheetSection>
    </Sheet>
  );
}

const BLANK = { platform: 'windows', version: '', notes: '', minSupported: '', downloadUrl: '', force: false };

function Create({ onClose, onSaved }: { onClose: () => void; onSaved: (id: string) => void }) {
  const [f, setF] = useState(BLANK);
  const [err, setErr] = useState('');
  const [busy, setBusy] = useState(false);
  const set = (p: Partial<typeof BLANK>) => setF(x => ({ ...x, ...p }));
  async function save() {
    setBusy(true); setErr('');
    try { const r = await api<{ id?: string }>('/platform/releases', 'POST', { ...f, minSupported: f.minSupported.trim() || undefined, downloadUrl: f.downloadUrl.trim() || undefined }); onSaved(r?.id ?? ''); } catch (e) { setErr(errText(e, tr('保存失败'))); } finally { setBusy(false); }
  }
  const ver = '\\d+(\\.\\d+){0,3}(-[0-9A-Za-z.\\-]+)?';
  return (
    <Sheet title={tr('登记新版本')} size="lg" onClose={onClose} dirty={!busy && JSON.stringify(f) !== JSON.stringify(BLANK)} onSubmit={() => void save()}
      footer={<>{err && <span role="alert" className="flex-1 text-sm text-[var(--lx-danger-text)]">{err}</span>}<Button variant="ghost" onClick={onClose}>{tr('取消')}</Button><Button type="submit" variant="primary" disabled={busy}>{busy ? tr('正在保存…') : tr('保存，去上传安装包')}</Button></>}>
      <FieldGrid>
        <Field label={tr('平台')}><Select value={f.platform} onChange={e => set({ platform: e.target.value })} options={PLATFORMS} /></Field>
        <Field label={tr('版本号')} required><TextInput value={f.version} onChange={e => set({ version: e.target.value })} required pattern={ver} title={tr('例如 1.2.0')} placeholder="1.2.0" /></Field>
      </FieldGrid>
      <Field label={tr('更新说明')} help={tr('用户更新时会看到。')}><TextArea rows={5} value={f.notes} onChange={e => set({ notes: e.target.value })} /></Field>
      <Field label={tr('外部下载地址')} help={tr('安装包放在别处时填写。不填就在下一步上传。')} optional><TextInput type="url" value={f.downloadUrl} onChange={e => set({ downloadUrl: e.target.value })} placeholder="https://…" /></Field>
      <Field label={tr('最低可用版本')} help={tr('比它旧的客户端必须更新才能继续使用。')} optional><TextInput value={f.minSupported} onChange={e => set({ minSupported: e.target.value })} pattern={ver} placeholder="1.0.0" disabled={f.force} /></Field>
      <CheckRow label={tr('所有旧版本都必须更新')} help={tr('用户不更新就不能继续使用，请谨慎打开。')} checked={f.force} onChange={force => set({ force })} />
    </Sheet>
  );
}
