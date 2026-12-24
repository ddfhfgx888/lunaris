import type { LunarisBridge } from '../electron/bridge.ts';

declare global {
  interface Window { lunaris: LunarisBridge }
}

/** 预加载脚本注入的桥（主进程能力）。 */
export const L: LunarisBridge = window.lunaris;
