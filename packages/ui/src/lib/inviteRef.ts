// 注册邀请码（推广链接）：识别 /invite/<code> 或 ?ref=<code>，记在本机（切换登录 / 注册、刷新页面后仍在），注册成功后清除。
const KEY = 'lx.inviteRef';
const CODE_RE = /^[A-Za-z0-9][A-Za-z0-9-]{3,31}$/;

export function inviteRefFromUrl(loc: { pathname: string; search: string } = location): string {
  const m = loc.pathname.match(/\/invite\/([^/?#]+)\/?$/);
  const c = m ? decodeURIComponent(m[1]) : new URLSearchParams(loc.search).get('ref') ?? '';
  return CODE_RE.test(c) ? c.toUpperCase() : '';
}

export function readInviteRef(): string {
  const fromUrl = inviteRefFromUrl();
  try {
    if (fromUrl) { localStorage.setItem(KEY, fromUrl); return fromUrl; }
    return localStorage.getItem(KEY) ?? '';
  } catch { return fromUrl; }
}

/** 注册成功后：清掉记住的邀请码，并把地址栏里的 /invite/<code> 或 ?ref= 去掉 */
export function clearInviteRef() {
  try { localStorage.removeItem(KEY); } catch { /* 无痕模式等 */ }
  const path = location.pathname.replace(/\/invite\/[^/?#]+\/?$/, '/');
  const qs = new URLSearchParams(location.search);
  qs.delete('ref');
  const s = qs.toString();
  if (path !== location.pathname || s !== location.search.replace(/^\?/, '')) history.replaceState(null, '', path + (s ? `?${s}` : ''));
}

/** 我的邀请链接：网页端用当前站点地址，客户端（file:// 等）用平台配置的站点地址 */
export function inviteLink(code: string, siteUrl?: string) {
  const base = siteUrl || (location.protocol.startsWith('http') ? `${location.origin}${location.pathname.replace(/\/invite\/[^/]*\/?$/, '/').replace(/[^/]*$/, '')}` : '');
  return base ? `${base.replace(/\/+$/, '')}/invite/${code}` : `?ref=${code}`;
}

// 模块加载时就记住链接里的邀请码：网页根路径带 ?ref= 时先显示官网首页，点“开始使用”跳到 /login 会丢掉查询参数
if (typeof location !== 'undefined' && inviteRefFromUrl()) readInviteRef();
