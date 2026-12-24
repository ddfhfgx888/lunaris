// 本地 Agent 的公共类型。协议见仓库 api/ws.md。
import type { RemoteConfig, RemoteOrigin } from './remote.ts';

export type Mode = 'allow' | 'ask' | 'deny';

export interface Policy {
  roots: string[];
  modes: Record<string, Mode>;
  enabled: boolean;
  /** 远程控制（默认关）；旧的配置文件里没有这一项 */
  remote?: RemoteConfig;
}

export interface ToolSpec {
  name: string;
  description: string;
  inputSchema: Record<string, unknown>;
  /** 写入、删除、执行类：默认“询问” */
  mutating: boolean;
  label: string;
}

export interface Outcome {
  ok: boolean;
  text: string;
}

export type ConfirmKind = 'text' | 'command' | 'diff' | 'access';

export interface ConfirmRequest {
  title: string;
  detail: string;
  kind: ConfirmKind;
  /** 高风险：即使设为“允许”或 Turbo 模式也每次确认，且不提供“总是允许” */
  alwaysAsk?: boolean;
  /** 高风险原因说明（显示在确认卡上） */
  riskReason?: string;
  /** 自定义“总是允许 / 永久授权”复选框文案 */
  alwaysLabel?: string;
}

export type ConfirmAnswer = 'deny' | 'once' | 'always';

export interface CallPolicy {
  mode?: 'plan' | 'ask' | 'auto' | 'turbo';
  confirmAt?: string;
  forceConfirm?: boolean;
  reason?: string;
  untrustedSeen?: boolean;
}

export interface ToolCall {
  id: string;
  tool: string;
  args: Record<string, unknown>;
  /** 调用来源：origin.remote=true 表示不是这台电脑上的界面发起的，必须套用远程策略 */
  origin?: RemoteOrigin;
  /** 服务端下发的模式策略（plan / ask / auto / turbo） */
  policy?: CallPolicy;
  /** 毫秒时间戳，过了就不再执行 */
  deadline?: number;
}

export interface LogEntry {
  at: number;
  callId: string;
  tool: string;
  summary: string;
  status: 'ok' | 'error' | 'denied';
  output: string;
  /** 远程调用：发起端名称（本机自用没有这一项） */
  remote?: string;
}

export type Confirmer = (call: ToolCall, spec: ToolSpec, req: ConfirmRequest, signal: AbortSignal) => Promise<ConfirmAnswer>;

export class PolicyError extends Error {}
