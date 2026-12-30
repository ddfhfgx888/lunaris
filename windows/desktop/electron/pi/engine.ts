import { tr } from '../i18n.ts';
import { randomUUID } from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import { isHighRiskPath } from '../agent/policy.ts';
import { LocalGateway } from './gateway.ts';
import { PiSession } from './session.ts';
import { AgentTokens, TokenError } from './tokens.ts';
import type { ChatInfo, EngineDeps, ModelInfo, Permission, SubtaskRequest, TurnResult } from './types.ts';

/** 回给界面的 SSE：和服务端 /chats/{id}/messages 的事件同名同形（界面包不用改）。 */
export interface SseSink { head(status: number, headers: Record<string, string>): void; chunk(data: Uint8Array): void; end(): void }

class Sse {
  private enc = new TextEncoder();
  private open = false;
  constructor(private sink: SseSink) {}
  start() { if (!this.open) { this.open = true; this.sink.head(200, { 'content-type': 'text/event-stream; charset=utf-8', 'cache-control': 'no-cache' }); } }
  send = (event: string, data: unknown) => { this.start(); this.sink.chunk(this.enc.encode(`event: ${event}\ndata: ${JSON.stringify(data)}\n\n`)); };
  ping() { if (this.open) this.sink.chunk(this.enc.encode(': keepalive\n\n')); }
  end() { this.start(); this.sink.end(); }
}

export interface MessageRequest { text?: string; model?: string; effort?: string; parentId?: string | null; root?: boolean }

const IDLE_MS = 15 * 60_000;
const INFO_TTL_MS = 5 * 60_000;
const MAX_PARALLEL_SUBTASKS = 4;

/** Lunaris effort → Pi 思考档位；auto / 未知不指定（沿用 Pi 默认）。 */
export function thinkingFor(effort: string | undefined): string | undefined {
  switch (effort) { case 'none': return 'off'; case 'low': return 'low'; case 'medium': return 'medium'; case 'high': return 'high'; case 'max': return 'max'; default: return undefined; }
}

/** 编码指引（与后端 codeGuide 的本机分支一致，去掉 local__ 工具说明）+ 简短身份声明。 */
export function appendPrompt(model: ModelInfo, dir: string, permission: Permission, extra?: string): string {
  const shellName = process.platform === 'win32' ? 'PowerShell' : 'bash';
  const parts = [
    '你现在是编码助手，正在帮用户处理一个编码会话。',
    `你在用户的本机上工作（当前环境命令工具为 ${shellName}），工作目录是 ${dir}；命令默认在该目录执行，相对路径也都以它为基准。`,
    '工作要求：先阅读相关代码再动手修改；小步修改，每一步之后运行测试或命令来验证；不要凭空猜测命令输出，需要结果就去运行；工具结果会完整出现在下一条消息里，请直接使用，不要在回复中复述你的内部推理，也不要怀疑或评论“工具结果是否为空”；文件路径用相对工作目录的路径或绝对路径，不要使用 ../；改动完成后用简短的话总结变更了什么。',
    `平台身份：你是运行在 Lunaris 平台上的 AI 助手（产品名 Lunaris），底层模型是 ${model.name || model.id}。被问到“你是谁”时简短如实回答，不要把别的产品名当作自己的名字。`,
    '用中文回答，除非用户使用其它语言。',
  ];
  if (permission === 'plan') parts.push('当前为计划模式：只输出实施计划（要改哪些文件、每一步做什么、如何验证），不要执行任何修改或命令。');
  if (permission === 'turbo') parts.push('当前为 Turbo 模式：非高危文件与常规命令可直接执行，无需反复确认；涉及系统目录、敏感凭据或删除/提权等高危操作时仍会拦截并由用户确认。');
  if (extra) parts.push(extra);
  return parts.join('\n');
}

export class PiEngine {
  readonly tokens: AgentTokens;
  readonly gateway: LocalGateway;
  private sessions = new Map<string, { s: PiSession; sig: string }>();
  private subtasks = new Map<string, PiSession>();
  private infos = new Map<string, { at: number; info: ChatInfo | null }>();
  private dirs: Record<string, string> | null = null;
  private models: { at: number; list: ModelInfo[] } | null = null;
  private reaper: NodeJS.Timeout | null = null;

  constructor(private deps: EngineDeps) {
    this.tokens = new AgentTokens(deps);
    this.gateway = new LocalGateway(deps, this.tokens);
  }

  get available(): boolean { return this.deps.runtime() !== null; }

  // ---------- 会话目录（服务端不保存本机目录，只有这台电脑知道）----------
  private dirsFile() { return path.join(this.deps.dataDir(), 'chat-dirs.json'); }
  private loadDirs(): Record<string, string> {
    if (!this.dirs) { try { this.dirs = JSON.parse(fs.readFileSync(this.dirsFile(), 'utf8')); } catch { this.dirs = {}; } }
    return this.dirs!;
  }
  rememberDir(chatId: string, dir: string) {
    const d = this.loadDirs(); d[chatId] = dir;
    try { fs.mkdirSync(path.dirname(this.dirsFile()), { recursive: true }); fs.writeFileSync(this.dirsFile(), JSON.stringify(d, null, 1)); } catch { /* 记不住下次再让用户选 */ }
  }
  dirOf(chatId: string): string | undefined { return this.loadDirs()[chatId]; }

  // ---------- 会话信息 ----------
  /** 这个会话是不是“本机的高级编码会话”：是则返回信息。结果缓存（引擎在会话创建后不会变）。 */
  async localPi(chatId: string): Promise<ChatInfo | null> {
    const hit = this.infos.get(chatId);
    if (hit && (hit.info || Date.now() - hit.at < INFO_TTL_MS)) return hit.info;
    const r = await this.deps.authed('GET', `/chats/${encodeURIComponent(chatId)}`).catch(() => null);
    if (!r || r.status !== 200) return null; // 取不到不缓存：让请求照常转发给服务器，由它报错
    const code = r.json?.code;
    const info: ChatInfo | null = code && (code.engine === 'pi' || r.json?.engine === 'pi') && code.environment === 'local'
      ? { id: chatId, engine: 'pi', environment: 'local', dir: String(code.dir ?? ''), permission: (['ask', 'auto', 'turbo', 'plan'].includes(code.permission) ? code.permission : 'ask') as Permission }
      : null;
    this.infos.set(chatId, { at: Date.now(), info });
    return info;
  }

  private async modelInfo(slug: string | undefined): Promise<ModelInfo | null> {
    if (!this.models || Date.now() - this.models.at > 60_000) {
      const r = await this.deps.authed('GET', '/models').catch(() => null);
      const rows: any[] = Array.isArray(r?.json?.data) ? r!.json.data : [];
      this.models = { at: Date.now(), list: rows.filter(m => !m.locked).map(m => ({
        id: String(m.id), name: String(m.displayName ?? m.id), reasoning: (m.reasoning?.type ?? 'none') !== 'none',
        contextWindow: m.contextWindow || undefined, maxTokens: m.maxOutput || undefined })) };
    }
    return (slug ? this.models.list.find(m => m.id === slug) : undefined) ?? this.models.list[0] ?? null;
  }

  // ---------- 一轮 ----------
  /** 处理界面发来的 POST /chats/{id}/messages（本机 Pi 会话）。所有结果都通过 SSE 流回界面；永不抛出。 */
  async handleMessage(chatId: string, req: MessageRequest, sink: SseSink, signal: AbortSignal): Promise<void> {
    const sse = new Sse(sink);
    const fail = (message: string) => { sse.send('error', { message }); sse.send('message.end', { status: 'error', title: '' }); sse.end(); };
    let ka: NodeJS.Timeout | undefined;
    try {
      const rt = this.deps.runtime();
      if (!rt) return fail(tr('高级编码组件没有随这个版本安装，无法在本机运行。请升级或重新安装 Lunaris。'));
      const info = await this.localPi(chatId);
      if (!info) return fail(tr('这个会话不是本机的高级编码会话。'));
      const text = (req.text ?? '').trim();
      if (!text) return fail(tr('高级编码会话需要输入消息（不支持重新生成）。'));
      const dir = this.dirOf(chatId);
      if (!dir) return fail(tr('找不到这个会话对应的本机文件夹（会话不是在这台电脑上创建的）。请新建一个高级编码会话并选择文件夹。'));
      if (!fs.existsSync(dir)) return fail(tr('文件夹不存在：{0}', dir));
      if (info.permission === 'turbo') {
        const risk = isHighRiskPath(dir);
        if (risk) return fail(tr('文件夹 {0} 属于高危路径（{1}），不能直接作为高级编码工作目录。', dir, risk));
      } else if (!this.deps.isRootAuthorized(dir)) {
        return fail(tr('文件夹 {0} 还没有授权给本地 Agent。请在“本地 Agent 与连接器”里添加这个文件夹，或在“添加代码 → 本机目录”里用“选择文件夹…”重新选择。', dir));
      }
      const model = await this.modelInfo(req.model);
      if (!model) return fail(tr('没有可用的模型，请联系管理员。'));
      try { await this.tokens.get(chatId); }
      catch (e) { return fail(e instanceof TokenError ? e.message : tr('无法获取高级编码令牌：{0}', (e as Error).message)); }
      await this.gateway.start();

      const sig = [model.id, info.permission, dir].join('|');
      let ent = this.sessions.get(chatId);
      if (ent && ent.sig !== sig && !ent.s.busy) { await ent.s.dispose(); this.sessions.delete(chatId); ent = undefined; }
      if (ent?.s.busy) return fail(tr('该会话正在运行，请等待当前回复结束或先停止。'));
      if (!ent) {
        if (!/^[A-Za-z0-9_-]{1,64}$/.test(chatId)) return fail(tr('会话标识无效'));
        const reg = this.gateway.register(chatId);
        const base = path.resolve(this.deps.dataDir(), 'pi');
        const agentDir = path.resolve(base, 'config', chatId);
        const sessionDir = path.resolve(base, 'sessions', chatId);
        if (!agentDir.startsWith(base + path.sep) || !sessionDir.startsWith(base + path.sep)) return fail(tr('会话目录越界'));
        ent = { sig, s: new PiSession({
          chatId, cwd: dir, model, permission: info.permission, thinking: thinkingFor(req.effort),
          gatewayBase: reg.baseUrl, gatewayKey: reg.key,
          agentDir, sessionDir,
          appendPrompt: appendPrompt(model, dir, info.permission), runtime: rt, log: this.deps.log,
        }) };
        this.sessions.set(chatId, ent);
      }
      this.startReaper();

      sse.send('message.start', { userMessageId: 'loc-u-' + randomUUID(), assistantMessageId: 'loc-a-' + randomUUID(), engine: 'pi' });
      ka = setInterval(() => sse.ping(), 15_000);
      const result = await ent.s.runTurn(text, { emit: sse.send, signal });

      // 每轮结束：写回对话（手机 / 网页能看到历史）。写回之后再关流——界面在流结束时会重新读取对话
      let title = '';
      const wb = await this.deps.authed('POST', `/chats/${encodeURIComponent(chatId)}/engine-messages`, {
        userText: text, text: result.text, reasoning: result.reasoning || undefined, model: model.id, status: result.status,
        error: result.error || undefined, inputTokens: result.inputTokens, outputTokens: result.outputTokens,
        steps: result.steps, ...(req.parentId ? { parentId: req.parentId } : {}),
      }).catch((e: Error) => ({ status: 0, json: { message: e.message } }));
      if (wb.status === 201) title = String(wb.json?.title ?? '');
      else sse.send('error', { message: tr('这一轮的记录没能保存到服务器：{0}（对话内容只在这台电脑上）', wb.json?.message ?? `HTTP ${wb.status}`) });
      if (result.status === 'error' && result.error) sse.send('error', { message: result.error });
      sse.send('usage', { inputTokens: result.inputTokens, outputTokens: result.outputTokens });
      sse.send('message.end', { status: result.status, title });
      sse.end();
    } catch (e) {
      this.deps.log?.('pi handleMessage', e);
      fail(tr('高级编码出错：{0}', (e as Error).message));
    } finally { if (ka) clearInterval(ka); }
  }

  /** 界面里点了“允许 / 拒绝”（POST /chats/{id}/approvals）。有对应的待确认调用则处理并返回 true。 */
  answer(chatId: string, callId: string, allow: boolean): boolean {
    return this.sessions.get(chatId)?.s.answer(callId, allow) ?? false;
  }

  hasSession(chatId: string): boolean { return this.sessions.has(chatId); }

  /**
   * 供主对话（或项目子线程）派生的独立本机 Pi 编码子任务：
   * 支持最多 MAX_PARALLEL_SUBTASKS 个子线程并行运行，各自拥有独立的会话目录、本地转发密钥与代理令牌；
   * 若传入 threadId，结束后自动写回 /chats/{threadId}/engine-messages 并记住工作目录（用户可在桌面端继续追问该子线程）。
   */
  async runSubtask(req: SubtaskRequest, signal: AbortSignal): Promise<TurnResult> {
    const rt = this.deps.runtime();
    if (!rt) throw new Error(tr('高级编码组件（Pi）未随当前版本安装，无法在本机运行'));
    const task = req.task.trim();
    if (!task) throw new Error(tr('编码子任务内容不能为空'));
    const cwd = path.resolve(req.cwd);
    if (!fs.existsSync(cwd) || !fs.statSync(cwd).isDirectory()) throw new Error(tr('工作目录不存在：{0}', cwd));
    const risk = isHighRiskPath(cwd);
    if (risk) throw new Error(tr('工作目录属于高危路径（{0}），拒绝启动编码子线程', risk));
    if (this.subtasks.size >= MAX_PARALLEL_SUBTASKS) {
      throw new Error(tr('本机并行的 Pi 编码子线程已达上限（{0} 个），请等部分子线程完成后再派', MAX_PARALLEL_SUBTASKS));
    }
    const model = await this.modelInfo(req.model);
    if (!model) throw new Error(tr('没有可用的模型，请联系管理员'));

    const isThread = !!req.threadId;
    if (req.threadId && !/^[A-Za-z0-9_-]{1,64}$/.test(req.threadId)) {
      throw new Error(tr('子线程标识无效'));
    }
    const key = req.threadId || `sub-${randomUUID()}`;
    if (this.subtasks.has(key)) throw new Error(tr('该编码子线程正在运行中'));

    try { await this.tokens.get(key, req.threadId ?? null); }
    catch (e) { throw new Error(e instanceof TokenError ? e.message : tr('无法获取高级编码令牌：{0}', (e as Error).message)); }
    await this.gateway.start();

    const reg = this.gateway.register(key);
    const base = path.resolve(this.deps.dataDir(), 'pi');
    const agentDir = path.resolve(base, isThread ? 'config' : 'subtasks-config', key);
    const sessionDir = path.resolve(base, isThread ? 'sessions' : 'subtasks-sessions', key);
    if (!agentDir.startsWith(base + path.sep) || !sessionDir.startsWith(base + path.sep)) {
      this.gateway.unregister(key);
      throw new Error(tr('子线程目录越界'));
    }
    const subGuide = [
      '你是主对话派出的独立 Pi 编码子线程，请专注完成交给你的这一项具体编码/排查任务。',
      req.title ? `子任务标题：${req.title}` : '',
      '完成后请给出清晰、结构化的最终汇报：包含修改或检查的文件路径、关键改动摘要、执行的验证命令与结果。',
    ].filter(Boolean).join('\n');

    const sess = new PiSession({
      chatId: key, cwd, model, permission: req.permission, thinking: thinkingFor(req.effort),
      gatewayBase: reg.baseUrl, gatewayKey: reg.key, agentDir, sessionDir,
      appendPrompt: appendPrompt(model, cwd, req.permission, subGuide), runtime: rt, log: this.deps.log,
    });
    this.subtasks.set(key, sess);
    if (req.threadId) this.rememberDir(req.threadId, cwd);

    try {
      const result = await sess.runTurn(task, { emit: () => {}, signal, onConfirm: req.onConfirm });
      if (req.threadId) {
        await this.deps.authed('POST', `/chats/${encodeURIComponent(req.threadId)}/engine-messages`, {
          userText: task, text: result.text || (result.error ? '' : '已完成'),
          reasoning: result.reasoning || undefined, model: model.id, status: result.status,
          error: result.error || undefined, inputTokens: result.inputTokens, outputTokens: result.outputTokens,
          steps: result.steps,
        }).catch(e => this.deps.log?.('pi subtask writeback', e));
      }
      return result;
    } finally {
      this.subtasks.delete(key);
      this.gateway.unregister(key);
      await sess.dispose().catch(() => {});
      await this.tokens.revoke(key).catch(() => {});
      if (!isThread) {
        fs.rmSync(agentDir, { recursive: true, force: true });
        fs.rmSync(sessionDir, { recursive: true, force: true });
      }
    }
  }

  /** 有没有需要清理的东西（运行中的 Pi 进程或还没撤销的令牌）。 */
  get active(): boolean { return this.sessions.size > 0 || this.subtasks.size > 0 || this.tokens.size > 0; }

  /** 同步地结束所有 Pi 进程树（应用退出时调用；之后再异步撤销令牌）。 */
  killAll() {
    for (const e of this.sessions.values()) e.s.killTree();
    for (const s of this.subtasks.values()) s.killTree();
  }

  // ---------- 清理 ----------
  private startReaper() {
    if (this.reaper) return;
    this.reaper = setInterval(() => {
      for (const [id, e] of this.sessions) if (!e.s.busy && Date.now() - e.s.lastUsed > IDLE_MS) void this.closeChat(id);
    }, 60_000);
    this.reaper.unref?.();
  }

  /** 关闭一个会话：结束 Pi 进程树、撤销它的令牌。 */
  async closeChat(chatId: string): Promise<void> {
    const e = this.sessions.get(chatId);
    this.sessions.delete(chatId);
    this.gateway.unregister(chatId);
    await e?.s.dispose().catch(() => {});
    await this.tokens.revoke(chatId);
  }

  /** 退出登录 / 应用退出：结束所有进程树，撤销所有令牌，关本地转发。 */
  async shutdown(opts: { revoke?: boolean } = {}): Promise<void> {
    if (this.reaper) { clearInterval(this.reaper); this.reaper = null; }
    const ids = [...this.sessions.keys()];
    const subs = [...this.subtasks.values()];
    this.subtasks.clear();
    await Promise.all([
      ...ids.map(id => (opts.revoke === false ? this.closeLocalOnly(id) : this.closeChat(id))),
      ...subs.map(s => s.dispose().catch(() => {})),
    ]);
    if (opts.revoke !== false) await this.tokens.revokeAll(); else this.tokens.forgetAll();
    await this.gateway.stop();
    this.infos.clear();
  }

  private async closeLocalOnly(id: string) {
    const e = this.sessions.get(id); this.sessions.delete(id);
    await e?.s.dispose().catch(() => {});
  }
}
