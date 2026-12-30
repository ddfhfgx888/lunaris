// 电子表格工坊的公式计算：=SUM / =AVG / =MIN / =MAX 与四则运算。
export const COLS = ['A', 'B', 'C', 'D', 'E', 'F', 'G', 'H', 'I', 'J'];

class Cycle extends Error {}

/** 算出一个单元格要显示的内容；自己引用自己（含绕一圈回来）显示 #CYCLE，不会卡死页面 */
export function evalFormula(expr: string, cells: Record<string, string>): string {
  const busy = new Set<string>();
  const done = new Map<string, number>();
  const numOf = (ref: string): number => {
    const had = done.get(ref);
    if (had !== undefined) return had;
    if (busy.has(ref)) throw new Cycle();
    busy.add(ref);
    const v = cells[ref] ?? '';
    const n = parseFloat(v.trim().startsWith('=') ? calc(v) : v);
    busy.delete(ref);
    const out = Number.isFinite(n) ? n : 0;
    done.set(ref, out);
    return out;
  };
  const round = (n: number) => String(Number(n.toFixed(4)));
  function calc(text: string): string {
    const raw = text.trim();
    if (!raw.startsWith('=')) return raw;
    const body = raw.slice(1).trim().toUpperCase();
    const range = body.match(/^(SUM|AVG|AVERAGE|MIN|MAX)\(([A-J])(\d+):([A-J])(\d+)\)$/);
    if (range) {
      const [, fn, c1, r1, c2, r2] = range;
      const ci1 = COLS.indexOf(c1), ci2 = COLS.indexOf(c2);
      const ri1 = Number(r1), ri2 = Number(r2);
      if (Math.max(ri1, ri2) > 1000) return '#ERR';
      const vals: number[] = [];
      for (let ci = Math.min(ci1, ci2); ci <= Math.max(ci1, ci2); ci++) {
        for (let ri = Math.min(ri1, ri2); ri <= Math.max(ri1, ri2); ri++) vals.push(numOf(`${COLS[ci]}${ri}`));
      }
      const sum = vals.reduce((a, b) => a + b, 0);
      if (fn === 'SUM') return round(sum);
      if (fn === 'MIN') return String(Math.min(...vals));
      if (fn === 'MAX') return String(Math.max(...vals));
      return round(sum / vals.length);
    }
// 零 unsafe-eval 的递归下降四则运算解析器，兼容严格 CSP 环境
function evalArithmetic(src: string): number {
  let i = 0;
  const skip = () => { while (i < src.length && /\s/.test(src[i])) i++; };
  const parseExpr = (): number => {
    let v = parseTerm();
    for (;;) {
      skip();
      if (src[i] === '+') { i++; v += parseTerm(); }
      else if (src[i] === '-') { i++; v -= parseTerm(); }
      else break;
    }
    return v;
  };
  const parseTerm = (): number => {
    let v = parseUnary();
    for (;;) {
      skip();
      if (src[i] === '*') { i++; v *= parseUnary(); }
      else if (src[i] === '/') { i++; v /= parseUnary(); }
      else break;
    }
    return v;
  };
  const parseUnary = (): number => {
    skip();
    if (src[i] === '+') { i++; return parseUnary(); }
    if (src[i] === '-') { i++; return -parseUnary(); }
    return parsePrimary();
  };
  const parsePrimary = (): number => {
    skip();
    if (src[i] === '(') {
      i++;
      const v = parseExpr();
      skip();
      if (src[i] !== ')') throw new Error('missing )');
      i++;
      return v;
    }
    const start = i;
    while (i < src.length && /[0-9.]/.test(src[i])) i++;
    if (i === start) throw new Error('expected number');
    const n = Number(src.slice(start, i));
    if (!Number.isFinite(n)) throw new Error('bad number');
    return n;
  };
  const val = parseExpr();
  skip();
  if (i !== src.length) throw new Error('trailing tokens');
  return val;
}

    // 引用到负数时加括号，避免 =5-A1 变成 5--3
    const replaced = body.replace(/\b([A-J])(\d+)\b/g, (_, col, row) => `(${numOf(`${col}${row}`)})`);
    if (/^[0-9+\-*/().\s]+$/.test(replaced)) {
      try {
        const val = evalArithmetic(replaced);
        if (Number.isFinite(val)) return round(val);
      } catch { /* 写法有误 */ }
    }
    return '#ERR';
  }
  try { return calc(expr); } catch (e) { if (e instanceof Cycle) return '#CYCLE'; throw e; }
}
