// 技能的“上传”和“创建”对话框，版式参照 Claude：虚线拖放区、格式提示、安全扫描、上传/取消。
import { tr } from '../i18n';
import { useRef, useState } from 'react';
import { ArrowLeft, ShieldCheck, TriangleAlert, Upload, X } from 'lucide-react';
import { ApiError, api, apiUpload } from '../lib/api';
import { Button } from './Button';
import { Modal, cx, fieldCls, fieldStyle } from './ui';

type Scan = { status: 'ok' | 'warn'; findings: string[]; fileCount: number };
type Item = { file: File; state: 'scanning' | 'ok' | 'warn' | 'error'; name?: string; description?: string; findings?: string[]; error?: string; done?: boolean };

const ACCEPT = '.md,.zip,.skill,text/markdown,application/zip';

export function SkillUploadPage({ onClose, onDone }: { onClose: () => void; onDone: () => void }) {
  const [items, setItems] = useState<Item[]>([]);
  const [drag, setDrag] = useState(false);
  const [busy, setBusy] = useState(false);
  const input = useRef<HTMLInputElement>(null);

  async function add(list: File[]) {
    const fresh: Item[] = list.map(file => ({ file, state: 'scanning' }));
    setItems(prev => [...prev, ...fresh]);
    for (const it of fresh) {
      const fd = new FormData(); fd.append('file', it.file);
      try {
        const r = await apiUpload<{ name: string; description: string; scan: Scan }>('/skills/scan', fd);
        Object.assign(it, { state: r.scan.status, name: r.name, description: r.description, findings: r.scan.findings });
      } catch (e) { Object.assign(it, { state: 'error', error: e instanceof ApiError ? e.message : tr('无法读取该文件') }); }
      setItems(prev => [...prev]);
    }
  }

  const ready = items.filter(i => (i.state === 'ok' || i.state === 'warn') && !i.done);
  async function upload() {
    setBusy(true);
    for (const it of ready) {
      const fd = new FormData(); fd.append('file', it.file);
      try { await apiUpload('/skills', fd); it.done = true; } catch (e) { Object.assign(it, { state: 'error', error: e instanceof ApiError ? e.message : tr('上传失败') }); }
      setItems(prev => [...prev]);
    }
    setBusy(false);
    if (items.every(i => i.done)) { onDone(); onClose(); } else if (items.some(i => i.done)) onDone();
  }

  return (
    <div className="h-full overflow-y-auto">
      <div className="mx-auto px-6 pt-[72px] pb-16" style={{ maxWidth: 'calc(var(--lx-page-max) + 48px)' }}>
        <button type="button" onClick={onClose} className="inline-flex items-center gap-1.5 text-[15px] mb-6 hover:text-[var(--lx-text-2)]"><ArrowLeft size={16} />{tr('技能')}</button>
        <h1 className="lx-serif text-[32px] leading-tight font-medium">{tr('上传技能')}</h1>
        <p className="text-[15px] text-[var(--lx-text-2)] mt-2 mb-8">{tr('把技能添加到你的工作区。上传时会运行安全扫描。')}</p>
        <div className="text-[15px] font-medium mb-2">{tr('技能文件')}</div>
        <div
          onDragOver={e => { e.preventDefault(); setDrag(true); }} onDragLeave={() => setDrag(false)}
          onDrop={e => { e.preventDefault(); setDrag(false); add([...e.dataTransfer.files]); }}
          className={cx('rounded-2xl border border-dashed h-[146px] grid place-items-center text-center', drag ? 'border-[var(--lx-accent)] bg-[color-mix(in_srgb,var(--lx-accent)_6%,transparent)]' : 'border-[var(--lx-border-strong)]')}>
          <div>
            <Upload size={20} strokeWidth={1.5} className="mx-auto" />
            <div className="mt-3 text-[15px] text-[var(--lx-text-2)]">{tr('把技能文件拖放到这里，或')}<button type="button" className="underline underline-offset-4 mx-0.5" onClick={() => input.current?.click()}>{tr('浏览')}</button>{tr('，可一次添加多个')}</div>
          </div>
          <input ref={input} type="file" multiple accept={ACCEPT} className="hidden" onChange={e => { add([...(e.target.files ?? [])]); e.target.value = ''; }} />
        </div>
        <ul className="mt-3 text-[14px] text-[var(--lx-text-2)] list-disc pl-6 space-y-0.5">
          <li>{tr('.md 文件必须包含 YAML 格式的技能名称（name）和描述（description）')}</li>
          <li>{tr('.zip 或 .skill 文件必须包含 SKILL.md')}</li>
        </ul>

        <div className="mt-7 rounded-2xl border border-[var(--lx-border)] px-5 py-4">
          <div className="flex items-center justify-between text-[15px]">
            <span>{tr('安全扫描')}</span>
            {items.length === 0 && <span className="text-[14px] text-[var(--lx-text-2)]">{tr('上传时运行')}</span>}
          </div>
          {items.length > 0 && (
            <ul className="flex flex-col gap-2 mt-3 max-h-64 overflow-y-auto">
              {items.map((it, i) => (
                <li key={i} className="flex items-start gap-2 text-[13px]">
                  <span className="mt-0.5 shrink-0">{it.state === 'warn' || it.state === 'error' ? <TriangleAlert size={15} className={it.state === 'error' ? 'text-[var(--lx-danger)]' : 'text-[var(--lx-accent)]'} /> : <ShieldCheck size={15} className="text-[var(--lx-success)]" />}</span>
                  <span className="flex-1 min-w-0">
                    <span className="block text-[14px] truncate">{it.name ?? it.file.name}{it.done && <span className="ml-2 text-[var(--lx-success)]">{tr('已上传')}</span>}</span>
                    {it.state === 'scanning' && <span className="text-[var(--lx-text-2)]">{tr('扫描中…')}</span>}
                    {it.state === 'ok' && <span className="text-[var(--lx-text-2)]">{tr('未发现问题')}</span>}
                    {it.state === 'warn' && it.findings?.map(f => <span key={f} className="block text-[var(--lx-text-2)]">{f}</span>)}
                    {it.state === 'error' && <span className="text-[var(--lx-danger)]">{it.error}</span>}
                  </span>
                  {!it.done && <button type="button" aria-label={tr('移除')} className="text-[var(--lx-text-3)] hover:text-[var(--lx-text)]" onClick={() => setItems(items.filter((_, j) => j !== i))}><X size={14} /></button>}
                </li>
              ))}
            </ul>
          )}
        </div>

        <div className="flex items-center gap-3 mt-6">
          <Button variant="primary" disabled={ready.length === 0 || busy} onClick={upload}>{busy ? tr('上传中…') : ready.length > 1 ? tr('上传 {0} 个', ready.length) : tr('上传')}</Button>
          <Button onClick={onClose}>{tr('取消')}</Button>
          {items.length === 0 && <span className="text-[14px] text-[var(--lx-text-2)]">{tr('请选择文件以继续。')}</span>}
        </div>
      </div>
    </div>
  );
}

const slug = (s: string) => s.toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-+|-+$/g, '').slice(0, 64);

/** 手动创建：填写名称、说明和正文，保存为一个只含 SKILL.md 的技能 */
export function SkillCreateModal({ onClose, onDone }: { onClose: () => void; onDone: () => void }) {
  const [f, setF] = useState({ name: '', description: '', body: '' });
  const [err, setErr] = useState('');
  const [busy, setBusy] = useState(false);
  async function save(e: React.FormEvent) {
    e.preventDefault(); setErr(''); setBusy(true);
    const name = slug(f.name);
    const md = `---\nname: ${name}\ndescription: ${JSON.stringify(f.description.trim())}\n---\n\n${f.body.trim()}\n`;
    const fd = new FormData(); fd.append('file', new Blob([md], { type: 'text/markdown' }), `${name}.md`);
    try { await apiUpload('/skills', fd); onDone(); onClose(); } catch (x) { setErr(x instanceof ApiError ? x.message : tr('保存失败')); } finally { setBusy(false); void api; }
  }
  const lbl = 'flex flex-col gap-1.5 text-sm';
  return (
    <Modal title={tr('创建技能')} onClose={onClose}>
      <form onSubmit={save} className="flex flex-col gap-4">
        <label className={lbl}>{tr('名称（小写字母、数字和连字符）')}<input className={fieldCls} style={fieldStyle} value={f.name} onChange={e => setF({ ...f, name: e.target.value })} required placeholder="meeting-notes" autoFocus /></label>
        <label className={lbl}>{tr('什么时候使用它（说明）')}<input className={fieldCls} style={fieldStyle} value={f.description} onChange={e => setF({ ...f, description: e.target.value })} required maxLength={1024} placeholder={tr('整理会议记录并列出待办')} /></label>
        <label className={lbl}>{tr('指令')}<textarea className={cx(fieldCls, 'h-auto py-2')} style={fieldStyle} rows={8} value={f.body} onChange={e => setF({ ...f, body: e.target.value })} required placeholder={tr('用 Markdown 写下模型应该怎么做')} /></label>
        {slug(f.name) && slug(f.name) !== f.name && <div className="text-[13px] text-[var(--lx-text-2)]">{tr('将保存为 ')}{slug(f.name)}</div>}
        {err && <div className="text-sm text-[var(--lx-danger)]" role="alert">{err}</div>}
        <div className="flex justify-end gap-2"><Button onClick={onClose}>{tr('取消')}</Button><Button type="submit" variant="primary" disabled={busy || !slug(f.name)}>{busy ? tr('保存中…') : tr('保存')}</Button></div>
      </form>
    </Modal>
  );
}
