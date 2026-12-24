// 发送消息时本地临时消息与服务端结果的合并。只有纯函数，供 ChatView 使用（测试见 packages/ui/test/chatSync.test.ts）。
import type { FileRef, Msg } from './tree';

let seq = 0;
/** 每次发送用新的临时 ID：上一次失败留下的临时消息不会和这一次互相指向 */
export function tempIds(): { user: string; assistant: string } {
  const k = `${Date.now().toString(36)}-${++seq}`;
  return { user: `tmp-u-${k}`, assistant: `tmp-a-${k}` };
}
export const isTemp = (id: string) => id.startsWith('tmp-');

/** 把这一次发送的临时消息接到列表后面；以前遗留的临时消息一并清掉 */
export function addPending(msgs: Msg[], ids: { user: string; assistant: string }, p: { text: string; files: FileRef[]; parentId: string | null; regenerate: boolean }): Msg[] {
  const kept = msgs.filter(m => !isTemp(m.id));
  const parentId = p.parentId && isTemp(p.parentId) ? null : p.parentId;
  const assistant: Msg = { id: ids.assistant, parentId: p.regenerate ? parentId : ids.user, role: 'assistant', content: { text: '', steps: [], citations: [] }, status: 'streaming' };
  if (p.regenerate) return [...kept, assistant];
  return [...kept, { id: ids.user, parentId, role: 'user', content: { text: p.text, files: p.files }, status: 'done' }, assistant];
}

/** 发送没有成功（服务端没收到或拒绝了）：去掉临时消息 */
export const dropTemp = (msgs: Msg[]) => msgs.filter(m => !isTemp(m.id));

/** 服务端是否已经有发送之前没有的消息 */
export const hasNew = (server: Msg[], before: ReadonlySet<string>) => server.some(m => !before.has(m.id));

/** 服务端是否已把这一次的结果保存完（有新消息，且没有仍在生成的） */
export const isSettled = (server: Msg[], before: ReadonlySet<string>) => hasNew(server, before) && !server.some(m => m.status === 'streaming');

/** 不再有数据进来时，把仍显示为“生成中”的消息改成结束状态：用户点了停止是 stopped，连接断开是 error */
export function endStreaming(msgs: Msg[], stopped: boolean, error: string): Msg[] {
  return msgs.map(m => (m.status !== 'streaming' ? m : {
    ...m, status: stopped ? 'stopped' : 'error',
    content: { ...m.content, ...(stopped ? {} : { error }), steps: m.content.steps?.map(s => (s.running || s.confirming ? { ...s, running: false, confirming: false } : s)) },
  }));
}

/** 用服务端的列表替换本地列表。服务端还没保存完的那条（仍是 streaming）保留本地已经收到的内容。 */
export function mergeServer(local: Msg[], server: Msg[]): Msg[] {
  const mine = new Map(local.map(m => [m.id, m]));
  return server.map(m => {
    const l = m.status === 'streaming' ? mine.get(m.id) : undefined;
    return l && l.content.text.length >= m.content.text.length ? { ...m, content: l.content } : m;
  });
}
