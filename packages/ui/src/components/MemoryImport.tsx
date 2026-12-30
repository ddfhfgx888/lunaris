// 设置 → 记忆 → “从其他 AI 应用导入”向导：选来源 → 看导出步骤 → 上传 / 粘贴 → 预览勾选 → 确认导入 → 进度与结果（可撤销）。
// 后端：POST /me/memory-import/preview、GET /me/memory-import/{id}、POST /me/memory-import/apply、POST /me/memory-import/{id}/undo。
// 桌面端“从本机读取”需要主进程读取 ~/.claude、~/.codex 后交给同一个上传接口，见 api/CHANGES.md 第 70 节。
import { tr } from '../i18n';
import { useEffect, useMemo, useRef, useState } from 'react';
import { api, ApiError, apiUpload } from '../lib/api';
import { showToast } from '../lib/copy';
import { confirmDialog } from '../lib/dialogs';
import { money } from '../lib/money';
import { Button } from './Button';
import { Modal, Switch, cx, fieldCls, fieldStyle } from './ui';

type SourceKey = 'chatgpt' | 'claude' | 'gemini' | 'claude_code' | 'codex';
type Mode = 'paste' | 'upload';

type Stats = { memories: number; projects: number; assistants: number; chats: number; sessions: number; messages: number; files: number; skippedFiles: number; badLines: number };
type PMemory = { id: string; text: string; source: string; category: string; origin?: string; duplicate?: boolean; sensitive?: string };
type PFile = { name: string; size: number; skipped?: string };
type PProject = { id: string; kind: 'project' | 'code'; name: string; description?: string; source: string; cwd?: string; instructionsPreview: string; instructionsLength: number; files: PFile[]; chatCount: number; starter?: boolean; conflictProjectId?: string };
type PAssistant = { id: string; name: string; source: string; origin?: string; instructionsPreview: string; instructionsLength: number };
type PChat = { id: string; kind: 'chat' | 'session'; title: string; source: string; projectRef?: string; cwd?: string; createdAt?: string; messageCount: number; truncated?: boolean; sample: { role: string; text: string }[] };
type Distill = { available: boolean; defaultEnabled: boolean; reason?: string; model?: string; estInputTokens?: number; estOutputTokens?: number; estCost?: number; symbol?: string };
type Preview = { formats: string[]; stats: Stats; memories: PMemory[]; projects: PProject[]; assistants: PAssistant[]; chats: PChat[]; warnings: string[]; skippedFiles: PFile[]; aiDistill: Distill };
type Count = { imported: number; merged?: number; skipped: number; failed: number };
type Result = { memories: Count; projects: Count; files: Count; assistants: Count; chats: Count; messages: number; distill?: { ok: boolean; error?: string; imported?: number; model?: string };
  items: { kind: string; id: string; name: string; status: string; reason?: string }[]; undone?: Record<string, number> };
export type ImportJob = { id: string; status: 'parsing' | 'ready' | 'applying' | 'done' | 'failed' | 'undone' | 'expired'; progress: number; format: string; filename: string; size: number;
  stats?: Stats; error?: string | null; result?: Result | null; preview?: Preview; createdAt: string };

export const SOURCE_LABEL: Record<string, string> = { chatgpt: 'ChatGPT', claude: 'Claude', gemini: 'Gemini', claude_code: 'Claude Code', codex: 'Codex', other: tr('其他应用') };
const KIND_LABEL: Record<string, string> = { memory: tr('记忆'), project: tr('项目'), file: tr('文件'), assistant: tr('助手指令'), chat: tr('对话') };

// 每个来源的导出步骤。网页版的菜单名称各家会调整，写明“以官方界面为准”。
const GUIDES: Record<SourceKey, { title: string; desc: string; modes: Mode[]; paste?: string[]; upload: string[]; accept: string; folder?: boolean }> = {
  chatgpt: {
    title: 'ChatGPT', desc: tr('已保存的记忆、导出的对话与项目里的对话'), modes: ['paste', 'upload'], accept: '.zip,.json',
    paste: [tr('打开 ChatGPT → 设置 → 个性化 → 记忆 → “管理记忆”（菜单名称以官方界面为准）。'), tr('ChatGPT 没有“导出记忆”按钮：把列表里的条目复制出来，每行一条粘贴到下面。'), tr('也可以在 ChatGPT 里问一句“逐条列出你记住的关于我的所有信息”，把回答粘贴过来。')],
    upload: [tr('打开 ChatGPT → 设置 → 数据控制 → “导出数据”，确认后会收到一封带下载链接的邮件（以官方界面为准）。'), tr('下载得到一个 zip，直接上传整个 zip 即可（里面的 conversations.json 是全部对话；chat.html、图片等会自动跳过）。'), tr('导出文件里没有项目名称、项目指令和项目文件：项目里的对话会归到“ChatGPT 项目 xxxx”下，导入前可以改名。')],
  },
  claude: {
    title: 'Claude', desc: tr('记忆 / 个性化偏好、导出的对话与 Projects'), modes: ['paste', 'upload'], accept: '.zip,.json',
    paste: [tr('打开 Claude → 设置，找到“记忆”或个性化偏好（位置以官方界面为准），复制记忆内容或偏好文本。'), tr('粘贴到下面，每行一条；Markdown 列表、编号都会自动去掉。')],
    upload: [tr('打开 Claude → 设置 → 隐私 → “导出数据”，稍后会收到一封带下载链接的邮件（以官方界面为准）。'), tr('上传下载到的 zip：conversations.json 导入为对话，projects.json 导入为项目（名称、指令、知识库文本），memories.json（如果有）导入为记忆；users.json 是账号资料，不会导入。'), tr('导出文件里对话与项目没有关联，对话会作为独立对话导入。')],
  },
  gemini: {
    title: tr('Gemini 等其他应用'), desc: tr('粘贴“已保存的信息”或任意记忆文本'), modes: ['paste', 'upload'], accept: '.txt,.md,.json,.zip',
    paste: [tr('在 Gemini 的设置里找到“保存的信息”（Saved info，名称以官方界面为准），或其他助手里记忆 / 自定义指令的页面，复制内容。'), tr('粘贴到下面，每行一条。')],
    upload: [tr('也可以上传 .txt / .md 文本，或内容是字符串数组的 .json。'), tr('Google Takeout 导出的 Gemini 活动记录（HTML）暂不支持，请改用粘贴。')],
  },
  claude_code: {
    title: 'Claude Code', desc: tr('本机的会话记录、CLAUDE.md 与记忆'), modes: ['upload'], accept: '.zip,.jsonl,.md', folder: true,
    upload: [tr('会话记录在你电脑的 用户目录/.claude/projects/ 下：每个项目一个文件夹，里面每个 .jsonl 文件是一个会话（Windows 是 C:\\Users\\你的用户名\\.claude\\projects，macOS / Linux 是 ~/.claude/projects）。'), tr('可以“选择文件夹”选中 projects 文件夹（只会读取 .jsonl 和 .md），或把它打成 zip 上传，或只挑几个 .jsonl。单次不超过 50MB。'), tr('项目根目录的 CLAUDE.md 会作为项目指令；用户目录/.claude/CLAUDE.md 是全局指令，会导入为一个助手；projects/<项目>/memory/ 下的 .md 会导入为记忆。'), tr('会话按工作目录归组为项目，只作为只读背景，不会执行任何命令。工具的原始输出不会导入，只保留调用摘要。')],
  },
  codex: {
    title: 'Codex', desc: tr('本机的会话记录与 AGENTS.md'), modes: ['upload'], accept: '.zip,.jsonl,.zst,.md', folder: true,
    upload: [tr('会话记录在你电脑的 用户目录/.codex/sessions/年/月/日/ 下，文件名是 rollout-….jsonl（新版本是 rollout-….jsonl.zst，也支持）。Windows 是 C:\\Users\\你的用户名\\.codex\\sessions。'), tr('可以“选择文件夹”选中 sessions 文件夹，或打成 zip 上传，或挑几个文件。单次不超过 50MB。'), tr('会话里带的 AGENTS.md 会作为对应项目的指令；用户目录/.codex/AGENTS.md 是全局指令，会导入为一个助手。'), tr('会话按工作目录归组为项目，只作为只读背景，不会执行任何命令。')],
  },
};

const MAX_UPLOAD = 50 << 20;
const fmtSize = (n: number) => n >= 1 << 20 ? `${(n / (1 << 20)).toFixed(1)}MB` : n >= 1024 ? `${Math.round(n / 1024)}KB` : `${n}B`;
const failMsg = (e: unknown) => (e instanceof ApiError ? e.message : tr('操作失败'));

function Check({ checked, onChange, label, children, disabled }: { checked: boolean; onChange: (v: boolean) => void; label: string; children?: React.ReactNode; disabled?: boolean }) {
  return (
    <label className={cx('flex items-start gap-2.5 py-2 text-sm', disabled ? 'opacity-50' : 'cursor-pointer')}>
      <input type="checkbox" className="mt-1 shrink-0 accent-[var(--lx-text)]" checked={checked} disabled={disabled} onChange={e => onChange(e.target.checked)} aria-label={label} />
      <div className="flex-1 min-w-0">{children ?? label}</div>
    </label>
  );
}

const Section = ({ title, count, total, onAll, children }: { title: string; count: number; total: number; onAll: (v: boolean) => void; children: React.ReactNode }) => (
  <section className="mt-5">
    <div className="flex items-center gap-3 mb-1">
      <h4 className="font-semibold text-[15px]">{title}</h4>
      <span className="text-xs text-[var(--lx-text-2)]">{tr('已选 ')}{count} / {total}</span>
      <div className="flex-1" />
      <button type="button" className="text-xs text-[var(--lx-text-2)] hover:underline" onClick={() => onAll(count < total)}>{count < total ? tr('全选') : tr('全不选')}</button>
    </div>
    <div className="divide-y divide-[var(--lx-border)] border-y border-[var(--lx-border)]">{children}</div>
  </section>
);

const Tag = ({ children, tone }: { children: React.ReactNode; tone?: 'warn' | 'muted' }) => (
  <span className={cx('inline-block text-[11px] px-1.5 py-px rounded ml-1.5 align-middle', tone === 'warn' ? 'bg-[color-mix(in_srgb,var(--lx-warning)_14%,transparent)] text-[var(--lx-warning)]' : 'bg-[var(--lx-hover)] text-[var(--lx-text-2)]')}>{children}</span>
);

export function MemoryImportWizard({ onClose, onDone }: { onClose: () => void; onDone: () => void }) {
  const [step, setStep] = useState<'source' | 'input' | 'parsing' | 'preview' | 'applying' | 'result'>('source');
  const [src, setSrc] = useState<SourceKey>('chatgpt');
  const [mode, setMode] = useState<Mode>('paste');
  const [text, setText] = useState('');
  const [files, setFiles] = useState<{ file: File; path: string }[]>([]);
  const [err, setErr] = useState('');
  const [job, setJob] = useState<ImportJob | null>(null);
  const [busy, setBusy] = useState(false);
  // 预览里的勾选与编辑
  const [selM, setSelM] = useState<Set<string>>(new Set());
  const [selP, setSelP] = useState<Set<string>>(new Set());
  const [selA, setSelA] = useState<Set<string>>(new Set());
  const [selC, setSelC] = useState<Set<string>>(new Set());
  const [editM, setEditM] = useState<Record<string, string>>({});
  const [editP, setEditP] = useState<Record<string, string>>({});
  const [conflict, setConflict] = useState<'merge' | 'rename'>('merge');
  const [distill, setDistill] = useState(false);
  const [distillOk, setDistillOk] = useState(false);
  const [showAllChats, setShowAllChats] = useState(false);
  const [retry, setRetry] = useState<(() => void) | null>(null);
  const timer = useRef<number | undefined>(undefined);
  const mounted = useRef(true);
  useEffect(() => {
    mounted.current = true;
    return () => { mounted.current = false; window.clearTimeout(timer.current); };
  }, []);

  const g = GUIDES[src];
  const total = files.reduce((n, f) => n + f.file.size, 0);

  function pickSource(k: SourceKey) {
    setSrc(k); setMode(GUIDES[k].modes[0]); setFiles([]); setText(''); setErr(''); setStep('input');
  }

  function addFiles(list: FileList | null, folder: boolean) {
    if (!list) return;
    const out: { file: File; path: string }[] = [];
    for (const f of Array.from(list)) {
      const rel = (f as File & { webkitRelativePath?: string }).webkitRelativePath || f.name;
      // 选文件夹时只取会话记录与 Markdown，其余（缓存、图片）不上传
      if (folder && !/\.(jsonl|jsonl\.zst|md)$/i.test(f.name)) continue;
      out.push({ file: f, path: rel });
    }
    setFiles(prev => [...prev, ...out]);
  }

  const poll = (id: string, until: ImportJob['status'][], then: (j: ImportJob) => void) => {
    let bad = 0; // 连续失败次数：偶尔断网自动再试，一直不行就给出“重试”按钮
    setRetry(null);
    const tick = async () => {
      try {
        const j = await api<ImportJob>(`/me/memory-import/${id}`);
        if (!mounted.current) return;
        bad = 0;
        setJob(j);
        if (until.includes(j.status)) { then(j); return; }
      } catch (e) {
        if (!mounted.current) return;
        if (++bad >= 5) { setErr(failMsg(e)); setRetry(() => () => { setErr(''); poll(id, until, then); }); return; }
      }
      if (mounted.current) timer.current = window.setTimeout(tick, bad ? 2000 : 800);
    };
    tick();
  };

  function initSelection(p: Preview) {
    setSelM(new Set(p.memories.filter(m => !m.duplicate && !m.sensitive).map(m => m.id)));
    setSelP(new Set(p.projects.filter(x => !x.starter).map(x => x.id)));
    setSelA(new Set(p.assistants.map(x => x.id)));
    setSelC(new Set(p.chats.map(x => x.id)));
    setEditM({}); setEditP({}); setDistill(false); setDistillOk(false);
  }

  async function upload() {
    setErr(''); setBusy(true);
    try {
      const fd = new FormData();
      fd.append('source', src);
      if (mode === 'paste') fd.append('text', text);
      else for (const f of files) fd.append('file', f.file, f.path);
      const r = await apiUpload<ImportJob>('/me/memory-import/preview', fd);
      setJob(r);
      if (r.status === 'ready' && r.preview) { initSelection(r.preview); setStep('preview'); }
      else if (r.status === 'failed') setErr(r.error || tr('解析失败'));
      else {
        setStep('parsing');
        poll(r.id, ['ready', 'failed', 'expired'], j => {
          if (j.status === 'ready' && j.preview) { initSelection(j.preview); setStep('preview'); } else { setErr(j.error || tr('解析失败')); setStep('input'); }
        });
      }
    } catch (e) { setErr(failMsg(e)); } finally { setBusy(false); }
  }

  async function apply() {
    if (!job) return;
    setErr(''); setBusy(true);
    try {
      const edits: Record<string, string> = {};
      for (const [k, v] of Object.entries(editM)) if (selM.has(k)) edits[k] = v;
      const pe: Record<string, { name: string }> = {};
      for (const [k, v] of Object.entries(editP)) if (selP.has(k) && v.trim()) pe[k] = { name: v.trim() };
      await api('/me/memory-import/apply', 'POST', {
        importId: job.id,
        selections: { memories: [...selM], projects: [...selP], assistants: [...selA], chats: [...selC] },
        edits: { memories: edits, projects: pe },
        options: { projectConflict: conflict, aiDistill: distill, aiConfirm: distill && distillOk },
      });
      setStep('applying');
      poll(job.id, ['done', 'failed'], () => { setStep('result'); onDone(); });
    } catch (e) { setErr(failMsg(e)); } finally { setBusy(false); }
  }

  async function undo() {
    if (!job || !(await confirmDialog({ title: tr('撤销导入'), message: tr('撤销这次导入？本次创建的记忆、项目、文件、助手和对话都会删除，合并进已有项目的指令会恢复。'), confirmText: tr('撤销'), danger: true }))) return;
    try {
      await api(`/me/memory-import/${job.id}/undo`, 'POST');
      setJob(await api<ImportJob>(`/me/memory-import/${job.id}`)); onDone();
    } catch (e) { setErr(failMsg(e)); }
  }

  const p = job?.preview;
  const nothing = !!p && selM.size + selP.size + selA.size + selC.size === 0;
  const projName = useMemo(() => Object.fromEntries((p?.projects ?? []).map(x => [x.id, editP[x.id] || x.name])), [p, editP]);
  const toggle = (set: Set<string>, setter: (s: Set<string>) => void, id: string, v: boolean) => { const n = new Set(set); if (v) n.add(id); else n.delete(id); setter(n); };
  const sessionsSelected = !!p && p.chats.some(c => c.kind === 'session' && selC.has(c.id));

  return (
    <Modal title={tr('从其他 AI 应用导入')} onClose={onClose} wide>
      {step === 'source' && (
        <div>
          <p className="text-sm text-[var(--lx-text-2)] mb-4">{tr('把在其他助手里积累的记忆、项目和对话带到这里。数据只导入到你自己的账号，导入前可以逐条勾选，导入后可以一键撤销。')}</p>
          <div className="grid gap-3 sm:grid-cols-2">
            {(Object.keys(GUIDES) as SourceKey[]).map(k => (
              <button key={k} type="button" onClick={() => pickSource(k)} className="text-left p-4 rounded-xl border border-[var(--lx-border)] hover:bg-[var(--lx-hover)] transition-[background-color,transform] duration-150 ease-[var(--lx-ease-out)] active:scale-[0.985]">
                <div className="font-medium">{GUIDES[k].title}</div>
                <div className="text-[13px] text-[var(--lx-text-2)] mt-0.5">{GUIDES[k].desc}</div>
              </button>
            ))}
          </div>
        </div>
      )}

      {step === 'input' && (
        <div>
          <button type="button" className="text-sm text-[var(--lx-text-2)] hover:underline mb-3" onClick={() => setStep('source')}>{tr('← 换一个来源')}</button>
          <h3 className="font-semibold">{g.title}</h3>
          {g.modes.length > 1 && (
            <div className="inline-flex p-0.5 rounded-lg bg-[var(--lx-hover)] mt-3" role="radiogroup" aria-label={tr('导入方式')}>
              {g.modes.map(m => (
                <button key={m} type="button" role="radio" aria-checked={mode === m} onClick={() => setMode(m)}
                  className={cx('px-3 h-8 text-[14px] rounded-md', mode === m ? 'bg-[var(--lx-surface)] shadow-sm' : 'text-[var(--lx-text-2)]')}>{m === 'paste' ? tr('粘贴记忆文本') : tr('上传导出文件')}</button>
              ))}
            </div>
          )}
          <ol className="list-decimal pl-5 mt-3 space-y-1.5 text-[14px] text-[var(--lx-text-2)]">
            {(mode === 'paste' ? g.paste ?? [] : g.upload).map((s, i) => <li key={i}>{s}</li>)}
          </ol>
          {mode === 'paste' ? (
            <textarea className={`${fieldCls} h-auto py-2 mt-4`} style={fieldStyle} rows={8} value={text} onChange={e => setText(e.target.value)} placeholder={tr('粘贴记忆内容，每行一条')} aria-label={tr('记忆文本')} />
          ) : (
            <div className="mt-4 flex flex-col gap-2">
              <div className="flex flex-wrap gap-2">
                <label className="inline-flex items-center h-10 px-4 text-sm font-medium rounded-lg border border-[var(--lx-border)] bg-[var(--lx-surface)] hover:bg-[var(--lx-hover)] cursor-pointer">{tr('选择文件')}<input type="file" multiple accept={g.accept} className="hidden" onChange={e => { addFiles(e.target.files, false); e.target.value = ''; }} />
                </label>
                {g.folder && (
                  <label className="inline-flex items-center h-10 px-4 text-sm font-medium rounded-lg border border-[var(--lx-border)] bg-[var(--lx-surface)] hover:bg-[var(--lx-hover)] cursor-pointer">{tr('选择文件夹')}<input type="file" multiple className="hidden" {...{ webkitdirectory: '', directory: '' }} onChange={e => { addFiles(e.target.files, true); e.target.value = ''; }} />
                  </label>
                )}
                {files.length > 0 && <Button variant="ghost" onClick={() => setFiles([])}>{tr('清空')}</Button>}
              </div>
              {files.length > 0 && (
                <div className="text-[13px] text-[var(--lx-text-2)]">{tr('已选 ')}{files.length}{tr(' 个文件，共 ')}{fmtSize(total)}{total > MAX_UPLOAD && <span className="text-[var(--lx-danger)]">{tr('，超过 50MB，请少选一些或分几次导入')}</span>}
                  <div className="max-h-28 overflow-y-auto mt-1">{files.slice(0, 50).map((f, i) => <div key={i} className="truncate">{f.path}</div>)}{files.length > 50 && <div>…</div>}</div>
                </div>
              )}
            </div>
          )}
          {err && <div className="text-sm text-[var(--lx-danger)] mt-3" role="alert">{err}</div>}
          <div className="flex justify-end gap-2 mt-4">
            <Button variant="primary" disabled={busy || (mode === 'paste' ? !text.trim() : files.length === 0 || total > MAX_UPLOAD)} onClick={upload}>{busy ? tr('上传中…') : tr('解析并预览')}</Button>
          </div>
        </div>
      )}

      {step === 'parsing' && <div className="py-10 text-center text-sm text-[var(--lx-text-2)]">{tr('正在解析 ')}{job?.filename}{tr('…（文件较大，在后台处理，可以稍候）')}</div>}

      {step === 'preview' && p && (
        <div>
          <div className="text-sm text-[var(--lx-text-2)]">{tr('识别到：')}{p.stats.memories}{tr(' 条记忆 · ')}{p.stats.projects}{tr(' 个项目 · ')}{p.stats.chats}{tr(' 个对话 · ')}{p.stats.sessions}{tr(' 个编码会话（')}{p.stats.messages}{tr(' 条消息）')}{p.stats.assistants > 0 && tr(' · {0} 份全局指令', p.stats.assistants)}{p.stats.files > 0 && tr(' · {0} 个知识库文件', p.stats.files)}
          </div>
          {[...p.warnings, ...p.skippedFiles.slice(0, 8).map(f => `${f.name}${tr('：')}${f.skipped}`)].length > 0 && (
            <details className="mt-2 text-[13px] text-[var(--lx-warning)]">
              <summary className="cursor-pointer">{tr('提示与跳过的文件（')}{p.warnings.length + p.skippedFiles.length}{tr('）')}</summary>
              <ul className="list-disc pl-5 mt-1">{p.warnings.map((w, i) => <li key={'w' + i}>{w}</li>)}{p.skippedFiles.map((f, i) => <li key={'f' + i}>{f.name}{tr('：')}{f.skipped}</li>)}</ul>
            </details>
          )}

          {p.memories.length > 0 && (
            <Section title={tr('记忆')} count={selM.size} total={p.memories.length} onAll={v => setSelM(new Set(v ? p.memories.map(m => m.id) : []))}>
              {p.memories.map(m => (
                <div key={m.id} className="flex items-center gap-2.5 py-1.5">
                  <input type="checkbox" className="shrink-0 accent-[var(--lx-text)]" checked={selM.has(m.id)} onChange={e => toggle(selM, setSelM, m.id, e.target.checked)} aria-label={tr('导入记忆 {0}', m.text)} />
                  <input className="flex-1 min-w-0 bg-transparent text-sm outline-none border-b border-transparent focus:border-[var(--lx-border-strong)] py-1" value={editM[m.id] ?? m.text}
                    onChange={e => setEditM({ ...editM, [m.id]: e.target.value })} aria-label={tr('编辑记忆')} maxLength={500} />
                  {m.duplicate && <Tag tone="warn">{tr('与已有记忆重复')}</Tag>}
                  {m.sensitive && <Tag tone="warn">{tr('敏感：')}{m.sensitive}</Tag>}
                  <Tag>{SOURCE_LABEL[m.source] ?? m.source}</Tag>
                </div>
              ))}
            </Section>
          )}

          {p.projects.length > 0 && (
            <Section title={tr('项目')} count={selP.size} total={p.projects.length} onAll={v => setSelP(new Set(v ? p.projects.map(x => x.id) : []))}>
              {p.projects.map(x => (
                <Check key={x.id} checked={selP.has(x.id)} onChange={v => toggle(selP, setSelP, x.id, v)} label={tr('导入项目 {0}', x.name)}>
                  <div className="flex items-center gap-1 flex-wrap">
                    <input className="min-w-0 flex-1 bg-transparent font-medium outline-none border-b border-transparent focus:border-[var(--lx-border-strong)]" value={projName[x.id]}
                      onChange={e => setEditP({ ...editP, [x.id]: e.target.value })} onClick={e => e.preventDefault()} aria-label={tr('项目名称')} maxLength={100} />
                    <Tag>{x.kind === 'code' ? tr('编码项目') : SOURCE_LABEL[x.source]}</Tag>
                    {x.starter && <Tag>{tr('示例项目')}</Tag>}
                    {x.conflictProjectId && <Tag tone="warn">{tr('已有同名项目')}</Tag>}
                  </div>
                  <div className="text-[13px] text-[var(--lx-text-2)] mt-0.5">
                    {x.cwd && <div className="truncate">{tr('目录：')}{x.cwd}</div>}
                    {x.instructionsLength > 0 ? <div className="line-clamp-2">{tr('指令：')}{x.instructionsPreview}</div> : <div>{tr('没有项目指令')}</div>}
                    <div>{x.chatCount}{tr(' 个对话 · ')}{x.files.filter(f => !f.skipped).length}{tr(' 个知识库文件')}{x.files.some(f => f.skipped) && tr('（{0} 个跳过：{1}）', x.files.filter(f => f.skipped).length, x.files.filter(f => f.skipped).map(f => f.name).slice(0, 3).join(tr('、')))}</div>
                  </div>
                </Check>
              ))}
              {p.projects.some(x => x.conflictProjectId) && (
                <div className="py-2.5 text-sm flex items-center gap-3">
                  <span>{tr('遇到同名项目时')}</span>
                  <select className="h-8 px-2 rounded-lg border border-[var(--lx-border)] bg-[var(--lx-surface)]" value={conflict} onChange={e => setConflict(e.target.value as 'merge' | 'rename')} aria-label={tr('同名项目处理')}>
                    <option value="merge">{tr('合并到已有项目')}</option><option value="rename">{tr('新建（名称加“导入”后缀）')}</option>
                  </select>
                </div>
              )}
            </Section>
          )}

          {p.assistants.length > 0 && (
            <Section title={tr('全局指令（导入为助手）')} count={selA.size} total={p.assistants.length} onAll={v => setSelA(new Set(v ? p.assistants.map(x => x.id) : []))}>
              {p.assistants.map(x => (
                <Check key={x.id} checked={selA.has(x.id)} onChange={v => toggle(selA, setSelA, x.id, v)} label={tr('导入 {0}', x.name)}>
                  <div className="font-medium">{x.name}</div>
                  <div className="text-[13px] text-[var(--lx-text-2)] line-clamp-2">{x.instructionsPreview}</div>
                </Check>
              ))}
            </Section>
          )}

          {p.chats.length > 0 && (
            <Section title={tr('对话与会话')} count={selC.size} total={p.chats.length} onAll={v => setSelC(new Set(v ? p.chats.map(x => x.id) : []))}>
              {(showAllChats ? p.chats : p.chats.slice(0, 30)).map(c => (
                <Check key={c.id} checked={selC.has(c.id)} onChange={v => toggle(selC, setSelC, c.id, v)} label={tr('导入对话 {0}', c.title)}>
                  <div className="truncate">{c.title}<Tag>{SOURCE_LABEL[c.source]}</Tag>{c.truncated && <Tag tone="warn">{tr('过长已截断')}</Tag>}</div>
                  <div className="text-[13px] text-[var(--lx-text-2)] truncate">
                    {c.messageCount}{tr(' 条消息')}{c.createdAt && ` · ${new Date(c.createdAt).toLocaleDateString()}`}{c.projectRef && tr(' · 项目：{0}{1}', projName[c.projectRef] ?? '', selP.has(c.projectRef) ? '' : tr('（未勾选项目，作为独立对话）'))}
                    {c.sample[0] && ` · ${c.sample[0].text}`}
                  </div>
                </Check>
              ))}
              {p.chats.length > 30 && !showAllChats && <button type="button" className="py-2 text-sm text-[var(--lx-text-2)] hover:underline" onClick={() => setShowAllChats(true)}>{tr('显示全部 ')}{p.chats.length}{tr(' 个')}</button>}
            </Section>
          )}

          {p.aiDistill.available && (
            <section className="mt-5 p-4 rounded-xl border border-[var(--lx-border)]">
              <div className="flex items-start gap-4">
                <div className="flex-1">
                  <div className="font-medium text-[15px]">{tr('用 AI 提炼“开发偏好与项目约定”')}</div>
                  <div className="text-[13px] text-[var(--lx-text-2)] mt-0.5">{tr('把勾选的编码会话里你说过的话交给模型（')}{p.aiDistill.model}{tr('）总结成记忆条目。默认关闭；开启会消耗额度， 预计约 ')}{p.aiDistill.estInputTokens?.toLocaleString()}{tr(' 输入 tokens + ')}{p.aiDistill.estOutputTokens}{tr(' 输出 tokens，')}{p.aiDistill.estCost ? <>{tr('约 ')}{money(p.aiDistill.estCost, { sym: p.aiDistill.symbol })}{tr('（按实际用量计费）')}</> : tr('当前模型不单独计费，但仍计入用量')}{tr('。')}</div>
                </div>
                <Switch label={tr('AI 提炼')} checked={distill} onChange={v => { setDistill(v); if (!v) setDistillOk(false); }} />
              </div>
              {distill && <Check checked={distillOk} onChange={setDistillOk} label={tr('我已了解会消耗额度，确认执行 AI 提炼')} />}
              {distill && !sessionsSelected && <div className="text-[13px] text-[var(--lx-warning)]">{tr('没有勾选编码会话，无法提炼。')}</div>}
            </section>
          )}

          {err && <div className="text-sm text-[var(--lx-danger)] mt-3" role="alert">{err}</div>}
          <div className="flex items-center justify-end gap-2 mt-5">
            <Button onClick={() => { setStep('input'); setErr(''); }}>{tr('上一步')}</Button>
            <Button variant="primary" disabled={busy || nothing || (distill && (!distillOk || !sessionsSelected))} onClick={apply}>{tr('确认导入')}</Button>
          </div>
        </div>
      )}

      {(step === 'parsing' || step === 'applying') && retry && (
        <div className="text-center text-sm">
          <div className="text-[var(--lx-danger)] mb-3" role="alert">{tr('查询进度失败：{0}', err)}</div>
          <Button onClick={retry}>{tr('重试')}</Button>
        </div>
      )}

      {step === 'applying' && (
        <div className="py-10">
          <div className="text-sm text-center text-[var(--lx-text-2)] mb-3">{tr('正在导入…')}{job?.progress ?? 0}%</div>
          <div className="h-1.5 rounded-full bg-[var(--lx-hover)] overflow-hidden max-w-sm mx-auto"><div className="h-full w-full bg-[var(--lx-text)] origin-left transition-transform duration-200 ease-[var(--lx-ease-out)]" style={{ transform: `scaleX(${Math.max(0, Math.min(1, (job?.progress ?? 0) / 100))})` }} /></div>
        </div>
      )}

      {step === 'result' && job && <ImportResultView job={job} onUndo={undo} />}
      {step === 'result' && err && <div className="text-sm text-[var(--lx-danger)] mt-3" role="alert">{err}</div>}
    </Modal>
  );
}

export function ImportResultView({ job, onUndo }: { job: ImportJob; onUndo?: () => void }) {
  const r = job.result;
  if (!r) return <div className="text-sm text-[var(--lx-danger)]">{job.error || tr('没有结果')}</div>;
  const row = (label: string, c: Count) => (c.imported || c.merged || c.skipped || c.failed) ? (
    <div className="flex gap-3 py-1.5"><span className="w-20 text-[var(--lx-text-2)]">{label}</span>
      <span>{tr('成功 ')}{c.imported}{c.merged ? tr('，合并 {0}', c.merged) : ''}{c.skipped ? tr('，跳过 {0}', c.skipped) : ''}{c.failed ? tr('，失败 {0}', c.failed) : ''}</span></div>
  ) : null;
  const issues = r.items.filter(i => i.status === 'skipped' || i.status === 'failed');
  return (
    <div className="text-sm">
      <div className={cx('font-medium mb-2', job.status === 'failed' ? 'text-[var(--lx-danger)]' : job.status === 'undone' ? 'text-[var(--lx-text-2)]' : 'text-[var(--lx-success)]')}>
        {job.status === 'done' ? tr('导入完成') : job.status === 'undone' ? tr('已撤销这次导入') : tr('导入中途出错：{0}', job.error ?? '')}
      </div>
      {row(tr('记忆'), r.memories)}{row(tr('项目'), r.projects)}{row(tr('文件'), r.files)}{row(tr('助手'), r.assistants)}{row(tr('对话'), r.chats)}
      {r.messages > 0 && <div className="py-1.5 text-[var(--lx-text-2)]">{tr('共导入 ')}{r.messages}{tr(' 条消息')}</div>}
      {r.distill && <div className="py-1.5">{r.distill.ok ? tr('AI 提炼：新增 {0} 条记忆（{1}）', r.distill.imported ?? 0, r.distill.model) : r.distill.error}</div>}
      {r.undone && <div className="py-1.5 text-[var(--lx-text-2)]">{tr('已删除：记忆 ')}{r.undone.memories ?? 0}{tr('、项目 ')}{r.undone.projects ?? 0}{tr('、文件 ')}{r.undone.files ?? 0}{tr('、助手 ')}{r.undone.assistants ?? 0}{tr('、对话 ')}{r.undone.chats ?? 0}</div>}
      {issues.length > 0 && (
        <details className="mt-2">
          <summary className="cursor-pointer text-[var(--lx-text-2)]">{tr('跳过与失败明细（')}{issues.length}{tr('）')}</summary>
          <ul className="mt-1 max-h-60 overflow-y-auto">{issues.map((i, n) => <li key={n} className="py-0.5"><span className="text-[var(--lx-text-2)]">{KIND_LABEL[i.kind] ?? i.kind}</span> {i.name} — {i.status === 'failed' ? tr('失败') : tr('跳过')}{i.reason && `${tr('：')}${i.reason}`}</li>)}</ul>
        </details>
      )}
      {onUndo && (job.status === 'done' || job.status === 'failed') && <div className="flex justify-end mt-4"><Button onClick={onUndo}>{tr('撤销这次导入')}</Button></div>}
    </div>
  );
}

/** 设置页里的导入记录：查看结果、撤销。 */
export function MemoryImportHistory({ rev, onChanged }: { rev: number; onChanged: () => void }) {
  const [list, setList] = useState<ImportJob[] | null>(null);
  const [open, setOpen] = useState<string | null>(null);
  const load = () => api<{ data: ImportJob[] }>('/me/memory-import').then(r => setList(r.data)).catch(() => {});
  useEffect(() => { load(); }, [rev]);
  if (!list || list.filter(j => j.status !== 'expired' && j.status !== 'ready' && j.status !== 'parsing').length === 0) return null;
  const st: Record<string, string> = { done: tr('已导入'), failed: tr('出错'), undone: tr('已撤销'), applying: tr('导入中'), parsing: tr('解析中'), ready: tr('待确认'), expired: tr('已过期') };
  return (
    <div className="flex flex-col">
      <h3 className="text-[16px] font-semibold mt-7 mb-1">{tr('导入记录')}</h3>
      {list.filter(j => j.status !== 'expired' && j.status !== 'ready' && j.status !== 'parsing').map(j => (
        <div key={j.id} className="py-2.5 border-b border-[var(--lx-border)] last:border-0">
          <div className="flex items-center gap-3 text-sm">
            <div className="flex-1 min-w-0">
              <div className="truncate">{j.filename}</div>
              <div className="text-[13px] text-[var(--lx-text-2)]">{new Date(j.createdAt).toLocaleString()} · {st[j.status] ?? j.status}
                {j.result && tr(' · 记忆 {0}、项目 {1}、对话 {2}', j.result.memories.imported, j.result.projects.imported + (j.result.projects.merged ?? 0), j.result.chats.imported)}</div>
            </div>
            {j.result && <Button size="sm" variant="ghost" onClick={() => setOpen(open === j.id ? null : j.id)}>{open === j.id ? tr('收起') : tr('详情')}</Button>}
          </div>
          {open === j.id && <div className="mt-2 p-3 rounded-lg bg-[var(--lx-card)]"><ImportResultView job={j} onUndo={async () => {
            if (!(await confirmDialog({ title: tr('撤销导入'), message: tr('撤销这次导入？本次创建的记忆、项目、文件、助手和对话都会删除，合并进已有项目的指令会恢复。'), confirmText: tr('撤销'), danger: true }))) return;
            try { await api(`/me/memory-import/${j.id}/undo`, 'POST'); load(); onChanged(); } catch (e) { showToast(failMsg(e), 'err'); }
          }} /></div>}
        </div>
      ))}
    </div>
  );
}
