import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { describe, it } from 'node:test';
import { fileURLToPath } from 'node:url';
import { LfFramer } from './frames.ts';
import { clipHeadTail, PiMapper, resultText } from './mapper.ts';
import { appendPrompt } from './engine.ts';
import { enrichedPath, settingsJson } from './session.ts';

const here = path.dirname(fileURLToPath(import.meta.url));

/** 真实 Pi 1.5.0 录下来的 stdout（fixtures/*.jsonl），喂给映射器，看产出的 Lunaris 事件。 */
function replay(name: string) {
  const framer = new LfFramer();
  const events: Array<{ event: string; data: any }> = [];
  const m = new PiMapper((event, data) => events.push({ event, data }));
  const raw = fs.readFileSync(path.join(here, 'fixtures', name + '.jsonl'));
  let ended = false;
  for (const line of framer.push(raw)) { if (m.handle(JSON.parse(line))) ended = true; }
  return { m, events, ended };
}
const names = (evs: Array<{ event: string }>) => evs.map(e => e.event);

describe('JSONL 帧解析', () => {
  it('只按 LF 切分：JSON 字符串里的 U+2028 / U+2029 不会断行，CRLF 去掉 CR', () => {
    const f = new LfFramer();
    const line = JSON.stringify({ text: 'a b c' });
    const out = f.push(Buffer.from(line + '\r\n{"x":1}\n'));
    assert.deepEqual(out, [line, '{"x":1}']);
    assert.equal(JSON.parse(out[0]).text, 'a b c');
  });
  it('多字节字符被 chunk 边界劈开也能还原；没有换行的半行留到下一块', () => {
    const f = new LfFramer();
    const b = Buffer.from('{"t":"你好，世界"}\n{"t":"后半');
    const cut = b.indexOf(Buffer.from('好')) + 1; // 劈在“好”的中间
    assert.deepEqual(f.push(b.subarray(0, cut)), []);
    const first = f.push(b.subarray(cut));
    assert.deepEqual(first, ['{"t":"你好，世界"}']);
    assert.deepEqual(f.push(Buffer.from('段"}\n')), ['{"t":"后半段"}']);
    assert.equal(f.rest(), '');
  });
});

describe('Pi 事件映射（真实录制）', () => {
  it('读文件：message.start 之后的正文、tool.call / tool.result、一轮到 agent_settled 才结束', () => {
    const { m, events, ended } = replay('read-auto');
    assert.equal(ended, true);
    assert.equal(m.done, true);
    const n = names(events);
    assert.ok(n.indexOf('tool.call') < n.indexOf('tool.result'));
    const call = events.find(e => e.event === 'tool.call')!.data;
    assert.equal(call.name, 'read'); assert.equal(call.label, '读取文件'); assert.deepEqual(call.args, { path: 'hello.txt' });
    const res = events.find(e => e.event === 'tool.result')!.data;
    assert.equal(res.id, call.id); assert.match(res.output, /hello from the project file/); assert.equal(res.error, '');
    assert.ok(typeof res.durationMs === 'number');
    assert.match(m.text, /我先看一下。\n\n完成。工具返回/, '工具调用前后两条助手消息之间用空行隔开');
    assert.equal(m.errMsg, ''); assert.equal(m.aborted, false);
    assert.ok(m.usage.in > 0 && m.usage.out > 0, '累计了用量');
    assert.equal(m.steps.length, 1); assert.equal(m.steps[0].name, 'read');
  });

  it('agent_end 不等于结束：只有 agent_settled 才算（真实 Pi 先发 agent_end 再发 agent_settled）', () => {
    const f = new LfFramer();
    const m = new PiMapper(() => {});
    const lines = f.push(fs.readFileSync(path.join(here, 'fixtures', 'read-auto.jsonl')));
    const endIdx = lines.findIndex(l => JSON.parse(l).type === 'agent_end');
    const settledIdx = lines.findIndex(l => JSON.parse(l).type === 'agent_settled');
    assert.ok(endIdx >= 0 && settledIdx > endIdx);
    for (let i = 0; i <= endIdx; i++) assert.equal(m.handle(JSON.parse(lines[i])), false, 'agent_end 之前和它本身都不该结束');
    assert.equal(m.sawAgentEnd, true); assert.equal(m.done, false);
    assert.equal(m.handle(JSON.parse(lines[settledIdx])), true);
  });

  it('edit：diff 用标准 unified diff（details.patch）', () => {
    const { events } = replay('edit-auto');
    const res = events.find(e => e.event === 'tool.result')!.data;
    assert.match(res.diff, /^--- hello\.txt\n\+\+\+ hello\.txt\n@@ /);
    assert.match(res.diff, /\+hello from the PROJECT FILE/);
    assert.equal(events.find(e => e.event === 'tool.call')!.data.label, '编辑文件');
  });

  it('powershell 确认通过：有命令输出、tool.progress 实时输出', () => {
    const { m, events } = replay('powershell-ask-yes');
    const res = events.find(e => e.event === 'tool.result')!.data;
    assert.match(res.output, /hello-from-powershell/); assert.equal(res.error, '');
    assert.ok(names(events).includes('tool.progress'));
    assert.equal(events.find(e => e.event === 'tool.call')!.data.label, '执行命令');
    assert.equal(m.errMsg, '');
  });

  it('用户拒绝：这一步标成错误（模型收到拦截原因后继续），整轮不算失败', () => {
    const { m, events } = replay('powershell-ask-no');
    const res = events.find(e => e.event === 'tool.result')!.data;
    assert.match(res.error, /用户拒绝了这次调用/);
    assert.equal(m.steps[0].error, res.error);
    assert.equal(m.errMsg, '', '被拒绝不是整轮错误');
  });

  it('中止：aborted=true，不把 “Request was aborted” 当成错误', () => {
    const { m, ended } = replay('abort-slow');
    assert.equal(ended, true);
    assert.equal(m.aborted, true);
    assert.equal(m.errMsg, '');
  });

  it('prompt 被拒绝（response success:false）直接结束并带错误；extension_error 记为错误', () => {
    const m = new PiMapper(() => {});
    assert.equal(m.handle({ type: 'response', command: 'prompt', success: false, error: 'No model selected' }), true);
    assert.equal(m.errMsg, 'No model selected');
    const m2 = new PiMapper(() => {});
    m2.handle({ type: 'extension_error', error: '扩展崩了' });
    assert.equal(m2.errMsg, '扩展崩了');
    const m3 = new PiMapper(() => {});
    m3.handle({ type: 'message_end', message: { role: 'assistant', stopReason: 'error', errorMessage: '401 Unauthorized' } });
    assert.equal(m3.errMsg, '401 Unauthorized');
  });

  it('长输出头尾截断；结果文本兼容字符串 / content 数组', () => {
    const s = 'a'.repeat(100) + 'b'.repeat(100);
    const c = clipHeadTail(s, 60);
    assert.ok(c.startsWith('a'.repeat(30)) && c.endsWith('b'.repeat(30)) && c.includes('中间省略 140 字'));
    assert.equal(resultText('x'), 'x');
    assert.equal(resultText({ content: [{ type: 'text', text: 'a' }, { type: 'text', text: 'b' }] }), 'ab');
    assert.equal(resultText(undefined), '');
  });
});

describe('macOS / Windows Pi 平台适配与 Turbo 模式', () => {
  it('settingsJson：Windows 切换到 powershell，macOS / Linux 保留原生 bash', () => {
    const win = JSON.parse(settingsJson('win32'));
    assert.deepEqual(win.defaultTools, ['-bash', '+powershell']);
    assert.equal(win.quietStartup, true);
    const mac = JSON.parse(settingsJson('darwin'));
    assert.equal(mac.defaultTools, undefined);
    assert.equal(mac.quietStartup, true);
    const linux = JSON.parse(settingsJson('linux'));
    assert.equal(linux.defaultTools, undefined);
  });

  it('enrichedPath：macOS 补齐 Homebrew 与用户常用工具目录且去重，Windows 保持原样', () => {
    assert.equal(enrichedPath('C:\\Windows\\System32', 'win32', 'C:\\Users\\a'), 'C:\\Windows\\System32');
    const p = enrichedPath('/usr/bin:/bin', 'darwin', '/Users/alice');
    const parts = p.split(':');
    assert.equal(parts[0], '/usr/bin');
    assert.ok(parts.includes('/opt/homebrew/bin'));
    assert.ok(parts.includes('/usr/local/bin'));
    assert.ok(parts.includes('/Users/alice/.local/bin'));
    assert.ok(parts.includes('/Users/alice/.bun/bin'));
    assert.ok(parts.includes('/Users/alice/.cargo/bin'));
    assert.equal(parts.length, new Set(parts).size, '不应有重复项');
  });

  it('appendPrompt：Turbo 模式写入明确指引', () => {
    const prompt = appendPrompt({ id: 'm1', name: 'Demo', reasoning: false }, '/tmp/demo', 'turbo');
    assert.match(prompt, /Turbo 模式/);
    assert.match(prompt, /高危/);
  });
});
