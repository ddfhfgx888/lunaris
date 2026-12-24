import { tr } from '../i18n';
import { useState } from 'react';
import { api } from '../lib/api';
import { errText, Field, FieldGrid, Segmented, Select, Sheet, TextArea, TextInput, type Option } from './AdminUi';
import { Button } from './Button';

const PERSONA_CATS: Option[] = [['gentle', tr('温柔治愈')], ['lively', tr('元气活泼')], ['tsundere', tr('傲娇高冷')], ['gentleman', tr('绅士优雅')], ['creature', tr('猫猫与幻想生物')], ['curious', tr('好奇探索')], ['humor', tr('幽默搞怪')], ['wise', tr('沉稳智慧')], ['world', tr('世界观人格')], ['language', tr('语言风格')], ['companion', tr('情绪陪伴')]];
const ASSISTANT_CATS: Option[] = [['general', tr('通用')], ['writing', tr('写作')], ['learning', tr('学习')], ['coding', tr('编程')], ['life', tr('生活')], ['roleplay', tr('模拟练习')], ['professional', tr('专业领域')]];
const BLANK = { kind: 'persona' as 'persona' | 'assistant', id: '', name: '', description: '', category: 'gentle', author: '', traits: '', speech: '', address: '', emotion: '', boundaries: '', sample: '', text: '' };

/** 管理员：写一个人格或助手放进市场目录。服务端会再次严格校验。 */
export function PersonaAdd({ onAdded, onClose }: { onAdded: () => void; onClose: () => void }) {
  const [f, setF] = useState(BLANK);
  const [err, setErr] = useState('');
  const [busy, setBusy] = useState(false);
  const set = (p: Partial<typeof BLANK>) => setF(x => ({ ...x, ...p }));
  const persona = f.kind === 'persona';
  const area = (k: 'traits' | 'speech' | 'emotion' | 'boundaries' | 'text' | 'sample', max?: number, rows = 2) => <TextArea rows={rows} maxLength={max} required={k !== 'boundaries'} value={f[k]} onChange={e => set({ [k]: e.target.value })} />;
  async function add() {
    setErr(''); setBusy(true);
    try {
      const base = { id: f.id.trim(), kind: f.kind, name: f.name.trim(), description: f.description.trim(), category: f.category, author: f.author.trim() || tr('本站管理员'), license: 'LicenseRef-Lunaris-original', tags: [] as string[] };
      const item = persona
        ? { ...base, persona: { traits: f.traits, speech: f.speech, address: f.address, emotion: f.emotion, boundaries: f.boundaries }, sample: f.sample.split('\n').map(x => x.trim()).filter(Boolean).slice(0, 2) }
        : { ...base, assistant: { instructions: f.text } };
      const r = await api<{ added?: string[]; errors?: { id: string; error: string }[] }>('/platform/catalog/items', 'POST', { items: [item] });
      if (r?.errors?.length) { setErr(r.errors[0].error); return; }
      onAdded();
    } catch (x) { setErr(errText(x, tr('没能加入目录'))); } finally { setBusy(false); }
  }
  return (
    <Sheet title={tr('写人格或助手')} size="lg" onClose={onClose} dirty={!busy && JSON.stringify(f) !== JSON.stringify(BLANK)} onSubmit={() => void add()}
      footer={<>{err && <span role="alert" className="flex-1 text-sm text-[var(--lx-danger)]">{err}</span>}<Button variant="ghost" onClick={onClose}>{tr('取消')}</Button><Button type="submit" variant="primary" disabled={busy}>{busy ? tr('正在加入…') : tr('加入目录')}</Button></>}>
      <div className="flex flex-col gap-2"><Segmented label={tr('类型')} value={f.kind} onChange={kind => set({ kind, category: kind === 'persona' ? 'gentle' : 'general' })} items={[['persona', tr('人格')], ['assistant', tr('助手')]]} />
        <p className="text-xs text-[var(--lx-text-2)]">{persona ? tr('改变 AI 在所有对话里的说话风格。') : tr('用户安装后，会成为“我的助手”里的一个助手。')}</p></div>
      <FieldGrid>
        <Field label={tr('名称')} required><TextInput value={f.name} onChange={e => set({ name: e.target.value })} required /></Field>
        <Field label={tr('编号')} help={tr('只用小写字母、数字和 -，不能和已有的重复。')} required><TextInput className="font-mono" value={f.id} onChange={e => set({ id: e.target.value })} required placeholder={persona ? 'persona-my-style' : 'assistant-my-task'} /></Field>
        <Field label={tr('分类')}><Select value={f.category} onChange={e => set({ category: e.target.value })} options={persona ? PERSONA_CATS : ASSISTANT_CATS} /></Field>
        <Field label={tr('作者')} optional><TextInput value={f.author} onChange={e => set({ author: e.target.value })} placeholder={tr('本站管理员')} /></Field>
      </FieldGrid>
      <Field label={tr('一句话说明')} required><TextInput value={f.description} onChange={e => set({ description: e.target.value })} required /></Field>
      {persona ? <>
        <Field label={tr('性格')} help={tr('不超过 400 字。')} required>{area('traits', 400)}</Field>
        <Field label={tr('说话方式')} help={tr('不超过 400 字。')} required>{area('speech', 400)}</Field>
        <Field label={tr('怎么称呼用户')} help={tr('可以写 {nickname}，会换成用户的昵称。用“；”分句，用户没有昵称时，带它的那一句会去掉。')} required><TextInput value={f.address} onChange={e => set({ address: e.target.value })} required /></Field>
        <Field label={tr('怎么表达情绪')} help={tr('不超过 300 字。')} required>{area('emotion', 300)}</Field>
        <Field label={tr('不做什么')} help={tr('不超过 300 字。')} optional>{area('boundaries', 300)}</Field>
        <Field label={tr('示例')} help={tr('写一到两句它会说的话，每行一句。')} required>{area('sample')}</Field>
      </> : <Field label={tr('给助手的指令')} help={tr('不超过 2000 字。')} required>{area('text', 2000, 7)}</Field>}
      <p className="text-xs text-[var(--lx-text-2)] leading-relaxed">{tr('不能包含越狱、色情、冒充真人等内容，提交时会检查。')}{persona && tr('人格的全部文字合起来不能超过 800 字。')}</p>
    </Sheet>
  );
}
