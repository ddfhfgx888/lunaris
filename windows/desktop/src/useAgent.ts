import { useEffect, useState } from 'react';
import type { AgentState } from '../electron/bridge.ts';
import { L } from './lunaris.ts';

/** 本地 Agent 的实时状态（主进程推送）。 */
export function useAgent(): AgentState | null {
  const [state, setState] = useState<AgentState | null>(null);
  useEffect(() => {
    let alive = true;
    void L.agent.get().then(s => { if (alive) setState(s); });
    const off = L.agent.onState(s => setState(s));
    return () => { alive = false; off(); };
  }, []);
  return state;
}

export const agentOnline = (s: AgentState | null) => !!s && s.enabled && s.connection === 'online' && s.registered > 0;
