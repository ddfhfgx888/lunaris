// 从 design-tokens/tokens.json 生成 Web / Compose 三端主题与动效令牌文件
import { readFileSync, writeFileSync, mkdirSync } from 'node:fs';
import { dirname, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = resolve(dirname(fileURLToPath(import.meta.url)), '..');
const t = JSON.parse(readFileSync(resolve(root, 'design-tokens/tokens.json'), 'utf8'));
const arg = process.argv[2];
const targets = arg === 'web' ? ['web'] : arg === 'android' ? ['android'] : ['web', 'android'];
const out = (rel, text) => {
  const target = rel.startsWith('android') ? 'android' : rel.startsWith('windows') ? 'windows' : 'web';
  if (!targets.includes(target)) return;
  const p = resolve(root, rel);
  mkdirSync(dirname(p), { recursive: true });
  writeFileSync(p, text);
  console.log('wrote', rel);
};
const HEADER = '自动生成，请勿手改：运行 `task tokens`';

// ---------- 颜色解析 ----------
function parse(c) {
  if (c.startsWith('#')) {
    const h = c.slice(1);
    return { r: parseInt(h.slice(0, 2), 16), g: parseInt(h.slice(2, 4), 16), b: parseInt(h.slice(4, 6), 16), a: 255 };
  }
  const m = c.match(/rgba?\(([^)]+)\)/).slice(1)[0].split(',').map(s => parseFloat(s));
  return { r: m[0], g: m[1], b: m[2], a: Math.round((m[3] ?? 1) * 255) };
}
const hex2 = n => Math.round(n).toString(16).padStart(2, '0').toUpperCase();
const argb = c => { const p = parse(c); return hex2(p.a) + hex2(p.r) + hex2(p.g) + hex2(p.b); };
const camel = s => s.replace(/-(\w)/g, (_, c) => c.toUpperCase());

// ---------- Web / Windows CSS（浅色用白/灰对标 Claude 网页与桌面，Android 使用更浅的灰色）----------
const colors = Object.entries(t.color);
const cssVars = mode => colors.flatMap(([k, v]) => {
  const lines = [`  --lx-${k}: ${mode === 'light' ? (v.webLight ?? v.light) : v[mode]};`];
  if (k === 'danger') {
    if (mode === 'light') lines.push('  /* 管理后台里的红色文字：深色下更亮，保证 4.5:1 */');
    lines.push(`  --lx-danger-text: ${mode === 'light' ? v.light : '#FF8A7E'};`);
  }
  return lines;
}).join('\n');
const easings = Object.entries(t.motion.easing ?? {});
const durations = Object.entries(t.motion.duration ?? {});
const css = `/* ${HEADER} */
:root {
${cssVars('light')}
${Object.entries(t.blur).map(([k, v]) => `  --lx-blur-${k}: ${v}px;`).join('\n')}
${Object.entries(t.radius).map(([k, v]) => `  --lx-radius-${k}: ${v}px;`).join('\n')}
${Object.entries(t.space).map(([k, v]) => `  --lx-space-${k}: ${v}px;`).join('\n')}
${Object.entries(t.font.size).map(([k, v]) => `  --lx-font-${k}: ${v / 16}rem;`).join('\n')}
  --lx-font-sans: ${t.font.sans};
  --lx-font-mono: ${t.font.mono};
  --lx-font-serif: ${t.font.serif};
${Object.entries(t.font.weight).map(([k, v]) => `  --lx-weight-${k}: ${v};`).join('\n')}
${easings.map(([k, v]) => `  --lx-ease-${k}: cubic-bezier(${v.join(', ')});`).join('\n')}
${durations.map(([k, v]) => `  --lx-dur-${k}: ${v}ms;`).join('\n')}
  --lx-press-scale: ${t.motion.press.scale};
  --lx-chat-max: ${t.layout.chatMaxWidth}px;
  --lx-sidebar-w: ${t.layout.sidebarWidth}px;
  --lx-composer-max: ${t.layout.composerMaxWidth}px;
  --lx-page-max: ${t.layout.pageMaxWidth}px;
}
@media (prefers-color-scheme: dark) {
  :root:not([data-theme="light"]) {
${cssVars('dark')}
  }
}
:root[data-theme="dark"] {
${cssVars('dark')}
}
`;
out('packages/ui/src/styles/tokens.css', css);

// ---------- Android Compose ----------
const kt = mode => colors.map(([k, v]) => `    val ${camel(k)} = Color(0x${argb((mode === 'light' ? v.androidLight : v.androidDark) ?? v[mode])})`).join('\n');
out('android/app/src/main/java/app/lunaris/ui/theme/Tokens.kt', `// ${HEADER}
package app.lunaris.ui.theme

import androidx.compose.animation.core.CubicBezierEasing
import androidx.compose.ui.graphics.Color

object LightTokens {
${kt('light')}
}

object DarkTokens {
${kt('dark')}
}

object Radius {
${Object.entries(t.radius).map(([k, v]) => `    const val ${camel(k)} = ${v}`).join('\n')}
}

object Motion {
    const val defaultDuration = ${t.motion.default.duration}f
    const val defaultBounce = ${t.motion.default.bounce}f
    const val gestureDuration = ${t.motion.gesture.duration}f
    const val gestureBounce = ${t.motion.gesture.bounce}f
    const val pressScale = ${t.motion.press.scale}f
${durations.map(([k, v]) => `    const val dur${camel(k).replace(/^\w/, c => c.toUpperCase())} = ${v}`).join('\n')}
${easings.map(([k, v]) => `    val ease${camel(k).replace(/^\w/, c => c.toUpperCase())} = CubicBezierEasing(${v.map(x => `${x}f`).join(', ')})`).join('\n')}
}
`);
