// 客服系统共享模块：坐席头像组件、互联网二次元/多风格头像选择弹窗、话术模板变量引擎与模板编辑器。
import { tr } from '../i18n';
import { useCallback, useEffect, useRef, useState } from 'react';
import { Check, Clock, Headphones, ImagePlus, Link2, RefreshCw, Trash2, Upload } from 'lucide-react';
import { ApiError, resolveApiUrl } from '../lib/api';
import { showToast } from '../lib/copy';
import { Button } from './Button';
import { Modal, cx, fieldCls, fieldStyle } from './ui';

export type QuickReplyTemplate = {
  id: string;
  title: string;
  shortcut: string;
  category: string;
  content: string;
  createdBy?: string;
  isPreset?: boolean;
  sort?: number;
};

export const SUPPORT_CATS: [string, string][] = [
  ['general', tr('常规')],
  ['billing', tr('套餐与账单')],
  ['model', tr('模型排查')],
  ['account', tr('账号与安全')],
  ['desktop', tr('桌面端 / Agent')],
];

export const SUPPORT_CAT_LABEL: Record<string, string> = Object.fromEntries(SUPPORT_CATS);

export const AUTO_TEMPLATE_VARS: [string, string][] = [
  [tr('用户昵称'), tr('客户昵称 / 邮箱前缀')],
  [tr('用户邮箱'), tr('客户注册邮箱')],
  [tr('工单号'), tr('当前工单编号')],
  [tr('客服昵称'), tr('当前坐席显示昵称')],
  [tr('品牌名'), tr('站点品牌名称')],
  [tr('当前套餐'), tr('客户当前生效套餐')],
  [tr('到期时间'), tr('当前套餐到期时间')],
  [tr('额外用量余额'), tr('当前额外用量可用余额')],
  [tr('最近订单号'), tr('客户最近一笔订单号')],
];

export const MANUAL_TEMPLATE_VARS: [string, string][] = [
  [tr('订单号'), tr('需核查的订单编号')],
  [tr('预计时间'), tr('如 10 分钟 / 1 小时')],
  [tr('补偿说明'), tr('补偿原因说明')],
  [tr('兑换码'), tr('签发的补偿码（签发后自动填入）')],
  [tr('补发金额'), tr('补发额外用量金额')],
  [tr('临时密码'), tr('一次性临时密码（重置后自动填入）')],
  [tr('补充说明'), tr('补充信息或时间点')],
  [tr('版本号'), tr('客户端版本号')],
  [tr('核查事项'), tr('需要核实的具体事项')],
];

const VAR_RE = /\{\{\s*([^{}]+?)\s*\}\}/g;

/** 提取模板中的所有去重变量名（按出现顺序） */
export function extractTemplateVars(content: string): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const m of content.matchAll(VAR_RE)) {
    const key = m[1].trim();
    if (key && !seen.has(key)) {
      seen.add(key);
      out.push(key);
    }
  }
  return out;
}

/** 替换模板变量，并返回尚未填值的变量列表 */
export function resolveTemplate(content: string, values: Record<string, string>): { text: string; missing: string[] } {
  const missing: string[] = [];
  const seenMissing = new Set<string>();
  const text = content.replace(VAR_RE, (full, rawKey: string) => {
    const key = rawKey.trim();
    const val = (values[key] ?? '').trim();
    if (val) return val;
    if (!seenMissing.has(key)) {
      seenMissing.add(key);
      missing.push(key);
    }
    return full;
  });
  return { text, missing };
}

/** 客服坐席头像展示（支持实图 / 首字母 / 耳机图标兜底、在线小绿点与待审批角标） */
export function AgentAvatar({
  src,
  name,
  size = 28,
  online,
  pending,
  className,
}: {
  src?: string | null;
  name?: string;
  size?: number;
  online?: boolean;
  pending?: boolean;
  className?: string;
}) {
  const [broken, setBroken] = useState(false);
  useEffect(() => {
    setBroken(false);
  }, [src]);
  const initial = (name || '').trim().slice(0, 1).toUpperCase();
  const resolved = src ? resolveApiUrl(src) : '';
  const showImg = !!resolved && !broken;

  return (
    <span
      className={cx(
        'relative inline-flex items-center justify-center rounded-full shrink-0 bg-[color-mix(in_srgb,var(--lx-accent)_14%,var(--lx-surface))] text-[color-mix(in_srgb,var(--lx-accent)_50%,var(--lx-text))] border border-[var(--lx-border-strong)] select-none',
        className,
      )}
      style={{ width: size, height: size, fontSize: Math.max(10, Math.round(size * 0.42)) }}
    >
      {showImg ? (
        <img
          src={resolved}
          alt={name || tr('客服头像')}
          onError={() => setBroken(true)}
          className="w-full h-full rounded-full object-cover"
        />
      ) : initial ? (
        <span className="font-semibold leading-none">{initial}</span>
      ) : (
        <Headphones size={Math.max(12, Math.round(size * 0.54))} />
      )}
      {online !== undefined && (
        <span
          className={cx(
            'absolute -right-0.5 -bottom-0.5 rounded-full border-2 border-[var(--lx-surface)]',
            online ? 'bg-[#16A34A]' : 'bg-[var(--lx-text-3)]',
          )}
          style={{ width: Math.max(8, Math.round(size * 0.3)), height: Math.max(8, Math.round(size * 0.3)) }}
        />
      )}
      {pending && (
        <span
          title={tr('新头像待管理员审批')}
          className="absolute -top-0.5 -right-0.5 w-3 h-3 rounded-full bg-[#D97706] border-2 border-[var(--lx-surface)]"
        />
      )}
    </span>
  );
}

export type GalleryStyle = { id: string; label: string; group: string; provider: string };
export type GalleryItem = { url: string; previewUrl: string; artist?: string; sourceUrl?: string; label?: string };

/** 互联网二次元 / 多风格头像库 + 本地上传 + 图片链接选择弹窗（工作台与管理员共用） */
export function SupportAvatarPickerModal({
  title = tr('更换客服头像'),
  currentUrl,
  pendingUrl,
  requireApproval = false,
  fetchGallery,
  onUploadFile,
  onSelectUrl,
  onClear,
  onClose,
}: {
  title?: string;
  currentUrl?: string;
  pendingUrl?: string;
  requireApproval?: boolean;
  fetchGallery: (style: string, seed: string) => Promise<{ styles: GalleryStyle[]; items: GalleryItem[]; error?: string }>;
  onUploadFile: (file: File) => Promise<{ pending?: boolean; avatarUrl?: string; pendingAvatarUrl?: string }>;
  onSelectUrl: (url: string) => Promise<{ pending?: boolean; avatarUrl?: string; pendingAvatarUrl?: string }>;
  onClear?: (pendingOnly?: boolean) => Promise<void>;
  onClose: () => void;
}) {
  const [tab, setTab] = useState<'anime' | 'other' | 'upload'>('anime');
  const [styles, setStyles] = useState<GalleryStyle[]>([]);
  const [styleId, setStyleId] = useState('anime_neko');
  const [items, setItems] = useState<GalleryItem[]>([]);
  const [loading, setLoading] = useState(false);
  const [galleryErr, setGalleryErr] = useState('');
  const [savingUrl, setSavingUrl] = useState<string | null>(null);
  const [customUrl, setCustomUrl] = useState('');
  const [uploading, setUploading] = useState(false);
  const fileRef = useRef<HTMLInputElement>(null);

  const loadGallery = useCallback(
    async (sid: string) => {
      setLoading(true);
      setGalleryErr('');
      try {
        const seed = `${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 6)}`;
        const res = await fetchGallery(sid, seed);
        if (res.styles?.length) setStyles(res.styles);
        setItems(res.items ?? []);
        if (res.error) setGalleryErr(res.error);
      } catch (e) {
        setGalleryErr(e instanceof ApiError ? e.message : tr('加载头像库失败'));
        setItems([]);
      } finally {
        setLoading(false);
      }
    },
    [fetchGallery],
  );

  useEffect(() => {
    if (tab !== 'upload') void loadGallery(styleId);
  }, [tab, styleId, loadGallery]);

  const animeStyles = styles.filter(s => s.group === 'anime');
  const otherStyles = styles.filter(s => s.group !== 'anime');

  const switchTab = (next: 'anime' | 'other' | 'upload') => {
    setTab(next);
    if (next === 'anime') setStyleId(animeStyles[0]?.id || 'anime_neko');
    if (next === 'other') setStyleId(otherStyles[0]?.id || 'illust_lorelei');
  };

  async function pickUrl(rawUrl: string) {
    if (!rawUrl.trim()) return;
    setSavingUrl(rawUrl);
    try {
      const r = await onSelectUrl(rawUrl.trim());
      showToast(r.pending ? tr('头像已提交管理员审批，通过后自动生效') : tr('客服头像已更新'));
      onClose();
    } catch (e) {
      showToast(e instanceof ApiError ? e.message : tr('设置头像失败'), 'err');
    } finally {
      setSavingUrl(null);
    }
  }

  async function handleFile(file?: File | null) {
    if (!file) return;
    if (file.size > 5 * 1024 * 1024) {
      showToast(tr('图片大小不能超过 5MB'), 'err');
      return;
    }
    setUploading(true);
    try {
      const r = await onUploadFile(file);
      showToast(r.pending ? tr('头像已提交管理员审批，通过后自动生效') : tr('客服头像已上传并生效'));
      onClose();
    } catch (e) {
      showToast(e instanceof ApiError ? e.message : tr('上传失败'), 'err');
    } finally {
      setUploading(false);
    }
  }

  return (
    <Modal title={title} onClose={onClose} wide>
      <div className="flex flex-col gap-3.5 max-h-[76vh] overflow-y-auto pr-0.5">
        {/* 当前头像与审批提示 */}
        <div className="flex flex-wrap items-center justify-between gap-3 p-3 rounded-xl border border-[var(--lx-border)] bg-[var(--lx-bg)]">
          <div className="flex items-center gap-3">
            <AgentAvatar src={currentUrl} size={46} pending={!!pendingUrl} />
            <div className="text-xs">
              <div className="font-medium text-[var(--lx-text)]">{tr('当前展示头像')}</div>
              <div className="text-[var(--lx-text-3)] mt-0.5">
                {requireApproval
                  ? tr('管理员已开启头像审批：提交的新头像将在审批通过后生效。')
                  : tr('选择或上传图片后将自动裁切为正方形并立即生效。')}
              </div>
            </div>
          </div>
          <div className="flex items-center gap-2">
            {pendingUrl && (
              <div className="inline-flex items-center gap-2 px-2.5 py-1.5 rounded-lg border border-[#D97706]/40 bg-[color-mix(in_srgb,#D97706_10%,var(--lx-surface))] text-xs">
                <img src={resolveApiUrl(pendingUrl)} alt={tr('待审批头像')} className="w-6 h-6 rounded-full object-cover" />
                <span className="text-[#B45309] dark:text-[#FBBF24] inline-flex items-center gap-1">
                  <Clock size={12} />{tr('待审批')}</span>
                {onClear && (
                  <button
                    type="button"
                    onClick={async () => {
                      await onClear(true);
                      showToast(tr('已撤回待审批头像'));
                      onClose();
                    }}
                    className="text-[11px] text-[var(--lx-text-2)] hover:text-[var(--lx-danger)] underline"
                  >{tr('撤回')}</button>
                )}
              </div>
            )}
            {currentUrl && onClear && (
              <Button
                size="sm"
                variant="quiet"
                onClick={async () => {
                  await onClear(false);
                  showToast(tr('已恢复默认头像'));
                  onClose();
                }}
              >
                <Trash2 size={13} />{tr('清除头像')}</Button>
            )}
          </div>
        </div>

        {/* 顶部模式切换 */}
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="inline-flex p-1 rounded-xl bg-[var(--lx-hover)] text-xs">
            {(
              [
                ['anime', tr('二次元头像库')],
                ['other', tr('插画 / 极简风格库')],
                ['upload', tr('本地上传 / 链接')],
              ] as const
            ).map(([k, label]) => (
              <button
                key={k}
                type="button"
                onClick={() => switchTab(k)}
                className={cx(
                  'px-3 py-1.5 rounded-lg transition-colors',
                  tab === k ? 'bg-[var(--lx-surface)] text-[var(--lx-text)] font-medium shadow-xs' : 'text-[var(--lx-text-2)] hover:text-[var(--lx-text)]',
                )}
              >
                {label}
              </button>
            ))}
          </div>
          {tab !== 'upload' && (
            <Button size="sm" onClick={() => void loadGallery(styleId)} disabled={loading}>
              <RefreshCw size={13} className={loading ? 'animate-spin' : undefined} />{tr('换一批')}</Button>
          )}
        </div>

        {/* 二次元 / 多风格画廊 */}
        {tab !== 'upload' && (
          <>
            <div className="flex flex-wrap gap-1.5">
              {(tab === 'anime'
                ? animeStyles.length
                  ? animeStyles
                  : [
                      { id: 'anime_neko', label: tr('二次元 · 猫娘'), group: 'anime', provider: 'nekos.best' },
                      { id: 'anime_waifu', label: tr('二次元 · 少女'), group: 'anime', provider: 'nekos.best' },
                      { id: 'anime_kitsune', label: tr('二次元 · 狐娘'), group: 'anime', provider: 'nekos.best' },
                      { id: 'anime_husbando', label: tr('二次元 · 少年'), group: 'anime', provider: 'nekos.best' },
                    ]
                : otherStyles.length
                  ? otherStyles
                  : [
                      { id: 'illust_lorelei', label: tr('手绘插画'), group: 'illust', provider: 'DiceBear' },
                      { id: 'illust_adventurer', label: tr('元气卡通'), group: 'illust', provider: 'DiceBear' },
                      { id: 'minimal_notionists', label: tr('极简线稿'), group: 'minimal', provider: 'DiceBear' },
                      { id: 'minimal_micah', label: tr('现代潮玩'), group: 'minimal', provider: 'DiceBear' },
                    ]
              ).map(st => (
                <button
                  key={st.id}
                  type="button"
                  onClick={() => setStyleId(st.id)}
                  className={cx(
                    'h-7 px-2.5 rounded-lg text-xs border transition-colors',
                    styleId === st.id
                      ? 'bg-[var(--lx-text)] text-[var(--lx-bg)] border-transparent font-medium'
                      : 'border-[var(--lx-border-strong)] text-[var(--lx-text-2)] hover:bg-[var(--lx-hover)]',
                  )}
                >
                  {st.label}
                </button>
              ))}
            </div>

            {galleryErr && (
              <div className="p-2.5 rounded-lg text-xs border border-[var(--lx-danger)]/30 bg-[color-mix(in_srgb,var(--lx-danger)_6%,var(--lx-surface))] text-[var(--lx-danger)]">
                {galleryErr}
              </div>
            )}

            <div className="grid grid-cols-3 sm:grid-cols-4 gap-2.5">
              {loading
                ? Array.from({ length: 8 }).map((_, i) => (
                    <div key={i} className="aspect-square rounded-xl bg-[var(--lx-hover)] animate-pulse" />
                  ))
                : items.map(it => {
                    const busy = savingUrl === it.url;
                    return (
                      <button
                        key={it.url}
                        type="button"
                        disabled={!!savingUrl}
                        onClick={() => void pickUrl(it.url)}
                        title={it.artist ? tr('画师：{0}（点击使用）', it.artist) : tr('点击选用此头像')}
                        className="group relative aspect-square rounded-xl overflow-hidden border border-[var(--lx-border)] bg-[var(--lx-bg)] hover:border-[var(--lx-accent)] focus-visible:outline-2 focus-visible:outline-[var(--lx-accent)] transition-[border-color,transform] duration-150 ease-[var(--lx-ease-out)] active:scale-[0.97]"
                      >
                        <img
                          src={resolveApiUrl(it.previewUrl || it.url)}
                          alt={it.artist || it.label || tr('候选头像')}
                          loading="lazy"
                          className="w-full h-full object-cover group-hover:scale-[1.04] transition-transform duration-200"
                        />
                        <div className="absolute inset-x-0 bottom-0 px-2 py-1 bg-gradient-to-t from-black/70 via-black/35 to-transparent text-[10.5px] text-white flex items-center justify-between gap-1 opacity-90 group-hover:opacity-100">
                          <span className="truncate">{it.artist || it.label || tr('点击选用')}</span>
                          {busy ? <RefreshCw size={11} className="animate-spin shrink-0" /> : <Check size={11} className="shrink-0 opacity-0 group-hover:opacity-100" />}
                        </div>
                      </button>
                    );
                  })}
            </div>
            {!loading && items.length === 0 && !galleryErr && (
              <div className="py-8 text-center text-xs text-[var(--lx-text-3)]">{tr('暂无可用图片，请点击「换一批」或切换其他风格库。')}</div>
            )}
          </>
        )}

        {/* 本地上传 / 自定义图片 URL */}
        {tab === 'upload' && (
          <div className="grid grid-cols-1 md:grid-cols-2 gap-3.5">
            <div className="p-4 rounded-xl border border-dashed border-[var(--lx-border-strong)] bg-[var(--lx-bg)] flex flex-col items-center justify-center gap-2.5 text-center">
              <ImagePlus size={22} className="text-[var(--lx-accent)]" />
              <div className="text-xs text-[var(--lx-text)] font-medium">{tr('从本地设备上传图片')}</div>
              <div className="text-[11px] text-[var(--lx-text-3)]">{tr('支持 PNG / JPEG / WebP / GIF，最大 5MB，自动居中裁方并去除隐私 EXIF')}</div>
              <input
                ref={fileRef}
                type="file"
                accept="image/png,image/jpeg,image/webp,image/gif"
                className="hidden"
                onChange={e => {
                  const f = e.target.files?.[0];
                  e.target.value = '';
                  void handleFile(f);
                }}
              />
              <Button variant="primary" size="sm" disabled={uploading} onClick={() => fileRef.current?.click()}>
                <Upload size={13} />
                {uploading ? tr('上传处理中…') : tr('选择本地图片')}
              </Button>
            </div>

            <form
              onSubmit={e => {
                e.preventDefault();
                void pickUrl(customUrl);
              }}
              className="p-4 rounded-xl border border-[var(--lx-border)] bg-[var(--lx-bg)] flex flex-col justify-between gap-3"
            >
              <div className="flex flex-col gap-1.5">
                <div className="text-xs font-medium text-[var(--lx-text)] flex items-center gap-1.5">
                  <Link2 size={14} className="text-[var(--lx-accent)]" />{tr('从网络图片链接拉取')}</div>
                <div className="text-[11px] text-[var(--lx-text-3)]">{tr('服务端会安全下载并转存为本地静态头像，不依赖外链可用性。')}</div>
                <input
                  type="url"
                  value={customUrl}
                  onChange={e => setCustomUrl(e.target.value)}
                  placeholder="https://example.com/avatar.png"
                  className={fieldCls}
                  style={{ ...fieldStyle, height: 34 }}
                  required
                />
              </div>
              <div className="flex justify-end">
                <Button type="submit" variant="primary" size="sm" disabled={!!savingUrl || !customUrl.trim()}>
                  {savingUrl ? tr('拉取保存中…') : tr('拉取并设为头像')}
                </Button>
              </div>
            </form>
          </div>
        )}
      </div>
    </Modal>
  );
}

/** 话术模板新建 / 编辑弹窗（支持一键插入自动与手动占位符变量） */
export function TemplateEditorModal({
  initial,
  onSave,
  onClose,
}: {
  initial?: QuickReplyTemplate | null;
  onSave: (payload: { title: string; shortcut: string; category: string; content: string }) => Promise<void>;
  onClose: () => void;
}) {
  const [title, setTitle] = useState(initial?.title ?? '');
  const [shortcut, setShortcut] = useState(initial?.shortcut ?? '');
  const [category, setCategory] = useState(initial?.category ?? 'general');
  const [content, setContent] = useState(initial?.content ?? '');
  const [busy, setBusy] = useState(false);
  const taRef = useRef<HTMLTextAreaElement>(null);

  const insertVar = (name: string) => {
    const token = `{{${name}}}`;
    const el = taRef.current;
    if (!el) {
      setContent(c => c + token);
      return;
    }
    const start = el.selectionStart ?? content.length;
    const end = el.selectionEnd ?? content.length;
    const next = content.slice(0, start) + token + content.slice(end);
    setContent(next);
    requestAnimationFrame(() => {
      el.focus();
      el.setSelectionRange(start + token.length, start + token.length);
    });
  };

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    if (!title.trim() || !content.trim()) return;
    setBusy(true);
    try {
      const sc = shortcut.trim();
      await onSave({
        title: title.trim(),
        shortcut: sc && !sc.startsWith('/') ? '/' + sc : sc,
        category,
        content: content.trim(),
      });
      onClose();
    } catch (x) {
      showToast(x instanceof ApiError ? x.message : tr('保存失败'), 'err');
    } finally {
      setBusy(false);
    }
  }

  return (
    <Modal title={initial ? tr('编辑话术模板：{0}', initial.title) : tr('新建客服话术模板')} onClose={onClose} wide>
      <form onSubmit={submit} className="flex flex-col gap-3.5">
        <div className="grid grid-cols-1 md:grid-cols-3 gap-3">
          <label className="text-xs text-[var(--lx-text-2)] flex flex-col gap-1">{tr('模板标题')}<input
              value={title}
              onChange={e => setTitle(e.target.value)}
              placeholder={tr('如：核查未到账订单')}
              className={fieldCls}
              style={{ ...fieldStyle, height: 34 }}
              required
            />
          </label>
          <label className="text-xs text-[var(--lx-text-2)] flex flex-col gap-1">{tr('快捷触发词（选填，如 /order）')}<input
              value={shortcut}
              onChange={e => setShortcut(e.target.value)}
              placeholder="/order"
              className={`${fieldCls} font-mono`}
              style={{ ...fieldStyle, height: 34 }}
            />
          </label>
          <label className="text-xs text-[var(--lx-text-2)] flex flex-col gap-1">{tr('所属分类')}<select
              value={category}
              onChange={e => setCategory(e.target.value)}
              className={fieldCls}
              style={{ ...fieldStyle, height: 34 }}
            >
              {SUPPORT_CATS.map(([k, l]) => (
                <option key={k} value={k}>
                  {l}
                </option>
              ))}
            </select>
          </label>
        </div>

        <label className="text-xs text-[var(--lx-text-2)] flex flex-col gap-1">{tr('话术正文（支持 ')}{tr('{{变量名}}')}{tr(' 自动/手动替换）')}<textarea
            ref={taRef}
            rows={5}
            value={content}
            onChange={e => setContent(e.target.value)}
            placeholder={tr('你好 {{用户昵称}}，你的订单 {{订单号}} 预计 {{预计时间}} 内处理完成…')}
            className={`${fieldCls} h-auto p-2.5 text-sm leading-relaxed`}
            style={fieldStyle}
            required
          />
        </label>

        <div className="p-3 rounded-xl border border-[var(--lx-border)] bg-[var(--lx-bg)] flex flex-col gap-2 text-xs">
          <div>
            <div className="text-[11px] font-medium text-[var(--lx-text-2)] mb-1">{tr('点击插入「自动替换变量」（发送时自动读取当前工单与客户信息）')}</div>
            <div className="flex flex-wrap gap-1.5">
              {AUTO_TEMPLATE_VARS.map(([k, hint]) => (
                <button
                  key={k}
                  type="button"
                  title={hint}
                  onClick={() => insertVar(k)}
                  className="px-2 py-0.5 rounded-md border border-[color-mix(in_srgb,var(--lx-accent)_35%,var(--lx-border))] bg-[color-mix(in_srgb,var(--lx-accent)_8%,var(--lx-surface))] text-[var(--lx-accent)] text-[11px] hover:bg-[color-mix(in_srgb,var(--lx-accent)_16%,var(--lx-surface))] transition-colors"
                >
                  + {`{{${k}}}`}
                </button>
              ))}
            </div>
          </div>
          <div>
            <div className="text-[11px] font-medium text-[var(--lx-text-2)] mb-1">{tr('点击插入「常用手动变量」（一键发送时弹出填空框供坐席填写，也可自行定义任意 ')}{tr('{{名称}}')}{tr('）')}</div>
            <div className="flex flex-wrap gap-1.5">
              {MANUAL_TEMPLATE_VARS.map(([k, hint]) => (
                <button
                  key={k}
                  type="button"
                  title={hint}
                  onClick={() => insertVar(k)}
                  className="px-2 py-0.5 rounded-md border border-[var(--lx-border-strong)] bg-[var(--lx-surface)] text-[var(--lx-text-2)] text-[11px] hover:text-[var(--lx-text)] hover:bg-[var(--lx-hover)] transition-colors"
                >
                  + {`{{${k}}}`}
                </button>
              ))}
            </div>
          </div>
        </div>

        <div className="flex justify-end gap-2 pt-1">
          <Button onClick={onClose}>{tr('取消')}</Button>
          <Button type="submit" variant="primary" disabled={busy}>
            {busy ? tr('保存中…') : tr('保存模板')}
          </Button>
        </div>
      </form>
    </Modal>
  );
}
