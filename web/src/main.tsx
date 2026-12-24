import { StrictMode } from 'react';
import { createRoot } from 'react-dom/client';
import { LunarisApp } from '@lunaris/ui';
import '@lunaris/ui/styles.css';

// 官网是独立的静态页面（web/site），由后端放在站点根路径；这里只有应用本身

// 网络字体不阻塞首屏：先用系统字体显示，装好后再启用
document.getElementById('lx-web-font')?.setAttribute('media', 'all');

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <LunarisApp />
  </StrictMode>,
);
