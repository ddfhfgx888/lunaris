import assert from 'node:assert/strict';
import { createHash, createHmac } from 'node:crypto';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { after, before, describe, it } from 'node:test';
import { WebSocketServer } from 'ws';
import { LocalAgent } from './agent.ts';
import { AgentConnection, type DeviceCreds } from './connection.ts';
import { McpHost } from './mcp.ts';
import { defaultRemote, deviceSig, deviceState, effectiveRemoteRoots, isDeviceUuid, rootId, SeenIds } from './remote.ts';
import type { Policy, ToolCall } from './types.ts';

const waitFor = async (f: () => boolean, ms = 4000) => {
  const t = Date.now();
  while (!f()) { if (Date.now() - t > ms) throw new Error('等待超时'); await new Promise(r => setTimeout(r, 20)); }
};

describe('远程控制：签名与状态', () => {
  it('sig = hex(HMAC-SHA256(SHA-256(密钥), nonce + deviceId))', () => {
    const secret = 'c2VjcmV0LXZhbHVl', nonce = 'bm9uY2UtYmFzZTY0', id = '3f1c2b9e-0000-4000-8000-000000000001';
    const key = createHash('sha256').update(secret).digest();
    assert.equal(deviceSig(secret, nonce, id), createHmac('sha256', key).update(nonce + id).digest('hex'));
    assert.notEqual(deviceSig(secret, nonce, id), deviceSig(secret, nonce + 'x', id)); // nonce 变了签名就变（防重放）
    assert.notEqual(deviceSig(secret, nonce, id), createHmac('sha256', secret).update(nonce + id).digest('hex')); // 不是拿密钥原文当 HMAC 密钥
  });

  it('只有 uuid 才算已注册设备 id（旧版 12 位 id 不算）', () => {
    assert.equal(isDeviceUuid('3f1c2b9e-0000-4000-8000-000000000001'), true);
    assert.equal(isDeviceUuid('a1b2c3d4e5f6'), false);
    assert.equal(isDeviceUuid(undefined), false);
  });

  it('远程目录 = 勾选的 ∩ 仍然授权的；关闭时为空；状态里只有 id 和显示名', () => {
    const a = path.resolve('C:\\work\\reports'), b = path.resolve('C:\\work\\private');
    const remote = { enabled: true, roots: [a, b], maxMode: 'ask' as const };
    assert.deepEqual(effectiveRemoteRoots(remote, [a]), [a]); // b 本机已取消授权
    assert.deepEqual(effectiveRemoteRoots({ ...remote, enabled: false }, [a, b]), []);
    const st = deviceState(remote, [a, b], '1.0.0');
    assert.deepEqual(st.roots, [{ id: rootId(a), label: 'reports' }, { id: rootId(b), label: 'private' }]);
    assert.ok(!JSON.stringify(st).toLowerCase().includes('c:\\\\work'), '不能把完整路径发给服务端');
    assert.equal(st.remoteEnabled, true);
    assert.equal(st.remoteMode, 'ask');
    // 默认：开关开着，但一个目录都没勾，别的设备什么也读不到
    const def = deviceState(defaultRemote(), [a], '1.0.0');
    assert.equal(def.remoteEnabled, true);
    assert.deepEqual(def.roots, []);
    const off = deviceState({ ...defaultRemote(), enabled: false }, [a], '1.0.0');
    assert.equal(off.remoteEnabled, false);
    assert.deepEqual(off.roots, []);
  });

  it('重复的调用 id 只放行一次', () => {
    const s = new SeenIds(3);
    assert.equal(s.add('a'), true);
    assert.equal(s.add('a'), false);
    s.add('b'); s.add('c'); s.add('d'); // 超过上限后最老的被挤掉
    assert.equal(s.add('a'), true);
  });
});

describe('远程控制：电脑端策略', () => {
  let root: string, outside: string, policy: Policy;
  before(() => {
    root = fs.mkdtempSync(path.join(os.tmpdir(), 'lunaris-rc-'));
    fs.mkdirSync(path.join(root, 'shared'));
    fs.mkdirSync(path.join(root, 'secret'));
    fs.writeFileSync(path.join(root, 'shared', 'a.txt'), 'hello remote');
    fs.writeFileSync(path.join(root, 'secret', 'k.txt'), 'top secret');
    outside = fs.mkdtempSync(path.join(os.tmpdir(), 'lunaris-rc-out-'));
    // 本机授权了 root 和 shared；只有 shared 勾选允许远程；写入和命令在本机设成“总是允许”
    policy = {
      roots: [root, path.join(root, 'shared')], modes: { fs_write: 'allow', shell: 'allow' }, enabled: true,
      remote: { enabled: true, roots: [path.join(root, 'shared')], maxMode: 'ask' },
    };
  });
  after(() => { fs.rmSync(root, { recursive: true, force: true }); fs.rmSync(outside, { recursive: true, force: true }); });

  const agent = () => new LocalAgent(policy, new McpHost(), async () => 'once');
  let n = 0;
  const rc = (tool: string, args: Record<string, unknown>, extra: Partial<ToolCall> = {}): ToolCall =>
    ({ id: `rc-${++n}-${Math.random()}`, tool, args, origin: { remote: true, clientName: '小米 14' }, ...extra });
  const sig = () => new AbortController().signal;

  it('只读工具在勾选的目录里可用，且不弹确认', async () => {
    const a = agent();
    const r = await a.execute(rc('fs_read', { path: path.join(root, 'shared', 'a.txt') }), sig());
    assert.equal(r.ok, true);
    assert.match(r.text, /hello remote/);
    const l = await a.execute(rc('fs_list', { path: path.join(root, 'shared') }), sig());
    assert.equal(l.ok, true);
    assert.match(l.text, /a\.txt/);
    assert.equal(a.entries.at(-1)?.remote, '小米 14');
  });

  it('远程结果里的本机完整路径换成目录显示名；执行期间会通知横条', async () => {
    const a = agent();
    const seenActive: string[][] = [];
    a.onRemoteChange = () => seenActive.push(a.remoteClients);
    const l = await a.execute(rc('fs_list', { path: '.' }), sig());
    assert.equal(l.ok, true);
    assert.ok(!l.text.includes(root), '远程列目录的结果里带了本机完整路径：' + l.text);
    assert.match(l.text, /a\.txt/);
    assert.deepEqual(seenActive, [['小米 14'], []], '开始时横条应出现，结束后应消失');
    assert.deepEqual(a.remoteClients, []);
  });

  it('没勾选的目录、目录外、用 .. 绕出去的路径一律拒绝，错误里不带完整路径', async () => {
    const a = agent();
    for (const p of [path.join(root, 'secret', 'k.txt'), path.join(outside, 'x.txt'), path.join(root, 'shared', '..', 'secret', 'k.txt')]) {
      const r = await a.execute(rc('fs_read', { path: p }), sig());
      assert.equal(r.ok, false, p);
      assert.ok(!r.text.includes(root) && !r.text.includes('top secret'), '错误信息泄露了路径或内容：' + r.text);
    }
  });

  it('写入、删除、命令、打开网页和 MCP 远程一律禁止（哪怕本机设成了“允许”）', async () => {
    const a = agent();
    const cases: Array<[string, Record<string, unknown>]> = [
      ['fs_write', { path: path.join(root, 'shared', 'n.txt'), content: 'x' }],
      ['fs_delete', { path: path.join(root, 'shared', 'a.txt') }],
      ['shell', { command: 'echo hi' }],
      ['open_url', { url: 'https://example.com' }],
      ['mcp__x__y', {}],
    ];
    for (const [tool, args] of cases) {
      const r = await a.execute(rc(tool, args), sig());
      assert.equal(r.ok, false, tool);
      assert.match(r.text, /只读/);
    }
    assert.ok(!fs.existsSync(path.join(root, 'shared', 'n.txt')));
    assert.ok(fs.existsSync(path.join(root, 'shared', 'a.txt')));
  });

  it('远程开关关闭、重复 id、已过期的调用都拒绝', async () => {
    const a = agent();
    const same = rc('fs_read', { path: path.join(root, 'shared', 'a.txt') });
    assert.equal((await a.execute(same, sig())).ok, true);
    const dup = await a.execute({ ...same }, sig());
    assert.equal(dup.ok, false);
    assert.match(dup.text, /重复/);
    const late = await a.execute(rc('fs_read', { path: path.join(root, 'shared', 'a.txt') }, { deadline: Date.now() - 1000 }), sig());
    assert.equal(late.ok, false);
    assert.match(late.text, /截止/);
    policy.remote!.enabled = false;
    const off = await a.execute(rc('fs_read', { path: path.join(root, 'shared', 'a.txt') }), sig());
    assert.equal(off.ok, false);
    assert.match(off.text, /关闭远程控制/);
    policy.remote!.enabled = true;
  });

  it('本机自用调用不受远程策略影响', async () => {
    const a = agent();
    const r = await a.execute({ id: 'local-1', tool: 'fs_read', args: { path: path.join(root, 'secret', 'k.txt') }, origin: { remote: false } }, sig());
    assert.equal(r.ok, true);
    assert.match(r.text, /top secret/);
  });
});

describe('远程控制：连接握手（假服务器，proto=2）', () => {
  it('首次注册 → 保存密钥 → HMAC 应答 → auth.ok 后声明工具；再连接用已保存的密钥签名', async () => {
    const SECRET = 'first-time-secret', ID = '3f1c2b9e-0000-4000-8000-0000000000aa';
    type Seen = { url: string; headers: Record<string, string | string[] | undefined>; auth?: { sig: string; state: unknown }; nonce: string };
    const seen: Seen[] = [];
    const wss = new WebSocketServer({ port: 0 });
    const port = (wss.address() as { port: number }).port;
    let connections = 0;
    let gotState = false;
    wss.on('connection', (ws, req) => {
      const k = ++connections;
      const nonce = Buffer.from('nonce-' + k).toString('base64');
      const rec: Seen = { url: req.url ?? '', headers: req.headers, nonce };
      seen.push(rec);
      const registering = !req.headers['x-device-id'];
      ws.send(JSON.stringify({ type: 'hello', proto: 2, deviceId: ID, nonce, serverTime: Date.now(), ...(registering ? { deviceSecret: SECRET, registered: true } : {}) }));
      ws.on('message', raw => {
        const m = JSON.parse(raw.toString());
        if (m.type === 'auth') { rec.auth = m; ws.send(JSON.stringify({ type: 'auth.ok', deviceId: ID, name: 'PC', localToken: 'lt-' + k })); }
        if (m.type === 'tools.register') ws.send(JSON.stringify({ type: 'tools.registered', output: String(m.tools.length) }));
        if (m.type === 'state') { gotState = true; ws.send(JSON.stringify({ type: 'state.ok' })); }
      });
    });

    let creds: DeviceCreds | undefined;
    const policy: Policy = { roots: [os.tmpdir()], modes: {}, enabled: true, remote: { enabled: true, roots: [os.tmpdir()], maxMode: 'ask' } };
    const agent = new LocalAgent(policy, new McpHost(), async () => 'once');
    const mk = () => new AgentConnection({
      server: `http://127.0.0.1:${port}`, token: async () => 'ACCESS-TOKEN', agent, deviceName: 'TEST-PC', appVersion: '9.9.9',
      creds: { load: () => creds, save: c => { creds = c; }, clear: () => { creds = undefined; } },
      state: () => deviceState(policy.remote, policy.roots, '9.9.9'),
    });

    const c1 = mk();
    c1.start();
    await waitFor(() => c1.state === 'online' && c1.registered > 0);
    const a = seen[0];
    assert.match(a.url, /proto=2/);
    assert.match(a.url, /platform=windows/);
    assert.match(a.url, /version=9\.9\.9/);
    assert.match(a.url, /device=TEST-PC/);
    assert.ok(!a.url.includes('token='), '令牌不能放在 URL 里');
    assert.equal(a.headers.authorization, 'Bearer ACCESS-TOKEN');
    assert.equal(a.headers['x-device-id'], undefined); // 首次注册不带
    assert.deepEqual(creds, { id: ID, secret: SECRET });
    assert.equal(a.auth?.sig, deviceSig(SECRET, a.nonce, ID));
    assert.equal((a.auth?.state as { remoteEnabled: boolean }).remoteEnabled, true);
    assert.equal(c1.localToken, 'lt-1');
    assert.equal(c1.deviceId, ID);

    // 状态变化后全量上报
    policy.remote!.enabled = false;
    c1.reportState();
    await waitFor(() => gotState);
    await c1.stop();

    // 再次连接：带 X-Device-Id，用保存的密钥签名（服务端这次不再下发密钥）
    const c2 = mk();
    c2.start();
    await waitFor(() => c2.state === 'online');
    const b = seen[1];
    assert.equal(b.headers['x-device-id'], ID);
    assert.equal(b.auth?.sig, deviceSig(SECRET, b.nonce, ID));
    assert.notEqual(b.auth?.sig, a.auth?.sig, '每次握手的签名都不同');
    assert.equal(c2.localToken, 'lt-2');
    await c2.stop();
    wss.close();
  });

  it('device.revoked：清掉本地凭据并停止重连；device.limit_reached：退回 proto=1', async () => {
    const urls: string[] = [];
    const wss = new WebSocketServer({ port: 0 });
    const port = (wss.address() as { port: number }).port;
    let mode: 'revoked' | 'limit' = 'revoked';
    wss.on('connection', (ws, req) => {
      urls.push(req.url ?? '');
      if (req.url?.includes('proto=2')) {
        ws.send(JSON.stringify({ type: 'hello', proto: 2, deviceId: req.headers['x-device-id'], nonce: 'bm9uY2U=' }));
        ws.on('message', () => ws.send(JSON.stringify({ type: 'error', code: mode === 'revoked' ? 'device.revoked' : 'device.limit_reached', error: '测试' })));
      } else ws.send(JSON.stringify({ type: 'hello', deviceId: 'legacy123' }));
    });
    let creds: DeviceCreds | undefined = { id: '3f1c2b9e-0000-4000-8000-0000000000bb', secret: 's' };
    const policy: Policy = { roots: [], modes: {}, enabled: true };
    const agent = new LocalAgent(policy, new McpHost(), async () => 'once');
    const mk = () => new AgentConnection({
      server: `http://127.0.0.1:${port}`, token: async () => 't', agent, deviceName: 'PC', appVersion: '1',
      creds: { load: () => creds, save: c => { creds = c; }, clear: () => { creds = undefined; } }, state: () => ({}),
    });

    const c = mk();
    c.start();
    await waitFor(() => !!c.halted);
    assert.equal(creds, undefined);
    assert.match(c.halted!, /解绑/);
    const count = urls.length;
    await new Promise(r => setTimeout(r, 1500));
    assert.equal(urls.length, count, '被解绑后不应自动重连');
    await c.stop();

    mode = 'limit';
    creds = { id: '3f1c2b9e-0000-4000-8000-0000000000cc', secret: 's' };
    const d = mk();
    d.start();
    await waitFor(() => d.state === 'online' && d.proto === 1);
    assert.ok(urls.some(u => !u.includes('proto=2')), '应退回旧协议');
    await d.stop();
    wss.close();
  });
});
