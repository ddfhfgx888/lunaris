#!/usr/bin/env node
// 检查网页 / 桌面端（packages/ui）的多语言：npm run i18n:check
//   1. 每个 tr('…') 的中文键在 en.json 里都有译文，占位符一致；
//   2. 没有漏包 tr() 的中文界面文案（确需保留中文时在该行写 i18n-ignore）。
// --dump 打印缺译文的键。
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { parseAst } from 'rolldown/parseAst';

const root = path.join(path.dirname(fileURLToPath(import.meta.url)), '..', 'packages', 'ui', 'src');
const HAN = /[\u4e00-\u9fff]/;
const MATCHERS = new Set(['includes', 'startsWith', 'endsWith', 'indexOf', 'split', 'test', 'match', 'has', 'get', 'localeCompare', 'search']);

const files = [];
(function walk(d) {
  for (const e of fs.readdirSync(d, { withFileTypes: true })) {
    const p = path.join(d, e.name);
    if (e.isDirectory()) { if (e.name !== 'i18n') walk(p); }
    else if (/\.tsx?$/.test(e.name) && !/\.(test|d)\.tsx?$/.test(e.name)) files.push(p);
  }
})(root);

// Windows / macOS 桌面端：界面部分（src）与网页共用 en.json；主进程（electron）有自己的字典。
const desktop = path.join(root, '..', '..', '..', 'windows', 'desktop');
for (const f of fs.readdirSync(path.join(desktop, 'src'))) if (/\.tsx?$/.test(f)) files.push(path.join(desktop, 'src', f));

const keys = new Set();
const bare = [];
for (const file of files) {
  const src = fs.readFileSync(file, 'utf8');
  if (!HAN.test(src)) continue;
  const lines = src.split('\n');
  const rel = path.relative(root, file).replace(/\\/g, '/');
  const report = node => {
    const line = src.slice(0, node.start).split('\n').length;
    if (!lines[line - 1].includes('i18n-ignore')) bare.push(`${rel}:${line} ${src.slice(node.start, node.end).trim().slice(0, 60)}`);
  };
  const visit = (n, parent) => {
    if (n.type.startsWith('TSLiteral') || n.type === 'TSInterfaceDeclaration' || n.type === 'TSTypeAliasDeclaration') return;
    if (n.type === 'CallExpression' && n.callee.name === 'tr' && n.arguments[0]?.type === 'Literal') {
      keys.add(n.arguments[0].value);
      n.arguments.slice(1).forEach(a => visit(a, n));
      return;
    }
    if (n.type === 'JSXText') { if (HAN.test(n.value)) report(n); return; }
    const text = n.type === 'Literal' && typeof n.value === 'string' ? n.value
      : n.type === 'TemplateElement' ? n.value.cooked ?? '' : '';
    if (HAN.test(text)) {
      const exempt = (parent.type === 'Property' && parent.key === n)
        || (parent.type === 'BinaryExpression' && /^([!=]==?|in)$/.test(parent.operator))
        || parent.type === 'SwitchCase'
        || (parent.type === 'CallExpression' && MATCHERS.has(parent.callee.property?.name));
      if (!exempt) report(n);
      return;
    }
    for (const k of Object.keys(n)) {
      const v = n[k];
      if (Array.isArray(v)) v.forEach(x => x && typeof x.type === 'string' && visit(x, n));
      else if (v && typeof v.type === 'string') visit(v, n);
    }
  };
  visit(parseAst(src, { lang: file.endsWith('x') ? 'tsx' : 'ts' }, file), { type: 'Root' });
}

const LANG_FILES = ['en', 'zh-TW', 'ja', 'ko', 'fr', 'de', 'es'];
const holes = s => [...s.matchAll(/(?<!\{)\{(?:\d+|[a-zA-Z_][a-zA-Z0-9_]*)\}(?!\})/g)].map(m => m[0]).sort().join();
const dicts = Object.fromEntries(LANG_FILES.map(l => [l, JSON.parse(fs.readFileSync(path.join(root, 'i18n', `${l}.json`), 'utf8'))]));
const en = dicts.en;
const missing = [...keys].filter(k => typeof en[k] !== 'string'); // 空字符串是有意的：如中文量词“个”英文不写
const broken = [...keys].filter(k => en[k] && holes(k) !== holes(en[k]));
const extraIssues = [];
for (const l of LANG_FILES.slice(1)) {
  const d = dicts[l];
  let m = 0, b = 0;
  for (const k of keys) {
    if (typeof d[k] !== 'string') m++;
    else if (d[k] && holes(k) !== holes(d[k])) b++;
  }
  if (m || b) extraIssues.push(`${l}(缺 ${m}, 占位符 ${b})`);
}

// 主进程：只核对已用 tr() 的键（给模型看的提示词保持中文，不要求包裹）
const mainEn = JSON.parse(fs.readFileSync(path.join(desktop, 'electron', 'i18n.en.json'), 'utf8'));
(function walk(d) {
  for (const e of fs.readdirSync(d, { withFileTypes: true })) {
    const p = path.join(d, e.name);
    if (e.isDirectory()) { walk(p); continue; }
    if (!e.name.endsWith('.ts') || e.name.includes('.test.')) continue;
    for (const m of fs.readFileSync(p, 'utf8').matchAll(/\btr\('((?:[^'\\]|\\.)*)'/g)) {
      const k = m[1].replace(/\\(.)/g, (_, c) => (c === 'n' ? '\n' : c));
      if (!mainEn[k]) { keys.add(k); }
    }
  }
})(path.join(desktop, 'electron'));

if (process.argv.includes('--dump')) {
  missing.forEach((k, i) => console.log(`${i}\t${JSON.stringify(k).slice(1, -1)}`));
} else {
  console.log(`i18n: ${keys.size} 条文案，${LANG_FILES.length} 种非简中语言，缺英文 ${missing.length}，占位符不一致 ${broken.length}，未包裹 ${bare.length}${extraIssues.length ? '，其它语种异常: ' + extraIssues.join(', ') : ''}`);
  missing.slice(0, 20).forEach(k => console.log('  缺译文:', JSON.stringify(k)));
  broken.slice(0, 20).forEach(k => console.log('  占位符:', JSON.stringify(k), '->', JSON.stringify(en[k])));
  bare.slice(0, 40).forEach(k => console.log('  未包裹:', k));
  process.exitCode = missing.length || broken.length || bare.length || extraIssues.length ? 1 : 0;
}
