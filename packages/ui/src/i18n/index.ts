/**
 * 轻量多语言：源码里的中文就是键，tr('共 {0} 条', n) 在其它语言下查词典，查不到时显示中文原文。
 * 语言在模块加载时确定（支持 Top-Level await 按需懒加载当前语种词典，不拖慢主包体积），
 * 切换语言若实际语种改变则刷新页面；若仅切换“跟随系统”与当前语种一致则立即通知 UI 更新而不回弹。
 * 选择只保存在本设备：界面与管理后台各自一项。新增文案后运行 `npm run i18n:check`。
 */
export type Lang = 'zh-CN' | 'zh-TW' | 'en' | 'ja' | 'ko' | 'fr' | 'de' | 'es';
export type LangScope = 'app' | 'admin';
/** system = 跟随系统；仅 admin 可用的 app = 跟随界面语言 */
export type LangChoice = Lang | 'system' | 'app';

export const LANGUAGES: { id: Lang; label: string; locale: string }[] = [
  { id: 'zh-CN', label: '\u7b80\u4f53\u4e2d\u6587', locale: 'zh-CN' },
  { id: 'zh-TW', label: '\u7e41\u9ad4\u4e2d\u6587', locale: 'zh-TW' },
  { id: 'en', label: 'English', locale: 'en-US' },
  { id: 'ja', label: '\u65e5\u672c\u8a9e', locale: 'ja-JP' },
  { id: 'ko', label: '\ud55c\uad6d\uc5b4', locale: 'ko-KR' },
  { id: 'fr', label: 'Fran\u00e7ais', locale: 'fr-FR' },
  { id: 'de', label: 'Deutsch', locale: 'de-DE' },
  { id: 'es', label: 'Espa\u00f1ol', locale: 'es-ES' },
];

const LANG_SET = new Set<string>(LANGUAGES.map(l => l.id));
const LOCALE_MAP: Record<Lang, string> = Object.fromEntries(LANGUAGES.map(l => [l.id, l.locale])) as Record<Lang, string>;
const LABEL_MAP: Record<Lang, string> = Object.fromEntries(LANGUAGES.map(l => [l.id, l.label])) as Record<Lang, string>;

const KEY: Record<LangScope, string> = { app: 'lx.lang', admin: 'lx.lang.admin' };
const SCOPE_KEY = 'lx.lang.scope';

const read = (store: () => Storage, key: string) => { try { return store().getItem(key); } catch { return null; } };
const write = (store: () => Storage, key: string, value: string) => { try { store().setItem(key, value); } catch { /* 隐私模式 */ } };

/** 将任意 BCP-47 语言标签（如 zh-Hant-HK、zh_TW、ja-JP、ko、fr-CA 等）映射为受支持的 Lang。 */
export function matchLocale(raw: string | undefined | null): Lang | null {
  if (!raw) return null;
  const tag = raw.trim().toLowerCase().replace(/_/g, '-');
  if (!tag) return null;
  if (tag === 'zh-tw' || tag === 'zh-hk' || tag === 'zh-mo' || tag.startsWith('zh-hant') || /-tw\b|-hk\b|-mo\b/.test(tag) && tag.startsWith('zh')) {
    return 'zh-TW';
  }
  if (tag === 'zh' || tag.startsWith('zh-')) return 'zh-CN';
  if (tag === 'ja' || tag.startsWith('ja-')) return 'ja';
  if (tag === 'ko' || tag.startsWith('ko-')) return 'ko';
  if (tag === 'fr' || tag.startsWith('fr-')) return 'fr';
  if (tag === 'de' || tag.startsWith('de-')) return 'de';
  if (tag === 'es' || tag.startsWith('es-')) return 'es';
  if (tag === 'en' || tag.startsWith('en-')) return 'en';
  return null;
}

/** 检测系统语言：依次检查 navigator.languages、navigator.language 与 Intl locale；无法识别时默认英文。 */
export function detectSystemLang(): Lang {
  const candidates: string[] = [];
  if (typeof navigator !== 'undefined') {
    if (Array.isArray(navigator.languages)) candidates.push(...navigator.languages);
    if (navigator.language) candidates.push(navigator.language);
    const legacy = (navigator as Navigator & { userLanguage?: string }).userLanguage;
    if (legacy) candidates.push(legacy);
  }
  try {
    const intlLocale = Intl.DateTimeFormat().resolvedOptions().locale;
    if (intlLocale) candidates.push(intlLocale);
  } catch { /* ignore */ }
  for (const c of candidates) {
    const hit = matchLocale(c);
    if (hit) return hit;
  }
  return 'en';
}

export function normalizeLang(raw: string | null | undefined): Lang | null {
  if (!raw) return null;
  if (LANG_SET.has(raw)) return raw as Lang;
  return matchLocale(raw);
}

export function getLangChoice(scope: LangScope = 'app'): LangChoice {
  const v = read(() => localStorage, KEY[scope]);
  if (v === 'system') return 'system';
  if (v === 'app' && scope === 'admin') return 'app';
  const norm = normalizeLang(v);
  if (norm) return norm;
  return scope === 'admin' ? 'app' : 'system';
}

export function resolveLang(scope: LangScope): Lang {
  const v = getLangChoice(scope);
  if (v === 'app') return resolveLang('app');
  return v === 'system' ? detectSystemLang() : v;
}

export const initialScope: LangScope = read(() => sessionStorage, SCOPE_KEY) === 'admin' ? 'admin' : 'app';
export const detectedSystemLang: Lang = detectSystemLang();
export const lang: Lang = resolveLang(initialScope);
/** 给 toLocaleString / Intl / Accept-Language 用 */
export const locale: string = LOCALE_MAP[lang] ?? 'en-US';
export const langLabel = (id: Lang): string => LABEL_MAP[id] ?? id;

if (typeof document !== 'undefined') document.documentElement.lang = lang;

const LOADERS: Record<Exclude<Lang, 'zh-CN'>, () => Promise<{ default: Record<string, string> }>> = {
  'zh-TW': () => import('./zh-TW.json'),
  en: () => import('./en.json'),
  ja: () => import('./ja.json'),
  ko: () => import('./ko.json'),
  fr: () => import('./fr.json'),
  de: () => import('./de.json'),
  es: () => import('./es.json'),
};

let dict: Record<string, string> = {};
if (lang !== 'zh-CN') {
  try {
    dict = (await LOADERS[lang]()).default;
  } catch {
    dict = {};
  }
}

export function tr(zh: string, ...args: unknown[]): string {
  const s = lang === 'zh-CN' ? zh : dict[zh] ?? zh;
  return args.length ? s.replace(/\{(\d+)\}/g, (_, i) => String(args[Number(i)] ?? '')) : s;
}

const listeners = new Set<() => void>();
export function subscribeLangChoice(fn: () => void): () => void {
  listeners.add(fn);
  return () => { listeners.delete(fn); };
}

export function setLangChoice(scope: LangScope, choice: LangChoice) {
  write(() => localStorage, KEY[scope], choice);
  listeners.forEach(fn => { try { fn(); } catch { /* ignore */ } });
  if (resolveLang(scope) !== lang) location.reload();
}

/** 进出管理后台时调用：两边语言不同就记下位置并刷新 */
export function applyLangScope(scope: LangScope) {
  write(() => sessionStorage, SCOPE_KEY, scope);
  if (resolveLang(scope) !== lang && read(() => sessionStorage, SCOPE_KEY) === scope) location.reload();
}

/** 浏览器/系统语言实时变更时：如果当前选择跟随系统且实际解析出的语种变了，自动刷新切换 */
if (typeof window !== 'undefined' && typeof window.addEventListener === 'function') {
  window.addEventListener('languagechange', () => {
    const c = getLangChoice(initialScope);
    const followsSystem = c === 'system' || (c === 'app' && getLangChoice('app') === 'system');
    if (followsSystem && resolveLang(initialScope) !== lang) {
      location.reload();
    }
  });
}
