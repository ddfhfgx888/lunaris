// 把主进程和预加载脚本打成 CommonJS（Electron 的 preload 需要）。
import { build } from 'esbuild';

const server = process.env.LUNARIS_BUILD_SERVER;
if (server && (new URL(server).protocol !== 'https:' || new URL(server).origin !== server)) throw new Error('Expected HTTPS origin');
const common = { define: { 'process.env.LUNARIS_BUILD_SERVER': JSON.stringify(server || '') }, bundle: true, platform: 'node', format: 'cjs', target: 'node22', sourcemap: true, external: ['electron'], logLevel: 'info' };
await build({ ...common, entryPoints: ['electron/main.ts'], outfile: 'dist-electron/main.cjs' });
await build({ ...common, entryPoints: ['electron/preload.ts'], outfile: 'dist-electron/preload.cjs' });
