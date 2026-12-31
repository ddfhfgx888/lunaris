// 主进程的界面文案（菜单、弹窗、通知）。给模型看的提示词与工具说明不在这里，保持原样。
// 默认中文，main.ts 启动时按用户设置 / 系统语言调用 setUiLang。
import en from './i18n.en.json' with { type: 'json' };
import zhTW from './i18n.zh-TW.json' with { type: 'json' };
import ja from './i18n.ja.json' with { type: 'json' };
import ko from './i18n.ko.json' with { type: 'json' };
import fr from './i18n.fr.json' with { type: 'json' };
import de from './i18n.de.json' with { type: 'json' };
import es from './i18n.es.json' with { type: 'json' };

export type UiLang = 'zh-CN' | 'zh-TW' | 'en' | 'ja' | 'ko' | 'fr' | 'de' | 'es';
let lang: UiLang = 'zh-CN';

const DICTS: Record<Exclude<UiLang, 'zh-CN'>, Record<string, string>> = {
  'zh-TW': zhTW as Record<string, string>,
  en: en as Record<string, string>,
  ja: ja as Record<string, string>,
  ko: ko as Record<string, string>,
  fr: fr as Record<string, string>,
  de: de as Record<string, string>,
  es: es as Record<string, string>,
};

function matchUiLang(raw: string | undefined): UiLang | null {
  if (!raw) return null;
  const tag = raw.trim().toLowerCase().replace(/_/g, '-');
  if (!tag) return null;
  if (tag === 'zh-tw' || tag === 'zh-hk' || tag === 'zh-mo' || tag.startsWith('zh-hant') || (tag.startsWith('zh') && /-(tw|hk|mo)\b/.test(tag))) return 'zh-TW';
  if (tag === 'zh' || tag.startsWith('zh-')) return 'zh-CN';
  if (tag === 'ja' || tag.startsWith('ja-')) return 'ja';
  if (tag === 'ko' || tag.startsWith('ko-')) return 'ko';
  if (tag === 'fr' || tag.startsWith('fr-')) return 'fr';
  if (tag === 'de' || tag.startsWith('de-')) return 'de';
  if (tag === 'es' || tag.startsWith('es-')) return 'es';
  if (tag === 'en' || tag.startsWith('en-')) return 'en';
  return null;
}

/** choice 是界面里选的语言（'system' 或受支持的 UiLang），为空或 'system' 时跟随系统语言列表。 */
export const setUiLang = (choice: string | undefined, systemLocales: string | readonly string[]) => {
  if (choice && choice !== 'system' && choice !== 'app') {
    const direct = matchUiLang(choice);
    if (direct) { lang = direct; return; }
  }
  const list = Array.isArray(systemLocales) ? systemLocales : [systemLocales];
  for (const loc of list) {
    const hit = matchUiLang(loc);
    if (hit) { lang = hit; return; }
  }
  lang = 'en';
};

export const tr = (zh: string, ...args: unknown[]): string => {
  const s = lang === 'zh-CN' ? zh : DICTS[lang]?.[zh] ?? DICTS.en[zh] ?? zh;
  return args.length ? s.replace(/\{(\d+)\}/g, (_, i) => String(args[Number(i)])) : s;
};
