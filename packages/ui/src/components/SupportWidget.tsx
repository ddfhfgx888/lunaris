// 全站可随时唤起的「联系客服」悬浮入口与对话抽屉：
//   - 登录用户：支持查看历史工单、发起咨询、默认 AI 回复（显示 AI 执行的系统查询/修改记录）、一键转人工、解决评价
//   - 未登录访客（登录页等）：通过匿名 guestToken 发起咨询并可留邮箱转人工
import { tr } from '../i18n';
import { useCallback, useEffect, useRef, useState } from 'react';
import { AnimatePresence, motion } from 'motion/react';
import { Bot, CheckCircle2, ChevronLeft, Headphones, MessageSquarePlus, Send, Star, UserRoundCheck, Wrench, X } from 'lucide-react';
import { billingOn } from '../lib/money';
import { api, ApiError, apiUrl, resolveApiUrl } from '../lib/api';
import { showToast } from '../lib/copy';
import { EASE_OUT, useEscapeLayer, useReducedMotion } from '../lib/overlay';
import { Button } from './Button';
import { cx, fieldCls, fieldStyle } from './ui';

export type SupportBoot = {
  enabled: boolean;
  guestEnabled: boolean;
  guestAiEnabled?: boolean;
  aiEnabled: boolean;
  aiRepliesBeforeHuman?: number;
  welcomeMessage: string;
  workingHoursNote: string;
  onlineAgents?: number;
};

type ToolAction = { tool: string; label: string; summary: string; ok: boolean };

type SupportMessage = {
  id: string;
  senderType: 'user' | 'guest' | 'ai' | 'agent' | 'system';
  senderName: string;
  senderAvatarUrl?: string;
  content: string;
  toolActions?: ToolAction[];
  createdAt: string;
};

type SupportTicket = {
  id: string;
  ticketNo: number;
  category: string;
  subject: string;
  status: 'open' | 'waiting_human' | 'resolved' | 'closed';
  handlerMode: 'ai' | 'human';
  assignedAgentName?: string;
  assignedAgentAvatarUrl?: string;
  lastMessagePreview: string;
  lastMessageAt: string;
  unreadForUser: number;
  rating?: number | null;
};

type OpenOpts = { category?: string; prefill?: string; source?: string };
type Listener = (opts?: OpenOpts) => void;
const listeners = new Set<Listener>();

/** 从应用任意位置（侧边栏、购买页、设置、报错横幅）一键唤起客服抽屉 */
export function openSupport(opts?: OpenOpts) {
  listeners.forEach(fn => fn(opts));
}

const CATEGORIES: [string, string][] = [
  ['general', tr('常规咨询')],
  ['billing', tr('套餐与充值')],
  ['model', tr('模型与报错')],
  ['account', tr('账号与登录')],
  ['desktop', tr('桌面端 / Agent')],
];

const GUEST_STORE_KEY = 'lx_support_guest_v1';

async function guestReq<T>(path: string, method = 'GET', body?: unknown, guestToken?: string): Promise<T> {
  const headers: Record<string, string> = { Accept: 'application/json' };
  if (body !== undefined) headers['Content-Type'] = 'application/json';
  if (guestToken) headers['X-Guest-Token'] = guestToken;
  const res = await fetch(apiUrl(path), {
    method,
    headers,
    body: body !== undefined ? JSON.stringify(body) : undefined,
  });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) throw new ApiError(res.status, data?.code ?? 'error', data?.message ?? tr('请求失败'));
  return data as T;
}

const fmtTime = (s?: string) => {
  if (!s) return '';
  const d = new Date(s);
  return `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`;
};

export function SupportWidget({
  isLoggedIn,
  config,
  brandName = 'Lunaris',
  source = 'app',
}: {
  isLoggedIn: boolean;
  config?: SupportBoot | null;
  brandName?: string;
  source?: string;
}) {
  const enabled = config ? config.enabled && (isLoggedIn || config.guestEnabled) : false;
  const [open, setOpen] = useState(source === 'help');
  const [view, setView] = useState<'list' | 'new' | 'thread'>('list');
  const [tickets, setTickets] = useState<SupportTicket[]>([]);
  const [unread, setUnread] = useState(0);
  const [active, setActive] = useState<SupportTicket | null>(null);
  const [messages, setMessages] = useState<SupportMessage[]>([]);
  const [category, setCategory] = useState('general');
  const [input, setInput] = useState('');
  const [guestEmail, setGuestEmail] = useState('');
  const [guestSession, setGuestSession] = useState<{ id: string; token: string } | null>(() => {
    if (typeof localStorage === 'undefined') return null;
    try {
      const raw = localStorage.getItem(GUEST_STORE_KEY);
      return raw ? JSON.parse(raw) : null;
    } catch {
      return null;
    }
  });
  const [sending, setSending] = useState(false);
  const [escalating, setEscalating] = useState(false);
  const [ratingOpen, setRatingOpen] = useState(false);
  const [ratingVal, setRatingVal] = useState(5);
  const [openSource, setOpenSource] = useState(source);
  const listRef = useRef<HTMLDivElement>(null);
  const reduced = useReducedMotion();

  useEscapeLayer(open, useCallback(() => setOpen(false), []));

  useEffect(() => {
    const fn: Listener = opts => {
      setOpen(true);
      if (opts?.category) setCategory(opts.category);
      if (opts?.prefill) {
        setInput(opts.prefill);
        setView('new');
      }
      if (opts?.source) setOpenSource(opts.source);
    };
    listeners.add(fn);
    return () => {
      listeners.delete(fn);
    };
  }, []);

  const loadList = useCallback(async () => {
    if (!enabled) return;
    if (isLoggedIn) {
      try {
        const res = await api<{ data: SupportTicket[]; unreadTotal: number }>('/support/tickets');
        setTickets(res.data ?? []);
        setUnread(res.unreadTotal ?? 0);
      } catch {
        // ignore background poll error
      }
    } else if (guestSession) {
      try {
        const res = await guestReq<{ ticket: SupportTicket; messages: SupportMessage[] }>(
          `/support/guest/tickets/${guestSession.id}`,
          'GET',
          undefined,
          guestSession.token,
        );
        setActive(res.ticket);
        setMessages(res.messages ?? []);
        setView('thread');
      } catch (e) {
        // 会话已过期或工单已删除：清掉本地记录，回到新建页，否则一直停在空白对话里
        if (e instanceof ApiError && [401, 403, 404].includes(e.status)) {
          try { localStorage.removeItem(GUEST_STORE_KEY); } catch { /* 存储不可用 */ }
          setGuestSession(null); setActive(null); setMessages([]); setView('new');
        }
      }
    } else {
      setView('new');
    }
  }, [enabled, isLoggedIn, guestSession]);

  const loadThread = useCallback(
    async (ticketId: string) => {
      try {
        if (isLoggedIn) {
          const res = await api<{ ticket: SupportTicket; messages: SupportMessage[] }>(`/support/tickets/${ticketId}`);
          setActive(res.ticket);
          setMessages(res.messages ?? []);
          setTickets(prev => prev.map(t => (t.id === ticketId ? { ...t, ...res.ticket, unreadForUser: 0 } : t)));
        } else if (guestSession) {
          const res = await guestReq<{ ticket: SupportTicket; messages: SupportMessage[] }>(
            `/support/guest/tickets/${guestSession.id}`,
            'GET',
            undefined,
            guestSession.token,
          );
          setActive(res.ticket);
          setMessages(res.messages ?? []);
        }
      } catch {
        // ignore poll error
      }
    },
    [isLoggedIn, guestSession],
  );

  // 打开抽屉时刷新列表或当前会话
  useEffect(() => {
    if (!open || !enabled) return;
    if (view === 'thread' && active?.id) {
      void loadThread(active.id);
    } else {
      void loadList();
    }
  }, [open, enabled, view, active?.id, loadList, loadThread]);

  // 后台每 30s 检查未读，抽屉打开且在对话中时每 3s 同步人工回复
  useEffect(() => {
    if (!enabled) return;
    if (source === 'help' && isLoggedIn && !open) {
      void loadList();
      const t = setInterval(() => void loadList(), 30_000);
      return () => clearInterval(t);
    }
    if (open && view === 'thread' && active?.id) {
      const t = setInterval(() => void loadThread(active.id), 3000);
      return () => clearInterval(t);
    }
  }, [enabled, isLoggedIn, open, view, active?.id, loadList, loadThread,source]);

  useEffect(() => {
    if (view === 'thread' && listRef.current) {
      listRef.current.scrollTop = listRef.current.scrollHeight;
    }
  }, [messages.length, view]);

  if (!enabled) return null;
  const aiFirst = !!config?.aiEnabled && (isLoggedIn || config.guestAiEnabled !== false);
  const remaining = Math.max(0, (config?.aiRepliesBeforeHuman ?? 2) -
    (view === 'thread' ? messages.filter(m => m.senderType === 'ai').length : 0));
  const human = view === 'thread' && active?.handlerMode === 'human';
  const contactHint = !human && aiFirst && remaining > 0
    ? tr('智能客服再回复 {0} 次后可转人工', remaining)
    : config?.onlineAgents ? tr('当前 {0} 位人工坐席在线', config.onlineAgents) : tr('人工客服暂未在线，可以留言');


  async function startNewTicket(requestMode: 'ai' | 'human' = 'ai') {
    const text = input.trim();
    if (!text || sending) return;
    setSending(true);
    try {
      if (isLoggedIn) {
        const res = await api<{ ticket: SupportTicket; messages: SupportMessage[] }>('/support/tickets', 'POST', {
          category,
          message: text,
          source: openSource,
          requestMode,
        });
        setInput('');
        setActive(res.ticket);
        setMessages(res.messages ?? []);
        setView('thread');
        void loadList();
      } else {
        const res = await guestReq<{ ticket: SupportTicket; guestToken: string; messages: SupportMessage[] }>(
          '/support/guest/tickets',
          'POST',
          {
            category,
            message: text,
            email: guestEmail.trim(),
            source: openSource,
          },
        );
        const sess = { id: res.ticket.id, token: res.guestToken };
        setGuestSession(sess);
        try {
          localStorage.setItem(GUEST_STORE_KEY, JSON.stringify(sess));
        } catch {}
        setInput('');
        setActive(res.ticket);
        setMessages(res.messages ?? []);
        setView('thread');
      }
    } catch (e) {
      showToast(e instanceof ApiError ? e.message : tr('发送失败'), 'err');
    } finally {
      setSending(false);
    }
  }

  async function sendReply() {
    const text = input.trim();
    if (!text || !active || sending) return;
    setSending(true);
    setInput('');
    // 乐观插入用户消息
    const optMsg: SupportMessage = {
      id: 'tmp-' + Date.now(),
      senderType: isLoggedIn ? 'user' : 'guest',
      senderName: tr('我'),
      content: text,
      createdAt: new Date().toISOString(),
    };
    setMessages(prev => [...prev, optMsg]);
    try {
      if (isLoggedIn) {
        const res = await api<{ ticket: SupportTicket; messages: SupportMessage[] }>(
          `/support/tickets/${active.id}/messages`,
          'POST',
          { content: text },
        );
        setActive(res.ticket);
        setMessages(res.messages ?? []);
      } else if (guestSession) {
        const res = await guestReq<{ ticket: SupportTicket; messages: SupportMessage[] }>(
          `/support/guest/tickets/${guestSession.id}/messages`,
          'POST',
          { content: text, email: guestEmail.trim() },
          guestSession.token,
        );
        setActive(res.ticket);
        setMessages(res.messages ?? []);
      }
    } catch (e) {
      setMessages(prev => prev.filter(m => m.id !== optMsg.id));
      showToast(e instanceof ApiError ? e.message : tr('发送失败'), 'err');
      setInput(text);
    } finally {
      setSending(false);
    }
  }

  async function escalateToHuman() {
    if (!active || escalating) return;
    setEscalating(true);
    try {
      if (isLoggedIn) {
        const res = await api<{ ticket: SupportTicket; messages: SupportMessage[] }>(
          `/support/tickets/${active.id}/escalate`,
          'POST',
          { reason: tr('用户点击转人工客服') },
        );
        setActive(res.ticket);
        setMessages(res.messages ?? []);
      } else if (guestSession) {
        const res = await guestReq<{ ticket: SupportTicket; messages: SupportMessage[] }>(
          `/support/guest/tickets/${guestSession.id}/escalate`,
          'POST',
          { email: guestEmail.trim(), reason: tr('访客点击转人工客服') },
          guestSession.token,
        );
        setActive(res.ticket);
        setMessages(res.messages ?? []);
      }
      showToast(tr('已转接人工客服队列'));
    } catch (e) {
      showToast(e instanceof ApiError ? e.message : tr('转人工失败'), 'err');
    } finally {
      setEscalating(false);
    }
  }

  async function submitClose() {
    if (!active || !isLoggedIn) return;
    try {
      const res = await api<{ ticket: SupportTicket }>(`/support/tickets/${active.id}/close`, 'POST', {
        rating: ratingVal,
      });
      setActive(res.ticket);
      setRatingOpen(false);
      showToast(tr('感谢反馈，工单已标记为已解决'));
      void loadList();
    } catch (e) {
      showToast(e instanceof ApiError ? e.message : tr('操作失败'), 'err');
    }
  }

  const handlerBadge = (t: SupportTicket) => {
    if (t.status === 'resolved' || t.status === 'closed') {
      return <span className="px-2 py-0.5 rounded-full text-[11px] bg-[var(--lx-hover)] text-[var(--lx-text-2)]">{tr('已解决')}</span>;
    }
    if (t.handlerMode === 'human' && t.status === 'waiting_human') {
      return (
        <span className="px-2 py-0.5 rounded-full text-[11px] font-medium bg-[color-mix(in_srgb,var(--lx-accent)_14%,transparent)] text-[var(--lx-accent)]">{tr('等待人工接入')}</span>
      );
    }
    if (t.handlerMode === 'human') {
      return (
        <span className="inline-flex items-center gap-1.5 px-2 py-0.5 rounded-full text-[11px] font-medium bg-[color-mix(in_srgb,#16A34A_14%,transparent)] text-[#15803D] dark:text-[#4ADE80]">
          {t.assignedAgentAvatarUrl ? (
            <img src={resolveApiUrl(t.assignedAgentAvatarUrl)} alt="" className="w-3.5 h-3.5 rounded-full object-cover" />
          ) : (
            <Headphones size={10} />
          )}{tr('人工 · ')}{t.assignedAgentName || tr('客服坐席')}
        </span>
      );
    }
    return (
      <span className="inline-flex items-center gap-1 px-2 py-0.5 rounded-full text-[11px] bg-[var(--lx-hover)] text-[var(--lx-text-2)]">
        <Bot size={11} />{tr('AI 智能客服')}</span>
    );
  };

  return (
    <>
      {source === 'help' && !open && <button
        type="button"
        onClick={() => {
          setOpen(v => !v);
          if (!open && isLoggedIn && tickets.length === 0 && !active) setView('new');
        }}
        aria-label={tr('联系客服')}
        title={tr('联系客服（AI 优先 · 支持转人工）')}
        className={cx(
          'fixed right-4 bottom-[var(--lx-support-bottom,1.25rem)] z-30 inline-flex items-center gap-2 h-10 px-3.5 rounded-full border border-[var(--lx-border-strong)] bg-[var(--lx-surface)] text-[var(--lx-text)] shadow-[0_6px_24px_rgba(0,0,0,0.12)] hover:bg-[var(--lx-hover)] transition-[background-color,transform] duration-150 active:scale-[0.96]',
          open && 'ring-2 ring-[color-mix(in_srgb,var(--lx-accent)_40%,transparent)]',
        )}
      >
        <Headphones size={16} className="text-[var(--lx-accent)]" />
        <span className="text-[13px] font-medium max-sm:hidden">{tr('客服')}</span>
        {unread > 0 && (
          <span className="min-w-[18px] h-[18px] px-1 rounded-full bg-[var(--lx-accent)] text-white text-[11px] font-semibold grid place-items-center tabular-nums">
            {unread > 9 ? '9+' : unread}
          </span>
        )}
      </button>}

      {/* 右下悬浮客服面板 */}
      <AnimatePresence>
        {open && (
          <motion.section
            key="support-drawer"
            aria-label={tr('在线客服')}
            initial={reduced ? { opacity: 0 } : { opacity: 0, y: 12, scale: 0.95 }}
            animate={{ opacity: 1, y: 0, scale: 1 }}
            exit={reduced ? { opacity: 0 } : { opacity: 0, y: 8, scale: 0.96 }}
            transition={{ duration: reduced ? 0.1 : 0.2, ease: EASE_OUT }}
            style={source==='help'?{position:'relative',right:'auto',bottom:'auto',width:'min(100%, 680px)',height:'min(100dvh - 110px, 780px)',boxShadow:'none',margin:'auto',textAlign:'left'}:{ transformOrigin: 'bottom right' }}
            className="fixed right-4 bottom-[126px] md:bottom-[68px] z-40 w-[392px] max-w-[calc(100vw-24px)] h-[560px] max-h-[calc(100vh-120px)] flex flex-col rounded-2xl border border-[var(--lx-border-strong)] bg-[var(--lx-surface)] shadow-[0_20px_56px_rgba(0,0,0,0.22)] overflow-hidden"
          >
            {/* 头部 */}
            <header className="px-4 h-13 border-b border-[var(--lx-border)] flex items-center gap-2 shrink-0 bg-[var(--lx-sidebar)]">
              {view !== 'list' && isLoggedIn && (
                <button
                  type="button"
                  aria-label={tr('返回会话列表')}
                  onClick={() => {
                    setView('list');
                    setRatingOpen(false);
                    void loadList();
                  }}
                  className="p-1 -ml-1 rounded-md text-[var(--lx-text-2)] hover:text-[var(--lx-text)] hover:bg-[var(--lx-hover)] transition-[background-color,color,transform] duration-150 ease-[var(--lx-ease-out)] active:scale-[0.94]"
                >
                  <ChevronLeft size={18} />
                </button>
              )}
              <div className="min-w-0 flex-1">
                <div className="text-[14px] font-medium text-[var(--lx-text)] truncate flex items-center gap-1.5">
                  <span>{view === 'thread' && active ? `#${active.ticketNo} ${active.subject}` : tr('{0} 在线客服', brandName)}</span>
                </div>
                <div className="text-[11px] text-[var(--lx-text-3)] truncate">
                  {contactHint}
                </div>
              </div>
              {isLoggedIn && view === 'list' && (
                <Button size="sm" variant="primary" onClick={() => setView('new')}>
                  <MessageSquarePlus size={13} />{tr('新咨询')}</Button>
              )}
              <button
                type="button"
                aria-label={tr('关闭客服窗口')}
                onClick={() => setOpen(false)}
                className="p-1.5 rounded-md text-[var(--lx-text-2)] hover:text-[var(--lx-text)] hover:bg-[var(--lx-hover)] transition-[background-color,color,transform] duration-150 ease-[var(--lx-ease-out)] active:scale-[0.94]"
              >
                <X size={16} />
              </button>
            </header>

            <motion.div
              key={`${view}:${active?.id ?? ''}`}
              initial={reduced ? { opacity: 0 } : { opacity: 0, x: view === 'list' ? -8 : 8 }}
              animate={{ opacity: 1, x: 0 }}
              transition={{ duration: reduced ? 0.08 : 0.16, ease: EASE_OUT }}
              className="flex-1 min-h-0 flex flex-col overflow-hidden"
            >
            {/* 视图 1：历史工单列表 */}
            {view === 'list' && isLoggedIn && (
              <div className="flex-1 overflow-y-auto p-3 flex flex-col gap-2">
                <div className="p-3 rounded-xl bg-[var(--lx-bg)] border border-[var(--lx-border)] text-xs text-[var(--lx-text-2)] leading-relaxed">
                  {config?.welcomeMessage}
                </div>
                {tickets.length === 0 ? (
                  <div className="flex-1 flex flex-col items-center justify-center gap-3 text-center py-8">
                    <div className="text-sm text-[var(--lx-text-2)]">{tr('还没有咨询记录')}</div>
                    <Button variant="primary" onClick={() => setView('new')}>{tr('发起新咨询')}</Button>
                  </div>
                ) : (
                  tickets.map(t => (
                    <button
                      key={t.id}
                      type="button"
                      onClick={() => {
                        setActive(t);
                        setView('thread');
                        void loadThread(t.id);
                      }}
                      className="text-left p-3 rounded-xl border border-[var(--lx-border)] bg-[var(--lx-bg)] hover:bg-[var(--lx-hover)] transition-[background-color,transform] duration-150 ease-[var(--lx-ease-out)] active:scale-[0.985] flex flex-col gap-1.5"
                    >
                      <div className="flex items-center justify-between gap-2">
                        <span className="text-[13.5px] font-medium text-[var(--lx-text)] truncate">
                          #{t.ticketNo} {t.subject}
                        </span>
                        {t.unreadForUser > 0 && (
                          <span className="w-2 h-2 rounded-full bg-[var(--lx-accent)] shrink-0" />
                        )}
                      </div>
                      <div className="text-xs text-[var(--lx-text-2)] truncate">{t.lastMessagePreview || '…'}</div>
                      <div className="flex items-center justify-between gap-2 mt-0.5">
                        {handlerBadge(t)}
                        <span className="text-[11px] text-[var(--lx-text-3)] tabular-nums">{fmtTime(t.lastMessageAt)}</span>
                      </div>
                    </button>
                  ))
                )}
              </div>
            )}

            {view === 'new' && (
              <div className="flex-1 min-h-0 flex flex-col">
                <div className="flex-1 min-h-0 overflow-y-auto p-3 space-y-3 sm:p-5 sm:space-y-5">
                  <div className="flex items-start gap-3">
                    <span className="hidden min-[360px]:block rounded-full p-2 bg-[var(--lx-hover)]">{aiFirst ? <Bot size={18}/> : <Headphones size={18}/>}</span>
                    <div className="min-w-0 max-w-full sm:max-w-[26rem] [overflow-wrap:anywhere]">
                      <p className="mb-2 text-xs text-[var(--lx-text-2)]">{aiFirst ? tr('AI 智能客服') : tr('在线客服')}</p>
                      <div className="rounded-2xl rounded-tl-sm bg-[var(--lx-hover)] px-4 py-3 text-sm leading-5 sm:leading-6">
                        {aiFirst ? config?.welcomeMessage : tr('你好，请告诉我们遇到了什么问题。')}
                      </div>
                    </div>
                  </div>
                  <div className="grid grid-cols-2 gap-2 sm:flex sm:flex-wrap sm:pl-12" aria-label={tr('选择咨询类型')}>
                    {CATEGORIES.filter(([k]) => k !== 'general' && (billingOn() || k !== 'billing')).map(([k,label]) =>
                      <button key={k} type="button" aria-pressed={category === k}
                        onClick={() => setCategory(category === k ? 'general' : k)}
                        className={cx('rounded-full border px-3 py-2 text-xs', category===k
                          ? 'bg-[var(--lx-text)] text-[var(--lx-bg)]'
                          : 'border-[var(--lx-border)] hover:bg-[var(--lx-hover)]')}>{label}</button>)}
                  </div>
                </div>
                <div className="p-4 space-y-3">
                  {!isLoggedIn && <details className="text-xs text-[var(--lx-text-2)]">
                    <summary className="cursor-pointer py-1">{tr('联系邮箱（选填，转人工后方便跟进）')}</summary>
                    <input type="email" value={guestEmail} onChange={e=>setGuestEmail(e.target.value)}
                      aria-label={tr('邮箱')} placeholder="you@example.com" className={fieldCls} style={fieldStyle}/>
                  </details>}
                  <div className="rounded-2xl border border-[var(--lx-border-strong)] p-3 focus-within:border-[var(--lx-accent)]">
                    <textarea className="w-full bg-transparent resize-none outline-none text-sm" rows={2} maxLength={2000}
                      value={input} onChange={e=>setInput(e.target.value)} placeholder={tr('描述你的问题')}
                      onKeyDown={e=>{if(e.key==='Enter'&&!e.shiftKey&&!e.nativeEvent.isComposing){e.preventDefault();void startNewTicket()}}}/>
                    <div className="flex justify-end items-center gap-3">
                      {isLoggedIn && aiFirst && !remaining && <button className="text-xs" disabled={sending||!input.trim()} onClick={()=>void startNewTicket('human')}>{tr('直接转人工')}</button>}
                      <Button size="sm" variant="primary" disabled={sending||!input.trim()} onClick={()=>void startNewTicket()}>
                        <Send size={15}/>{sending?tr('发送中…'):tr('发送')}
                      </Button>
                    </div>
                  </div>
                </div>
              </div>
            )}

            {/* 视图 3：对话详情 */}
            {view === 'thread' && active && (
              <>
                <div className="px-3.5 py-2 border-b border-[var(--lx-border)] bg-[var(--lx-bg)] flex items-center justify-between gap-2 shrink-0">
                  {handlerBadge(active)}
                  <div className="flex items-center gap-1.5">
                    {(!aiFirst || remaining === 0) && active.handlerMode === 'ai' && active.status !== 'resolved' && active.status !== 'closed' && (
                      <button
                        type="button"
                        disabled={escalating}
                        onClick={() => void escalateToHuman()}
                        className="inline-flex items-center gap-1 h-7 px-2.5 rounded-lg text-xs font-medium border border-[color-mix(in_srgb,var(--lx-accent)_45%,var(--lx-border))] text-[var(--lx-accent)] hover:bg-[color-mix(in_srgb,var(--lx-accent)_8%,transparent)] transition-colors"
                      >
                        <UserRoundCheck size={13} />
                        {escalating ? tr('转接中…') : tr('转人工客服')}
                      </button>
                    )}
                    {isLoggedIn && active.status !== 'resolved' && active.status !== 'closed' && (
                      <button
                        type="button"
                        onClick={() => setRatingOpen(v => !v)}
                        className="inline-flex items-center gap-1 h-7 px-2 rounded-lg text-xs text-[var(--lx-text-2)] hover:bg-[var(--lx-hover)]"
                      >
                        <CheckCircle2 size={13} />{tr('已解决')}</button>
                    )}
                  </div>
                </div>

                {ratingOpen && (
                  <div className="px-3.5 py-2.5 border-b border-[var(--lx-border)] bg-[var(--lx-sidebar)] flex items-center justify-between gap-2 text-xs">
                    <div className="flex items-center gap-1">
                      <span className="text-[var(--lx-text-2)] mr-1">{tr('本次服务评分：')}</span>
                      {[1, 2, 3, 4, 5].map(n => (
                        <button
                          key={n}
                          type="button"
                          onClick={() => setRatingVal(n)}
                          className={n <= ratingVal ? 'text-[var(--lx-accent)]' : 'text-[var(--lx-text-3)]'}
                        >
                          <Star size={14} fill={n <= ratingVal ? 'currentColor' : 'none'} />
                        </button>
                      ))}
                    </div>
                    <Button size="sm" variant="primary" onClick={() => void submitClose()}>{tr('提交结单')}</Button>
                  </div>
                )}

                <div ref={listRef} className="flex-1 overflow-y-auto p-3.5 flex flex-col gap-3">
                  {messages.map(m => {
                    if (m.senderType === 'system') {
                      return (
                        <div key={m.id} className="text-center text-[11.5px] text-[var(--lx-text-3)] py-1 px-3">
                          {m.content}
                        </div>
                      );
                    }
                    const mine = m.senderType === 'user' || m.senderType === 'guest';
                    return (
                      <div key={m.id} className={cx('flex flex-col gap-1', mine ? 'items-end' : 'items-start')}>
                        {!mine && (
                          <div className="text-[11px] text-[var(--lx-text-3)] px-1 flex items-center gap-1.5">
                            {m.senderType === 'ai' ? (
                              <Bot size={12} className="text-[var(--lx-accent)]" />
                            ) : m.senderAvatarUrl ? (
                              <img src={resolveApiUrl(m.senderAvatarUrl)} alt="" className="w-4 h-4 rounded-full object-cover border border-[var(--lx-border)]" />
                            ) : (
                              <Headphones size={11} />
                            )}
                            <span>{m.senderName || (m.senderType === 'ai' ? tr('智能客服') : tr('人工客服'))}</span>
                            <span>· {fmtTime(m.createdAt)}</span>
                          </div>
                        )}
                        {!mine && m.toolActions && m.toolActions.length > 0 && (
                          <div className="flex flex-col gap-1 max-w-[88%]">
                            {m.toolActions.map((ta, i) => (
                              <div
                                key={i}
                                className="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-lg text-[11px] border border-[var(--lx-border)] bg-[var(--lx-bg)] text-[var(--lx-text-2)]"
                              >
                                <Wrench size={11} className="text-[var(--lx-accent)] shrink-0" />
                                <span className="font-medium text-[var(--lx-text)]">{ta.label}{tr('：')}</span>
                                <span className="truncate">{ta.summary}</span>
                              </div>
                            ))}
                          </div>
                        )}
                        <div
                          className={cx(
                            'max-w-[86%] rounded-2xl px-3.5 py-2.5 text-[13.5px] leading-relaxed whitespace-pre-wrap break-words',
                            mine
                              ? 'bg-[var(--lx-accent)] text-white rounded-br-md'
                              : 'bg-[var(--lx-bg)] border border-[var(--lx-border)] text-[var(--lx-text)] rounded-bl-md',
                          )}
                        >
                          {m.content}
                        </div>
                      </div>
                    );
                  })}
                  {sending && (
                    <div className="text-xs text-[var(--lx-text-3)] px-1">
                      {active.handlerMode === 'ai' ? tr('智能客服正在查阅系统并回复…') : tr('发送中…')}
                    </div>
                  )}
                </div>

                {/* 输入区 */}
                <form
                  onSubmit={e => {
                    e.preventDefault();
                    void sendReply();
                  }}
                  className="p-2.5 border-t border-[var(--lx-border)] bg-[var(--lx-surface)] flex items-end gap-2 shrink-0"
                >
                  <textarea
                    rows={1}
                    value={input}
                    onChange={e => setInput(e.target.value)}
                    placeholder={tr('输入消息…')}
                    className={`${fieldCls} h-auto min-h-[38px] max-h-24 py-2 px-3 text-sm resize-none flex-1`}
                    style={fieldStyle}
                    onKeyDown={e => {
                      if (e.key === 'Enter' && !e.shiftKey && !e.nativeEvent.isComposing) {
                        e.preventDefault();
                        void sendReply();
                      }
                    }}
                  />
                  <Button type="submit" aria-label={tr('发送')} variant="primary" disabled={sending || !input.trim()} className="h-9 px-3 shrink-0">
                    <Send size={14} />
                  </Button>
                </form>
              </>
            )}
            </motion.div>
          </motion.section>
        )}
      </AnimatePresence>
    </>
  );
}
