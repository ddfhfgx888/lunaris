import test from 'node:test';
import assert from 'node:assert/strict';
import { createLoadGuard, sharedTokens } from '../src/lib/loadGuard.ts';

const later = <T>() => { let ok!: (v: T) => void, bad!: (e: Error) => void; const p = new Promise<T>((a, b) => { ok = a; bad = b; }); return { p, ok, bad }; };

test('设置读取失败或还没读完时不允许保存', async () => {
  const g = createLoadGuard();
  assert.equal(g.blocked(), false); // 不经过 /platform/settings 的页面不受影响
  const first = later<number>();
  const run = g.track(() => first.p);
  assert.equal(g.blocked(), true);
  first.ok(1); await run;
  assert.equal(g.blocked(), false);

  await assert.rejects(g.track(() => Promise.reject(new Error('x'))));
  assert.equal(g.blocked(), true);
  await g.track(async () => 1); // 重新打开页面，读取成功
  assert.equal(g.blocked(), false);
});

test('同一页两个表单：一个读取失败、另一个晚一点成功，仍不允许保存', async () => {
  const g = createLoadGuard();
  const a = later<number>(), b = later<number>();
  const ra = g.track(() => a.p), rb = g.track(() => b.p);
  a.bad(new Error('x')); await assert.rejects(ra);
  b.ok(1); await rb;
  assert.equal(g.blocked(), true);
});

test('保存后的重新读取期间仍可继续保存', async () => {
  const g = createLoadGuard();
  await g.track(async () => 1);
  const again = later<number>(); const r = g.track(() => again.p);
  assert.equal(g.blocked(), false);
  again.ok(1); await r;
});

test('多标签页：别的标签页换过令牌就直接用，不再拿旧令牌去刷新', () => {
  const claim = (t: string) => { const [uid, org] = t.split('/'); return { uid, org }; };
  const mine = { accessToken: 'u1/o1', refreshToken: 'r1' };
  assert.equal(sharedTokens(mine, { accessToken: 'u1/o1', refreshToken: 'r2' }, claim), 'adopt');
  assert.equal(sharedTokens(mine, { accessToken: 'u1/o2', refreshToken: 'r2' }, claim), 'reload');
  assert.equal(sharedTokens(mine, { accessToken: 'u2/o1', refreshToken: 'r2' }, claim), 'refresh'); // 换成了别的账号
  assert.equal(sharedTokens(mine, mine, claim), 'refresh');
  assert.equal(sharedTokens(mine, null, claim), 'refresh');
});
