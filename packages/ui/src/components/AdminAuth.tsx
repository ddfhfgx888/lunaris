// 管理后台 → 设置：邮件（SMTP）、Google 登录、Cloudflare Turnstile。
// 密钥输入框只写不读：留空 = 不修改，保存后只显示“已配置”。
import { tr } from '../i18n';
import { useState } from 'react';
import { api } from '../lib/api';
import { Banner, CheckRow, Copyable, errText, Field, FieldGrid, Loaded, NumberInput, runAction, SaveRow, Section, Select, StatusBadge, TextInput, useData, useDraft } from './AdminUi';
import { Button } from './Button';

type AuthSettings = {
  email: { enabled: boolean; host: string; port: number; encryption: string; username: string; passwordSet: boolean; fromName: string; fromAddress: string; replyTo: string; requireEmailVerification: boolean; webUrl: string; ready: boolean };
  social?: Record<string, AuthSettings['google']>;
  google: { enabled: boolean; clientId: string; clientSecretSet: boolean; allowedDomains: string[]; redirectUri: string; defaultRedirectUri: string };
  turnstile: { provider?: string; enabled: boolean; siteKey: string; secretKeySet: boolean; failOpen: boolean };
};
type P<K extends keyof AuthSettings> = { init: AuthSettings[K]; onSaved: () => void };

/** which：signin = Google 登录 + 人机验证；email = 邮件 */
export function AuthSettingsCards({ which }: { which?: 'signin' | 'email' }) {
  const state = useData<AuthSettings>('/platform/auth-settings');
  if (!state.data) return <Section><Loaded state={state}>{() => null}</Loaded></Section>;
  const d = state.data;
  return (
    <>
      {which !== 'signin' && <EmailCard init={d.email} onSaved={state.reload} />}
      {which !== 'email' && <><GoogleCard init={d.google} onSaved={state.reload} />{Object.entries(d.social ?? {}).map(([name,init]) => <GoogleCard key={name} name={name} init={init} onSaved={state.reload} />)}<TurnstileCard init={d.turnstile} onSaved={state.reload} /></>}
    </>
  );
}

const State = ({ on, text }: { on: boolean; text?: string }) => <StatusBadge tone={on ? 'success' : 'neutral'}>{text ?? (on ? tr('已启用') : tr('未启用'))}</StatusBadge>;
const secretHint = (set: boolean) => (set ? tr('已配置，留空表示不修改') : tr('未配置'));
const PORT: Record<string, string> = { starttls: '587', ssl: '465', none: '25' };

/** 保存一个分区：成功后重新读取，让草稿对齐服务端的值 */
function useSave(path: string, onSaved: () => void) {
  const [saving, setSaving] = useState(false);
  const [err, setErr] = useState('');
  const save = async (body: object, after?: () => void) => {
    setSaving(true); setErr('');
    let failed = '';
    await runAction(async () => { try { await api(path, 'PUT', body); } catch (e) { failed = errText(e, tr('保存失败')); throw e; } }, tr('已保存'));
    if (failed) setErr(failed); else { after?.(); onSaved(); }
    setSaving(false);
  };
  return { saving, err, save };
}

function EmailCard({ init, onSaved }: P<'email'>) {
  const d = useDraft({ ...init, port: String(init.port), password: '' });
  const { saving, err, save } = useSave('/platform/auth-settings/email', onSaved);
  const [to, setTo] = useState('');
  const [testing, setTesting] = useState(false);
  const [result, setResult] = useState<{ ok: boolean; text: string } | null>(null);
  const f = d.v!;
  const test = async () => {
    setTesting(true); setResult(null);
    try { const r = await api<{ to: string }>('/platform/auth-settings/email/test', 'POST', to ? { to } : {}); setResult({ ok: true, text: tr('已发送到 {0}，请查收，也看一下垃圾邮件。', r.to) }); }
    catch (e) { setResult({ ok: false, text: errText(e) }); } finally { setTesting(false); }
  };
  return (
    <>
      <Section title={tr('发信服务器')} description={tr('用于邮箱验证码登录、注册验证和找回密码。')} actions={<State on={init.ready} text={init.ready ? tr('可用') : undefined} />}>
        <form className="flex flex-col gap-4 max-w-3xl" onSubmit={e => { e.preventDefault(); const { password, ...rest } = f; void save({ ...rest, port: Number(f.port) || 0, ...(password ? { password } : {}) }); }}>
          <CheckRow label={tr('启用邮件服务')} help={tr('建议先保存并发送测试邮件，确认能收到再启用。')} checked={f.enabled} onChange={enabled => d.set({ enabled })} />
          <FieldGrid cols={3}>
            <Field label={tr('SMTP 主机')} required={f.enabled} help={tr('必须是公网地址。')}><TextInput required={f.enabled} value={f.host} onChange={e => d.set({ host: e.target.value })} placeholder="smtp.example.com" /></Field>
            <Field label={tr('加密方式')}><Select value={f.encryption} onChange={e => d.set({ encryption: e.target.value, port: PORT[e.target.value] })} options={[['starttls', 'STARTTLS'], ['ssl', 'SSL/TLS'], ['none', tr('不加密')]]} /></Field>
            <Field label={tr('端口')}><NumberInput min={1} max={65535} value={f.port} onChange={e => d.set({ port: e.target.value })} /></Field>
          </FieldGrid>
          <FieldGrid>
            <Field label={tr('用户名')} optional><TextInput value={f.username} onChange={e => d.set({ username: e.target.value })} autoComplete="off" /></Field>
            <Field label={tr('密码或授权码')}><TextInput type="password" value={f.password} onChange={e => d.set({ password: e.target.value })} autoComplete="new-password" placeholder={secretHint(init.passwordSet)} /></Field>
            <Field label={tr('发件人名称')}><TextInput value={f.fromName} onChange={e => d.set({ fromName: e.target.value })} /></Field>
            <Field label={tr('发件人地址')} required={f.enabled || !!f.host}><TextInput type="email" required={f.enabled || !!f.host} value={f.fromAddress} onChange={e => d.set({ fromAddress: e.target.value })} placeholder="noreply@example.com" /></Field>
            <Field label={tr('回复地址')} optional><TextInput type="email" value={f.replyTo} onChange={e => d.set({ replyTo: e.target.value })} /></Field>
            <Field label={tr('网页应用地址')} optional help={tr('填写后，找回密码邮件会附上打开重置页面的链接。')}><TextInput value={f.webUrl} onChange={e => d.set({ webUrl: e.target.value })} placeholder="https://example.com/app/" /></Field>
          </FieldGrid>
          <CheckRow label={tr('注册时必须验证邮箱')} help={tr('邮件服务没有启用时不会要求。')} checked={f.requireEmailVerification} onChange={requireEmailVerification => d.set({ requireEmailVerification })} />
          {err && <Banner tone="danger">{err}</Banner>}
          <SaveRow dirty={d.dirty} saving={saving} onReset={d.reset} />
        </form>
      </Section>
      <Section title={tr('发送测试邮件')} description={d.dirty ? tr('测试使用已保存的设置，请先保存上面的修改。') : tr('使用上面已保存的设置发送。')}>
        <form className="flex flex-wrap items-end gap-2 max-w-xl" onSubmit={e => { e.preventDefault(); void test(); }}>
          <Field label={tr('收件地址')} optional className="flex-1 min-w-[220px]"><TextInput type="email" value={to} onChange={e => setTo(e.target.value)} placeholder={tr('留空发给自己')} /></Field>
          <Button size="sm" className="!h-9" type="submit" disabled={testing || !init.host || d.dirty}>{testing ? tr('正在发送…') : tr('发送')}</Button>
        </form>
        {result && <div className="mt-3"><Banner tone={result.ok ? 'success' : 'danger'}>{result.text}</Banner></div>}
      </Section>
    </>
  );
}

function GoogleCard({ init, onSaved, name = 'google' }: P<'google'> & { name?: string }) {
  const d = useDraft({ enabled: init.enabled, clientId: init.clientId, domains: init.allowedDomains.join(', '), redirectUri: init.redirectUri, secret: '' });
  const { saving, err, save } = useSave('/platform/auth-settings/' + name, onSaved);
  const f = d.v!;
  return (
    <Section title={({google:'Google',github:'GitHub',wechat:tr('微信'),qq:'QQ'} as Record<string,string>)[name]} description={name === 'google' ? tr('在 Google Cloud 控制台创建“OAuth 客户端 ID（Web 应用）”，并登记下面的回调地址。') : name === 'github' ? tr('OAuth App · 使用已验证的主邮箱') : tr('请先在网页账户设置绑定，再用此方式登录')} actions={<State on={init.enabled && init.clientSecretSet && !!init.clientId} />}>
      <form className="flex flex-col gap-4 max-w-3xl" onSubmit={e => { e.preventDefault(); void save({ enabled: f.enabled, clientId: f.clientId, redirectUri: f.redirectUri, allowedDomains: f.domains.split(/[,\s，]+/).filter(Boolean), ...(f.secret ? { clientSecret: f.secret } : {}) }, () => d.set({ secret: '' })); }}>
        <CheckRow label={tr('允许使用此方式登录')} checked={f.enabled} onChange={enabled => d.set({ enabled })} />
        <FieldGrid>
          <Field label={tr('客户端 ID')}><TextInput value={f.clientId} onChange={e => d.set({ clientId: e.target.value })} placeholder="Client ID / App ID" autoComplete="off" /></Field>
          <Field label={tr('客户端密钥')}><TextInput type="password" value={f.secret} onChange={e => d.set({ secret: e.target.value })} autoComplete="new-password" placeholder={secretHint(init.clientSecretSet)} /></Field>
          {(name === 'google' || name === 'github') && <Field label={tr('允许的邮箱域名')} optional help={tr('多个用逗号分隔，留空表示不限。')}><TextInput value={f.domains} onChange={e => d.set({ domains: e.target.value })} placeholder="example.com" /></Field>}
          <Field label={tr('自定义回调地址')} optional help={tr('留空自动生成。')}><TextInput value={f.redirectUri} onChange={e => d.set({ redirectUri: e.target.value })} placeholder={init.defaultRedirectUri} /></Field>
        </FieldGrid>
        <div className="text-[13px]"><span className="text-[var(--lx-text-2)]">{tr('登记到提供商的回调地址')}</span><div><Copyable text={f.redirectUri || init.defaultRedirectUri} /></div></div>
        {err && <Banner tone="danger">{err}</Banner>}
        <SaveRow dirty={d.dirty} saving={saving} onReset={d.reset} />
      </form>
    </Section>
  );
}

function TurnstileCard({ init, onSaved }: P<'turnstile'>) {
  const d = useDraft({ provider:init.provider || 'turnstile', enabled: init.enabled, siteKey: init.siteKey, failOpen: init.failOpen, secret: '' });
  const { saving, err, save } = useSave('/platform/auth-settings/turnstile', onSaved);
  const f = d.v!;
  const siteKeyHelp = f.provider === 'aliyun'
    ? tr('阿里云格式：Prefix:SceneId（在阿里云验证码 2.0 控制台获取身份标与场景 ID）。')
    : f.provider === 'tencent'
      ? tr('腾讯云格式：CaptchaAppId（天御验证码控制台中的数字应用 ID）。')
      : tr('公开的 Site Key，在对应验证服务控制台取得。');
  const secretKeyHelp = f.provider === 'aliyun'
    ? tr('阿里云格式：AccessKeyId:AccessKeySecret，加密保存。')
    : f.provider === 'tencent'
      ? tr('腾讯云格式：SecretId:SecretKey:AppSecretKey，加密保存。')
      : tr('Secret Key，加密保存。');
  return (
    <Section title={tr('人机验证')} description={tr('启用后，登录、注册、发送验证码和找回密码都要先通过验证。支持国内外主流验证服务。')} actions={<State on={init.enabled && init.secretKeySet && !!init.siteKey} />}>
      <form className="flex flex-col gap-4 max-w-3xl" onSubmit={e => { e.preventDefault(); void save({ provider:f.provider, enabled: f.enabled, siteKey: f.siteKey, failOpen: f.failOpen, ...(f.secret ? { secretKey: f.secret } : {}) }, () => d.set({ secret: '' })); }}>
        <Field label={tr('验证服务')}><Select value={f.provider} onChange={e=>d.set({provider:e.target.value,secret:'',siteKey:''})} options={[
          ['turnstile', 'Cloudflare Turnstile'],
          ['aliyun', tr('阿里云验证码 2.0')],
          ['tencent', tr('腾讯云天御验证码 TCaptcha')],
          ['recaptcha', 'Google reCAPTCHA v2'],
          ['hcaptcha', 'hCaptcha'],
          ['smartcaptcha', 'Yandex SmartCaptcha'],
        ]} /></Field>
        <CheckRow label={tr('启用人机验证')} checked={f.enabled} onChange={enabled => d.set({ enabled })} />
        <FieldGrid>
          <Field label={tr('站点密钥')} help={siteKeyHelp}><TextInput value={f.siteKey} onChange={e => d.set({ siteKey: e.target.value })} autoComplete="off" /></Field>
          <Field label={tr('私钥')} help={secretKeyHelp}><TextInput type="password" value={f.secret} onChange={e => d.set({ secret: e.target.value })} autoComplete="new-password" placeholder={secretHint(init.secretKeySet && (init.provider || 'turnstile')===f.provider)} /></Field>
        </FieldGrid>
        <CheckRow label={tr('验证服务无法访问时仍允许登录')} help={tr('更方便，但那段时间没有防护。不勾选时会拒绝登录和注册。')} checked={f.failOpen} onChange={failOpen => d.set({ failOpen })} />
        {err && <Banner tone="danger">{err}</Banner>}
        <SaveRow dirty={d.dirty} saving={saving} onReset={d.reset} />
      </form>
    </Section>
  );
}
