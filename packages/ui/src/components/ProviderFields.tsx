// 渠道协议（provider）相关的表单：管理员选哪种协议，就只看到那种协议的字段。
// 协议 = 网关怎么和上游说话（openai 兼容 / gemini / anthropic / vertex / azure / bedrock）；
// OpenRouter、New API、One API 仍是“OpenAI 兼容协议 + 上游类型”，见 AdminChannels。
import { tr } from '../i18n';
import { useState } from 'react';
import { fieldCls } from './ui';

/** 多行输入框：fieldCls 是单行高度，需放开 */
export const areaCls = `${fieldCls} h-auto py-2`;

export type ProviderCfg = {
  region?: string; project?: string; location?: string; apiVersion?: string; anthropicVersion?: string; anthropicBeta?: string;
  deployments?: Record<string, string>;
  api?: '' | 'responses' | 'chat';
};
export type CapRule = { match: string; note?: string; caps: Record<string, unknown> };

export const NATIVE_PROVIDERS = ['gemini', 'anthropic', 'vertex', 'azure', 'bedrock'] as const;
export type NativeProvider = typeof NATIVE_PROVIDERS[number];
export const isNative = (p?: string): p is NativeProvider => !!p && (NATIVE_PROVIDERS as readonly string[]).includes(p);

export const providerLabel = (p?: string) => ({
  gemini: 'Google Gemini API', anthropic: 'Anthropic Messages', vertex: 'Google Vertex AI', azure: 'Azure OpenAI / Foundry', bedrock: 'AWS Bedrock',
} as Record<string, string>)[p ?? ''] ?? '';

/** 每种协议的默认 Base URL（留空即用）与密钥格式提示。 */
export const providerInfo: Record<NativeProvider, { base: string; baseRequired: boolean; keyLabel: string; keyHint: string; multiline: boolean }> = {
  gemini: { base: 'https://generativelanguage.googleapis.com/v1beta', baseRequired: false, keyLabel: 'Gemini API Key', keyHint: tr('在 Google AI Studio 创建的 API Key。'), multiline: false },
  anthropic: { base: 'https://api.anthropic.com/v1', baseRequired: false, keyLabel: 'Anthropic API Key', keyHint: tr('以 sk-ant- 开头的 API Key；走 /v1/messages 原生接口。'), multiline: false },
  vertex: { base: '', baseRequired: false, keyLabel: tr('Vertex 凭据'), keyHint: tr('三选一：Express Mode API Key（AQ.…）、服务账号 JSON（整段粘贴，需要下面的项目 ID）、或一个 ya29. 开头的访问令牌。'), multiline: true },
  azure: { base: '', baseRequired: true, keyLabel: tr('Azure API Key'), keyHint: tr('资源的 API Key。目前只支持密钥，不支持 Microsoft Entra ID。'), multiline: false },
  bedrock: { base: '', baseRequired: false, keyLabel: tr('Bedrock 凭据'), keyHint: tr('二选一：Bedrock API Key（一整串），或 IAM 访问密钥 JSON：{"accessKeyId":"…","secretAccessKey":"…","sessionToken":"可选"}。'), multiline: true },
};

export const emptyCfg = (): ProviderCfg => ({});

const lbl = 'flex flex-col gap-1.5 text-[13px] font-medium';
const sub = 'font-normal text-xs text-[var(--lx-text-2)]';

const depsToText = (d?: Record<string, string>) => Object.entries(d ?? {}).map(([k, v]) => `${k}=${v}`).join('\n');
const textToDeps = (s: string) => {
  const out: Record<string, string> = {};
  for (const line of s.split('\n')) {
    const i = line.indexOf('=');
    if (i > 0 && line.slice(i + 1).trim()) out[line.slice(0, i).trim()] = line.slice(i + 1).trim();
  }
  return out;
};

/** 去掉空字段，只留这个协议用得到的。 */
export function cleanCfg(provider: NativeProvider, c: ProviderCfg, caps?: CapRule[]): ProviderCfg & { caps?: CapRule[] } {
  const o: ProviderCfg & { caps?: CapRule[] } = {};
  const put = (k: keyof ProviderCfg, v?: string) => { if (v && v.trim()) (o as any)[k] = v.trim(); };
  if (provider === 'vertex') { put('project', c.project); put('location', c.location); }
  if (provider === 'bedrock') put('region', c.region);
  if (provider === 'azure') { if (c.api) o.api = c.api; put('apiVersion', c.apiVersion); if (c.deployments && Object.keys(c.deployments).length) o.deployments = c.deployments; }
  if (provider === 'anthropic') { put('anthropicVersion', c.anthropicVersion); put('anthropicBeta', c.anthropicBeta); }
  if (caps && caps.length) o.caps = caps;
  return o;
}

/** 前端的必填检查（后端还会再校验一遍）。 */
export function cfgError(provider: NativeProvider, c: ProviderCfg, key: string): string {
  if (provider === 'bedrock' && !(c.region ?? '').trim()) return tr('请填写 AWS 区域，如 us-east-1');
  if (provider === 'vertex' && key.trim().startsWith('{') && !(c.project ?? '').trim()) return tr('服务账号 JSON 需要填写项目 ID');
  return '';
}

/** OpenAI / Azure 渠道调用哪个接口：自动 | Responses | chat/completions。 */
export function ApiSelect({ value, onChange, azure }: { value?: string; onChange: (v: ProviderCfg['api']) => void; azure?: boolean }) {
  return (
    <label className={lbl}>{tr('调用的接口')}
      <select className={fieldCls} value={value ?? ''} onChange={e => onChange(e.target.value as ProviderCfg['api'])}>
        <option value="">{tr('自动（推荐）')}</option>
        <option value="responses">{tr('始终用 Responses（/responses）')}</option>
        <option value="chat">{tr('始终用 chat/completions')}</option>
      </select>
      <span className={sub}>{azure ? tr('自动：模型要求时用 Responses（Azure v1 路由），否则 chat/completions。') : tr('自动：只有直连 OpenAI 官方、且模型要求时才用 Responses；第三方兼容端点永远不会被自动切换。')}</span>
    </label>
  );
}

export function ProviderFields({ provider, cfg, onChange, caps, onCaps }: {
  provider: NativeProvider; cfg: ProviderCfg; onChange: (c: ProviderCfg) => void; caps?: CapRule[] | null; /** null = 当前文字不是有效的 JSON 数组，表单不应保存 */ onCaps?: (c: CapRule[] | null) => void;
}) {
  const set = (k: keyof ProviderCfg) => (e: React.ChangeEvent<HTMLInputElement>) => onChange({ ...cfg, [k]: e.target.value });
  const [capText, setCapText] = useState(JSON.stringify(caps ?? [], null, 1));
  const [capErr, setCapErr] = useState('');
  const [open, setOpen] = useState((caps?.length ?? 0) > 0);
  return (
    <div className="flex flex-col gap-3">
      {provider === 'vertex' && (
        <div className="grid grid-cols-2 gap-3 max-md:grid-cols-1">
          <label className={lbl}>{tr('项目 ID（服务账号 / 令牌必填；Express Key 不用）')}<input className={fieldCls} value={cfg.project ?? ''} onChange={set('project')} placeholder="my-gcp-project" /></label>
          <label className={lbl}>{tr('区域')}<input className={fieldCls} value={cfg.location ?? ''} onChange={set('location')} placeholder="global" /><span className={sub}>{tr('留空 = global。')}</span></label>
        </div>
      )}
      {provider === 'bedrock' && (
        <label className={lbl}>{tr('AWS 区域')}<input className={fieldCls} value={cfg.region ?? ''} onChange={set('region')} placeholder="us-east-1" required /><span className={sub}>{tr('Bedrock API Key 绑定区域；模型 ID 可以填推理配置文件 ID（如 global.anthropic.…）。')}</span><span className={sub}>{tr('目前通过 Converse 接口调用；尚不支持 InvokeModel / Anthropic 兼容路径。')}</span></label>
      )}
      {provider === 'azure' && (
        <>
          <ApiSelect value={cfg.api} onChange={v => onChange({ ...cfg, api: v })} azure />
          <label className={lbl}>{tr('API 版本（可选）')}<input className={fieldCls} value={cfg.apiVersion ?? ''} onChange={set('apiVersion')} placeholder="" /><span className={sub}>{tr('留空 = 使用 v1 路由（/openai/v1/…，不需要 api-version）。只有旧资源才需要填。')}</span></label>
          <label className={lbl}>{tr('部署名映射（可选，一行一个：上游模型名=部署名）')}
            <textarea className={areaCls} rows={3} defaultValue={depsToText(cfg.deployments)} onChange={e => onChange({ ...cfg, deployments: textToDeps(e.target.value) })} placeholder={'gpt-4o=my-4o-deployment'} />
            <span className={sub}>{tr('Azure 的 model 参数是“部署名”。没有映射时直接把路由里的上游模型名当部署名。')}</span></label>
        </>
      )}
      {provider === 'anthropic' && (
        <div className="grid grid-cols-2 gap-3 max-md:grid-cols-1">
          <label className={lbl}>{tr('anthropic-version（可选）')}<input className={fieldCls} value={cfg.anthropicVersion ?? ''} onChange={set('anthropicVersion')} placeholder="2023-06-01" /></label>
          <label className={lbl}>{tr('anthropic-beta（可选，逗号分隔）')}<input className={fieldCls} value={cfg.anthropicBeta ?? ''} onChange={set('anthropicBeta')} /></label>
        </div>
      )}
      {onCaps && (
        <div className="text-xs">
          <button type="button" className="underline text-[var(--lx-text-2)]" onClick={() => setOpen(!open)}>{open ? tr('收起模型能力覆盖') : tr('高级：模型能力覆盖（思考档位 / 采样参数）')}</button>
          {open && (
            <div className="mt-2 flex flex-col gap-1.5">
              <span className={sub}>{tr('内置能力表（随版本更新）写明了各模型接受的思考写法与采样参数；厂商改了规则、或你用的是自定义模型名时，在这里写覆盖规则（JSON 数组，优先于内置表）。模型不接受的参数会被省略，不会发出去；找不到规则的未知模型只发你明确设置的参数。')}</span>
              <textarea className={areaCls} rows={6} value={capText} spellCheck={false} onChange={e => {
                setCapText(e.target.value);
                try { const v = JSON.parse(e.target.value || '[]'); if (!Array.isArray(v)) throw new Error('x'); setCapErr(''); onCaps(v); } catch { setCapErr(tr('不是有效的 JSON 数组')); onCaps(null); }
              }} placeholder={'[{"match":"my-model","caps":{"thinking":"level","levels":{"low":"LOW","high":"HIGH"},"temperature":false}}]'} />
              {capErr && <span className="text-[var(--lx-danger)]">{capErr}</span>}
            </div>
          )}
        </div>
      )}
    </div>
  );
}
