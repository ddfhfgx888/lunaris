import { configureHost, getLangChoice, subscribeLangChoice } from '@lunaris/ui';
import '@lunaris/ui/styles.css';
import { createRoot } from 'react-dom/client';
import { Desktop } from './Desktop.tsx';
import { L } from './lunaris.ts';
import { createStorage } from './storage.ts';
import './desktop.css';

/** 发往自己服务器的请求带上本次启动的页面密钥：主进程只给带密钥的请求加登录身份（见 electron/pageGuard.ts） */
function signRequests(key: string) {
  const send = window.fetch.bind(window);
  window.fetch = (input, init) => {
    const req = input instanceof Request ? input : null;
    const url = new URL(req ? req.url : String(input), location.href);
    if (url.origin !== location.origin || !url.pathname.startsWith('/api/v1/')) return send(input, init);
    const headers = new Headers(init?.headers ?? req?.headers);
    headers.set('X-Lunaris-Page', key);
    return send(input, { ...init, headers });
  };
}

async function start() {
  const [boot, info] = await Promise.all([L.boot(), L.info()]);
  signRequests(boot.pageKey);
  const isMac = info.platform === 'darwin';
  L.prefs.set('ui.lang', getLangChoice('app')); // 让主进程的菜单与弹窗同步当前选择（含跟随系统）
  subscribeLangChoice(() => { L.prefs.set('ui.lang', getLangChoice('app')); });
  if (isMac) document.documentElement.dataset.platform = 'mac';
  configureHost({
    platform: isMac ? 'macos' : 'windows',
    storage: createStorage(boot),
    openExternal: url => { void L.openExternal(url); },
    pickFolder: () => L.agent.pickFolder(),
    nativeOAuth: provider => L.oauth.google(provider),
    updater: L.updater,
    previewUrl: html => L.preview(html),
  });
  // 网络字体不阻塞首屏：先用系统字体显示，装好后再启用
  document.getElementById('lx-web-font')?.setAttribute('media', 'all');

  createRoot(document.getElementById('root')!).render(<Desktop initial={boot.settings} isMac={isMac} />);
}

void start();
