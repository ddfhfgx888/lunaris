import { tr } from '../i18n.ts';
import { spawn, type ChildProcess } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { LfFramer } from './frames.ts';
import { PiMapper, toolLabel, type Emit } from './mapper.ts';
import type { ConfirmAsk, ModelInfo, Permission, PiRuntime, TurnResult } from './types.ts';

/** Pi 的 CLI 参数（以真实 Pi 1.5.0 核实过；与后端文档不同的地方见 docs 与提交说明）。 */
export function piArgs(o: { runtime: PiRuntime; sessionDir: string; model: string; guard: string; appendPrompt: string; permission: Permission; thinking?: string }): string[] {
  return [
    o.runtime.launcher,
    '--mode', 'rpc', '--session-dir', o.sessionDir, '--continue', '--offline',
    '-nc',                                  // 不自动发现 AGENTS.md / CLAUDE.md（上下文由我们注入）
    '-ne', '-e', o.guard,                   // 只加载我们自带的权限扩展
    '--no-mcp', '-ns', '-np', '--no-themes',
    '--no-approve',                         // 不信任项目目录里的 .pi 配置 / 扩展（否则用户仓库里的文件能在 Pi 进程里执行代码）
    '--provider', 'lunaris', '--model', o.model,
    '--append-system-prompt', o.appendPrompt,
    ...(o.permission === 'plan' ? ['--tools', 'read,grep,find,ls'] : []),
    ...(o.thinking ? ['--thinking', o.thinking] : []),
  ];
}

/** models.json：一个 lunaris 提供商，指向本地转发；apiKey 必须写成 $NAME（裸名字会被当成字面量，已用真实 Pi 验证）。 */
export function modelsJson(baseUrl: string, m: ModelInfo): string {
  return JSON.stringify({
    providers: { lunaris: {
      baseUrl, api: 'openai-completions', apiKey: '$LUNARIS_LOCAL_KEY',
      models: [{ id: m.id, name: m.name || m.id, reasoning: m.reasoning, input: ['text'], ...(m.contextWindow ? { contextWindow: m.contextWindow } : {}), ...(m.maxTokens ? { maxTokens: m.maxTokens } : {}) }],
    } },
  }, null, 2);
}

/**
 * settings.json：
 * - Windows 用 powershell 代替 bash（bash 依赖 Git Bash，没装的用户会失败；实测 powershell 也快得多）。
 * - macOS / Linux 保留原生 bash（macOS 默认没有 PowerShell，强制切换会导致命令工具全部失败）。
 */
export function settingsJson(platform: NodeJS.Platform = process.platform): string {
  if (platform === 'win32') {
    return JSON.stringify({ defaultTools: ['-bash', '+powershell'], quietStartup: true }, null, 2);
  }
  return JSON.stringify({ quietStartup: true }, null, 2);
}

/**
 * 补齐 macOS / Linux 从图形界面（Finder / Dock）启动时缺失的常见开发工具 PATH
 * （Homebrew、/usr/local/bin、~/.local/bin、~/.bun/bin、~/.cargo/bin 等），确保 Pi 的 bash 能找到 git/node/python3/brew/uv 等。
 */
export function enrichedPath(currentPath = process.env.PATH ?? '', platform: NodeJS.Platform = process.platform, home = os.homedir()): string {
  if (platform === 'win32') return currentPath;
  const extras = [
    '/opt/homebrew/bin',
    '/opt/homebrew/sbin',
    '/usr/local/bin',
    path.posix.join(home, '.local', 'bin'),
    path.posix.join(home, '.bun', 'bin'),
    path.posix.join(home, '.cargo', 'bin'),
    '/usr/bin',
    '/bin',
    '/usr/sbin',
    '/sbin',
  ];
  const seen = new Set<string>();
  const out: string[] = [];
  for (const dir of [...currentPath.split(':'), ...extras]) {
    const clean = dir.trim();
    if (!clean || seen.has(clean)) continue;
    seen.add(clean);
    out.push(clean);
  }
  return out.join(':');
}

export interface SessionOpts {
  chatId: string;
  cwd: string;
  model: ModelInfo;
  permission: Permission;
  thinking?: string;
  gatewayBase: string;
  gatewayKey: string;
  agentDir: string;
  sessionDir: string;
  appendPrompt: string;
  runtime: PiRuntime;
  log?(...a: unknown[]): void;
}

export interface TurnIO {
  emit: Emit;
  signal: AbortSignal;
  /** 可选自定义确认处理（用于主对话派生的本机 Pi 子线程，直接弹桌面确认卡而不是走 SSE /approvals）。 */
  onConfirm?: (ask: ConfirmAsk) => Promise<boolean>;
}

const ABORT_GRACE_MS = 5000;
const CONFIRM_TIMEOUT_MS = 3 * 60_000;
const AGENT_END_GRACE_MS = 8000; // 看到 agent_end 之后等 agent_settled 的最长时间（兜底）

interface Turn {
  mapper: PiMapper;
  emit: Emit;
  onConfirm?: (ask: ConfirmAsk) => Promise<boolean>;
  resolve: (r: TurnResult) => void;
  running: string[];           // 还没结束的工具调用 id（确认请求属于最近的那个）
  abortRequested: boolean;
  timers: NodeJS.Timeout[];
  finished: boolean;
  exitError?: string;
}

export class PiSession {
  readonly chatId: string;
  private proc: ChildProcess | null = null;
  private framer = new LfFramer();
  private stderr = '';
  private turn: Turn | null = null;
  private confirms = new Map<string, (allow: boolean) => void>();
  private seq = 0;
  lastUsed = Date.now();

  constructor(private o: SessionOpts) { this.chatId = o.chatId; }

  get busy() { return this.turn !== null; }

  private writeConfig() {
    fs.mkdirSync(this.o.agentDir, { recursive: true });
    fs.mkdirSync(this.o.sessionDir, { recursive: true });
    fs.writeFileSync(path.join(this.o.agentDir, 'models.json'), modelsJson(this.o.gatewayBase, this.o.model));
    fs.writeFileSync(path.join(this.o.agentDir, 'settings.json'), settingsJson());
  }

  private start() {
    if (this.proc) return;
    this.writeConfig();
    const rt = this.o.runtime;
    const args = piArgs({ runtime: rt, sessionDir: this.o.sessionDir, model: this.o.model.id, guard: rt.guard, appendPrompt: this.o.appendPrompt, permission: this.o.permission, thinking: this.o.thinking });
    const env: NodeJS.ProcessEnv = {
      ...process.env,
      PATH: enrichedPath(process.env.PATH),
      PI_CODING_AGENT_DIR: this.o.agentDir,        // 不碰用户自己的 ~/.pi
      PI_OFFLINE: '1',
      LUNARIS_LOCAL_KEY: this.o.gatewayKey,        // 本地转发的一次性密钥（真实令牌不在这里）
      LUNARIS_PERMISSION: this.o.permission,
      LUNARIS_ROOT: this.o.cwd,
      LUNARIS_PI_CLI: rt.cli,
      ...(rt.execIsElectron ? { ELECTRON_RUN_AS_NODE: '1' } : {}),
    };
    this.stderr = '';
    this.framer = new LfFramer();
    const p = spawn(rt.exec, args, { cwd: this.o.cwd, env, windowsHide: true, detached: process.platform !== 'win32', stdio: ['pipe', 'pipe', 'pipe'] });
    this.proc = p;
    p.stdout!.on('data', d => { for (const line of this.framer.push(d)) this.onLine(line); });
    p.stderr!.on('data', d => { this.stderr = (this.stderr + d.toString()).slice(-2048); });
    p.stdin!.on('error', () => {}); // 进程已经退出时写入会报 EPIPE，由 exit 处理
    p.on('error', e => { this.o.log?.('pi spawn error', e); this.onExit(tr('无法启动编码代理：{0}', e.message)); });
    p.on('exit', code => { if (this.proc === p) this.onExit(code === 0 ? tr('编码代理已退出') : tr('编码代理意外退出（{0}）', code)); });
  }

  private onExit(reason: string) {
    this.proc = null;
    for (const [, r] of this.confirms) r(false);
    this.confirms.clear();
    const t = this.turn;
    if (t && !t.finished) {
      const tail = this.stderr.trim();
      t.exitError = tail ? `${reason}：${tail.slice(-300)}` : reason;
      this.finish(t);
    }
  }

  private send(o: Record<string, unknown>) {
    if (process.env.LUNARIS_PI_TRACE) console.error('pi->', JSON.stringify(o).slice(0, 200), (new Error().stack ?? '').split(String.fromCharCode(10))[2]?.trim());
    try { this.proc?.stdin?.write(JSON.stringify(o) + '\n'); } catch { /* 进程已退出 */ }
  }

  private onLine(line: string) {
    if (process.env.LUNARIS_PI_TRACE) console.error('pi<-', line.slice(0, 220));
    let ev: Record<string, any>;
    try { ev = JSON.parse(line); } catch { return; }
    const t = this.turn;
    if (!t || t.finished) return;
    if (ev.type === 'extension_ui_request') return void this.onUi(t, ev);
    if (ev.type === 'tool_execution_start') t.running.push(String(ev.toolCallId));
    else if (ev.type === 'tool_execution_end') t.running = t.running.filter(id => id !== String(ev.toolCallId));
    if (t.mapper.handle(ev)) return this.finish(t);
    if (ev.type === 'agent_end') { // 兜底：agent_end 之后如果迟迟没有 agent_settled，也别一直卡着
      t.timers.push(setTimeout(() => { if (!t.finished) this.finish(t); }, AGENT_END_GRACE_MS));
    }
  }

  /** Pi 扩展转发来的界面请求：confirm（lunaris-guard 的权限确认）映射成 tool.confirm；其它对话框一律按取消回复。 */
  private onUi(t: Turn, ev: Record<string, any>) {
    const method = String(ev.method ?? '');
    if (method !== 'confirm') {
      if (method === 'select' || method === 'input' || method === 'editor') this.send({ type: 'extension_ui_response', id: ev.id, cancelled: true });
      return;
    }
    const callId = t.running[t.running.length - 1] ?? String(ev.id);
    const name = String(ev.title ?? '');
    let args: unknown = ev.message;
    try { args = JSON.parse(String(ev.message ?? '')); } catch { /* 原样字符串 */ }
    const label = tr('高级编码 · ') + toolLabel(name);
    if (t.onConfirm) {
      let settled = false;
      const timer = setTimeout(() => {
        if (!settled) { settled = true; this.send({ type: 'extension_ui_response', id: ev.id, confirmed: false }); }
      }, CONFIRM_TIMEOUT_MS);
      Promise.resolve(t.onConfirm({ callId, name, label, args }))
        .catch(() => false)
        .then(ok => {
          if (settled) return;
          settled = true;
          clearTimeout(timer);
          this.send({ type: 'extension_ui_response', id: ev.id, confirmed: !!ok });
        });
      return;
    }
    t.emit('tool.confirm', { id: callId, name, label, args });
    const timer = setTimeout(() => this.answer(callId, false), CONFIRM_TIMEOUT_MS); // 3 分钟没回答按拒绝
    new Promise<boolean>(resolve => this.confirms.set(callId, resolve)).then(ok => {
      clearTimeout(timer);
      this.confirms.delete(callId);
      this.send({ type: 'extension_ui_response', id: ev.id, confirmed: ok });
    });
  }

  /** 用户在界面里点了允许 / 拒绝。返回是否有对应的待确认调用。 */
  answer(callId: string, allow: boolean): boolean {
    const r = this.confirms.get(callId);
    if (!r) return false;
    r(allow);
    return true;
  }

  private finish(t: Turn) {
    if (t.finished) return;
    t.finished = true;
    t.timers.forEach(clearTimeout);
    if (this.turn === t) this.turn = null;
    const m = t.mapper;
    let status: TurnResult['status'] = 'done';
    let error = m.errMsg;
    if (t.exitError) { status = 'error'; error = error || t.exitError; }
    else if (m.aborted || t.abortRequested) status = 'stopped';
    else if (error) status = 'error';
    t.resolve({
      status, error, text: m.text.trim(), reasoning: m.reasoning, steps: m.steps,
      inputTokens: m.usage.in, outputTokens: m.usage.out,
    });
  }

  /** 跑一轮：发 prompt，一直处理事件到 agent_settled。用户中止（signal）→ 先发 abort，5 秒没结束就结束进程树。 */
  runTurn(text: string, io: TurnIO): Promise<TurnResult> {
    if (this.turn) return Promise.reject(new Error(tr('该会话正在运行')));
    this.lastUsed = Date.now();
    this.start();
    return new Promise<TurnResult>(resolve => {
      const t: Turn = { mapper: new PiMapper(io.emit), emit: io.emit, onConfirm: io.onConfirm, resolve, running: [], abortRequested: false, timers: [], finished: false };
      this.turn = t;
      const onAbort = () => this.abort();
      if (io.signal.aborted) onAbort(); else io.signal.addEventListener('abort', onAbort, { once: true });
      this.send({ id: 'p' + ++this.seq, type: 'prompt', message: text });
      if (!this.proc) this.onExit(tr('编码代理没有启动'));
    }).finally(() => { this.lastUsed = Date.now(); });
  }

  /** 停止当前这一轮。 */
  abort() {
    const t = this.turn;
    if (!t || t.finished || t.abortRequested) return;
    t.abortRequested = true;
    for (const [id] of this.confirms) this.answer(id, false); // 等确认的调用按拒绝，Pi 才能走到 abort
    this.send({ type: 'abort' });
    t.timers.push(setTimeout(() => { if (!t.finished) { this.killTree(); } }, ABORT_GRACE_MS));
  }

  /** 结束整个进程树（Pi 可能起了子进程）。Windows 用 taskkill /T /F。 */
  killTree() {
    const p = this.proc;
    if (!p?.pid) return;
    if (process.platform === 'win32') {
      try { spawn('taskkill', ['/PID', String(p.pid), '/T', '/F'], { windowsHide: true, stdio: 'ignore' }).on('error', () => {}); } catch { /* ignore */ }
    } else { try { process.kill(-p.pid, 'SIGKILL'); } catch { try { p.kill('SIGKILL'); } catch { /* ignore */ } } }
  }

  /** 会话关闭：请 Pi 有序退出（关 stdin），1 秒后还在就结束进程树。 */
  async dispose(): Promise<void> {
    const p = this.proc;
    this.abort();
    if (!p) return;
    try { p.stdin?.end(); } catch { /* ignore */ }
    await new Promise<void>(resolve => {
      const done = () => { clearTimeout(timer); resolve(); };
      const timer = setTimeout(() => { this.killTree(); setTimeout(resolve, 300); }, 1000);
      p.once('exit', done);
    });
    this.proc = null;
  }
}
