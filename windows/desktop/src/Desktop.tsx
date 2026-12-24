import { tr } from '@lunaris/ui';
import { LunarisApp, useEscapeLayer, useFocusTrap } from '@lunaris/ui';
import { useEffect, useRef, useState } from 'react';
import type { AppSettings } from '../electron/bridge.ts';
import { AgentPanel } from './AgentPanel.tsx';
import { ConfirmHost } from './ConfirmHost.tsx';
import { TitleStrip } from './TitleStrip.tsx';
import { L } from './lunaris.ts';
import { useAgent } from './useAgent.ts';

/** 桌面壳：顶部一条窄标题栏（系统窗口按钮 + 本地 Agent 入口），下面是共用界面包。 */
export function Desktop({ initial, isMac = false }: { initial: AppSettings; isMac?: boolean }) {
  const [settings, setSettings] = useState(initial);
  const [panel, setPanel] = useState(false);
  const [server, setServer] = useState(false);
  const agent = useAgent();

  const update = (patch: Partial<AppSettings>) => {
    setSettings(s => ({ ...s, ...patch }));
    void L.settings.update(patch).then(setSettings);
  };

  useEffect(() => L.onShellOpen(what => (what === 'agent' ? setPanel(true) : setServer(true))), []);

  // Ctrl/Cmd+Shift+, 打开/关闭本地 Agent 面板（避免与通用设置的 Ctrl/Cmd+, 冲突）
  useEffect(() => {
    const key = (e: KeyboardEvent) => {
      if ((e.ctrlKey || e.metaKey) && e.shiftKey && (e.key === ',' || e.key === '<')) {
        e.preventDefault();
        e.stopPropagation();
        setPanel(p => !p);
      }
    };
    document.addEventListener('keydown', key, true);
    return () => document.removeEventListener('keydown', key, true);
  }, []);

  return (
    <div className="dk-root">
      <TitleStrip agent={agent} settings={settings} isMac={isMac} onSettings={update} onAgent={() => setPanel(true)} />
      {agent && agent.remote.active.length > 0 && (
        <div className="dk-remote-bar" role="status">{tr('正在被 ')}{agent.remote.active.join(tr('、'))}{tr(' 远程读取这台电脑')}<button className="dk-btn sm" onClick={() => void L.agent.stopRemote()}>{tr('停止')}</button>
        </div>
      )}
      <div className="dk-body"><LunarisApp /></div>
      {panel && agent && <AgentPanel state={agent} settings={settings} onSettings={update} onClose={() => setPanel(false)} />}
      {server && <ServerDialog url={settings.serverUrl} onClose={() => setServer(false)} />}
      <ConfirmHost />
    </div>
  );
}

function ServerDialog({ url, onClose }: { url: string; onClose: () => void }) {
  const [v, setV] = useState(url);
  const [error, setError] = useState('');
  const boxRef = useRef<HTMLDivElement>(null);
  useEscapeLayer(true, onClose);
  useFocusTrap(boxRef, true);

  const save = async () => {
    try { const u = new URL(v.trim()); if (u.protocol !== 'http:' && u.protocol !== 'https:') throw new Error(); } catch { setError(tr('请输入以 http:// 或 https:// 开头的服务器地址')); return; }
    await L.settings.update({ serverUrl: v.trim() }); // 主进程会重启应用；令牌按服务器分开保存
  };
  return (
    <div className="dk-backdrop" onPointerDown={e => { if (e.target === e.currentTarget) onClose(); }}>
      <div ref={boxRef} tabIndex={-1} className="dk-modal dk-form" role="dialog" aria-modal="true" aria-label={tr('服务器地址')}>
        <h2 className="lx-serif">{tr('服务器地址')}</h2>
        <label>{tr('Lunaris 服务器')}<input className="dk-input" autoFocus value={v} onChange={e => setV(e.target.value)} placeholder="https://ai.example.com" onKeyDown={e => { if (e.key === 'Enter') void save(); }} /></label>
        <p className="dk-muted">{tr('每个服务器的登录状态分开保存。')}</p>
        {error && <div className="dk-warn">{error}</div>}
        <div className="dk-actions">
          <button className="dk-btn" onClick={onClose}>{tr('取消')}</button>
          <button className="dk-btn dk-primary" onClick={() => void save()}>{tr('连接')}</button>
        </div>
      </div>
    </div>
  );
}
