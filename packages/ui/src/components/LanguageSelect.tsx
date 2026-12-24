import { getLangChoice, LANGUAGES, setLangChoice, tr, type LangChoice, type LangScope } from '../i18n';
import { fieldCls } from './ui';

/** 语言下拉；只影响本设备，切换后页面刷新 */
export function LanguageSelect({ scope = 'app', className }: { scope?: LangScope; className?: string }) {
  return (
    <select className={className ?? fieldCls} aria-label={tr('语言')} value={getLangChoice(scope)} onChange={e => setLangChoice(scope, e.target.value as LangChoice)}>
      {scope === 'admin' && <option value="app">{tr('跟随界面语言')}</option>}
      <option value="system">{tr('跟随系统')}</option>
      {LANGUAGES.map(l => <option key={l.id} value={l.id}>{l.label}</option>)}
    </select>
  );
}
