// 数学公式预处理（配合 remark-math / rehype-katex）：
//  - 把 \( … \) 写法转成 $…$、\[ … \] 转成 $$…$$（remark-math 只认美元符号）；
//  - 像金额的 $5、$1,200、"$5 和 $10" 转义成 \$，避免被误认为公式，同时保留 "$1 + 2 = 3$"、"$90^\circ$" 等数字开头的行内公式；
//  - 流式输出时，没闭合的 $$ / \[ 先当普通文字显示，等闭合后再渲染，避免整段变成红色错误或来回闪烁。
// 代码块（``` / ~~~）与行内代码（`…`）里的内容原样保留。

const FENCE = /^ {0,3}(`{3,}|~{3,})/;

/** 把文本按代码块 / 行内代码切开，只对代码以外的部分调用 fn。 */
function mapOutsideCode(text: string, fn: (s: string) => string): string {
  const lines = text.split('\n');
  const out: string[] = [];
  let buf: string[] = [];
  let fence = '';
  const flush = () => { if (buf.length) { out.push(mapInline(buf.join('\n'), fn)); buf = []; } };
  for (const line of lines) {
    const m = FENCE.exec(line);
    if (fence) {
      out.push(line);
      if (m && m[1][0] === fence[0] && m[1].length >= fence.length && line.trim() === m[1]) fence = '';
      continue;
    }
    if (m) { flush(); fence = m[1]; out.push(line); continue; }
    buf.push(line);
  }
  flush();
  return out.join('\n');
}

function mapInline(s: string, fn: (s: string) => string): string {
  // 行内代码：`…` / ``…``
  const parts = s.split(/(`+[^`]*?`+)/g);
  return parts.map((p, i) => (i % 2 === 1 ? p : fn(p))).join('');
}

const CURRENCY_HEAD = /^\d[\d,]*(?:\.\d+)?(?:\s*(?:[kKmMbB万亿元]|美元|USD|dollars?))?(?:[\s,，。.;；:：!！?？)）、]|$)/;
const CJK_RE = /[\u4e00-\u9fff]/;

function isLikelyInlineMath(body: string): boolean {
  if (!body || /^\s/.test(body) || /\s$/.test(body)) return false;
  const hasMath = /[\\^_=+\-*/<>(){}]/.test(body);
  const hasLatin = /[A-Za-z]/.test(body);
  if (/^\d/.test(body)) {
    if (CJK_RE.test(body) && !hasMath) return false;
    return hasMath || hasLatin;
  }
  if (!hasMath && !hasLatin) return false;
  if (CJK_RE.test(body) && !/[\\=^_]/.test(body)) return false;
  return true;
}

/** 逐行扫描美元符号：合法行内公式（含 $1 + 2 = 3$）原样保留，真正货币金额（$5、$1,200、$5 和 $10）转义为 \$。 */
function escapeCurrencyDollars(text: string): string {
  return text.split('\n').map(line => {
    if (!line.includes('$')) return line;
    let out = '';
    let i = 0;
    while (i < line.length) {
      if (line[i] === '\\' && i + 1 < line.length) {
        out += line[i] + line[i + 1];
        i += 2;
        continue;
      }
      if (line[i] === '$') {
        // 块级或双美元 $$ 原样保留
        if (line[i + 1] === '$') {
          let j = i + 2;
          while (j < line.length && line[j] === '$') j++;
          out += line.slice(i, j);
          i = j;
          continue;
        }
        // 查找同行下一个未转义单 $
        let close = -1;
        for (let j = i + 1; j < line.length; j++) {
          if (line[j] === '\\') { j++; continue; }
          if (line[j] === '$') {
            if (line[j + 1] === '$') break;
            close = j;
            break;
          }
        }
        const prev = i > 0 ? line[i - 1] : '';
        if (close > i + 1 && !/\w/.test(prev) && isLikelyInlineMath(line.slice(i + 1, close))) {
          out += line.slice(i, close + 1);
          i = close + 1;
          continue;
        }
        if (!/\w/.test(prev) && CURRENCY_HEAD.test(line.slice(i + 1))) {
          out += '\\$';
          i++;
          continue;
        }
      }
      out += line[i];
      i++;
    }
    return out;
  }).join('\n');
}

export function prepareMath(text: string, streaming = false): string {
  if (!text.includes('$') && !text.includes('\\(') && !text.includes('\\[')) return text;
  let res = mapOutsideCode(text, s => escapeCurrencyDollars(
    s
      .replace(/\\\[([\s\S]+?)\\\]/g, (_all: string, m: string, at: number, src: string) =>
        // 独占一行开头的 \[ 转成块级（$$ 单独成行），行中间的按行内公式
        at === 0 || src[at - 1] === '\n' ? `$$\n${m.trim()}\n$$` : `$$${m}$$`)
      .replace(/\\\(([\s\S]+?)\\\)/g, (_, m: string) => `$${m.trim()}$`),
  ));
  if (streaming) {
    // 还没闭合的块级公式：把最后一个开头的 $$（或 \[）转义，先按文字显示
    res = mapOutsideCode(res, s => {
      // 块级公式的围栏：行首（可缩进）的 $$，且同一行后面没有另一个 $$（同一行 $$…$$ 是行内公式）
      const lines = s.split('\n');
      const fences: number[] = [];
      lines.forEach((l, i) => { const t = l.trimStart(); if (t.startsWith('$$') && !t.slice(2).includes('$$')) fences.push(i); });
      if (fences.length % 2 === 1) {
        const i = fences[fences.length - 1];
        lines[i] = lines[i].replace('$$', '\\$\\$');
        s = lines.join('\n');
      }
      const open = s.lastIndexOf('\\[');
      if (open >= 0 && s.indexOf('\\]', open) < 0) s = s.slice(0, open) + '\\\\[' + s.slice(open + 2);
      return s;
    });
  }
  return res;
}
