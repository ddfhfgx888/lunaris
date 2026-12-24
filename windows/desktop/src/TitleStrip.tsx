import { tr } from '@lunaris/ui';
import { ArrowDownToLine, Menu, Monitor, RotateCw } from 'lucide-react';
import { useEffect, useState } from 'react';
import type { AgentState, AppSettings, UpdaterState } from '../electron/bridge.ts';
import { agentOnline } from './useAgent.ts';
import { L } from './lunaris.ts';

/** 把系统窗口按钮（最小化、最大化、关闭）的底色和图标色对齐到当前主题。 */
function useOverlayColors() {
  useEffect(() => {
    const sync = () => {
      const cs = getComputedStyle(document.documentElement);
      const bg = cs.getPropertyValue('--lx-bg').trim();
      const fg = cs.getPropertyValue('--lx-text').trim();
      if (/^#[0-9a-f]{6}$/i.test(bg) && /^#[0-9a-f]{6}$/i.test(fg)) L.window.setOverlay(bg, fg);
    };
    sync();
    const mo = new MutationObserver(sync);
    mo.observe(document.documentElement, { attributes: true, attributeFilter: ['data-theme', 'style'] });
    const mq = matchMedia('(prefers-color-scheme: dark)');
    mq.addEventListener('change', sync);
    return () => { mo.disconnect(); mq.removeEventListener('change', sync); };
  }, []);
}

const DOT: Record<AgentState['connection'], string> = { online: 'ok', connecting: 'wait', retrying: 'wait', off: 'off' };

export function TitleStrip({ agent, settings, isMac = false, onSettings, onAgent }: {
  agent: AgentState | null; settings: AppSettings; isMac?: boolean; onSettings: (p: Partial<AppSettings>) => void; onAgent: () => void;
}) {
  useOverlayColors();
  const [upd, setUpd] = useState<UpdaterState | null>(null);
  useEffect(() => {
    void L.updater.get().then(setUpd).catch(() => {});
    return L.updater.onState(setUpd);
  }, []);
  const online = agentOnline(agent);
  const state = agent ? (agent.enabled ? agent.connection : 'off') : 'off';
  return (
    <div className={`dk-strip${isMac ? ' mac' : ''}`}>
      {!isMac ? (
        <button className="dk-icon sm dk-menu" aria-label={tr('菜单')} title={tr('菜单')}
          onClick={e => { const r = e.currentTarget.getBoundingClientRect(); L.appMenu(r.left, r.bottom + 4); }}><Menu size={17} strokeWidth={1.7} /></button>
      ) : <span aria-hidden="true" />}
      <div className="dk-strip-right">
        {upd?.status === 'installing' && (
          <span className="dk-chip on" title={tr('正在安装更新并准备重启')}>
            <RotateCw size={13} strokeWidth={2} className="animate-spin" />{tr(' 正在重启安装…')}</span>
        )}
        {upd?.status === 'downloaded' && (
          <button className="dk-chip on" onClick={() => void L.updater.install()} title={tr('Lunaris {0} 已下载，点击立即重启安装', upd.latestVersion ?? '')}>
            <RotateCw size={13} strokeWidth={2} />{tr(' 重启更新 ')}{upd.latestVersion ?? ''}
          </button>
        )}
        {(upd?.status === 'downloading' || upd?.status === 'available') && (
          <span className="dk-chip ghost" title={tr('正在后台下载 Lunaris {0}', upd.latestVersion ?? '')}>
            <ArrowDownToLine size={13} strokeWidth={1.8} />{tr(' 下载更新')}{upd.percent != null ? ` ${upd.percent}%` : '…'}
          </span>
        )}
        {online && (
          <button className={`dk-chip ${settings.desktopTools ? 'on' : ''}`} aria-pressed={settings.desktopTools}
            onClick={() => onSettings({ desktopTools: !settings.desktopTools })}
            title={settings.desktopTools ? tr('AI 现在可以使用这台电脑上的工具（点击关闭）') : tr('点击允许 AI 使用这台电脑上的工具')}>
            <Monitor size={14} strokeWidth={1.8} />{tr(' 本机工具')}{' '}{settings.desktopTools ? tr('已开') : tr('已关')}
          </button>
        )}
        <button className="dk-chip ghost" onClick={onAgent} title={tr('本地 Agent：{0}（{1}）', agent?.enabled ? (state === 'online' ? tr('已连接') : state === 'off' ? tr('未连接') : tr('连接中')) : tr('已关闭'), isMac ? '⌘⇧,' : 'Ctrl+Shift+,')}>
          <i className={`dot ${DOT[state]}`} />{tr(' 本地 Agent')}{agent?.enabled && agent.roots.length === 0 ? tr(' · 未授权文件夹') : ''}
        </button>
      </div>
    </div>
  );
}
