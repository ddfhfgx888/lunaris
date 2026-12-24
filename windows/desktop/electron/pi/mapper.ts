import { tr } from '../i18n.ts';
/**
 * 把 Pi RPC 的事件映射成 Lunaris 的 Code 会话 SSE 事件（与后端 server/internal/httpapi/pi_engine.go 的 piMapper 同名同形）。
 * 以真实 Pi 1.5.0 的输出为准（见 fixtures/*.jsonl），与后端文档不同的地方：
 *  - 一轮的真正结束是 agent_settled（带 aborted），agent_end 之后还可能有重试 / 压缩 / 追加消息；
 *  - 中止时 message_end 的 stopReason 是 "aborted"（errorMessage 是 "Request was aborted"），不算错误；
 *  - edit 的结果里 details.patch 是标准 unified diff，details.diff 是简化的行号格式。
 */

export type Emit = (event: string, data: unknown) => void;

export interface Step { id: string; name: string; args: unknown; summary: string; error?: string; output?: string }
export interface Usage { in: number; out: number; cached: number; cacheWrite: number }

const TOOL_LABELS: Record<string, string> = {
  bash: '执行命令', powershell: '执行命令', read: '读取文件', edit: '编辑文件', write: '写入文件', grep: '搜索内容', find: '查找文件', ls: '列出目录',
};
export const toolLabel = (name: string) => tr(TOOL_LABELS[name] ?? name);

export const TOOL_PROGRESS_MAX = 4000;
export const TOOL_OUTPUT_MAX = 30000;
export const HISTORY_OUTPUT_MAX = 4000;

const str = (m: Record<string, unknown> | undefined, k: string): string => (m && typeof m[k] === 'string' ? (m[k] as string) : '');
const rec = (v: unknown): Record<string, unknown> | undefined => (v && typeof v === 'object' && !Array.isArray(v) ? (v as Record<string, unknown>) : undefined);
const firstLine = (s: string) => (s.trim().split(/\r?\n/, 1)[0] ?? '').trim();
const trunc = (s: string, n: number) => ([...s].length <= n ? s : [...s].slice(0, n).join('') + '…');

/** 头尾各留一半，中间标注被截掉多少字。 */
export function clipHeadTail(s: string, max: number): string {
  if (s.length <= max) return s;
  const half = Math.floor(max / 2);
  return s.slice(0, half) + `\n…（中间省略 ${s.length - max} 字）…\n` + s.slice(s.length - half);
}

/** 工具结果里的文本：字符串，或 {content:[{type:"text",text}]}。 */
export function resultText(v: unknown): string {
  if (typeof v === 'string') return v;
  if (v == null) return '';
  const r = rec(v);
  if (r) {
    if (Array.isArray(r.content)) return r.content.map(p => str(rec(p), 'text')).join('');
    if (typeof r.text === 'string') return r.text;
  }
  try { return JSON.stringify(v); } catch { return String(v); }
}

export class PiMapper {
  text = '';
  reasoning = '';
  steps: Step[] = [];
  usage: Usage = { in: 0, out: 0, cached: 0, cacheWrite: 0 };
  errMsg = '';
  /** 一轮已经结束（agent_settled，或 prompt 被拒绝） */
  done = false;
  /** 用户中止（agent_settled.aborted 或助手消息 stopReason=aborted） */
  aborted = false;
  /** 看到过 agent_end（但可能还有重试 / 压缩要做，必须等 agent_settled） */
  sawAgentEnd = false;

  private stepIdx = new Map<string, number>();
  private newMsg = false;

  constructor(private emit: Emit) {}

  /** 处理一条 Pi 事件；返回 true 表示这一轮结束。 */
  handle(ev: Record<string, unknown>): boolean {
    switch (str(ev, 'type')) {
      case 'message_start': {
        const msg = rec(ev.message);
        if (msg && str(msg, 'role') === 'assistant') this.newMsg = true;
        break;
      }
      case 'message_update': {
        const a = rec(ev.assistantMessageEvent);
        if (!a) break;
        const delta = str(a, 'delta');
        if (str(a, 'type') === 'text_delta' && delta) {
          if (this.newMsg && this.text.length > 0) { // 工具调用之后的新一条助手消息：用空行隔开
            this.text += '\n\n';
            this.emit('delta.text', { text: '\n\n' });
          }
          this.newMsg = false;
          this.text += delta;
          this.emit('delta.text', { text: delta });
        } else if (str(a, 'type') === 'thinking_delta' && delta) {
          this.reasoning += delta;
          this.emit('delta.reasoning', { text: delta });
        }
        break;
      }
      case 'message_end': {
        const msg = rec(ev.message);
        if (!msg || str(msg, 'role') !== 'assistant') break;
        const u = rec(msg.usage);
        if (u) {
          const n = (k: string) => (typeof u[k] === 'number' ? (u[k] as number) : 0);
          this.usage.in += n('input') + n('cacheRead') + n('cacheWrite');
          this.usage.out += n('output');
          this.usage.cached += n('cacheRead');
          this.usage.cacheWrite += n('cacheWrite');
        }
        const stop = str(msg, 'stopReason');
        if (stop === 'aborted') this.aborted = true;
        else if (stop === 'error' && str(msg, 'errorMessage')) this.errMsg = str(msg, 'errorMessage');
        break;
      }
      case 'tool_execution_start': {
        const id = str(ev, 'toolCallId'), name = str(ev, 'toolName');
        const args = ev.args ?? {};
        this.stepIdx.set(id, this.steps.length);
        this.steps.push({ id, name, args, summary: '' });
        this.emit('tool.call', { id, name, label: toolLabel(name), args });
        break;
      }
      case 'tool_execution_update': {
        const t = resultText(ev.partialResult);
        if (t) this.emit('tool.progress', { id: str(ev, 'toolCallId'), text: clipHeadTail(t, TOOL_PROGRESS_MAX) });
        break;
      }
      case 'tool_execution_end': {
        const id = str(ev, 'toolCallId');
        const out = resultText(ev.result);
        const isErr = ev.isError === true;
        const i = this.stepIdx.get(id);
        const st: Step = i !== undefined ? this.steps[i] : { id, name: str(ev, 'toolName'), args: {}, summary: '' };
        st.summary = trunc(firstLine(out), 80);
        if (isErr) st.error = trunc(firstLine(out), 200) || '工具执行失败';
        st.output = clipHeadTail(out, HISTORY_OUTPUT_MAX);
        const res: Record<string, unknown> = { id, summary: st.summary, error: st.error ?? '', output: clipHeadTail(out, TOOL_OUTPUT_MAX) };
        const details = rec(rec(ev.result)?.details);
        const diff = str(details, 'patch') || str(details, 'diff'); // 优先标准 unified diff
        if (diff) res.diff = clipHeadTail(diff, TOOL_OUTPUT_MAX);
        if (typeof ev.durationMs === 'number') res.durationMs = Math.round(ev.durationMs);
        if (i === undefined) this.steps.push(st); else this.steps[i] = st;
        this.emit('tool.result', res);
        break;
      }
      case 'compaction_start': this.emit('status', { kind: 'compacting' }); break;
      case 'compaction_end': this.emit('status', { kind: 'compacting', done: true }); break;
      case 'auto_retry_start': this.emit('status', { kind: 'retrying', attempt: ev.attempt }); break;
      case 'auto_retry_end': this.emit('status', { kind: 'retrying', done: true }); break;
      case 'extension_error':
        this.errMsg = trunc(str(ev, 'error') || str(ev, 'message') || '编码代理扩展出错', 300);
        break;
      case 'response':
        // 只有 prompt 被拒绝才算整轮失败；别的命令（abort 等）的失败不影响这一轮
        if (ev.success === false && str(ev, 'command') === 'prompt') {
          this.errMsg = trunc(str(ev, 'error') || '编码代理拒绝了请求', 300);
          this.done = true;
          return true;
        }
        break;
      case 'agent_end': this.sawAgentEnd = true; break;
      case 'agent_settled':
        if (ev.aborted === true) this.aborted = true;
        this.done = true;
        return true;
    }
    return false;
  }
}
