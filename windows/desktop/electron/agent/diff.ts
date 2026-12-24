/** 按行比较的简易 diff（LCS），只保留变化附近 context 行，用于确认框。 */
export function unifiedDiff(oldText: string, newText: string, context = 3): string {
  const split = (s: string) => (s.length === 0 ? [] : s.replace(/\r\n/g, '\n').split('\n'));
  const a = split(oldText);
  const b = split(newText);
  if (a.length === 0) return b.map(l => '+ ' + l).join('\n');
  if (a.length * b.length > 4_000_000)
    return `（文件较大，未逐行比较：原 ${a.length} 行 → 新 ${b.length} 行）\n` + b.slice(0, 200).map(l => '+ ' + l).join('\n');
  const dp: Uint32Array[] = Array.from({ length: a.length + 1 }, () => new Uint32Array(b.length + 1));
  for (let i = a.length - 1; i >= 0; i--)
    for (let j = b.length - 1; j >= 0; j--)
      dp[i][j] = a[i] === b[j] ? dp[i + 1][j + 1] + 1 : Math.max(dp[i + 1][j], dp[i][j + 1]);
  const ops: [string, string][] = [];
  let x = 0, y = 0;
  while (x < a.length && y < b.length) {
    if (a[x] === b[y]) { ops.push([' ', a[x]]); x++; y++; }
    else if (dp[x + 1][y] >= dp[x][y + 1]) ops.push(['-', a[x++]]);
    else ops.push(['+', b[y++]]);
  }
  while (x < a.length) ops.push(['-', a[x++]]);
  while (y < b.length) ops.push(['+', b[y++]]);
  if (ops.every(o => o[0] === ' ')) return '（内容没有变化）';
  const keep = new Array(ops.length).fill(false);
  ops.forEach((o, i) => {
    if (o[0] !== ' ') for (let k = Math.max(0, i - context); k <= Math.min(ops.length - 1, i + context); k++) keep[k] = true;
  });
  const out: string[] = [];
  let skipped = false;
  ops.forEach((o, i) => {
    if (!keep[i]) { skipped = true; return; }
    if (skipped) { out.push('…'); skipped = false; }
    out.push(o[0] + ' ' + o[1]);
  });
  return out.join('\n');
}
