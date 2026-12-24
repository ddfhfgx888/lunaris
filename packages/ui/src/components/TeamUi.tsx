// Team 版界面共用的小组件：团队图标、套餐徽标、底部面板、手机与宽屏两用的列表、邀请弹窗、统一的“需要开通套餐”提示。
import { tr } from '../i18n';
import { useRef, useState, type ReactNode } from 'react';
import { createPortal } from 'react-dom';
import { AnimatePresence, motion } from 'motion/react';
import { Check, Copy, Link2, Lock, Mail, UserRound, X } from 'lucide-react';
import { api } from '../lib/api';
import { copyText, showToast } from '../lib/copy';
import { EASE_DRAWER, EASE_OUT, useEscapeLayer, useFocusTrap, useMediaQuery, useReducedMotion, useScrollLock } from '../lib/overlay';
import { roleText } from '../lib/roles';
import { inviteUrl, openTeamSettings, parseEmails, planBadge, teamErr, useApi, type SpacePlan, type TeamBillingState } from '../lib/team';
import { Button } from './Button';
import { IconButton, Modal, cx, fieldCls } from './ui';

export const panel = 'rounded-xl border border-[var(--lx-border)] bg-[var(--lx-surface)]';

export const useNarrow = () => useMediaQuery('(max-width: 767px)');

/** 空间图标：个人空间是人形，团队是所选表情或名称首字 */
export function SpaceIcon({ name, icon, personal, size = 28 }: { name: string; icon?: string; personal?: boolean; size?: number }) {
  return (
    <span aria-hidden="true" style={{ width: size, height: size, fontSize: size * (icon ? 0.54 : 0.44), borderRadius: size * 0.28 }}
      className={cx('inline-grid place-items-center shrink-0 overflow-hidden font-semibold leading-none select-none',
        personal ? 'bg-[var(--lx-hover)] text-[var(--lx-text-2)]' : 'bg-[color-mix(in_srgb,var(--lx-team)_16%,transparent)] text-[var(--lx-team)]')}>
      {personal ? <UserRound size={size * 0.56} /> : icon || Array.from(name || '?')[0]}
    </span>
  );
}

export function PlanBadge({ plan }: { plan?: SpacePlan | null }) {
  const text = planBadge(plan);
  if (!text) return null;
  return (
    <span className={cx('shrink-0 px-1.5 h-[18px] inline-grid place-items-center text-[11px] leading-none rounded-md border whitespace-nowrap',
      plan?.locked ? 'border-[var(--lx-border-strong)] text-[var(--lx-text-3)]' : 'border-[color-mix(in_srgb,var(--lx-accent)_45%,transparent)] text-[var(--lx-accent)]')}>{text}</span>
  );
}

/** 手机上的底部面板；宽屏时居中显示 */
export function BottomSheet({ open, title, onClose, children }: { open: boolean; title: string; onClose: () => void; children: ReactNode }) {
  const ref = useRef<HTMLDivElement>(null);
  const narrow = useNarrow();
  const reduced = useReducedMotion();
  useEscapeLayer(open, onClose);
  useScrollLock(open);
  useFocusTrap(ref, open);
  if (typeof document === 'undefined') return null;
  const off = reduced ? { opacity: 0 } : narrow ? { y: '100%' } : { opacity: 0, scale: 0.97, y: 6 };
  return createPortal(
    <AnimatePresence>
      {open && (
        <motion.div initial={{ opacity: 0 }} animate={{ opacity: 1 }} exit={{ opacity: 0 }} transition={{ duration: 0.18, ease: EASE_OUT }}
          className={cx('fixed inset-0 z-50 bg-black/40 flex justify-center', narrow ? 'items-end' : 'items-start pt-[14vh] px-4')}
          onPointerDown={e => { if (e.target === e.currentTarget) onClose(); }} role="dialog" aria-modal="true" aria-label={title}>
          <motion.div ref={ref} tabIndex={-1} initial={off} animate={{ opacity: 1, y: 0, scale: 1 }} exit={off}
            transition={{ duration: reduced ? 0.1 : narrow ? 0.3 : 0.18, ease: narrow ? EASE_DRAWER : EASE_OUT }}
            className={cx('w-full max-h-[82dvh] flex flex-col bg-[var(--lx-surface)] outline-none overflow-hidden shadow-[0_12px_40px_rgba(0,0,0,0.2)] border border-[var(--lx-border)]', narrow ? 'rounded-t-2xl' : 'max-w-md rounded-2xl')}>
            <div className="flex items-center pl-5 pr-2.5 h-14 shrink-0">
              <h2 className="font-semibold text-[16px] flex-1 min-w-0 truncate m-0">{title}</h2>
              <IconButton label={tr('关闭')} onClick={onClose}><X size={18} /></IconButton>
            </div>
            <div className="flex-1 min-h-0 overflow-y-auto overscroll-contain px-2.5 pb-4 lx-safe-bottom">{children}</div>
          </motion.div>
        </motion.div>
      )}
    </AnimatePresence>,
    document.body,
  );
}

export type Column<T> = { title: string; cell: (row: T) => ReactNode; className?: string };

/** 宽屏是表格，手机上每行变成一张卡片（第一列作标题，其余列为“名称：值”），避免横向滚动 */
export function RowList<T>({ columns, rows, rowKey, actions, empty }: {
  columns: Column<T>[]; rows: T[]; rowKey: (row: T) => string | number; actions?: (row: T) => ReactNode; empty?: string;
}) {
  const narrow = useNarrow();
  if (!rows.length) return empty ? <div className="text-sm text-[var(--lx-text-2)] py-5 text-center">{empty}</div> : null;
  if (narrow) {
    return (
      <ul className="list-none p-0 m-0 divide-y divide-[var(--lx-border)]">
        {rows.map(r => (
          <li key={rowKey(r)} className="py-3 first:pt-0 last:pb-0">
            <div className="text-[14px] min-w-0">{columns[0].cell(r)}</div>
            <dl className="m-0 mt-2 grid grid-cols-[auto_minmax(0,1fr)] gap-x-4 gap-y-1.5 items-center text-[13px]">
              {columns.slice(1).map(c => (
                <div key={c.title} className="contents">
                  <dt className="text-[var(--lx-text-3)]">{c.title}</dt>
                  <dd className="m-0 min-w-0 justify-self-end text-right max-w-full break-words">{c.cell(r)}</dd>
                </div>
              ))}
            </dl>
            {actions && <div className="mt-2 flex flex-wrap gap-y-1 empty:hidden">{actions(r)}</div>}
          </li>
        ))}
      </ul>
    );
  }
  return (
    <div className="overflow-x-auto">
      <table className="w-full">
        <thead><tr>
          {columns.map(c => <th key={c.title} className="text-left font-medium text-[11.5px] tracking-[0.02em] text-[var(--lx-text-3)] py-2.5 pr-4 whitespace-nowrap">{c.title}</th>)}
          {actions && <th aria-label={tr('操作')} />}
        </tr></thead>
        <tbody>
          {rows.map(r => (
            <tr key={rowKey(r)}>
              {columns.map(c => <td key={c.title} className={cx('py-2.5 pr-4 text-[13.5px] border-t border-[var(--lx-border)]', c.className)}>{c.cell(r)}</td>)}
              {actions && <td className="py-2.5 border-t border-[var(--lx-border)] whitespace-nowrap text-right">{actions(r)}</td>}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

/** 分段选择（和设置页的分段控件一致） */
export function Segment<T extends string | number>({ options, value, onChange, label }: { options: readonly (readonly [T, string])[]; value: T; onChange: (v: T) => void; label: string }) {
  return (
    <div role="radiogroup" aria-label={label} className="inline-flex max-w-full overflow-x-auto p-0.5 rounded-lg bg-[var(--lx-card)] border border-[var(--lx-border)]">
      {options.map(([k, text]) => (
        <button key={k} type="button" role="radio" aria-checked={value === k} onClick={() => onChange(k)}
          className={cx('px-3 h-8 rounded-md text-[13px] whitespace-nowrap transition-colors duration-100', value === k ? 'bg-[var(--lx-surface)] font-medium shadow-xs' : 'text-[var(--lx-text-2)] hover:text-[var(--lx-text)]')}>{text}</button>
      ))}
    </div>
  );
}

export function Meter({ value, label }: { value: number; label: string }) {
  const p = Math.min(1, Math.max(0, value));
  return (
    <div role="progressbar" aria-label={label} aria-valuemin={0} aria-valuemax={100} aria-valuenow={Math.round(p * 100)} className="h-2 rounded-full bg-[var(--lx-hover)] overflow-hidden">
      <div className="h-full w-full rounded-full origin-left transition-transform duration-200 ease-[var(--lx-ease-out)]"
        style={{ transform: `scaleX(${p > 0 ? Math.max(0.02, p) : 0})`, background: p >= 1 ? 'var(--lx-danger)' : p >= 0.8 ? 'var(--lx-warning)' : 'var(--lx-accent)' }} />
    </div>
  );
}

// ---------- 需要开通套餐：横幅与弹窗用同一套文字 ----------

const lockedTitle = tr('团队套餐未生效');
const lockedBody = tr('已有的对话、项目和知识库都还在，可以继续查看。新建对话、共享、上传和邀请需要先开通团队套餐。');

function LockedAction({ canManage, onDone, onOpen }: { canManage: boolean; onDone?: () => void; onOpen?: () => void }) {
  return canManage
    ? <Button variant="primary" size="sm" onClick={() => { onDone?.(); if (onOpen) onOpen(); else openTeamSettings('billing'); }}>{tr('查看套餐与席位')}</Button>
    : <span className="text-[13px] text-[var(--lx-text-2)]">{tr('请联系团队所有者开通。')}</span>;
}

export function LockedNotice({ canManage, className, onOpen }: { canManage: boolean; className?: string; onOpen?: () => void }) {
  return (
    <div role="status" className={cx(panel, 'p-4 flex flex-wrap items-center gap-3', className)}>
      <Lock size={18} className="shrink-0 text-[var(--lx-text-2)]" />
      <div className="flex-1 min-w-[200px]">
        <div className="text-[14.5px] font-medium">{lockedTitle}</div>
        <div className="text-[13px] text-[var(--lx-text-2)] mt-0.5">{lockedBody}</div>
      </div>
      <LockedAction canManage={canManage} onOpen={onOpen} />
    </div>
  );
}

export function LockedDialog({ canManage, onClose }: { canManage: boolean; onClose: () => void }) {
  return (
    <Modal title={lockedTitle} onClose={onClose}>
      <p className="mt-0 mb-5 text-[14px] text-[var(--lx-text-2)]">{lockedBody}</p>
      <div className="flex flex-wrap items-center justify-end gap-2">
        <Button size="sm" onClick={onClose}>{tr('知道了')}</Button>
        <LockedAction canManage={canManage} onDone={onClose} />
      </div>
    </Modal>
  );
}

// ---------- 邀请 ----------

type Role = { id: string; name: string; permissions: string[] };
type InviteResult = { email: string; link?: string; sent?: boolean; error?: string };

export function CopyField({ value, label }: { value: string; label: string }) {
  const [copied, setCopied] = useState(false);
  return (
    <div className="flex gap-2">
      <input readOnly aria-label={label} className={cx(fieldCls, 'font-mono text-xs flex-1 min-w-0')} value={value} onFocus={e => e.currentTarget.select()} />
      <Button className="shrink-0" onClick={() => { copyText(value); setCopied(true); setTimeout(() => setCopied(false), 1800); }}>{copied ? <Check size={14} /> : <Copy size={14} />}{copied ? tr('已复制') : tr('复制')}</Button>
    </div>
  );
}

/** 按邮箱或链接邀请。对方确认后才会加入；席位在对方加入时占用 */
export function InviteForm({ onInvited, canPickRole = true }: { onInvited?: () => void; canPickRole?: boolean }) {
  const [way, setWay] = useState<'email' | 'link'>('email');
  const [text, setText] = useState('');
  const [role, setRole] = useState('');
  const [days, setDays] = useState(7);
  const [uses, setUses] = useState(10);
  const [busy, setBusy] = useState(false);
  const [results, setResults] = useState<InviteResult[]>([]);
  const [link, setLink] = useState('');
  const roles = useApi<{ data: Role[] }>(canPickRole ? '/console/roles' : null);
  const billing = useApi<TeamBillingState>('/team/billing');
  const seats = billing.data?.seats;
  const roleBody = role ? { roleId: role } : {};
  const { ok, bad } = parseEmails(text);
  const over = seats?.available != null && ok.length + seats.pending > seats.available;

  async function sendEmails(e: React.FormEvent) {
    e.preventDefault();
    if (bad.length || !ok.length) return;
    setBusy(true);
    const out: InviteResult[] = [];
    for (const email of ok) {
      try {
        const r = await api<{ link?: string; path: string; emailSent?: boolean }>('/console/invitations', 'POST', { email, days: 7, ...roleBody });
        out.push({ email, link: inviteUrl(r), sent: r.emailSent });
      } catch (x) { out.push({ email, error: teamErr(x) }); }
    }
    setResults(out); setBusy(false);
    const done = out.filter(x => !x.error);
    setText(out.filter(x => x.error).map(x => x.email).join('\n')); // 失败的留在输入框里，改好可以直接重试
    if (done.length) { showToast(tr('已邀请 {0} 人', done.length)); onInvited?.(); void billing.reload(); }
  }
  async function makeLink() {
    setBusy(true);
    try {
      const r = await api<{ link?: string; path: string }>('/console/invitations', 'POST', { days, maxUses: uses, ...roleBody });
      setLink(inviteUrl(r)); onInvited?.();
    } catch (x) { showToast(teamErr(x), 'err'); } finally { setBusy(false); }
  }

  const select = (label: string, value: string | number, onChange: (v: string) => void, options: (readonly [string | number, string])[]) => (
    <label className="flex-1 min-w-[130px] flex flex-col gap-1 text-[13px] text-[var(--lx-text-2)]">{label}
      <select className={cx(fieldCls, 'text-[14px] text-[var(--lx-text)]')} value={value} onChange={e => onChange(e.target.value)}>{options.map(([v, t]) => <option key={v} value={v}>{t}</option>)}</select>
    </label>
  );
  const rolePick = canPickRole && select(tr('加入后的角色'), role, setRole, [['', tr('团队默认角色')], ...(roles.data?.data ?? []).filter(r => r.name !== '所有者').map(r => [r.id, roleText(r.name)] as const)]);

  return (
    <div className="flex flex-col gap-4">
      <div><Segment label={tr('邀请方式')} value={way} onChange={setWay} options={[['email', tr('按邮箱')], ['link', tr('用链接')]]} /></div>
      {way === 'email' ? (
        <form onSubmit={sendEmails} className="flex flex-col gap-3">
          <label className="flex flex-col gap-1 text-[13px] text-[var(--lx-text-2)]">{tr('邮箱，每行一个或用逗号分隔')}
            <textarea className={cx(fieldCls, 'min-h-[96px] py-2 text-[14px] text-[var(--lx-text)]')} value={text} onChange={e => setText(e.target.value)} placeholder={'amy@company.com\nbob@company.com'} />
          </label>
          {bad.length > 0 && <div role="alert" className="text-[13px] text-[var(--lx-danger)]">{tr('这些邮箱格式不对：{0}', bad.join('、'))}</div>}
          {rolePick && <div className="flex flex-wrap gap-3">{rolePick}</div>}
          <div><Button type="submit" variant="primary" disabled={busy || !ok.length || bad.length > 0}><Mail size={15} />{busy ? tr('正在邀请…') : ok.length > 1 ? tr('邀请 {0} 人', ok.length) : tr('发出邀请')}</Button></div>
          {results.length > 0 && (
            <ul className="list-none m-0 p-0 flex flex-col gap-3" aria-live="polite">
              {results.map(r => (
                <li key={r.email} className="text-[13px]">
                  <div className="mb-1"><span className="font-medium">{r.email}</span> <span className={r.error ? 'text-[var(--lx-danger)]' : 'text-[var(--lx-text-2)]'}>{r.error ?? (r.sent ? tr('邀请邮件已发出，也可以把链接直接发给对方') : tr('没有配置发信邮箱，请把下面的链接发给对方'))}</span></div>
                  {r.link && <CopyField value={r.link} label={tr('{0} 的邀请链接', r.email)} />}
                </li>
              ))}
            </ul>
          )}
        </form>
      ) : (
        <div className="flex flex-col gap-3">
          <div className="flex flex-wrap gap-3">
            {rolePick}
            {select(tr('可用次数'), uses, v => setUses(Number(v)), [[1, tr('1 人')], [5, tr('5 人')], [10, tr('10 人')], [50, tr('50 人')], [0, tr('不限人数')]])}
            {select(tr('有效期'), days, v => setDays(Number(v)), [[1, tr('1 天')], [7, tr('7 天')], [30, tr('30 天')]])}
          </div>
          <div><Button variant="primary" disabled={busy} onClick={makeLink}><Link2 size={15} />{tr('生成链接')}</Button></div>
          {link && <>
            <CopyField value={link} label={tr('邀请链接')} />
            <div className="text-[13px] text-[var(--lx-text-2)]">{tr('链接只在这里显示一次。拿到链接的人都能加入，请只发给团队成员。')}</div>
          </>}
        </div>
      )}
      {seats && !billing.data?.billingDisabled && !billing.data?.locked && (
        <div className={cx('text-[13px]', over && way === 'email' ? 'text-[var(--lx-warning)]' : 'text-[var(--lx-text-2)]')}>
          {tr('席位：已用 {0} / {1}，还有 {2} 个邀请等待接受。对方加入时才占用席位。', seats.used, seats.total, seats.pending)}{over && way === 'email' ? tr('空席位不够所有人加入，记得先加席位。') : ''}
        </div>
      )}
    </div>
  );
}

export function InviteDialog({ onClose, onInvited, canPickRole }: { onClose: () => void; onInvited?: () => void; canPickRole?: boolean }) {
  return <Modal title={tr('邀请成员')} onClose={onClose}><InviteForm onInvited={onInvited} canPickRole={canPickRole} /></Modal>;
}
