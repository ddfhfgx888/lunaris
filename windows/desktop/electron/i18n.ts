// 主进程的界面文案（菜单、弹窗、通知）。给模型看的提示词与工具说明不在这里，保持原样。
// 默认中文，main.ts 启动时按用户设置 / 系统语言调用 setUiLang。
import en from './i18n.en.json' with { type: 'json' };

export type UiLang = 'zh-CN' | 'en';
let lang: UiLang = 'zh-CN';

/** choice 是界面里选的语言（'zh-CN' / 'en'），没有时跟随系统语言。 */
export const setUiLang = (choice: string | undefined, systemLocale: string) => {
  lang = choice === 'zh-CN' || choice === 'en' ? choice : systemLocale.toLowerCase().startsWith('zh') ? 'zh-CN' : 'en';
};

export const tr = (zh: string, ...args: unknown[]): string => {
  const s = lang === 'en' ? (en as Record<string, string>)[zh] ?? zh : zh;
  return args.length ? s.replace(/\{(\d+)\}/g, (_, i) => String(args[Number(i)])) : s;
};
