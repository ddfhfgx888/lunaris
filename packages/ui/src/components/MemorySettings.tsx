// 个性化市场 → 人格 → 我的 → 记忆分区（原 设置 → 记忆）：开关、导入导出和记忆列表，版式参照 Claude。
import { tr } from '../i18n';
import { useEffect, useState } from 'react';
import { api, ApiError, apiRaw } from '../lib/api';
import { Button } from './Button';
import { Memory } from './Settings';
import { H, SettingRow } from './SettingsPanels';
import { Switch, fieldCls, fieldStyle } from './ui';
import { MemoryImportHistory, MemoryImportWizard, SOURCE_LABEL } from './MemoryImport';

type Flags = { memory: boolean; searchHistory: boolean; generateFromChats: boolean; includeSensitive: boolean };
const defaults: Flags = { memory: true, searchHistory: true, generateFromChats: true, includeSensitive: false };

export function MemorySettings() {
  const [f, setF] = useState<Flags>(defaults);
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null);
  const [imp, setImp] = useState(false);
  const [text, setText] = useState('');
  const [rev, setRev] = useState(0);
  const [wizard, setWizard] = useState(false);
  const [srcFilter, setSrcFilter] = useState('');
  useEffect(() => {
    api<{ preferences?: Partial<Flags> }>('/me').then(m => setF({ ...defaults, ...m.preferences })).catch(() => {});
  }, []);
  const say = (ok: boolean, t: string) => setMsg({ ok, text: t });
  async function set(k: keyof Flags, v: boolean) {
    const prev = f;
    setF({ ...f, [k]: v });
    try { await api('/me/preferences', 'PUT', { [k]: v }); } catch (e) { setF(prev); say(false, e instanceof ApiError ? e.message : tr('保存失败')); }
  }
  async function doImport() {
    try {
      const r = await api<{ imported: number; skipped: number }>('/memories/import', 'POST', { text });
      say(true, tr('已导入 {0} 条，跳过 {1} 条', r.imported, r.skipped)); setText(''); setImp(false); setRev(n => n + 1);
    } catch (e) { say(false, e instanceof ApiError ? e.message : tr('导入失败')); }
  }
  async function doExport() {
    try {
      const r = await apiRaw('/memories/export');
      if (!r.ok) throw new Error();
      const a = document.createElement('a');
      a.href = URL.createObjectURL(await r.blob()); a.download = 'lunaris-memories.zip'; a.click();
      setTimeout(() => URL.revokeObjectURL(a.href), 1000);
    } catch { say(false, tr('导出失败')); }
  }
  return (
    <div>
      <H>{tr('记忆')}</H>
      <SettingRow label={tr('启用记忆')} hint={tr('模型可以保存并在之后的对话中参考关于你的信息；临时对话不使用。')}><Switch label={tr('启用记忆')} checked={f.memory} onChange={v => set('memory', v)} /></SettingRow>
      <SettingRow label={tr('搜索并引用历史对话')} hint={tr('允许模型在需要时检索你过去的对话。')}><Switch label={tr('搜索并引用历史对话')} checked={f.searchHistory} onChange={v => set('searchHistory', v)} /></SettingRow>
      <SettingRow label={tr('从对话生成记忆')} hint={tr('模型会从对话中自动提炼值得记住的内容。')}><Switch label={tr('从对话生成记忆')} checked={f.generateFromChats} onChange={v => set('generateFromChats', v)} /></SettingRow>
      <SettingRow label={tr('包含敏感话题')} hint={tr('关闭时，涉及健康、宗教、政治倾向、财务账户、证件号等内容不会被记住。')}><Switch label={tr('包含敏感话题')} checked={f.includeSensitive} onChange={v => set('includeSensitive', v)} /></SettingRow>
      <H>{tr('导入与导出')}</H>
      <SettingRow label={tr('从其他 AI 应用导入')} hint={tr('从 ChatGPT、Claude、Gemini 导入记忆与对话，从 Claude Code、Codex 导入会话与项目指令；导入前可逐条勾选，导入后可撤销。')}><Button onClick={() => setWizard(true)}>{tr('开始导入')}</Button></SettingRow>
      <SettingRow label={tr('快速粘贴记忆')} hint={tr('把记忆文本直接粘贴进来，每行一条。')}><Button onClick={() => setImp(!imp)}>{imp ? tr('取消') : tr('粘贴')}</Button></SettingRow>
      {imp && (
        <div className="flex flex-col gap-2 mb-3">
          <textarea className={`${fieldCls} h-auto py-2`} style={fieldStyle} rows={6} value={text} onChange={e => setText(e.target.value)} placeholder={tr('粘贴记忆内容，每行一条')} />
          <div className="flex justify-end"><Button variant="primary" disabled={!text.trim()} onClick={doImport}>{tr('导入')}</Button></div>
        </div>
      )}
      <SettingRow label={tr('导出记忆')} hint={tr('打包下载全部记忆（JSON 与 Markdown）。')}><Button onClick={doExport}>{tr('导出 zip')}</Button></SettingRow>
      {msg && <div className={`text-sm mt-2 ${msg.ok ? 'text-[var(--lx-success)]' : 'text-[var(--lx-danger)]'}`} role="status">{msg.text}</div>}
      <MemoryImportHistory rev={rev} onChanged={() => setRev(n => n + 1)} />
      <div className="flex items-center gap-3 mt-7 mb-1">
        <h3 className="text-[16px] font-semibold flex-1">{tr('已保存的记忆')}</h3>
        <select className="h-8 px-2 text-sm rounded-lg border border-[var(--lx-border)] bg-[var(--lx-surface)]" value={srcFilter} onChange={e => setSrcFilter(e.target.value)} aria-label={tr('按来源筛选')}>
          <option value="">{tr('全部来源')}</option><option value="manual">{tr('对话中保存 / 手动添加')}</option>
          {Object.entries(SOURCE_LABEL).map(([k, v]) => <option key={k} value={`import:${k}`}>{tr('从 ')}{v}{tr(' 导入')}</option>)}
        </select>
      </div>
      <div className="mt-2"><Memory key={`${rev}-${srcFilter}`} source={srcFilter} /></div>
      {wizard && <MemoryImportWizard onClose={() => setWizard(false)} onDone={() => setRev(n => n + 1)} />}
    </div>
  );
}
