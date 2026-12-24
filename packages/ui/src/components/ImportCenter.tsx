// 通用对话与项目导入中心：支持 Claude Code、Antigravity / CLI、Claude Desktop、ChatGPT Desktop、Codex CLI、Grok Build 及通用 Markdown/JSON。
import { tr } from '../i18n';
import { useEffect, useRef, useState } from 'react';
import { Check, Copy, FileUp, FolderOpen, HardDrive, Layers, Loader2, MessageSquareText, Terminal } from 'lucide-react';
import { api, apiUpload, ApiError } from '../lib/api';
import { copyText, showToast } from '../lib/copy';
import { Button } from './Button';
import { Modal, cx, fieldCls } from './ui';

type SourceId = 'auto' | 'claude_code' | 'antigravity' | 'claude_desktop' | 'chatgpt' | 'codex_cli' | 'grok_build' | 'markdown';

type SourceMeta = {
  id: Exclude<SourceId, 'auto'>;
  label: string;
  tag: string;
  pathHint: string;
  fileHint: string;
};

const SOURCES: SourceMeta[] = [
  { id: 'claude_code', label: 'Claude Code', tag: 'CLI', pathHint: '%USERPROFILE%\\.claude\\projects', fileHint: tr('会话 .jsonl 与项目 CLAUDE.md') },
  { id: 'antigravity', label: 'Antigravity / CLI', tag: 'CLI · App', pathHint: '%USERPROFILE%\\.gemini\\antigravity\\brain', fileHint: tr('transcript.jsonl 与产物 .md') },
  { id: 'claude_desktop', label: 'Claude Desktop / Web', tag: 'Desktop', pathHint: tr('%APPDATA%\\Claude 或导出包'), fileHint: 'conversations.json / projects.json / .zip' },
  { id: 'chatgpt', label: 'ChatGPT Desktop / Web', tag: 'Desktop', pathHint: tr('导出压缩包或 conversations.json'), fileHint: tr('OpenAI 导出 .zip / conversations.json') },
  { id: 'codex_cli', label: 'Codex CLI', tag: 'CLI', pathHint: '%USERPROFILE%\\.codex\\sessions', fileHint: 'rollout-*.jsonl / history.jsonl / AGENTS.md' },
  { id: 'grok_build', label: 'Grok Build / Grok', tag: 'Build · Web', pathHint: tr('%USERPROFILE%\\.grok 或导出包'), fileHint: 'prod-grok-backend.json / .jsonl / GROK.md' },
  { id: 'markdown', label: 'Markdown / JSON', tag: tr('通用'), pathHint: tr('任意对话导出文件或压缩包'), fileHint: '.md / .json / .jsonl / .zip' },
];

type PreviewProject = { key: string; name: string; goal: string; instructions: string; fileCount: number; chatCount: number; files: { name: string; size: number }[] };
type PreviewConv = { key: string; title: string; source: string; sourceLabel: string; model: string; createdAt: string; messageCount: number; preview: string; projectKey: string };
type PreviewResp = { detectedSource: string; sourceLabel: string; warnings?: string[]; projects: PreviewProject[]; conversations: PreviewConv[] };

type LocalScanItem = { id: Exclude<SourceId, 'auto' | 'markdown'>; label: string; defaultPath: string; found: boolean; fileCount: number };
type DesktopImporter = {
  scan(): Promise<LocalScanItem[]>;
  readSource(id: LocalScanItem['id']): Promise<{ source: string; files: { path: string; content: string }[] }>;
  pickFolder(): Promise<{ folder: string; files: { path: string; content: string }[] } | null>;
};

function getDesktopImporter(): DesktopImporter | null {
  return (window as unknown as { lunaris?: { importer?: DesktopImporter } }).lunaris?.importer ?? null;
}

export function ImportPanel({ onClose, onImported, projects, embedded = false }: {
  onClose?: () => void;
  onImported: (result: { firstChatId?: string; firstProjectId?: string }) => void;
  projects?: { id: string; name: string }[];
  embedded?: boolean;
}) {
  const desktop = getDesktopImporter();
  const [source, setSource] = useState<SourceId>('auto');
  const [scanList, setScanList] = useState<LocalScanItem[] | null>(null);
  const [scanning, setScanning] = useState(false);
  const [parsing, setParsing] = useState(false);
  const [committing, setCommitting] = useState(false);
  const [dragOver, setDragOver] = useState(false);

  // 保存原始 payload，提交时发给 /import/commit
  const [payloadFiles, setPayloadFiles] = useState<{ path: string; content: string }[] | null>(null);
  const [rawUploadFiles, setRawUploadFiles] = useState<File[] | null>(null);
  const [preview, setPreview] = useState<PreviewResp | null>(null);
  // 预览时用的来源：提交必须用同一个，否则同一份文件会按别的格式解析，勾选的对话对不上
  const previewSource = useRef('');
  const [selConvs, setSelConvs] = useState<Set<string>>(new Set());
  const [selProjs, setSelProjs] = useState<Set<string>>(new Set());
  const [targetProjectId, setTargetProjectId] = useState('');

  const fileInputRef = useRef<HTMLInputElement>(null);
  const dirInputRef = useRef<HTMLInputElement>(null);

  useEffect(() => {
    if (!desktop) return;
    setScanning(true);
    desktop.scan().then(setScanList).catch(() => setScanList([])).finally(() => setScanning(false));
  }, [desktop]);

  function applyPreview(res: PreviewResp) {
    setPreview(res);
    setSelConvs(new Set(res.conversations.map(c => c.key)));
    setSelProjs(new Set(res.projects.map(p => p.key)));
  }

  async function previewRawFiles(fileList: File[], hint: SourceId = source) {
    if (!fileList.length) return;
    setParsing(true);
    try {
      const fd = new FormData();
      if (hint !== 'auto') fd.append('source', hint);
      // 保留文件夹相对路径（webkitRelativePath）以便识别项目名与 CLAUDE.md / AGENTS.md
      for (const f of fileList) {
        const rel = (f as File & { webkitRelativePath?: string }).webkitRelativePath || f.name;
        fd.append('files', f, rel);
      }
      const res = await apiUpload<PreviewResp>('/import/preview', fd);
      setRawUploadFiles(fileList);
      previewSource.current = hint === 'auto' ? '' : hint;
      setPayloadFiles(null);
      applyPreview(res);
    } catch (e) {
      showToast(e instanceof ApiError ? e.message : tr('解析导入文件失败'), 'err');
    } finally {
      setParsing(false);
    }
  }

  async function previewJSONFiles(files: { path: string; content: string }[], hint: string) {
    if (!files.length) {
      showToast(tr('该目录中没有找到可解析的对话或项目文件'), 'err');
      return;
    }
    setParsing(true);
    try {
      const res = await api<PreviewResp>('/import/preview', 'POST', { source: hint === 'auto' ? '' : hint, files });
      setPayloadFiles(files);
      previewSource.current = hint === 'auto' ? '' : hint;
      setRawUploadFiles(null);
      applyPreview(res);
    } catch (e) {
      showToast(e instanceof ApiError ? e.message : tr('解析失败'), 'err');
    } finally {
      setParsing(false);
    }
  }

  async function scanAndRead(id: LocalScanItem['id']) {
    if (!desktop) return;
    setParsing(true);
    try {
      const r = await desktop.readSource(id);
      await previewJSONFiles(r.files, r.source);
    } catch (e) {
      showToast(e instanceof Error ? e.message : tr('读取本机目录失败'), 'err');
      setParsing(false);
    }
  }

  async function pickLocalFolder() {
    if (desktop) {
      setParsing(true);
      try {
        const r = await desktop.pickFolder();
        if (!r) { setParsing(false); return; }
        await previewJSONFiles(r.files, source);
      } catch (e) {
        showToast(e instanceof Error ? e.message : tr('读取目录失败'), 'err');
        setParsing(false);
      }
    } else {
      dirInputRef.current?.click();
    }
  }

  async function commit() {
    if (!preview) return;
    if (selConvs.size === 0 && selProjs.size === 0) {
      showToast(tr('请至少勾选一条对话或一个项目'), 'err');
      return;
    }
    setCommitting(true);
    try {
      let res: { projectsCreated: number; chatsCreated: number; messagesCreated: number; firstChatId?: string; firstProjectId?: string };
      if (rawUploadFiles) {
        const fd = new FormData();
        if (previewSource.current) fd.append('source', previewSource.current);
        if (targetProjectId) fd.append('targetProjectId', targetProjectId);
        fd.append('conversationKeys', JSON.stringify([...selConvs]));
        fd.append('projectKeys', JSON.stringify([...selProjs]));
        for (const f of rawUploadFiles) {
          const rel = (f as File & { webkitRelativePath?: string }).webkitRelativePath || f.name;
          fd.append('files', f, rel);
        }
        res = await apiUpload('/import/commit', fd);
      } else if (payloadFiles) {
        res = await api('/import/commit', 'POST', {
          source: previewSource.current,
          files: payloadFiles,
          conversationKeys: [...selConvs],
          projectKeys: [...selProjs],
          targetProjectId,
        });
      } else {
        return;
      }
      showToast(tr('导入成功：{0} 个项目、{1} 条对话（{2} 条消息）', res.projectsCreated, res.chatsCreated, res.messagesCreated));
      onImported({ firstChatId: res.firstChatId, firstProjectId: res.firstProjectId });
      setPreview(null);
      setRawUploadFiles(null);
      setPayloadFiles(null);
      onClose?.();
    } catch (e) {
      showToast(e instanceof ApiError ? e.message : tr('导入失败'), 'err');
    } finally {
      setCommitting(false);
    }
  }

  const activeMeta = SOURCES.find(s => s.id === source);
  const foundDesktop = scanList?.filter(x => x.found) ?? [];

  return (
    <div className="min-w-0">
      {!preview ? (
        <div className="flex flex-col gap-4">
          <div className="text-xs text-[var(--lx-text-2)] leading-relaxed">{tr('支持从 ')}<strong>Claude Code{tr('、')}Antigravity / CLI{tr('、')}Claude Desktop{tr('、')}ChatGPT Desktop{tr('、')}Codex CLI{tr('、')}Grok Build</strong>{tr(' 及通用 Markdown / JSON 无缝迁移历史对话、思考过程与项目规范（如 ')}<code className="font-mono">CLAUDE.md</code> / <code className="font-mono">AGENTS.md</code>{tr('）。')}
          </div>

          {desktop && (
            <div className="p-3.5 rounded-xl bg-[var(--lx-card)] border border-[var(--lx-border)]">
              <div className="flex items-center justify-between mb-2">
                <span className="text-xs font-medium flex items-center gap-1.5">
                  <HardDrive size={14} className="text-[var(--lx-accent)]" />{tr('本机已检测到的 AI 工具记录')}</span>
                <Button size="sm" onClick={pickLocalFolder} disabled={parsing}><FolderOpen size={14} />{tr('选择本地目录')}</Button>
              </div>
              {scanning && <div className="text-xs text-[var(--lx-text-3)] flex items-center gap-1.5 py-1"><Loader2 size={13} className="animate-spin" />{tr('正在扫描本机常见工具目录…')}</div>}
              {!scanning && foundDesktop.length === 0 && (
                <div className="text-xs text-[var(--lx-text-3)] py-1">{tr('未在默认路径发现记录文件，可点击右侧“选择本地目录”或下方直接拖入导出包。')}</div>
              )}
              {!scanning && foundDesktop.length > 0 && (
                <div className="grid sm:grid-cols-2 gap-2">
                  {foundDesktop.map(item => (
                    <button
                      key={item.id}
                      type="button"
                      disabled={parsing}
                      onClick={() => scanAndRead(item.id)}
                      className="flex items-center justify-between gap-2 p-2.5 rounded-lg bg-[var(--lx-surface)] border border-[var(--lx-border)] hover:border-[var(--lx-accent)] text-left transition-[border-color,transform] duration-150 active:scale-[0.985]"
                    >
                      <span className="min-w-0">
                        <span className="block text-sm font-medium truncate">{item.label}</span>
                        <span className="block text-[11px] text-[var(--lx-text-3)] truncate">{item.fileCount}{tr(' 个记录文件')}</span>
                      </span>
                      <span className="text-xs font-medium text-[var(--lx-accent)] shrink-0">{tr('一键读取')}</span>
                    </button>
                  ))}
                </div>
              )}
            </div>
          )}

          <div>
            <div className="text-xs text-[var(--lx-text-2)] mb-2">{tr('选择来源格式（默认自动识别）')}</div>
            <div className="grid grid-cols-2 sm:grid-cols-4 gap-2">
              <button
                type="button"
                onClick={() => setSource('auto')}
                className={cx(
                  'p-2.5 rounded-xl border text-left transition-[background-color,border-color,transform] duration-150 active:scale-[0.98]',
                  source === 'auto' ? 'border-[var(--lx-accent)] bg-[color-mix(in_srgb,var(--lx-accent)_8%,var(--lx-surface))]' : 'border-[var(--lx-border)] bg-[var(--lx-surface)] hover:bg-[var(--lx-hover)]',
                )}
              >
                <div className="flex items-center gap-1.5 text-sm font-medium"><Layers size={14} className="text-[var(--lx-accent)]" />{tr('自动识别')}</div>
                <div className="text-[11px] text-[var(--lx-text-3)] mt-0.5">{tr('智能匹配全部 7 类格式')}</div>
              </button>
              {SOURCES.map(s => (
                <button
                  key={s.id}
                  type="button"
                  onClick={() => setSource(s.id)}
                  className={cx(
                    'p-2.5 rounded-xl border text-left transition-[background-color,border-color,transform] duration-150 active:scale-[0.98]',
                    source === s.id ? 'border-[var(--lx-accent)] bg-[color-mix(in_srgb,var(--lx-accent)_8%,var(--lx-surface))]' : 'border-[var(--lx-border)] bg-[var(--lx-surface)] hover:bg-[var(--lx-hover)]',
                  )}
                >
                  <div className="flex items-center justify-between gap-1">
                    <span className="text-sm font-medium truncate">{s.label}</span>
                    <span className="text-[10px] px-1.5 py-0.5 rounded bg-[var(--lx-card)] text-[var(--lx-text-3)] shrink-0">{s.tag}</span>
                  </div>
                  <div className="text-[11px] text-[var(--lx-text-3)] mt-0.5 truncate">{s.fileHint}</div>
                </button>
              ))}
            </div>
            {activeMeta && (
              <div className="mt-2 px-3 py-2 rounded-lg bg-[var(--lx-card)] border border-[var(--lx-border)] flex items-center justify-between gap-2 text-xs">
                <span className="text-[var(--lx-text-2)] truncate">
                  <Terminal size={12} className="inline mr-1.5 -mt-0.5" />{tr('默认位置：')}<code className="font-mono text-[var(--lx-text)]">{activeMeta.pathHint}</code>
                </span>
                <button type="button" onClick={() => copyText(activeMeta.pathHint)} className="inline-flex items-center gap-1 text-[var(--lx-accent)] shrink-0 hover:underline">
                  <Copy size={12} />{tr('复制路径')}</button>
              </div>
            )}
          </div>

          <div
            onDragOver={e => { e.preventDefault(); setDragOver(true); }}
            onDragLeave={() => setDragOver(false)}
            onDrop={e => {
              e.preventDefault(); setDragOver(false);
              const fs = Array.from(e.dataTransfer.files);
              if (fs.length) void previewRawFiles(fs);
            }}
            className={cx(
              'rounded-2xl border-2 border-dashed p-7 text-center transition-colors duration-150',
              dragOver ? 'border-[var(--lx-accent)] bg-[color-mix(in_srgb,var(--lx-accent)_6%,transparent)]' : 'border-[var(--lx-border-strong)] bg-[var(--lx-card)]/60',
            )}
          >
            {parsing ? (
              <div className="flex flex-col items-center gap-2 py-2 text-sm text-[var(--lx-text-2)]">
                <Loader2 size={24} className="animate-spin text-[var(--lx-accent)]" />
                <span>{tr('正在解析文件与项目结构…')}</span>
              </div>
            ) : (
              <div className="flex flex-col items-center gap-3">
                <FileUp size={28} strokeWidth={1.5} className="text-[var(--lx-text-2)]" />
                <div>
                  <div className="text-sm font-medium">{tr('拖入导出压缩包或记录文件，或点击下方选择')}</div>
                  <div className="text-xs text-[var(--lx-text-3)] mt-1">{tr('支持 .zip / .json / .jsonl / .md / .txt，或直接选择整个工具项目目录（单次上限 32MB）')}</div>
                </div>
                <div className="flex flex-wrap justify-center gap-2 pt-1">
                  <Button variant="primary" onClick={() => fileInputRef.current?.click()}><FileUp size={15} />{tr('选择文件 / 压缩包')}</Button>
                  <Button onClick={pickLocalFolder}><FolderOpen size={15} />{tr('选择文件夹')}</Button>
                </div>
              </div>
            )}
            <input ref={fileInputRef} type="file" multiple accept=".zip,.json,.jsonl,.md,.markdown,.txt" className="hidden" onChange={e => { const fs = Array.from(e.target.files ?? []); e.target.value = ''; if (fs.length) void previewRawFiles(fs); }} />
            <input ref={dirInputRef} type="file" multiple {...({ webkitdirectory: '' } as Record<string, string>)} className="hidden" onChange={e => { const fs = Array.from(e.target.files ?? []); e.target.value = ''; if (fs.length) void previewRawFiles(fs); }} />
          </div>
        </div>
      ) : (
        <div className="flex flex-col gap-4">
          <div className="flex flex-wrap items-center justify-between gap-2 px-3 py-2 rounded-xl bg-[var(--lx-card)] border border-[var(--lx-border)]">
            <div className="flex items-center gap-2 text-sm">
              <span className="px-2 py-0.5 rounded-md bg-[color-mix(in_srgb,var(--lx-accent)_14%,transparent)] text-[var(--lx-accent)] text-xs font-medium">{preview.sourceLabel}</span>
              <span>{tr('识别到 ')}<strong>{preview.projects.length}</strong>{tr(' 个项目、')}<strong>{preview.conversations.length}</strong>{tr(' 条对话')}</span>
            </div>
            <Button size="sm" onClick={() => { setPreview(null); setRawUploadFiles(null); setPayloadFiles(null); }}>{tr('重新选择文件')}</Button>
          </div>

          {preview.warnings && preview.warnings.length > 0 && (
            <div className="text-xs text-[var(--lx-warning)] bg-[color-mix(in_srgb,var(--lx-warning)_10%,transparent)] px-3 py-2 rounded-lg">
              {preview.warnings.slice(0, 3).join(tr('；'))}
            </div>
          )}

          {preview.projects.length > 0 && (
            <div>
              <div className="flex items-center justify-between mb-1.5">
                <span className="text-xs font-medium text-[var(--lx-text-2)] flex items-center gap-1.5"><Layers size={13} />{tr('项目与知识文档（')}{selProjs.size}/{preview.projects.length}{tr('）')}</span>
                <button type="button" className="text-xs text-[var(--lx-accent)] hover:underline" onClick={() => setSelProjs(selProjs.size === preview.projects.length ? new Set() : new Set(preview.projects.map(p => p.key)))}>
                  {selProjs.size === preview.projects.length ? tr('取消全选') : tr('全选')}
                </button>
              </div>
              <div className="max-h-40 overflow-y-auto flex flex-col gap-1.5 pr-1">
                {preview.projects.map(pr => {
                  const checked = selProjs.has(pr.key);
                  return (
                    <label key={pr.key} className={cx('flex items-start gap-2.5 p-2.5 rounded-xl border cursor-pointer transition-colors', checked ? 'border-[var(--lx-accent)] bg-[var(--lx-surface)]' : 'border-[var(--lx-border)] bg-[var(--lx-card)]/40')}>
                      <input type="checkbox" className="mt-0.5" checked={checked} onChange={e => {
                        const n = new Set(selProjs);
                        if (e.target.checked) n.add(pr.key); else n.delete(pr.key);
                        setSelProjs(n);
                      }} />
                      <div className="min-w-0 flex-1">
                        <div className="text-sm font-medium flex items-center gap-2">
                          <span className="truncate">{pr.name}</span>
                          <span className="text-[11px] text-[var(--lx-text-3)] shrink-0">{pr.fileCount}{tr(' 个文档 · ')}{pr.chatCount}{tr(' 条关联对话')}</span>
                        </div>
                        {pr.instructions && <div className="text-xs text-[var(--lx-text-2)] truncate mt-0.5">{pr.instructions}</div>}
                      </div>
                    </label>
                  );
                })}
              </div>
            </div>
          )}

          {preview.conversations.length > 0 && (
            <div>
              <div className="flex items-center justify-between mb-1.5">
                <span className="text-xs font-medium text-[var(--lx-text-2)] flex items-center gap-1.5"><MessageSquareText size={13} />{tr('历史对话（')}{selConvs.size}/{preview.conversations.length}{tr('）')}</span>
                <button type="button" className="text-xs text-[var(--lx-accent)] hover:underline" onClick={() => setSelConvs(selConvs.size === preview.conversations.length ? new Set() : new Set(preview.conversations.map(c => c.key)))}>
                  {selConvs.size === preview.conversations.length ? tr('取消全选') : tr('全选')}
                </button>
              </div>
              <div className="max-h-60 overflow-y-auto flex flex-col gap-1.5 pr-1">
                {preview.conversations.map(cv => {
                  const checked = selConvs.has(cv.key);
                  return (
                    <label key={cv.key} className={cx('flex items-start gap-2.5 p-2.5 rounded-xl border cursor-pointer transition-colors', checked ? 'border-[var(--lx-accent)] bg-[var(--lx-surface)]' : 'border-[var(--lx-border)] bg-[var(--lx-card)]/40')}>
                      <input type="checkbox" className="mt-0.5" checked={checked} onChange={e => {
                        const n = new Set(selConvs);
                        if (e.target.checked) n.add(cv.key); else n.delete(cv.key);
                        setSelConvs(n);
                      }} />
                      <div className="min-w-0 flex-1">
                        <div className="flex items-center justify-between gap-2">
                          <span className="text-sm font-medium truncate">{cv.title}</span>
                          <span className="text-[11px] text-[var(--lx-text-3)] shrink-0 lx-num">{cv.messageCount}{tr(' 条消息')}{cv.model ? ` · ${cv.model}` : ''}</span>
                        </div>
                        {cv.preview && <div className="text-xs text-[var(--lx-text-2)] truncate mt-0.5">{cv.preview}</div>}
                      </div>
                    </label>
                  );
                })}
              </div>
            </div>
          )}

          {projects && projects.length > 0 && preview.conversations.length > 0 && (
            <label className="text-xs text-[var(--lx-text-2)] flex flex-col gap-1">{tr('可选：将导入的对话统一归入已有项目')}<select className={`${fieldCls} text-sm`} value={targetProjectId} onChange={e => setTargetProjectId(e.target.value)}>
                <option value="">{tr('自动（按源项目结构创建或独立对话）')}</option>
                {projects.map(p => <option key={p.id} value={p.id}>{p.name}</option>)}
              </select>
            </label>
          )}

          {preview.conversations.length === 0 && preview.projects.length === 0 && (
            <div className="text-sm text-[var(--lx-text-2)] py-6 text-center">{tr('未在这些文件中解析到有效对话或项目，请确认文件格式或尝试更换来源。')}</div>
          )}

          <div className="flex justify-end gap-2 pt-2 border-t border-[var(--lx-border)]">
            {embedded
              ? <Button onClick={() => { setPreview(null); setRawUploadFiles(null); setPayloadFiles(null); }} disabled={committing}>{tr('返回重选')}</Button>
              : onClose && <Button onClick={onClose} disabled={committing}>{tr('取消')}</Button>}
            <Button variant="primary" onClick={commit} disabled={committing || (selConvs.size === 0 && selProjs.size === 0)}>
              {committing ? <><Loader2 size={14} className="animate-spin" />{tr('正在导入…')}</> : <><Check size={14} />{tr('导入所选（')}{selProjs.size}{tr(' 项目 / ')}{selConvs.size}{tr(' 对话）')}</>}
            </Button>
          </div>
        </div>
      )}
    </div>
  );
}

export function ImportModal({ onClose, onImported, projects }: {
  onClose: () => void;
  onImported: (result: { firstChatId?: string; firstProjectId?: string }) => void;
  projects?: { id: string; name: string }[];
}) {
  return (
    <Modal title={tr('导入对话与项目')} onClose={onClose} wide>
      <ImportPanel onClose={onClose} onImported={onImported} projects={projects} />
    </Modal>
  );
}
