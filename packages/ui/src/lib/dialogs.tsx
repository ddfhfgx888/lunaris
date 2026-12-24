import { tr } from '../i18n';
import { useCallback, useEffect, useRef, useState } from 'react';
import { createPortal } from 'react-dom';
import { AnimatePresence, motion } from 'motion/react';
import { AlertTriangle, X } from 'lucide-react';
import { Button } from '../components/Button';
import { IconButton, fieldCls } from '../components/ui';
import { EASE_OUT, useEscapeLayer, useFocusTrap, useReducedMotion, useScrollLock } from './overlay';
import { ApiError } from './api';
import { showToast } from './copy';

/** 先确认再执行；失败时提示原因。用于删除、停用等一点就生效的操作。返回是否已执行成功 */
export async function confirmThen(opts: { title: string; message: string; confirmText: string }, run: () => Promise<unknown>): Promise<boolean> {
  if (!(await confirmDialog({ ...opts, danger: true }))) return false;
  try { await run(); return true; } catch (e) { showToast(e instanceof ApiError ? e.message : tr('操作失败'), 'err'); return false; }
}

/** 直接执行；失败时提示原因。用于开关、下拉框等一点就保存的操作。返回是否成功 */
export async function attempt(run: () => Promise<unknown>): Promise<boolean> {
  try { await run(); return true; } catch (e) { showToast(e instanceof ApiError ? e.message : tr('操作失败'), 'err'); return false; }
}

type ConfirmReq = {
  kind: 'confirm';
  id: number;
  title: string;
  message: string;
  confirmText: string;
  cancelText: string;
  danger: boolean;
  resolve: (v: boolean) => void;
};

type PromptReq = {
  kind: 'prompt';
  id: number;
  title: string;
  message?: string;
  defaultValue: string;
  placeholder?: string;
  confirmText: string;
  cancelText: string;
  multiline?: boolean;
  resolve: (v: string | null) => void;
};

type AlertReq = {
  kind: 'alert';
  id: number;
  title: string;
  message: string;
  confirmText: string;
  resolve: () => void;
};

type DialogReq = ConfirmReq | PromptReq | AlertReq;

let seq = 0;
const listeners = new Set<(req: DialogReq) => void>();

function enqueue(req: DialogReq) {
  if (listeners.size === 0) {
    // 兜底：极端情况下未挂载 DialogHost 时退回原生，避免 Promise 永不结束
    if (req.kind === 'confirm') req.resolve(window.confirm(req.message));
    else if (req.kind === 'prompt') req.resolve(window.prompt(req.title, req.defaultValue));
    else { window.alert(req.message); req.resolve(); }
    return;
  }
  listeners.forEach(fn => fn(req));
}

export type ConfirmOptions = {
  title?: string;
  message: string;
  confirmText?: string;
  cancelText?: string;
  danger?: boolean;
};

/** 替代 window.confirm() 的非阻塞应用内确认弹窗 */
export function confirmDialog(opts: string | ConfirmOptions): Promise<boolean> {
  const o: ConfirmOptions = typeof opts === 'string' ? { message: opts } : opts;
  const danger = o.danger ?? /删除|清空|移除|撤销|注销|重置|停用|\b(delete|clear|remove|revoke|deactivate|reset|disable|dissolve)\b/i.test(o.message + (o.title ?? ''));
  return new Promise(resolve => {
    enqueue({
      kind: 'confirm',
      id: ++seq,
      title: o.title ?? (danger ? tr('确认操作') : tr('请确认')),
      message: o.message,
      confirmText: o.confirmText ?? (danger ? tr('删除') : tr('确定')),
      cancelText: o.cancelText ?? tr('取消'),
      danger,
      resolve,
    });
  });
}

export type PromptOptions = {
  title: string;
  message?: string;
  defaultValue?: string;
  placeholder?: string;
  confirmText?: string;
  cancelText?: string;
  multiline?: boolean;
};

/** 替代 window.prompt() 的非阻塞应用内输入弹窗 */
export function promptDialog(opts: string | PromptOptions, defaultValue = ''): Promise<string | null> {
  const o: PromptOptions = typeof opts === 'string' ? { title: opts, defaultValue } : opts;
  return new Promise(resolve => {
    enqueue({
      kind: 'prompt',
      id: ++seq,
      title: o.title,
      message: o.message,
      defaultValue: o.defaultValue ?? '',
      placeholder: o.placeholder,
      confirmText: o.confirmText ?? tr('确定'),
      cancelText: o.cancelText ?? tr('取消'),
      multiline: o.multiline,
      resolve,
    });
  });
}

/** 替代 window.alert() 的非阻塞应用内提示弹窗 */
export function alertDialog(message: string, title = tr('提示')): Promise<void> {
  return new Promise(resolve => {
    enqueue({ kind: 'alert', id: ++seq, title, message, confirmText: tr('知道了'), resolve });
  });
}

export function DialogHost() {
  const [queue, setQueue] = useState<DialogReq[]>([]);
  const [val, setVal] = useState('');
  const boxRef = useRef<HTMLDivElement>(null);
  const reduced = useReducedMotion();

  useEffect(() => {
    const on = (req: DialogReq) => setQueue(q => [...q, req]);
    listeners.add(on);
    return () => { listeners.delete(on); };
  }, []);

  const cur = queue[0] ?? null;

  useEffect(() => {
    if (cur?.kind === 'prompt') setVal(cur.defaultValue);
  }, [cur?.id]); // eslint-disable-line react-hooks/exhaustive-deps

  const finish = useCallback((result: boolean | string | null | undefined) => {
    setQueue(q => {
      const [head, ...rest] = q;
      if (!head) return q;
      if (head.kind === 'confirm') head.resolve(Boolean(result));
      else if (head.kind === 'prompt') head.resolve(typeof result === 'string' ? result : null);
      else head.resolve();
      return rest;
    });
  }, []);

  const cancel = useCallback(() => {
    if (!cur) return;
    if (cur.kind === 'confirm') finish(false);
    else if (cur.kind === 'prompt') finish(null);
    else finish(undefined);
  }, [cur, finish]);

  useEscapeLayer(!!cur, cancel);
  useScrollLock(!!cur);
  useFocusTrap(boxRef, !!cur);

  if (typeof document === 'undefined') return null;

  return createPortal(
    <AnimatePresence>
      {cur && (
        <motion.div
          key="lx-dialog-backdrop"
          initial={{ opacity: 0 }}
          animate={{ opacity: 1 }}
          exit={{ opacity: 0 }}
          transition={{ duration: reduced ? 0.1 : 0.16, ease: EASE_OUT }}
          className="fixed inset-0 z-[110] grid place-items-center p-4 bg-black/40"
          onPointerDown={e => { if (e.target === e.currentTarget) cancel(); }}
          role={cur.kind === 'confirm' && cur.danger ? 'alertdialog' : 'dialog'}
          aria-modal="true"
          aria-labelledby="lx-dialog-title"
        >
          <motion.div
            key={cur.id}
            ref={boxRef}
            tabIndex={-1}
            initial={reduced ? { opacity: 0 } : { opacity: 0, scale: 0.96, y: 6 }}
            animate={reduced ? { opacity: 1 } : { opacity: 1, scale: 1, y: 0 }}
            exit={reduced ? { opacity: 0 } : { opacity: 0, scale: 0.97, y: 4 }}
            transition={{ duration: reduced ? 0.1 : 0.18, ease: EASE_OUT }}
            className="lx-pop w-full max-w-md flex flex-col overflow-hidden outline-none"
            style={{ borderRadius: 'var(--lx-radius-dialog)' }}
          >
            <div className="flex items-center gap-2.5 px-5 pt-4 pb-2">
              {cur.kind === 'confirm' && cur.danger && (
                <span className="grid place-items-center h-8 w-8 rounded-full bg-[color-mix(in_srgb,var(--lx-danger)_12%,transparent)] text-[var(--lx-danger)] shrink-0" aria-hidden>
                  <AlertTriangle size={16} />
                </span>
              )}
              <h2 id="lx-dialog-title" className="font-semibold text-[16px] flex-1 min-w-0 truncate">{cur.title}</h2>
              <IconButton label={tr('关闭')} className="!h-8 !w-8 -mr-1" onClick={cancel}><X size={16} /></IconButton>
            </div>
            <div className="px-5 py-2 flex flex-col gap-3">
              {cur.message && <p className="text-[14px] leading-relaxed text-[var(--lx-text-2)] whitespace-pre-wrap">{cur.message}</p>}
              {cur.kind === 'prompt' && (
                cur.multiline ? (
                  <textarea
                    autoFocus
                    rows={4}
                    value={val}
                    placeholder={cur.placeholder}
                    onChange={e => setVal(e.target.value)}
                    className={`${fieldCls} h-auto py-2.5 resize-y`}
                  />
                ) : (
                  <input
                    autoFocus
                    value={val}
                    placeholder={cur.placeholder}
                    onChange={e => setVal(e.target.value)}
                    onKeyDown={e => { if (e.key === 'Enter' && !e.nativeEvent.isComposing) { e.preventDefault(); finish(val); } }}
                    className={fieldCls}
                  />
                )
              )}
            </div>
            <div className="flex items-center justify-end gap-2 px-5 pt-3 pb-4">
              {cur.kind !== 'alert' && (
                <Button autoFocus={cur.kind === 'confirm' && cur.danger} onClick={cancel}>{cur.cancelText}</Button>
              )}
              {cur.kind === 'confirm' && (
                <Button
                  autoFocus={!cur.danger}
                  variant={cur.danger ? 'danger' : 'primary'}
                  onClick={() => finish(true)}
                >
                  {cur.confirmText}
                </Button>
              )}
              {cur.kind === 'prompt' && (
                <Button variant="primary" onClick={() => finish(val)}>{cur.confirmText}</Button>
              )}
              {cur.kind === 'alert' && (
                <Button autoFocus variant="primary" onClick={() => finish(undefined)}>{cur.confirmText}</Button>
              )}
            </div>
          </motion.div>
        </motion.div>
      )}
    </AnimatePresence>,
    document.body,
  );
}
