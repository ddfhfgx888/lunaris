// 管理后台 → 品牌：站点名称、图标、主题色、页脚与隐藏默认标识；右侧实时预览。
import { tr } from '../i18n';
import { useState } from 'react';
import { Check, Image as ImageIcon, Trash2, Upload } from 'lucide-react';
import { api, apiUpload } from '../lib/api';
import { LunarisMark } from './AuthView';
import { CheckRow, errText, Field, FieldGrid, FormSection, Loaded, runAction, SaveBar, Section, TextInput, TextLink, useData, useDraft } from './AdminUi';
import { cx, IconButton } from './ui';

export type BrandConfig = {
  name: string; shortName?: string; tagline?: string; titleTemplate?: string; accent?: string; logoUrl?: string; logoDarkUrl?: string; faviconUrl?: string; appleTouchIconUrl?: string; siteUrl?: string;
  announcement?: string; copyright?: string; icp?: string; policeFiling?:string; operator?: string; jurisdiction?: string; contact?: string; processors?: string; retention?: string; termsText?: string; privacyText?: string; helpUrl?: string; supportUrl?: string; docsUrl?: string; communityUrl?: string; hidePoweredBy?: boolean;
};
type Full = Required<BrandConfig>;

const DEFAULT_NAME = 'Lunaris', DEFAULT_ACCENT = '#D97757';
const SWATCHES: [string, string][] = [['#D97757', tr('陶土')], ['#C95E38', tr('砖红')], ['#2F6F5E', tr('墨绿')], ['#2563EB', tr('蓝')], ['#1C1917', tr('黑')], ['#7C3AED', tr('紫')]];
const TEXT_KEYS = ['shortName', 'tagline', 'titleTemplate', 'accent', 'logoUrl', 'logoDarkUrl', 'faviconUrl', 'appleTouchIconUrl', 'siteUrl', 'announcement', 'copyright', 'icp', 'policeFiling', 'operator', 'jurisdiction', 'contact', 'processors', 'retention', 'termsText', 'privacyText', 'helpUrl', 'supportUrl', 'docsUrl', 'communityUrl'] as const;
const isHex = (v: string) => /^#[0-9a-fA-F]{6}$/.test(v.trim());
const fullOf = (b?: BrandConfig | null): Full => ({ ...(Object.fromEntries(TEXT_KEYS.map(k => [k, b?.[k] ?? ''])) as Omit<Full, 'name' | 'hidePoweredBy'>), name: b?.name ?? DEFAULT_NAME, hidePoweredBy: !!b?.hidePoweredBy });

function Asset({ label, help, kind, value, onChange, dark }: { label: string; help: string; kind: 'favicon' | 'logo' | 'logo_dark' | 'apple_touch_icon'; value: string; onChange: (url: string) => void; dark?: boolean }) {
  const [busy, setBusy] = useState(false);
  async function upload(file: File) {
    setBusy(true);
    await runAction(async () => { const fd = new FormData(); fd.append('kind', kind); fd.append('file', file); onChange((await apiUpload<{ url: string }>('/platform/brand/assets', fd)).url); }, tr('已上传，保存后生效'));
    setBusy(false);
  }
  return (
    <Field label={label} help={help}>
      <div className="flex items-center gap-2">
        <span className="w-9 h-9 shrink-0 rounded-lg border border-[var(--lx-border)] grid place-items-center overflow-hidden" style={{ background: dark ? '#191816' : '#FAF9F6' }}>{value ? <img src={value} alt="" className="w-7 h-7 object-contain" /> : <ImageIcon size={16} aria-hidden style={{ color: dark ? '#A8A29E' : '#78716C' }} />}</span>
        <TextInput value={value} onChange={e => onChange(e.target.value)} placeholder={tr('图片地址，或者上传')} />
        <label className="relative shrink-0 inline-flex items-center gap-1.5 h-9 px-3 rounded-lg border border-[var(--lx-border-strong)] text-[13px] cursor-pointer hover:bg-[var(--lx-hover)] transition-colors duration-150 focus-within:outline-2 focus-within:outline-offset-2 focus-within:outline-[var(--lx-accent)]"><Upload size={14} aria-hidden />{busy ? tr('上传中…') : tr('上传')}
          <input type="file" aria-label={tr('上传 {0}', label)} disabled={busy} accept=".png,.svg,.ico,.webp,.jpg,.jpeg,image/png,image/svg+xml,image/x-icon,image/webp,image/jpeg" className="absolute inset-0 opacity-0 cursor-pointer w-full" onChange={e => { const file = e.target.files?.[0]; e.target.value = ''; if (file) void upload(file); }} /></label>
        {value && <IconButton label={tr('清除 {0}', label)} onClick={() => onChange('')}><Trash2 size={15} /></IconButton>}
      </div>
    </Field>
  );
}

/** 预览固定用浅色 / 深色两块底色，和当前后台主题无关 */
function Preview({ f }: { f: Full }) {
  const name = f.name.trim() || DEFAULT_NAME, accent = isHex(f.accent) ? f.accent.trim() : DEFAULT_ACCENT;
  const title = (f.titleTemplate.trim() || '{brand}').replace(/\{brand\}/g, name).replace(/\{page\}/g, tr('对话'));
  const card = (dark: boolean) => {
    const logo = dark ? f.logoDarkUrl || f.logoUrl : f.logoUrl;
    return (
      <div className="rounded-xl p-4 flex flex-col gap-4" style={dark ? { background: '#191816', color: '#F5F4EF' } : { background: '#FAF9F6', color: '#1C1917', boxShadow: 'inset 0 0 0 1px #E5E0D6' }}>
        <div className="flex items-center gap-2.5 min-w-0">{logo ? <img src={logo} alt="" className="w-7 h-7 object-contain" /> : <LunarisMark className="w-7 h-7 shrink-0" />}<div className="min-w-0"><div className="lx-serif text-lg leading-tight truncate">{name}</div>{f.tagline.trim() && <div className="text-xs truncate" style={{ color: dark ? '#A8A29E' : '#57534E' }}>{f.tagline.trim()}</div>}</div></div>
        <span className="self-start inline-flex items-center px-3 h-7 rounded-lg text-xs font-medium text-white" style={{ background: accent }}>{tr('开始对话')}</span>
      </div>
    );
  };
  return (
    <div className="flex flex-col gap-3" aria-label={tr('预览')} role="group">
      <div className="inline-flex self-start items-center gap-2 px-3 h-9 rounded-lg border border-[var(--lx-border)] max-w-full">{f.faviconUrl ? <img src={f.faviconUrl} alt="" className="w-4 h-4 object-contain shrink-0" /> : <LunarisMark className="w-4 h-4 shrink-0" />}<span className="text-xs truncate">{title}</span></div>
      {card(false)}{card(true)}
      <div className="text-xs text-[var(--lx-text-2)] break-words">{f.copyright.trim() || `© ${new Date().getFullYear()} ${name}`}{f.icp.trim() && <span className="block">{f.icp.trim()}</span>}</div>
    </div>
  );
}

export function AdminBrand({ onBrandUpdated }: { onBrandUpdated?: (b: BrandConfig) => void }) {
  const state = useData<{ brand?: BrandConfig }>('/platform/settings');
  const d = useDraft<Full>(state.data ? fullOf(state.data.brand) : null);
  const [saving, setSaving] = useState(false);
  const [err, setErr] = useState('');
  async function save() {
    if (!d.v) return;
    if (d.v.accent.trim() && !isHex(d.v.accent)) { setErr(tr('主题色要写成 # 加 6 位，例如 #D97757')); return; }
    setSaving(true); setErr('');
    const body: BrandConfig = { ...(state.data?.brand ?? {}), ...Object.fromEntries(TEXT_KEYS.map(k => [k, d.v![k].trim()])), name: d.v.name.trim() || DEFAULT_NAME, hidePoweredBy: d.v.hidePoweredBy };
    try { await api('/platform/settings/brand', 'PUT', body); d.commit(); onBrandUpdated?.(body); state.reload(); } catch (e) { setErr(errText(e, tr('保存失败'))); } finally { setSaving(false); }
  }
  return (
    <Loaded state={state} lines={10}>{() => {
      const f = d.v; if (!f) return null;
      const text = (k: (typeof TEXT_KEYS)[number]) => ({ value: f[k], onChange: (e: React.ChangeEvent<HTMLInputElement>) => d.set({ [k]: e.target.value }) });
      return <>
        <div className="grid xl:grid-cols-[minmax(0,1fr)_300px] gap-5 items-start">
          <Section>
            <FormSection title={tr('名称')}>
              <FieldGrid>
                <Field label={tr('站点名称')} required><TextInput value={f.name} onChange={e => d.set({ name: e.target.value })} maxLength={60} placeholder={DEFAULT_NAME} /></Field>
                <Field label={tr('短名称')} help={tr('手机等窄的地方用。')} optional><TextInput {...text('shortName')} maxLength={24} /></Field>
              </FieldGrid>
              <Field label={tr('一句话介绍')} help={tr('显示在登录页和官网。')} optional><TextInput {...text('tagline')} maxLength={120} /></Field>
              <Field label={tr('浏览器标题')} help={tr('{brand} 会换成站点名称，{page} 会换成页面名。')} optional><TextInput {...text('titleTemplate')} maxLength={80} placeholder="{brand}" /></Field>
              <Field label={tr('站点地址')} help={tr('用户打开本站的网址。支付回调和邮件里的链接会用到它。')}><TextInput type="url" {...text('siteUrl')} placeholder="https://ai.example.com" /></Field>
              <Field label={tr('顶部提示')} help={tr('一行短文字，不填就不显示。要写更多内容请用“公告”。')} optional><TextInput {...text('announcement')} /></Field>
            </FormSection>
            <FormSection title={tr('主题色')} description={tr('用在主要按钮、选中状态和输入框边缘。')}>
              <div className="flex flex-wrap items-center gap-2" role="group" aria-label={tr('主题色')}>
                {SWATCHES.map(([hex, name]) => { const on = (f.accent || DEFAULT_ACCENT).toLowerCase() === hex.toLowerCase(); return <button key={hex} type="button" aria-label={name} title={name} aria-pressed={on} onClick={() => d.set({ accent: hex })} className={cx('w-8 h-8 rounded-full grid place-items-center text-white transition-transform duration-150 active:scale-95', on && 'ring-2 ring-offset-2 ring-[var(--lx-text)] ring-offset-[var(--lx-surface)]')} style={{ background: hex }}>{on && <Check size={15} aria-hidden />}</button>; })}
                <input type="color" aria-label={tr('自己选颜色')} value={isHex(f.accent) ? f.accent.trim() : DEFAULT_ACCENT} onChange={e => d.set({ accent: e.target.value.toUpperCase() })} className="ml-2 w-9 h-9 rounded-lg cursor-pointer border border-[var(--lx-border)] bg-transparent p-1" />
                <TextInput aria-label={tr('颜色代码')} className="!w-28 font-mono" {...text('accent')} placeholder={DEFAULT_ACCENT} />
              </div>
            </FormSection>
            <FormSection title={tr('图标')} description={<>{tr('PNG、SVG、ICO、WebP 或 JPG，不超过 2 MB。')} <TextLink onClick={() => d.set({ logoUrl: '', logoDarkUrl: '', faviconUrl: '', appleTouchIconUrl: '' })}>{tr('全部换回默认')}</TextLink></>}>
              <Asset label={tr('Logo')} help={tr('用在侧边栏、登录页和官网，背景最好透明。')} kind="logo" value={f.logoUrl} onChange={logoUrl => d.set({ logoUrl })} />
              <Asset label={tr('深色模式的 Logo')} help={tr('不填就用上面的。')} kind="logo_dark" dark value={f.logoDarkUrl} onChange={logoDarkUrl => d.set({ logoDarkUrl })} />
              <Asset label={tr('浏览器标签图标')} help={tr('SVG，或 64×64 的 PNG、ICO。')} kind="favicon" value={f.faviconUrl} onChange={faviconUrl => d.set({ faviconUrl })} />
              <Asset label={tr('手机桌面图标')} help={tr('180×180 的 PNG，用户把网站添加到主屏幕时显示。')} kind="apple_touch_icon" value={f.appleTouchIconUrl} onChange={appleTouchIconUrl => d.set({ appleTouchIconUrl })} />
            </FormSection>
            <FormSection title={tr('页脚和链接')}>
              <FieldGrid>
                <Field label={tr('版权文字')} help={tr('不填就自动写年份和站点名称。')} optional><TextInput {...text('copyright')} /></Field>
                <Field label={tr('备案号')} help={tr('显示在官网页脚。')} optional><TextInput {...text('icp')} /></Field>
                <Field label={tr('公安联网备案号')} optional><TextInput {...text('policeFiling')} /></Field>
                <Field label={tr('运营主体')} optional><TextInput {...text('operator')} /></Field>
                <Field label={tr('适用地区')} optional><TextInput {...text('jurisdiction')} /></Field>
                <Field label={tr('联系邮箱')} optional><TextInput {...text('contact')} /></Field>
                <Field label={tr('第三方服务与用途')} optional><TextInput {...text('processors')} /></Field>
                <Field label={tr('数据保留与删除规则')} optional><TextInput {...text('retention')} /></Field>
                <Field label={tr('用户协议全文')} optional><textarea className="w-full p-3 bg-transparent border rounded-lg" rows={7} placeholder={tr('留空使用模板，支持 {operator} {jurisdiction} {contact} {processors} {retention}')} value={f.termsText} onChange={e=>d.set({termsText:e.target.value})} /></Field>
                <Field label={tr('隐私政策全文')} optional><textarea className="w-full p-3 bg-transparent border rounded-lg" rows={7} placeholder={tr('留空使用模板，支持 {operator} {jurisdiction} {contact} {processors} {retention}')} value={f.privacyText} onChange={e=>d.set({privacyText:e.target.value})} /></Field>
                <Field label={tr('独立帮助中心 URL')} optional><TextInput {...text('helpUrl')} /></Field>
                <Field label={tr('帮助中心链接')} optional><TextInput type="url" {...text('supportUrl')} placeholder="https://…" /></Field>
                <Field label={tr('文档链接')} optional><TextInput type="url" {...text('docsUrl')} placeholder="https://…" /></Field>
              </FieldGrid>
              <CheckRow label={tr('不显示 Lunaris 标识')} help={tr('登录页、应用和官网只显示你的名称和版权。')} checked={f.hidePoweredBy} onChange={hidePoweredBy => d.set({ hidePoweredBy })} />
            </FormSection>
          </Section>
          <div className="xl:sticky xl:top-4 max-xl:order-first"><Section title={tr('预览')}><Preview f={f} /></Section></div>
        </div>
        <SaveBar dirty={d.dirty} saving={saving} error={err} onSave={() => void save()} onReset={() => { d.reset(); setErr(''); }} />
      </>;
    }}</Loaded>
  );
}
