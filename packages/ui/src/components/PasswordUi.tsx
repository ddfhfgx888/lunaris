// 修改密码相关界面：设置里的“安全”面板、管理员重置后的强制改密页、管理端“重置密码”弹窗。
import { tr } from '../i18n';
import { copyText } from '../lib/copy';
import { useEffect, useState } from 'react';
import { api, ApiError, setTokens } from '../lib/api';
import { qrSvg } from '../lib/qrcode';
import { ShieldCheck } from 'lucide-react';
import { Button } from './Button';
import { Brand } from './AuthView';
import { Modal, cx, fieldCls, fieldStyle } from './ui';
import { LoginMethods, useIdentities } from './AccountSecurity';

const errText = (e: unknown) => (e instanceof ApiError ? e.message : tr('网络错误，请稍后再试'));

type Changed = { accessToken: string; refreshToken: string };

function PwInput({ label, value, onChange, show, auto }: { label: string; value: string; onChange: (v: string) => void; show: boolean; auto: string }) {
  return (
    <label className="flex flex-col gap-1.5 text-[15px]">{label}
      <input className={fieldCls} style={{ ...fieldStyle, height: 38 }} type={show ? 'text' : 'password'} autoComplete={auto}
        value={value} onChange={e => onChange(e.target.value)} required />
    </label>
  );
}

/** 旧密码 / 新密码 / 确认新密码。成功后用返回的新令牌更新本地登录状态。 */
/** noPassword：账号还没有密码（验证码 / Google 注册），不显示旧密码，直接设置 */
export function ChangePasswordForm({ onDone, forced = false, noPassword = false }: { onDone?: () => void; forced?: boolean; noPassword?: boolean }) {
  const [oldPw, setOld] = useState('');
  const [pw, setPw] = useState('');
  const [pw2, setPw2] = useState('');
  const [show, setShow] = useState(false);
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null);
  const [busy, setBusy] = useState(false);

  async function submit(e: React.FormEvent) {
    e.preventDefault(); setMsg(null);
    if (pw.length < 8) return setMsg({ ok: false, text: tr('新密码至少 8 位') });
    if (pw !== pw2) return setMsg({ ok: false, text: tr('两次输入的新密码不一致') });
    if (!noPassword && pw === oldPw) return setMsg({ ok: false, text: tr('新密码不能与旧密码相同') });
    setBusy(true);
    try {
      const t = await api<Changed>('/me/password', 'POST', noPassword ? { newPassword: pw } : { oldPassword: oldPw, newPassword: pw });
      setTokens({ accessToken: t.accessToken, refreshToken: t.refreshToken });
      setOld(''); setPw(''); setPw2('');
      setMsg({ ok: true, text: noPassword ? tr('密码已设置，其他设备已退出登录') : tr('密码已修改，其他设备已退出登录') });
      onDone?.();
    } catch (x) {
      setMsg({ ok: false, text: x instanceof ApiError && x.status === 429 ? tr('尝试次数过多，请一分钟后再试') : errText(x) });
    } finally { setBusy(false); }
  }

  return (
    <form onSubmit={submit} className="flex flex-col gap-3 max-w-sm">
      {!noPassword && <PwInput label={forced ? tr('临时密码') : tr('旧密码')} value={oldPw} onChange={setOld} show={show} auto="current-password" />}
      <PwInput label={tr('新密码（至少 8 位）')} value={pw} onChange={setPw} show={show} auto="new-password" />
      <PwInput label={tr('确认新密码')} value={pw2} onChange={setPw2} show={show} auto="new-password" />
      <label className="inline-flex items-center gap-1.5 text-[13px] text-[var(--lx-text-2)]">
        <input type="checkbox" checked={show} onChange={e => setShow(e.target.checked)} />{tr('显示密码')}</label>
      {msg && <div role="alert" className={cx('text-sm', msg.ok ? 'text-[var(--lx-text-2)]' : 'text-[var(--lx-danger)]')}>{msg.text}</div>}
      <div><Button variant="primary" type="submit" disabled={busy || (!noPassword && !oldPw) || !pw || !pw2}>{noPassword ? tr('设置密码') : tr('修改密码')}</Button></div>
    </form>
  );
}

type TwoFAStatus = { enabled: boolean; backupCodesRemaining: number };
type TwoFASetup = { secret: string; issuer: string; uri: string };

/** 两步验证（TOTP 2FA）：绑定身份验证器 + 一次性备用恢复码 */
function TwoFactorSection() {
  const [status, setStatus] = useState<TwoFAStatus | null>(null);
  const [setup, setSetup] = useState<TwoFASetup | null>(null);
  const [code, setCode] = useState('');
  const [backupCodes, setBackupCodes] = useState<string[] | null>(null);
  const [disabling, setDisabling] = useState(false);
  const [disablePw, setDisablePw] = useState('');
  const [disableCode, setDisableCode] = useState('');
  const [busy, setBusy] = useState(false);
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null);
  const [copied, setCopied] = useState('');

  async function loadStatus() {
    try { setStatus(await api<TwoFAStatus>('/me/2fa')); } catch { /* 忽略 */ }
  }
  useEffect(() => { void loadStatus(); }, []);

  async function startSetup() {
    setBusy(true); setMsg(null); setBackupCodes(null);
    try {
      setSetup(await api<TwoFASetup>('/me/2fa/setup', 'POST', {}));
      setCode('');
    } catch (e) { setMsg({ ok: false, text: errText(e) }); }
    finally { setBusy(false); }
  }

  async function confirmEnable(e: React.FormEvent) {
    e.preventDefault();
    if (!code.trim()) return;
    setBusy(true); setMsg(null);
    try {
      const r = await api<{ enabled: boolean; backupCodes: string[]; backupCodesRemaining: number }>('/me/2fa/enable', 'POST', { code: code.trim() });
      setStatus({ enabled: r.enabled, backupCodesRemaining: r.backupCodesRemaining });
      setBackupCodes(r.backupCodes);
      setSetup(null); setCode('');
      setMsg({ ok: true, text: tr('两步验证已开启，请立即妥善保存下方一次性恢复码。') });
    } catch (x) { setMsg({ ok: false, text: errText(x) }); }
    finally { setBusy(false); }
  }

  async function confirmDisable(e: React.FormEvent) {
    e.preventDefault();
    setBusy(true); setMsg(null);
    try {
      const r = await api<TwoFAStatus>('/me/2fa/disable', 'POST', { password: disablePw, code: disableCode.trim() });
      setStatus(r); setDisabling(false); setDisablePw(''); setDisableCode(''); setBackupCodes(null);
      setMsg({ ok: true, text: tr('两步验证已关闭。') });
    } catch (x) { setMsg({ ok: false, text: errText(x) }); }
    finally { setBusy(false); }
  }

  async function copy(label: string, text: string) {
    if (await copyText(text)) { setCopied(label); setTimeout(() => setCopied(''), 2000); }
  }

  const fmtSecret = (s: string) => s.replace(/(.{4})/g, '$1 ').trim();

  return (
    <div className="mt-7 pt-6 border-t border-[var(--lx-border)] max-w-xl">
      <div className="flex items-center justify-between gap-3 mb-1">
        <div className="flex items-center gap-2">
          <ShieldCheck size={17} className="text-[var(--lx-accent)]" />
          <h3 className="text-[16px] font-semibold">{tr('两步验证（2FA）')}</h3>
        </div>
        {status && (
          <span className={cx('px-2 py-0.5 rounded-full text-[12px] font-medium', status.enabled ? 'bg-emerald-500/15 text-emerald-600 dark:text-emerald-400' : 'bg-[var(--lx-hover)] text-[var(--lx-text-2)]')}>
            {status.enabled ? tr('已开启') : tr('未开启')}
          </span>
        )}
      </div>
      <p className="text-[13px] text-[var(--lx-text-2)] mb-3">
        {tr('开启后，密码登录时需要输入身份验证器（Google Authenticator、Microsoft Authenticator、1Password 等）生成的 6 位动态验证码，并自动提升账号信任分。')}
      </p>

      {msg && <div role="alert" className={cx('text-[13px] mb-3', msg.ok ? 'text-emerald-600 dark:text-emerald-400' : 'text-[var(--lx-danger)]')}>{msg.text}</div>}

      {backupCodes && backupCodes.length > 0 && (
        <div className="mb-4 rounded-xl border border-[var(--lx-border)] bg-[var(--lx-hover)]/60 p-3.5">
          <div className="flex items-center justify-between gap-2 mb-2">
            <span className="text-[13px] font-medium">{tr('一次性备用恢复码（仅显示这一次）')}</span>
            <Button size="sm" onClick={() => void copy('backup', backupCodes.join('\n'))}>
              {copied === 'backup' ? tr('已复制') : tr('复制全部')}
            </Button>
          </div>
          <div className="grid grid-cols-2 sm:grid-cols-4 gap-1.5 font-mono text-[13px]">
            {backupCodes.map(c => <code key={c} className="rounded bg-[var(--lx-surface)] border border-[var(--lx-border)] px-2 py-1 text-center select-all">{c}</code>)}
          </div>
        </div>
      )}

      {!status ? null : status.enabled ? (
        <div className="flex flex-col gap-3">
          <div className="text-[13px] text-[var(--lx-text-2)]">
            {tr('当前剩余 {0} 个一次性备用恢复码。', status.backupCodesRemaining)}
          </div>
          {!disabling ? (
            <div><Button onClick={() => { setDisabling(true); setMsg(null); }}>{tr('关闭两步验证')}</Button></div>
          ) : (
            <form onSubmit={confirmDisable} className="flex flex-col gap-2.5 max-w-sm rounded-xl border border-[var(--lx-border)] p-3.5">
              <div className="text-[13px] font-medium">{tr('输入 6 位动态验证码、恢复码或当前登录密码以关闭')}</div>
              <input className={fieldCls} style={{ ...fieldStyle, height: 38 }} placeholder={tr('6 位动态验证码或恢复码（选填）')} value={disableCode} onChange={e => setDisableCode(e.target.value)} />
              <input className={fieldCls} style={{ ...fieldStyle, height: 38 }} type="password" placeholder={tr('或输入当前登录密码（选填）')} value={disablePw} onChange={e => setDisablePw(e.target.value)} />
              <div className="flex gap-2">
                <Button variant="danger" type="submit" disabled={busy || (!disableCode.trim() && !disablePw)}>{tr('确认关闭')}</Button>
                <Button type="button" onClick={() => { setDisabling(false); setDisablePw(''); setDisableCode(''); }}>{tr('取消')}</Button>
              </div>
            </form>
          )}
        </div>
      ) : !setup ? (
        <div><Button variant="primary" onClick={() => void startSetup()} disabled={busy}>{tr('开启两步验证')}</Button></div>
      ) : (
        <form onSubmit={confirmEnable} className="flex flex-col gap-3 rounded-xl border border-[var(--lx-border)] p-4 bg-[var(--lx-surface)]">
          <div className="text-[13.5px] font-medium">{tr('第 1 步：在身份验证器中添加账号')}</div>
          <p className="text-[12.5px] text-[var(--lx-text-2)]">{tr('使用身份验证器扫描下方二维码，或手动填入设置密钥（基于时间 TOTP，30 秒刷新）：')}</p>
          {setup.uri && (
            <div className="inline-flex p-2.5 bg-white rounded-xl border border-[var(--lx-border)] w-fit" aria-label={tr('两步验证二维码')}
              dangerouslySetInnerHTML={{ __html: qrSvg(setup.uri, 168) }} />
          )}
          <div className="flex items-center gap-2 flex-wrap">
            <code className="px-2.5 py-1.5 rounded-lg bg-[var(--lx-hover)] border border-[var(--lx-border)] font-mono text-[13.5px] tracking-wider select-all">{fmtSecret(setup.secret)}</code>
            <Button size="sm" type="button" onClick={() => void copy('secret', setup.secret)}>{copied === 'secret' ? tr('已复制') : tr('复制密钥')}</Button>
            {setup.uri?.startsWith('otpauth://') && (
              <a href={setup.uri} className="text-[12.5px] text-[var(--lx-accent)] underline underline-offset-2">{tr('在本地验证器中打开')}</a>
            )}
          </div>
          <div className="text-[13.5px] font-medium mt-1">{tr('第 2 步：输入 6 位动态验证码完成验证')}</div>
          <div className="flex gap-2 max-w-xs">
            <input className={fieldCls} style={{ ...fieldStyle, height: 38 }} inputMode="numeric" maxLength={6} placeholder={tr('6 位数字验证码')} value={code} onChange={e => setCode(e.target.value.replace(/\D/g, ''))} required />
            <Button variant="primary" type="submit" disabled={busy || code.length < 6}>{tr('验证并开启')}</Button>
          </div>
          <div><Button size="sm" type="button" onClick={() => { setSetup(null); setCode(''); }}>{tr('取消')}</Button></div>
        </form>
      )}
    </div>
  );
}

/** 设置里“账号”页底部的安全区块 */
export function SecurityPanel() {
  const { data, reload } = useIdentities();
  const noPw = data?.hasPassword === false;
  return (
    <div>
      <LoginMethods data={data} reload={reload} />
      <TwoFactorSection />
      <h3 className="text-[16px] font-semibold mt-7 mb-1">{noPw ? tr('设置密码') : tr('修改密码')}</h3>
      <p className="text-[13px] text-[var(--lx-text-2)] mb-3">{noPw ? tr('设置后可以用邮箱和密码登录；') : tr('修改后，')}{tr('你在其他设备上的登录会全部退出。')}</p>
      <ChangePasswordForm key={noPw ? 'set' : 'change'} noPassword={noPw} onDone={reload} />
    </div>
  );
}

/** 管理员重置后用临时密码登录：必须先设置新密码才能继续 */
export function ForcedPasswordView({ brand, logoUrl, email, onDone, onLogout }: {
  brand: string; logoUrl?: string | null; email: string; onDone: () => void; onLogout: () => void;
}) {
  return (
    <div className="min-h-full grid place-items-center p-6 bg-[var(--lx-bg)]">
      <div className="w-full max-w-sm flex flex-col gap-4">
        <div className="flex justify-center mb-2"><Brand name={brand} logoUrl={logoUrl} /></div>
        <h1 className="lx-serif text-3xl text-center">{tr('请设置新密码')}</h1>
        <p className="text-sm text-[var(--lx-text-2)] text-center -mt-2">{email}{tr(' 的密码刚被管理员重置，请先设置自己的新密码再继续使用。')}</p>
        <ChangePasswordForm forced onDone={onDone} />
        <button type="button" className="text-sm text-[var(--lx-text-2)] hover:text-[var(--lx-text)] underline underline-offset-4" onClick={onLogout}>{tr('退出登录')}</button>
      </div>
    </div>
  );
}

/** 管理端：确认后重置，并把一次性临时密码展示在弹窗里（关闭后不再可见） */
export function ResetPasswordDialog({ user, onClose }: { user: { id: string; email: string }; onClose: () => void }) {
  const [pw, setPw] = useState<string | null>(null);
  const [custom, setCustom] = useState('');
  const [err, setErr] = useState('');
  const [busy, setBusy] = useState(false);
  const [copied, setCopied] = useState(false);

  async function run() {
    setBusy(true); setErr('');
    try {
      const r = await api<{ password?: string }>(`/platform/users/${user.id}/reset-password`, 'POST', custom ? { password: custom } : {});
      setPw(r.password ?? custom);
    } catch (x) { setErr(errText(x)); } finally { setBusy(false); }
  }
  async function copy() {
    if (await copyText(pw ?? '')) setCopied(true); else setErr(tr('复制失败，请手动选中复制'));
  }

  return (
    <Modal title={tr('重置密码')} onClose={onClose}>
      {pw === null ? (
        <div className="flex flex-col gap-3 text-sm">
          <p>{tr('确定重置 ')}<b>{user.email}</b>{tr(' 的密码？该用户所有设备会立即退出登录，并需要用新密码登录后设置自己的密码。')}</p>
          <label className="flex flex-col gap-1 text-xs text-[var(--lx-text-2)]">{tr('指定临时密码（可选，留空则自动生成 16 位随机密码）')}<input className={fieldCls} style={{ ...fieldStyle, height: 38 }} type="text" autoComplete="off" value={custom} onChange={e => setCustom(e.target.value)} />
          </label>
          {err && <div role="alert" className="text-[var(--lx-danger)]">{err}</div>}
          <div className="flex justify-end gap-2"><Button onClick={onClose}>{tr('取消')}</Button><Button variant="primary" onClick={run} disabled={busy}>{tr('确认重置')}</Button></div>
        </div>
      ) : (
        <div className="flex flex-col gap-3 text-sm">
          <p>{tr('已重置。请把下面的临时密码安全地告知用户，')}<b>{tr('关闭后将无法再次查看')}</b>{tr('。')}</p>
          <code className="block select-all break-all rounded-lg border border-[var(--lx-border)] bg-[var(--lx-hover)] px-3 py-2.5 text-base tracking-wide">{pw}</code>
          {err && <div role="alert" className="text-[var(--lx-danger)]">{err}</div>}
          <div className="flex justify-end gap-2"><Button onClick={copy}>{copied ? tr('已复制') : tr('复制')}</Button><Button variant="primary" onClick={onClose}>{tr('关闭')}</Button></div>
        </div>
      )}
    </Modal>
  );
}
