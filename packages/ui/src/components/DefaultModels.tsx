// 设置 → 默认模型：对话、标题、摘要与记忆、研究各自用哪个模型；听写和朗读由管理员配置，这里只显示当前生效的。
import { tr } from '../i18n';
import { useEffect, useState } from 'react';
import { api, ApiError } from '../lib/api';
import { H, SettingRow, pick } from './SettingsPanels';
import { DEFAULTS_EVENT, notifyDefaultsChanged } from './ImageGen';

type Kind = 'chat' | 'title' | 'summary' | 'research' | 'transcribe' | 'speech' | 'image' | 'video';
type Eff = Record<Kind, { model?: string; source?: 'user' | 'platform' | 'plan' | 'fallback' }>;
type M = { id: string; displayName: string };

const KINDS: { k: Kind; label: string; hint: string; user: boolean }[] = [
  { k: 'chat', label: tr('默认对话模型'), hint: tr('新对话默认使用的模型。'), user: true },
  { k: 'title', label: tr('标题生成模型'), hint: tr('给对话自动起标题；选一个便宜的小模型即可。只有选了模型（你自己选，或平台给了默认）才会 AI 起标题，否则用首条消息截取。'), user: true },
  { k: 'summary', label: tr('摘要与记忆模型'), hint: tr('生成回顾、整理记忆时使用。'), user: true },
  { k: 'research', label: tr('研究模型'), hint: tr('研究模式下做多轮搜索与写报告。'), user: true },
  { k: 'image', label: tr('图片生成模型'), hint: tr('对话里生成图片时默认使用。'), user: true },
  { k: 'transcribe', label: tr('听写模型'), hint: tr('语音输入使用，由管理员配置。'), user: false },
  { k: 'speech', label: tr('朗读模型'), hint: tr('消息朗读使用，由管理员配置。'), user: false },
];
const srcText = { user: tr('你的设置'), platform: tr('平台默认'), plan: tr('套餐默认'), fallback: tr('自动选择') } as const;

export function DefaultModelsPanel() {
  const [models, setModels] = useState<M[]>([]);
  const [imgs, setImgs] = useState<M[]>([]);
  const [vids, setVids] = useState<M[]>([]);
  const [eff, setEff] = useState<Eff | null>(null);
  const [saved, setSaved] = useState<Partial<Record<Kind, string>>>({});
  const [err, setErr] = useState('');
  const load = () => api<Eff>('/me/default-models').then(setEff).catch(() => {});
  const loadSaved = () => api<{ preferences?: { defaultModels?: Record<string, string> } }>('/me').then(m => setSaved(m.preferences?.defaultModels ?? {})).catch(() => {});
  // 主模型选择器里改了默认生图模型时同步
  useEffect(() => {
    const h = () => { load(); loadSaved(); };
    window.addEventListener(DEFAULTS_EVENT, h);
    return () => window.removeEventListener(DEFAULTS_EVENT, h);
  }, []);
  useEffect(() => {
    api<{ data: M[] }>('/models').then(r => setModels(r.data.filter(m => !(m as { hybrid?: boolean }).hybrid))).catch(() => {});
    api<{ data: M[] }>('/models?kind=image').then(r => setImgs(r.data)).catch(() => {});
    api<{ preferences?: { defaultModels?: Record<string, string> } }>('/me').then(m => setSaved(m.preferences?.defaultModels ?? {})).catch(() => {});
    load();
  }, []);
  async function set(k: Kind, v: string) {
    setErr('');
    try { await api('/me/preferences', 'PUT', { defaultModels: { [k]: v } }); setSaved(s => ({ ...s, [k]: v })); load(); notifyDefaultsChanged(); } catch (e) { setErr(e instanceof ApiError ? e.message : tr('保存失败')); }
  }
  return (
    <div>
      <p className="text-[13px] text-[var(--lx-text-2)] mb-2">{tr('不指定时，会使用管理员设置的平台默认，再没有就自动选择第一个可用模型。')}</p>
      <H>{tr('模型')}</H>
      {KINDS.map(({ k, label, hint, user }) => {
        const e = eff?.[k];
        return (
          <SettingRow key={k} label={label} hint={user ? hint : `${hint}${e?.model ? tr('当前：{0}', e.model) : ''}`}>
            {user ? (
              <select className={pick} aria-label={label} value={saved[k] ?? ''} onChange={ev => set(k, ev.target.value)}>
                <option value="">{e?.model ? `${e.source === 'user' ? tr('自动') : srcText[e.source ?? 'fallback']}${tr('（')}${e.model}${tr('）')}` : tr('自动选择')}</option>
                {(k === 'image' ? imgs : k === 'video' ? vids : models).map(m => <option key={m.id} value={m.id}>{m.displayName}</option>)}
              </select>
            ) : <span className="text-[14px] text-[var(--lx-text-2)]">{e?.model ? `${e.model} · ${srcText[e.source ?? 'fallback']}` : tr('未配置')}</span>}
          </SettingRow>
        );
      })}
      {err && <div className="text-sm text-[var(--lx-danger)] mt-2" role="alert">{err}</div>}
    </div>
  );
}
