// 修改密码相关界面：设置里的“安全”面板、管理员重置后的强制改密页、管理端“重置密码”弹窗。
import { tr } from '../i18n';
import { copyText } from '../lib/copy';
import { useState } from 'react';
import { api, ApiError, setTokens } from '../lib/api';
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

/** 设置里“账号”页底部的安全区块 */
export function SecurityPanel() {
  const { data, reload } = useIdentities();
  const noPw = data?.hasPassword === false;
  return (
    <div>
      <LoginMethods data={data} reload={reload} />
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
