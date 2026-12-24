import type { ButtonHTMLAttributes } from 'react';

type Props = ButtonHTMLAttributes<HTMLButtonElement> & {
  /** primary：深色实心（主要操作）；accent：品牌色实心（发送）；danger：危险实心；quiet：描边（次要操作）；ghost：无边框 */
  variant?: 'primary' | 'accent' | 'danger' | 'quiet' | 'ghost';
  size?: 'md' | 'sm';
};

const look = {
  primary: 'bg-[var(--lx-text)] text-[var(--lx-bg)] hover:opacity-90',
  accent: 'bg-[var(--lx-accent)] text-[var(--lx-accent-fg)] hover:opacity-90',
  danger: 'bg-[var(--lx-danger)] text-white hover:opacity-90',
  quiet: 'border border-[var(--lx-border)] bg-[var(--lx-surface)] hover:bg-[var(--lx-hover)]',
  ghost: 'hover:bg-[var(--lx-hover)]',
};

export function Button({ variant = 'quiet', size = 'md', className = '', type = 'button', ...rest }: Props) {
  return (
    <button
      type={type}
      className={`inline-flex items-center justify-center gap-2 font-medium whitespace-nowrap select-none rounded-lg transition-[transform,background-color,border-color,color,opacity] duration-150 ease-[var(--lx-ease-out)] active:scale-[var(--lx-press-scale)] disabled:opacity-40 disabled:pointer-events-none ${size === 'sm' ? 'h-8 px-3 text-sm' : 'h-10 px-4 text-sm'} ${look[variant]} ${className}`}
      {...rest}
    />
  );
}
