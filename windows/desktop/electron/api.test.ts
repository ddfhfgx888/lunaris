// 令牌代理：界面永远拿不到真实令牌；登录、刷新、切换账号、退出仍然正常。
import assert from 'node:assert/strict';
import { test } from 'node:test';
import { Api, pageTokens, tokenUserId, type FetchSink, type Tokens } from './api.ts';
import { callerOf, fetchOutside, isAppUrl, isLocalIp, isTrustedSender, newPageKey, Previews } from './pageGuard.ts';

const jwt = (uid: string, n: number) => `h.${Buffer.from(JSON.stringify({ uid, n })).toString('base64url')}.SECRET-${uid}-${n}`;

/** 假服务器：刷新令牌是轮换的，旧的立即作废，和真实后端一致 */
function world(saved: Tokens | null = null, accounts: Record<string, string> = {}, listed: string[] = []) {
  let n = 100;
  const valid = new Map<string, string>(); // 刷新令牌 → 用户
  const issue = (uid: string): Tokens => { const t = { accessToken: jwt(uid, ++n), refreshToken: `REFRESH-${uid}-${n}` }; valid.set(t.refreshToken, uid); return t; };
  const access = new Set<string>();
  const w = {
    valid, access, issue, calls: [] as { path: string; auth: string | null; body: any }[], down: 0 as number,
    disk: saved, accounts, listed: new Set(listed),
    logins: 0, logouts: 0, signedOut: 0,
  };
  const reply = (status: number, data?: unknown, type = 'application/json') => new Response(data === undefined ? null : JSON.stringify(data), { status, headers: { 'content-type': type } });
  const api = new Api(() => 'http://srv.test', {
    loadTokens: () => w.disk, saveTokens: (_s, t) => { w.disk = t; },
    loadAccounts: () => ({ ...w.accounts }), saveAccounts: (_s, a) => { w.accounts = { ...a }; },
    isListed: id => w.listed.has(id),
    fetch: async (url, init) => {
      const path = url.replace('http://srv.test/api/v1', ''), h = new Headers(init.headers);
      const text = init.body ? (typeof init.body === 'string' ? init.body : new TextDecoder().decode(init.body as Uint8Array)) : '';
      const body = text ? JSON.parse(text) : null;
      w.calls.push({ path, auth: h.get('authorization'), body });
      if (w.down) return reply(w.down, { code: 'x' });
      const grant = (uid: string) => { const t = issue(uid); access.add(t.accessToken); return t; };
      switch (path) {
        case '/auth/login': case '/setup/complete': return reply(200, { ...grant(body.email), expiresIn: 900 });
        case '/auth/refresh': { const uid = valid.get(body.refreshToken); if (!uid) return reply(401, { code: 'auth.invalid_token' }); valid.delete(body.refreshToken); return reply(200, grant(uid)); }
        case '/auth/logout': valid.delete(body.refreshToken); return reply(204);
        case '/auth/switch-org': { const uid = valid.get(body.refreshToken); if (!uid) return reply(401, {}); valid.delete(body.refreshToken); return reply(200, grant(uid)); }
        case '/me/password': return reply(200, grant('u1'));
        case '/avatars/a': return reply(200, {}, 'image/png');
        case '/share/x': return reply(200, { secret: 1 });
        default: return access.has((h.get('authorization') ?? '').replace('Bearer ', '')) ? reply(200, { path }) : reply(401, { code: 'auth.invalid_token' });
      }
    },
  });
  api.onLogin = () => { w.logins++; }; api.onLogout = () => { w.logouts++; }; api.onSignedOut = () => { w.signedOut++; };
  const collect = () => { const r = { status: 0, text: '' }; const sink: FetchSink = { head: s => { r.status = s; }, chunk: d => { r.text += new TextDecoder().decode(d); }, end: () => {} }; return { r, sink }; };
  /** 主界面发一个请求；顺便检查响应里没有任何真实令牌 */
  const page = async (method: string, path: string, body?: unknown) => {
    const { r, sink } = collect();
    await api.proxy({ method, path, headers: { authorization: 'Bearer from-page', cookie: 'c=1' }, body: body === undefined ? undefined : new TextEncoder().encode(JSON.stringify(body)) }, sink, new AbortController().signal);
    assert.doesNotMatch(r.text, /SECRET|REFRESH/, `${path} 把真实令牌交给了界面`);
    return { status: r.status, data: r.text ? JSON.parse(r.text) : null };
  };
  const media = async (path: string) => { const { r, sink } = collect(); await api.proxyPublicMedia({ method: 'GET', path, headers: {} }, sink, new AbortController().signal); return r; };
  return { w, api, page, media };
}

test('登录、首次设置、切换组织、改密都只给界面占位令牌，主进程用真实令牌发请求', async () => {
  const { w, api, page } = world();
  for (const [path, body, uid] of [['/auth/login', { email: 'u1' }, 'u1'], ['/setup/complete', { email: 'u1' }, 'u1'], ['/auth/switch-org', { orgId: 'o', refreshToken: 'desktop:u1' }, 'u1'], ['/me/password', {}, 'u1']] as const) {
    const r = await page('POST', path, body);
    assert.equal(r.status, 200, path);
    assert.equal(r.data.accessToken, pageTokens(uid).accessToken, path);
    assert.equal(r.data.refreshToken, 'desktop:u1', path);
    assert.equal(tokenUserId(r.data.accessToken), 'u1');
    assert.equal((await page('GET', '/me')).status, 200, path + ' 之后应保持登录');
    assert.equal(api.userId, 'u1');
  }
  assert.match(w.calls.at(-1)!.auth!, /SECRET/);
  assert.match(w.disk!.refreshToken, /^REFRESH-u1/);
  assert.equal(w.logins, 4);
  assert.equal(w.calls.find(c => c.path === '/setup/complete')!.auth, null, '公开接口不带登录身份');
});

test('访问令牌过期时主进程自动刷新一次；界面主动刷新也只得到占位值', async () => {
  const { w, page } = world();
  await page('POST', '/auth/login', { email: 'u1' });
  w.access.clear();
  const rs = await Promise.all([page('GET', '/a'), page('GET', '/b'), page('GET', '/c')]);
  assert.deepEqual(rs.map(r => r.status), [200, 200, 200]);
  assert.equal(w.calls.filter(c => c.path === '/auth/refresh').length, 1);
  const r = await page('POST', '/auth/refresh', { refreshToken: 'desktop:u1' });
  assert.equal(r.status, 200);
  assert.equal(r.data.refreshToken, 'desktop:u1');
});

test('刷新时服务器报 5xx 不登出；明确拒绝才登出', async () => {
  const { w, api, page } = world();
  await page('POST', '/auth/login', { email: 'u1' });
  w.down = 503;
  assert.equal((await page('POST', '/auth/refresh', { refreshToken: 'desktop:u1' })).status, 503);
  assert.ok(api.signedIn);
  w.down = 0; w.valid.clear(); w.access.clear();
  assert.equal((await page('GET', '/me')).status, 401);
  assert.ok(!api.signedIn);
  assert.equal(w.signedOut, 1);
});

test('切换账号：拿到的是目标账号，再切回来仍有效；退出的账号在服务器上吊销', async () => {
  const { w, api, page } = world();
  await page('POST', '/auth/login', { email: 'u1' });
  w.listed.add('u1');
  await api.clear(); // “添加账号”：清掉当前登录，但 u1 还在列表里
  assert.ok(!api.signedIn);
  assert.match(w.accounts.u1, /^REFRESH-u1/);
  assert.equal(w.valid.size, 1, '添加账号不能吊销原来的账号');
  await page('POST', '/auth/login', { email: 'u2' });
  w.listed.add('u2');

  let r = await page('POST', '/auth/refresh', { refreshToken: 'desktop:u1' });
  assert.equal(tokenUserId(r.data.accessToken), 'u1');
  assert.equal(api.userId, 'u1');
  assert.deepEqual(Object.keys(w.accounts), ['u2']);
  r = await page('POST', '/auth/refresh', { refreshToken: 'desktop:u2' });
  assert.equal(tokenUserId(r.data.accessToken), 'u2');

  assert.equal((await page('POST', '/auth/logout', { refreshToken: 'desktop:u1' })).status, 204); // 退出另一个账号
  assert.equal(api.userId, 'u2');
  assert.deepEqual([...w.valid.values()], ['u2']);
  w.listed.clear();
  await page('POST', '/auth/logout', { refreshToken: 'desktop:u2' });
  assert.ok(!api.signedIn);
  assert.equal(w.valid.size, 0);
  assert.equal((await page('POST', '/auth/refresh', { refreshToken: 'desktop:u1' })).status, 401);
});

test('旧版本明文保存的账号令牌移进加密存储，偏好里只留代号', () => {
  const { w, api } = world({ accessToken: jwt('u1', 1), refreshToken: 'REFRESH-u1-1' }, { gone: 'REFRESH-gone' });
  const list = JSON.stringify({ v: 1, active: 'u1', accounts: [
    { userId: 'u1', email: 'a', refreshToken: 'REFRESH-u1-old' }, { userId: 'u2', email: 'b', refreshToken: 'REFRESH-u2-1' }, { userId: 'u3', email: 'c', refreshToken: '-' }] });
  const out = api.adoptAccounts(list);
  assert.doesNotMatch(out, /REFRESH/);
  assert.deepEqual(JSON.parse(out).accounts.map((a: any) => a.refreshToken), ['desktop:u1', 'desktop:u2', 'desktop:u3']);
  assert.deepEqual(w.accounts, { u2: 'REFRESH-u2-1' });
  assert.equal(api.adoptAccounts(out), out);
  assert.equal(api.adoptAccounts('坏数据'), '坏数据');
});

test('不带页面密钥的请求：没有登录身份，只能取图片', async () => {
  const { w, page, media } = world();
  await page('POST', '/auth/login', { email: 'u1' });
  assert.equal((await media('/avatars/a')).status, 200);
  const r = await media('/share/x');
  assert.equal(r.status, 403);
  assert.doesNotMatch(r.text, /secret/);
  assert.equal(w.calls.at(-1)!.auth, null);

  const key = newPageKey();
  assert.equal(callerOf('POST', key, key), 'page');
  assert.equal(callerOf('GET', null, key), 'media');
  for (const bad of [null, '', key.slice(1), 'x'.repeat(64), '密'.repeat(64)]) assert.equal(callerOf('POST', bad, key), 'deny');
  assert.equal(callerOf('GET', 'wrong', key), 'deny');
  assert.equal(callerOf('POST', '', ''), 'deny');
});

test('IPC 只接受主窗口顶层框架，且必须停在主界面上', () => {
  const main = {}, origin = 'http://127.0.0.1:8080';
  const from = (url: string, parent: unknown = null, sender: unknown = main) => isTrustedSender({ sender, senderFrame: { parent, url } }, main, origin);
  assert.ok(from(origin + '/'));
  assert.ok(from(origin + '/?ref=x'));
  assert.ok(!from(origin + '/', {}), '子框架');
  assert.ok(!from(origin + '/', null, {}), '其它窗口');
  assert.ok(!from('http://127.0.0.1:8080.evil.test/'));
  assert.ok(!from('https://abc.preview.invalid/'));
  assert.ok(!from(origin + '/api/v1/files/x'), '服务器原样返回的内容');
  assert.ok(!isTrustedSender({ sender: main, senderFrame: null }, main, origin));
  assert.ok(isAppUrl(origin + '/apis', origin) && !isAppUrl(origin + '/v1/x', origin) && !isAppUrl('about:blank', origin));
});

test('内网地址沿用浏览器的跨域规则，公网地址不受影响', async () => {
  let sent = 0;
  const go = async (url: string, init: RequestInit, type: string, extra: Record<string, string> = {}, strict = false) =>
    (await fetchOutside(new Request(url, init), async () => { sent++; return new Response('data', { headers: { 'content-type': type, ...extra } }); }, strict)).status;
  const lan = 'http://192.168.1.1/x';
  const blocked = 0; // Response.error()
  assert.equal(await go(lan, {}, 'application/json'), blocked);
  assert.equal(await go('http://localhost:3000/x', {}, 'text/html'), blocked);
  assert.equal(await go('http://[::1]:3000/x', {}, 'text/html'), blocked);
  assert.equal(await go(lan, {}, 'image/png'), 200);
  assert.equal(await go(lan, {}, 'text/javascript; charset=utf-8'), 200);
  assert.equal(await go(lan, {}, 'application/json', { 'access-control-allow-origin': '*' }), 200);
  assert.equal(await go('https://93.184.216.34/x', {}, 'application/json'), 200);
  assert.equal(await go('https://93.184.216.34/x', {}, 'application/json', {}, true), blocked);
  sent = 0; // 需要预检的请求根本不发出去
  assert.equal(await go(lan, { method: 'PUT', body: 'x' }, 'image/png'), blocked);
  assert.equal(await go(lan, { method: 'POST', body: '{}', headers: { 'content-type': 'application/json' } }, 'image/png'), blocked);
  assert.equal(await go(lan, { headers: { 'x-api': '1' } }, 'image/png'), blocked);
  assert.equal(sent, 0);
  for (const ip of ['127.0.0.1', '10.1.2.3', '172.31.0.1', '169.254.169.254', '::1', '::ffff:192.168.0.1', 'fd00::1', 'fe80::1']) assert.ok(isLocalIp(ip), ip);
  for (const ip of ['8.8.8.8', '172.32.0.1', '2606:4700::1']) assert.ok(!isLocalIp(ip), ip);
});

test('预览内容有自己的来源和沙箱策略，只能用登记过的地址取', async () => {
  const p = new Previews();
  const a = new URL(p.put('<b>1</b>')), b = new URL(p.put('<b>2</b>'));
  assert.notEqual(a.origin, b.origin);
  const r = p.respond(a)!;
  assert.equal(await r.text(), '<b>1</b>');
  assert.match(r.headers.get('content-security-policy')!, /^sandbox (?!.*allow-same-origin)/);
  assert.equal(p.respond(new URL('https://' + '0'.repeat(32) + '.preview.invalid/'))!.status, 404);
  assert.equal(p.respond(new URL('https://example.com/')), null);
});
