import { execFileSync, spawn, type ChildProcess } from 'node:child_process';
import { randomBytes, randomUUID } from 'node:crypto';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { isHighRiskPath } from '../agent/policy.ts';
import { tr } from '../i18n.ts';
import type { MessageRequest, SseSink } from '../pi/engine.ts';
import { LocalGateway } from '../pi/gateway.ts';
import { AgentTokens, TokenError } from '../pi/tokens.ts';
import type { EngineDeps, Permission } from '../pi/types.ts';

interface OpenCodeDeps extends Omit<EngineDeps, 'runtime'> {
  binaryPath(): string | null;
}

interface DaemonHandle {
  proc: ChildProcess;
  baseUrl: string;
  token: string;
}

/**
 * OpenCodeEngine bridges Lunaris Desktop's local Code sessions to the embedded
 * native `lunaris serve` (OpenCode Engine) daemon — mirroring Claude Desktop + Claude Code.
 */
export class OpenCodeEngine {
  readonly tokens: AgentTokens;
  readonly gateway: LocalGateway;
  private daemon: DaemonHandle | null = null;
  private starting: Promise<DaemonHandle> | null = null;
  private dirs: Record<string, string> | null = null;
  private infos = new Map<string, { at: number; isLocal: boolean; permission: Permission }>();
  private activeSessions = new Set<string>();

  constructor(private deps: OpenCodeDeps) {
    this.tokens = new AgentTokens(deps);
    this.gateway = new LocalGateway(deps, this.tokens);
  }

  get available(): boolean {
    const p = this.deps.binaryPath();
    return !!p && fs.existsSync(p);
  }

  get active(): boolean {
    return this.daemon !== null || this.activeSessions.size > 0;
  }

  private dirsFile() {
    return path.join(this.deps.dataDir(), 'opencode-dirs.json');
  }

  private loadDirs(): Record<string, string> {
    if (!this.dirs) {
      try { this.dirs = JSON.parse(fs.readFileSync(this.dirsFile(), 'utf8')); } catch { this.dirs = {}; }
    }
    return this.dirs!;
  }

  rememberDir(chatId: string, dir: string) {
    const d = this.loadDirs();
    d[chatId] = dir;
    try {
      fs.mkdirSync(path.dirname(this.dirsFile()), { recursive: true });
      fs.writeFileSync(this.dirsFile(), JSON.stringify(d, null, 1));
    } catch { /* ignore */ }
  }

  dirOf(chatId: string): string | undefined {
    return this.loadDirs()[chatId];
  }

  async localOpenCode(chatId: string): Promise<{ permission: Permission } | null> {
    const hit = this.infos.get(chatId);
    if (hit && Date.now() - hit.at < 300_000) return hit.isLocal ? { permission: hit.permission } : null;
    const r = await this.deps.authed('GET', `/chats/${encodeURIComponent(chatId)}`).catch(() => null);
    if (!r || r.status !== 200) return null;
    const code = r.json?.code;
    const isLocal = !!(code && code.engine === 'opencode' && code.environment === 'local');
    const perm = (['ask', 'auto', 'turbo', 'plan'].includes(code?.permission) ? code.permission : 'ask') as Permission;
    this.infos.set(chatId, { at: Date.now(), isLocal, permission: perm });
    return isLocal ? { permission: perm } : null;
  }

  private async ensureDaemon(): Promise<DaemonHandle> {
    if (this.daemon && this.daemon.proc.exitCode === null) return this.daemon;
    if (this.starting) return this.starting;
    this.starting = this.spawnDaemon();
    try {
      this.daemon = await this.starting;
      return this.daemon;
    } finally {
      this.starting = null;
    }
  }

  private spawnDaemon(): Promise<DaemonHandle> {
    const bin = this.deps.binaryPath();
    if (!bin || !fs.existsSync(bin)) {
      return Promise.reject(new Error(tr('Lunaris Code (OpenCode) 引擎未随此版本安装。')));
    }
    const token = randomBytes(24).toString('hex');
    return new Promise((resolve, reject) => {
      const proc = spawn(bin, ['serve', '--host', '127.0.0.1', '--port', '0'], {
        env: { ...process.env, LUNARIS_SERVE_TOKEN: token, LUNARIS_OPENCODE_BIN: path.join(path.dirname(bin), process.platform === 'win32' ? 'lunaris-opencode.exe' : 'lunaris-opencode') },
        stdio: ['ignore', 'pipe', 'pipe'],
        windowsHide: true,
      });
      proc.stderr.resume();
      let settled = false;
      let buf = '';
      const timer = setTimeout(() => {
        if (!settled) {
          settled = true;
          proc.kill();
          reject(new Error('Lunaris Code serve 启动超时'));
        }
      }, 15_000);
      proc.stdout.setEncoding('utf8');
      proc.stdout.on('data', (chunk: string) => {
        if (settled) return;
        buf += chunk;
        for (const line of buf.split(/\r?\n/)) {
          const m = /^LUNARIS_SERVE_READY\s+(http:\/\/127\.0\.0\.1:\d+)/.exec(line.trim());
          if (m && !settled) {
            settled = true;
            clearTimeout(timer);
            resolve({ proc, baseUrl: m[1], token });
          }
        }
      });
      proc.once('exit', code => {
        if (this.daemon?.proc === proc) this.daemon = null;
        if (!settled) {
          settled = true;
          clearTimeout(timer);
          reject(new Error(`Lunaris Code serve 提前退出 (code=${code})`));
        }
      });
      proc.once('error', err => {
        if (!settled) {
          settled = true;
          clearTimeout(timer);
          reject(err);
        }
      });
    });
  }

  async answer(chatId: string, callId: string, allow: boolean): Promise<boolean> {
    if (!this.daemon || !this.activeSessions.has(chatId)) return false;
    try {
      const r = await fetch(`${this.daemon.baseUrl}/sessions/${encodeURIComponent(chatId)}/approvals`, {
        method: 'POST',
        headers: { Authorization: `Bearer ${this.daemon.token}`, 'Content-Type': 'application/json' },
        body: JSON.stringify({ callId, allow }),
      });
      return r.ok;
    } catch {
      return false;
    }
  }

  async handleMessage(chatId: string, req: MessageRequest, sink: SseSink, signal: AbortSignal): Promise<void> {
    const enc = new TextEncoder();
    let started = false;
    const send = (event: string, data: unknown) => {
      if (!started) {
        started = true;
        sink.head(200, { 'content-type': 'text/event-stream; charset=utf-8', 'cache-control': 'no-cache' });
      }
      sink.chunk(enc.encode(`event: ${event}\ndata: ${JSON.stringify(data)}\n\n`));
    };
    const fail = (message: string) => {
      send('error', { message });
      send('message.end', { status: 'error', title: '' });
      sink.end();
    };

    if (this.activeSessions.has(chatId)) return fail('会话正在运行');
    this.activeSessions.add(chatId);
    let onAbort: (() => void) | undefined;
    try {
      const info = await this.localOpenCode(chatId);
      if (!info) return fail(tr('这个会话不是本机 OpenCode 会话。'));
      const text = (req.text ?? '').trim();
      if (!text) return fail(tr('请输入消息内容。'));
      const dir = this.dirOf(chatId);
      if (!dir || !fs.existsSync(dir)) return fail(tr('找不到该会话对应的本机工作目录，请重新新建会话选择目录。'));
      if (info.permission === 'turbo') {
        const risk = isHighRiskPath(dir);
        if (risk) return fail(tr('高危目录不可直接作为工作目录：{0}', dir));
      } else if (!this.deps.isRootAuthorized(dir)) {
        return fail(tr('目录 {0} 尚未授权给本地 Agent，请先在设置中授权。', dir));
      }

      try { await this.tokens.get(chatId); }
      catch (e) { return fail(e instanceof TokenError ? e.message : (e as Error).message); }
      await this.gateway.start();
      const reg = this.gateway.register(chatId);
      const daemon = await this.ensureDaemon();

      onAbort = () => {
        void fetch(`${daemon.baseUrl}/sessions/${encodeURIComponent(chatId)}/abort`, {
          method: 'POST',
          headers: { Authorization: `Bearer ${daemon.token}` },
        }).catch(() => {});
      };
      signal.addEventListener('abort', onAbort, { once: true });

      const resp = await fetch(`${daemon.baseUrl}/sessions/${encodeURIComponent(chatId)}/messages`, {
        method: 'POST',
        headers: { Authorization: `Bearer ${daemon.token}`, 'Content-Type': 'application/json' },
        body: JSON.stringify({
          text,
          cwd: dir,
          model: req.model || '',
          permission: info.permission,
          thinking: req.effort || '',
          gatewayHost: reg.baseUrl.replace(/\/v1$/, ''),
          gatewayKey: reg.key,
        }),
        signal,
      });
      if (!resp.ok || !resp.body) {
        return fail(`OpenCode 引擎返回 HTTP ${resp.status}`);
      }

      const reader = resp.body.getReader();
      const dec = new TextDecoder();
      let rawBuf = '';
      let accText = '';
      let accReason = '';
      let endStatus = '';
      let endError = '';
      const steps: Array<{ id: string; name: string; args: unknown; summary: string; output: string; error: string }> = [];

      while (true) {
        const { value, done } = await reader.read();
        if (done) break;
        rawBuf += dec.decode(value, { stream: true });
        let sep: number;
        while ((sep = rawBuf.indexOf('\n\n')) >= 0) {
          const frame = rawBuf.slice(0, sep);
          rawBuf = rawBuf.slice(sep + 2);
          let evName = '';
          let evData = '';
          for (const line of frame.split('\n')) {
            if (line.startsWith('event:')) evName = line.slice(6).trim();
            else if (line.startsWith('data:')) evData += line.slice(5).trim();
          }
          if (!evName || !evData) continue;
          let parsed: any = {};
          try { parsed = JSON.parse(evData); } catch { continue; }
          if (evName === 'message.start') {
            send(evName, { ...parsed, userMessageId: 'loc-u-' + randomUUID(), assistantMessageId: 'loc-a-' + randomUUID() });
            continue;
          }
          if (evName === 'text.delta' && typeof parsed.delta === 'string') accText += parsed.delta;
          if (evName === 'thinking.delta' && typeof parsed.delta === 'string') accReason += parsed.delta;
          if (evName === 'tool.call') {
            let argsObj: unknown = {};
            try { argsObj = JSON.parse(parsed.args || '{}'); } catch { argsObj = {}; }
            parsed.args = argsObj;
            steps.push({ id: String(parsed.id || ''), name: String(parsed.name || ''), args: argsObj, summary: String(parsed.summary || ''), output: '', error: '' });
          }
          if (evName === 'tool.result') {
            const st = steps.find(x => x.id === parsed.id);
            if (st) { st.output = String(parsed.output || ''); st.error = String(parsed.error || ''); }
          }
          if (evName === 'message.end') {
            endStatus = String(parsed.status || 'done');
            endError = String(parsed.error || '');
          }
          if (evName === 'text.delta' || evName === 'thinking.delta') {
            send(evName === 'text.delta' ? 'delta.text' : 'delta.reasoning', { text: parsed.delta });
          } else if (evName !== 'message.end') send(evName, parsed);
        }
      }
      if (!endStatus) throw new Error('OpenCode 流意外中断');

      // Persist turn back to Lunaris backend (shared history across Web/Desktop/Android!)
      const wb = await this.deps.authed('POST', `/chats/${encodeURIComponent(chatId)}/engine-messages`, {
        parentId: req.parentId ?? null,
        userText: text,
        text: accText,
        reasoning: accReason,
        error: endError,
        status: endStatus,
        model: req.model || '',
        steps,
      });
      if (wb.status !== 201) return fail(tr('这一轮的记录没能保存到服务器：{0}（对话内容只在这台电脑上）', wb.json?.message ?? 'HTTP ' + wb.status));
      send('message.end', { status: endStatus, title: wb.json?.title ?? '', error: endError });
      sink.end();
    } catch (e) {
      if (!signal.aborted) fail((e as Error).message || 'OpenCode 执行失败');
      else sink.end();
    } finally {
      if (onAbort) signal.removeEventListener('abort', onAbort);
      this.gateway.unregister(chatId);
      this.activeSessions.delete(chatId);
    }
  }

  /**
   * Installs the bundled `lunaris` CLI binary into user PATH (~/.local/bin or %LOCALAPPDATA%\Lunaris\bin)
   * with zero sudo/EACCES issues (just like Claude Desktop's "Install CLI").
   */
  installCliToPath(): { ok: boolean; path?: string; message: string } {
    const src = this.deps.binaryPath();
    if (!src || !fs.existsSync(src)) {
      return { ok: false, message: tr('当前安装包未附带原生 lunaris CLI 可执行文件，请使用官网一键安装脚本。') };
    }
    try {
      if (process.platform === 'win32') {
        const destDir = path.join(process.env.LOCALAPPDATA || path.join(os.homedir(), 'AppData', 'Local'), 'Lunaris', 'bin');
        fs.mkdirSync(destDir, { recursive: true });
        const dest = path.join(destDir, 'lunaris.exe');
        if (src !== dest) {
          fs.copyFileSync(path.join(path.dirname(src), 'lunaris-opencode.exe'), path.join(destDir, 'lunaris-opencode.exe'));
          fs.copyFileSync(src, dest);
        }
        const shell = path.join(process.env.SystemRoot || 'C:\\Windows', 'System32', 'WindowsPowerShell', 'v1.0', 'powershell.exe');
        execFileSync(shell, ['-NoProfile', '-NonInteractive', '-Command', [
          "$ErrorActionPreference='Stop'",
          "$dir=$env:LUNARIS_INSTALL_DIR",
          "$p=[Environment]::GetEnvironmentVariable('Path','User')",
          "if (($p -split ';') -notcontains $dir) { [Environment]::SetEnvironmentVariable('Path', (($p, $dir | Where-Object { $_ }) -join ';'), 'User') }",
        ].join('; ')], { windowsHide: true, timeout: 10000, env: { ...process.env, LUNARIS_INSTALL_DIR: destDir } });
        return { ok: true, path: dest, message: tr('已安装至 {0}（无需 sudo）。新开终端运行 lunaris 即可进入全屏 TUI。', dest) };
      }
      const destDir = path.join(os.homedir(), '.local', 'bin');
      fs.mkdirSync(destDir, { recursive: true });
      const dest = path.join(destDir, 'lunaris');
      if (src !== dest) {
        fs.copyFileSync(path.join(path.dirname(src), 'lunaris-opencode'), path.join(destDir, 'lunaris-opencode'));
        fs.chmodSync(path.join(destDir, 'lunaris-opencode'), 0o755);
        fs.copyFileSync(src, dest);
      }
      fs.chmodSync(dest, 0o755);
      // Append ~/.local/bin to ~/.zshrc / ~/.bashrc if absent
      for (const rc of ['.zshrc', '.bashrc']) {
        const p = path.join(os.homedir(), rc);
        try {
          const cur = fs.existsSync(p) ? fs.readFileSync(p, 'utf8') : '';
          if (!cur.includes('.local/bin')) {
            fs.appendFileSync(p, '\nexport PATH="$HOME/.local/bin:$PATH"\n');
          }
        } catch { /* ignore */ }
      }
      return { ok: true, path: dest, message: tr('已安装至 {0}（无需 sudo）。新开终端运行 lunaris 即可进入全屏 TUI。', dest) };
    } catch (e) {
      return { ok: false, message: (e as Error).message };
    }
  }

  killAll() {
    if (this.daemon) {
      try { this.daemon.proc.kill(); } catch { /* ignore */ }
      this.daemon = null;
    }
    this.infos.clear();
    this.activeSessions.clear();
  }

  async shutdown(opts?: { revoke?: boolean }) {
    this.killAll();
    if (opts?.revoke !== false) await this.tokens.revokeAll().catch(() => {});
    await this.gateway.stop().catch(() => {});
  }
}
