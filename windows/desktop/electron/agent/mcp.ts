import { tr } from '../i18n.ts';
import fs from 'node:fs';
import path from 'node:path';
import { Client } from '@modelcontextprotocol/sdk/client/index.js';
import { StdioClientTransport } from '@modelcontextprotocol/sdk/client/stdio.js';
import { clip } from './tools.ts';
import type { Outcome } from './types.ts';

/** 一个本地 stdio MCP 服务器的配置（兼容 Claude Desktop / Cherry Studio 的 mcpServers 格式）。 */
export interface McpServerConfig {
  name: string;
  command: string;
  args: string[];
  env: Record<string, string>;
  cwd?: string;
  enabled: boolean;
}

export interface McpToolInfo {
  server: string;
  toolName: string;
  exposedName: string;
  description: string;
  inputSchema: Record<string, unknown>;
}

/**
 * 解析粘贴的 JSON：{"mcpServers":{"名称":{"command":…,"args":[…],"env":{…}}}}，也接受去掉外层的写法。
 * 远程（url / type=http|sse）服务器跳过，它们由服务端连接。
 */
export function parseMcpServers(text: string): { servers: McpServerConfig[]; skipped: string[] } {
  const cleaned = text.replace(/^﻿/, '').replace(/,(\s*[}\]])/g, '$1');
  const root = JSON.parse(cleaned);
  if (!root || typeof root !== 'object' || Array.isArray(root)) throw new Error(tr('需要一个 JSON 对象'));
  const entries = Object.entries((root.mcpServers ?? root) as Record<string, unknown>);
  const servers: McpServerConfig[] = [];
  const skipped: string[] = [];
  for (const [name, v] of entries) {
    if (!v || typeof v !== 'object') continue;
    const o = v as Record<string, unknown>;
    if (typeof o.command !== 'string' || !o.command.trim()) { skipped.push(name); continue; }
    servers.push({
      name,
      command: o.command,
      args: Array.isArray(o.args) ? o.args.map(String) : [],
      env: Object.fromEntries(Object.entries((o.env as Record<string, unknown>) ?? {}).map(([k, x]) => [k, String(x)])),
      cwd: typeof o.cwd === 'string' ? o.cwd : undefined,
      enabled: true,
    });
  }
  if (servers.length === 0 && skipped.length === 0) throw new Error(tr('没有找到 MCP 服务器配置'));
  return { servers, skipped };
}

/** 服务端要求工具名只含字母数字下划线连字符、最长 40：mcp_<服务器>_<工具>。 */
export function exposedName(server: string, tool: string): string {
  const clean = (s: string) => s.replace(/[^A-Za-z0-9_-]/g, '_');
  const name = `mcp_${clean(server)}_${clean(tool)}`;
  if (name.length <= 40) return name;
  let h = 0;
  for (const ch of server + '/' + tool) h = (h * 31 + ch.charCodeAt(0)) >>> 0;
  return name.slice(0, 33) + '_' + h.toString(16).padStart(6, '0').slice(0, 6);
}

/** 删除或更换服务器时，清掉以前对它的“总是允许”；禁止的保留。名称过长被截断时按前缀匹配，宁可多问一次。 */
export function forgetModes(server: string, modes: Record<string, string>) {
  const prefix = exposedName(server, '').slice(0, 33);
  for (const k of Object.keys(modes)) if (modes[k] === 'allow' && k.startsWith(prefix)) delete modes[k];
}

export let runtimeDir: string | undefined;
export const setRuntimeDir = (d: string) => { runtimeDir = d || undefined; };

export function findOnPath(cmd: string): string | undefined {
  if (path.isAbsolute(cmd)) return fs.existsSync(cmd) ? cmd : undefined;
  const isWin = process.platform === 'win32';
  const exts = path.extname(cmd) || !isWin ? [''] : (process.env.PATHEXT ?? '.EXE;.CMD;.BAT').split(';');
  const dirs = (process.env.PATH ?? '').split(path.delimiter);
  if (!isWin) dirs.push('/opt/homebrew/bin', '/usr/local/bin', '/usr/bin', '/bin');
  for (const dir of dirs) {
    for (const ext of exts) {
      const p = path.join(dir.trim().replace(/^"|"$/g, ''), cmd + ext.toLowerCase());
      if (dir && fs.existsSync(p)) return p;
    }
  }
  return undefined;
}

/** 优先用本机已有的命令；npx / uvx 缺失时尝试托管运行时目录里的 bun / uv。 */
export function resolveCommand(command: string, args: string[]): { command: string; args: string[] } {
  if (findOnPath(command)) return { command, args };
  const isWin = process.platform === 'win32';
  const bare = path.basename(command).replace(/\.(cmd|exe|bat)$/i, '').toLowerCase();
  const managed = (exe: string) => (runtimeDir && fs.existsSync(path.join(runtimeDir, exe)) ? path.join(runtimeDir, exe) : undefined);
  const bunBin = managed(isWin ? 'bun.exe' : 'bun');
  const uvBin = managed(isWin ? 'uv.exe' : 'uv');
  if (bare === 'npx' && bunBin) return { command: bunBin, args: ['x', ...args.filter(a => a !== '-y' && a !== '--yes')] };
  if (bare === 'uvx' && uvBin) return { command: uvBin, args: ['tool', 'run', ...args] };
  throw new Error(
    bare === 'npx' || bare === 'node' ? tr('找不到 npx，请先安装 Node.js（https://nodejs.org）')
      : bare === 'uvx' || bare === 'uv' ? tr('找不到 uvx，请先安装 uv（https://docs.astral.sh/uv/）')
        : tr('找不到命令：{0}', command),
  );
}

interface Running { config: McpServerConfig; client: Client; tools: McpToolInfo[] }

export class McpHost {
  private running = new Map<string, Running>();
  private errors = new Map<string, string>();
  private chain: Promise<unknown> = Promise.resolve();
  onChange: () => void = () => {};

  get tools(): McpToolInfo[] { return [...this.running.values()].flatMap(r => r.tools); }
  isRunning = (name: string) => this.running.has(name);
  errorOf = (name: string) => this.errors.get(name);
  toolsOf = (name: string) => this.running.get(name)?.tools ?? [];

  private serial<T>(f: () => Promise<T>): Promise<T> {
    const next = this.chain.then(f, f);
    this.chain = next.catch(() => {});
    return next;
  }

  /** 启动（或重启）服务器并读取工具列表。 */
  start(cfg: McpServerConfig): Promise<McpToolInfo[]> {
    return this.serial(async () => {
      await this.stopCore(cfg.name);
      try {
        const { command, args } = resolveCommand(cfg.command, cfg.args);
        const transport = new StdioClientTransport({ command, args, env: { ...cfg.env }, cwd: cfg.cwd || undefined, stderr: 'ignore' });
        const client = new Client({ name: 'lunaris-desktop', version: '0.2.0' });
        // npx 首次需要下载包，给 60 秒
        await client.connect(transport, { timeout: 60_000 });
        const listed = await client.listTools(undefined, { timeout: 30_000 });
        const tools = listed.tools.map<McpToolInfo>(t => ({
          server: cfg.name, toolName: t.name, exposedName: exposedName(cfg.name, t.name),
          description: t.description ?? '', inputSchema: t.inputSchema as Record<string, unknown>,
        }));
        this.running.set(cfg.name, { config: cfg, client, tools });
        this.errors.delete(cfg.name);
        this.onChange();
        return tools;
      } catch (e) {
        const msg = e instanceof Error ? e.message : String(e);
        this.errors.set(cfg.name, msg);
        this.onChange();
        throw new Error(tr('无法启动 MCP 服务器「{0}」：{1}', cfg.name, msg));
      }
    });
  }

  stop(name: string): Promise<void> {
    return this.serial(async () => { await this.stopCore(name); this.onChange(); });
  }

  private async stopCore(name: string) {
    const r = this.running.get(name);
    this.running.delete(name);
    this.errors.delete(name);
    if (r) await r.client.close().catch(() => {});
  }

  async call(tool: McpToolInfo, args: Record<string, unknown>, signal: AbortSignal): Promise<Outcome> {
    const r = this.running.get(tool.server);
    if (!r) return { ok: false, text: tr('MCP 服务器「{0}」未运行', tool.server) };
    const res = await r.client.callTool({ name: tool.toolName, arguments: args }, undefined, { signal, timeout: 280_000 });
    const content = (res.content as Array<{ type: string; text?: string; uri?: string }> | undefined) ?? [];
    const text = content
      .map(b => (b.type === 'text' ? b.text ?? '' : b.type === 'image' ? '[图片]' : b.type === 'audio' ? '[音频]' : b.type === 'resource_link' ? `[资源] ${b.uri}` : `[${b.type}]`))
      .join('\n');
    const out = clip(text || (res.structuredContent ? JSON.stringify(res.structuredContent) : ''));
    return { ok: res.isError !== true, text: out };
  }

  async dispose() {
    const all = [...this.running.values()];
    this.running.clear();
    await Promise.all(all.map(r => r.client.close().catch(() => {})));
  }
}
