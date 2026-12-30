import { locale, tr } from '../i18n';
import { useCallback, useEffect, useMemo, useState } from 'react';
import { ArrowLeft, Check, ChevronDown, Copy, ExternalLink, Link2, Pencil, RotateCcw, ShieldCheck, Trash2 } from 'lucide-react';
import { api, ApiError, getHost, resolveApiUrl } from '../lib/api';
import { copyText } from '../lib/copy';
import { confirmDialog } from '../lib/dialogs';
import { allClean, applyRedaction, redactInput, shareState, shareText, untouched, type Overrides } from '../lib/shareRedact';
import type { Msg } from '../lib/tree';
import { Button } from './Button';
import { ThinkingMark } from './ThinkingIndicator';
import { Modal, Switch, cx } from './ui';

type RedactItem = { id?: string; role: 'user' | 'assistant'; text: string; model?: string; createdAt?: string; changed?: boolean };
type RedactFinding = { category: string; count: number };
type ShareRecord = {
  id: string;
  token: string;
  path: string;
  chatId?: string | null;
  title: string;
  messageCount: number;
  redacted: boolean;
  anonymous: boolean;
  authorName?: string;
  viewCount?: number;
  expiresAt?: string | null;
  expired?: boolean;
  createdAt: string;
};

function fullShareUrl(path: string): string {
  if (/^https?:\/\//i.test(path)) return path;
  const resolved = resolveApiUrl('/api/v1/bootstrap');
  if (/^https?:\/\//i.test(resolved)) {
    try {
      return new URL(resolved).origin + path;
    } catch { /* fallback below */ }
  }
  if (typeof location !== 'undefined' && /^https?:$/i.test(location.protocol)) {
    return location.origin + path;
  }
  return path;
}

function toMarkdown(title: string, items: RedactItem[]): string {
  const lines = [`# ${title || tr('分享的对话')}`];
  for (const it of items) {
    lines.push('', it.role === 'user' ? tr('### 我') : tr('### 助手'), '', it.text);
  }
  return lines.join('\n');
}

const fmtDate = (iso: string) =>
  new Date(iso).toLocaleString(locale, { month: 'numeric', day: 'numeric', hour: '2-digit', minute: '2-digit', hour12: false });

/** 标题多半取自第一句话，和消息一起脱敏 */
const TITLE_ID = 'share-title';

export function ChatShareModal({
  chatId,
  chatTitle,
  path,
  onClose,
}: {
  chatId: string;
  chatTitle: string;
  path: Msg[];
  onClose: () => void;
}) {
  const shareable = useMemo(
    () =>
      path
        .filter(m => (m.role === 'user' || m.role === 'assistant') && (m.content.text ?? '').trim().length > 0 && !m.id.startsWith('tmp'))
        .map(m => ({
          id: m.id,
          role: m.role as 'user' | 'assistant',
          text: (m.content.text ?? '').trim(),
          model: m.model ?? undefined,
        })),
    [path],
  );

  const [manage, setManage] = useState(false);
  const [showOptions, setShowOptions] = useState(false);
  const [title, setTitle] = useState(chatTitle || tr('分享的对话'));
  const [selected, setSelected] = useState<Set<string>>(() => new Set(shareable.map(m => m.id)));
  const [anonymous, setAnonymous] = useState(true);
  const [expiresDays, setExpiresDays] = useState<number | null>(null);
  const [overrides, setOverrides] = useState<Overrides>({});
  const [rulesOnly, setRulesOnly] = useState(false);
  const [notice, setNotice] = useState('');
  const [findings, setFindings] = useState<RedactFinding[] | null>(null);
  const [redacting, setRedacting] = useState(false);
  const [editingId, setEditingId] = useState<string | null>(null);

  const [creating, setCreating] = useState(false);
  const [created, setCreated] = useState<ShareRecord | null>(null);
  const [copiedKey, setCopiedKey] = useState('');
  const [err, setErr] = useState('');

  const [shares, setShares] = useState<ShareRecord[] | null>(null);
  const [showAllChats, setShowAllChats] = useState(false);

  const loadShares = useCallback(() => {
    const q = showAllChats ? '' : `?chatId=${encodeURIComponent(chatId)}`;
    api<{ data: ShareRecord[] }>(`/shares${q}`).then(r => setShares(r.data)).catch(() => setShares([]));
  }, [chatId, showAllChats]);

  useEffect(() => {
    if (manage) loadShares();
  }, [manage, loadShares]);

  const selectedItems = useMemo<RedactItem[]>(
    () =>
      shareable
        .filter(m => selected.has(m.id))
        .map(m => {
          const text = shareText(m, overrides);
          return { id: m.id, role: m.role, text, model: m.model, changed: text !== m.text };
        }),
    [shareable, selected, overrides],
  );
  const selectedRaw = useMemo(() => shareable.filter(m => selected.has(m.id)), [shareable, selected]);

  const hasChanged = useMemo(() => selectedItems.some(it => it.changed), [selectedItems]);
  /** 选中的每一条都已脱敏；之后再选中别的消息，或又改了文字，就不再算 */
  const fullyRedacted = findings !== null && allClean(selectedRaw, overrides);
  const pendingCount = findings !== null ? untouched(selectedRaw, overrides).length : 0;
  const allSelected = shareable.length > 0 && selectedItems.length === shareable.length;
  const optionsSummary = `${anonymous ? tr('匿名') : tr('实名')} · ${expiresDays === 7 ? tr('7 天') : expiresDays === 30 ? tr('30 天') : tr('永久')}`;

  function toggleOne(id: string) {
    setSelected(prev => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
    setCreated(null);
  }

  function selectRecentTurns(turns: number) {
    const picked = new Set<string>();
    let count = 0;
    for (let i = shareable.length - 1; i >= 0; i--) {
      picked.add(shareable[i].id);
      if (shareable[i].role === 'user') {
        count++;
        if (count >= turns) break;
      }
    }
    setSelected(picked);
    setCreated(null);
  }

  async function runRedact() {
    if (selectedItems.length === 0 || redacting) return;
    const sent = redactInput(selectedRaw, overrides);
    const partial = findings !== null && sent.length < selectedRaw.length;
    setRedacting(true);
    setErr('');
    setNotice('');
    setCreated(null);
    try {
      const r = await api<{ items: RedactItem[]; findings: RedactFinding[]; changedCount: number; method: 'ai' | 'rules' }>(
        `/chats/${chatId}/share/redact`,
        'POST',
        { items: [...sent, ...(title.trim() ? [{ id: TITLE_ID, role: 'user', text: title.trim() }] : [])] },
      );
      const newTitle = r.items.find(i => i.id === TITLE_ID)?.text;
      if (newTitle) setTitle(prev => (prev === title ? newTitle : prev));
      setOverrides(prev => applyRedaction(shareable, prev, sent, r.items));
      setRulesOnly(prev => r.method === 'rules' || (partial && prev));
      setFindings(prev => {
        const sum = new Map<string, number>();
        for (const f of [...(partial ? prev ?? [] : []), ...(r.findings ?? [])]) sum.set(f.category, (sum.get(f.category) ?? 0) + f.count);
        return [...sum].map(([category, count]) => ({ category, count }));
      });
      const done = r.items.filter(i => i.id !== TITLE_ID).length;
      if (done < sent.length) setErr(tr('一次最多脱敏 {0} 条，请少选一些', done));
    } catch (e) {
      setErr(e instanceof ApiError ? e.message : tr('敏感信息脱敏失败'));
    } finally {
      setRedacting(false);
    }
  }

  function clearRedaction() {
    setOverrides({});
    setFindings(null);
    setRulesOnly(false);
    setNotice('');
    setEditingId(null);
    setCreated(null);
  }

  async function createLink() {
    if (selectedItems.length === 0 || creating) return;
    if (pendingCount > 0) { // 用过脱敏之后又选中了别的消息：先处理，让用户看过结果再发布
      const n = pendingCount;
      await runRedact();
      setNotice(tr('后来选中的 {0} 条刚才还没有脱敏。请检查结果，再点一次生成', n));
      return;
    }
    setCreating(true);
    setErr('');
    setNotice('');
    try {
      const r = await api<ShareRecord>(`/chats/${chatId}/shares`, 'POST', {
        title: title.trim() || chatTitle || tr('分享的对话'),
        items: selectedItems,
        redacted: fullyRedacted,
        anonymous,
        expiresInDays: expiresDays,
      });
      setCreated(r);
      void copyVal('created', fullShareUrl(r.path));
    } catch (e) {
      setErr(e instanceof ApiError ? e.message : tr('生成分享链接失败'));
    } finally {
      setCreating(false);
    }
  }

  async function copyVal(key: string, text: string) {
    await copyText(text);
    setCopiedKey(key);
    setTimeout(() => setCopiedKey(k => (k === key ? '' : k)), 1800);
  }

  return (
    <Modal title={manage ? tr('已分享链接') : tr('分享对话')} onClose={onClose} wide>
      {err && (
        <div className="mb-3 px-3 py-2 rounded-xl bg-[color-mix(in_srgb,var(--lx-danger)_10%,transparent)] text-[13px] text-[var(--lx-danger)]" role="alert">
          {err}
        </div>
      )}

      {manage ? (
        <div className="flex flex-col gap-3">
          <div className="flex items-center justify-between text-[12.5px] text-[var(--lx-text-2)]">
            <button
              type="button"
              onClick={() => setManage(false)}
              className="inline-flex items-center gap-1 text-[var(--lx-text)] hover:text-[var(--lx-accent)] transition-colors"
            >
              <ArrowLeft size={14} />{tr('返回创建')}</button>
            <button type="button" onClick={() => setShowAllChats(v => !v)} className="text-[var(--lx-text-3)] hover:text-[var(--lx-text)] transition-colors">
              {showAllChats ? tr('只看当前对话') : tr('查看全部分享')}
            </button>
          </div>
          <div className="divide-y divide-[var(--lx-border)] max-h-[50vh] overflow-y-auto lx-scroll">
            {shares === null ? (
              <div className="py-10 text-center text-[13px] text-[var(--lx-text-3)]">{tr('加载中…')}</div>
            ) : shares.length === 0 ? (
              <div className="py-10 text-center text-[13px] text-[var(--lx-text-3)]">{tr('还没有创建过分享链接')}</div>
            ) : shares.map(s => {
              const url = fullShareUrl(s.path);
              return (
                <div key={s.id} className="py-3 flex items-center gap-3">
                  <div className="min-w-0 flex-1">
                    <div className="flex items-center gap-1.5">
                      <span className="text-[13.5px] font-medium truncate text-[var(--lx-text)]">{s.title}</span>
                      {s.redacted && <span className="text-[11px] text-[var(--lx-accent)] shrink-0">{tr('已脱敏')}</span>}
                      {s.expired && <span className="text-[11px] text-[var(--lx-text-3)] shrink-0">{tr('已过期')}</span>}
                    </div>
                    <div className="text-[12px] text-[var(--lx-text-3)] mt-0.5">
                      {s.messageCount}{tr(' 条 · ')}{s.viewCount ?? 0}{tr(' 次查看 · ')}{fmtDate(s.createdAt)}
                      {s.expiresAt ? tr(' · 至 {0}', fmtDate(s.expiresAt)) : tr(' · 永久')}
                    </div>
                  </div>
                  <div className="flex items-center gap-1 shrink-0">
                    <Button size="sm" onClick={() => copyVal(s.id, url)}>
                      {copiedKey === s.id ? <Check size={13} className="text-[var(--lx-success)]" /> : <Copy size={13} />}
                      {copiedKey === s.id ? tr('已复制') : tr('复制')}
                    </Button>
                    <Button size="sm" aria-label={tr('打开预览')} onClick={() => getHost().openExternal(url)}><ExternalLink size={13} /></Button>
                    <Button size="sm" aria-label={tr('撤销链接')} onClick={async () => {
                      if (!(await confirmDialog({ title: tr('撤销链接'), message: tr('撤销「{0}」的分享链接？已经发出去的链接会立即失效，无法恢复。', s.title), confirmText: tr('撤销'), danger: true }))) return;
                      try {
                        await api(`/shares/${s.id}`, 'DELETE');
                        setShares(prev => prev ? prev.filter(x => x.id !== s.id) : prev);
                      } catch (e) {
                        setErr(e instanceof ApiError ? e.message : tr('撤销失败'));
                      }
                    }}><Trash2 size={13} /></Button>
                  </div>
                </div>
              );
            })}
          </div>
        </div>
      ) : created ? (
        <div className="flex flex-col gap-4 py-1">
          <div className="flex items-center gap-2.5">
            <span className="grid place-items-center h-7 w-7 rounded-full bg-[var(--lx-text)] text-[var(--lx-bg)] shrink-0">
              <Check size={14} />
            </span>
            <div>
              <div className="text-[14px] font-medium text-[var(--lx-text)]">{tr('分享链接已就绪')}</div>
              <div className="text-[12px] text-[var(--lx-text-3)]">{tr('包含 ')}{created.messageCount}{tr(' 条消息')}{created.redacted ? tr(' · 已脱敏') : ''}{tr(' · 已复制到剪贴板')}</div>
            </div>
          </div>
          <div className="flex items-center gap-2">
            <input
              readOnly
              value={fullShareUrl(created.path)}
              onFocus={e => e.currentTarget.select()}
              className="flex-1 min-w-0 h-9 px-3 rounded-lg bg-[var(--lx-hover)] text-[13px] font-mono text-[var(--lx-text)] outline-none"
            />
            <Button variant="primary" size="sm" onClick={() => copyVal('created', fullShareUrl(created.path))}>
              {copiedKey === 'created' ? <Check size={14} /> : <Copy size={14} />}
              {copiedKey === 'created' ? tr('已复制') : tr('复制链接')}
            </Button>
            <Button size="sm" onClick={() => getHost().openExternal(fullShareUrl(created.path))}>
              <ExternalLink size={14} />{tr('预览')}</Button>
          </div>
          <div className="flex items-center justify-between pt-2 border-t border-[var(--lx-border)] text-[12.5px]">
            <button type="button" onClick={() => setCreated(null)} className="text-[var(--lx-text-3)] hover:text-[var(--lx-text)] transition-colors">{tr('调整内容重新生成')}</button>
            <button type="button" onClick={() => setManage(true)} className="text-[var(--lx-text-3)] hover:text-[var(--lx-text)] transition-colors">{tr('管理已分享链接')}</button>
          </div>
        </div>
      ) : (
        <div className="flex flex-col gap-3">
          {/* 单行工具条：选数/全选 + AI 脱敏 + 已分享入口 */}
          <div className="flex items-center gap-2 text-[12.5px]">
            <span className="text-[var(--lx-text-2)] tabular-nums whitespace-nowrap">{tr('已选 ')}{selectedItems.length}/{shareable.length}
            </span>
            <button
              type="button"
              onClick={() => setSelected(allSelected ? new Set() : new Set(shareable.map(m => m.id)))}
              className="text-[var(--lx-text-3)] hover:text-[var(--lx-text)] whitespace-nowrap transition-colors"
            >
              {allSelected ? tr('清空') : tr('全选')}
            </button>
            {shareable.length > 6 && (
              <button
                type="button"
                onClick={() => selectRecentTurns(3)}
                className="text-[var(--lx-text-3)] hover:text-[var(--lx-text)] whitespace-nowrap transition-colors"
              >{tr('近 3 轮')}</button>
            )}
            <span className="flex-1" />
            <button
              type="button"
              disabled={redacting || selectedItems.length === 0}
              onClick={runRedact}
              className={cx(
                'inline-flex items-center gap-1.5 h-7 px-2.5 rounded-full text-[12px] whitespace-nowrap transition-colors disabled:opacity-40',
                fullyRedacted
                  ? 'bg-[color-mix(in_srgb,var(--lx-accent)_12%,transparent)] text-[var(--lx-accent)]'
                  : 'bg-[var(--lx-hover)] text-[var(--lx-text)] hover:bg-[var(--lx-selected)]',
              )}
            >
              {redacting ? <ThinkingMark size={13} /> : <ShieldCheck size={13} />}
              {redacting ? tr('脱敏中…') : fullyRedacted ? tr('已脱敏') : pendingCount > 0 ? tr('还有 {0} 条未脱敏', pendingCount) : tr('AI 脱敏')}
            </button>
            <button
              type="button"
              onClick={() => setManage(true)}
              className="text-[var(--lx-text-3)] hover:text-[var(--lx-text)] whitespace-nowrap transition-colors pl-1"
            >{tr('已分享')}</button>
          </div>

          {/* 脱敏结果静默提示行（仅在脱敏或手动改字后出现） */}
          {notice && !err && <div role="status" className="px-3 py-1.5 rounded-lg bg-[var(--lx-hover)] text-[12px] text-[var(--lx-text)]">{notice}</div>}
          {rulesOnly && !redacting && (
            <div className="px-3 py-1.5 rounded-lg bg-[color-mix(in_srgb,var(--lx-danger)_8%,transparent)] text-[12px] text-[var(--lx-text)]">
              {tr('只处理了密钥、邮箱、手机号等固定格式；人名、公司和地址请自己检查')}
            </div>
          )}
          {(findings !== null || hasChanged) && !redacting && (
            <div className="flex items-center justify-between gap-2 px-3 py-1.5 rounded-lg bg-[var(--lx-hover)] text-[12px] text-[var(--lx-text-2)]">
              <span className="truncate">
                {findings && findings.length > 0
                  ? tr('已脱敏：{0}', findings.map(f => `${f.category} × ${f.count}`).join(tr('、')))
                  : hasChanged
                    ? tr('已调整分享文本（不影响原对话）')
                    : tr('未检测到明显敏感信息')}
              </span>
              <button
                type="button"
                onClick={clearRedaction}
                className="inline-flex items-center gap-1 text-[var(--lx-text)] hover:text-[var(--lx-accent)] shrink-0 whitespace-nowrap"
              >
                <RotateCcw size={12} />{tr('恢复原文')}</button>
            </div>
          )}

          {/* 轻盈扁平的消息勾选列表 */}
          <div className="rounded-xl bg-[color-mix(in_srgb,var(--lx-hover)_55%,transparent)] divide-y divide-[var(--lx-border)] max-h-[42vh] overflow-y-auto lx-scroll">
            {shareable.length === 0 ? (
              <div className="py-10 text-center text-[13px] text-[var(--lx-text-3)]">{tr('当前对话还没有可分享的文本消息')}</div>
            ) : shareable.map(m => {
              const checked = selected.has(m.id);
              const shownText = shareText(m, overrides);
              const state = shareState(m, overrides);
              const isEditing = editingId === m.id;
              return (
                <div
                  key={m.id}
                  onClick={() => !isEditing && toggleOne(m.id)}
                  className={cx(
                    'px-3.5 py-2.5 flex items-start gap-2.5 transition-opacity',
                    !isEditing && 'cursor-pointer',
                    checked ? 'opacity-100' : 'opacity-45',
                  )}
                >
                  <button
                    type="button"
                    aria-label={m.role === 'user' ? tr('选择我的消息') : tr('选择助手回复')}
                    aria-pressed={checked}
                    onClick={e => { e.stopPropagation(); toggleOne(m.id); }}
                    className={cx(
                      'mt-0.5 grid place-items-center h-4 w-4 rounded-full border shrink-0 transition-colors',
                      checked
                        ? 'bg-[var(--lx-text)] border-[var(--lx-text)] text-[var(--lx-bg)]'
                        : 'border-[var(--lx-text-3)] bg-transparent',
                    )}
                  >
                    {checked && <Check size={10} strokeWidth={2.8} />}
                  </button>
                  <div className="min-w-0 flex-1">
                    <div className="flex items-center gap-2 mb-0.5">
                      <span className="text-[12px] font-medium text-[var(--lx-text)]">
                        {m.role === 'user' ? tr('我') : 'AI'}
                      </span>
                      {shownText !== m.text && <span className="text-[11px] text-[var(--lx-accent)]">{state === 'clean' ? tr('已脱敏') : tr('已修改')}</span>}
                      <span className="flex-1" />
                      {checked && (
                        <button
                          type="button"
                          onClick={e => { e.stopPropagation(); setEditingId(isEditing ? null : m.id); }}
                          className="inline-flex items-center gap-1 text-[11.5px] text-[var(--lx-text-3)] hover:text-[var(--lx-text)]"
                        >
                          <Pencil size={11} />{isEditing ? tr('完成') : tr('编辑')}
                        </button>
                      )}
                    </div>
                    {isEditing ? (
                      <textarea
                        value={shownText}
                        rows={4}
                        onClick={e => e.stopPropagation()}
                        onChange={e => setOverrides(prev => ({ ...prev, [m.id]: { ...prev[m.id], text: e.target.value } }))}
                        className="w-full mt-1 p-2 rounded-lg border border-[var(--lx-border-strong)] bg-[var(--lx-surface)] text-[13px] leading-relaxed outline-none resize-y"
                      />
                    ) : (
                      <div className="text-[13px] leading-relaxed text-[var(--lx-text-2)] whitespace-pre-wrap line-clamp-2 break-words">
                        {shownText}
                      </div>
                    )}
                  </div>
                </div>
              );
            })}
          </div>

          {/* 折叠式「更多设置」单行 */}
          <div>
            <button
              type="button"
              onClick={() => setShowOptions(v => !v)}
              className="w-full flex items-center justify-between py-1 text-[12.5px] text-[var(--lx-text-2)] hover:text-[var(--lx-text)] transition-colors"
            >
              <span>{tr('更多设置')}</span>
              <span className="inline-flex items-center gap-1 text-[var(--lx-text-3)]">
                {optionsSummary}
                <ChevronDown size={14} className={cx('transition-transform duration-150', showOptions && 'rotate-180')} />
              </span>
            </button>
            {showOptions && (
              <div className="mt-2 pt-2.5 border-t border-[var(--lx-border)] flex flex-col sm:flex-row gap-2.5 sm:items-center">
                <input
                  value={title}
                  onChange={e => setTitle(e.target.value)}
                  placeholder={tr('分享标题')}
                  maxLength={120}
                  className="flex-1 min-w-0 h-8 px-2.5 rounded-lg border border-[var(--lx-border)] bg-[var(--lx-surface)] text-[13px] outline-none focus:border-[var(--lx-text-2)]"
                />
                <div className="flex items-center gap-3 shrink-0 text-[12.5px] text-[var(--lx-text-2)]">
                  <label className="inline-flex items-center gap-1.5 cursor-pointer select-none whitespace-nowrap">
                    <Switch label={tr('匿名分享')} checked={anonymous} onChange={setAnonymous} />
                    <span>{tr('匿名')}</span>
                  </label>
                  <select
                    aria-label={tr('分享有效期')}
                    value={expiresDays == null ? '' : String(expiresDays)}
                    onChange={e => setExpiresDays(e.target.value ? Number(e.target.value) : null)}
                    className="h-8 px-2 rounded-lg border border-[var(--lx-border)] bg-[var(--lx-surface)] text-[12.5px] text-[var(--lx-text)] outline-none"
                  >
                    <option value="">{tr('永久有效')}</option>
                    <option value="7">{tr('7 天有效')}</option>
                    <option value="30">{tr('30 天有效')}</option>
                  </select>
                </div>
              </div>
            )}
          </div>

          {/* 极简底栏：单行 Markdown + 唯一主操作「生成分享链接」 */}
          <div className="flex items-center gap-2 pt-2 border-t border-[var(--lx-border)]">
            <Button
              disabled={selectedItems.length === 0}
              onClick={() => copyVal('md', toMarkdown(title, selectedItems))}
              className="whitespace-nowrap"
            >
              {copiedKey === 'md' ? <Check size={14} className="text-[var(--lx-success)]" /> : <Copy size={14} />}
              {copiedKey === 'md' ? tr('已复制') : 'Markdown'}
            </Button>
            <span className="flex-1" />
            <Button variant="primary" disabled={creating || redacting || selectedItems.length === 0} onClick={createLink} className="whitespace-nowrap">
              <Link2 size={15} />{creating ? tr('生成中…') : tr('生成分享链接')}
            </Button>
          </div>
        </div>
      )}
    </Modal>
  );
}
