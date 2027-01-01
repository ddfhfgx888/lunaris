import { api, prefs } from './api';

export const appearanceKeys = ['textSize', 'width', 'uiFont', 'replyFont', 'motion'] as const;
type Key = (typeof appearanceKeys)[number];
const attr: Record<Key, string> = { textSize: 'textSize', width: 'width', uiFont: 'uiFont', replyFont: 'replyFont', motion: 'motion' };
const defaults: Record<Key, string> = { textSize: 'medium', width: 'narrow', uiFont: 'default', replyFont: 'default', motion: 'auto' };
// 这几项会同步到服务器，换设备登录后保持一致；其余只保存在本机浏览器
const remote: Partial<Record<Key, string>> = { uiFont: 'fontUi', replyFont: 'fontReply', motion: 'motion' };

export function setAppearance(k: Key, v: string) {
  document.documentElement.dataset[attr[k]] = v;
  prefs.set(k, v);
  const r = remote[k];
  if (r) api('/me/preferences', 'PUT', { [r]: v === defaults[k] ? '' : v }).catch(() => {});
}
export const getAppearance = (k: Key) => prefs.get(k, defaults[k]) || defaults[k];
/** 启动时把保存的外观偏好应用到页面，不必先打开设置 */
export function applyAppearance() { for (const k of appearanceKeys) document.documentElement.dataset[attr[k]] = getAppearance(k); }

/** 登录后用服务器上保存的偏好覆盖本机（服务器没有的键保持本机值） */
export function syncFromServer(p?: Record<string, unknown>) {
  if (!p) return;
  for (const k of appearanceKeys) {
    const r = remote[k];
    const v = r ? p[r] : undefined;
    if (typeof v === 'string' && v) { prefs.set(k, v); document.documentElement.dataset[attr[k]] = v; }
  }
  if (p.codeEngine === 'opencode' || p.codeEngine === 'pi' || p.codeEngine === 'builtin') {
    let code = {};
    try { code = JSON.parse(prefs.get('code', '{}')); } catch {}
    prefs.set('code', JSON.stringify({ ...code, engine: p.codeEngine }));
    window.dispatchEvent(new Event('lunaris-code-settings'));
  }
  if (typeof p.voice === 'string' && p.voice) prefs.set('voice', p.voice);
  if (typeof p.dictationLang === 'string' && p.dictationLang) prefs.set('dictationLang', p.dictationLang);
}
