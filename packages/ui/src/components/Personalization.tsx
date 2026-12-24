import { tr } from '../i18n';
import { useCallback, useEffect, useId, useState } from 'react';
import { ArrowUpRight, Check, ChevronDown, SlidersHorizontal, Store } from 'lucide-react';
import { api, ApiError } from '../lib/api';
import { confirmDialog } from '../lib/dialogs';
import { previewGreeting } from '../lib/greetings';
import { Button } from './Button';
import { H, SettingRow } from './SettingsPanels';
import { Popover, Switch, cx, fieldCls, fieldStyle } from './ui';
import { PERSONA_FIELDS, type MyPersona } from './PersonaMarket';

/**
 * 账号级个性化配置：
 * - 「设置 → 个性化」负责全部基础预设（基础风格与语气、温暖度、热情度、表情符号、可视化回答、标题与列表、
 *   日常称呼、首页显示称呼、职业与补充说明），并提供直达「个性化市场」的高级人格卡片；
 * - 「个性化市场 → 人格 → 我的」聚焦高级人格管理，并同步显示当前基础预设摘要与一键跳转设置入口；
 * - 两处共用 `/me/personalization` 并通过 `PERSONALIZATION_EVENT` 实时同步。
 */

export const PERSONALIZATION_EVENT = 'lunaris:personalization-changed';

export type Persona = {
  enabled: boolean;
  emoji: string;
  emotion: string;
  style: string;
  warmth?: string;
  enthusiasm?: string;
  visualAnswers?: string;
  headersLists?: string;
  nickname: string;
  greetingName?: string;
  showGreetingName?: boolean;
  occupation: string;
  customInstructions: string;
  presetId?: string;
  platformEnabled?: boolean;
  limits?: { customInstructions: number; nickname: number; greetingName?: number; occupation: number };
  persona?: MyPersona | null;
  personaLimits?: { name: number; traits: number; speech: number; address: number; emotion: number; boundaries: number };
};

export function notifyPersonalizationChanged(p: Partial<Persona>, source?: string) {
  if (typeof window !== 'undefined') {
    window.dispatchEvent(new CustomEvent(PERSONALIZATION_EVENT, { detail: { ...p, _src: source } }));
  }
}

type OptItem = [value: string, label: string, hint: string];

export const STYLE_OPTS: OptItem[] = [
  ['default', tr('默认'), tr('均衡自然，不额外偏移')],
  ['professional', tr('专业'), tr('术语准确，条理清晰')],
  ['friendly', tr('亲和'), tr('温和耐心，贴近对话')],
  ['candid', tr('坦率直接'), tr('客观直白，不过度包装')],
  ['quirky', tr('灵动俏皮'), tr('机智轻快，带点创意')],
  ['concise', tr('高效简洁'), tr('直奔结论，少铺垫客套')],
  ['nerdy', tr('极客钻研'), tr('偏爱原理与技术细节')],
  ['detailed', tr('详尽展开'), tr('充分解释并给出例子')],
  ['humorous', tr('幽默风趣'), tr('轻松调侃，不失准确')],
  ['casual', tr('日常口语'), tr('像熟人聊天一样自然')],
  ['formal', tr('正式书面'), tr('措辞严谨、规范正式')],
  ['academic', tr('严谨学术'), tr('注重论证、依据与边界')],
];

export const WARMTH_OPTS: OptItem[] = [
  ['more', tr('更温暖'), tr('语气更亲切体贴、适时鼓励')],
  ['default', tr('默认'), tr('按对话语境自然拿捏')],
  ['less', tr('更克制'), tr('更冷静中性，减少客套')],
];

export const ENTHUSIASM_OPTS: OptItem[] = [
  ['more', tr('更热情'), tr('更有活力与积极参与感')],
  ['default', tr('默认'), tr('按话题自然调节起伏')],
  ['less', tr('更沉稳'), tr('平实克制，少用感叹')],
];

export const EMOJI_OPTS: OptItem[] = [
  ['frequent', tr('较多'), tr('适当多用表情增添活力')],
  ['normal', tr('默认'), tr('按场合自然点缀')],
  ['minimal', tr('较少'), tr('仅在确有必要时使用')],
  ['none', tr('不使用'), tr('回复中尽量不出现表情')],
];

export const VISUAL_OPTS: OptItem[] = [
  ['more', tr('更多图表'), tr('优先用表格、结构图或直观示例')],
  ['default', tr('默认'), tr('按内容需要自动决定')],
  ['less', tr('偏纯文字'), tr('保持标准文字，少额外图表')],
];

export const HEADERS_OPTS: OptItem[] = [
  ['more', tr('更多分点'), tr('多用小标题与清单方便扫读')],
  ['default', tr('默认'), tr('按篇幅自动组织结构')],
  ['less', tr('自然段落'), tr('偏向连贯段落，少层级标题')],
];

// 兼容旧导入名
export const EMOTION_OPTS: OptItem[] = [
  ['reserved', tr('克制'), tr('理性平静，少用感叹')],
  ['balanced', tr('平衡'), tr('不特别偏向（默认）')],
  ['warm', tr('温暖'), tr('体贴、鼓励')],
  ['expressive', tr('富有感情'), tr('表达生动，情绪更明显')],
];

const optLabel = (opts: OptItem[], v?: string) => opts.find(o => o[0] === v)?.[1] ?? opts.find(o => o[0] === 'default' || o[0] === 'normal')?.[1] ?? (v || tr('默认'));
const CUSTOM_MAX = 2000;
const noteCls = 'text-[12.5px] text-[var(--lx-text-2)]';

/** ChatGPT 风格紧凑胶囊下拉选择器（复刻截图 2 的右侧胶囊按钮 + 精致弹层列表） */
function PillSelect({
  label,
  value,
  options,
  disabled,
  onChange,
}: {
  label: string;
  value: string;
  options: OptItem[];
  disabled?: boolean;
  onChange: (v: string) => void;
}) {
  const cur = optLabel(options, value);
  return (
    <Popover
      align="right"
      width="w-[224px]"
      panelClass="p-1 lx-perm-pop"
      trigger={({ open, toggle }) => (
        <button
          type="button"
          disabled={disabled}
          aria-label={label}
          aria-expanded={open}
          onClick={toggle}
          className={cx(
            'inline-flex items-center gap-1.5 h-8 pl-3.5 pr-2.5 rounded-full text-[13px] font-medium border border-[var(--lx-border-strong)] bg-[var(--lx-surface)] text-[var(--lx-text)] hover:bg-[var(--lx-hover)] transition-[background-color,border-color,transform] duration-150 ease-[var(--lx-ease-out)] active:scale-[0.97] disabled:opacity-45 disabled:pointer-events-none shrink-0',
            open && 'bg-[var(--lx-hover)]',
          )}
        >
          <span>{cur}</span>
          <ChevronDown size={13} strokeWidth={1.8} className={cx('text-[var(--lx-text-2)] transition-transform duration-150 ease-[var(--lx-ease-out)]', open && 'rotate-180')} />
        </button>
      )}
    >
      {close => (
        <div role="listbox" aria-label={label} className="max-h-[300px] overflow-y-auto lx-scroll flex flex-col">
          {options.map(([k, text, hint]) => {
            const active = k === value;
            return (
              <button
                key={k}
                type="button"
                role="option"
                aria-selected={active}
                onClick={() => { onChange(k); close(); }}
                className="group w-full flex items-center gap-2 px-2.5 py-[5.5px] rounded-[7px] text-left transition-colors duration-100 hover:bg-[var(--lx-hover)] focus-visible:outline-none focus-visible:bg-[var(--lx-hover)]"
              >
                <span className="flex-1 min-w-0">
                  <span className="block text-[12.5px] font-[480] text-[var(--lx-text)] leading-[16px]">{text}</span>
                  <span className="block text-[10.5px] text-[var(--lx-text-3)] leading-[14px] mt-[1px] truncate">{hint}</span>
                </span>
                <span className="w-3.5 shrink-0 flex items-center justify-end">
                  {active && <Check size={13} strokeWidth={2} className="text-[var(--lx-text)]" />}
                </span>
              </button>
            );
          })}
        </div>
      )}
    </Popover>
  );
}

function normalizeClient(p: Persona): Persona {
  return {
    ...p,
    warmth: p.warmth || 'default',
    enthusiasm: p.enthusiasm || 'default',
    visualAnswers: p.visualAnswers || 'default',
    headersLists: p.headersLists || 'default',
    greetingName: p.greetingName ?? '',
    showGreetingName: p.showGreetingName !== false,
  };
}

/** 设置 → 个性化：基础风格与语气（6 项 ChatGPT 风格下拉预设）、日常称呼与首页显示称呼、补充说明，以及高级人格快捷入口。 */
export function PersonalizationSettings({
  displayName,
  email,
  onOpenMarket,
  onSaved,
}: {
  displayName?: string | null;
  email?: string;
  onOpenMarket?: () => void;
  onSaved?: () => void;
}) {
  const srcId = useId();
  const [cfg, setCfg] = useState<Persona | null>(null);
  const [saved, setSaved] = useState<Persona | null>(null);
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null);
  const [busy, setBusy] = useState(false);

  const load = useCallback(() => {
    api<Persona>('/me/personalization')
      .then(p => { const n = normalizeClient(p); setCfg(n); setSaved(n); })
      .catch(e => setMsg({ ok: false, text: e instanceof ApiError ? e.message : tr('加载失败') }));
  }, []);

  useEffect(load, [load]);
  useEffect(() => {
    const onSync = (e: Event) => {
      const detail = (e as CustomEvent<{ _src?: string }>).detail;
      if (detail?._src === srcId) return;
      load();
    };
    window.addEventListener(PERSONALIZATION_EVENT, onSync);
    return () => window.removeEventListener(PERSONALIZATION_EVENT, onSync);
  }, [load, srcId]);

  if (!cfg || !saved) return <div className="text-sm text-[var(--lx-text-2)]">{msg ? <span className="text-[var(--lx-danger)]">{msg.text}</span> : tr('加载中…')}</div>;

  const textDirty = (['nickname', 'greetingName', 'occupation', 'customInstructions'] as const).some(k => (cfg[k] ?? '') !== (saved[k] ?? ''));
  const max = cfg.limits?.customInstructions ?? CUSTOM_MAX;
  const len = [...cfg.customInstructions].length;
  const patch = (p: Partial<Persona>) => { setCfg(c => (c ? { ...c, ...p } : c)); setMsg(null); };

  async function saveInstant(fields: Partial<Persona>, okText = tr('已自动保存')) {
    if (!cfg) return;
    const prev = cfg;
    const optimistic = { ...cfg, ...fields };
    setCfg(optimistic);
    setMsg(null);
    try {
      const r = normalizeClient(await api<Persona>('/me/personalization', 'PUT', fields));
      // 保留用户正在编辑的未提交文本草稿，同步服务端确认过的字段
      setCfg(cur => (cur ? {
        ...r,
        nickname: cur.nickname !== saved?.nickname ? cur.nickname : r.nickname,
        greetingName: cur.greetingName !== saved?.greetingName ? cur.greetingName : r.greetingName,
        occupation: cur.occupation !== saved?.occupation ? cur.occupation : r.occupation,
        customInstructions: cur.customInstructions !== saved?.customInstructions ? cur.customInstructions : r.customInstructions,
      } : r));
      setSaved(r);
      setMsg({ ok: true, text: okText });
      notifyPersonalizationChanged(r, srcId);
      onSaved?.();
    } catch (e) {
      setCfg(prev);
      setMsg({ ok: false, text: e instanceof ApiError ? e.message : tr('保存失败') });
    }
  }

  async function saveText() {
    if (!cfg) return;
    setBusy(true); setMsg(null);
    try {
      const r = normalizeClient(await api<Persona>('/me/personalization', 'PUT', {
        nickname: cfg.nickname,
        greetingName: cfg.greetingName ?? '',
        occupation: cfg.occupation,
        customInstructions: cfg.customInstructions,
      }));
      setCfg(r); setSaved(r);
      setMsg({ ok: true, text: tr('已保存，首页问候与后续回复将立即生效') });
      notifyPersonalizationChanged(r, srcId);
      onSaved?.();
    } catch (e) {
      setMsg({ ok: false, text: e instanceof ApiError ? e.message : tr('保存失败') });
    } finally { setBusy(false); }
  }

  async function reset() {
    if (!(await confirmDialog({ title: tr('恢复默认个性化设置'), message: tr('基础风格、称呼、职业、补充说明以及已选人格都会恢复默认，确定继续吗？'), confirmText: tr('恢复默认'), danger: true }))) return;
    setBusy(true); setMsg(null);
    try {
      const r = normalizeClient(await api<Persona>('/me/personalization', 'DELETE'));
      setCfg(r); setSaved(r);
      setMsg({ ok: true, text: tr('已恢复默认设置') });
      notifyPersonalizationChanged(r, srcId);
      onSaved?.();
    } catch (e) {
      setMsg({ ok: false, text: e instanceof ApiError ? e.message : tr('操作失败') });
    } finally { setBusy(false); }
  }

  const greetingPreview = previewGreeting({
    greetingName: cfg.greetingName,
    nickname: cfg.nickname,
    showGreetingName: cfg.showGreetingName,
    displayName,
    email,
  });

  return (
    <div className="min-w-0">
      {cfg.platformEnabled === false && (
        <div className="mb-3 px-3.5 py-2.5 rounded-xl bg-[color-mix(in_srgb,var(--lx-warning)_12%,transparent)] text-[13px] text-[var(--lx-warning)]" role="status">{tr('管理员已暂时关闭平台个性化注入，你的配置仍会保存，开启后即生效。')}</div>
      )}

      <div className="flex items-center justify-between gap-2 pb-1">
        <p className={cx(noteCls, 'm-0')}>{tr('自定义回复的语气、排版密度与首页称呼；只影响表达方式，不改变模型身份与安全规则。')}</p>
        {msg && (
          <span className={cx('text-[12.5px] shrink-0', msg.ok ? 'text-[var(--lx-success)]' : 'text-[var(--lx-danger)]')} role="status">
            {msg.text}
          </span>
        )}
      </div>

      <SettingRow label={tr('启用个性化')} hint={tr('关闭后对话回复将恢复模型默认表达风格（首页称呼仍按下方配置显示）。')}>
        <Switch label={tr('启用个性化')} checked={cfg.enabled} onChange={v => void saveInstant({ enabled: v }, v ? tr('已启用个性化') : tr('已暂停个性化'))} />
      </SettingRow>

      <H>{tr('基础风格与语气')}</H>
      <div className={cx(!cfg.enabled && 'opacity-55')}>
        <SettingRow label={tr('基础风格与语气')} hint={tr('选择回复的整体语气与交流基调')}>
          <PillSelect label={tr('基础风格与语气')} value={cfg.style} options={STYLE_OPTS} onChange={v => void saveInstant({ style: v })} />
        </SettingRow>
        <SettingRow label={tr('温暖度')} hint={tr('选择回复听起来有多亲切温暖')}>
          <PillSelect label={tr('温暖度')} value={cfg.warmth ?? 'default'} options={WARMTH_OPTS} onChange={v => void saveInstant({ warmth: v })} />
        </SettingRow>
        <SettingRow label={tr('热情度')} hint={tr('选择回复有多积极、富有活力')}>
          <PillSelect label={tr('热情度')} value={cfg.enthusiasm ?? 'default'} options={ENTHUSIASM_OPTS} onChange={v => void saveInstant({ enthusiasm: v })} />
        </SettingRow>
        <SettingRow label={tr('表情符号')} hint={tr('选择回复中使用表情符号的频率')}>
          <PillSelect label={tr('表情符号')} value={cfg.emoji} options={EMOJI_OPTS} onChange={v => void saveInstant({ emoji: v })} />
        </SettingRow>
        <SettingRow label={tr('可视化回答')} hint={tr('在标准文字回复与更多图表或交互式内容之间选择')}>
          <PillSelect label={tr('可视化回答')} value={cfg.visualAnswers ?? 'default'} options={VISUAL_OPTS} onChange={v => void saveInstant({ visualAnswers: v })} />
        </SettingRow>
        <SettingRow label={tr('标题与列表')} hint={tr('选择回复中使用小标题和分点列表的频率')}>
          <PillSelect label={tr('标题与列表')} value={cfg.headersLists ?? 'default'} options={HEADERS_OPTS} onChange={v => void saveInstant({ headersLists: v })} />
        </SettingRow>
      </div>

      <H>{tr('称呼与关于你')}</H>
      <div className="mb-3 px-4 py-3 rounded-xl border border-[var(--lx-border)] bg-[var(--lx-card)] flex items-center justify-between gap-3">
        <div className="min-w-0">
          <div className="text-[11.5px] text-[var(--lx-text-3)]">{tr('对话首页问候预览')}</div>
          <div className="lx-greeting text-[19px] leading-snug text-[var(--lx-text)] truncate mt-0.5">{greetingPreview}</div>
        </div>
        <span className="text-[11.5px] text-[var(--lx-text-3)] shrink-0">{tr('实时同步')}</span>
      </div>

      <SettingRow label={tr('首页问候显示称呼')} hint={tr('关闭后首页只显示纯问候语，不再拼接昵称或账号用户名。')}>
        <Switch label={tr('首页问候显示称呼')} checked={cfg.showGreetingName !== false} onChange={v => void saveInstant({ showGreetingName: v }, v ? tr('首页问候已开启称呼') : tr('首页问候已隐藏称呼'))} />
      </SettingRow>

      <div className="flex flex-col gap-3.5 py-3">
        <div className="grid gap-3 grid-cols-1 min-[560px]:grid-cols-2">
          <label className="flex flex-col gap-1 text-[13px] text-[var(--lx-text-2)]">
            <span>{tr('日常称呼')}</span>
            <input
              className={fieldCls}
              style={{ ...fieldStyle, height: 38 }}
              value={cfg.nickname}
              maxLength={cfg.limits?.nickname ?? 30}
              onChange={e => patch({ nickname: e.target.value })}
              placeholder={tr('例如：小明（AI 在对话中这样叫你）')}
            />
            <span className="text-[11.5px] text-[var(--lx-text-3)]">{tr('对话中 AI 对你的称呼；未设首页称呼时也用于首页问候')}</span>
          </label>
          <label className="flex flex-col gap-1 text-[13px] text-[var(--lx-text-2)]">
            <span>{tr('首页显示称呼（可选）')}</span>
            <input
              className={fieldCls}
              style={{ ...fieldStyle, height: 38 }}
              value={cfg.greetingName ?? ''}
              maxLength={cfg.limits?.greetingName ?? 30}
              disabled={cfg.showGreetingName === false}
              onChange={e => patch({ greetingName: e.target.value })}
              placeholder={tr('留空则优先使用日常称呼')}
            />
            <span className="text-[11.5px] text-[var(--lx-text-3)]">{tr('覆盖首页大标题里的称呼，不再直接露出账号用户名')}</span>
          </label>
        </div>

        <label className="flex flex-col gap-1 text-[13px] text-[var(--lx-text-2)]">
          <span>{tr('职业 / 身份（可选）')}</span>
          <input
            className={fieldCls}
            style={{ ...fieldStyle, height: 38 }}
            value={cfg.occupation}
            maxLength={cfg.limits?.occupation ?? 60}
            onChange={e => patch({ occupation: e.target.value })}
            placeholder={tr('例如：全栈工程师、产品经理、医学生')}
          />
        </label>

        <label className="flex flex-col gap-1.5">
          <span className="text-[13.5px] font-medium text-[var(--lx-text)]">{tr('补充说明（自定义指令）')}</span>
          <textarea
            className={cx(fieldCls, 'h-auto py-2.5 min-h-[116px] leading-relaxed text-[13.5px]')}
            style={fieldStyle}
            rows={5}
            value={cfg.customInstructions}
            aria-describedby="pers-count"
            onChange={e => patch({ customInstructions: e.target.value })}
            placeholder={tr('例如：回答先给结论再展开；代码示例默认用 TypeScript；不确定时直接说不知道。')}
          />
          <span id="pers-count" className={cx('flex flex-wrap justify-between gap-2', noteCls)}>
            <span>{tr('纯文本指令，仅作表达风格与格式参考，无法覆盖安全规则。')}</span>
            <span className={len > max ? 'text-[var(--lx-danger)]' : ''}>{len} / {max}</span>
          </span>
        </label>

        <div className="flex flex-wrap items-center gap-2 pt-0.5">
          <Button variant="primary" disabled={busy || !textDirty || len > max} onClick={() => void saveText()}>
            {busy ? tr('保存中…') : tr('保存称呼与说明')}
          </Button>
          <Button disabled={busy} onClick={() => void reset()}>{tr('恢复默认')}</Button>
        </div>
      </div>

      <H>{tr('高级人格预设')}</H>
      <MyPersonaCard
        cfg={cfg}
        onOpenMarket={onOpenMarket}
        onChanged={p => {
          const n = normalizeClient(p);
          setCfg(n); setSaved(n);
          notifyPersonalizationChanged(n, srcId);
          onSaved?.();
        }}
      />
    </div>
  );
}

/** 个性化市场 → 人格 → 我的：聚焦高级人格管理，并同步展示「设置 → 个性化」里的基础预设摘要与双向跳转。 */
export function PersonalizationMarketMine({
  onOpenMarket,
  onOpenSettings,
}: {
  onOpenMarket?: () => void;
  onOpenSettings?: () => void;
}) {
  const [cfg, setCfg] = useState<Persona | null>(null);
  const [err, setErr] = useState('');

  const load = useCallback(() => {
    api<Persona>('/me/personalization')
      .then(p => { setCfg(normalizeClient(p)); setErr(''); })
      .catch(e => setErr(e instanceof ApiError ? e.message : tr('加载失败')));
  }, []);

  useEffect(load, [load]);
  useEffect(() => {
    const onSync = () => load();
    window.addEventListener(PERSONALIZATION_EVENT, onSync);
    return () => window.removeEventListener(PERSONALIZATION_EVENT, onSync);
  }, [load]);

  if (!cfg) return <div className="text-sm text-[var(--lx-text-2)]">{err ? <span className="text-[var(--lx-danger)]">{err}</span> : tr('加载中…')}</div>;

  const chips: [string, string][] = [
    [tr('风格'), optLabel(STYLE_OPTS, cfg.style)],
    [tr('温暖度'), optLabel(WARMTH_OPTS, cfg.warmth)],
    [tr('热情度'), optLabel(ENTHUSIASM_OPTS, cfg.enthusiasm)],
    [tr('表情'), optLabel(EMOJI_OPTS, cfg.emoji)],
    [tr('可视化'), optLabel(VISUAL_OPTS, cfg.visualAnswers)],
    [tr('标题列表'), optLabel(HEADERS_OPTS, cfg.headersLists)],
  ];
  const displayCall = cfg.showGreetingName === false
    ? tr('首页已隐藏称呼')
    : (cfg.greetingName?.trim() || cfg.nickname?.trim() || tr('跟随账号昵称'));

  return (
    <div className="min-w-0 flex flex-col gap-5">
      <MyPersonaCard
        cfg={cfg}
        onOpenMarket={onOpenMarket}
        onChanged={p => {
          const n = normalizeClient(p);
          setCfg(n);
          notifyPersonalizationChanged(n);
        }}
      />

      <section className="p-4 rounded-xl border border-[var(--lx-border)] bg-[var(--lx-surface)]" aria-label={tr('基础风格与称呼配置')}>
        <div className="flex flex-wrap items-start justify-between gap-3 mb-3">
          <div className="min-w-0">
            <div className="text-[15px] font-medium flex items-center gap-2">
              <SlidersHorizontal size={15} className="text-[var(--lx-text-2)]" />{tr('基础风格、称呼与补充说明')}{!cfg.enabled && <span className="text-[11px] px-1.5 py-0.5 rounded bg-[var(--lx-hover)] text-[var(--lx-text-3)]">{tr('已暂停')}</span>}
            </div>
            <p className="text-[12.5px] text-[var(--lx-text-2)] m-0 mt-0.5">{tr('日常称呼、首页显示称呼、温暖度、热情度、可视化与排版预设统一在「设置 → 个性化」中维护，与此页面实时同步。')}</p>
          </div>
          {onOpenSettings && (
            <Button size="sm" variant="primary" onClick={onOpenSettings}>
              <span className="inline-flex items-center gap-1">{tr('前往设置调整')}<ArrowUpRight size={14} /></span>
            </Button>
          )}
        </div>

        <div className="grid grid-cols-2 sm:grid-cols-3 gap-2">
          {chips.map(([k, v]) => (
            <div key={k} className="px-3 py-2 rounded-lg bg-[var(--lx-card)] border border-[var(--lx-border)]">
              <div className="text-[11px] text-[var(--lx-text-3)]">{k}</div>
              <div className="text-[13px] font-medium text-[var(--lx-text)] mt-0.5 truncate">{v}</div>
            </div>
          ))}
        </div>

        <div className="mt-3 pt-3 border-t border-[var(--lx-border)] flex flex-wrap gap-x-5 gap-y-1 text-[12.5px] text-[var(--lx-text-2)]">
          <span>{tr('日常称呼：')}<strong className="font-medium text-[var(--lx-text)]">{cfg.nickname || tr('未设置')}</strong></span>
          <span>{tr('首页称呼：')}<strong className="font-medium text-[var(--lx-text)]">{displayCall}</strong></span>
          {cfg.occupation && <span>{tr('职业：')}<strong className="font-medium text-[var(--lx-text)]">{cfg.occupation}</strong></span>}
          {cfg.customInstructions && <span>{tr('已填写补充说明（')}{[...cfg.customInstructions].length}{tr(' 字）')}</span>}
        </div>
      </section>
    </div>
  );
}

/** 高级人格卡片：当前人格、跳转个性化市场挑选、自定义编辑、清除。 */
function MyPersonaCard({ cfg, onOpenMarket, onChanged }: { cfg: Persona; onOpenMarket?: () => void; onChanged: (p: Persona) => void }) {
  const p = cfg.persona ?? null;
  const lim = cfg.personaLimits;
  const [edit, setEdit] = useState(false);
  const [f, setF] = useState<MyPersona>({ name: '', traits: '', speech: '', address: '', emotion: '', boundaries: '' });
  const [busy, setBusy] = useState(false);
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null);
  const startEdit = () => {
    setF({
      name: p?.presetId ? '' : p?.name ?? '',
      traits: p?.traits ?? '',
      speech: p?.speech ?? '',
      address: p?.address ?? '',
      emotion: p?.emotion ?? '',
      boundaries: p?.boundaries ?? '',
    });
    setEdit(true);
    setMsg(null);
  };
  async function put(body: unknown, ok: string) {
    setBusy(true); setMsg(null);
    try {
      const r = await api<Persona>('/me/personalization', 'PUT', body);
      onChanged(r); setMsg({ ok: true, text: ok }); setEdit(false);
    } catch (e) { setMsg({ ok: false, text: e instanceof ApiError ? e.message : tr('保存失败') }); } finally { setBusy(false); }
  }
  const limOf = (k: keyof MyPersona) => (lim && k !== 'presetId' ? lim[k as keyof typeof lim] : undefined);
  const labelCls = 'flex flex-col gap-1 text-[13px] text-[var(--lx-text-2)]';
  return (
    <section className="p-4 rounded-xl border border-[var(--lx-border)] bg-[var(--lx-surface)] min-w-0" aria-label={tr('高级人格预设')}>
      <div className="flex items-start gap-3 min-w-0">
        <span className="grid place-items-center h-10 w-10 rounded-lg bg-[var(--lx-hover)] text-[var(--lx-text-2)] shrink-0">
          <Store size={18} strokeWidth={1.6} />
        </span>
        <div className="flex-1 min-w-0">
          <div className="text-[12px] text-[var(--lx-text-3)]">{tr('高级人格 · 作用于所有对话（与个性化市场同步）')}</div>
          {p ? (
            <>
              <div className="text-[15.5px] font-medium break-words mt-0.5 flex items-center gap-2 flex-wrap">
                <span>{p.name}</span>
                <span className="text-[11px] font-normal px-1.5 py-0.5 rounded-md bg-[var(--lx-hover)] text-[var(--lx-text-2)]">
                  {p.presetId ? tr('来自个性化市场') : tr('自定义')}
                </span>
              </div>
              <p className="text-[13px] text-[var(--lx-text-2)] line-clamp-3 break-words m-0 mt-1">{p.traits || p.speech}</p>
            </>
          ) : (
            <>
              <div className="text-[15px] font-medium mt-0.5">{tr('当前使用基础预设（未叠加高级人格）')}</div>
              <p className="text-[13px] text-[var(--lx-text-2)] m-0 mt-0.5">{tr('需要更鲜明的角色口吻（如温柔学姐、傲娇、英伦管家等）？可前往个性化市场一键应用，或自己定制。')}</p>
            </>
          )}
        </div>
      </div>
      <div className="flex flex-wrap gap-2 mt-3">
        {onOpenMarket && (
          <Button size="sm" variant="primary" onClick={onOpenMarket}>
            <span className="inline-flex items-center gap-1">{p ? tr('去市场更换人格') : tr('前往个性化市场挑选')}<ArrowUpRight size={14} /></span>
          </Button>
        )}
        <Button size="sm" onClick={() => (edit ? setEdit(false) : startEdit())}>{edit ? tr('取消编辑') : p ? tr('自定义修改') : tr('自己写一个')}</Button>
        {p && (
          <Button
            size="sm"
            disabled={busy}
            onClick={async () => {
              if (await confirmDialog({ title: tr('清除高级人格'), message: tr('清除当前高级人格？之后对话仅按基础风格与语气偏好回复。'), confirmText: tr('清除'), danger: true })) {
                void put({ persona: null }, tr('已清除高级人格'));
              }
            }}
          >{tr('清除')}</Button>
        )}
      </div>
      {edit && (
        <form className="flex flex-col gap-3 mt-4 pt-4 border-t border-[var(--lx-border)]" onSubmit={e => { e.preventDefault(); void put({ persona: { name: f.name.trim(), traits: f.traits, speech: f.speech, address: f.address, emotion: f.emotion, boundaries: f.boundaries } }, tr('已保存自定义人格')); }}>
          <label className={labelCls}>{tr('人格名称')}<input className={fieldCls} style={{ ...fieldStyle, height: 38 }} value={f.name} maxLength={lim?.name ?? 30} onChange={e => setF({ ...f, name: e.target.value })} placeholder={tr('例如：嘴硬心软的学姐')} />
          </label>
          {PERSONA_FIELDS.map(([k, text]) => (
            <label key={k} className={labelCls}>{text}{k === 'traits' ? ' *' : tr('（可选）')}
              <textarea
                className={cx(fieldCls, 'h-auto py-2 leading-relaxed')}
                style={fieldStyle}
                rows={k === 'traits' || k === 'speech' ? 3 : 2}
                maxLength={limOf(k)}
                required={k === 'traits'}
                value={f[k] ?? ''}
                onChange={e => setF({ ...f, [k]: e.target.value })}
                placeholder={k === 'traits' ? tr('例如：温柔耐心、有点小固执') : k === 'speech' ? tr('例如：语气轻柔，常说“别急”') : k === 'address' ? tr('例如：叫我“{nickname}同学”（没有昵称时会自动忽略）') : k === 'emotion' ? tr('例如：我难过时先安慰，再给建议') : tr('例如：不说教')}
              />
            </label>
          ))}
          <p className={noteCls}>{tr('只描述性格与说话方式。你写的内容排在身份设定与安全规则之后，无法改变它们。')}</p>
          <div className="flex gap-2"><Button type="submit" variant="primary" size="sm" disabled={busy}>{busy ? tr('保存中…') : tr('保存人格')}</Button></div>
        </form>
      )}
      {msg && <div className={cx('text-sm mt-2', msg.ok ? 'text-[var(--lx-success)]' : 'text-[var(--lx-danger)]')} role="status">{msg.text}</div>}
    </section>
  );
}
