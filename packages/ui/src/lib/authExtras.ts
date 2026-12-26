// 登录扩展（邮箱验证码、找回密码、第三方登录、Turnstile）在前端用到的类型与小工具。见 api/CHANGES.md 对应一节。
import { tr } from '../i18n';
import { api, apiUrl, getHost, hostPlatform, type Tokens } from './api';

/** bootstrap 里与登录方式有关的字段（只含公开信息） */
export type AuthBoot = {
  emailEnabled?: boolean;
  passwordResetEnabled?: boolean;
  requireEmailVerification?: boolean;
  oauth?: { [name: string]: { enabled: boolean } };
  turnstile?: { enabled: boolean; provider?: string; siteKey?: string };
};

const oauthErrors: Record<string, string> = {
  'auth.oauth_cancelled': tr('已取消第三方授权'),
  'auth.oauth_disabled': tr('第三方登录未启用'),
  'auth.oauth_failed': tr('第三方登录校验失败，请重试'),
  'auth.oauth_state_invalid': tr('登录请求已过期，请重新点击“使用第三方登录”'),
  'auth.oauth_email_unverified': tr('该第三方账号的邮箱未验证'),
  'auth.oauth_domain_not_allowed': tr('该邮箱域名不允许登录'),
  'auth.oauth_link_required': tr('请先登录并在网页设置中绑定该第三方账号'),
  'auth.oauth_link_expired': tr('绑定请求已过期，请重新点击绑定'),
  'auth.identity_taken': tr('这个第三方账号已绑定到其他用户'),
  'auth.identity_exists': tr('你已绑定过另一个第三方账号，请先解绑'),
  'auth.registration_closed': tr('当前不开放注册'),
  'auth.pending_approval': tr('注册成功，等待管理员审核'),
  'auth.rate_limited': tr('请求过于频繁，请稍后再试'),
};
export const oauthErrorText = (code: string) => oauthErrors[code] ?? (code.startsWith('auth.') ? tr('第三方登录失败，请重试') : code);

const PENDING_KEY = 'lx_oauth_pending';
function takePendingLogin(): boolean {
  try {
    const at = Number(sessionStorage.getItem(PENDING_KEY));
    sessionStorage.removeItem(PENDING_KEY);
    return at > 0 && Date.now() - at < 15 * 60_000;
  } catch { return false; }
}

/** 读取并清掉地址栏里 Google 回跳带回的结果（#lx_oauth_code / #lx_oauth_error / #lx_oauth_linked） */
export function takeOAuthResult(): { code?: string; error?: string; linked?: string } {
  const h = location.hash.replace(/^#/, '');
  if (!h.includes('lx_oauth_')) return {};
  const p = new URLSearchParams(h);
  history.replaceState(null, '', location.pathname + location.search);
  const code = p.get('lx_oauth_code') ?? undefined;
  // 别人做好的带登录码链接会让你登进他的账号：没有从这个标签页点过“使用 第三方登录”就不收
  if (code && !takePendingLogin()) return { error: 'auth.oauth_state_invalid' };
  return { code, error: p.get('lx_oauth_error') ?? undefined, linked: p.get('lx_oauth_linked') ?? undefined };
}

/** 找回密码邮件里的链接：#reset=邮箱 */
export function takeResetHash(): string | null {
  const m = location.hash.match(/^#reset=([^&]+)/);
  if (!m) return null;
  history.replaceState(null, '', location.pathname + location.search);
  try { return decodeURIComponent(m[1]); } catch { return null; }
}

export const exchangeOAuthCode = (code: string) => api<Tokens>('/auth/oauth/exchange', 'POST', { code });

/** 第三方登录只在网页端提供（桌面 / 手机走系统浏览器回调，见文档），整页跳转 */
export const googleLoginAvailable = (b?: AuthBoot) => !!b?.oauth?.google?.enabled && (hostPlatform() === 'web' || !!getHost().nativeOAuth);
export const nativeOAuthAvailable = () => !!getHost().nativeOAuth;

/** 原生客户端的 第三方登录：宿主在系统浏览器里完成授权并返回一次性登录码，这里带 verifier 换令牌 */
export async function nativeGoogleLogin(provider = 'google'): Promise<Tokens> {
  const r = await getHost().nativeOAuth!(provider);
  if (r.error) throw new Error(oauthErrorText(r.error));
  if (!r.code) throw new Error(tr('已取消第三方授权'));
  return api<Tokens>('/auth/oauth/exchange', 'POST', { code: r.code, codeVerifier: r.verifier });
}

/** 原生客户端绑定 Google：用系统浏览器打开一次性绑定地址，完成后回到应用刷新 */
export async function nativeGoogleLink(provider = 'google') {
  const r = await api<{ url: string }>('/me/identities/' + provider + '/link', 'POST', { return: '/' });
  getHost().openExternal(new URL(r.url, location.origin).href);
}

export function startGoogleLogin(provider = 'google') {
  const q = new URLSearchParams({ platform: 'web', return: location.pathname || '/' });
  try { sessionStorage.setItem(PENDING_KEY, String(Date.now())); } catch { /* 存储不可用时回跳会提示重新登录 */ }
  location.assign(apiUrl('/auth/oauth/' + provider + '/start?' + q.toString()));
}

/** 已登录用户绑定 Google：先取一次性票据，再整页跳转 */
export async function startGoogleLink(provider = 'google') {
  const r = await api<{ url: string }>('/me/identities/' + provider + '/link', 'POST', { return: location.pathname || '/' });
  // 票据地址是 /api/v1/... 的站内相对路径；网页端 apiBase 为 /api/v1，直接跳转
  location.assign(r.url);
}
