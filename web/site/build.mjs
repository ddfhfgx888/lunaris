// 官网的静态构建：把 pages.mjs 里的页面写成 HTML，连同样式、脚本、图片和字体放进 <out>。
// `npm run build` 会自动调用（见 ../vite.config.ts）；只改官网时可以单独运行：node web/site/build.mjs
import { createHash } from 'node:crypto';
import { existsSync, cpSync, mkdirSync, readdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { LANGS, PAGES, renderPage } from './pages.mjs';

const src = dirname(fileURLToPath(import.meta.url));
const FILES = ['inter.woff2', 'OFL-Inter.txt', 'mark.svg'];

export function buildSite(out = join(src, '..', 'dist', 'site')) {
  rmSync(out, { recursive: true, force: true });
  const assets = join(out, 'site-assets');
  mkdirSync(assets, { recursive: true });
  for (const file of ['install.sh', 'install.ps1']) cpSync(join(src, '../../cli', file), join(out, file));
  const native = join(src, '../../cli/native');
  if (existsSync(native)) {
    const files = readdirSync(native).filter(n => /^(lunaris|opencode)-(darwin|linux|windows)-(amd64|arm64)(\.exe)?$/.test(n));
    const dest = join(out, 'download/cli');
    mkdirSync(dest, { recursive: true });
    const sums = files.map(n => {
      cpSync(join(native, n), join(dest, n));
      return createHash('sha256').update(readFileSync(join(native, n))).digest('hex') + '  ' + n;
    });
    writeFileSync(join(dest, 'SHA256SUMS'), sums.join('\n') + '\n');
    cpSync(join(src, '../../cli/OpenCode-LICENSE.txt'), join(dest, 'OpenCode-LICENSE.txt'));
  }
  const hash = new Map();
  const put = (name, data) => {
    mkdirSync(dirname(join(assets, name)), { recursive: true });
    writeFileSync(join(assets, name), data);
    hash.set(name, createHash('sha256').update(data).digest('hex').slice(0, 10));
  };
  // 引用地址带内容哈希，服务端据此长期缓存
  const asset = name => {
    if (!hash.has(name)) throw new Error(`官网引用了不存在的文件：${name}`);
    return `/site-assets/${name}?v=${hash.get(name)}`;
  };
  const link = text => text.replace(/asset\(([^)]+)\)/g, (_, name) => asset(name));

  for (const f of FILES) put(f, readFileSync(join(src, f)));
  for (const f of readdirSync(join(src, 'img'))) put(`img/${f}`, readFileSync(join(src, 'img', f)));
  put('site.css', link(readFileSync(join(src, 'site.css'), 'utf8')));
  put('site.js', readFileSync(join(src, 'site.js')));

  let n = 0;
  for (const lang of LANGS) for (const page of PAGES) {
    const dir = join(out, lang === 'en' ? 'en' : '', page.path);
    mkdirSync(dir, { recursive: true });
    writeFileSync(join(dir, 'index.html'), renderPage(page, lang, asset));
    n++;
  }
  return n;
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) console.log(`官网：${buildSite()} 个页面 → web/dist/site`);
