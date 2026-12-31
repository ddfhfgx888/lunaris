import { useEffect, useState } from 'react';
import { detectedSystemLang, getLangChoice, langLabel, LANGUAGES, setLangChoice, subscribeLangChoice, tr, type LangChoice, type LangScope } from '../i18n';
import { fieldCls } from './ui';

/** 语言下拉；只影响本设备，切换实际语种后刷新，仅切换“跟随系统”时立即更新选中态 */
export function LanguageSelect({ scope = 'app', className }: { scope?: LangScope; className?: string }) {
  const [choice, setChoice] = useState<LangChoice>(() => getLangChoice(scope));
  useEffect(() => {
    setChoice(getLangChoice(scope));
    return subscribeLangChoice(() => setChoice(getLangChoice(scope)));
  }, [scope]);

  return (
    <select
      className={className ?? fieldCls}
      aria-label={tr('语言')}
      value={choice}
      onChange={e => {
        const next = e.target.value as LangChoice;
        setChoice(next);
        setLangChoice(scope, next);
      }}
    >
      {scope === 'admin' && <option value="app">{tr('跟随界面语言')}</option>}
      <option value="system">{tr('跟随系统（{0}）', langLabel(detectedSystemLang))}</option>
      {LANGUAGES.map(l => <option key={l.id} value={l.id}>{l.label}</option>)}
    </select>
  );
}
