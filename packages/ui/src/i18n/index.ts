/**
 * 轻量多语言：源码里的中文就是键，tr('共 {0} 条', n) 在其它语言下查词典，查不到时显示中文原文。
 * 语言在页面加载时确定（因此模块级常量里调用 tr 也有效），切换语言会刷新页面。
 * 选择只保存在本设备：界面与管理后台各自一项。新增文案后运行 `npm run i18n:check`。
 */
import en from './en.json';

export type Lang = 'zh-CN' | 'en';
export type LangScope = 'app' | 'admin';
/** system = 跟随系统；仅 admin 可用的 app = 跟随界面语言 */
export type LangChoice = Lang | 'system' | 'app';

export const LANGUAGES: { id: Lang; label: string }[] = [
  { id: 'zh-CN', label: '\u7b80\u4f53\u4e2d\u6587' },
  { id: 'en', label: 'English' },
];

const KEY: Record<LangScope, string> = { app: 'lx.lang', admin: 'lx.lang.admin' };
const SCOPE_KEY = 'lx.lang.scope';
const dict = en as Record<string, string>;

const read = (store: () => Storage, key: string) => { try { return store().getItem(key); } catch { return null; } };
const write = (store: () => Storage, key: string, value: string) => { try { store().setItem(key, value); } catch { /* 隐私模式 */ } };

/** 系统语言：浏览器与 Electron 都从 navigator.languages 读取；认不出的语言用英文 */
function detect(): Lang {
  const list = typeof navigator === 'undefined' ? [] : navigator.languages?.length ? navigator.languages : [navigator.language];
  for (const l of list) {
    if (/^zh\b/i.test(l)) return 'zh-CN';
    if (/^en\b/i.test(l)) return 'en';
  }
  return 'en';
}

export function getLangChoice(scope: LangScope = 'app'): LangChoice {
  const v = read(() => localStorage, KEY[scope]);
  if (v === 'zh-CN' || v === 'en' || v === 'system') return v;
  return scope === 'admin' ? 'app' : 'system';
}

function resolve(scope: LangScope): Lang {
  const v = getLangChoice(scope);
  if (v === 'app') return resolve('app');
  return v === 'system' ? detect() : v;
}

export const initialScope: LangScope = read(() => sessionStorage, SCOPE_KEY) === 'admin' ? 'admin' : 'app';
export const lang: Lang = resolve(initialScope);
/** 给 toLocaleString / Intl 用 */
export const locale = lang === 'zh-CN' ? 'zh-CN' : 'en-US';
if (typeof document !== 'undefined') document.documentElement.lang = lang;

export function tr(zh: string, ...args: unknown[]): string {
  const s = lang === 'zh-CN' ? zh : dict[zh] ?? zh;
  return args.length ? s.replace(/\{(\d+)\}/g, (_, i) => String(args[Number(i)] ?? '')) : s;
}

export function setLangChoice(scope: LangScope, choice: LangChoice) {
  write(() => localStorage, KEY[scope], choice);
  if (resolve(scope) !== lang) location.reload();
}

/** 进出管理后台时调用：两边语言不同就记下位置并刷新 */
export function applyLangScope(scope: LangScope) {
  write(() => sessionStorage, SCOPE_KEY, scope);
  if (resolve(scope) !== lang && read(() => sessionStorage, SCOPE_KEY) === scope) location.reload();
}
