import { locale, tr } from '../i18n';
import { useCallback, useEffect, useState } from 'react';
import { api, ApiError } from '../lib/api';
import { showToast } from '../lib/copy';
import { confirmDialog } from '../lib/dialogs';
import { money } from '../lib/money';
import { Button } from './Button';

/** 设置 → 开发者 → 代理令牌：列出编码代理（桌面端 / 云端 / Lunaris Code CLI）的短期令牌与已授权设备，可撤销。 */
type AgentToken = {
  id: string; kind: 'session' | 'device'; name: string; prefix: string; chatId: string | null; chatTitle: string; deviceId: string; clientName: string;
  capAmount: number; spentAmount: number; createdAt: string; expiresAt: string; refreshExpiresAt: string | null; lastUsedAt: string | null; active: boolean;
};

const fmt = (s: string | null) => (s ? new Date(s).toLocaleString(locale, { hour12: false }) : '—');

export function AgentTokensPanel() {
  const [list, setList] = useState<AgentToken[] | null>(null);
  const [err, setErr] = useState('');
  const reload = useCallback(() => {
    api<{ data: AgentToken[] }>('/agent/tokens').then(r => { setList(r.data); setErr(''); }).catch(e => setErr(e instanceof ApiError ? e.message : tr('加载失败')));
  }, []);
  useEffect(reload, [reload]);
  const revoke = async (t: AgentToken) => {
    if (!(await confirmDialog({ title: tr('撤销代理令牌'), message: tr('撤销「{0}」？正在使用它的编码代理会立即失去访问权限。', label(t)), confirmText: tr('撤销'), danger: true }))) return;
    try { await api(`/agent/tokens/${t.id}`, 'DELETE'); reload(); } catch (e) { showToast(e instanceof ApiError ? e.message : tr('撤销失败'), 'err'); }
  };
  const revokeAll = async () => {
    if (!(await confirmDialog({ title: tr('全部撤销'), message: tr('撤销全部代理令牌与已授权设备？'), confirmText: tr('全部撤销'), danger: true }))) return;
    try { await api('/agent/tokens?all=1', 'DELETE'); reload(); } catch (e) { showToast(e instanceof ApiError ? e.message : tr('撤销失败'), 'err'); }
  };
  const devices = list?.filter(t => t.kind === 'device') ?? [];
  const sessions = list?.filter(t => t.kind === 'session') ?? [];
  return (
    <div className="flex flex-col gap-4">
      <div className="text-sm text-[var(--lx-text-2)]">{tr('“高级编码”会话与 Lunaris Code 命令行使用自动签发的短期令牌调用模型，用量计入你的账户。令牌只能调用模型接口，不能访问账户的其它功能。')}</div>
      {err && <div className="text-sm text-[var(--lx-danger)]">{err}</div>}
      <Section title={tr('已授权设备')} empty={tr('还没有通过设备码授权的设备。')} items={devices} onRevoke={revoke} />
      <Section title={tr('会话令牌')} empty={tr('当前没有有效的会话令牌。')} items={sessions} onRevoke={revoke} />
      {!!list?.length && <div><Button onClick={revokeAll}>{tr('全部撤销')}</Button></div>}
    </div>
  );
}

const label = (t: AgentToken) => t.clientName || t.name || (t.kind === 'device' ? tr('设备') : t.chatTitle || tr('编码会话'));

function Section({ title, empty, items, onRevoke }: { title: string; empty: string; items: AgentToken[]; onRevoke: (t: AgentToken) => void }) {
  return (
    <div className="flex flex-col gap-2">
      <div className="text-sm font-medium">{title}</div>
      {items.length === 0 && <div className="text-sm text-[var(--lx-text-3)]">{empty}</div>}
      {items.map(t => (
        <div key={t.id} className="p-4 flex items-start gap-3 bg-[var(--lx-card)]" style={{ borderRadius: 'var(--lx-radius-card)' }}>
          <div className="flex-1 min-w-0">
            <div className="font-medium truncate">{label(t)} <span className="font-mono text-xs text-[var(--lx-text-3)]">{t.prefix}…</span></div>
            <div className="text-xs text-[var(--lx-text-2)]">
              {t.chatId && <>{tr('会话：')}{t.chatTitle || tr('未命名')} · </>}
              {t.deviceId && <>{tr('设备：')}{t.deviceId} · </>}
              {t.capAmount > 0 && <>{tr('已用 {0}%', Math.min(100, Math.round((t.spentAmount / t.capAmount) * 100)))} · </>}
              {tr('最近使用 ')}{fmt(t.lastUsedAt)}
            </div>
            <div className="text-xs text-[var(--lx-text-3)]">{tr('签发 ')}{fmt(t.createdAt)} · {t.active ? tr('有效至 {0}', fmt(t.expiresAt)) : tr('已过期（可刷新）')}{t.refreshExpiresAt && tr(' · 可续期至 {0}', fmt(t.refreshExpiresAt))}</div>
          </div>
          <button type="button" className="text-[var(--lx-text-2)] hover:text-[var(--lx-text)] underline-offset-4 hover:underline text-sm shrink-0" onClick={() => onRevoke(t)}>{tr('撤销')}</button>
        </div>
      ))}
    </div>
  );
}
