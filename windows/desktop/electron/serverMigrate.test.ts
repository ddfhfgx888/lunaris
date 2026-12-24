import test from 'node:test';
import assert from 'node:assert/strict';
import { migrateServer } from './serverMigrate.ts';

const NEW = 'https://chat.example.com';

test('打包版：存着旧的本机测试地址 → 改成线上默认，只迁移一次', () => {
  const s: { serverUrl: string; serverMigrated?: boolean } = { serverUrl: 'http://127.0.0.1:8080/' };
  assert.equal(migrateServer(s, true, NEW), true);
  assert.equal(s.serverUrl, NEW);
  s.serverUrl = 'http://127.0.0.1:8080'; // 用户之后又自己改回本机：不再动
  assert.equal(migrateServer(s, true, NEW), false);
  assert.equal(s.serverUrl, 'http://127.0.0.1:8080');
});

test('用户自己设的其它地址不动，但标记已迁移', () => {
  const s: { serverUrl: string; serverMigrated?: boolean } = { serverUrl: 'https://old.example.com' };
  assert.equal(migrateServer(s, true, NEW), true);
  assert.equal(s.serverUrl, 'https://old.example.com');
  assert.equal(s.serverMigrated, true);
});

test('开发运行（未打包）不迁移', () => {
  const s: { serverUrl: string; serverMigrated?: boolean } = { serverUrl: 'http://127.0.0.1:8080' };
  assert.equal(migrateServer(s, false, NEW), false);
  assert.equal(s.serverUrl, 'http://127.0.0.1:8080');
  assert.equal(s.serverMigrated, undefined);
});
