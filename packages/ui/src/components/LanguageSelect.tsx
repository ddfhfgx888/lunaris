import { useEffect, useRef, useState } from 'react';
import { Check, ChevronDown, Globe } from 'lucide-react';
import { detectedSystemLang, getLangChoice, langLabel, LANGUAGES, setLangChoice, subscribeLangChoice, tr, type LangChoice, type LangScope } from '../i18n';
import { cx } from './ui';

/** 精致紧凑语言选择器（地球仪胶囊按钮 + 轻量浮层菜单），替代原生宽大 <select>。 */
export function LanguageSelect({
  scope = 'app',
  className,
  align = 'right',
}: {
  scope?: LangScope;
  className?: string;
  align?: 'left' | 'right';
}) {
  const [choice, setChoice] = useState<LangChoice>(() => getLangChoice(scope));
  const [open, setOpen] = useState(false);
  const rootRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    setChoice(getLangChoice(scope));
    return subscribeLangChoice(() => setChoice(getLangChoice(scope)));
  }, [scope]);

  useEffect(() => {
    if (!open) return;
    const onDoc = (e: MouseEvent) => {
      if (!rootRef.current?.contains(e.target as Node)) setOpen(false);
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setOpen(false);
    };
    document.addEventListener('mousedown', onDoc);
    document.addEventListener('keydown', onKey);
    return () => {
      document.removeEventListener('mousedown', onDoc);
      document.removeEventListener('keydown', onKey);
    };
  }, [open]);

  const currentLabel =
    choice === 'app'
      ? tr('跟随界面语言')
      : choice === 'system'
        ? langLabel(detectedSystemLang)
        : LANGUAGES.find(l => l.id === choice)?.label ?? langLabel(detectedSystemLang);

  const options: { id: LangChoice; label: string; sub?: string }[] = [
    ...(scope === 'admin' ? [{ id: 'app' as LangChoice, label: tr('跟随界面语言') }] : []),
    { id: 'system', label: tr('跟随系统'), sub: langLabel(detectedSystemLang) },
    ...LANGUAGES.map(l => ({ id: l.id as LangChoice, label: l.label })),
  ];

  return (
    <div ref={rootRef} className={cx('relative inline-block', className)}>
      <button
        type="button"
        aria-label={tr('语言')}
        aria-haspopup="listbox"
        aria-expanded={open}
        onClick={() => setOpen(v => !v)}
        className={cx(
          'inline-flex items-center gap-1.5 h-8 px-2.5 rounded-full text-[12.5px] font-medium',
          'border border-[var(--lx-border)] bg-[var(--lx-surface)] text-[var(--lx-text-2)]',
          'hover:text-[var(--lx-text)] hover:border-[var(--lx-border-strong)] hover:bg-[var(--lx-card)]',
          'transition-colors whitespace-nowrap select-none cursor-pointer',
        )}
      >
        <Globe size={13} className="shrink-0 opacity-75" />
        <span>{currentLabel}</span>
        <ChevronDown size={12} className={cx('shrink-0 opacity-60 transition-transform duration-150', open && 'rotate-180')} />
      </button>

      {open && (
        <div
          role="listbox"
          aria-label={tr('选择语言')}
          className={cx(
            'absolute z-50 mt-1.5 min-w-[172px] p-1 rounded-xl border border-[var(--lx-border)] bg-[var(--lx-surface)] shadow-lg',
            align === 'right' ? 'right-0' : 'left-0',
          )}
        >
          {options.map(opt => {
            const active = choice === opt.id;
            return (
              <button
                key={opt.id}
                type="button"
                role="option"
                aria-selected={active}
                onClick={() => {
                  setChoice(opt.id);
                  setLangChoice(scope, opt.id);
                  setOpen(false);
                }}
                className={cx(
                  'w-full flex items-center justify-between gap-2 px-2.5 py-1.5 rounded-lg text-[13px] text-left transition-colors',
                  active
                    ? 'bg-[var(--lx-hover)] text-[var(--lx-text)] font-medium'
                    : 'text-[var(--lx-text-2)] hover:bg-[var(--lx-hover)] hover:text-[var(--lx-text)]',
                )}
              >
                <span className="truncate">
                  {opt.label}
                  {opt.sub && <span className="ml-1 text-[11px] text-[var(--lx-text-3)]">({opt.sub})</span>}
                </span>
                {active && <Check size={13} className="shrink-0 text-[var(--lx-accent)]" />}
              </button>
            );
          })}
        </div>
      )}
    </div>
  );
}
