// 构建：界面（Vite，依赖来自仓库根目录）+ 主进程与预加载脚本（esbuild）。
import { spawnSync } from 'node:child_process';
import path from 'node:path';

const root = path.resolve(import.meta.dirname, '..');
const vite = path.resolve(root, '..', '..', 'node_modules', 'vite', 'bin', 'vite.js');
const r = spawnSync(process.execPath, [vite, 'build'], { cwd: root, stdio: 'inherit' });
if (r.status !== 0) process.exit(r.status ?? 1);
await import('./build-electron.mjs');
