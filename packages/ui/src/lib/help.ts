import { getHost } from './api';

let helpUrl = '';
export function configureHelp(url?: string) {
  helpUrl = url && /^https:\/\//i.test(url) ? url : '';
}
export function openHelp(path = '/help/') {
  const origin = new URL(getHost().apiBase,location.href);
  getHost().openExternal(path === '/help/' && helpUrl || new URL(path,origin).href);
}
