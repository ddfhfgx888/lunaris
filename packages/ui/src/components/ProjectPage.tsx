// 单个项目的页面，对照 Claude：左边是在项目里开始新对话和项目内的对话列表，右边是项目指令和项目文件（可上传文件夹）。
// 项目里的所有对话共享这份指令和文件。
import { locale, tr } from '../i18n';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { ArrowLeft, ArrowUp, ChevronRight, FileText, Folder, FolderUp, Laptop, Pencil, Plus, Trash2 } from 'lucide-react';
import { api, ApiError, apiUpload } from '../lib/api';
import { KBPicker, useKBs } from './KBPicker';
import { confirmDialog, confirmThen } from '../lib/dialogs';
import { Button } from './Button';
import { CodeSetup } from './Code';
import type { CodeInfo } from './Sidebar';
import { IconButton, Modal, cx, fieldCls, fieldStyle } from './ui';

type PFile = { id: string; name: string; mime: string; size: number; readable: boolean };
type DeviceOpt = { id: string; name: string; online?: boolean; selectable?: boolean };
type Detail = { id: string; name: string; instructions: string; defaultModel: string; files: PFile[]; code?: CodeInfo | null; deviceId?: string | null; visibility?: 'private' | 'team'; mine?: boolean; canManage?: boolean; kbIds?: string[] };
type PChat = { pinned?: boolean; id: string; title: string; updatedAt: string };

const kb = (n: number) => (n >= 1 << 20 ? `${(n / (1 << 20)).toFixed(1)} MB` : `${Math.max(1, Math.round(n / 1024))} KB`);
const when = (s: string) => new Date(s).toLocaleDateString(locale, { month: 'short', day: 'numeric' });
const SKIP = /(^|\/)(node_modules|\.git|\.next|dist|build|target|__pycache__|\.venv)(\/|$)/;
const MAX_FILES = 200;

type Node = { name: string; dirs: Map<string, Node>; files: PFile[] };
function buildTree(files: PFile[]): Node {
  const root: Node = { name: '', dirs: new Map(), files: [] };
  for (const f of files) {
    const parts = f.name.split('/');
    let n = root;
    for (const d of parts.slice(0, -1)) {
      if (!n.dirs.has(d)) n.dirs.set(d, { name: d, dirs: new Map(), files: [] });
      n = n.dirs.get(d)!;
    }
    n.files.push({ ...f, name: parts[parts.length - 1] });
  }
  return root;
}

function Tree({ node, onDelete, depth = 0 }: { node: Node; onDelete: (f: PFile) => void; depth?: number }) {
  return (
    <>
      {[...node.dirs.values()].sort((a, b) => a.name.localeCompare(b.name)).map(d => (
        <details key={d.name} open={depth < 1} className="group">
          <summary className="flex items-center gap-1.5 h-8 cursor-pointer select-none list-none text-[14px] hover:bg-[var(--lx-hover)] rounded-md" style={{ paddingLeft: depth * 14 + 4 }}>
            <ChevronRight size={13} className="transition-transform duration-150 ease-[var(--lx-ease-out)] group-open:rotate-90 text-[var(--lx-text-3)]" /><Folder size={15} className="text-[var(--lx-text-2)]" />{d.name}
          </summary>
          <Tree node={d} onDelete={onDelete} depth={depth + 1} />
        </details>
      ))}
      {node.files.sort((a, b) => a.name.localeCompare(b.name)).map(f => (
        <div key={f.id} className="group/f flex items-center gap-2 h-8 text-[14px] hover:bg-[var(--lx-hover)] rounded-md pr-1" style={{ paddingLeft: depth * 14 + 22 }}>
          <FileText size={15} className="shrink-0 text-[var(--lx-text-2)]" />
          <span className="flex-1 min-w-0 truncate" title={f.name}>{f.name}</span>
          {!f.readable && <span className="text-[11px] text-[var(--lx-text-3)] shrink-0" title={tr('模型读不了这个文件的文字内容')}>{tr('不可读')}</span>}
          <span className="text-xs text-[var(--lx-text-3)] shrink-0">{kb(f.size)}</span>
          <button type="button" aria-label={tr('删除 {0}', f.name)} onClick={() => onDelete(f)} className="lx-hover-reveal text-[var(--lx-text-3)] hover:text-[var(--lx-danger)]"><Trash2 size={14} /></button>
        </div>
      ))}
    </>
  );
}

export function ProjectPage({ id, assistants = [], models, onBack, onOpenChat, onStartChat, onChanged }: {
  id: string; models: { id: string; displayName: string }[]; onBack: () => void;
  assistants?: {id:string;name:string}[];
  onOpenChat: (chatId: string) => void; onStartChat: (projectId: string, text: string, assistant: string) => void; onChanged: () => void;
}) {
  const [inTeam, setInTeam] = useState(false);
  useEffect(() => { api('/team').then(() => setInTeam(true)).catch(() => {}); }, []);
  const [p, setP] = useState<Detail | null>(null);
  const [chats, setChats] = useState<PChat[] | null>(null);
  const [devices, setDevices] = useState<DeviceOpt[]>([]);
  const [assistant, setAssistant] = useState('');
  const [text, setText] = useState('');
  const [editIns, setEditIns] = useState<string | null>(null);
  const [name, setName] = useState<string | null>(null);
  const [busy, setBusy] = useState('');
  const [msg, setMsg] = useState('');
  const fileIn = useRef<HTMLInputElement>(null);
  const dirIn = useRef<HTMLInputElement>(null);

  const load = useCallback(() => {
    api<Detail>(`/projects/${id}`).then(setP).catch(() => setP(null));
    api<{ data: PChat[] }>(`/chats?projectId=${id}`).then(r => setChats(r.data)).catch(() => setChats([]));
    api<{ data: { id?: string; deviceId?: string; name?: string; deviceName?: string; online?: boolean; selectable?: boolean }[] }>('/me/devices')
      .then(r => setDevices(r.data.map(d => ({ id: d.id ?? d.deviceId ?? '', name: d.name ?? d.deviceName ?? '', online: d.online, selectable: d.selectable })).filter(d => d.id)))
      .catch(() => {});
  }, [id]);
  useEffect(load, [load]);
  const [query,setQuery]=useState('');
  const [sort,setSort]=useState('recent');
  const [unreadable,setUnreadable]=useState(false);
  useEffect(()=>{setQuery('');setUnreadable(false);setSort('recent')},[id]);
  const term=query.trim().toLowerCase();
  const files=useMemo(()=>(p?.files??[]).filter(f=>(!unreadable||!f.readable)&&f.name.toLowerCase().includes(term)),[term,p?.files,unreadable]);
  const tree=useMemo(()=>buildTree(files),[files]);
  const results=useMemo(()=>chats?.filter(c=>(c.title||tr('新对话')).toLowerCase().includes(term)).sort((a,b)=>
    Number(!!b.pinned)-Number(!!a.pinned) || (sort==='title' ? a.title.localeCompare(b.title,locale) :
    (Date.parse(b.updatedAt)-Date.parse(a.updatedAt))*(sort==='oldest'?-1:1))),[chats,term,sort]);
  const patch = async (body: Record<string, unknown>) => { try { await api(`/projects/${id}`, 'PATCH', body); load(); onChanged(); } catch (e) { setMsg(e instanceof ApiError ? e.message : tr('保存失败')); } };

  async function upload(list: File[], withPath: boolean) {
    let files = list.filter(f => !SKIP.test(f.webkitRelativePath || f.name));
    const skippedDirs = list.length - files.length;
    const over = Math.max(0, files.length - MAX_FILES);
    files = files.slice(0, MAX_FILES);
    if (!files.length) { setMsg(tr('没有可上传的文件')); return; }
    let ok = 0, bad = 0;
    for (let i = 0; i < files.length; i++) {
      setBusy(tr('正在上传 {0} / {1}', i + 1, files.length));
      const fd = new FormData();
      fd.append('file', files[i]);
      if (withPath && files[i].webkitRelativePath) fd.append('path', files[i].webkitRelativePath);
      try { await apiUpload(`/projects/${id}/files`, fd); ok++; } catch { bad++; }
    }
    setBusy('');
    setMsg(tr('已添加 {0} 个文件{1}{2}{3}', ok, bad ? tr('，{0} 个失败（可能超过 20MB）', bad) : '', skippedDirs ? tr('，已忽略 {0} 个依赖/构建目录里的文件', skippedDirs) : '', over ? tr('，超出 {0} 个的部分未上传', MAX_FILES) : ''));
    load(); onChanged();
  }

  const teamKbs = useKBs(inTeam);
  if (!p) return <div className="h-full grid place-items-center text-[var(--lx-text-2)]">{tr('加载中…')}</div>;
  return (
    <div className="h-full overflow-y-auto">
      <div className="mx-auto px-6 pt-[64px] pb-16 max-md:pt-14" style={{ maxWidth: 'calc(var(--lx-page-max) + 160px)' }}>
        <button type="button" onClick={onBack} className="inline-flex items-center gap-1.5 text-[14px] text-[var(--lx-text-2)] hover:text-[var(--lx-text)] mb-4"><ArrowLeft size={15} />{tr('返回')}</button>
        <div className="flex items-center gap-3 mb-6">
          {name === null ? (
            <>
              <h1 className="min-w-0 [overflow-wrap:anywhere] lx-serif text-[32px] leading-tight font-medium">{p.name}</h1>
              {p.canManage!==false && <IconButton label={tr('重命名')} onClick={() => setName(p.name)}><Pencil size={16} /></IconButton>}
            </>
          ) : (
            <form className="flex gap-2 flex-1" onSubmit={e => { e.preventDefault(); if (name.trim()) patch({ name: name.trim() }); setName(null); }}>
              <input autoFocus className={cx(fieldCls, 'text-[20px] h-11')} style={fieldStyle} value={name} onChange={e => setName(e.target.value)} />
              <Button type="submit" variant="primary">{tr('保存')}</Button><Button onClick={() => setName(null)}>{tr('取消')}</Button>
            </form>
          )}
        </div>

        <div className="mb-5 flex flex-wrap items-center gap-2">
          <input type="search" className={cx(fieldCls,'min-w-0 flex-1 basis-56')} style={fieldStyle} aria-label={tr('搜索对话标题或文件路径')} placeholder={tr('搜索对话标题或文件路径')} value={query} onChange={e=>setQuery(e.target.value)} />
          <select className={cx(fieldCls,'!w-auto')} style={fieldStyle} aria-label={tr('对话排序')} value={sort} onChange={e=>setSort(e.target.value)}>
            <option value="recent">{tr('最近更新优先')}</option><option value="oldest">{tr('最早更新优先')}</option><option value="title">{tr('按标题排序')}</option>
          </select>
        </div>
        <div className="grid gap-8 lg:grid-cols-[minmax(0,1fr)_340px]">
          <section className="min-w-0" aria-label={tr('项目对话')}>
            <form onSubmit={e => { e.preventDefault(); if (text.trim()) onStartChat(p.id, text.trim(), assistant); }} className="lx-composer flex items-end gap-2 p-3 mb-6" style={{ borderRadius: 'var(--lx-radius-input)' }}>
              <div className="flex-1 min-w-0">
              <textarea rows={2} value={text} onChange={e => setText(e.target.value)} aria-label={tr('在此项目中开始新对话')} placeholder={tr('在这个项目里开始新对话…')}
                onKeyDown={e => { if (e.key === 'Enter' && !e.shiftKey && !e.nativeEvent.isComposing) { e.preventDefault(); if (text.trim()) onStartChat(p.id, text.trim(), assistant); } }}
                className="w-full bg-transparent outline-none resize-none text-[16px] leading-[1.5] px-1.5" />
              {assistants.length>0&&<select className="max-w-full text-xs bg-transparent rounded-full px-1 py-1 text-[var(--lx-text-2)]" aria-label={tr('助手')} value={assistant} onChange={e=>setAssistant(e.target.value)}>
                <option value="">{tr('不使用助手')}</option>
                {assistants.map(a=><option key={a.id} value={a.id}>{a.name}</option>)}
              </select>}
              </div>
              <button type="submit" aria-label={tr('发送')} disabled={!text.trim()} className="grid place-items-center h-9 w-9 rounded-full bg-[var(--lx-accent)] text-[var(--lx-accent-fg)] disabled:opacity-35 disabled:pointer-events-none"><ArrowUp size={18} strokeWidth={2.5} /></button>
            </form>
            {chats && chats.length === 0 && <p className="text-[var(--lx-text-2)] text-[15px]">{tr('这个项目里还没有对话。在上面输入内容开始第一个对话，它会自动带上项目的指令和文件。')}</p>}
            <ul className="flex flex-col">
              {!!chats?.length && !results?.length && <li className="text-sm text-[var(--lx-text-2)]">{tr('没有匹配的对话')}</li>}
              {results?.map(c => (
                <li key={c.id}>
                  <button type="button" onClick={() => onOpenChat(c.id)} className="w-full flex items-center gap-3 px-3 py-3 -mx-3 rounded-xl text-left hover:bg-[var(--lx-hover)] border-b border-transparent">
                    <span className="flex-1 min-w-0 truncate text-[15px]">{c.title || tr('新对话')}</span>
                    <span className="text-[13px] text-[var(--lx-text-3)] shrink-0">{when(c.updatedAt)}</span>
                  </button>
                </li>
              ))}
            </ul>
          </section>

          <aside className="min-w-0 flex flex-col gap-4" aria-label={tr('项目设置')}>
            <div className="rounded-xl border border-[var(--lx-border)] bg-[var(--lx-surface)] p-4">
              <div className="flex items-center justify-between mb-2"><h2 className="text-[15px] font-medium">{tr('指令')}</h2>{p.canManage!==false && <IconButton label={tr('编辑指令')} onClick={() => setEditIns(p.instructions)}><Pencil size={15} /></IconButton>}</div>
              <p className="text-[14px] text-[var(--lx-text-2)] whitespace-pre-wrap line-clamp-6">{p.instructions || tr('添加指令，让这个项目里的所有对话按你的要求回答。')}</p>
            </div>

            <div className="rounded-xl border border-[var(--lx-border)] bg-[var(--lx-surface)] p-4">
              <div className="flex items-center justify-between mb-2">
                <h2 className="text-[15px] font-medium">{tr('文件')}<span className="ml-2 text-xs font-normal text-[var(--lx-text-3)]">{p.files.length}{tr(' 个')}</span></h2>
                <div className="flex">
                  <IconButton label={tr('添加文件')} onClick={() => fileIn.current?.click()}><Plus size={17} /></IconButton>
                  <IconButton label={tr('添加文件夹')} onClick={() => dirIn.current?.click()}><FolderUp size={17} /></IconButton>
                </div>
              </div>
              {!!p.files.length && <div className="flex flex-wrap gap-2 justify-between mb-2 text-xs text-[var(--lx-text-2)]">
                <span>{tr('匹配 {0} 个文件，共 {1}',files.length,kb(files.reduce((total,f)=>total+f.size,0)))}</span>
                <label className="inline-flex gap-1"><input type="checkbox" checked={unreadable} onChange={e=>setUnreadable(e.target.checked)}/>{tr('只看不可读')}</label>
              </div>}
              <input ref={fileIn} type="file" multiple className="hidden" onChange={e => { upload([...(e.target.files ?? [])], false); e.target.value = ''; }} />
              <input ref={dirIn} type="file" multiple className="hidden" onChange={e => { upload([...(e.target.files ?? [])], true); e.target.value = ''; }}
                {...({ webkitdirectory: '', directory: '' } as Record<string, string>)} />
              {p.files.length === 0 && <p className="text-[14px] text-[var(--lx-text-2)]">{tr('添加文档、代码或整个文件夹，项目里的对话都能引用它们。')}</p>}
              <div className="max-h-[360px] overflow-y-auto -mx-1"><Tree node={tree} onDelete={async f => { if (await confirmThen({ title: tr('删除文件'), message: tr('从项目里删除「{0}」？', f.name), confirmText: tr('删除') }, () => api(`/projects/${id}/files/${f.id}`, 'DELETE'))) { load(); onChanged(); } }} /></div>
              {busy && <div className="mt-2 text-[13px] text-[var(--lx-text-2)]" role="status">{busy}</div>}
              {msg && !busy && <div className="mt-2 text-[13px] text-[var(--lx-text-2)]" role="status">{msg}</div>}
            </div>

            {inTeam && (
              <div className="rounded-xl border border-[var(--lx-border)] bg-[var(--lx-surface)] p-4">
                <h2 className="text-[15px] font-medium mb-2">{tr('团队')}</h2>
                <label className="flex items-center gap-2 text-[14px]">
                  <input type="checkbox" checked={p.visibility === 'team'} disabled={p.mine === false}
                    onChange={async e => { const team = e.target.checked; if (team || await confirmDialog(tr('改回个人项目后，团队成员将看不到它，里面的团队对话也会收回。继续吗？'))) patch({ visibility: team ? 'team' : 'private' }); }} />{tr('团队项目（成员可见）')}</label>
                <div className="mt-2 -ml-2.5"><KBPicker align="left" list={teamKbs} value={p.kbIds ?? []} onChange={ids => patch({ kbIds: ids })} /></div>
              </div>
            )}
            {p.mine !== false && <div className="rounded-xl border border-[var(--lx-border)] bg-[var(--lx-surface)] p-4">
              <div className="flex items-center justify-between mb-1"><h2 className="text-[15px] font-medium">{tr('Code 关联')}</h2>
                {p.code ? <button type="button" className="text-[13px] text-[var(--lx-text-2)] hover:text-[var(--lx-text)]" onClick={() => patch({ code: null })}>{tr('取消关联')}</button> : null}</div>
              <p className="text-[13px] text-[var(--lx-text-2)] mb-2">{p.code ? tr('在 Code 模式里选这个项目开始会话时，会沿用下面的环境、仓库和权限，并带上项目文件。') : tr('给项目指定一个工作环境和 Git 仓库，之后在 Code 模式里一键开始。')}</p>
              {p.code
                ? <CodeSetup value={p.code} desktop={false} onChange={c => { setP({ ...p, code: c }); patch({ code: { environment: c.environment, repo: c.repo || undefined, branch: c.branch || undefined, permission: c.permission } }); }} />
                : <Button onClick={() => patch({ code: { environment: 'cloud', permission: 'ask' } })}>{tr('关联 Code 环境')}</Button>}
            </div>}

            <div className="rounded-xl border border-[var(--lx-border)] bg-[var(--lx-surface)] p-4">
              <div className="flex items-center gap-2 mb-1"><Laptop size={15} className="text-[var(--lx-text-2)]" /><h2 className="text-[15px] font-medium">{tr('远程主机')}</h2></div>
              <p className="text-[13px] text-[var(--lx-text-2)] mb-2">{tr('绑定一台开启远程控制的电脑后，项目里的总对话、子线程与普通对话都可直接远程读取该主机已授权的目录。')}</p>
              <select className={fieldCls} style={fieldStyle} disabled={p.mine===false} aria-label={tr('项目远程主机')} value={p.deviceId ?? ''} onChange={e => patch({ deviceId: e.target.value || null })}>
                <option value="">{tr('不绑定远程主机')}</option>
                {devices.map(d => (
                  <option key={d.id} value={d.id}>{d.name}{d.online === false ? tr('（离线）') : d.selectable === false ? tr('（未开远程）') : tr('（在线）')}</option>
                ))}
              </select>
            </div>

            <div className="rounded-xl border border-[var(--lx-border)] bg-[var(--lx-surface)] p-4">
              <h2 className="text-[15px] font-medium mb-2">{tr('默认模型')}</h2>
              <select className={fieldCls} style={fieldStyle} disabled={p.canManage===false} aria-label={tr('默认模型')} value={p.defaultModel} onChange={e => patch({ defaultModel: e.target.value })}>
                <option value="">{tr('不指定')}</option>{models.map(m => <option key={m.id} value={m.id}>{m.displayName}</option>)}
              </select>
            </div>
            {p.canManage !== false && <Button onClick={async () => { if (await confirmThen({ title: tr('删除项目'), message: tr('删除项目「{0}」及其文件？项目里的对话会保留。', p.name), confirmText: tr('删除') }, () => api(`/projects/${id}`, 'DELETE'))) { onChanged(); onBack(); } }}>{tr('删除项目')}</Button>}
          </aside>
        </div>
      </div>

      {editIns !== null && (
        <Modal title={tr('项目指令')} onClose={() => setEditIns(null)}>
          <textarea className={cx(fieldCls, 'h-auto py-2')} style={fieldStyle} rows={10} value={editIns} onChange={e => setEditIns(e.target.value)} placeholder={tr('例如：用中文回答；代码用 TypeScript；先给结论再展开。')} autoFocus />
          <div className="flex justify-end gap-2 mt-3"><Button onClick={() => setEditIns(null)}>{tr('取消')}</Button><Button variant="primary" onClick={() => { patch({ instructions: editIns }); setEditIns(null); }}>{tr('保存')}</Button></div>
        </Modal>
      )}
    </div>
  );
}
