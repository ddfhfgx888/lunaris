import { locale, tr } from '../i18n';
import { useEffect, useState } from 'react';
import { api, ApiError } from '../lib/api';
import { Button } from './Button';
import { fieldCls, fieldStyle } from './ui';

/** /device：Lunaris Code 命令行等设备的授权页（RFC 8628 设备码）。输入设备上显示的授权码，确认后该设备获得调用模型的短期令牌。 */
type Info = { userCode: string; clientName: string; scope: string; status: 'pending' | 'approved' | 'denied' | 'consumed'; expiresAt: string };

export function DeviceAuthorize({ brand, onDone }: { brand: string; onDone: () => void }) {
  const [code, setCode] = useState(() => (new URLSearchParams(location.search).get('user_code') ?? '').trim().split(/\s+/)[0] ?? '');
  const [info, setInfo] = useState<Info | null>(null);
  const [msg, setMsg] = useState('');
  const [result, setResult] = useState<'approved' | 'denied' | null>(null);
  const [busy, setBusy] = useState(false);

  const lookup = async (c = code) => {
    setMsg(''); setInfo(null);
    const cleaned = c.trim().split(/\s+/)[0] ?? '';
    if (!cleaned) return;
    if (cleaned !== c) setCode(cleaned);
    try { setInfo(await api<Info>(`/agent/device?userCode=${encodeURIComponent(cleaned)}`)); }
    catch (e) { setMsg(e instanceof ApiError ? e.message : tr('查询失败')); }
  };
  useEffect(() => { if (code) lookup(code); }, []); // 链接里带了 user_code 时直接查

  const answer = async (approve: boolean) => {
    if (!info) return;
    setBusy(true); setMsg('');
    try { await api('/agent/device/approve', 'POST', { userCode: info.userCode, approve }); setResult(approve ? 'approved' : 'denied'); }
    catch (e) { setMsg(e instanceof ApiError ? e.message : tr('操作失败')); }
    finally { setBusy(false); }
  };

  return (
    <div className="h-full grid place-items-center bg-[var(--lx-bg)] p-6">
      <div className="w-full max-w-sm flex flex-col gap-4">
        <div className="text-xl font-medium">{tr('授权设备登录 ')}{brand}</div>
        {result ? (
          <>
            <div className="text-sm text-[var(--lx-text-2)]">{result === 'approved' ? tr('已授权。回到设备上即可继续使用，此页面可以关闭。') : tr('已拒绝该设备的登录请求。')}</div>
            <div><Button onClick={onDone}>{tr('返回 ')}{brand}</Button></div>
          </>
        ) : (
          <>
            <div className="text-sm text-[var(--lx-text-2)]">{tr('输入设备（如 Lunaris Code 命令行）上显示的授权码。授权后该设备可以用你的账户调用模型，用量计入你的账户；可随时在“设置 → 代理令牌”里撤销。')}</div>
            <form className="flex gap-2" onSubmit={e => { e.preventDefault(); lookup(); }}>
              <input className={`${fieldCls} font-mono tracking-widest uppercase`} style={fieldStyle} value={code} onChange={e => setCode(e.target.value)} placeholder="XXXX-XXXX" autoFocus aria-label={tr('授权码')} />
              <Button type="submit">{tr('查询')}</Button>
            </form>
            {info && (
              <div className="p-4 flex flex-col gap-3 bg-[var(--lx-card)]" style={{ borderRadius: 'var(--lx-radius-card)' }}>
                <div className="text-sm">{tr('设备：')}<span className="font-medium">{info.clientName || tr('未命名设备')}</span></div>
                <div className="text-xs text-[var(--lx-text-2)]">{tr('权限：仅调用模型（')}{info.scope}{tr('）· 授权码 ')}{info.userCode} · {new Date(info.expiresAt).toLocaleTimeString(locale, { hour12: false })}{tr(' 前有效')}</div>
                {info.status === 'pending' ? (
                  <div className="flex gap-2">
                    <Button variant="primary" disabled={busy} onClick={() => answer(true)}>{tr('授权')}</Button>
                    <Button disabled={busy} onClick={() => answer(false)}>{tr('拒绝')}</Button>
                  </div>
                ) : <div className="text-sm text-[var(--lx-text-2)]">{tr('该授权码已处理过。')}</div>}
              </div>
            )}
            {msg && <div className="text-sm text-[var(--lx-danger)]">{msg}</div>}
            <div><button type="button" className="text-sm text-[var(--lx-text-2)] hover:underline" onClick={onDone}>{tr('取消')}</button></div>
          </>
        )}
      </div>
    </div>
  );
}
