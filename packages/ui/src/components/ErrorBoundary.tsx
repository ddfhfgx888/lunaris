import { Component, type ReactNode } from 'react';
import { tr } from '../i18n';

/** 某一块界面渲染出错时只影响这一块，不让整个客户端变成空白。 */
export class ErrorBoundary extends Component<{ children: ReactNode; fallback: ReactNode }, { failed: boolean }> {
  state = { failed: false };
  static getDerivedStateFromError() { return { failed: true }; }
  componentDidCatch(e: unknown) { console.error('[lunaris] render failed', e); }
  render() { return this.state.failed ? this.props.fallback : this.props.children; }
}

/** 整个界面出错时的兜底页 */
export function CrashScreen() {
  return (
    <div className="h-full grid place-items-center bg-[var(--lx-bg)] p-6 text-center" role="alert">
      <div className="flex flex-col items-center gap-3">
        <div className="text-[var(--lx-text-2)]">{tr('界面出了点问题，对话内容不受影响。')}</div>
        <button type="button" className="h-9 px-4 rounded-lg border border-[var(--lx-border-strong)] bg-[var(--lx-surface)] text-[var(--lx-text)] hover:bg-[var(--lx-hover)]" onClick={() => location.reload()}>{tr('重新加载')}</button>
      </div>
    </div>
  );
}
