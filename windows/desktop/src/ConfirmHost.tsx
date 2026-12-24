import { tr } from '@lunaris/ui';
import { useEscapeLayer, useFocusTrap } from '@lunaris/ui';
import { ShieldAlert } from 'lucide-react';
import { useCallback, useEffect, useRef, useState } from 'react';
import type { ConfirmPayload } from '../electron/bridge.ts';
import { L } from './lunaris.ts';

/** 本机操作的安全确认框：固定于最顶层（z-index: 120），默认焦点在“拒绝”，Esc 快捷拒绝，并发请求自动排队。 */
export function ConfirmHost() {
  const [queue, setQueue] = useState<ConfirmPayload[]>([]);
  const [always, setAlways] = useState(false);
  const boxRef = useRef<HTMLDivElement>(null);

  useEffect(() => L.agent.onConfirm(c => setQueue(q => [...q, c])), []);
  const cur = queue[0];
  useEffect(() => setAlways(false), [cur?.id]);

  const answer = useCallback((a: 'deny' | 'once' | 'always') => {
    setQueue(q => {
      const head = q[0];
      if (!head) return q;
      L.agent.answer(head.id, a);
      return q.slice(1);
    });
  }, []);

  useEscapeLayer(!!cur, useCallback(() => answer('deny'), [answer]));
  useFocusTrap(boxRef, !!cur);

  if (!cur) return null;

  return (
    <div className="dk-backdrop confirm" role="presentation">
      <div
        key={cur.id}
        ref={boxRef}
        tabIndex={-1}
        className="dk-modal dk-confirm"
        role="alertdialog"
        aria-modal="true"
        aria-labelledby="dk-confirm-title"
      >
        <div className="dk-confirm-head">
          <ShieldAlert size={20} strokeWidth={1.7} />
          <h2 id="dk-confirm-title">{cur.kind === 'access' ? tr('AI 申报文件与操作权限') : tr('AI 请求在这台电脑上执行操作')}</h2>
          {queue.length > 1 && <span className="dk-queue-badge">{tr('待处理 ')}{queue.length}{tr(' 项')}</span>}
        </div>
        <p className="dk-confirm-title">{cur.title}</p>
        {cur.detail && <Detail p={cur} />}
        {cur.riskReason ? (
          <div className="dk-warn">{tr('高风险提示：')}{cur.riskReason}{tr('，请确认后再放行。')}</div>
        ) : cur.alwaysAsk && cur.kind !== 'access' ? (
          <div className="dk-warn">{tr('这是高风险操作（删除、提权、下载执行、系统设置等），每次都需要确认。')}</div>
        ) : null}
        {(cur.kind === 'access' || !cur.alwaysAsk) && (
          <label className="dk-check">
            <input type="checkbox" checked={always} onChange={e => setAlways(e.target.checked)} />
            {' '}{cur.alwaysLabel || tr('以后总是允许「{0}」', cur.label)}
          </label>
        )}
        <div className="dk-actions">
          <button className="dk-btn" autoFocus onClick={() => answer('deny')}>{tr('拒绝（Esc）')}</button>
          <button className="dk-btn dk-primary" onClick={() => answer(always ? 'always' : 'once')}>
            {cur.kind === 'access' ? (always ? tr('永久授权') : tr('允许本次会话')) : tr('允许')}
          </button>
        </div>
      </div>
    </div>
  );
}

function Detail({ p }: { p: ConfirmPayload }) {
  if (p.kind === 'diff') {
    return (
      <pre className="dk-code dk-diff">
        {p.detail.split('\n').slice(0, 400).map((l, i) => <div key={i} className={l.startsWith('+') ? 'add' : l.startsWith('-') ? 'del' : ''}>{l || ' '}</div>)}
      </pre>
    );
  }
  return <pre className={`dk-code ${p.kind === 'command' ? '' : 'plain'}`}>{p.detail}</pre>;
}
