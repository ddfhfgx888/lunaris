// 从模型回复中解析 <artifact identifier="" type="" title="">…</artifact>。
// 流式过程中标签可能还没闭合：此时 partial=true，内容取到当前为止。
export type Artifact = { identifier: string; type: string; title: string; content: string; partial: boolean };
export type Segment = { kind: 'text'; text: string } | { kind: 'artifact'; artifact: Artifact };

const OPEN = /<artifact\s+([^>]*)>/i;

function attr(attrs: string, name: string): string {
  const m = new RegExp(`${name}\\s*=\\s*"([^"]*)"`, 'i').exec(attrs) ?? new RegExp(`${name}\\s*=\\s*'([^']*)'`, 'i').exec(attrs);
  return m ? m[1] : '';
}

export function splitArtifacts(text: string): Segment[] {
  const out: Segment[] = [];
  let rest = text;
  for (;;) {
    const m = OPEN.exec(rest);
    if (!m) { if (rest) out.push({ kind: 'text', text: rest }); break; }
    if (m.index > 0) out.push({ kind: 'text', text: rest.slice(0, m.index) });
    const after = rest.slice(m.index + m[0].length);
    const end = after.indexOf('</artifact>');
    const partial = end < 0;
    let content = partial ? after : after.slice(0, end);
    // 去掉模型有时多包的一层代码围栏
    content = content.replace(/^\s*```[a-z0-9]*\n/i, '').replace(/\n```\s*$/i, '').replace(/^\n+/, '').replace(/\n+$/, '');
    const identifier = attr(m[1], 'identifier') || attr(m[1], 'id') || 'artifact';
    out.push({ kind: 'artifact', artifact: { identifier, type: (attr(m[1], 'type') || 'code').toLowerCase(), title: attr(m[1], 'title') || identifier, content, partial } });
    if (partial) break;
    rest = after.slice(end + '</artifact>'.length);
  }
  return out;
}

export function artifactsOf(text: string): Artifact[] {
  return splitArtifacts(text).flatMap(s => (s.kind === 'artifact' ? [s.artifact] : []));
}

// 预览用的 HTML 文档；脚本在无同源权限的沙箱 iframe 里运行
export function previewDoc(a: Artifact): string | null {
  if (a.type === 'html') return a.content;
  if (a.type === 'svg') return `<!doctype html><meta charset="utf-8"><body style="margin:0;display:grid;place-items:center;min-height:100vh;background:#fff">${a.content}</body>`;
  return null;
}
