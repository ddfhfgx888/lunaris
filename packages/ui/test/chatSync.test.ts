import assert from 'node:assert/strict';
import { describe, it } from 'node:test';
import { addPending, dropTemp, endStreaming, hasNew, isSettled, isTemp, mergeServer, tempIds } from '../src/lib/chatSync.ts';
import { deepestLeaf, pathTo, type Msg } from '../src/lib/tree.ts';

const msg = (id: string, parentId: string | null, role: Msg['role'], text = id, status = 'done'): Msg => ({ id, parentId, role, content: { text }, status });
const saved = [msg('u1', null, 'user'), msg('a1', 'u1', 'assistant')];
const ids = (l: Msg[]) => l.map(m => m.id);

describe('消息树', () => {
  it('父子关系成环时能结束，不会让界面卡死或崩溃', () => {
    const loop = [msg('a', 'b', 'user'), msg('b', 'a', 'assistant')];
    assert.deepEqual(ids(pathTo(loop, 'b')), ['a', 'b']);
    assert.ok(['a', 'b'].includes(deepestLeaf(loop, loop[0])));
    const self = [msg('x', 'x', 'user')];
    assert.deepEqual(ids(pathTo(self, 'x')), ['x']);
    assert.equal(deepestLeaf(self, self[0]), 'x');
  });
  it('父消息不存在时显示能找到的部分', () => {
    assert.deepEqual(ids(pathTo([msg('b', 'missing', 'assistant')], 'b')), ['b']);
    assert.deepEqual(pathTo(saved, 'missing'), []);
  });
});

describe('发送消息', () => {
  const send = (list: Msg[], leaf: string | null, text: string) => {
    const t = tempIds();
    return { t, list: addPending(list, t, { text, files: [], parentId: leaf, regenerate: false }), leaf: t.assistant };
  };

  it('发送失败 → 恢复 → 再发一条：列表正常，没有环，也没有残留', () => {
    const first = send(saved, 'a1', '第一次');
    // 失败后连重新拉取都失败：临时消息可能还在，叶子也还指着它
    const second = send(first.list, first.leaf, '第二次');
    const path = pathTo(second.list, second.leaf);
    assert.equal(new Set(ids(path)).size, path.length);
    assert.equal(path.at(-2)!.content.text, '第二次');
    assert.equal(second.list.filter(m => isTemp(m.id)).length, 2);
    // 正常处理：先去掉临时消息、叶子回到原处，再发就接在原来的回复后面
    const clean = send(dropTemp(first.list), 'a1', '第二次');
    assert.deepEqual(pathTo(clean.list, clean.leaf).map(m => m.content.text), ['u1', 'a1', '第二次', '']);
  });

  it('连续两次发送的临时 ID 不同', () => {
    const a = tempIds(), b = tempIds();
    assert.equal(new Set([a.user, a.assistant, b.user, b.assistant]).size, 4);
  });

  it('重新生成只加一条助手消息', () => {
    const t = tempIds();
    const l = addPending(saved, t, { text: '', files: [], parentId: 'u1', regenerate: true });
    assert.deepEqual(ids(pathTo(l, t.assistant)), ['u1', t.assistant]);
  });
});

describe('停止与断线', () => {
  const before = new Set(ids(saved));
  const running = [...saved, msg('u2', 'a1', 'user'), msg('a2', 'u2', 'assistant', '', 'streaming')];

  it('服务端还没保存完时，继续等；保存完才算结束', () => {
    assert.equal(hasNew(saved, before), false);
    assert.equal(isSettled(saved, before), false);
    assert.equal(isSettled(running, before), false);
    assert.equal(isSettled(running.map(m => ({ ...m, status: 'done' })), before), true);
  });

  it('点停止：立刻显示已停止，并保留已经收到的内容', () => {
    const local = [...saved, msg('u2', 'a1', 'user'), { ...msg('a2', 'u2', 'assistant', '写到一半', 'streaming'), content: { text: '写到一半', steps: [{ id: 's', name: 'shell', summary: '', running: true }] } }];
    const shown = endStreaming(mergeServer(local, running), true, '断线');
    const last = shown.at(-1)!;
    assert.equal(last.status, 'stopped');
    assert.equal(last.content.text, '写到一半');
    assert.equal(last.content.steps![0].running, false);
    assert.equal(last.content.error, undefined);
  });

  it('连接断开：显示失败原因，不再一直“思考中”', () => {
    const shown = endStreaming(running, false, '断线');
    assert.equal(shown.at(-1)!.status, 'error');
    assert.equal(shown.at(-1)!.content.error, '断线');
    assert.ok(!shown.some(m => m.status === 'streaming'));
  });
});
