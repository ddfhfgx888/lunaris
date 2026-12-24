import assert from 'node:assert/strict';
import { test } from 'node:test';
import { allClean, applyRedaction, redactInput, shareState, untouched, type Overrides } from '../src/lib/shareRedact.ts';

const a = { id: 'a', text: '电话 13812345678' }, b = { id: 'b', text: '密码 hunter22' };
const done = applyRedaction([a, b], {}, [a], [{ id: 'a', text: '电话 [手机号已脱敏]' }]);

test('脱敏后再选中的消息仍是原文，不能算已脱敏', () => {
  assert.equal(allClean([a], done), true);
  assert.equal(allClean([a, b], done), false);
  assert.deepEqual(untouched([a, b], done), [b]);
});

test('手动改一条不会让其他条目变成已脱敏', () => {
  const o: Overrides = { a: { text: '改过' } };
  assert.equal(shareState(a, o), 'edited');
  assert.equal(allClean([a, b], o), false);
  assert.equal(allClean([a], o), false);
  assert.equal(shareState(a, { a: { text: a.text } }), 'raw');
});

test('脱敏后又改回敏感内容，不再标为已脱敏', () => {
  const o = { ...done, a: { ...done.a, text: a.text } };
  assert.equal(shareState(a, o), 'edited');
  assert.equal(allClean([a], o), false);
});

test('重新脱敏送出的是当前文字，且只送需要处理的', () => {
  assert.deepEqual(redactInput([a, b], done), [b]);
  assert.deepEqual(redactInput([a], { a: { text: '改过' } }), [{ id: 'a', text: '改过' }]);
  assert.deepEqual(redactInput([a], done), [{ id: 'a', text: '电话 [手机号已脱敏]' }]);
});

test('等待期间用户又改过的内容不被覆盖', () => {
  const edited: Overrides = { a: { text: '等待时改的' } };
  assert.deepEqual(applyRedaction([a, b], edited, [a], [{ id: 'a', text: '结果' }]), edited);
});
