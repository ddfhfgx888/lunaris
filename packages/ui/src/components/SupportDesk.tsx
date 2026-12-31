// 独立客服专管工作台（/app/support-desk）：
//   - 与普通用户账号完全隔离的独立坐席登录体系（support_agents）
//   - 三栏专业工作台：左侧工单队列（待接入 / 我的 / AI / 已解决）、中间实时会话与快捷话术/内部备注、右侧客户 360° 档案与按权限动态渲染的处置操作
import { locale, tr } from '../i18n';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  AlertTriangle, BookOpenText, Bot, Camera, Check, CheckCircle2, Copy, CreditCard, Gift, Headphones, KeyRound, Lock, LogOut,
  Mail, MessageSquareText, Paperclip, Pencil, Plus, RefreshCw, RotateCcw, Search, Send, Shield, ShieldCheck, SlidersHorizontal, Ticket, Trash2, UserCheck, UserX, Wrench, X,
} from 'lucide-react';
import { ApiError, apiUrl } from '../lib/api';
import { copyText, showToast } from '../lib/copy';
import { confirmDialog, confirmThen } from '../lib/dialogs';
import { money } from '../lib/money';
import { Brand } from './AuthView';
import { Button } from './Button';
import {
  AgentAvatar, SUPPORT_CATS, SUPPORT_CAT_LABEL, SupportAvatarPickerModal, TemplateEditorModal,
  extractTemplateVars, resolveTemplate, type GalleryItem, type GalleryStyle, type QuickReplyTemplate,
} from './SupportShared';
import { Modal, Switch, cx, fieldCls, fieldStyle } from './ui';

const DESK_TOKEN_KEY = 'lx_support_desk_token';

export function getDeskToken(): string {
  try {
    return localStorage.getItem(DESK_TOKEN_KEY) || '';
  } catch {
    return '';
  }
}
export function setDeskToken(tok: string | null) {
  try {
    if (tok) localStorage.setItem(DESK_TOKEN_KEY, tok);
    else localStorage.removeItem(DESK_TOKEN_KEY);
  } catch {}
}

const deskAuthListeners = new Set<() => void>();
function notifyDeskUnauthorized() {
  setDeskToken(null);
  deskAuthListeners.forEach(fn => fn());
}

async function deskApi<T>(path: string, method = 'GET', body?: unknown): Promise<T> {
  const headers: Record<string, string> = { Accept: 'application/json', 'Accept-Language': locale };
  const tok = getDeskToken();
  if (tok) headers.Authorization = `Bearer ${tok}`;
  if (body !== undefined) headers['Content-Type'] = 'application/json';
  const res = await fetch(apiUrl(path), {
    method,
    headers,
    body: body !== undefined ? JSON.stringify(body) : undefined,
  });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) {
    if (res.status === 401 && path !== '/support-desk/auth/login') notifyDeskUnauthorized();
    throw new ApiError(res.status, data?.code ?? 'error', data?.message ?? tr('请求失败'), data);
  }
  return data as T;
}

async function deskUpload<T>(path: string, formData: FormData): Promise<T> {
  const headers: Record<string, string> = { Accept: 'application/json', 'Accept-Language': locale };
  const tok = getDeskToken();
  if (tok) headers.Authorization = `Bearer ${tok}`;
  const res = await fetch(apiUrl(path), { method: 'POST', headers, body: formData });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) {
    if (res.status === 401) notifyDeskUnauthorized();
    throw new ApiError(res.status, data?.code ?? 'error', data?.message ?? tr('上传失败'), data);
  }
  return data as T;
}

type PermSpec = { key: string; group: string; label: string; description: string; risk: string };
type AgentProfile = {
  id: string;
  username: string;
  displayName: string;
  avatarUrl?: string;
  pendingAvatarUrl?: string;
  pendingAvatarAt?: string | null;
  online: boolean;
  permissions: string[];
};
type TicketRow = {
  id: string;
  ticketNo: number;
  userId: string;
  userEmail: string;
  userDisplayName: string;
  guestEmail: string;
  guestName: string;
  source: string;
  category: string;
  subject: string;
  status: 'open' | 'waiting_human' | 'resolved' | 'closed';
  handlerMode: 'ai' | 'human';
  assignedAgentId: string;
  assignedAgentName: string;
  assignedAgentAvatarUrl?: string;
  priority: string;
  handoffSummary?: string;
  lastMessagePreview: string;
  lastMessageAt: string;
  unreadForAgent: number;
  automationStatus?: 'ai_handling' | 'pending_human' | 'human_handling' | 'resolved' | 'closed' | string;
  queue?: string;
  intent?: string;
  intentConfidence?: number;
  emailFrom?: string;
  emailLastMessageId?: string;
};
type EmailAttMeta = { filename: string; contentType?: string; size?: number; url?: string; storedInR2?: boolean; filtered?: boolean; reason?: string };
type MsgRow = {
  id: string;
  senderType: 'user' | 'guest' | 'ai' | 'agent' | 'system';
  senderName: string;
  senderAvatarUrl?: string;
  content: string;
  internalNote: boolean;
  toolActions?: { tool: string; label: string; summary: string; ok: boolean }[];
  emailMessageId?: string;
  emailAttachments?: EmailAttMeta[];
  createdAt: string;
};
const QUEUE_LABELS: Record<string, string> = {
  billing: tr('账单与支付'),
  account: tr('账号与安全'),
  technical: tr('技术支持'),
  abuse: tr('风控与申诉'),
  sales: tr('商务与定制'),
  general: tr('常规咨询'),
};
const AUTO_STATUS_META: Record<string, { label: string; cls: string }> = {
  ai_handling: { label: tr('AI 处理中'), cls: 'bg-[#EEF2FF] text-[#4338CA] dark:bg-[#312E81]/40 dark:text-[#A5B4FC]' },
  pending_human: { label: tr('待人工接入'), cls: 'bg-[#FEF3C7] text-[#B45309] dark:bg-[#78350F]/40 dark:text-[#FCD34D]' },
  human_handling: { label: tr('人工处理中'), cls: 'bg-[#DCFCE7] text-[#15803D] dark:bg-[#14532D]/40 dark:text-[#86EFAC]' },
  resolved: { label: tr('已解决'), cls: 'bg-[var(--lx-hover)] text-[var(--lx-text-2)]' },
  closed: { label: tr('已关闭'), cls: 'bg-[var(--lx-hover)] text-[var(--lx-text-3)]' },
};
type QuickReply = QuickReplyTemplate;

const fmtShort = (s?: string | null) => {
  if (!s) return '—';
  const d = new Date(s);
  return `${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')} ${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`;
};

const lbl = 'text-xs text-[var(--lx-text-2)] flex flex-col gap-1';

/** 客服在某个工单上尚未发出的内容 */
interface TicketWork { draft: string; internal: boolean; tempPw: string; code: string }
const emptyWork: TicketWork = { draft: '', internal: false, tempPw: '', code: '' };

export function SupportDesk({ brandName = 'Lunaris', logoUrl, embedded = false, onSessionEnd }: { brandName?: string; logoUrl?: string | null; embedded?: boolean; onSessionEnd?: () => void }) {
  const [booting, setBooting] = useState(true);
  const [agent, setAgent] = useState<AgentProfile | null>(null);
  const [catalog, setCatalog] = useState<PermSpec[]>([]);
  const [caps, setCaps] = useState({ maxCreditAdjust: 100, maxPlanDays: 31, avatarRequireApproval: false });

  // 登录表单
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');
  const [loginErr, setLoginErr] = useState('');
  const [loginBusy, setLoginBusy] = useState(false);

  // 工作台状态
  const [scope, setScope] = useState<'waiting' | 'mine' | 'ai' | 'all' | 'resolved'>('waiting');
  const [queueFilter, setQueueFilter] = useState('all');
  const [q, setQ] = useState('');
  const [tickets, setTickets] = useState<TicketRow[]>([]);
  const [counts, setCounts] = useState({ waiting: 0, mine: 0, ai: 0, resolved: 0 });
  const [active, setActive] = useState<TicketRow | null>(null);
  const [messages, setMessages] = useState<MsgRow[]>([]);
  const [agents, setAgents] = useState<{ id: string; displayName: string; online: boolean }[]>([]);
  const [quickReplies, setQuickReplies] = useState<QuickReply[]>([]);
  const [userCtx, setUserCtx] = useState<any>(null);

  // 回复框
  // 草稿、内部备注开关、刚生成的临时密码与兑换码都按工单保存：换到别的客户时不能带过去
  const [work, setWork] = useState<Record<string, TicketWork>>({});
  const activeId = active?.id ?? '';
  const { draft: replyText, internal: isInternal, tempPw: lastTempPw, code: lastIssuedCode } = work[activeId] ?? emptyWork;
  const patchWork = (id: string, p: (w: TicketWork) => Partial<TicketWork>) =>
    setWork(all => { const w = all[id] ?? emptyWork; return { ...all, [id]: { ...w, ...p(w) } }; });
  const setReplyText = (v: string | ((prev: string) => string)) => patchWork(activeId, w => ({ draft: typeof v === 'string' ? v : v(w.draft) }));
  const setIsInternal = (internal: boolean) => patchWork(activeId, () => ({ internal }));
  /** 客服最后点开的工单；晚到的响应（轮询、上一个工单的操作结果）不能把界面切回去 */
  const wanted = useRef('');
  const wantedUser = useRef('');
  const seq = useRef(0);
  const applied = useRef(0);
  const [sending, setSending] = useState(false);
  const msgEndRef = useRef<HTMLDivElement>(null);

  // 弹窗状态
  const [permsModal, setPermsModal] = useState(false);
  const [pwModal, setPwModal] = useState(false);
  const [avatarModal, setAvatarModal] = useState(false);
  const [qrModal, setQrModal] = useState(false);
  const [tplPanelOpen, setTplPanelOpen] = useState(false);
  const [tplCat, setTplCat] = useState<string>('all');
  const [tplQuery, setTplQuery] = useState('');
  const [fillTpl, setFillTpl] = useState<QuickReply | null>(null);
  const [actionModal, setActionModal] = useState<'credits' | 'plan' | 'comp' | null>(null);
  const [tempPwShown, setTempPwShown] = useState<string | null>(null);
  const [issuedCode, setIssuedCode] = useState<string | null>(null);

  const has = useCallback((p: string) => !!agent?.permissions.includes(p), [agent]);

  const reloadMe = useCallback(async () => {
    const res = await deskApi<{
      agent: AgentProfile;
      catalog: PermSpec[];
      caps: { maxCreditAdjust: number; maxPlanDays: number; avatarRequireApproval?: boolean };
    }>('/support-desk/me');
    setAgent(res.agent);
    setCatalog(res.catalog ?? []);
    if (res.caps) setCaps({ maxCreditAdjust: res.caps.maxCreditAdjust, maxPlanDays: res.caps.maxPlanDays, avatarRequireApproval: !!res.caps.avatarRequireApproval });
  }, []);

  // 401 自动退出登录态，避免轮询持续报错
  useEffect(() => {
    const onUnauth = () => { setAgent(null); setActive(null); setMessages([]); };
    deskAuthListeners.add(onUnauth);
    return () => { deskAuthListeners.delete(onUnauth); };
  }, []);

  // 初始化会话检查
  useEffect(() => {
    if (!getDeskToken()) {
      setBooting(false);
      return;
    }
    reloadMe()
      .catch(() => setAgent(null))
      .finally(() => setBooting(false));
  }, [reloadMe]);

  // 自动填充当前会话上下文变量，用于话术模板自动替换
  const autoVars = useMemo<Record<string, string>>(() => {
    const u = userCtx?.user;
    const rawName = (active?.userDisplayName || u?.displayName || active?.guestName || '').trim();
    const email = (active?.userEmail || u?.email || active?.guestEmail || '').trim();
    const fallbackNick = rawName || (email.includes('@') ? email.split('@')[0] : tr('同学'));
    const latestOrderNo = (userCtx?.orders?.[0]?.outTradeNo || '').trim();
    const planVal = u?.plan?.name || (u ? tr('免费版/无套餐') : '');
    const expVal = u?.plan?.endsAt ? fmtShort(u.plan.endsAt) : '';
    const balVal = u ? money(u.balanceAmount ?? 0) : '';
    const agentVal = agent?.displayName || tr('客服坐席');
    const brandVal = brandName || 'Lunaris';
    const ticketVal = active ? String(active.ticketNo) : '';
    return {
      用户昵称: fallbackNick,
      [tr('用户昵称')]: fallbackNick,
      用户邮箱: email,
      [tr('用户邮箱')]: email,
      工单号: ticketVal,
      [tr('工单号')]: ticketVal,
      客服昵称: agentVal,
      [tr('客服昵称')]: agentVal,
      品牌名: brandVal,
      [tr('品牌名')]: brandVal,
      当前套餐: planVal,
      [tr('当前套餐')]: planVal,
      到期时间: expVal,
      [tr('到期时间')]: expVal,
      额外用量余额: balVal,
      [tr('额外用量余额')]: balVal,
      最近订单号: latestOrderNo,
      [tr('最近订单号')]: latestOrderNo,
      订单号: latestOrderNo,
      [tr('订单号')]: latestOrderNo,
      兑换码: lastIssuedCode,
      [tr('兑换码')]: lastIssuedCode,
      临时密码: lastTempPw,
      [tr('临时密码')]: lastTempPw,
    };
  }, [active, userCtx, agent?.displayName, brandName, lastIssuedCode, lastTempPw]);

  const filteredTemplates = useMemo(() => {
    const slashNeedle = replyText.startsWith('/') && !replyText.includes(' ') ? replyText.trim().toLowerCase() : '';
    const qLower = (tplQuery.trim() || slashNeedle).toLowerCase();
    return quickReplies.filter(t => {
      if (tplCat !== 'all' && t.category !== tplCat) return false;
      if (!qLower) return true;
      return (
        t.title.toLowerCase().includes(qLower) ||
        (t.shortcut || '').toLowerCase().includes(qLower) ||
        t.content.toLowerCase().includes(qLower)
      );
    });
  }, [quickReplies, tplCat, tplQuery, replyText]);

  const loadQueue = useCallback(async () => {
    if (!agent) return;
    try {
      const sp = new URLSearchParams({ scope });
      if (queueFilter && queueFilter !== 'all') sp.set('queue', queueFilter);
      if (q.trim()) sp.set('q', q.trim());
      const res = await deskApi<{ data: TicketRow[]; counts: typeof counts }>(`/support-desk/tickets?${sp.toString()}`);
      setTickets(res.data ?? []);
      if (res.counts) setCounts(res.counts);
    } catch {
      // ignore poll errors
    }
  }, [agent, scope, queueFilter, q]);

  /** 显示某个工单的服务端结果；已经切到别的工单、或有更新的结果时丢弃 */
  const showThread = useCallback((id: string, n: number, ticket: TicketRow, msgs: MsgRow[] | ((prev: MsgRow[]) => MsgRow[])) => {
    if (wanted.current !== id || n < applied.current) return;
    applied.current = n;
    setActive(ticket);
    setMessages(msgs);
  }, []);

  const loadThread = useCallback(async (id: string) => {
    const n = ++seq.current;
    try {
      const res = await deskApi<{ ticket: TicketRow; messages: MsgRow[] }>(`/support-desk/tickets/${id}`);
      showThread(id, n, res.ticket, res.messages ?? []);
    } catch (e) {
      if (wanted.current === id) showToast(e instanceof ApiError ? e.message : tr('加载工单失败'), 'err');
    }
  }, [showThread]);

  function openTicket(t: TicketRow) {
    if (wanted.current !== t.id) {
      wanted.current = t.id;
      setActive(t);
      setMessages([]);
      setTplPanelOpen(false);
    }
    void loadThread(t.id);
  }

  const loadUserCtx = useCallback(async (uid: string) => {
    if (!uid) return;
    let res: any = null;
    try {
      res = await deskApi<any>(`/support-desk/users/${uid}/context`);
    } catch { /* 没有权限或加载失败：不显示客户资料 */ }
    if (wantedUser.current === uid) setUserCtx(res);
  }, []);

  useEffect(() => {
    if (!agent) return;
    void loadQueue();
    deskApi<{ data: any[] }>('/support-desk/agents').then(r => setAgents(r.data ?? [])).catch(() => {});
    deskApi<{ data: QuickReply[] }>('/support-desk/quick-replies').then(r => setQuickReplies(r.data ?? [])).catch(() => {});
  }, [agent, loadQueue]);

  useEffect(() => {
    if (!agent) return;
    const t = setInterval(() => {
      void loadQueue();
      if (active?.id) void loadThread(active.id);
    }, 4500);
    return () => clearInterval(t);
  }, [agent, active?.id, loadQueue, loadThread]);

  useEffect(() => {
    wantedUser.current = active?.userId ?? '';
    setUserCtx(null); // 上一位客户的资料不能留到新资料加载完
    if (active?.userId) void loadUserCtx(active.userId);
  }, [active?.userId, loadUserCtx]);

  useEffect(() => {
    msgEndRef.current?.scrollIntoView({ behavior: 'smooth' });
  }, [messages.length, active?.id]);

  async function doLogin(e: React.FormEvent) {
    e.preventDefault();
    setLoginErr('');
    setLoginBusy(true);
    try {
      const res = await deskApi<{
        accessToken: string;
        agent: AgentProfile;
        catalog: PermSpec[];
        caps: { maxCreditAdjust: number; maxPlanDays: number; avatarRequireApproval?: boolean };
      }>(
        '/support-desk/auth/login',
        'POST',
        { username: username.trim(), password },
      );
      setDeskToken(res.accessToken);
      setAgent(res.agent);
      setCatalog(res.catalog ?? []);
      if (res.caps) setCaps({ maxCreditAdjust: res.caps.maxCreditAdjust, maxPlanDays: res.caps.maxPlanDays, avatarRequireApproval: !!res.caps.avatarRequireApproval });
      setPassword('');
    } catch (x) {
      setLoginErr(x instanceof ApiError ? x.message : tr('登录失败'));
    } finally {
      setLoginBusy(false);
    }
  }

  async function sendContent(text: string, internal = isInternal) {
    const body = text.trim();
    if (!active || !body || sending) return false;
    const id = active.id;
    setSending(true);
    try {
      const res = await deskApi<{ message: MsgRow; ticket: TicketRow; emailSent?: boolean; emailError?: string }>(`/support-desk/tickets/${id}/messages`, 'POST', {
        content: body,
        internalNote: internal,
      });
      showThread(id, ++seq.current, res.ticket, prev => (prev.some(m => m.id === res.message.id) ? prev : [...prev, res.message]));
      if (!internal && active.source === 'email') {
        if (res.emailSent) showToast(tr('已沿原邮件线程发送回复'));
        else if (res.emailError) showToast(tr('工单已保存，但邮件发送失败：{0}', res.emailError), 'err');
      }
      void loadQueue();
      return true;
    } catch (x) {
      showToast(x instanceof ApiError ? x.message : tr('发送失败'), 'err');
      return false;
    } finally {
      setSending(false);
    }
  }

  async function sendReply(e?: React.FormEvent) {
    e?.preventDefault();
    const sent = replyText;
    if (await sendContent(sent, isInternal)) {
      setReplyText(now => (now === sent ? '' : now)); // 发送期间又输入的内容保留
    }
  }

  async function handleDirectSendTemplate(tpl: QuickReply) {
    const { text, missing } = resolveTemplate(tpl.content, autoVars);
    if (missing.length > 0) {
      setFillTpl(tpl);
      return;
    }
    if (await sendContent(text, false)) {
      if (replyText.startsWith('/')) setReplyText('');
      setTplPanelOpen(false);
      showToast(tr('已发送话术「{0}」', tpl.title));
    }
  }

  function handleInsertTemplate(tpl: QuickReply) {
    const { text } = resolveTemplate(tpl.content, autoVars);
    setReplyText(prev => {
      if (!prev || prev.startsWith('/')) return text;
      return prev + '\n' + text;
    });
    setTplPanelOpen(false);
  }

  async function claimTicket() {
    if (!active) return;
    try {
      const res = await deskApi<{ ticket: TicketRow; messages: MsgRow[] }>(`/support-desk/tickets/${active.id}/claim`, 'POST');
      showThread(active.id, ++seq.current, res.ticket, res.messages ?? []);
      showToast(tr('已接入该会话'));
      void loadQueue();
    } catch (x) {
      showToast(x instanceof ApiError ? x.message : tr('认领失败'), 'err');
    }
  }

  async function patchTicket(patch: Record<string, any>) {
    if (!active) return;
    try {
      const res = await deskApi<{ ticket: TicketRow; messages: MsgRow[] }>(`/support-desk/tickets/${active.id}`, 'PATCH', patch);
      showThread(active.id, ++seq.current, res.ticket, res.messages ?? []);
      void loadQueue();
    } catch (x) {
      showToast(x instanceof ApiError ? x.message : tr('操作失败'), 'err');
    }
  }

  if (booting) return <div className="h-full bg-[var(--lx-bg)]" />;

  // 未登录：独立客服账号登录页
  if (!agent) {
    return (
      <div className="min-h-full grid place-items-center p-6 bg-[var(--lx-bg)]">
        <form
          onSubmit={doLogin}
          className="w-full max-w-[380px] p-7 rounded-2xl border border-[var(--lx-border)] bg-[var(--lx-surface)] flex flex-col gap-4"
        >
          <div className="flex flex-col items-center gap-2 mb-1">
            <Brand name={brandName} logoUrl={logoUrl} size="lg" />
            <span className="inline-flex items-center gap-1.5 px-2.5 py-0.5 rounded-full text-xs font-medium bg-[color-mix(in_srgb,var(--lx-accent)_12%,transparent)] text-[var(--lx-accent)]">
              <Headphones size={12} />{tr('独立客服专管工作台')}</span>
          </div>
          <p className="text-xs text-[var(--lx-text-2)] text-center leading-relaxed -mt-1">{tr('客服账号独立于普通用户账号，由平台管理员在控制台创建并下发细粒度操作权限。')}</p>
          <label className={lbl}>{tr('客服登录账号')}<input
              className={fieldCls}
              style={fieldStyle}
              value={username}
              onChange={e => setUsername(e.target.value)}
              placeholder={tr('如 kf01')}
              autoComplete="username"
              required
            />
          </label>
          <label className={lbl}>{tr('密码')}<input
              type="password"
              className={fieldCls}
              style={fieldStyle}
              value={password}
              onChange={e => setPassword(e.target.value)}
              autoComplete="current-password"
              required
            />
          </label>
          {loginErr && (
            <div className="text-xs text-[var(--lx-danger)]" role="alert">
              {loginErr}
            </div>
          )}
          <Button type="submit" variant="primary" className="h-10 mt-1" disabled={loginBusy}>
            {loginBusy ? tr('登录中…') : tr('进入客服工作台')}
          </Button>
          <a href="/app/" className="text-xs text-center text-[var(--lx-text-3)] hover:text-[var(--lx-text)]">{tr('返回普通用户端')}</a>
        </form>
      </div>
    );
  }

  return (
    <div className="h-full flex flex-col bg-[var(--lx-bg)] overflow-hidden">
      {/* 顶栏 */}
      <header className="h-13 px-4 border-b border-[var(--lx-border)] bg-[var(--lx-sidebar)] flex items-center gap-3 shrink-0">
        <div className="flex items-center gap-2 min-w-0">
          <Headphones size={18} className="text-[var(--lx-accent)] shrink-0" />
          <span className="lx-serif text-[17px] text-[var(--lx-text)] truncate">{brandName}{tr(' · 客服专管台')}</span>
        </div>
        <div className="flex-1" />
        <label className="inline-flex items-center gap-2 text-xs text-[var(--lx-text-2)] cursor-pointer select-none">
          <span
            className={cx(
              'w-2 h-2 rounded-full',
              agent.online ? 'bg-[#16A34A]' : 'bg-[var(--lx-text-3)]',
            )}
          />
          <span>{agent.online ? tr('在线接单') : tr('暂离')}</span>
          <Switch
            label={tr('在线状态')}
            checked={agent.online}
            onChange={async v => {
              try {
                await deskApi('/support-desk/me/status', 'PATCH', { online: v });
                setAgent(a => (a ? { ...a, online: v } : a));
              } catch (e) {
                showToast(e instanceof ApiError ? e.message : tr('切换失败'), 'err');
              }
            }}
          />
        </label>
        <button
          type="button"
          onClick={() => setAvatarModal(true)}
          title={agent.pendingAvatarUrl ? tr('更换头像（有待审批的新头像）') : tr('更换客服头像')}
          className="inline-flex items-center gap-1.5 h-8 pl-1 pr-2 rounded-full border border-[var(--lx-border)] bg-[var(--lx-surface)] text-xs text-[var(--lx-text-2)] hover:text-[var(--lx-text)] hover:border-[var(--lx-accent)] transition-colors"
        >
          <AgentAvatar src={agent.avatarUrl} name={agent.displayName} size={24} pending={!!agent.pendingAvatarUrl} />
          <Camera size={12} className="text-[var(--lx-text-3)]" />
          <span className="max-sm:hidden">{agent.pendingAvatarUrl ? tr('头像待审') : tr('头像')}</span>
        </button>
        <button
          type="button"
          onClick={() => setPermsModal(true)}
          className="inline-flex items-center gap-1.5 h-8 px-2.5 rounded-lg text-xs border border-[var(--lx-border)] bg-[var(--lx-surface)] text-[var(--lx-text-2)] hover:text-[var(--lx-text)]"
        >
          <ShieldCheck size={13} className="text-[var(--lx-accent)]" />
          {agent.displayName}{tr('（')}{agent.permissions.length}{tr(' 项权限）')}</button>
        <button
          type="button"
          onClick={() => setPwModal(true)}
          title={tr('修改密码')}
          className="h-8 px-2 rounded-lg text-xs text-[var(--lx-text-2)] hover:bg-[var(--lx-hover)]"
        >
          <Lock size={14} />
        </button>
        {!embedded && (
          <button
            type="button"
            onClick={async () => {
              try {
                await deskApi('/support-desk/me/status', 'PATCH', { online: false });
              } catch {}
              setDeskToken(null);
              setAgent(null);
              wanted.current = '';
              setActive(null);
              setMessages([]);
              setWork({});
              onSessionEnd?.();
            }}
            title={tr('退出登录')}
            className="h-8 px-2 rounded-lg text-xs text-[var(--lx-text-2)] hover:text-[var(--lx-danger)] hover:bg-[var(--lx-hover)]"
          >
            <LogOut size={14} />
          </button>
        )}
      </header>

      {/* 三栏主工作台 */}
      <div className="flex-1 min-h-0 flex overflow-hidden">
        {/* 左栏：工单队列 */}
        <aside className="w-[300px] max-lg:w-[250px] border-r border-[var(--lx-border)] bg-[var(--lx-sidebar)] flex flex-col shrink-0">
          <div className="p-2.5 border-b border-[var(--lx-border)] flex flex-col gap-2">
            <div className="grid grid-cols-4 gap-1 bg-[var(--lx-bg)] p-1 rounded-lg border border-[var(--lx-border)] text-[11.5px]">
              {(
                [
                  ['waiting', tr('待接入'), counts.waiting],
                  ['mine', tr('我的'), counts.mine],
                  ['ai', tr('AI 中'), counts.ai],
                  ['resolved', tr('已结'), counts.resolved],
                ] as const
              ).map(([k, label, n]) => (
                <button
                  key={k}
                  type="button"
                  onClick={() => setScope(k)}
                  className={cx(
                    'py-1.5 rounded-md transition-colors tabular-nums flex flex-col items-center leading-tight',
                    scope === k
                      ? 'bg-[var(--lx-surface)] text-[var(--lx-text)] font-medium shadow-xs'
                      : 'text-[var(--lx-text-2)] hover:text-[var(--lx-text)]',
                  )}
                >
                  <span>{label}</span>
                  <span
                    className={cx(
                      'text-[10.5px] mt-0.5',
                      k === 'waiting' && n > 0 ? 'text-[var(--lx-accent)] font-semibold' : 'text-[var(--lx-text-3)]',
                    )}
                  >
                    {n}
                  </span>
                </button>
              ))}
            </div>
            <div className="flex gap-1.5">
              <div className="relative flex-1">
                <Search size={13} className="absolute left-2.5 top-1/2 -translate-y-1/2 text-[var(--lx-text-3)]" />
                <input
                  value={q}
                  onChange={e => setQ(e.target.value)}
                  placeholder={tr('搜邮箱 / 工单号 / 主题')}
                  className={`${fieldCls} pl-8 text-xs`}
                  style={{ ...fieldStyle, height: 30 }}
                />
              </div>
              <select
                value={queueFilter}
                onChange={e => setQueueFilter(e.target.value)}
                aria-label={tr('筛选队列')}
                className={`${fieldCls} text-[11.5px] px-1.5`}
                style={{ ...fieldStyle, height: 30, width: 92 }}
              >
                <option value="all">{tr('全队列')}</option>
                {Object.entries(QUEUE_LABELS).map(([k, l]) => <option key={k} value={k}>{l}</option>)}
              </select>
            </div>
          </div>

          <div className="flex-1 overflow-y-auto p-2 flex flex-col gap-1.5">
            {tickets.map(t => {
              const selected = active?.id === t.id;
              return (
                <button
                  key={t.id}
                  type="button"
                  onClick={() => openTicket(t)}
                  className={cx(
                    'text-left p-2.5 rounded-xl border transition-colors flex flex-col gap-1',
                    selected
                      ? 'bg-[var(--lx-surface)] border-[color-mix(in_srgb,var(--lx-accent)_45%,var(--lx-border))]'
                      : 'bg-transparent border-transparent hover:bg-[var(--lx-hover)]',
                  )}
                >
                  <div className="flex items-center justify-between gap-1.5">
                    <span className="text-[13px] font-medium text-[var(--lx-text)] truncate">
                      #{t.ticketNo} {t.userEmail || t.guestEmail || t.guestName || tr('访客')}
                    </span>
                    {t.unreadForAgent > 0 && (
                      <span className="min-w-[16px] h-4 px-1 rounded-full bg-[var(--lx-accent)] text-white text-[10px] font-semibold grid place-items-center tabular-nums">
                        {t.unreadForAgent}
                      </span>
                    )}
                  </div>
                  <div className="text-xs text-[var(--lx-text-2)] truncate">{t.lastMessagePreview || t.subject}</div>
                  <div className="flex items-center justify-between gap-1 text-[10.5px] text-[var(--lx-text-3)] mt-0.5 flex-wrap">
                    <span className="inline-flex items-center gap-1 flex-wrap">
                      {t.source === 'email' && (
                        <span className="inline-flex items-center gap-0.5 px-1.5 py-0.2 rounded bg-[color-mix(in_srgb,var(--lx-accent)_12%,transparent)] text-[var(--lx-accent)] font-medium">
                          <Mail size={9} />{tr('邮件')}
                        </span>
                      )}
                      {t.automationStatus && AUTO_STATUS_META[t.automationStatus] ? (
                        <span className={cx('px-1.5 py-0.2 rounded font-medium', AUTO_STATUS_META[t.automationStatus].cls)}>
                          {AUTO_STATUS_META[t.automationStatus].label}
                        </span>
                      ) : t.status === 'waiting_human' ? (
                        <span className="text-[var(--lx-accent)] font-medium">{tr('等待人工')}</span>
                      ) : t.handlerMode === 'ai' ? (
                        <span>{tr('AI 接待')}</span>
                      ) : (
                        <span>{t.assignedAgentName || tr('人工')}</span>
                      )}
                      {t.queue && t.queue !== 'general' && (
                        <span className="px-1.5 py-0.2 rounded bg-[var(--lx-hover)] text-[var(--lx-text-2)]">{QUEUE_LABELS[t.queue] ?? t.queue}</span>
                      )}
                    </span>
                    <span className="tabular-nums">{fmtShort(t.lastMessageAt)}</span>
                  </div>
                </button>
              );
            })}
            {tickets.length === 0 && (
              <div className="py-10 text-center text-xs text-[var(--lx-text-3)]">{tr('当前队列为空')}</div>
            )}
          </div>
        </aside>

        {/* 中栏：实时会话流 */}
        <section className="flex-1 min-w-0 flex flex-col bg-[var(--lx-bg)]">
          {!active ? (
            <div className="flex-1 grid place-items-center text-sm text-[var(--lx-text-3)] p-6">{tr('从左侧选择一条客户会话开始处理')}</div>
          ) : (
            <>
              {/* 会话操作条 */}
              <div className="px-4 py-2.5 border-b border-[var(--lx-border)] bg-[var(--lx-surface)] flex flex-wrap items-center gap-2 shrink-0">
                <div className="min-w-0 mr-2">
                  <div className="flex items-center gap-1.5 flex-wrap">
                    <span className="text-[14px] font-medium text-[var(--lx-text)] truncate">
                      #{active.ticketNo} {active.subject}
                    </span>
                    {active.source === 'email' && (
                      <span className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded-md text-[10.5px] font-medium bg-[color-mix(in_srgb,var(--lx-accent)_12%,transparent)] text-[var(--lx-accent)]">
                        <Mail size={10} />{tr('邮件线程')}
                      </span>
                    )}
                    {active.automationStatus && AUTO_STATUS_META[active.automationStatus] && (
                      <span className={cx('px-1.5 py-0.5 rounded-md text-[10.5px] font-medium', AUTO_STATUS_META[active.automationStatus].cls)}>
                        {AUTO_STATUS_META[active.automationStatus].label}
                      </span>
                    )}
                    {active.queue && (
                      <span className="px-1.5 py-0.5 rounded-md text-[10.5px] bg-[var(--lx-hover)] text-[var(--lx-text-2)]">
                        {QUEUE_LABELS[active.queue] ?? active.queue}
                      </span>
                    )}
                  </div>
                  <div className="text-[11.5px] text-[var(--lx-text-3)]">
                    {active.userEmail || active.guestEmail || active.emailFrom || tr('匿名访客')}{tr(' · 来源 ')}{active.source} ·{' '}
                    {active.handlerMode === 'ai' ? tr('AI 自动回复中') : tr('人工负责：{0}', active.assignedAgentName || tr('待认领'))}
                    {active.intent ? ` · ${tr('意图')}: ${active.intent} (${Math.round((active.intentConfidence ?? 0) * 100)}%)` : ''}
                  </div>
                </div>
                <div className="flex-1" />
                {has('ticket:assign') && (
                  <select
                    className={fieldCls}
                    style={{ ...fieldStyle, height: 30, width: 108, fontSize: 12 }}
                    value={active.queue || 'general'}
                    aria-label={tr('分配队列')}
                    onChange={e => void patchTicket({ queue: e.target.value })}
                  >
                    {Object.entries(QUEUE_LABELS).map(([k, l]) => <option key={k} value={k}>{l}</option>)}
                  </select>
                )}
                {has('ticket:assign') && active.assignedAgentId !== agent.id && (
                  <Button size="sm" variant="primary" onClick={claimTicket}>
                    <UserCheck size={13} />{tr('认领接管')}</Button>
                )}
                {has('ticket:ai_toggle') && (
                  <Button
                    size="sm"
                    variant="quiet"
                    onClick={() => void patchTicket({ handlerMode: active.handlerMode === 'ai' ? 'human' : 'ai' })}
                  >
                    <Bot size={13} />
                    {active.handlerMode === 'ai' ? tr('切为人工') : tr('交回 AI')}
                  </Button>
                )}
                {has('ticket:assign') && agents.length > 1 && (
                  <select
                    className={fieldCls}
                    style={{ ...fieldStyle, height: 30, width: 118, fontSize: 12 }}
                    value=""
                    aria-label={tr('转派坐席')}
                    onChange={e => {
                      if (e.target.value) void patchTicket({ assignedAgentId: e.target.value });
                    }}
                  >
                    <option value="">{tr('转派给…')}</option>
                    {agents
                      .filter(x => x.id !== active.assignedAgentId)
                      .map(x => (
                        <option key={x.id} value={x.id}>
                          {x.displayName} {x.online ? '●' : ''}
                        </option>
                      ))}
                  </select>
                )}
                {has('ticket:assign') && (
                  <Button
                    size="sm"
                    onClick={() =>
                      void patchTicket({ status: active.status === 'resolved' || active.status === 'closed' ? 'open' : 'resolved' })
                    }
                  >
                    <CheckCircle2 size={13} />
                    {active.status === 'resolved' || active.status === 'closed' ? tr('重新打开') : tr('标记解决')}
                  </Button>
                )}
              </div>

              {active.handoffSummary && (
                <div className="px-4 py-2 border-b border-[var(--lx-border)] bg-[color-mix(in_srgb,var(--lx-accent)_7%,var(--lx-surface))] text-xs text-[var(--lx-text)] flex items-start gap-2">
                  <Bot size={14} className="text-[var(--lx-accent)] shrink-0 mt-0.5" />
                  <div>
                    <span className="font-medium text-[var(--lx-accent)]">{tr('AI 转人工交接摘要：')}</span>
                    <span>{active.handoffSummary}</span>
                  </div>
                </div>
              )}

              {/* 消息区 */}
              <div className="flex-1 overflow-y-auto p-4 flex flex-col gap-3">
                {messages.map(m => {
                  if (m.senderType === 'system') {
                    return (
                      <div key={m.id} className="text-center text-xs text-[var(--lx-text-3)] py-1">
                        {m.content} {m.internalNote ? tr('（内部记录）') : ''} · {fmtShort(m.createdAt)}
                      </div>
                    );
                  }
                  const isCustomer = m.senderType === 'user' || m.senderType === 'guest';
                  const msgAvatar = m.senderType === 'agent' ? (m.senderAvatarUrl || (m.senderName === agent.displayName ? agent.avatarUrl : '')) : '';
                  return (
                    <div key={m.id} className={cx('flex flex-col gap-1', isCustomer ? 'items-start' : 'items-end')}>
                      <div className="text-[11px] text-[var(--lx-text-3)] px-1 flex items-center gap-1.5">
                        {m.senderType === 'agent' && <AgentAvatar src={msgAvatar} name={m.senderName} size={18} />}
                        {m.senderType === 'ai' && <Bot size={12} className="text-[var(--lx-accent)]" />}
                        <span>{m.senderName || m.senderType}</span>
                        {m.internalNote && (
                          <span className="px-1.5 py-0.2 rounded bg-[color-mix(in_srgb,#D97706_15%,transparent)] text-[#B45309] dark:text-[#FBBF24] font-medium">{tr('仅客服可见备注')}</span>
                        )}
                        <span className="tabular-nums">{fmtShort(m.createdAt)}</span>
                      </div>
                      {m.toolActions && m.toolActions.length > 0 && (
                        <div className="flex flex-col gap-1 max-w-[78%]">
                          {m.toolActions.map((ta, i) => (
                            <div
                              key={i}
                              className="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-lg text-[11px] border border-[var(--lx-border)] bg-[var(--lx-surface)] text-[var(--lx-text-2)]"
                            >
                              <Wrench size={11} className="text-[var(--lx-accent)]" />
                              <b className="font-medium text-[var(--lx-text)]">{ta.label}</b>{tr('：')}{ta.summary}
                            </div>
                          ))}
                        </div>
                      )}
                      <div
                        className={cx(
                          'max-w-[78%] rounded-2xl px-3.5 py-2.5 text-[13.5px] leading-relaxed whitespace-pre-wrap break-words',
                          m.internalNote
                            ? 'bg-[color-mix(in_srgb,#D97706_10%,var(--lx-surface))] border border-dashed border-[#D97706]/50 text-[var(--lx-text)]'
                            : isCustomer
                              ? 'bg-[var(--lx-surface)] border border-[var(--lx-border)] text-[var(--lx-text)] rounded-bl-md'
                              : m.senderType === 'ai'
                                ? 'bg-[var(--lx-hover)] text-[var(--lx-text)] rounded-br-md'
                                : 'bg-[var(--lx-accent)] text-white rounded-br-md',
                        )}
                      >
                        {m.content}
                      </div>
                      {m.emailAttachments && m.emailAttachments.length > 0 && (
                        <div className="flex flex-wrap gap-1.5 max-w-[78%]">
                          {m.emailAttachments.map((att, idx) => (
                            att.url && !att.filtered ? (
                              <a key={idx} href={att.url} target="_blank" rel="noopener noreferrer" className="inline-flex items-center gap-1 px-2 py-0.5 rounded-md text-[11px] bg-[var(--lx-surface)] border border-[var(--lx-border)] text-[var(--lx-link)] hover:underline">
                                <Paperclip size={10} />{att.filename}
                              </a>
                            ) : (
                              <span key={idx} className="inline-flex items-center gap-1 px-2 py-0.5 rounded-md text-[11px] bg-[var(--lx-card)] border border-[var(--lx-border)] text-[var(--lx-text-3)]">
                                <Paperclip size={10} />{att.filename}{att.filtered ? ` (${tr('大附件已过滤')})` : ''}
                              </span>
                            )
                          ))}
                        </div>
                      )}
                    </div>
                  );
                })}
                <div ref={msgEndRef} />
              </div>

              {/* 回复编辑器 + 话术模板面板 */}
              {has('ticket:reply') ? (
                <form onSubmit={sendReply} className="p-3 border-t border-[var(--lx-border)] bg-[var(--lx-surface)] flex flex-col gap-2 shrink-0">
                  {active.source === 'email' && !isInternal && (
                    <div className="flex items-center gap-1.5 text-[11px] text-[var(--lx-text-2)] bg-[var(--lx-card)] px-2.5 py-1 rounded-lg border border-[var(--lx-border)]">
                      <Mail size={12} className="text-[var(--lx-accent)] shrink-0" />
                      <span>{tr('公开回复将通过 support@lunariscloud.com 沿原邮件线程发送至 {0}', active.emailFrom || active.guestEmail || active.userEmail)}</span>
                    </div>
                  )}
                  {/* 可展开话术模板面板（点击「话术模板」或输入 / 自动展开） */}
                  {(tplPanelOpen || (replyText.startsWith('/') && !replyText.includes(' ') && quickReplies.length > 0)) && (
                    <div className="rounded-xl border border-[var(--lx-border-strong)] bg-[var(--lx-bg)] p-2.5 flex flex-col gap-2 max-h-[250px]">
                      <div className="flex flex-wrap items-center gap-1.5">
                        <div className="flex flex-wrap gap-1 flex-1 min-w-0">
                          {([['all', tr('全部')], ...SUPPORT_CATS] as [string, string][]).map(([k, label]) => (
                            <button
                              key={k}
                              type="button"
                              onClick={() => setTplCat(k)}
                              className={cx(
                                'px-2 h-6 rounded-md text-[11px] transition-colors',
                                tplCat === k
                                  ? 'bg-[var(--lx-text)] text-[var(--lx-bg)] font-medium'
                                  : 'text-[var(--lx-text-2)] hover:bg-[var(--lx-hover)]',
                              )}
                            >
                              {label}
                            </button>
                          ))}
                        </div>
                        <div className="relative w-40">
                          <Search size={12} className="absolute left-2 top-1/2 -translate-y-1/2 text-[var(--lx-text-3)]" />
                          <input
                            value={tplQuery}
                            onChange={e => setTplQuery(e.target.value)}
                            placeholder={tr('搜标题 / /命令')}
                            className={`${fieldCls} pl-6 text-[11.5px]`}
                            style={{ ...fieldStyle, height: 26 }}
                          />
                        </div>
                        <button
                          type="button"
                          aria-label={tr('收起话术模板')}
                          onClick={() => setTplPanelOpen(false)}
                          className="p-1 rounded text-[var(--lx-text-3)] hover:text-[var(--lx-text)] hover:bg-[var(--lx-hover)]"
                        >
                          <X size={13} />
                        </button>
                      </div>

                      <div className="overflow-y-auto flex flex-col gap-1.5 pr-0.5">
                        {filteredTemplates.map(tpl => {
                          const { text, missing } = resolveTemplate(tpl.content, autoVars);
                          const allVars = extractTemplateVars(tpl.content);
                          return (
                            <div
                              key={tpl.id}
                              className="p-2 rounded-lg border border-[var(--lx-border)] bg-[var(--lx-surface)] hover:border-[color-mix(in_srgb,var(--lx-accent)_40%,var(--lx-border))] transition-colors flex items-start justify-between gap-2.5"
                            >
                              <div className="min-w-0 flex-1">
                                <div className="flex items-center gap-1.5 flex-wrap">
                                  <span className="text-xs font-medium text-[var(--lx-text)]">{tpl.title}</span>
                                  {tpl.shortcut && (
                                    <code className="px-1.5 py-0.2 rounded bg-[var(--lx-hover)] text-[10.5px] font-mono text-[var(--lx-text-2)]">
                                      {tpl.shortcut}
                                    </code>
                                  )}
                                  {missing.length === 0 ? (
                                    <span className="text-[10px] px-1.5 py-0.2 rounded bg-[color-mix(in_srgb,#16A34A_12%,transparent)] text-[#15803D] dark:text-[#4ADE80]">{tr('可直接发送')}</span>
                                  ) : (
                                    <span className="text-[10px] px-1.5 py-0.2 rounded bg-[color-mix(in_srgb,#D97706_12%,transparent)] text-[#B45309] dark:text-[#FBBF24]">{tr('需填 ')}{missing.length}{tr(' 项')}</span>
                                  )}
                                </div>
                                <div className="text-[11.5px] text-[var(--lx-text-2)] mt-0.5 line-clamp-2 leading-snug">{text}</div>
                              </div>
                              <div className="flex items-center gap-1 shrink-0 pt-0.5">
                                <button
                                  type="button"
                                  disabled={sending}
                                  onClick={() => void handleDirectSendTemplate(tpl)}
                                  className="inline-flex items-center gap-1 h-7 px-2 rounded-md text-[11px] font-medium bg-[var(--lx-accent)] text-white hover:opacity-90 transition-opacity"
                                >
                                  <Send size={11} />
                                  {missing.length > 0 ? tr('填参发送') : tr('直接发送')}
                                </button>
                                {allVars.length > 0 && missing.length === 0 && (
                                  <button
                                    type="button"
                                    title={tr('手动微调变量后再发送')}
                                    onClick={() => setFillTpl(tpl)}
                                    className="inline-flex items-center justify-center h-7 w-7 rounded-md border border-[var(--lx-border-strong)] text-[var(--lx-text-2)] hover:text-[var(--lx-text)] hover:bg-[var(--lx-hover)]"
                                  >
                                    <SlidersHorizontal size={12} />
                                  </button>
                                )}
                                <button
                                  type="button"
                                  onClick={() => handleInsertTemplate(tpl)}
                                  className="inline-flex items-center h-7 px-2 rounded-md text-[11px] border border-[var(--lx-border-strong)] text-[var(--lx-text-2)] hover:text-[var(--lx-text)] hover:bg-[var(--lx-hover)]"
                                >{tr('填入')}</button>
                              </div>
                            </div>
                          );
                        })}
                        {filteredTemplates.length === 0 && (
                          <div className="py-4 text-center text-xs text-[var(--lx-text-3)]">{tr('没有匹配的话术模板')}</div>
                        )}
                      </div>
                    </div>
                  )}

                  <div className="flex flex-wrap items-center gap-2 text-xs">
                    <div className="inline-flex p-0.5 rounded-lg bg-[var(--lx-hover)]">
                      <button
                        type="button"
                        onClick={() => setIsInternal(false)}
                        className={cx(
                          'px-2.5 py-1 rounded-md transition-colors',
                          !isInternal ? 'bg-[var(--lx-surface)] text-[var(--lx-text)] font-medium shadow-xs' : 'text-[var(--lx-text-2)]',
                        )}
                      >{tr('回复用户')}</button>
                      <button
                        type="button"
                        onClick={() => setIsInternal(true)}
                        className={cx(
                          'px-2.5 py-1 rounded-md transition-colors',
                          isInternal ? 'bg-[#D97706] text-white font-medium' : 'text-[var(--lx-text-2)]',
                        )}
                      >{tr('内部备注（用户不可见）')}</button>
                    </div>
                    <button
                      type="button"
                      onClick={() => setTplPanelOpen(v => !v)}
                      className={cx(
                        'inline-flex items-center gap-1.5 h-7 px-2.5 rounded-lg border text-xs transition-colors',
                        tplPanelOpen
                          ? 'border-[var(--lx-accent)] bg-[color-mix(in_srgb,var(--lx-accent)_10%,var(--lx-surface))] text-[var(--lx-accent)] font-medium'
                          : 'border-[var(--lx-border-strong)] text-[var(--lx-text-2)] hover:text-[var(--lx-text)] hover:bg-[var(--lx-hover)]',
                      )}
                    >
                      <BookOpenText size={13} />{tr('话术模板（')}{quickReplies.length}{tr('）')}
                    </button>
                    <span className="text-[11px] text-[var(--lx-text-3)] max-sm:hidden">{tr('输入 ')}<code className="font-mono">/</code>{tr(' 也可快速检索')}</span>
                    <div className="flex-1" />
                    {has('kb:manage') && (
                      <button
                        type="button"
                        onClick={() => setQrModal(true)}
                        className="text-xs text-[var(--lx-text-2)] hover:text-[var(--lx-text)] underline underline-offset-2"
                      >{tr('管理模板')}</button>
                    )}
                  </div>
                  <div className="flex items-end gap-2">
                    <textarea
                      rows={2}
                      value={replyText}
                      onChange={e => setReplyText(e.target.value)}
                      placeholder={isInternal ? tr('记录仅客服团队可见的交接备注…') : tr('输入回复内容，输入 / 检索话术模板（Ctrl+Enter 发送）…')}
                      className={`${fieldCls} h-auto p-2.5 text-sm resize-none flex-1`}
                      style={fieldStyle}
                      onKeyDown={e => {
                        if (e.key === 'Enter' && (e.ctrlKey || e.metaKey)) {
                          e.preventDefault();
                          void sendReply();
                        }
                      }}
                    />
                    <Button type="submit" variant="primary" disabled={sending || !replyText.trim()} className="h-10 px-4">
                      <Send size={14} />{tr('发送')}</Button>
                  </div>
                </form>
              ) : (
                <div className="p-3 border-t border-[var(--lx-border)] text-xs text-[var(--lx-text-3)] text-center">{tr('当前账号无回复权限（ticket:reply）')}</div>
              )}
            </>
          )}
        </section>

        {/* 右栏：客户 360° 档案与授权处置操作 */}
        <aside className="w-[340px] max-xl:w-[300px] max-md:hidden border-l border-[var(--lx-border)] bg-[var(--lx-sidebar)] overflow-y-auto p-3.5 flex flex-col gap-3.5 shrink-0">
          {!active ? (
            <div className="text-xs text-[var(--lx-text-3)] py-8 text-center">{tr('选中工单后显示客户档案与授权操作')}</div>
          ) : !active.userId ? (
            <div className="p-3.5 rounded-xl border border-[var(--lx-border)] bg-[var(--lx-surface)] text-xs flex flex-col gap-2">
              <div className="font-medium text-sm text-[var(--lx-text)]">{tr('未登录访客会话')}</div>
              <div className="text-[var(--lx-text-2)]">{tr('称呼：')}{active.guestName || tr('访客')}</div>
              <div className="text-[var(--lx-text-2)]">{tr('留资邮箱：')}{active.guestEmail || tr('未填写')}</div>
              <div className="text-[var(--lx-text-3)]">{tr('访客未关联平台账号，如需修改账号或订单请引导其提供注册邮箱并在后台核实。')}</div>
            </div>
          ) : (
            <>
              {/* 客户基本信息（user:read） */}
              {has('user:read') && userCtx?.user ? (
                <div className="p-3.5 rounded-xl border border-[var(--lx-border)] bg-[var(--lx-surface)] flex flex-col gap-2.5 text-xs">
                  <div className="flex items-start justify-between gap-2">
                    <div className="min-w-0">
                      <div className="font-medium text-sm text-[var(--lx-text)] truncate">{userCtx.user.email}</div>
                      {userCtx.user.displayName && <div className="text-[var(--lx-text-3)]">{userCtx.user.displayName}</div>}
                    </div>
                    <span
                      className={cx(
                        'px-2 py-0.5 rounded text-[11px] shrink-0 font-medium',
                        userCtx.user.status === 'active'
                          ? 'bg-[color-mix(in_srgb,#16A34A_12%,transparent)] text-[#15803D] dark:text-[#4ADE80]'
                          : 'bg-[color-mix(in_srgb,var(--lx-danger)_12%,transparent)] text-[var(--lx-danger)]',
                      )}
                    >
                      {userCtx.user.status === 'active' ? tr('正常') : userCtx.user.status === 'pending' ? tr('待审核') : tr('已停用')}
                    </span>
                  </div>

                  <div className="grid grid-cols-2 gap-2 pt-2 border-t border-[var(--lx-border)] tabular-nums">
                    <div>
                      <div className="text-[var(--lx-text-3)]">{tr('当前套餐')}</div>
                      <div className="font-medium text-[var(--lx-text)] mt-0.5">{userCtx.user.plan?.name || tr('无套餐')}</div>
                      {userCtx.user.plan?.endsAt && (
                        <div className="text-[10.5px] text-[var(--lx-text-3)]">{tr('至 ')}{fmtShort(userCtx.user.plan.endsAt)}</div>
                      )}
                    </div>
                    <div>
                      <div className="text-[var(--lx-text-3)]">{tr('额外用量余额')}</div>
                      <div className="font-medium text-[var(--lx-text)] mt-0.5">{money(userCtx.user.balanceAmount)}</div>
                      <div className="text-[10.5px] text-[var(--lx-text-3)]">{tr('开关：')}{userCtx.user.extraUsageEnabled ? tr('已开启') : tr('未开启')}
                      </div>
                    </div>
                  </div>

                  {/* 5h / 7d 滚动窗口进度 */}
                  {userCtx.user.windows && (
                    <div className="flex flex-col gap-1.5 pt-2 border-t border-[var(--lx-border)] tabular-nums">
                      {[
                        [tr('5 小时窗口'), userCtx.user.windows.fiveHour],
                        [tr('7 天窗口'), userCtx.user.windows.sevenDay],
                      ].map(([label, w]: any) =>
                        w?.limitAmount > 0 ? (
                          <div key={label} className="flex flex-col gap-0.5">
                            <div className="flex justify-between text-[11px] text-[var(--lx-text-2)]">
                              <span>{label}</span>
                              <span>
                                {money(w.usedAmount)} / {money(w.limitAmount)} ({Math.round((w.percent || 0) * 100)}%)
                              </span>
                            </div>
                            <div className="h-1.5 rounded-full bg-[var(--lx-hover)] overflow-hidden">
                              <div
                                className={cx('h-full rounded-full', (w.percent || 0) >= 0.9 ? 'bg-[var(--lx-danger)]' : 'bg-[var(--lx-accent)]')}
                                style={{ width: `${Math.min(100, Math.round((w.percent || 0) * 100))}%` }}
                              />
                            </div>
                          </div>
                        ) : null,
                      )}
                    </div>
                  )}
                </div>
              ) : (
                <div className="p-3 rounded-xl border border-[var(--lx-border)] bg-[var(--lx-surface)] text-xs text-[var(--lx-text-3)]">{tr('未授予 `user:read` 权限，无法查看客户档案。')}</div>
              )}

              {/* 授权处置操作（严格按权限显示） */}
              <div className="p-3.5 rounded-xl border border-[var(--lx-border)] bg-[var(--lx-surface)] flex flex-col gap-2">
                <div className="text-xs font-medium text-[var(--lx-text)] flex items-center gap-1.5">
                  <Shield size={13} className="text-[var(--lx-accent)]" />{tr('人工授权处理操作')}</div>
                <div className="grid grid-cols-2 gap-1.5">
                  {has('user:reset_limits') && (
                    <Button
                      size="sm"
                      onClick={async () => {
                        if (
                          !(await confirmDialog({
                            title: tr('重置 5h / 7d 窗口限额'),
                            message: tr('立即清空 {0} 的 5 小时与 7 天滚动窗口计数？', active.userEmail),
                            confirmText: tr('确认重置'),
                          }))
                        )
                          return;
                        try {
                          await deskApi(`/support-desk/users/${active.userId}/reset-limits`, 'POST', {
                            ticketId: active.id,
                            reason: tr('工单 #') + active.ticketNo + tr(' 客服重置限额'),
                          });
                          showToast(tr('已重置 5h/7d 限额窗口'));
                          void loadUserCtx(active.userId);
                          void loadThread(active.id);
                        } catch (e) {
                          showToast(e instanceof ApiError ? e.message : tr('操作失败'), 'err');
                        }
                      }}
                    >
                      <RotateCcw size={13} />{tr('重置限额')}</Button>
                  )}
                  {has('user:adjust_credits') && (
                    <Button size="sm" onClick={() => setActionModal('credits')}>
                      <CreditCard size={13} />{tr('调整积分')}</Button>
                  )}
                  {has('user:manage_plan') && (
                    <Button size="sm" onClick={() => setActionModal('plan')}>
                      <Gift size={13} />{tr('变更套餐')}</Button>
                  )}
                  {has('code:issue_comp') && (
                    <Button size="sm" onClick={() => setActionModal('comp')}>
                      <Ticket size={13} />{tr('发补偿码')}</Button>
                  )}
                  {has('user:reset_password') && !userCtx?.user?.isAdmin && (
                    <Button
                      size="sm"
                      onClick={async () => {
                        if (
                          !(await confirmDialog({
                            title: tr('重置用户临时密码'),
                            message: tr('为 {0} 生成一次性临时密码并踢下现有会话？', active.userEmail),
                            confirmText: tr('生成临时密码'),
                            danger: true,
                          }))
                        )
                          return;
                        try {
                          const r = await deskApi<{ temporaryPassword: string }>(
                            `/support-desk/users/${active.userId}/reset-password`,
                            'POST',
                            { ticketId: active.id, reason: tr('工单 #') + active.ticketNo + tr(' 重置密码') },
                          );
                          setTempPwShown(r.temporaryPassword);
                          patchWork(active.id, () => ({ tempPw: r.temporaryPassword }));
                          void loadThread(active.id);
                        } catch (e) {
                          showToast(e instanceof ApiError ? e.message : tr('操作失败'), 'err');
                        }
                      }}
                    >
                      <KeyRound size={13} />{tr('重置密码')}</Button>
                  )}
                  {has('user:toggle_status') && userCtx?.user && !userCtx.user.isAdmin && (
                    <Button
                      size="sm"
                      onClick={async () => {
                        const nextStatus = userCtx.user.status === 'active' ? 'disabled' : 'active';
                        if (
                          !(await confirmDialog({
                            title: nextStatus === 'disabled' ? tr('停用用户账号') : tr('启用/审核通过账号'),
                            message: tr('将 {0} 的状态修改为「{1}」？', active.userEmail, nextStatus === 'active' ? tr('正常') : tr('停用')),
                            confirmText: tr('确认'),
                            danger: nextStatus === 'disabled',
                          }))
                        )
                          return;
                        try {
                          await deskApi(`/support-desk/users/${active.userId}/status`, 'POST', {
                            ticketId: active.id,
                            status: nextStatus,
                            reason: tr('工单 #') + active.ticketNo + tr(' 状态处置'),
                          });
                          showToast(tr('账号状态已更新'));
                          void loadUserCtx(active.userId);
                          void loadThread(active.id);
                        } catch (e) {
                          showToast(e instanceof ApiError ? e.message : tr('操作失败'), 'err');
                        }
                      }}
                    >
                      {userCtx.user.status === 'active' ? <UserX size={13} /> : <UserCheck size={13} />}
                      {userCtx.user.status === 'active' ? tr('停用账号') : tr('恢复/通过')}
                    </Button>
                  )}
                </div>
                {![
                  'user:reset_limits',
                  'user:adjust_credits',
                  'user:manage_plan',
                  'code:issue_comp',
                  'user:reset_password',
                  'user:toggle_status',
                ].some(has) && (
                  <div className="text-[11px] text-[var(--lx-text-3)]">{tr('当前账号仅拥有会话答疑权限，如需修改客户数据请联系管理员授权。')}</div>
                )}
              </div>

              {/* 近期订单与主动查单（user:view_orders） */}
              {has('user:view_orders') && userCtx?.orders && (
                <div className="p-3.5 rounded-xl border border-[var(--lx-border)] bg-[var(--lx-surface)] flex flex-col gap-2 text-xs">
                  <div className="font-medium text-[var(--lx-text)]">{tr('近期在线订单（')}{userCtx.orders.length}{tr('）')}</div>
                  {userCtx.orders.length === 0 ? (
                    <div className="text-[var(--lx-text-3)]">{tr('暂无在线支付订单')}</div>
                  ) : (
                    userCtx.orders.slice(0, 6).map((o: any) => (
                      <div key={o.id} className="p-2 rounded-lg bg-[var(--lx-bg)] border border-[var(--lx-border)] flex flex-col gap-1">
                        <div className="flex items-center justify-between gap-1 tabular-nums">
                          <span className="font-mono text-[11px] truncate">{o.outTradeNo}</span>
                          <span className="font-medium">{money(o.amount)}</span>
                        </div>
                        <div className="flex items-center justify-between gap-1 text-[11px] text-[var(--lx-text-3)]">
                          <span>
                            {o.status} · {fmtShort(o.createdAt)}
                          </span>
                          {has('order:sync') && o.status !== 'paid' && (
                            <button
                              type="button"
                              onClick={async () => {
                                try {
                                  const r = await deskApi<{ message: string }>(`/support-desk/orders/${o.id}/sync`, 'POST', {
                                    ticketId: active.id,
                                  });
                                  showToast(r.message || tr('查单完成'));
                                  void loadUserCtx(active.userId);
                                  void loadThread(active.id);
                                } catch (e) {
                                  showToast(e instanceof ApiError ? e.message : tr('查单失败'), 'err');
                                }
                              }}
                              className="text-[var(--lx-accent)] hover:underline font-medium"
                            >{tr('查单补发')}</button>
                          )}
                        </div>
                      </div>
                    ))
                  )}
                </div>
              )}

              {/* 近期模型调用明细（user:view_usage） */}
              {has('user:view_usage') && userCtx?.usage && (
                <div className="p-3.5 rounded-xl border border-[var(--lx-border)] bg-[var(--lx-surface)] flex flex-col gap-1.5 text-xs">
                  <div className="font-medium text-[var(--lx-text)]">{tr('近期模型调用（')}{userCtx.usage.length}{tr('）')}</div>
                  {userCtx.usage.length === 0 ? (
                    <div className="text-[var(--lx-text-3)]">{tr('暂无调用记录')}</div>
                  ) : (
                    userCtx.usage.slice(0, 8).map((u: any, idx: number) => (
                      <div key={idx} className="flex items-center justify-between gap-2 py-1 border-t border-[var(--lx-border)] first:border-t-0 tabular-nums">
                        <div className="min-w-0">
                          <div className="truncate font-mono text-[11px]">{u.model}</div>
                          <div className="text-[10.5px] text-[var(--lx-text-3)]">{fmtShort(u.createdAt)}</div>
                        </div>
                        <span className="shrink-0 text-[var(--lx-text-2)]">{money(u.costAmount)}</span>
                      </div>
                    ))
                  )}
                </div>
              )}
            </>
          )}
        </aside>
      </div>

      {/* 弹窗：我的权限明细 */}
      {permsModal && (
        <Modal title={tr('坐席权限清单 · {0}', agent.displayName)} onClose={() => setPermsModal(false)} wide>
          <div className="flex flex-col gap-3 max-h-[65vh] overflow-y-auto text-xs">
            <div className="text-[var(--lx-text-2)]">{tr('账号：')}<code className="font-mono">{agent.username}</code>{tr(' · 单次积分调整上限：')}<b>{money(caps.maxCreditAdjust)}</b>{tr(' · 单次套餐天数上限：')}<b>{caps.maxPlanDays}{tr(' 天')}</b>
            </div>
            <div className="grid grid-cols-1 md:grid-cols-2 gap-2">
              {catalog.map(p => {
                const ok = has(p.key);
                return (
                  <div
                    key={p.key}
                    className={cx(
                      'p-2.5 rounded-lg border flex items-start gap-2',
                      ok ? 'border-[color-mix(in_srgb,#16A34A_35%,var(--lx-border))] bg-[var(--lx-bg)]' : 'border-[var(--lx-border)] opacity-50',
                    )}
                  >
                    <Check size={14} className={ok ? 'text-[#16A34A] shrink-0 mt-0.5' : 'text-[var(--lx-text-3)] shrink-0 mt-0.5'} />
                    <div>
                      <div className="font-medium text-[var(--lx-text)]">
                        {p.label} <span className="text-[10px] font-mono text-[var(--lx-text-3)]">{p.key}</span>
                      </div>
                      <div className="text-[var(--lx-text-3)] mt-0.5">{p.description}</div>
                    </div>
                  </div>
                );
              })}
            </div>
          </div>
        </Modal>
      )}

      {/* 弹窗：客服自改密码 */}
      {pwModal && <ChangeDeskPasswordModal onClose={() => setPwModal(false)} />}

      {/* 弹窗：快捷话术管理 */}
      {qrModal && (
        <QuickRepliesModal
          items={quickReplies}
          onReload={() => deskApi<{ data: QuickReply[] }>('/support-desk/quick-replies').then(r => setQuickReplies(r.data ?? []))}
          onClose={() => setQrModal(false)}
        />
      )}

      {/* 弹窗：更换客服头像（支持二次元头像库 / 多风格库 / 本地上传 / 外链） */}
      {avatarModal && (
        <SupportAvatarPickerModal
          title={tr('更换我的客服头像')}
          currentUrl={agent.avatarUrl}
          pendingUrl={agent.pendingAvatarUrl}
          requireApproval={caps.avatarRequireApproval}
          fetchGallery={(style, seed) =>
            deskApi<{ styles: GalleryStyle[]; items: GalleryItem[]; error?: string }>(
              `/support-desk/avatar-gallery?style=${encodeURIComponent(style)}&seed=${encodeURIComponent(seed)}`,
            )
          }
          onUploadFile={async file => {
            const fd = new FormData();
            fd.append('file', file);
            const r = await deskUpload<{ pending?: boolean; avatarUrl?: string; pendingAvatarUrl?: string }>('/support-desk/me/avatar', fd);
            await reloadMe();
            return r;
          }}
          onSelectUrl={async url => {
            const r = await deskApi<{ pending?: boolean; avatarUrl?: string; pendingAvatarUrl?: string }>(
              '/support-desk/me/avatar/from-url',
              'POST',
              { url },
            );
            await reloadMe();
            return r;
          }}
          onClear={async pendingOnly => {
            await deskApi(`/support-desk/me/avatar${pendingOnly ? '?pendingOnly=1' : ''}`, 'DELETE');
            await reloadMe();
          }}
          onClose={() => setAvatarModal(false)}
        />
      )}

      {/* 弹窗：话术模板填参确认并一键发送 */}
      {fillTpl && (
        <TemplateFillSendModal
          template={fillTpl}
          autoVars={autoVars}
          sending={sending}
          onSend={async text => {
            if (await sendContent(text, false)) {
              if (replyText.startsWith('/')) setReplyText('');
              setFillTpl(null);
              setTplPanelOpen(false);
              showToast(tr('已发送话术「{0}」', fillTpl.title));
            }
          }}
          onInsert={text => {
            setReplyText(prev => (!prev || prev.startsWith('/') ? text : prev + '\n' + text));
            setFillTpl(null);
            setTplPanelOpen(false);
          }}
          onClose={() => setFillTpl(null)}
        />
      )}

      {/* 弹窗：调整积分 / 变更套餐 / 发补偿码 */}
      {actionModal && active && active.userId && (
        <CustomerActionModal
          kind={actionModal}
          ticket={active}
          plans={userCtx?.plans ?? []}
          caps={caps}
          onClose={() => setActionModal(null)}
          onDone={code => {
            if (code) {
              setIssuedCode(code);
              patchWork(active.id, () => ({ code }));
            }
            void loadUserCtx(active.userId);
            void loadThread(active.id);
          }}
        />
      )}

      {/* 一次性临时密码展示 */}
      {tempPwShown && (
        <Modal title={tr('已生成临时密码（仅显示这一次）')} onClose={() => setTempPwShown(null)}>
          <div className="flex flex-col gap-3 text-xs">
            <div className="text-[var(--lx-text-2)]">{tr('请安全发送给用户，用户下次登录时将被强制要求修改密码。')}</div>
            <div className="flex gap-2">
              <input readOnly value={tempPwShown} className={`${fieldCls} font-mono`} style={fieldStyle} />
              <Button onClick={() => copyText(tempPwShown)}>
                <Copy size={13} />{tr('复制')}</Button>
            </div>
          </div>
        </Modal>
      )}

      {/* 补偿兑换码展示 */}
      {issuedCode && (
        <Modal title={tr('已签发补偿兑换码（仅显示这一次）')} onClose={() => setIssuedCode(null)}>
          <div className="flex flex-col gap-3 text-xs">
            <div className="flex gap-2">
              <input readOnly value={issuedCode} className={`${fieldCls} font-mono`} style={fieldStyle} />
              <Button onClick={() => copyText(issuedCode)}>
                <Copy size={13} />{tr('复制')}</Button>
            </div>
            <div className="flex justify-end gap-2">
              <Button
                variant="primary"
                onClick={() => {
                  setReplyText(prev => (prev ? prev + '\n' : '') + tr('已为你签发补偿兑换码：{0}（可在「设置 → 套餐与账单 → 兑换码」中使用）', issuedCode));
                  setIssuedCode(null);
                }}
              >{tr('插入到回复框')}</Button>
            </div>
          </div>
        </Modal>
      )}
    </div>
  );
}

function CustomerActionModal({
  kind,
  ticket,
  plans,
  caps,
  onClose,
  onDone,
}: {
  kind: 'credits' | 'plan' | 'comp';
  ticket: TicketRow;
  plans: { id: string; name: string }[];
  caps: { maxCreditAdjust: number; maxPlanDays: number };
  onClose: () => void;
  onDone: (issuedCode?: string) => void;
}) {
  const [amount, setAmount] = useState('10');
  const [planId, setPlanId] = useState(plans[0]?.id ?? '');
  const [days, setDays] = useState('7');
  const [compKind, setCompKind] = useState<'credits' | 'plan' | 'reset'>('credits');
  const [reason, setReason] = useState('');
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState('');

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    setErr('');
    if (kind === 'credits' && !(Number(amount) && Number.isFinite(Number(amount)))) { setErr(tr('请填写不为 0 的数字，例如 10 或 -5。')); return; }
    setBusy(true);
    try {
      if (kind === 'credits') {
        await deskApi(`/support-desk/users/${ticket.userId}/adjust-credits`, 'POST', {
          ticketId: ticket.id,
          amountDelta: Number(amount),
          reason,
        });
        showToast(tr('额外用量积分已调整'));
        onDone();
      } else if (kind === 'plan') {
        await deskApi(`/support-desk/users/${ticket.userId}/plan`, 'POST', {
          ticketId: ticket.id,
          planId,
          days: Number(days),
          reason,
        });
        showToast(tr('套餐已更新'));
        onDone();
      } else {
        const res = await deskApi<{ code: string }>('/support-desk/comp-code', 'POST', {
          ticketId: ticket.id,
          userId: ticket.userId,
          kind: compKind,
          amount: Number(amount),
          planId,
          planDays: Number(days),
          reason,
        });
        onDone(res.code);
      }
      onClose();
    } catch (x) {
      setErr(x instanceof ApiError ? x.message : tr('操作失败'));
    } finally {
      setBusy(false);
    }
  }

  return (
    <Modal
      title={kind === 'credits' ? tr('调整额外用量积分') : kind === 'plan' ? tr('开通 / 延长会员套餐') : tr('签发单张补偿兑换码')}
      onClose={onClose}
    >
      <form onSubmit={submit} className="flex flex-col gap-3">
        <div className="text-xs text-[var(--lx-text-2)]">{tr('目标用户：')}{ticket.userEmail}</div>
        {kind === 'credits' && (
          <label className={lbl}>{tr('变动金额（可负，单次绝对值上限 ')}{money(caps.maxCreditAdjust)}{tr('）')}
            <input
              type="number"
              step="0.01"
              value={amount}
              onChange={e => setAmount(e.target.value)}
              className={fieldCls}
              style={fieldStyle}
              required
            />
          </label>
        )}
        {kind === 'plan' && (
          <>
            <label className={lbl}>{tr('选择套餐')}<select className={fieldCls} style={fieldStyle} value={planId} onChange={e => setPlanId(e.target.value)} required>
                {plans.map(p => (
                  <option key={p.id} value={p.id}>
                    {p.name}
                  </option>
                ))}
              </select>
            </label>
            <label className={lbl}>{tr('有效天数（上限 ')}{caps.maxPlanDays}{tr(' 天）')}<input
                type="number"
                min={1}
                max={caps.maxPlanDays}
                value={days}
                onChange={e => setDays(e.target.value)}
                className={fieldCls}
                style={fieldStyle}
                required
              />
            </label>
          </>
        )}
        {kind === 'comp' && (
          <>
            <label className={lbl}>{tr('补偿码类型')}<select
                className={fieldCls}
                style={fieldStyle}
                value={compKind}
                onChange={e => setCompKind(e.target.value as any)}
              >
                <option value="credits">{tr('额外用量积分码')}</option>
                <option value="plan">{tr('套餐激活码')}</option>
                <option value="reset">{tr('窗口重置卡')}</option>
              </select>
            </label>
            {compKind === 'credits' && (
              <label className={lbl}>{tr('面额（上限 ')}{money(caps.maxCreditAdjust)}{tr('）')}
                <input
                  type="number"
                  min={0.01}
                  max={caps.maxCreditAdjust}
                  step="0.01"
                  value={amount}
                  onChange={e => setAmount(e.target.value)}
                  className={fieldCls}
                  style={fieldStyle}
                  required
                />
              </label>
            )}
            {compKind === 'plan' && (
              <>
                <label className={lbl}>{tr('套餐')}<select className={fieldCls} style={fieldStyle} value={planId} onChange={e => setPlanId(e.target.value)} required>
                    {plans.map(p => (
                      <option key={p.id} value={p.id}>
                        {p.name}
                      </option>
                    ))}
                  </select>
                </label>
                <label className={lbl}>{tr('天数（上限 ')}{caps.maxPlanDays}{tr(' 天）')}<input
                    type="number"
                    min={1}
                    max={caps.maxPlanDays}
                    value={days}
                    onChange={e => setDays(e.target.value)}
                    className={fieldCls}
                    style={fieldStyle}
                    required
                  />
                </label>
              </>
            )}
          </>
        )}
        <label className={lbl}>{tr('操作原因（必填，记入审计日志）')}<input
            value={reason}
            onChange={e => setReason(e.target.value)}
            placeholder={tr('例如：上游超时异常补偿 / 支付延迟补偿')}
            className={fieldCls}
            style={fieldStyle}
            required
          />
        </label>
        {err && (
          <div className="text-xs text-[var(--lx-danger)]" role="alert">
            {err}
          </div>
        )}
        <div className="flex justify-end gap-2 pt-1">
          <Button onClick={onClose}>{tr('取消')}</Button>
          <Button type="submit" variant="primary" disabled={busy}>
            {busy ? tr('提交中…') : tr('确认执行')}
          </Button>
        </div>
      </form>
    </Modal>
  );
}

function ChangeDeskPasswordModal({ onClose }: { onClose: () => void }) {
  const [cur, setCur] = useState('');
  const [next, setNext] = useState('');
  const [err, setErr] = useState('');
  const [busy, setBusy] = useState(false);
  async function save(e: React.FormEvent) {
    e.preventDefault();
    setErr('');
    setBusy(true);
    try {
      const res = await deskApi<{ accessToken: string }>('/support-desk/me/password', 'POST', {
        currentPassword: cur,
        newPassword: next,
      });
      if (res.accessToken) setDeskToken(res.accessToken);
      showToast(tr('密码已更新'));
      onClose();
    } catch (x) {
      setErr(x instanceof ApiError ? x.message : tr('修改失败'));
    } finally {
      setBusy(false);
    }
  }
  return (
    <Modal title={tr('修改客服登录密码')} onClose={onClose}>
      <form onSubmit={save} className="flex flex-col gap-3">
        <label className={lbl}>{tr('当前密码')}<input type="password" className={fieldCls} style={fieldStyle} value={cur} onChange={e => setCur(e.target.value)} required />
        </label>
        <label className={lbl}>{tr('新密码（至少 8 位）')}<input type="password" minLength={8} className={fieldCls} style={fieldStyle} value={next} onChange={e => setNext(e.target.value)} required />
        </label>
        {err && <div className="text-xs text-[var(--lx-danger)]">{err}</div>}
        <div className="flex justify-end gap-2">
          <Button onClick={onClose}>{tr('取消')}</Button>
          <Button type="submit" variant="primary" disabled={busy}>{tr('保存')}</Button>
        </div>
      </form>
    </Modal>
  );
}

function TemplateFillSendModal({
  template,
  autoVars,
  sending,
  onSend,
  onInsert,
  onClose,
}: {
  template: QuickReply;
  autoVars: Record<string, string>;
  sending: boolean;
  onSend: (text: string) => Promise<void>;
  onInsert: (text: string) => void;
  onClose: () => void;
}) {
  const vars = useMemo(() => extractTemplateVars(template.content), [template.content]);
  const [vals, setVals] = useState<Record<string, string>>(() => {
    const init: Record<string, string> = {};
    for (const k of vars) init[k] = autoVars[k] ?? '';
    return init;
  });
  const { text, missing } = resolveTemplate(template.content, vals);

  return (
    <Modal title={tr('话术参数替换：{0}', template.title)} onClose={onClose} wide>
      <form
        onSubmit={e => {
          e.preventDefault();
          void onSend(text);
        }}
        className="flex flex-col gap-3.5"
      >
        <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
          {vars.map((k, idx) => {
            const isAuto = !!(autoVars[k] ?? '').trim();
            return (
              <label key={k} className={lbl}>
                <span className="flex items-center gap-1.5">
                  <span className="font-medium text-[var(--lx-text)]">{k}</span>
                  <span className="text-[10px] px-1.5 py-0.2 rounded bg-[var(--lx-hover)] text-[var(--lx-text-3)]">
                    {isAuto ? tr('已自动填充，可修改') : tr('请手动填写')}
                  </span>
                </span>
                <input
                  autoFocus={!isAuto && idx === vars.findIndex(v => !(autoVars[v] ?? '').trim())}
                  value={vals[k] ?? ''}
                  onChange={e => setVals(prev => ({ ...prev, [k]: e.target.value }))}
                  placeholder={tr('输入 {0}…', k)}
                  className={fieldCls}
                  style={{ ...fieldStyle, height: 34 }}
                />
              </label>
            );
          })}
        </div>

        <div className="p-3 rounded-xl border border-[var(--lx-border)] bg-[var(--lx-bg)] flex flex-col gap-1">
          <div className="text-[11px] font-medium text-[var(--lx-text-2)] flex items-center justify-between">
            <span>{tr('发送内容实时预览')}</span>
            {missing.length > 0 && (
              <span className="text-[#B45309] dark:text-[#FBBF24]">{tr('还有 ')}{missing.length}{tr(' 项未填：')}{missing.join(tr('、'))}</span>
            )}
          </div>
          <div className="text-sm text-[var(--lx-text)] whitespace-pre-wrap leading-relaxed">{text}</div>
        </div>

        <div className="flex justify-end gap-2">
          <Button onClick={onClose}>{tr('取消')}</Button>
          <Button type="button" onClick={() => onInsert(text)}>{tr('填入输入框')}</Button>
          <Button type="submit" variant="primary" disabled={sending || missing.length > 0}>
            <Send size={13} />
            {sending ? tr('发送中…') : tr('确认并立即发送')}
          </Button>
        </div>
      </form>
    </Modal>
  );
}

function QuickRepliesModal({ items, onReload, onClose }: { items: QuickReply[]; onReload: () => void; onClose: () => void }) {
  const [editing, setEditing] = useState<{ item?: QuickReply | null } | null>(null);
  const [restoring, setRestoring] = useState(false);

  return (
    <Modal title={tr('管理团队话术模板')} onClose={onClose} wide>
      <div className="flex flex-col gap-3 max-h-[70vh] overflow-y-auto pr-0.5">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="text-xs text-[var(--lx-text-2)]">{tr('支持 ')}{tr('{{用户昵称}}')}{tr('、')}{tr('{{订单号}}')}{tr(' 等自动或手动变量替换。')}</div>
          <div className="flex items-center gap-2">
            <Button
              size="sm"
              disabled={restoring}
              onClick={async () => {
                setRestoring(true);
                try {
                  const r = await deskApi<{ added: number }>('/support-desk/quick-replies/restore-presets', 'POST');
                  showToast(r.added > 0 ? tr('已补全 {0} 条内置预设模板', r.added) : tr('所有内置预设模板均已存在'));
                  onReload();
                } catch (e) {
                  showToast(e instanceof ApiError ? e.message : tr('操作失败'), 'err');
                } finally {
                  setRestoring(false);
                }
              }}
            >
              <RotateCcw size={13} />{tr('补全预设')}</Button>
            <Button size="sm" variant="primary" onClick={() => setEditing({ item: null })}>
              <Plus size={13} />{tr('新建模板')}</Button>
          </div>
        </div>
        <div className="flex flex-col gap-2">
          {items.map(it => (
            <div key={it.id} className="p-2.5 rounded-xl border border-[var(--lx-border)] bg-[var(--lx-bg)] flex items-start justify-between gap-2 text-xs">
              <div className="min-w-0 flex-1">
                <div className="flex items-center gap-1.5 flex-wrap">
                  <span className="font-medium text-[var(--lx-text)]">{it.title}</span>
                  {it.shortcut && (
                    <code className="px-1.5 py-0.2 rounded bg-[var(--lx-hover)] font-mono text-[10.5px] text-[var(--lx-text-2)]">
                      {it.shortcut}
                    </code>
                  )}
                  <span className="px-1.5 py-0.2 rounded bg-[var(--lx-surface)] border border-[var(--lx-border)] text-[10px] text-[var(--lx-text-3)]">
                    {SUPPORT_CAT_LABEL[it.category] || it.category}
                  </span>
                </div>
                <div className="text-[var(--lx-text-2)] mt-1 whitespace-pre-wrap leading-relaxed">{it.content}</div>
              </div>
              <div className="flex items-center gap-1 shrink-0">
                <button
                  type="button"
                  title={tr('编辑模板')}
                  onClick={() => setEditing({ item: it })}
                  className="p-1 text-[var(--lx-text-3)] hover:text-[var(--lx-text)]"
                >
                  <Pencil size={14} />
                </button>
                <button
                  type="button"
                  title={tr('删除模板')}
                  onClick={async () => {
                    if (await confirmThen({ title: tr('删除话术模板'), message: tr('删除「{0}」？', it.title), confirmText: tr('删除') }, () => deskApi(`/support-desk/quick-replies/${it.id}`, 'DELETE'))) onReload();
                  }}
                  className="p-1 text-[var(--lx-text-3)] hover:text-[var(--lx-danger)]"
                >
                  <Trash2 size={14} />
                </button>
              </div>
            </div>
          ))}
        </div>
      </div>
      {editing && (
        <TemplateEditorModal
          initial={editing.item}
          onSave={async payload => {
            if (editing.item) {
              await deskApi(`/support-desk/quick-replies/${editing.item.id}`, 'PATCH', payload);
              showToast(tr('话术模板已更新'));
            } else {
              await deskApi('/support-desk/quick-replies', 'POST', payload);
              showToast(tr('话术模板已创建'));
            }
            onReload();
          }}
          onClose={() => setEditing(null)}
        />
      )}
    </Modal>
  );
}
