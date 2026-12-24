import { test } from 'node:test';
import assert from 'node:assert/strict';
import { deepLinkFromArgv, inviteFromDeepLink } from './deeplink.ts';

test('邀请链接：几种写法都能取到大写的邀请码', () => {
  assert.equal(inviteFromDeepLink('lunaris://invite/ab12cd34'), 'AB12CD34');
  assert.equal(inviteFromDeepLink('lunaris://invite/AB12CD34/'), 'AB12CD34');
  assert.equal(inviteFromDeepLink('lunaris://invite?code=welcome9'), 'WELCOME9');
  assert.equal(inviteFromDeepLink('lunaris://register?ref=Team-2026'), 'TEAM-2026');
});

test('邀请链接：格式不对、别的协议、别的动作都忽略', () => {
  for (const bad of ['lunaris://invite/', 'lunaris://invite/ab', 'lunaris://invite/a b c d', 'lunaris://invite/../../x', 'https://x.test/invite/ABCD1234', 'lunaris://open?file=C:/x', 'lunaris://oauth/callback?code=ABCD1234', 'not a url', '']) {
    assert.equal(inviteFromDeepLink(bad), null, bad);
  }
});

test('命令行参数里找协议链接', () => {
  assert.equal(deepLinkFromArgv(['Lunaris.exe', '--flag', 'lunaris://invite/ABCD1234']), 'lunaris://invite/ABCD1234');
  assert.equal(deepLinkFromArgv(['Lunaris.exe', '--flag']), null);
});
