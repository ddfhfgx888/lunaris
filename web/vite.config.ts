import { defineConfig } from 'vite';
import { execSync } from 'node:child_process';
import react from '@vitejs/plugin-react';
import tailwindcss from '@tailwindcss/vite';
import { buildSite } from './site/build.mjs';

// 构建标识：git 短提交号（工作区有改动加 +）+ 构建时间；取不到 git 时只用时间戳。显示在 设置 页底部，用来确认看到的是最新构建。
const stamp = new Date().toISOString().slice(0, 16).replace('T', ' ') + ' UTC';
function buildId() {
  try {
    const sha = execSync('git rev-parse --short HEAD', { stdio: ['ignore', 'pipe', 'ignore'] }).toString().trim();
    const dirty = execSync('git status --porcelain --untracked-files=no', { stdio: ['ignore', 'pipe', 'ignore'] }).toString().trim() ? '+' : '';
    if (sha) return `${sha}${dirty} · ${stamp}`;
  } catch { /* 没有 git */ }
  return stamp;
}

export default defineConfig(({ command }) => ({
  base: command === 'build' ? (process.env.VITE_BASE || '/app/') : '/',
  plugins: [react(), tailwindcss(), { name: 'site', apply: 'build', closeBundle: () => { buildSite(); } }], // 官网一起构建到 dist/site
  define: { __BUILD_ID__: JSON.stringify(buildId()) },
  server: { proxy: { '/api': 'http://127.0.0.1:8080' } },
}));
