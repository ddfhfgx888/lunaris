import { test } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { OpenCodeEngine } from './engine.ts';

const bin = process.env.TEST_LUNARIS_BIN;
test('desktop → lunaris serve → OpenCode → gateway → SSE → persisted turn', { skip: !bin, timeout: 60000 }, async () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'lx-desktop-'));
  const env = { ...process.env };
  for (const k of ['HOME', 'USERPROFILE', 'XDG_DATA_HOME', 'XDG_CONFIG_HOME', 'XDG_CACHE_HOME', 'XDG_STATE_HOME']) process.env[k] = dir;
  delete process.env.LUNARIS_AGENT_TOKEN;
  let saved: any;
  const engine = new OpenCodeEngine({
    binaryPath: () => bin!, dataDir: () => dir, origin: () => 'https://mock.invalid',
    deviceId: () => 'test', clientName: 'test', isRootAuthorized: p => p === dir,
    async authed(method, route, body) {
      if (route === '/chats/test') return { status: 200, json: { code: { engine: 'opencode', environment: 'local', permission: 'ask' } } };
      if (route === '/agent/tokens') return { status: 201, json: { token: 'mock-access' } };
      if (route.endsWith('/engine-messages')) { saved = body; return { status: 201, json: { title: 'saved' } }; }
      return { status: 404, json: {} };
    },
    async fetch(url, opts) {
      assert.equal(url, 'https://mock.invalid/v1/chat/completions');
      assert.equal(new Headers(opts?.headers).get('authorization'), 'Bearer mock-access');
      const data = { id: 'test', model: 'mock', object: 'chat.completion.chunk', choices: [{ index: 0, delta: { role: 'assistant', content: '你好' }, finish_reason: 'stop' }] };
      return new Response('data: ' + JSON.stringify(data) + '\n\ndata: [DONE]\n\n', { headers: { 'Content-Type': 'text/event-stream' } });
    },
  });
  try {
    engine.rememberDir('test', dir);
    let events = '';
    await engine.handleMessage('test', { text: 'hello', model: 'mock' }, {
      head() {}, chunk(data) { events += Buffer.from(data).toString(); }, end() {},
    }, AbortSignal.timeout(45000));
    assert.match(events, /"assistantMessageId":"loc-a-/);
    assert.match(events, /event: delta.text\ndata: {"text":"你好"}/);
    assert.match(events, /"title":"saved"/);
    assert.equal(saved.text, '你好');
  } finally {
    await engine.shutdown({ revoke: false });
    process.env = env;
    fs.rmSync(dir, { recursive: true, force: true, maxRetries: 10 });
  }
});
