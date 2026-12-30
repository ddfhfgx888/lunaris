/** 仅放行安全外链协议（http/https/mailto/站内锚点），彻底阻断 javascript:/data:/vbscript: XSS */
export function safeHttpUrl(raw?: string | null): string {
  const s = (raw ?? '').trim();
  if (!s) return '';
  if (s.startsWith('#') || s.startsWith('/')) return s;
  try {
    const u = new URL(s);
    if (u.protocol === 'https:' || u.protocol === 'http:' || u.protocol === 'mailto:') return s;
  } catch {
    return '';
  }
  return '';
}

/** 支付跳转白名单：允许 http/https 以及常见移动支付 App 唤起协议，严禁 javascript:/data:/file: */
export function safePaymentUrl(raw?: string | null): string {
  const s = (raw ?? '').trim();
  if (!s) return '';
  try {
    const u = new URL(s);
    if (['https:', 'http:', 'alipays:', 'alipay:', 'weixin:', 'weixinul:'].includes(u.protocol)) return s;
  } catch {
    return '';
  }
  return '';
}
