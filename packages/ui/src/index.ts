// @lunaris/ui 的公开入口。宿主（网页、Electron、Tauri）只需要这几样：
//   import { LunarisApp, configureHost } from '@lunaris/ui';
//   import '@lunaris/ui/styles.css';
export { default as LunarisApp } from './App';
export { configureHost, getHost, type HostConfig } from './lib/api';
export type { LunarisAppProps } from './App';
export { hasTokens } from './lib/api';
export { tr, lang, getLangChoice, subscribeLangChoice } from './i18n';
export { confirmDialog, promptDialog, alertDialog, DialogHost } from './lib/dialogs';
export { showToast } from './lib/copy';
export { pushEscape, useEscapeLayer, useFocusTrap, useReducedMotion, useScrollLock, EASE_OUT, EASE_DRAWER } from './lib/overlay';
