import assert from 'node:assert/strict';
import fs from 'node:fs';
import http from 'node:http';
import os from 'node:os';
import path from 'node:path';
import { after, before, describe, it } from 'node:test';
import { fileURLToPath } from 'node:url';
import { PiEngine, type SseSink } from './engine.ts';
import type { EngineDeps, PiRuntime } from './types.ts';

// 契约测试：用**真实的 Pi**（windows/desktop/agent 里 npm ci 装的固定版本）跑完整链路：
// 引擎 → 本地转发 → 假 Lunaris 服务器（代理令牌、/v1、engine-messages）。没装 Pi 的环境跳过。
const here = path.dirname(fileURLToPath(import.meta.url));
const agentDir = path.resolve(here, '..', '..', 'agent');
// 设了 LUNARIS_PI_PACKAGED_DIR（打包后的 win-unpacked 目录）时，用打包后的 Lunaris.exe 当 Node、用 resources/agent 里的文件跑，验证安装包的真实布局。
const pkgDir = process.env.LUNARIS_PI_PACKAGED_DIR;
const res = pkgDir ? path.join(pkgDir, 'resources', 'agent') : agentDir;
const cli = path.join(res, 'node_modules', '@earendil-works', 'pi-coding-agent', 'dist', 'bundle', 'cli.js');
const guard = pkgDir ? path.join(res, 'lunaris-guard.ts') : path.resolve(here, '..', '..', '..', '..', 'infra', 'sandbox', 'pi', 'lunaris-guard.ts');
const have = fs.existsSync(cli) && fs.existsSync(guard);
const runtime: PiRuntime = pkgDir
  ? { exec: path.join(pkgDir, 'Lunaris.exe'), execIsElectron: true, launcher: path.join(res, 'launch.mjs'), cli, guard }
  : { exec: process.execPath, execIsElectron: false, launcher: path.join(agentDir, 'launch.mjs'), cli, guard };

interface Fake {
  url: string; close(): Promise<void>;
  seen: { completions: Array<{ auth: string; model: string; tools: string[]; toolMsgs: number; lastUser: string }>; revoked: string[]; engineMessages: any[]; refreshes: number; issues: number; issued: string[] };
  opts: { llmMode: 'read' | 'bash' | 'write' | 'slow' | 'env'; expire401Once: boolean; permission: string };
}

async function fakeServer(): Promise<Fake> {
  const seen: Fake['seen'] = { completions: [], revoked: [], engineMessages: [], refreshes: 0, issues: 0, issued: [] };
  const opts: Fake['opts'] = { llmMode: 'read', expire401Once: false, permission: 'auto' };
  let gen = 0;
  const srv = http.createServer((req, res) => {
    let body = '';
    req.on('data', c => (body += c));
    req.on('end', async () => {
      const u = new URL(req.url ?? '/', 'http://x');
      const json = (st: number, o: unknown) => { res.writeHead(st, { 'Content-Type': 'application/json' }); res.end(JSON.stringify(o)); };
      const issue = () => { gen++; seen.issued.push('lxa-T' + gen); return { id: 'tok' + gen, token: 'lxa-T' + gen, refreshToken: 'lxr-R' + gen, expiresAt: new Date(Date.now() + 7200_000).toISOString(), refreshExpiresAt: new Date(Date.now() + 86400_000).toISOString(), expiresIn: 7200 }; };
      if (u.pathname === '/api/v1/agent/tokens' && req.method === 'POST') { seen.issues++; return json(201, issue()); }
      if (u.pathname === '/api/v1/agent/tokens/refresh') { seen.refreshes++; return json(200, issue()); }
      if (u.pathname === '/api/v1/agent/tokens' && req.method === 'DELETE') { seen.revoked.push(u.searchParams.get('chatId') ?? ''); res.writeHead(204).end(); return; }
      if (/^\/api\/v1\/agent\/tokens\/[^/]+$/.test(u.pathname) && req.method === 'DELETE') { seen.revoked.push(u.pathname.split('/').pop() ?? ''); res.writeHead(204).end(); return; }
      if (/^\/api\/v1\/chats\/[^/]+$/.test(u.pathname) && req.method === 'GET') return json(200, { id: 'c1', code: { engine: 'pi', environment: 'local', permission: opts.permission } });
      if (u.pathname === '/api/v1/models') return json(200, { data: [{ id: 'demo-model', displayName: 'Demo 模型', reasoning: { type: 'none' }, contextWindow: 100000, maxOutput: 4000 }] });
      if (/\/engine-messages$/.test(u.pathname)) { seen.engineMessages.push(JSON.parse(body)); return json(201, { userMessageId: 'u1', assistantMessageId: 'a1', title: '测试会话' }); }
      if (u.pathname === '/v1/chat/completions') {
        const auth = String(req.headers.authorization ?? '');
        if (opts.expire401Once) { opts.expire401Once = false; return json(401, { error: { message: 'token expired' } }); }
        const j = JSON.parse(body);
        const msgs: any[] = j.messages ?? [];
        const textOf = (m: any) => (typeof m.content === 'string' ? m.content : (m.content ?? []).map((p: any) => p.text ?? '').join(''));
        const lastUserIdx = msgs.map(m => m.role).lastIndexOf('user');
        const toolMsgs = msgs.slice(lastUserIdx + 1).filter(m => m.role === 'tool'); // 只数这一轮的工具结果（会话里有历史）
        seen.completions.push({ auth, model: j.model, tools: (j.tools ?? []).map((t: any) => t.function?.name), toolMsgs: toolMsgs.length, lastUser: textOf(msgs.filter(m => m.role === 'user').at(-1) ?? {}) });
        res.writeHead(200, { 'Content-Type': 'text/event-stream' });
        const send = (o: unknown) => res.write(`data: ${JSON.stringify(o)}\n\n`);
        const chunk = (delta: unknown, fin: string | null = null, usage?: unknown) => ({ id: 'c', object: 'chat.completion.chunk', created: 1, model: j.model, choices: [{ index: 0, delta, finish_reason: fin }], ...(usage ? { usage } : {}) });
        if (opts.llmMode === 'slow') {
          send(chunk({ role: 'assistant', content: '开始' }));
          for (let i = 0; i < 300 && !res.destroyed; i++) { send(chunk({ content: ` ${i}` })); await new Promise(r => setTimeout(r, 100)); }
        } else if (toolMsgs.length === 0) {
          const name = opts.llmMode === 'bash' || opts.llmMode === 'env' ? 'powershell' : opts.llmMode;
          const args = opts.llmMode === 'env' ? { command: 'Write-Output "ERN=[$env:ELECTRON_RUN_AS_NODE] CLI=[$env:LUNARIS_PI_CLI] TOK=[$env:LUNARIS_AGENT_TOKEN] KEY=[$env:LUNARIS_LOCAL_KEY]"' } : name === 'powershell' ? { command: 'echo from-ps' } : name === 'write' ? { path: 'out.txt', content: 'x' } : { path: 'hello.txt' };
          send(chunk({ role: 'assistant', content: '先看看。' }));
          send(chunk({ tool_calls: [{ index: 0, id: 'call_1', type: 'function', function: { name, arguments: JSON.stringify(args) } }] }));
          send(chunk({}, 'tool_calls', { prompt_tokens: 100, completion_tokens: 10, total_tokens: 110 }));
        } else {
          send(chunk({ content: '完成：' + textOf(toolMsgs.at(-1)).trim().slice(0, 30) }));
          send(chunk({}, 'stop', { prompt_tokens: 200, completion_tokens: 20, total_tokens: 220 }));
        }
        res.write('data: [DONE]\n\n'); res.end(); return;
      }
      res.writeHead(404).end();
    });
  });
  await new Promise<void>(r => srv.listen(0, '127.0.0.1', () => r()));
  const port = (srv.address() as { port: number }).port;
  return { url: `http://127.0.0.1:${port}`, seen, opts, close: () => new Promise<void>(r => { srv.closeAllConnections?.(); srv.close(() => r()); }) };
}

/** 收集一轮 SSE 事件的 sink。 */
function collector() {
  const events: Array<{ event: string; data: any }> = [];
  let buf = '', status = 0, ended = false;
  const sink: SseSink = {
    head: s => { status = s; },
    chunk: d => { buf += new TextDecoder().decode(d); let i: number; while ((i = buf.indexOf('\n\n')) >= 0) { const b = buf.slice(0, i); buf = buf.slice(i + 2); let ev = 'message', data = ''; for (const l of b.split('\n')) { if (l.startsWith('event:')) ev = l.slice(6).trim(); else if (l.startsWith('data:')) data += l.slice(5).trim(); } if (data) events.push({ event: ev, data: JSON.parse(data) }); } },
    end: () => { ended = true; },
  };
  return { sink, events, get status() { return status; }, get ended() { return ended; } };
}
const names = (evs: Array<{ event: string }>) => evs.map(e => e.event);
const alive = (pid: number) => { try { process.kill(pid, 0); return true; } catch { return false; } };

describe('高级编码（真实 Pi）', { skip: !have && '没有安装 Pi（windows/desktop/agent 里先 npm ci）' }, () => {
  let fake: Fake, work: string, data: string, engine: PiEngine;
  const mkEngine = () => {
    const deps: EngineDeps = {
      origin: () => fake.url, clientName: 'test', deviceId: () => 'dev-1', dataDir: () => data, runtime: () => runtime,
      fetch: (url, init) => fetch(url, init),
      authed: async (method, p, body) => { const r = await fetch(fake.url + '/api/v1' + p, { method, headers: { 'Content-Type': 'application/json', Authorization: 'Bearer login-token' }, body: body === undefined ? undefined : JSON.stringify(body) }); const t = await r.text(); let j: any; try { j = JSON.parse(t); } catch { j = null; } return { status: r.status, json: j }; },
      isRootAuthorized: d => path.resolve(d).toLowerCase().startsWith(path.resolve(work).toLowerCase()),
    };
    return new PiEngine(deps);
  };
  const fresh = async () => { if (engine) await engine.shutdown(); engine = mkEngine(); engine.rememberDir('c1', work); };
  before(async () => {
    fake = await fakeServer();
    work = fs.mkdtempSync(path.join(os.tmpdir(), 'lunaris-pi-work-'));
    data = fs.mkdtempSync(path.join(os.tmpdir(), 'lunaris-pi-data-'));
    fs.writeFileSync(path.join(work, 'hello.txt'), 'hello from the project file\n');
  });
  after(async () => { await engine?.shutdown(); await fake.close(); fs.rmSync(work, { recursive: true, force: true }); fs.rmSync(data, { recursive: true, force: true }); });

  it('一轮完整对话：读文件 → 流式事件 → 写回 engine-messages → 关流；真实令牌只到上游，Pi 拿的是本地密钥', async () => {
    await fresh();
    fake.opts.llmMode = 'read'; fake.opts.permission = 'auto';
    const c = collector();
    await engine.handleMessage('c1', { text: '看看 hello.txt', model: 'demo-model' }, c.sink, new AbortController().signal);
    const n = names(c.events);
    assert.equal(c.status, 200); assert.equal(c.ended, true);
    assert.equal(n[0], 'message.start'); assert.equal(c.events[0].data.engine, 'pi');
    assert.ok(n.includes('tool.call') && n.includes('tool.result') && n.includes('delta.text'), n.join(','));
    assert.equal(n.at(-1), 'message.end'); assert.equal(c.events.at(-1)!.data.status, 'done'); assert.equal(c.events.at(-1)!.data.title, '测试会话');
    const call = c.events.find(e => e.event === 'tool.call')!.data;
    assert.equal(call.name, 'read'); assert.equal(call.label, '读取文件');
    // 写回：先于关流；内容正确
    assert.equal(fake.seen.engineMessages.length, 1);
    const wb = fake.seen.engineMessages[0];
    assert.equal(wb.userText, '看看 hello.txt'); assert.equal(wb.model, 'demo-model'); assert.equal(wb.status, 'done');
    assert.match(wb.text, /先看看。\n\n完成：hello from the project file/);
    assert.equal(wb.steps.length, 1); assert.equal(wb.steps[0].name, 'read'); assert.ok(wb.inputTokens > 0);
    // 令牌：上游收到的是真实 lxa- 令牌，绝不是本地密钥
    assert.ok(fake.seen.completions.length >= 2);
    for (const x of fake.seen.completions) { assert.ok(fake.seen.issued.includes(x.auth.replace('Bearer ', '')), '上游收到的必须是服务器签发的代理令牌：' + x.auth); assert.ok(!x.auth.includes('lxl-')); assert.equal(x.model, 'demo-model'); }
    assert.equal(fake.seen.issues, 1);
    assert.ok(!JSON.stringify(c.events).includes('lxa-T'), '令牌不能出现在回给界面的事件里');
    assert.ok(!JSON.stringify(wb).includes('lxa-T'), '令牌不能出现在写回的内容里');
  });

  it('权限 ask：高风险工具先发 tool.confirm（id 就是 tool.call 的 id），允许后继续；拒绝后这一步报错、整轮不失败', async () => {
    await fresh();
    fake.opts.llmMode = 'bash'; fake.opts.permission = 'ask';
    for (const allow of [true, false]) {
      const c = collector();
      const p = engine.handleMessage('c1', { text: '运行一条命令', model: 'demo-model' }, c.sink, new AbortController().signal);
      const t0 = Date.now();
      while (!c.events.some(e => e.event === 'tool.confirm')) { if (Date.now() - t0 > 20000) throw new Error('没有等到 tool.confirm：' + JSON.stringify(c.events).slice(0, 600)); await new Promise(r => setTimeout(r, 50)); }
      const call = c.events.find(e => e.event === 'tool.call')!.data;
      const conf = c.events.find(e => e.event === 'tool.confirm')!.data;
      assert.equal(conf.id, call.id, 'tool.confirm 的 id 必须和 tool.call 一致，界面才能把确认框挂到那一步上');
      assert.equal(conf.name, 'powershell'); assert.match(conf.label, /高级编码/); assert.deepEqual(conf.args, { command: 'echo from-ps' });
      assert.equal(engine.answer('c1', conf.id, allow), true);
      await p;
      const res = c.events.find(e => e.event === 'tool.result')!.data;
      if (allow) { assert.equal(res.error, ''); assert.match(res.output, /from-ps/); } else assert.match(res.error, /用户拒绝/);
      assert.equal(c.events.at(-1)!.data.status, 'done');
    }
    assert.equal(engine.answer('c1', 'nope', true), false, '没有对应调用时返回 false，请求照常转发');
  });

  it('Pi 执行的命令环境干净：没有 ELECTRON_RUN_AS_NODE / 入口路径 / 代理令牌（只有本地转发的一次性密钥）', async () => {
    await fresh();
    fake.opts.llmMode = 'env'; fake.opts.permission = 'auto';
    const c = collector();
    await engine.handleMessage('c1', { text: '看环境', model: 'demo-model' }, c.sink, new AbortController().signal);
    const out = c.events.find(e => e.event === 'tool.result')!.data.output as string;
    assert.match(out, /ERN=\[\]/, 'ELECTRON_RUN_AS_NODE 会让命令里启动的 Electron 程序（如 VS Code）坏掉，必须被启动器删掉：' + out);
    assert.match(out, /CLI=\[\]/);
    assert.match(out, /TOK=\[\]/, '真实代理令牌不能出现在命令的环境里');
    assert.ok(!/lxa-/.test(out));
  });

  it('权限 plan：写入被拦截，文件没有被创建', async () => {
    await fresh();
    fake.opts.llmMode = 'write'; fake.opts.permission = 'plan';
    const c = collector();
    await engine.handleMessage('c1', { text: '写个文件', model: 'demo-model' }, c.sink, new AbortController().signal);
    assert.ok(!fs.existsSync(path.join(work, 'out.txt')));
    assert.deepEqual(fake.seen.completions.at(-1)!.tools.sort(), ['find', 'grep', 'ls', 'read']);
  });

  it('文件夹没有授权 / 找不到目录：明确报错，不启动 Pi、不签发令牌', async () => {
    const issuesBefore = fake.seen.issues;
    if (engine) await engine.shutdown();
    engine = mkEngine();
    const c1 = collector();
    await engine.handleMessage('c-nodir', { text: 'x' }, c1.sink, new AbortController().signal);
    assert.match(c1.events.find(e => e.event === 'error')!.data.message, /找不到这个会话对应的本机文件夹/);
    engine.rememberDir('c-nodir', os.tmpdir());
    const c2 = collector();
    await engine.handleMessage('c-nodir', { text: 'x' }, c2.sink, new AbortController().signal);
    assert.match(c2.events.find(e => e.event === 'error')!.data.message, /还没有授权/);
    assert.equal(fake.seen.issues, issuesBefore);
    assert.equal(c2.events.at(-1)!.event, 'message.end');
    assert.equal(c2.ended, true);
  });

  it('上游返回 401：本地转发刷新令牌后重试，对 Pi 透明', async () => {
    await fresh();
    fake.opts.llmMode = 'read'; fake.opts.permission = 'auto'; fake.opts.expire401Once = true;
    const issues = fake.seen.issues, refreshes = fake.seen.refreshes;
    const c = collector();
    await engine.handleMessage('c1', { text: '看看', model: 'demo-model' }, c.sink, new AbortController().signal);
    assert.equal(c.events.at(-1)!.data.status, 'done');
    assert.equal(fake.seen.refreshes, refreshes + 1, '用刷新令牌换了一次新令牌');
    assert.equal(fake.seen.issues, issues + 1);
    assert.equal(fake.seen.completions.at(-1)!.auth, 'Bearer ' + fake.seen.issued.at(-1), '重试用的是刷新后的新令牌');
    assert.notEqual(fake.seen.completions.at(-1)!.auth, 'Bearer ' + fake.seen.issued[issues], '不再用旧令牌');
  });

  it('用户中止：先发 abort，Pi 很快停下，状态是 stopped，进程树被清掉，仍然写回', async () => {
    await fresh();
    fake.opts.llmMode = 'slow';
    const before = fake.seen.engineMessages.length;
    const c = collector(), ac = new AbortController();
    const t0 = Date.now();
    const p = engine.handleMessage('c1', { text: '慢慢说', model: 'demo-model' }, c.sink, ac.signal);
    while (!c.events.some(e => e.event === 'delta.text')) { if (Date.now() - t0 > 20000) throw new Error('没有开始流式输出'); await new Promise(r => setTimeout(r, 50)); }
    const t1 = Date.now(); ac.abort();
    await p;
    assert.ok(Date.now() - t1 < 4500, `中止应该很快（实际 ${Date.now() - t1}ms）`);
    assert.equal(c.events.at(-1)!.data.status, 'stopped');
    assert.ok(!c.events.some(e => e.event === 'error'), '中止不是错误');
    assert.equal(fake.seen.engineMessages.length, before + 1);
    assert.equal(fake.seen.engineMessages.at(-1).status, 'stopped');
    assert.match(fake.seen.engineMessages.at(-1).text, /^开始/);
  });

  it('关闭会话 / 退出：结束 Pi 进程、撤销令牌、关闭本地转发', async () => {
    await fresh();
    fake.opts.llmMode = 'read';
    const c = collector();
    await engine.handleMessage('c1', { text: '看看', model: 'demo-model' }, c.sink, new AbortController().signal);
    const sess: any = (engine as any).sessions.get('c1').s;
    const pid: number = sess.proc.pid;
    assert.ok(alive(pid));
    const revoked = fake.seen.revoked.length;
    await engine.shutdown();
    assert.equal(alive(pid), false, 'Pi 进程应已结束');
    assert.ok(fake.seen.revoked.length > revoked && fake.seen.revoked.includes('c1'));
    await assert.rejects(fetch(`http://127.0.0.1:${(engine.gateway as any).port}/v1/models`), '本地转发应已关闭');
  });

  it('并发 runSubtask：同时运行 2 个本机 Pi 编码子线程并写回项目子线程、结束后自动撤销令牌', async () => {
    await fresh();
    fake.opts.llmMode = 'read';
    fake.opts.permission = 'auto';
    const wbBefore = fake.seen.engineMessages.length;
    const revBefore = fake.seen.revoked.length;
    const [r1, r2] = await Promise.all([
      engine.runSubtask({ task: '子任务 A：看看 hello.txt', cwd: work, permission: 'auto', model: 'demo-model', threadId: 'th-1', title: '子任务 A' }, new AbortController().signal),
      engine.runSubtask({ task: '子任务 B：看看 hello.txt', cwd: work, permission: 'turbo', model: 'demo-model', title: '子任务 B' }, new AbortController().signal),
    ]);
    assert.equal(r1.status, 'done');
    assert.equal(r2.status, 'done');
    assert.match(r1.text, /hello from the project file/);
    assert.match(r2.text, /hello from the project file/);
    assert.equal(fake.seen.engineMessages.length, wbBefore + 1, '带 threadId 的子线程自动写回 engine-messages，不带 threadId 的不写回');
    assert.equal(engine.dirOf('th-1'), path.resolve(work), '记住项目子线程的工作目录，方便用户继续追问');
    assert.ok(fake.seen.revoked.length >= revBefore + 2, '两个子线程的代理令牌都已撤销');
    assert.equal(engine.active, false, '两个子线程跑完后进程和令牌都已清理干净');
  });
});
