import { tr } from '../i18n.ts';
import fs from 'node:fs';
import path from 'node:path';
import { expandHome, isHighRiskPath, modeFor, resolvePath } from './policy.ts';
import { BUILTIN } from './tools.ts';
import { McpHost, type McpToolInfo } from './mcp.ts';
import { effectiveRemoteRoots, hideRoots, REMOTE_READ_TOOLS, SeenIds } from './remote.ts';
import { PolicyError, type ConfirmAnswer, type Confirmer, type ConfirmRequest, type LogEntry, type Outcome, type Policy, type ToolCall, type ToolSpec } from './types.ts';

const NEEDS_ROOT = new Set(['fs_list', 'fs_read', 'fs_write', 'fs_delete', 'shell']);
const KNOWN_SESSION_OPS = new Set(['fs_list', 'fs_read', 'fs_write', 'shell', 'open_url', 'pi_code']);

export type PiSubtaskPerm = 'ask' | 'auto' | 'turbo' | 'plan';

export interface PiSubtaskInput {
  task: string;
  cwd: string;
  permission: PiSubtaskPerm;
  model?: string;
  effort?: string;
  threadId?: string;
  title?: string;
  onConfirm?: (ask: { callId: string; name: string; label: string; args: unknown }) => Promise<boolean>;
}

export interface PiSubtaskOutput {
  status: 'done' | 'error' | 'stopped';
  error: string;
  text: string;
  steps: Array<{ name: string; summary: string; error?: string }>;
}

export type PiSubtaskExecutor = (input: PiSubtaskInput, signal: AbortSignal) => Promise<PiSubtaskOutput>;

export const PI_CODE_SPEC: ToolSpec = {
  name: 'pi_code',
  label: 'Pi 编码子线程',
  mutating: true,
  description: '在本机启动一个独立的 Pi 编码代理子线程（支持最多 4 个并行）完成独立编码、重构、排查或测试任务，返回改动摘要与执行结果。适合主对话拆解任务后并行委派给多个 Pi 子线程。',
  inputSchema: {
    type: 'object',
    properties: {
      task: { type: 'string', description: '交给 Pi 编码子线程的自包含完整任务说明' },
      dir: { type: 'string', description: '目标工作目录（支持 ~/...）。若任务涉及具体仓库或文件夹，请务必显式传入该目录路径；省略时才回退到第一个授权目录' },
      title: { type: 'string', description: '子任务简短标题（可选）' },
      permission: { type: 'string', enum: ['ask', 'auto', 'turbo', 'plan'], description: '权限档位（可选，默认跟随当前模式）' },
      model: { type: 'string', description: '可选模型 slug（省略时使用默认模型）' },
      effort: { type: 'string', description: '可选思考档位（none / low / medium / high / max）' },
      threadId: { type: 'string', description: '内部参数：关联的项目子线程 ID（由服务端传入）' },
    },
    required: ['task'],
  },
};

/** 本地 Agent：汇总内置工具与本地 MCP 工具，按权限（询问 / 自动 / Turbo / 禁止）执行服务端下发的调用，并支持所有模式下的权限自主申报（request_access）。 */
export class LocalAgent {
  private log: LogEntry[] = [];
  onLog: (e: LogEntry) => void = () => {};
  onPolicyChanged: () => void = () => {};
  /** 工具被调用但还没有授权任何文件夹时，请用户现场选一个（由主进程弹窗实现）。返回后再看 policy.roots 是否有了 */
  ensureRoot: () => Promise<void> = async () => {};
  /** 远程调用开始 / 结束时通知主进程（顶部横条、任务栏提示） */
  onRemoteChange: () => void = () => {};
  /** 可选本机 Pi 编码子线程执行器（当本机内置 Pi 运行时可用时由主进程注入） */
  piExecutor?: PiSubtaskExecutor;
  private seen = new SeenIds();
  private remoteActive = new Map<string, string>();
  /** 通过 request_access 在当前会话临时获批的目录与操作（不落盘；重启后清空） */
  private sessionRoots: string[] = [];
  private sessionOps = new Set<string>();

  constructor(public policy: Policy, public mcp: McpHost, private confirmer: Confirmer) {}

  get entries(): LogEntry[] { return [...this.log]; }

  /** 正在执行的远程调用的发起端名称（去重）；没有则为空数组 */
  get remoteClients(): string[] { return [...new Set(this.remoteActive.values())]; }

  private mcpSpec(t: McpToolInfo): ToolSpec {
    return { name: t.exposedName, description: `[${t.server}] ${t.description}`, inputSchema: t.inputSchema, mutating: true, label: `${t.server} · ${t.toolName}` };
  }

  /** 要向服务端声明的全部工具（被禁止的除外）。 */
  specs(): ToolSpec[] {
    if (!this.policy.enabled) return [];
    const list: ToolSpec[] = [];
    // 即使还没授权文件夹也声明全部工具：模型才知道这台电脑可以操作；真正调用时再请用户选文件夹
    for (const t of BUILTIN) list.push(t.spec);
    if (this.piExecutor) list.push(PI_CODE_SPEC);
    list.push(...this.mcp.tools.map(t => this.mcpSpec(t)));
    return list.filter(s => modeFor(this.policy, s) !== 'deny').slice(0, 64);
  }

  async execute(call: ToolCall, signal: AbortSignal): Promise<Outcome> {
    const remote = call.origin?.remote ? (call.origin.clientName || call.origin.client || tr('其他设备')) : undefined;
    if (remote) { this.remoteActive.set(call.id, remote); this.onRemoteChange(); }
    let outcome: Outcome;
    try { outcome = await this.executeCore(call, signal); }
    finally { if (remote) { this.remoteActive.delete(call.id); this.onRemoteChange(); } }
    const entry: LogEntry = {
      at: Date.now(), callId: call.id, tool: call.tool, summary: summarize(call.args),
      status: outcome.ok ? 'ok' : /^(用户拒绝|已禁止)/.test(outcome.text) ? 'denied' : 'error',
      output: outcome.text.length > 2000 ? outcome.text.slice(0, 2000) + '…' : outcome.text,
      ...(remote ? { remote } : {}),
    };
    this.log.push(entry);
    if (this.log.length > 500) this.log.shift();
    this.onLog(entry);
    return outcome;
  }

  /**
   * 远程调用（origin.remote=true）：只放行只读工具，只能访问用户勾选的远程目录；
   * 本机“总是允许”不继承（这里不看 allow，只看 deny），也不弹文件夹选择框。
   */
  private async executeRemote(call: ToolCall, signal: AbortSignal): Promise<Outcome> {
    if (!this.policy.enabled) return { ok: false, text: '已禁止：用户关闭了本地 Agent，操作未执行' };
    if (!this.policy.remote?.enabled) return { ok: false, text: '电脑端已关闭远程控制，操作未执行' };
    if (!this.seen.add(call.id)) return { ok: false, text: '已拒绝：重复的调用 id' };
    if (call.deadline && Date.now() > call.deadline) return { ok: false, text: '已超过截止时间，操作未执行' };
    if (!REMOTE_READ_TOOLS.has(call.tool)) return { ok: false, text: `已禁止：远程只允许只读工具（${[...REMOTE_READ_TOOLS].join('、')}），不允许 ${call.tool}` };
    const builtin = BUILTIN.find(t => t.spec.name === call.tool);
    if (!builtin) return { ok: false, text: `本机没有工具 ${call.tool}` };
    if (modeFor(this.policy, builtin.spec) === 'deny') return { ok: false, text: `已禁止：用户禁用了工具 ${call.tool}` };
    const roots = effectiveRemoteRoots(this.policy.remote, this.policy.roots);
    if (roots.length === 0) return { ok: false, text: '电脑端没有勾选允许远程访问的文件夹，操作未执行' };
    try {
      const out = await builtin.run(call.args, { ...this.policy, roots }, signal);
      return { ...out, text: hideRoots(out.text, roots) };
    } catch (e) {
      // 远程：错误里不带本机的完整路径（服务端和模型只该知道目录的显示名）
      if (e instanceof PolicyError) return { ok: false, text: '路径不在允许远程访问的文件夹内（或经链接指向了文件夹外）' };
      if (signal.aborted) return { ok: false, text: '已取消' };
      return { ok: false, text: `${call.tool} 执行失败：${e instanceof Error ? e.message : String(e)}` };
    }
  }

  /** 把用户批准的申报路径与操作写入会话授权（once）或永久配置（always）。 */
  private applyAccessGrant(args: Record<string, unknown>, permanent: boolean): { dirs: string[]; ops: string[] } {
    const norm = (s: string) => (process.platform === 'win32' ? s.toLowerCase() : s);
    const rawPaths = Array.isArray(args.paths) ? args.paths.filter((x): x is string => typeof x === 'string' && x.trim().length > 0) : [];
    const rawOps = Array.isArray(args.operations) ? args.operations.filter((x): x is string => typeof x === 'string' && x.trim().length > 0) : [];
    const grantedDirs: string[] = [];
    let policyDirty = false;
    for (const raw of rawPaths) {
      const full = path.resolve(expandHome(raw));
      let dir = full;
      try {
        if (fs.existsSync(full) && !fs.statSync(full).isDirectory()) dir = path.dirname(full);
        else if (!fs.existsSync(full) && path.extname(full)) dir = path.dirname(full);
      } catch {
        if (path.extname(full)) dir = path.dirname(full);
      }
      if (!this.sessionRoots.some(x => norm(x) === norm(dir))) this.sessionRoots.push(dir);
      if (permanent && !this.policy.roots.some(x => norm(x) === norm(dir))) {
        this.policy.roots.push(dir);
        policyDirty = true;
      }
      if (!grantedDirs.some(x => norm(x) === norm(dir))) grantedDirs.push(dir);
    }
    const grantedOps: string[] = [];
    for (const raw of rawOps) {
      const op = raw.trim();
      grantedOps.push(op);
      const clean = op.replace(/^local__/, '');
      if (KNOWN_SESSION_OPS.has(clean)) {
        this.sessionOps.add(clean);
        if (permanent && this.policy.modes[clean] !== 'allow') {
          this.policy.modes[clean] = 'allow';
          policyDirty = true;
        }
      }
    }
    if (policyDirty) this.onPolicyChanged();
    return { dirs: grantedDirs, ops: grantedOps };
  }

  private async executePiCode(call: ToolCall, signal: AbortSignal): Promise<Outcome> {
    if (!this.piExecutor) return { ok: false, text: '当前桌面端未启用本机 Pi 编码引擎' };
    if (modeFor(this.policy, PI_CODE_SPEC) === 'deny') return { ok: false, text: '已禁止：用户禁用了工具 pi_code' };
    const args = call.args ?? {};
    const task = typeof args.task === 'string' ? args.task.trim() : '';
    if (!task) return { ok: false, text: 'pi_code 缺少必填参数 task' };
    const callMode = (call.policy?.mode ?? 'ask') as PiSubtaskPerm;
    const reqPerm = typeof args.permission === 'string' && ['ask', 'auto', 'turbo', 'plan'].includes(args.permission)
      ? (args.permission as PiSubtaskPerm)
      : undefined;
    const rank: Record<PiSubtaskPerm, number> = { plan: 0, ask: 1, auto: 2, turbo: 3 };
    const basePerm: PiSubtaskPerm = callMode === 'turbo' || callMode === 'auto' || callMode === 'plan' ? callMode : (this.sessionOps.has('pi_code') || modeFor(this.policy, PI_CODE_SPEC) === 'allow' ? 'auto' : 'ask');
    // 允许降低权限（例如请求 plan 或 ask），禁止高于会话当前权限档位
    const perm: PiSubtaskPerm = reqPerm && rank[reqPerm] <= rank[basePerm] ? reqPerm : basePerm;
    const isTurbo = perm === 'turbo';
    const execOpts = { turbo: isTurbo, extraRoots: this.sessionRoots };
    const totalRoots = this.policy.roots.length + this.sessionRoots.length;
    if (!isTurbo && totalRoots === 0) await this.ensureRoot();
    const dirArg = typeof args.dir === 'string' && args.dir.trim() ? args.dir.trim() : undefined;
    const cwd = resolvePath(this.policy, dirArg, execOpts);
    const risk = isHighRiskPath(cwd);
    if (risk) return { ok: false, text: `工作目录属于高危路径（${risk}），拒绝启动 Pi 编码子线程` };

    const title = typeof args.title === 'string' ? args.title.trim() : undefined;
    const model = typeof args.model === 'string' ? args.model.trim() || undefined : undefined;
    const effort = typeof args.effort === 'string' ? args.effort.trim() || undefined : undefined;
    const threadId = typeof args.threadId === 'string' ? args.threadId.trim() || undefined : undefined;

    const onConfirm = async (ask: { callId: string; name: string; label: string; args: unknown }): Promise<boolean> => {
      const argObj = (ask.args && typeof ask.args === 'object' ? ask.args as Record<string, unknown> : null);
      const riskReason = typeof argObj?._riskReason === 'string' ? argObj._riskReason : undefined;
      const detail = typeof ask.args === 'string' ? ask.args : JSON.stringify(ask.args ?? {}, null, 2);
      const req: ConfirmRequest = {
        title: `${title ? `[${title}] ` : ''}${ask.label}`,
        detail,
        kind: 'command',
        alwaysAsk: !!riskReason,
        alwaysLabel: tr('以后的编码子线程不再逐步询问，按“自动执行”运行（高风险操作仍会问）'),
        ...(riskReason ? { riskReason } : {}),
      };
      const ans = await this.confirmer(call, PI_CODE_SPEC, req, signal);
      if (ans === 'always' && !req.alwaysAsk) {
        this.policy.modes[PI_CODE_SPEC.name] = 'allow';
        this.onPolicyChanged();
      }
      return ans !== 'deny';
    };

    const res = await this.piExecutor({ task, cwd, permission: perm, model, effort, threadId, title, onConfirm }, signal);
    if (res.status === 'error' && !res.text) {
      return { ok: false, text: res.error || 'Pi 编码子线程执行失败' };
    }
    const lines: string[] = [
      `[Pi 本机编码子线程 · ${res.status === 'done' ? '完成' : res.status === 'stopped' ? '已中止' : '部分完成/出错'}]`,
      `工作目录：${cwd}`,
    ];
    if (res.steps.length > 0) {
      lines.push(`执行步骤（共 ${res.steps.length} 步）：`);
      for (const st of res.steps.slice(0, 30)) {
        const mark = st.error ? `失败: ${st.error}` : (st.summary || 'ok');
        lines.push(`- ${st.name}: ${mark}`);
      }
      if (res.steps.length > 30) lines.push(`- …（其余 ${res.steps.length - 30} 步已省略）`);
    }
    if (res.error) lines.push(`错误提示：${res.error}`);
    if (res.text) lines.push('', res.text);
    const out = lines.join('\n');
    return { ok: res.status !== 'error', text: out.length > 48_000 ? out.slice(0, 48_000) + '\n…（已截断）' : out };
  }

  private async executeCore(call: ToolCall, signal: AbortSignal): Promise<Outcome> {
    if (call.origin?.remote) return this.executeRemote(call, signal);
    if (!this.policy.enabled) return { ok: false, text: '已禁止：用户关闭了本地 Agent' };
    if (call.tool === 'pi_code') {
      try { return await this.executePiCode(call, signal); }
      catch (e) {
        if (e instanceof PolicyError) return { ok: false, text: e.message };
        if (signal.aborted) return { ok: false, text: '已取消' };
        return { ok: false, text: `pi_code 执行失败：${e instanceof Error ? e.message : String(e)}` };
      }
    }
    const builtin = BUILTIN.find(t => t.spec.name === call.tool);
    const mcpTool = builtin ? undefined : this.mcp.tools.find(t => t.exposedName === call.tool);
    if (!builtin && !mcpTool) return { ok: false, text: `本机没有工具 ${call.tool}` };
    const spec = builtin?.spec ?? this.mcpSpec(mcpTool!);
    const mode = modeFor(this.policy, spec);
    if (mode === 'deny') return { ok: false, text: `已禁止：用户禁用了工具 ${spec.name}` };
    const callMode = call.policy?.mode;
    const isTurbo = callMode === 'turbo';
    const isPlan = callMode === 'plan';
    const forceConfirm = !!(call.policy?.forceConfirm || call.policy?.untrustedSeen);
    if (isPlan && spec.mutating && spec.name !== 'request_access') {
      return { ok: false, text: `当前为计划（只读）模式，已阻止写入/执行类工具 ${spec.name}` };
    }
    const execOpts = { turbo: isTurbo && !forceConfirm, extraRoots: this.sessionRoots };
    try {
      // 自主申报权限（所有模式均可用）：始终交由用户确认，同意后立即授予目录与操作权限
      if (builtin && spec.name === 'request_access') {
        const req = await builtin.describe(call.args, this.policy, execOpts);
        const answer: ConfirmAnswer = await this.confirmer(call, spec, req, signal);
        if (answer === 'deny') return { ok: false, text: '用户拒绝了权限申报' };
        const permanent = answer === 'always';
        const { dirs, ops } = this.applyAccessGrant(call.args, permanent);
        const scopeText = permanent ? '已永久加入授权列表' : '已在本次会话中生效';
        const parts = [`用户已批准权限申报（${scopeText}）。`];
        if (dirs.length > 0) parts.push(`已授权目录：${dirs.join('、')}`);
        if (ops.length > 0) parts.push(`已批准操作：${ops.join('、')}`);
        return { ok: true, text: parts.join('\n') };
      }
      const totalRoots = this.policy.roots.length + this.sessionRoots.length;
      if (!execOpts.turbo && builtin && NEEDS_ROOT.has(spec.name) && totalRoots === 0) await this.ensureRoot();
      const req: ConfirmRequest = builtin
        ? await builtin.describe(call.args, this.policy, execOpts)
        : { title: tr('调用 MCP 工具 {0} · {1}', mcpTool!.server, mcpTool!.toolName), detail: JSON.stringify(call.args, null, 2), kind: 'command' };
      const needsConfirm = req.alwaysAsk || (forceConfirm && spec.mutating)
        ? true
        : isTurbo || callMode === 'auto' || this.sessionOps.has(spec.name)
          ? false
          : mode === 'ask';
      if (needsConfirm) {
        const answer: ConfirmAnswer = await this.confirmer(call, spec, req, signal);
        if (answer === 'deny') return { ok: false, text: '用户拒绝了这次操作' };
        if (answer === 'always' && !req.alwaysAsk) {
          this.policy.modes[spec.name] = 'allow';
          this.onPolicyChanged();
        }
      }
      return builtin ? await builtin.run(call.args, this.policy, signal, execOpts) : await this.mcp.call(mcpTool!, call.args, signal);
    } catch (e) {
      if (e instanceof PolicyError) return { ok: false, text: e.message };
      if (signal.aborted) return { ok: false, text: '已取消' };
      return { ok: false, text: `${call.tool} 执行失败：${e instanceof Error ? e.message : String(e)}` };
    }
  }
}

const clip120 = (s: string) => (s.length > 120 ? s.slice(0, 120) + '…' : s);

function summarize(a: Record<string, unknown>): string {
  for (const k of ['command', 'path', 'url']) if (typeof a[k] === 'string') return clip120(a[k] as string);
  return clip120(JSON.stringify(a ?? {}));
}
