// Artifacts 6 大创作工坊（对标 Claude Artifacts Studio）：
// 文档、幻灯片、交互式电子表格（支持公式/CSV 导入导出）、设计画板、数据仪表板、交互式白板（便签/图形/画笔/导出 SVG）。
import { tr } from '../i18n';
import { useMemo, useRef, useState } from 'react';
import {
  ArrowLeft, BarChart3, Circle, Download, FileText, FileUp, Grid3X3,
  Minus, MousePointer2, Palette, PenTool, Plus, Presentation,
  Send, Square, StickyNote, Trash2, Type, Upload,
} from 'lucide-react';
import { showToast } from '../lib/copy';
import { COLS, evalFormula } from '../lib/formula';
import type { SpecialMode } from './Composer';
import { Button } from './Button';
import { cx, fieldCls } from './ui';

export type StudioKind = 'doc' | 'slides' | 'sheet' | 'design' | 'data' | 'whiteboard';

const STUDIO_META: Record<StudioKind, { title: string; heading: string; placeholder: string; badge?: string; promptPrefix: string }> = {
  doc: {
    title: tr('文档'),
    heading: tr('与 Lunaris 一起起草计划、备忘录或简报'),
    placeholder: tr('描述主题、受众或直接粘贴素材，例如：起草 Q4 架构评审方案…'),
    promptPrefix: tr('请为我起草一份结构清晰、排版精致的 Markdown 文档（使用 markdown artifact），要求如下：\n'),
  },
  slides: {
    title: tr('幻灯片'),
    heading: tr('粘贴您的想法，将其转化为幻灯片'),
    placeholder: tr('输入演示主题、核心要点或大纲，自动生成可翻页演示文稿…'),
    promptPrefix: tr('请制作一套视觉高级、可键盘/点击翻页的 HTML 幻灯片演示文稿（使用 html artifact），主题与要点如下：\n'),
  },
  sheet: {
    title: tr('电子表格'),
    heading: tr('交互式电子表格'),
    placeholder: tr('描述你想分析或生成的表格内容…'),
    badge: tr('测试版'),
    promptPrefix: tr('请基于以下电子表格数据帮我分析并给出优化后的表格或图表（使用 artifact）：\n'),
  },
  design: {
    title: tr('设计'),
    heading: tr('描述一个想法，将其变成设计'),
    placeholder: tr('描述你想设计的界面、海报、落地页或组件原型…'),
    promptPrefix: tr('请为我设计一份精致、可直接交互预览的界面视觉稿（使用 html artifact），需求如下：\n'),
  },
  data: {
    title: tr('数据'),
    heading: tr('您的数据从何而来？'),
    placeholder: tr('粘贴 CSV / JSON 数据或说明指标维度，生成交互式数据可视化…'),
    promptPrefix: tr('请基于以下数据构建交互式数据仪表板（使用 html artifact，含清晰 KPI 与图表），格式偏好：'),
  },
  whiteboard: {
    title: tr('白板'),
    heading: tr('交互式白板'),
    placeholder: tr('把白板上的架构或想法发给 Lunaris 进一步展开…'),
    badge: tr('测试版'),
    promptPrefix: tr('以下是我白板上的结构与草图元素，请帮我整理成完整方案或可视化图示（使用 artifact）：\n'),
  },
};

export function ArtifactStudio({ kind, designSystems, onBack, onLaunchChat }: {
  kind: StudioKind;
  designSystems?: { id: string; name: string }[];
  onBack: () => void;
  onLaunchChat: (prompt: string, designSystemId?: string, mode?: SpecialMode) => void;
}) {
  const meta = STUDIO_META[kind];
  const [title, setTitle] = useState(tr('未命名'));
  const makeMode = (extraPrefix = ''): SpecialMode => ({
    kind: 'artifact',
    label: tr('产物 · {0}', meta.title),
    promptPrefix: meta.promptPrefix + extraPrefix,
    placeholder: meta.placeholder,
  });

  if (kind === 'sheet') {
    return <SpreadsheetStudio title={title} onTitle={setTitle} onBack={onBack} onAsk={txt => onLaunchChat(txt, undefined, makeMode())} />;
  }
  if (kind === 'whiteboard') {
    return <WhiteboardStudio title={title} onTitle={setTitle} onBack={onBack} onAsk={txt => onLaunchChat(txt, undefined, makeMode())} />;
  }
  return (
    <SplitCreatorStudio
      kind={kind}
      title={title}
      onTitle={setTitle}
      designSystems={designSystems ?? []}
      onBack={onBack}
      onLaunchChat={(txt, dsid, extraPrefix) => onLaunchChat(txt, dsid, makeMode(extraPrefix))}
    />
  );
}

// ---------- 分屏创作工坊：文档 / 幻灯片 / 设计 / 数据 ----------

const DATA_FORMATS = [
  { id: tr('仪表板'), label: tr('仪表板'), desc: tr('KPI 卡片 + 多维图表') },
  { id: 'Visual analysis', label: 'Visual analysis', desc: tr('交互式数据探索') },
  { id: 'Scrollyteller', label: 'Scrollyteller', desc: tr('叙事滚动长图报告') },
  { id: tr('视觉短片'), label: tr('视觉短片'), desc: tr('关键结论动态演示') },
];

function SplitCreatorStudio({ kind, title, onTitle, designSystems, onBack, onLaunchChat }: {
  kind: 'doc' | 'slides' | 'design' | 'data';
  title: string;
  onTitle: (v: string) => void;
  designSystems: { id: string; name: string }[];
  onBack: () => void;
  onLaunchChat: (prompt: string, designSystemId?: string, extraPrefix?: string) => void;
}) {
  const meta = STUDIO_META[kind];
  const [prompt, setPrompt] = useState('');
  const [designId, setDesignId] = useState('');
  const [attachedFile, setAttachedFile] = useState<{ name: string; content: string } | null>(null);
  const [docBody, setDocBody] = useState('');
  const [slides, setSlides] = useState<string[]>([]);
  const [artboards, setArtboards] = useState<string[]>([]);
  const [dataFmt, setDataFmt] = useState(tr('仪表板'));
  const [zoom, setZoom] = useState(100);
  const fileRef = useRef<HTMLInputElement>(null);

  function submit() {
    const parts: string[] = [];
    if (title.trim() && title !== tr('未命名')) parts.push(tr('标题：{0}', title.trim()));
    if (prompt.trim()) parts.push(prompt.trim());
    if (kind === 'doc' && docBody.trim()) parts.push(tr('\n现有草稿内容：\n{0}', docBody.trim()));
    const pages = kind === 'slides' ? slides.filter(s => s.trim()) : kind === 'design' ? artboards.filter(s => s.trim()) : [];
    if (pages.length) parts.push(tr('\n现有草稿内容：\n{0}', pages.join('\n\n---\n\n')));
    if (attachedFile) parts.push(tr('\n参考文件（{0}）：\n{1}', attachedFile.name, attachedFile.content.slice(0, 12000)));
    const extraPrefix = kind === 'data' ? dataFmt + '\n' : '';
    onLaunchChat(parts.join('\n'), designId || undefined, extraPrefix);
  }

  function onFilePicked(f?: File) {
    if (!f) return;
    const reader = new FileReader();
    reader.onload = () => {
      const txt = String(reader.result ?? '');
      setAttachedFile({ name: f.name, content: txt });
      if (kind === 'doc' && !docBody) setDocBody(txt.slice(0, 20000));
      showToast(tr('已载入文件：{0}', f.name));
    };
    reader.readAsText(f);
  }

  return (
    <div className="h-full flex flex-col bg-[var(--lx-bg)]">
      <header className="h-12 px-3 border-b border-[var(--lx-border)] flex items-center gap-2 shrink-0 bg-[var(--lx-surface)]">
        <Button size="sm" variant="quiet" onClick={onBack}><ArrowLeft size={15} />{tr('返回产物')}</Button>
        <span className="text-[var(--lx-border-strong)]">/</span>
        <input value={title} onChange={e => onTitle(e.target.value)} className="bg-transparent text-sm font-medium outline-none px-1.5 py-0.5 rounded hover:bg-[var(--lx-hover)] focus:bg-[var(--lx-hover)] w-44" />
        <span className="text-xs px-2 py-0.5 rounded-md bg-[var(--lx-card)] text-[var(--lx-text-2)]">{meta.title}</span>
        <span className="flex-1" />
        {kind === 'doc' && docBody && (
          <Button size="sm" onClick={() => {
            const url = URL.createObjectURL(new Blob([docBody], { type: 'text/markdown;charset=utf-8' }));
            const a = document.createElement('a'); a.href = url; a.download = `${title || 'document'}.md`; a.click();
            setTimeout(() => URL.revokeObjectURL(url), 1000);
          }}><Download size={14} />{tr('导出 MD')}</Button>
        )}
        <Button size="sm" variant="primary" onClick={submit}><Send size={13} />{tr('让 Lunaris 生成')}</Button>
      </header>

      <div className="flex-1 min-h-0 flex max-md:flex-col">
        {/* 左侧对话引导区 */}
        <div className="w-[380px] max-md:w-full shrink-0 border-r max-md:border-r-0 max-md:border-b border-[var(--lx-border)] flex flex-col justify-between p-5 bg-[var(--lx-surface)]">
          <div className="flex-1 flex flex-col items-center justify-center text-center gap-4 py-6">
            <div className="w-12 h-12 rounded-2xl bg-[var(--lx-card)] border border-[var(--lx-border)] grid place-items-center text-[var(--lx-accent)]">
              {kind === 'doc' ? <FileText size={24} /> : kind === 'slides' ? <Presentation size={24} /> : kind === 'design' ? <PenTool size={24} /> : <BarChart3 size={24} />}
            </div>
            <h2 className="lx-greeting text-xl leading-snug max-w-[260px] m-0">{meta.heading}</h2>

            {(kind === 'doc' || kind === 'slides' || kind === 'data') && (
              <button
                type="button"
                onClick={() => fileRef.current?.click()}
                className="w-full max-w-[280px] flex items-center gap-3 p-3 rounded-xl bg-[var(--lx-card)] border border-[var(--lx-border)] hover:border-[var(--lx-border-strong)] text-left transition-colors"
              >
                <FileUp size={18} className="text-[var(--lx-text-2)] shrink-0" />
                <span className="min-w-0">
                  <span className="block text-sm font-medium">{attachedFile ? attachedFile.name : (kind === 'data' ? tr('导入数据文件') : tr('从文件开始'))}</span>
                  <span className="block text-xs text-[var(--lx-text-3)]">{kind === 'data' ? tr('CSV、JSON 或 Markdown') : tr('笔记、草稿、MD、TXT 或 CSV')}</span>
                </span>
              </button>
            )}
            <input ref={fileRef} type="file" accept=".md,.txt,.csv,.json,.tsv" className="hidden" onChange={e => { onFilePicked(e.target.files?.[0]); e.target.value = ''; }} />

            {designSystems.length > 0 && kind !== 'doc' && (
              <div className="flex items-center gap-2">
                <Palette size={14} className="text-[var(--lx-text-3)]" />
                <select className={`${fieldCls} text-xs h-8`} value={designId} onChange={e => setDesignId(e.target.value)}>
                  <option value="">{tr('选择设计系统（默认）')}</option>
                  {designSystems.map(d => <option key={d.id} value={d.id}>{d.name}</option>)}
                </select>
              </div>
            )}
          </div>

          <div className="rounded-2xl border border-[var(--lx-border-strong)] bg-[var(--lx-surface)] p-2.5 shadow-xs">
            <textarea
              rows={3}
              value={prompt}
              onChange={e => setPrompt(e.target.value)}
              onKeyDown={e => { if (e.key === 'Enter' && (e.ctrlKey || e.metaKey)) { e.preventDefault(); submit(); } }}
              placeholder={meta.placeholder}
              className="w-full bg-transparent outline-none resize-none text-sm leading-relaxed"
            />
            <div className="flex items-center justify-between pt-1.5">
              <span className="text-[11px] text-[var(--lx-text-3)]">{tr('Ctrl + Enter 发送')}</span>
              <Button size="sm" variant="primary" onClick={submit}><Send size={13} />{tr('开始创作')}</Button>
            </div>
          </div>
        </div>

        {/* 右侧实时画布 */}
        <div className="flex-1 min-w-0 bg-[var(--lx-card)] flex flex-col relative overflow-hidden">
          {kind === 'doc' && (
            <div className="flex-1 overflow-y-auto p-6 md:p-10 bg-[var(--lx-surface)]">
              <textarea
                value={docBody}
                onChange={e => setDocBody(e.target.value)}
                placeholder={tr('在此直接起草 Markdown 文档，或在左侧输入指令让 Lunaris 为你生成完整文稿…')}
                className="w-full h-full min-h-[460px] max-w-2xl mx-auto block bg-transparent outline-none resize-none text-[15px] leading-relaxed"
              />
            </div>
          )}

          {kind === 'slides' && (
            <div className="flex-1 flex flex-col items-center justify-center p-6 gap-4 overflow-y-auto">
              {slides.length === 0 ? (
                <div className="text-center text-[var(--lx-text-2)] flex flex-col items-center gap-3">
                  <Presentation size={36} strokeWidth={1.3} className="opacity-50" />
                  <div className="text-sm">{tr('此演示文稿还没有幻灯片。请添加一张，或让 Lunaris 为你生成整套幻灯片。')}</div>
                  <Button onClick={() => setSlides([tr('# 第 1 页：封面标题\n副标题与演讲者')])}><Plus size={14} />{tr('添加幻灯片')}</Button>
                </div>
              ) : (
                <div className="w-full max-w-2xl flex flex-col gap-4">
                  {slides.map((sl, i) => (
                    <div key={i} className="aspect-[16/9] rounded-xl bg-[var(--lx-surface)] border border-[var(--lx-border)] shadow-sm p-6 flex flex-col">
                      <div className="flex items-center justify-between text-xs text-[var(--lx-text-3)] mb-2">
                        <span>{tr('幻灯片 ')}{i + 1}</span>
                        <button type="button" onClick={() => setSlides(s => s.filter((_, idx) => idx !== i))} className="hover:text-[var(--lx-danger)]"><Trash2 size={13} /></button>
                      </div>
                      <textarea value={sl} onChange={e => setSlides(s => s.map((x, idx) => idx === i ? e.target.value : x))} className="flex-1 w-full bg-transparent outline-none resize-none text-base" />
                    </div>
                  ))}
                  <div className="flex justify-center">
                    <Button onClick={() => setSlides(s => [...s, tr('# 第 {0} 页\n- 要点 1\n- 要点 2', s.length + 1)])}><Plus size={14} />{tr('添加幻灯片')}</Button>
                  </div>
                </div>
              )}
            </div>
          )}

          {kind === 'design' && (
            <div className="flex-1 flex flex-col">
              <div className="flex-1 flex flex-col items-center justify-center p-6 overflow-auto">
                {artboards.length === 0 ? (
                  <div className="text-center text-[var(--lx-text-2)] flex flex-col items-center gap-3">
                    <PenTool size={32} strokeWidth={1.3} className="opacity-50" />
                    <div className="text-sm">{tr('此画布还没有画板。请添加一个，或描述需求让 Lunaris 设计。')}</div>
                    <Button onClick={() => setArtboards([tr('主界面画板 1440×900')])}><Plus size={14} />{tr('添加画板')}</Button>
                  </div>
                ) : (
                  <div className="flex flex-wrap gap-6 justify-center" style={{ transform: `scale(${zoom / 100})`, transformOrigin: 'center top' }}>
                    {artboards.map((ab, i) => (
                      <div key={i} className="w-[360px] h-[240px] rounded-xl bg-[var(--lx-surface)] border border-[var(--lx-border-strong)] shadow-sm p-4 flex flex-col">
                        <div className="flex items-center justify-between text-xs text-[var(--lx-text-2)] mb-2">
                          <span className="font-medium">{ab}</span>
                          <button type="button" onClick={() => setArtboards(a => a.filter((_, idx) => idx !== i))}><Trash2 size={13} /></button>
                        </div>
                        <div className="flex-1 rounded-lg border border-dashed border-[var(--lx-border)] grid place-items-center text-xs text-[var(--lx-text-3)]">{tr('点击右上角“让 Lunaris 生成”填充真实界面原型')}</div>
                      </div>
                    ))}
                  </div>
                )}
              </div>
              <div className="p-3 flex justify-end gap-2">
                <Button size="sm" onClick={() => setArtboards(a => [...a, tr('画板 {0}', a.length + 1)])}><Plus size={13} />{tr('添加画板')}</Button>
                <Button size="sm" onClick={() => setZoom(z => z === 100 ? 75 : 100)}>{zoom}%</Button>
              </div>
            </div>
          )}

          {kind === 'data' && (
            <div className="flex-1 flex flex-col items-center justify-center p-8 text-center gap-5">
              <div>
                <div className="text-base font-medium">{tr('选择数据呈现形式')}</div>
                <div className="text-xs text-[var(--lx-text-2)] mt-1">{tr('在左侧导入 CSV/JSON 或输入指标后即可生成')}</div>
              </div>
              <div className="grid grid-cols-2 lg:grid-cols-4 gap-3 w-full max-w-2xl">
                {DATA_FORMATS.map(fmt => (
                  <button
                    key={fmt.id}
                    type="button"
                    onClick={() => setDataFmt(fmt.id)}
                    className={cx(
                      'p-4 rounded-xl border text-left transition-[border-color,background-color,transform] duration-150 active:scale-[0.98]',
                      dataFmt === fmt.id ? 'border-[var(--lx-accent)] bg-[var(--lx-surface)] shadow-xs' : 'border-[var(--lx-border)] bg-[var(--lx-surface)]/70 hover:bg-[var(--lx-surface)]',
                    )}
                  >
                    <div className="h-16 rounded-lg bg-[var(--lx-card)] grid place-items-center mb-2.5 text-[var(--lx-accent)]"><BarChart3 size={22} /></div>
                    <div className="text-sm font-medium">{fmt.label}</div>
                    <div className="text-[11px] text-[var(--lx-text-3)] mt-0.5">{fmt.desc}</div>
                  </button>
                ))}
              </div>
            </div>
          )}
        </div>
      </div>
    </div>
  );
}

// ---------- 交互式电子表格工坊（支持 =SUM / =AVG / 基础四则公式与 CSV 导入导出） ----------

const ROWS = 24;

function SpreadsheetStudio({ title, onTitle, onBack, onAsk }: { title: string; onTitle: (v: string) => void; onBack: () => void; onAsk: (csvText: string) => void }) {
  const [cells, setCells] = useState<Record<string, string>>({});
  const [active, setActive] = useState('A1');
  const csvRef = useRef<HTMLInputElement>(null);

  const toCSV = () => {
    let maxR = 1, maxC = 1;
    for (const [k, v] of Object.entries(cells)) {
      if (!v) continue;
      const m = k.match(/^([A-J])(\d+)$/);
      if (m) { maxC = Math.max(maxC, COLS.indexOf(m[1]) + 1); maxR = Math.max(maxR, Number(m[2])); }
    }
    const lines: string[] = [];
    for (let r = 1; r <= maxR; r++) {
      const row: string[] = [];
      for (let c = 0; c < maxC; c++) {
        const val = evalFormula(cells[`${COLS[c]}${r}`] ?? '', cells);
        row.push(val.includes(',') ? `"${val.replace(/"/g, '""')}"` : val);
      }
      lines.push(row.join(','));
    }
    return lines.join('\n');
  };

  function importCSV(f?: File) {
    if (!f) return;
    const reader = new FileReader();
    reader.onload = () => {
      const lines = String(reader.result ?? '').split(/\r?\n/).filter(Boolean).slice(0, ROWS);
      const next: Record<string, string> = {};
      lines.forEach((ln, ri) => {
        ln.split(',').slice(0, COLS.length).forEach((val, ci) => {
          next[`${COLS[ci]}${ri + 1}`] = val.trim().replace(/^"|"$/g, '');
        });
      });
      setCells(next);
      showToast(tr('已导入 {0} 行 CSV 数据', lines.length));
    };
    reader.readAsText(f);
  }

  return (
    <div className="h-full flex flex-col bg-[var(--lx-surface)]">
      <header className="h-12 px-3 border-b border-[var(--lx-border)] flex items-center gap-2 shrink-0">
        <Button size="sm" variant="quiet" onClick={onBack}><ArrowLeft size={15} />{tr('返回产物')}</Button>
        <Grid3X3 size={16} className="text-[var(--lx-success)]" />
        <input value={title} onChange={e => onTitle(e.target.value)} className="bg-transparent text-sm font-medium outline-none px-1.5 py-0.5 rounded hover:bg-[var(--lx-hover)] w-40" />
        <span className="flex-1" />
        <Button size="sm" onClick={() => csvRef.current?.click()}><Upload size={14} />{tr('导入 CSV')}</Button>
        <Button size="sm" onClick={() => {
          const url = URL.createObjectURL(new Blob(['\uFEFF' + toCSV()], { type: 'text/csv;charset=utf-8' }));
          const a = document.createElement('a'); a.href = url; a.download = `${title || 'sheet'}.csv`; a.click();
          setTimeout(() => URL.revokeObjectURL(url), 1000);
        }}><Download size={14} />{tr('导出 CSV')}</Button>
        <Button size="sm" variant="primary" onClick={() => onAsk(toCSV())}><Send size={13} />{tr('询问 Lunaris')}</Button>
        <input ref={csvRef} type="file" accept=".csv,.tsv,.txt" className="hidden" onChange={e => { importCSV(e.target.files?.[0]); e.target.value = ''; }} />
      </header>

      <div className="h-10 px-3 border-b border-[var(--lx-border)] flex items-center gap-2 bg-[var(--lx-card)]/60 shrink-0">
        <span className="w-12 text-center text-xs font-mono font-medium py-1 rounded bg-[var(--lx-surface)] border border-[var(--lx-border)]">{active}</span>
        <span className="text-xs font-serif italic text-[var(--lx-text-3)]">fx</span>
        <input
          value={cells[active] ?? ''}
          onChange={e => setCells(prev => ({ ...prev, [active]: e.target.value }))}
          placeholder={tr('输入值或公式，如 =SUM(A1:A5)、=AVG(B1:B4)、=A1*B1')}
          className="flex-1 bg-transparent outline-none text-sm font-mono"
        />
      </div>

      <div className="flex-1 overflow-auto">
        <table className="border-collapse w-full table-fixed min-w-[900px]">
          <thead className="sticky top-0 z-10 bg-[var(--lx-card)]">
            <tr>
              <th className="w-11 border border-[var(--lx-border)] text-[11px] font-normal text-[var(--lx-text-3)] h-7" />
              {COLS.map(col => (
                <th key={col} className="border border-[var(--lx-border)] text-xs font-medium text-[var(--lx-text-2)] h-7">{col}</th>
              ))}
            </tr>
          </thead>
          <tbody>
            {Array.from({ length: ROWS }, (_, ri) => {
              const rowNum = ri + 1;
              return (
                <tr key={rowNum}>
                  <td className="border border-[var(--lx-border)] bg-[var(--lx-card)] text-center text-[11px] text-[var(--lx-text-3)] lx-num">{rowNum}</td>
                  {COLS.map(col => {
                    const ref = `${col}${rowNum}`;
                    const isAct = active === ref;
                    const raw = cells[ref] ?? '';
                    const display = isAct ? raw : evalFormula(raw, cells);
                    return (
                      <td key={ref} className={cx('border border-[var(--lx-border)] p-0 h-8', isAct && 'ring-2 ring-inset ring-[var(--lx-accent)]')}>
                        <input
                          value={display}
                          onFocus={() => setActive(ref)}
                          onChange={e => setCells(prev => ({ ...prev, [ref]: e.target.value }))}
                          className="w-full h-full px-2 bg-transparent outline-none text-sm"
                        />
                      </td>
                    );
                  })}
                </tr>
              );
            })}
          </tbody>
        </table>
      </div>
    </div>
  );
}

// ---------- 交互式白板工坊（便签 / 文字 / 图形 / 画笔 / 导出 SVG / 询问 Lunaris） ----------

type WBTool = 'select' | 'sticky' | 'text' | 'rect' | 'circle' | 'pen';
type WBItem =
  | { id: string; kind: 'sticky' | 'text' | 'rect' | 'circle'; x: number; y: number; w: number; h: number; text: string; color: string }
  | { id: string; kind: 'pen'; points: { x: number; y: number }[]; color: string };

function WhiteboardStudio({ title, onTitle, onBack, onAsk }: { title: string; onTitle: (v: string) => void; onBack: () => void; onAsk: (desc: string) => void }) {
  const [tool, setTool] = useState<WBTool>('sticky');
  const [items, setItems] = useState<WBItem[]>([]);
  const [selected, setSelected] = useState<string | null>(null);
  const [zoom, setZoom] = useState(100);
  const svgRef = useRef<SVGSVGElement>(null);
  const dragRef = useRef<{ id: string; ox: number; oy: number } | null>(null);
  const penIdRef = useRef<string | null>(null);

  const ptOf = (e: React.PointerEvent) => {
    const r = svgRef.current!.getBoundingClientRect();
    return { x: Math.round((e.clientX - r.left) / (zoom / 100)), y: Math.round((e.clientY - r.top) / (zoom / 100)) };
  };

  function onDown(e: React.PointerEvent) {
    if ((e.target as HTMLElement).dataset.itemId) return;
    const pt = ptOf(e);
    if (tool === 'select') { setSelected(null); return; }
    const id = 'wb_' + Date.now() + '_' + Math.random().toString(36).slice(2, 6);
    if (tool === 'pen') {
      penIdRef.current = id;
      setItems(prev => [...prev, { id, kind: 'pen', points: [pt], color: '#1A1A1A' }]);
      return;
    }
    const defaults: Record<'sticky' | 'text' | 'rect' | 'circle', { w: number; h: number; text: string; color: string }> = {
      sticky: { w: 160, h: 110, text: tr('双击编辑便签'), color: '#FEF3C7' },
      text: { w: 150, h: 36, text: tr('点击输入文字'), color: 'transparent' },
      rect: { w: 150, h: 90, text: tr('模块'), color: '#EBF2FA' },
      circle: { w: 110, h: 110, text: tr('节点'), color: '#FCE7F3' },
    };
    const d = defaults[tool];
    setItems(prev => [...prev, { id, kind: tool, x: pt.x - d.w / 2, y: pt.y - d.h / 2, ...d }]);
    setSelected(id);
    setTool('select');
  }

  function onMove(e: React.PointerEvent) {
    if (penIdRef.current) {
      const pt = ptOf(e);
      const pid = penIdRef.current;
      setItems(prev => prev.map(it => it.id === pid && it.kind === 'pen' ? { ...it, points: [...it.points, pt] } : it));
      return;
    }
    if (dragRef.current) {
      const pt = ptOf(e);
      const { id, ox, oy } = dragRef.current;
      setItems(prev => prev.map(it => it.id === id && it.kind !== 'pen' ? { ...it, x: pt.x - ox, y: pt.y - oy } : it));
    }
  }

  function onUp() {
    penIdRef.current = null;
    dragRef.current = null;
  }

  const summary = useMemo(() => {
    const lines = items.filter(i => i.kind !== 'pen').map((i, idx) => `${idx + 1}. [${i.kind}] ${(i as { text: string }).text}`);
    return lines.length ? lines.join('\n') : tr('（空白白板，请帮我规划架构图）');
  }, [items]);

  const tools: { id: WBTool; icon: React.ReactNode; label: string }[] = [
    { id: 'select', icon: <MousePointer2 size={16} />, label: tr('选择') },
    { id: 'sticky', icon: <StickyNote size={16} />, label: tr('便签') },
    { id: 'text', icon: <Type size={16} />, label: tr('文字') },
    { id: 'rect', icon: <Square size={16} />, label: tr('矩形') },
    { id: 'circle', icon: <Circle size={16} />, label: tr('圆形') },
    { id: 'pen', icon: <PenTool size={16} />, label: tr('画笔') },
  ];

  return (
    <div className="h-full flex flex-col bg-[var(--lx-surface)] relative">
      <header className="h-12 px-3 border-b border-[var(--lx-border)] flex items-center gap-2 shrink-0">
        <Button size="sm" variant="quiet" onClick={onBack}><ArrowLeft size={15} />{tr('返回产物')}</Button>
        <input value={title} onChange={e => onTitle(e.target.value)} className="bg-transparent text-sm font-medium outline-none px-1.5 py-0.5 rounded hover:bg-[var(--lx-hover)] w-40" />
        <span className="flex-1" />
        <Button size="sm" onClick={() => setZoom(z => Math.max(50, z - 25))}><Minus size={13} /></Button>
        <span className="text-xs lx-num w-10 text-center">{zoom}%</span>
        <Button size="sm" onClick={() => setZoom(z => Math.min(150, z + 25))}><Plus size={13} /></Button>
        {items.length > 0 && <Button size="sm" onClick={() => { setItems([]); setSelected(null); }}><Trash2 size={13} />{tr('清空')}</Button>}
        <Button size="sm" variant="primary" onClick={() => onAsk(summary)}><Send size={13} />{tr('询问 Lunaris')}</Button>
      </header>

      <div
        className="flex-1 relative overflow-hidden select-none"
        style={{
          backgroundImage: 'radial-gradient(var(--lx-border-strong) 1px, transparent 1px)',
          backgroundSize: `${Math.round(24 * zoom / 100)}px ${Math.round(24 * zoom / 100)}px`,
        }}
        onPointerDown={onDown}
        onPointerMove={onMove}
        onPointerUp={onUp}
      >
        <svg ref={svgRef} className="w-full h-full block">
          <g transform={`scale(${zoom / 100})`}>
            {items.map(it => {
              if (it.kind === 'pen') {
                const d = it.points.map((p, i) => `${i === 0 ? 'M' : 'L'}${p.x},${p.y}`).join(' ');
                return <path key={it.id} d={d} fill="none" stroke="currentColor" strokeWidth={2.2} strokeLinecap="round" strokeLinejoin="round" />;
              }
              const isSel = selected === it.id;
              return (
                <g
                  key={it.id}
                  transform={`translate(${it.x},${it.y})`}
                  onPointerDown={e => {
                    e.stopPropagation();
                    setSelected(it.id);
                    const pt = ptOf(e);
                    dragRef.current = { id: it.id, ox: pt.x - it.x, oy: pt.y - it.y };
                  }}
                >
                  {it.kind === 'circle' ? (
                    <ellipse data-item-id={it.id} cx={it.w / 2} cy={it.h / 2} rx={it.w / 2} ry={it.h / 2} fill={it.color} stroke={isSel ? 'var(--lx-accent)' : 'rgba(0,0,0,0.18)'} strokeWidth={isSel ? 2 : 1} />
                  ) : (
                    <rect data-item-id={it.id} width={it.w} height={it.h} rx={it.kind === 'sticky' ? 8 : 10} fill={it.color} stroke={it.kind === 'text' ? (isSel ? 'var(--lx-accent)' : 'transparent') : (isSel ? 'var(--lx-accent)' : 'rgba(0,0,0,0.15)')} strokeWidth={isSel ? 2 : 1} />
                  )}
                  <foreignObject x={8} y={8} width={Math.max(20, it.w - 16)} height={Math.max(20, it.h - 16)}>
                    <textarea
                      value={it.text}
                      onPointerDown={e => e.stopPropagation()}
                      onChange={e => setItems(prev => prev.map(x => x.id === it.id && x.kind !== 'pen' ? { ...x, text: e.target.value } : x))}
                      style={{ width: '100%', height: '100%', background: 'transparent', border: 0, outline: 'none', resize: 'none', fontSize: 13, color: '#1A1A1A', textAlign: it.kind === 'circle' || it.kind === 'rect' ? 'center' : 'left' }}
                    />
                  </foreignObject>
                </g>
              );
            })}
          </g>
        </svg>

        {items.length === 0 && (
          <div className="pointer-events-none absolute inset-0 grid place-items-center text-sm text-[var(--lx-text-3)]">{tr('点击空白画布放置便签、图形或自由绘制')}</div>
        )}

        {/* 底部悬浮工具栏（对标 Claude Whiteboard） */}
        <div
          onPointerDown={e => e.stopPropagation()}
          className="absolute bottom-5 left-1/2 -translate-x-1/2 flex items-center gap-1 p-1.5 rounded-2xl bg-[var(--lx-surface)] border border-[var(--lx-border-strong)] shadow-lg"
        >
          {tools.map(t => (
            <button
              key={t.id}
              type="button"
              title={t.label}
              onClick={() => setTool(t.id)}
              className={cx(
                'h-9 px-2.5 rounded-xl inline-flex items-center gap-1.5 text-xs transition-[background-color,color,transform] duration-150 active:scale-[0.96]',
                tool === t.id ? 'bg-[var(--lx-selected)] text-[var(--lx-text)] font-medium' : 'text-[var(--lx-text-2)] hover:bg-[var(--lx-hover)]',
              )}
            >
              {t.icon}<span className="max-sm:hidden">{t.label}</span>
            </button>
          ))}
        </div>
      </div>
    </div>
  );
}
