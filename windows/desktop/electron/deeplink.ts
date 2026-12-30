/**
 * 协议链接 lunaris://invite/<邀请码>（也认 lunaris://invite?code=<邀请码> 与 lunaris://register?ref=<邀请码>）。
 * 只取邀请码，格式与共享界面一致（4–32 位字母数字和连字符，首位字母数字）；其他内容一律忽略，不执行任何动作。
 */
const CODE_RE = /^[A-Za-z0-9][A-Za-z0-9-]{3,31}$/;

export function inviteFromDeepLink(raw: string): string | null {
  let u: URL;
  try { u = new URL(raw); } catch { return null; }
  if (u.protocol !== 'lunaris:') return null;
  // lunaris://invite/CODE → host=invite, pathname=/CODE
  const kind = u.hostname.toLowerCase();
  let code = '';
  if (kind === 'invite') {
    let rawSeg = u.pathname.replace(/^\/+|\/+$/g, '');
    try { rawSeg = decodeURIComponent(rawSeg); } catch { rawSeg = ''; }
    code = rawSeg || u.searchParams.get('code') || '';
  } else if (kind === 'register') code = u.searchParams.get('ref') ?? '';
  return CODE_RE.test(code) ? code.toUpperCase() : null;
}

/** 命令行参数里找协议链接（Windows 把链接作为参数传给应用） */
export const deepLinkFromArgv = (argv: string[]): string | null => argv.find(a => /^lunaris:\/\//i.test(a)) ?? null;
