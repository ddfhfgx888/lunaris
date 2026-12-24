import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import zlib from 'node:zlib';
import { normalizeEntries, readZip, syncSkills } from './skills.ts';

function crc32(b: Buffer) { let c, crc = ~0; for (const x of b) { c = (crc ^ x) & 0xff; for (let k = 0; k < 8; k++) c = c & 1 ? (c >>> 1) ^ 0xedb88320 : c >>> 1; crc = (crc >>> 8) ^ c; } return ~crc >>> 0; }

function makeZip(files: Record<string, string>, deflate = true): Buffer {
  const locals: Buffer[] = [], central: Buffer[] = [];
  let off = 0;
  for (const [name, text] of Object.entries(files)) {
    const data = Buffer.from(text), comp = deflate ? zlib.deflateRawSync(data) : data, n = Buffer.from(name);
    const lh = Buffer.alloc(30); lh.writeUInt32LE(0x04034b50, 0); lh.writeUInt16LE(20, 4); lh.writeUInt16LE(deflate ? 8 : 0, 8);
    lh.writeUInt32LE(crc32(data), 14); lh.writeUInt32LE(comp.length, 18); lh.writeUInt32LE(data.length, 22); lh.writeUInt16LE(n.length, 26);
    const ch = Buffer.alloc(46); ch.writeUInt32LE(0x02014b50, 0); ch.writeUInt16LE(20, 4); ch.writeUInt16LE(20, 6); ch.writeUInt16LE(deflate ? 8 : 0, 10);
    ch.writeUInt32LE(crc32(data), 16); ch.writeUInt32LE(comp.length, 20); ch.writeUInt32LE(data.length, 24); ch.writeUInt16LE(n.length, 28); ch.writeUInt32LE(off, 42);
    locals.push(lh, n, comp); central.push(ch, n);
    off += 30 + n.length + comp.length;
  }
  const cd = Buffer.concat(central), end = Buffer.alloc(22);
  end.writeUInt32LE(0x06054b50, 0); end.writeUInt16LE(central.length / 2, 8); end.writeUInt16LE(central.length / 2, 10); end.writeUInt32LE(cd.length, 12); end.writeUInt32LE(off, 16);
  return Buffer.concat([...locals, cd, end]);
}

test('readZip：deflate 与存储都能读，单层目录会被去掉', () => {
  for (const d of [true, false]) {
    const e = normalizeEntries(readZip(makeZip({ 'pdf/SKILL.md': '# pdf', 'pdf/scripts/a.py': 'print(1)' }, d)));
    assert.deepEqual(e.map(x => x.name).sort(), ['SKILL.md', 'scripts/a.py']);
    assert.equal(e.find(x => x.name === 'SKILL.md')!.data.toString(), '# pdf');
  }
});

test('readZip：拒绝 .. 和绝对路径，没有 SKILL.md 也拒绝', () => {
  assert.throws(() => readZip(makeZip({ '../evil.txt': 'x' })), /不安全/);
  assert.throws(() => readZip(makeZip({ 'a/../../evil.txt': 'x' })), /不安全/);
  assert.throws(() => readZip(makeZip({ '/etc/x': 'x' })), /不安全/);
  assert.throws(() => readZip(makeZip({ 'C:/x': 'x' })), /不安全/);
  assert.throws(() => normalizeEntries(readZip(makeZip({ 'a.txt': 'x' }))), /SKILL\.md/);
});

test('syncSkills：新增、未变(304)、更新、停用后移除，坏包不影响其他', async () => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'lunaris-skills-')); // 独立父目录：越界检查（../x）不会被临时目录里别的东西干扰
  const dir = path.join(root, 'skills'); fs.mkdirSync(dir);
  let list = [
    { id: 's1', name: 'pdf', enabled: true, version: 1 },
    { id: 's2', name: 'off', enabled: false, version: 1 },
    { id: 's3', name: 'bad', enabled: true, version: 1 },
  ];
  let body1 = makeZip({ 'pdf/SKILL.md': 'v1' });
  const calls: string[] = [];
  const get = async (p: string, h: Record<string, string> = {}) => {
    calls.push(p);
    if (p === '/skills') return Response.json({ data: list });
    if (p === '/skills/s1/download') return h['If-None-Match'] === `"e${list[0].version}"` ? new Response(null, { status: 304 }) : new Response(new Uint8Array(body1), { headers: { ETag: `"e${list[0].version}"` } });
    if (p === '/skills/s3/download') return new Response(new Uint8Array(makeZip({ '../x': 'x' })));
    return new Response('nope', { status: 404 });
  };
  let r = await syncSkills({ get, dir });
  assert.equal(r.installed, 1); assert.equal(r.failed.length, 1);
  assert.equal(fs.readFileSync(path.join(dir, 'pdf', 'SKILL.md'), 'utf8'), 'v1');
  assert.ok(!calls.includes('/skills/s2/download'));
  assert.ok(!fs.existsSync(path.join(root, 'x')));

  r = await syncSkills({ get, dir });
  assert.equal(r.unchanged, 1); assert.equal(r.installed, 0);

  list[0].version = 2; body1 = makeZip({ 'pdf/SKILL.md': 'v2' });
  r = await syncSkills({ get, dir });
  assert.equal(r.updated, 1);
  assert.equal(fs.readFileSync(path.join(dir, 'pdf', 'SKILL.md'), 'utf8'), 'v2');

  list = list.filter(s => s.id !== 's1');
  r = await syncSkills({ get, dir });
  assert.equal(r.removed, 1);
  assert.ok(!fs.existsSync(path.join(dir, 'pdf')));
  fs.rmSync(dir, { recursive: true, force: true });
});
