// 主进程、预加载脚本和渲染进程共用的类型（只含类型，不含运行时代码）。

export type Mode = 'allow' | 'ask' | 'deny';

export interface AppSettings {
  serverUrl: string;
  /** 本机工具开关：开启且本地 Agent 在线时，聊天请求会带上 desktop: true */
  desktopTools: boolean;
  /** 下载 bun / uv 时把 https://github.com 换成这个镜像前缀（国内网络用），留空用官方地址 */
  githubMirror: string;
  /** 自动更新的地址（更新文件所在目录）。留空时用 服务器地址/api/v1/updates/windows */
  updateUrl: string;
  /** 界面偏好（主题、侧边栏、上次选的模型等），由界面包通过 storage 读写 */
  prefs: Record<string, string>;
}

export interface AgentToolInfo { name: string; label: string; description: string; mode: Mode; mutating: boolean }

export interface AgentServerInfo {
  name: string;
  command: string;
  args: string[];
  cwd?: string;
  enabled: boolean;
  envKeys: string[];
  running: boolean;
  error?: string;
  tools: Array<{ name: string; toolName: string; description: string; mode: Mode }>;
}

export interface AgentLogEntry { at: number; callId: string; tool: string; summary: string; status: 'ok' | 'error' | 'denied'; output: string; remote?: string }

export interface RuntimeStatus {
  npx: boolean;
  uvx: boolean;
  bun: 'system' | 'managed' | 'none';
  uv: 'system' | 'managed' | 'none';
}

export interface AgentState {
  runtimes: RuntimeStatus;
  enabled: boolean;
  connection: 'off' | 'connecting' | 'online' | 'retrying';
  registered: number;
  deviceId?: string;
  deviceName: string;
  error?: string;
  roots: string[];
  tools: AgentToolInfo[];
  servers: AgentServerInfo[];
  log: AgentLogEntry[];
  /** 连接协议：2 = 已注册设备；1 = 只能本机自用（设备数量超限时退回） */
  proto: 1 | 2;
  /** 不会自动重连的原因（被解绑、被别处顶掉）；有值时界面提示并给“重新连接” */
  halted?: string;
  remote: {
    enabled: boolean;
    maxMode: 'plan' | 'ask' | 'auto';
    /** 允许远程访问的目录（已授权目录的子集） */
    roots: string[];
    /** 正在执行远程调用的发起端名称；空数组 = 没有 */
    active: string[];
  };
}

export interface ConfirmPayload {
  id: string;
  tool: string;
  label: string;
  title: string;
  detail: string;
  kind: 'text' | 'command' | 'diff' | 'access';
  alwaysAsk: boolean;
  riskReason?: string;
  alwaysLabel?: string;
}

export type ConfirmAnswer = 'deny' | 'once' | 'always';

export interface LocalImportSource {
  id: 'claude_code' | 'antigravity' | 'codex_cli' | 'claude_desktop' | 'chatgpt' | 'grok_build';
  label: string;
  defaultPath: string;
  found: boolean;
  fileCount: number;
}

export interface UpdaterState {
  status: 'idle' | 'checking' | 'available' | 'downloading' | 'downloaded' | 'installing' | 'up_to_date' | 'error' | 'disabled';
  currentVersion: string;
  latestVersion?: string;
  percent?: number;
  notes?: string;
  error?: string;
}

export interface LunarisBridge {
  info(): Promise<{ version: string; platform: string; hostname: string }>;
  /** 启动时一次性取回：设置和登录状态，之后界面里的同步存储读缓存 */
  boot(): Promise<{ settings: AppSettings; signedIn: boolean; userId: string; pageKey: string }>;
  /** 登记一份作品内容，返回只能在隔离框架里打开的预览地址 */
  preview(html: string): Promise<string>;
  settings: { update(patch: Partial<AppSettings>): Promise<AppSettings> };
  prefs: { set(key: string, value: string): void; remove(key: string): void };
  auth: { clear(): Promise<void>; onSignedOut(cb: () => void): () => void };
  /** 第三方登录：系统浏览器授权，返回一次性登录码与 PKCE verifier（或错误码） */
  oauth: { google(provider?: string): Promise<{ code?: string; verifier?: string; error?: string }> };
  openExternal(url: string): Promise<void>;
  /** 在指定位置弹出系统应用菜单（文件 / 编辑 / 视图 / 帮助） */
  appMenu(x: number, y: number): void;
  /** 应用菜单里选了需要界面处理的项 */
  onShellOpen(cb: (what: 'agent' | 'server') => void): () => void;
  window: { setOverlay(color: string, symbol: string): void };
  agent: {
    get(): Promise<AgentState>;
    setEnabled(on: boolean): Promise<void>;
    addRoot(): Promise<void>;
    /** 选一个文件夹并授权，返回路径（取消为 null）；Code 的“本机目录”用 */
    pickFolder(): Promise<string | null>;
    removeRoot(root: string): Promise<void>;
    setRemote(patch: { enabled?: boolean; roots?: string[]; maxMode?: 'plan' | 'ask' | 'auto' }): Promise<void>;
    /** 关掉远程控制并取消在途的远程调用（顶部横条的“停止”） */
    stopRemote(): Promise<void>;
    reconnect(): Promise<void>;
    setMode(tool: string, mode: Mode): Promise<void>;
    mcpAdd(input: { json?: string; form?: { name: string; command: string; args: string[]; env: Record<string, string>; replacing?: string } }): Promise<{ skipped: string[]; errors: string[] }>;
    mcpRemove(name: string): Promise<void>;
    mcpToggle(name: string, on: boolean): Promise<string | null>;
    mcpRestart(name: string): Promise<string | null>;
    /** 下载并安装托管的 bun / uv；返回错误信息，成功返回 null */
    installRuntime(id: 'bun' | 'uv'): Promise<string | null>;
    /** 一键将内嵌的 lunaris 终端命令安装到用户 PATH（免 sudo） */
    installCli(): Promise<{ ok: boolean; path?: string; message: string }>;
    /** 把已启用的技能下载到本机技能目录，返回结果说明 */
    syncSkills(): Promise<string>;
    onRuntimeProgress(cb: (p: { id: 'bun' | 'uv'; text: string }) => void): () => void;
    onState(cb: (s: AgentState) => void): () => void;
    onConfirm(cb: (c: ConfirmPayload) => void): () => void;
    answer(id: string, answer: ConfirmAnswer): void;
  };
  importer: {
    scan(): Promise<LocalImportSource[]>;
    readSource(sourceId: LocalImportSource['id']): Promise<{ source: string; files: { path: string; content: string }[] }>;
    pickFolder(): Promise<{ folder: string; files: { path: string; content: string }[] } | null>;
  };
  updater: {
    get(): Promise<UpdaterState>;
    check(manual?: boolean): Promise<UpdaterState>;
    install(): Promise<void>;
    onState(cb: (s: UpdaterState) => void): () => void;
  };
}
