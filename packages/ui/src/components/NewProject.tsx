// 新建项目弹窗，对照 Claude：名称（左侧带项目图标）、目标（可选）、背景资料（可选，文件或文件夹）、取消 / 创建项目。
import { tr } from '../i18n';
import { useEffect, useRef, useState } from 'react';
import { File as FileIcon, Folder, FolderUp, Layers, Plus, X } from 'lucide-react';
import { ApiError, api, apiUpload } from '../lib/api';
import { showToast } from '../lib/copy';
import { Button } from './Button';
import { Modal, cx, fieldCls, fieldStyle } from './ui';

const SKIP = /(^|\/)(node_modules|\.git|\.next|dist|build|target|__pycache__|\.venv)(\/|$)/;
const MAX_FILES = 200;

export function NewProjectModal({ onClose, onCreated }: { onClose: () => void; onCreated: (id: string, mainChatId?: string) => void }) {
  const [name, setName] = useState('');
  const [goal, setGoal] = useState('');
  const [files, setFiles] = useState<File[]>([]);
  const filesRef = useRef(files);
  filesRef.current = files;
  const [drag, setDrag] = useState(false);
  const [busy, setBusy] = useState('');
  const [err, setErr] = useState('');
  const [inTeam, setInTeam] = useState(false);
  const [teamProj, setTeamProj] = useState(false);
  useEffect(() => { api('/team').then(() => setInTeam(true)).catch(() => {}); }, []);
  const fileIn = useRef<HTMLInputElement>(null);
  const dirIn = useRef<HTMLInputElement>(null);

  const add = (list: File[]) => {
    const keep = list.filter(f => !SKIP.test(f.webkitRelativePath || f.name));
    const now = [...filesRef.current, ...keep];
    if (now.length > MAX_FILES) showToast(tr('一次最多添加 {0} 个文件，有 {1} 个没有加入；可以建好项目后再到文件库里添加', MAX_FILES, now.length - MAX_FILES), 'err');
    setFiles(now.slice(0, MAX_FILES));
  };
  // 拖放时目录里的文件要递归取出来
  async function fromDrop(items: DataTransferItemList) {
    const out: File[] = [];
    const walk = async (entry: FileSystemEntry, prefix: string): Promise<void> => {
      if (entry.isFile) {
        const f = await new Promise<File>((res, rej) => (entry as FileSystemFileEntry).file(res, rej));
        Object.defineProperty(f, 'webkitRelativePath', { value: prefix + f.name });
        out.push(f);
      } else if (entry.isDirectory && !SKIP.test(prefix + entry.name)) {
        const reader = (entry as FileSystemDirectoryEntry).createReader();
        for (;;) {
          const batch = await new Promise<FileSystemEntry[]>((res, rej) => reader.readEntries(res, rej));
          if (!batch.length) break;
          for (const e of batch) await walk(e, prefix + entry.name + '/');
        }
      }
    };
    for (const it of [...items]) { const e = it.webkitGetAsEntry?.(); if (e) await walk(e, ''); }
    add(out);
  }

  async function create(e: React.FormEvent) {
    e.preventDefault(); setErr(''); setBusy(tr('创建中…'));
    try {
      const r = await api<{ id: string; mainChatId?: string }>('/projects', 'POST', { name: name.trim(), goal: goal.trim() || undefined, visibility: teamProj ? 'team' : undefined });
      let bad = 0;
      for (let i = 0; i < files.length; i++) {
        setBusy(tr('正在添加资料 {0} / {1}', i + 1, files.length));
        const fd = new FormData();
        fd.append('file', files[i]);
        if (files[i].webkitRelativePath) fd.append('path', files[i].webkitRelativePath);
        try { await apiUpload(`/projects/${r.id}/files`, fd); } catch { bad++; }
      }
      if (bad) showToast(tr('有 {0} 个文件没有添加成功（可能超过 20MB），可稍后在项目的文件库里再添加', bad), 'err');
      onCreated(r.id, r.mainChatId);
    } catch (x) { setErr(x instanceof ApiError ? x.message : tr('创建失败')); setBusy(''); }
  }

  return (
    <Modal title={tr('新建项目')} onClose={onClose}>
      <form onSubmit={create} className="flex flex-col gap-4">
        <label className="flex flex-col gap-1.5 text-[14px]">{tr('名称')}<span className="relative">
            <Layers size={16} className="absolute left-3 top-1/2 -translate-y-1/2 text-[var(--lx-text-2)]" />
            <input className={cx(fieldCls, 'pl-9')} style={fieldStyle} value={name} onChange={e => setName(e.target.value)} placeholder={tr('例如：接口性能优化')} maxLength={80} autoFocus required />
          </span>
        </label>
        <label className="flex flex-col gap-1.5 text-[14px]"><span>{tr('目标')}<span className="ml-1.5 text-[13px] text-[var(--lx-text-2)]">{tr('（可选）')}</span></span>
          <textarea className={cx(fieldCls, 'h-auto py-2 resize-y')} style={fieldStyle} rows={3} value={goal} onChange={e => setGoal(e.target.value)} placeholder={tr('例如：敲定第三季度发布计划')} maxLength={2000} />
        </label>
        <div className="rounded-xl border border-[var(--lx-border)] p-3">
          <div className="flex items-center justify-between mb-2">
            <div className="text-[14px]">{tr('背景资料')}<span className="ml-1.5 text-[13px] text-[var(--lx-text-2)]">{tr('（可选）')}</span></div>
            <div className="flex gap-1">
              <button type="button" aria-label={tr('添加文件')} title={tr('添加文件')} onClick={() => fileIn.current?.click()} className="grid place-items-center h-7 w-7 rounded-md hover:bg-[var(--lx-hover)]"><Plus size={16} /></button>
              <button type="button" aria-label={tr('添加文件夹')} title={tr('添加文件夹')} onClick={() => dirIn.current?.click()} className="grid place-items-center h-7 w-7 rounded-md hover:bg-[var(--lx-hover)]"><FolderUp size={16} /></button>
            </div>
          </div>
          <div onDragOver={e => { e.preventDefault(); setDrag(true); }} onDragLeave={() => setDrag(false)}
            onDrop={e => { e.preventDefault(); setDrag(false); fromDrop(e.dataTransfer.items); }}
            className={cx('rounded-lg border border-dashed grid place-items-center text-[14px] text-[var(--lx-text-2)] text-center px-3', files.length ? 'py-3' : 'h-[52px]', drag ? 'border-[var(--lx-accent)] bg-[color-mix(in_srgb,var(--lx-accent)_6%,transparent)]' : 'border-[var(--lx-border-strong)]')}>
            {files.length === 0 ? <span>{tr('把文件或文件夹拖到这里，或手动添加')}</span> : (
              <ul className="w-full max-h-40 overflow-y-auto text-left text-[13px] text-[var(--lx-text)]">
                {files.map((f, i) => (
                  <li key={i} className="flex items-center gap-2 h-7">
                    {f.webkitRelativePath ? <Folder size={14} className="shrink-0 text-[var(--lx-text-2)]" /> : <FileIcon size={14} className="shrink-0 text-[var(--lx-text-2)]" />}
                    <span className="flex-1 min-w-0 truncate">{f.webkitRelativePath || f.name}</span>
                    <button type="button" aria-label={tr('移除')} onClick={() => setFiles(files.filter((_, j) => j !== i))} className="text-[var(--lx-text-3)] hover:text-[var(--lx-text)]"><X size={13} /></button>
                  </li>
                ))}
              </ul>
            )}
          </div>
          <input ref={fileIn} type="file" multiple className="hidden" onChange={e => { add([...(e.target.files ?? [])]); e.target.value = ''; }} />
          <input ref={dirIn} type="file" multiple className="hidden" onChange={e => { add([...(e.target.files ?? [])]); e.target.value = ''; }}
            {...({ webkitdirectory: '', directory: '' } as Record<string, string>)} />
        </div>
        {inTeam && (
          <label className="flex items-start gap-2 text-[14px]">
            <input type="checkbox" className="mt-1" checked={teamProj} onChange={e => setTeamProj(e.target.checked)} />
            <span>{tr('团队项目')}<span className="block text-[13px] text-[var(--lx-text-2)]">{tr('成员都能看到指令和文件，项目里的对话默认团队可见。')}</span></span>
          </label>
        )}
        {err && <div className="text-sm text-[var(--lx-danger)]" role="alert">{err}</div>}
        <div className="flex justify-end gap-2">
          <Button onClick={onClose}>{tr('取消')}</Button>
          <Button type="submit" variant="primary" disabled={!name.trim() || !!busy}>{busy || tr('创建项目')}</Button>
        </div>
      </form>
    </Modal>
  );
}
