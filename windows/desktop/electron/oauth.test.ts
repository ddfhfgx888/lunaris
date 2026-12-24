import { test } from 'node:test';
import assert from 'node:assert/strict';
import crypto from 'node:crypto';
import { nativeGoogleLogin } from './oauth.ts';

const b64url = (b: Buffer) => b.toString('base64').replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');

test('回环回调：成功时带回登录码，verifier 与 client_challenge 对得上', async () => {
  let seen = null as URL | null;
  const r = await nativeGoogleLogin({
    origin: 'https://example.test',
    openExternal: async (url) => {
      const u = new URL(url); seen = u;
      const back = u.searchParams.get('return')!;
      const res = await fetch(back + '?code=ONE-TIME');
      assert.equal(res.status, 200);
    },
  });
  assert.equal(r.code, 'ONE-TIME');
  assert.ok(seen); const sv = seen as URL;
  assert.equal(sv.pathname, '/api/v1/auth/oauth/google/start');
  assert.match(sv.searchParams.get('return')!, /^http:\/\/127\.0\.0\.1:\d+\/callback$/);
  assert.equal(sv.searchParams.get('client_challenge'), b64url(crypto.createHash('sha256').update(r.verifier!).digest()));
});

test('回环回调：授权失败带回错误码，没有 verifier', async () => {
  const r = await nativeGoogleLogin({
    origin: 'https://example.test',
    openExternal: async (url) => { await fetch(new URL(url).searchParams.get('return')! + '?error=auth.oauth_cancelled'); },
  });
  assert.equal(r.error, 'auth.oauth_cancelled');
  assert.equal(r.code, undefined);
  assert.equal(r.verifier, undefined);
});

test('回环回调：其他路径 404，不会提前结束；超时给出错误', async () => {
  const r = await nativeGoogleLogin({
    origin: 'https://example.test', timeoutMs: 600,
    openExternal: async (url) => { const base = new URL(new URL(url).searchParams.get('return')!); const res = await fetch(base.origin + '/other?code=X'); assert.equal(res.status, 404); },
  });
  assert.equal(r.error, 'auth.oauth_state_invalid');
});

