// 高级编码（Pi）接入的公共类型。整个 electron/pi 目录不依赖 Electron，方便单测；Electron 相关的部分由 main.ts 通过 EngineDeps 注入。

export interface PiRuntime {
  /** 用来跑 Pi 的可执行文件：Electron 本身（配合 ELECTRON_RUN_AS_NODE）或一个 node.exe */
  exec: string;
  /** exec 是 Electron 时需要设 ELECTRON_RUN_AS_NODE=1（启动器会在 Pi 起任何子进程之前把它删掉，免得影响模型运行的命令） */
  execIsElectron: boolean;
  /** 我们自带的启动器（.mjs）：清理环境后加载 Pi 的 cli.js */
  launcher: string;
  /** Pi 的入口（package.json 的 bin：dist/bundle/cli.js） */
  cli: string;
  /** 权限扩展 lunaris-guard.ts */
  guard: string;
}

export interface EngineDeps {
  /** 服务器地址（https://host，不带 /api/v1） */
  origin(): string;
  /** 带登录态的 /api/v1 请求（主进程的 Api：自动刷新登录令牌） */
  authed(method: string, path: string, body?: unknown): Promise<{ status: number; json: any }>;
  /** 不带登录态的原始请求（转发给 /v1、刷新代理令牌）；应用里是 net.fetch，测试里是全局 fetch */
  fetch(url: string, init?: RequestInit): Promise<Response>;
  runtime(): PiRuntime | null;
  /** <userData>/agent：Pi 的配置与会话目录放在这里，不碰用户自己的 ~/.pi */
  dataDir(): string;
  deviceId(): string | undefined;
  clientName: string;
  /** 这个目录是不是用户已授权的文件夹（或其子目录） */
  isRootAuthorized(dir: string): boolean;
  log?(...args: unknown[]): void;
}

export type Permission = 'ask' | 'auto' | 'turbo' | 'plan';

export interface SubtaskRequest {
  task: string;
  cwd: string;
  permission: Permission;
  model?: string;
  effort?: string;
  /** 关联的项目子线程 ID（传入时，跑完后自动把完整消息与步骤写回该子线程） */
  threadId?: string;
  title?: string;
  /** 可选自定义确认回调（用于本机子线程在 ask 档或高危操作时弹出桌面端确认框） */
  onConfirm?: (ask: ConfirmAsk) => Promise<boolean>;
}

export interface ChatInfo {
  id: string;
  engine: string;
  environment: string;
  dir: string;
  permission: Permission;
}

export interface ModelInfo { id: string; name: string; reasoning: boolean; contextWindow?: number; maxTokens?: number }

export interface TurnResult {
  status: 'done' | 'error' | 'stopped';
  error: string;
  text: string;
  reasoning: string;
  steps: Array<{ id: string; name: string; args: unknown; summary: string; error?: string; output?: string }>;
  inputTokens: number;
  outputTokens: number;
}

export interface ConfirmAsk { callId: string; name: string; label: string; args: unknown }
