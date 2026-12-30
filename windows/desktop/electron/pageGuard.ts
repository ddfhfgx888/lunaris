import { randomBytes, timingSafeEqual } from 'node:crypto';
import { lookup } from 'node:dns/promises';
import { BlockList, isIP } from 'node:net';

/**
 * 区分“主界面自己”和“页面里的其它框架”（作品预览、第三方组件）。
 * 主进程拦截了所有 http(s) 请求，但拦截时看不到是哪个框架发的，所以由主界面在请求头里带上本次启动的随机密钥。
 * 密钥只通过预加载脚本交给主框架；作品在不透明源的沙箱框架里运行，没有预加载脚本，也读不到主界面。
 */
export const PAGE_HEADER = 'x-lunaris-page';
export const newPageKey = () => randomBytes(32).toString('hex');

export type Caller = 'page' | 'media' | 'deny';
export function callerOf(method: string, given: string | null | undefined, key: string): Caller {
  const a = Buffer.from(given ?? ''), b = Buffer.from(key);
  if (b.length > 0 && a.length === b.length && timingSafeEqual(a, b)) return 'page';
  return method === 'GET' && !given ? 'media' : 'deny';
}

/** 主界面自己的网址：同一来源，且不是会原样返回服务器内容的路径（那些页面不能带着预加载脚本打开） */
export function isAppUrl(raw: string, origin: string): boolean {
  try {
    const u = new URL(raw);
    return u.origin === origin && !/^\/(api|v1|downloads)(\/|$)/.test(u.pathname);
  } catch { return false; }
}

/** 调用主进程能力（IPC）的必须是主窗口的顶层框架，并且正停在主界面上 */
export function isTrustedSender(e: { sender: unknown; senderFrame: { parent: unknown; url: string } | null }, mainContents: unknown, origin: string): boolean {
  return !!mainContents && e.sender === mainContents && !!e.senderFrame && !e.senderFrame.parent && isAppUrl(e.senderFrame.url, origin);
}

// ---------- 本机与内网地址 ----------
// 所有 http(s) 请求都由主进程代发，浏览器原有的跨域检查对它们不起作用。公网地址本来就谁都能读，影响不大；
// 但作品里的脚本不能借此读取本机和局域网里的服务（路由器、NAS、开发服务器……），所以对这些地址补上同样的规则。
const LOCAL = new BlockList();
for (const [ip, bits] of [['0.0.0.0', 8], ['10.0.0.0', 8], ['100.64.0.0', 10], ['127.0.0.0', 8], ['169.254.0.0', 16], ['172.16.0.0', 12], ['192.168.0.0', 16], ['198.18.0.0', 15]] as const) LOCAL.addSubnet(ip, bits, 'ipv4');
for (const [ip, bits] of [['::', 127], ['fc00::', 7], ['fe80::', 10]] as const) LOCAL.addSubnet(ip, bits, 'ipv6');
export function isLocalIp(ip: string): boolean {
  const mapped = /^::ffff:(\d+\.\d+\.\d+\.\d+)$/i.exec(ip);
  const v = mapped ? mapped[1] : ip;
  return isIP(v) === 4 ? LOCAL.check(v, 'ipv4') : isIP(v) === 6 ? LOCAL.check(v, 'ipv6') : false;
}
export async function isLocalHost(hostname: string): Promise<boolean> {
  const h = hostname.replace(/^\[|\]$/g, '');
  if (isIP(h)) return isLocalIp(h);
  if (/(^|\.)localhost\.?$/i.test(h)) return true;
  // 解析不了的（例如只能经系统代理访问）按公网处理
  return lookup(h, { all: true }).then(a => a.some(x => isLocalIp(x.address)), () => false);
}
const PLAIN_HEADER = /^(accept|accept-language|content-language|content-type|range|referer|user-agent|sec-.*|cache-control|pragma|upgrade-insecure-requests)$/i;
const PLAIN_BODY = /^(application\/x-www-form-urlencoded|multipart\/form-data|text\/plain)\b/i;
/** 页面不用跨域许可就能使用的资源类型（脚本、样式、图片、字体、音视频） */
const EMBEDDABLE = /^(image|audio|video|font)\/|^(text|application)\/(javascript|x-javascript|ecmascript|css|wasm|font-[\w-]+)\b/i;

/** 代发一个跨来源请求。strict：不管目标在哪都按内网规则处理（服务器自己的其它接口）；手动跟随重定向并逐跳复查 SSRF */
export async function fetchOutside(req: Request, send: (r: Request) => Promise<Response>, strict = false): Promise<Response> {
  const no = () => Response.error(); // 和浏览器一样表现为网络错误
  const checkHeaders = (r: Request) => {
    const names: string[] = [];
    r.headers.forEach((_v, k) => { names.push(k); });
    const type = r.headers.get('content-type');
    return ['GET', 'HEAD', 'POST'].includes(r.method) && !names.some(k => !PLAIN_HEADER.test(k)) && (!type || PLAIN_BODY.test(type));
  };
  let cur = new Request(req, { redirect: 'manual' });
  for (let hop = 0; hop < 6; hop++) {
    const curUrl = new URL(cur.url);
    const local = strict || (await isLocalHost(curUrl.hostname));
    if (local && !checkHeaders(cur)) return no();
    const res = await send(cur);
    if (res.status >= 300 && res.status < 400) {
      const loc = res.headers.get('location');
      if (!loc) return res;
      let nextUrl: URL;
      try { nextUrl = new URL(loc, curUrl); } catch { return no(); }
      if (nextUrl.protocol !== 'http:' && nextUrl.protocol !== 'https:') return no();
      await res.body?.cancel().catch(() => {});
      const nextMethod = res.status === 307 || res.status === 308 ? cur.method : 'GET';
      cur = new Request(nextUrl.href, { method: nextMethod, headers: cur.headers, redirect: 'manual' });
      continue;
    }
    if (!local) return res;
    const allowed = res.headers.get('access-control-allow-origin');
    if (allowed === '*' || allowed === 'null' || EMBEDDABLE.test(res.headers.get('content-type') ?? '')) return res;
    await res.body?.cancel().catch(() => {});
    return no();
  }
  return no();
}

/** 主界面的内容安全策略：只运行安装包里的脚本（以及人机验证组件），这样就算有内容注入也执行不了脚本 */
export const APP_CSP = "script-src 'self' 'wasm-unsafe-eval' https://challenges.cloudflare.com https://www.google.com/recaptcha/ https://www.gstatic.com/recaptcha/ https://*.hcaptcha.com https://smartcaptcha.cloud.yandex.ru; base-uri 'self'; frame-ancestors 'none'";

/**
 * 作品预览：每份内容一个随机的、不存在的域名（.invalid 永远不会解析），由主进程直接回应。
 * 这样它有自己的来源，不继承主界面的安全策略，也和服务器地址无关。
 */
const PREVIEW_HOST = /^([0-9a-f]{32})\.preview\.invalid$/;
export class Previews {
  private docs = new Map<string, string>();
  put(html: string): string {
    const id = randomBytes(16).toString('hex');
    this.docs.set(id, html);
    while (this.docs.size > 40) this.docs.delete(this.docs.keys().next().value!);
    return `https://${id}.preview.invalid/`;
  }
  /** 不是预览地址返回 null */
  respond(url: URL): Response | null {
    const m = PREVIEW_HOST.exec(url.hostname);
    if (!m) return null;
    const html = url.pathname === '/' ? this.docs.get(m[1]) : undefined;
    if (html === undefined) return new Response('', { status: 404 });
    return new Response(html, { headers: {
      'content-type': 'text/html; charset=utf-8', 'cache-control': 'no-store', 'referrer-policy': 'no-referrer',
      'content-security-policy': 'sandbox allow-scripts allow-forms allow-modals',
    } });
  }
}