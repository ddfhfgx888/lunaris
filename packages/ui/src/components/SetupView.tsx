import { tr } from '../i18n';
import { useState } from 'react';
import { api, ApiError } from '../lib/api';
import { Button } from './Button';
import { fieldCls } from './ui';
import { ProviderFields, areaCls, cfgError, cleanCfg, emptyCfg, providerInfo, type CapRule, type NativeProvider, type ProviderCfg } from './ProviderFields';

/** 接口类型。type 是渠道的 upstreamType（决定是否带同步价格 / 余额能力）；provider 是网关和上游说话的协议：
 *  openai = OpenAI 兼容；gemini / anthropic / vertex / azure / bedrock = 各自的原生接口（选了哪个就只显示哪个的字段）。 */
export const CHANNEL_PRESETS: { id: string; label: string; type: 'openai' | 'newapi' | 'oneapi' | 'openrouter'; provider?: NativeProvider; base: string; hint?: string }[] = [
  { id: 'openai', label: tr('OpenAI 兼容'), type: 'openai', base: 'https://api.openai.com/v1', hint: tr('任意 OpenAI 兼容服务（含 DeepSeek、Moonshot、Qwen 等），填它的 /v1 地址。') },
  { id: 'gemini-native', label: tr('Google Gemini（原生）'), type: 'openai', provider: 'gemini', base: '' },
  { id: 'anthropic-native', label: tr('Anthropic Claude（原生 Messages）'), type: 'openai', provider: 'anthropic', base: '' },
  { id: 'vertex-native', label: tr('Google Vertex AI（原生）'), type: 'openai', provider: 'vertex', base: '' },
  { id: 'azure', label: tr('Microsoft Azure OpenAI / Foundry'), type: 'openai', provider: 'azure', base: '', hint: tr('端点形如 https://你的资源.openai.azure.com 或 https://你的资源.services.ai.azure.com。') },
  { id: 'bedrock', label: tr('AWS Bedrock'), type: 'openai', provider: 'bedrock', base: '' },
  { id: 'openrouter', label: 'OpenRouter', type: 'openrouter', base: 'https://openrouter.ai/api/v1' },
  { id: 'newapi', label: 'New API', type: 'newapi', base: '', hint: tr('填你自己的 New API 站点地址，如 https://你的域名/v1。') },
  { id: 'oneapi', label: 'One API', type: 'oneapi', base: '', hint: tr('填你自己的 One API 站点地址，如 https://你的域名/v1。') },
  { id: 'anthropic', label: tr('Anthropic（OpenAI 兼容端点）'), type: 'openai', base: 'https://api.anthropic.com/v1', hint: tr('走 Anthropic 的 OpenAI 兼容端点；要用思考块 / 缓存等原生能力请选“原生 Messages”。') },
  { id: 'gemini', label: tr('Gemini（OpenAI 兼容端点）'), type: 'openai', base: 'https://generativelanguage.googleapis.com/v1beta/openai', hint: tr('走 Gemini 的 OpenAI 兼容端点；推荐改用“Google Gemini（原生）”。') },
  { id: 'vertex', label: tr('Vertex AI Express（旧配置，原生）'), type: 'openai', base: 'https://aiplatform.googleapis.com/v1/publishers/google', hint: tr('旧版写法，仍可用；新建请选“Google Vertex AI（原生）”。') },
  { id: 'deepseek', label: 'DeepSeek', type: 'openai', base: 'https://api.deepseek.com' },
  { id: 'moonshot', label: 'Moonshot（Kimi）', type: 'openai', base: 'https://api.moonshot.cn/v1' },
];
// 平台管理员添加渠道：只填名称、接口类型、Base URL、API Key；创建后再用“拉取模型”导入模型。
export function SetupView({ onDone, onCancel, cancelLabel = tr('取消') }: { onDone: (channelId?: string) => void; onCancel?: () => void; cancelLabel?: string }) {
  const [f, setF] = useState({ name: '', preset: 'openai', baseUrl: '', key: '' });
  const [cfg, setCfg] = useState<ProviderCfg>(emptyCfg());
  const [caps, setCaps] = useState<CapRule[] | null>([]);
  const [err, setErr] = useState('');
  const [busy, setBusy] = useState(false);
  const set = (k: 'name' | 'baseUrl' | 'key') => (e: React.ChangeEvent<HTMLInputElement | HTMLTextAreaElement>) => setF({ ...f, [k]: e.target.value });
  const preset = CHANNEL_PRESETS.find(x => x.id === f.preset) ?? CHANNEL_PRESETS[0];

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    setBusy(true); setErr('');
    try {
      const prov = preset.provider as NativeProvider | undefined;
      const info = prov ? providerInfo[prov] : undefined;
      const baseUrl = f.baseUrl.trim() || preset.base || info?.base || ''; // 留空 = 用该类型的默认地址
      if (!baseUrl && (!prov || info?.baseRequired)) { setErr(tr('请填写 Base URL')); return; }
      if (prov) { const m = cfgError(prov, cfg, f.key); if (m) { setErr(m); return; } }
      if (!caps) { setErr(tr('模型能力覆盖不是有效的 JSON 数组')); return; }
      const ch = await api<{ id: string }>('/platform/channels', 'POST', {
        name: f.name, ...(baseUrl ? { baseUrl } : {}), keys: [f.key.trim()], upstreamType: preset.type,
        ...(prov ? { provider: prov, extra: { cfg: cleanCfg(prov, cfg, caps) } } : {}),
      });
      onDone(ch.id);
    } catch (x) { setErr(x instanceof ApiError ? x.message : tr('网络错误')); } finally { setBusy(false); }
  }

  const lbl = 'flex flex-col gap-1.5 text-sm';
  return (
    <div className="min-h-full grid place-items-center p-6 bg-[var(--lx-bg)]">
      <form onSubmit={submit} className="w-full max-w-md flex flex-col gap-4">
        <h1 className="lx-serif text-3xl">{tr('添加渠道')}</h1>
        <p className="text-sm text-[var(--lx-text-2)] -mt-2">{tr('只需名称、接口类型、Base URL 和 API Key。Key 加密保存，不会回显。创建后在“渠道与模型”里用“拉取模型”导入模型。')}</p>
        <label className={lbl}>{tr('渠道名称')}<input className={fieldCls} value={f.name} onChange={set('name')} required /></label>
        <label className={lbl}>{tr('选择接口类型')}<select className={fieldCls} aria-label={tr('接口类型')} value={f.preset} onChange={e => { setF({ ...f, preset: e.target.value, baseUrl: '', key: '' }); setCfg(emptyCfg()); setCaps([]); setErr(''); }}>
            {CHANNEL_PRESETS.map(x => <option key={x.id} value={x.id}>{x.label}</option>)}
          </select>
          {preset.hint && <span className="text-xs text-[var(--lx-text-3)]">{preset.hint}</span>}
        </label>
        {(!preset.provider || providerInfo[preset.provider].baseRequired || ['gemini', 'anthropic'].includes(preset.provider ?? '')) && (
          <label className={lbl}>{preset.provider && !providerInfo[preset.provider].baseRequired ? tr('Base URL（可选）') : 'Base URL'}<input className={fieldCls} placeholder={preset.base || (preset.provider && providerInfo[preset.provider].base) || (preset.provider === 'azure' ? tr('https://你的资源.openai.azure.com') : tr('https://你的站点/v1'))} value={f.baseUrl} onChange={set('baseUrl')} required={!preset.provider ? !preset.base : providerInfo[preset.provider].baseRequired} />
            {(preset.base || (preset.provider && providerInfo[preset.provider].base)) && <span className="text-xs text-[var(--lx-text-3)]">{tr('留空使用默认：')}{preset.base || (preset.provider && providerInfo[preset.provider].base)}</span>}</label>
        )}
        {preset.provider && <ProviderFields key={preset.id} provider={preset.provider} cfg={cfg} onChange={setCfg} caps={caps} onCaps={setCaps} />}
        <label className={lbl}>{preset.provider ? providerInfo[preset.provider].keyLabel : 'API Key'}
          {preset.provider && providerInfo[preset.provider].multiline
            ? <textarea className={areaCls} rows={4} autoComplete="off" spellCheck={false} value={f.key} onChange={set('key')} required />
            : <input className={fieldCls} type="password" autoComplete="new-password" value={f.key} onChange={set('key')} required />}
          {preset.provider && <span className="text-xs text-[var(--lx-text-3)] break-words min-w-0">{providerInfo[preset.provider].keyHint}</span>}</label>
        {err && <div className="text-sm text-[var(--lx-danger)]" role="alert">{err}</div>}
        <div className="flex gap-2 justify-end">
          {onCancel && <Button onClick={onCancel}>{cancelLabel}</Button>}
          <Button variant="primary" type="submit" disabled={busy}>{tr('保存')}</Button>
        </div>
      </form>
    </div>
  );
}
