// Windows 桌面端本地 AI 对话与项目扫描器：仅只读扫描各工具已知对话/项目记录，跳过任何密钥与凭据文件。
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';

export interface LocalImportSource {
  id: 'claude_code' | 'antigravity' | 'codex_cli' | 'claude_desktop' | 'chatgpt' | 'grok_build';
  label: string;
  defaultPath: string;
  found: boolean;
  fileCount: number;
}

export interface LocalImportFile {
  path: string;
  content: string;
}

const SKIP_NAMES = /secret|token|auth|cred|key|cookie|session-storage|leveldb|local storage|network|cache|gpu/i;
const MAX_TOTAL_BYTES = 16 * 1024 * 1024;
const MAX_FILE_BYTES = 4 * 1024 * 1024;
const MAX_FILES = 60;

function home() { return os.homedir(); }
function appData() { return process.env.APPDATA || path.join(home(), 'AppData', 'Roaming'); }

function sourceSpecs(): { id: LocalImportSource['id']; label: string; dirs: string[]; filter: (rel: string) => boolean }[] {
  const h = home();
  const ad = appData();
  return [
    {
      id: 'claude_code',
      label: 'Claude Code',
      dirs: [path.join(h, '.claude', 'projects')],
      filter: rel => /\.(jsonl)$/i.test(rel) || /(^|\/)claude\.md$/i.test(rel),
    },
    {
      id: 'antigravity',
      label: 'Antigravity / CLI',
      dirs: [path.join(h, '.gemini', 'antigravity', 'brain')],
      filter: rel => /(^|\/)transcript\.jsonl$/i.test(rel) || (/\.md$/i.test(rel) && !rel.includes('.system_generated/')),
    },
    {
      id: 'codex_cli',
      label: 'Codex CLI',
      dirs: [path.join(h, '.codex', 'sessions'), path.join(h, '.codex')],
      filter: rel => /(^|\/)(rollout-.*\.jsonl|history\.jsonl|agents\.md)$/i.test(rel),
    },
    {
      id: 'claude_desktop',
      label: 'Claude Desktop',
      dirs: [path.join(ad, 'Claude')],
      filter: rel => /(^|\/)(conversations|projects)\.json$/i.test(rel),
    },
    {
      id: 'chatgpt',
      label: 'ChatGPT Desktop',
      dirs: [path.join(ad, 'ChatGPT')],
      filter: rel => /(^|\/)conversations\.json$/i.test(rel) || /\.jsonl$/i.test(rel),
    },
    {
      id: 'grok_build',
      label: 'Grok Build',
      dirs: [path.join(h, '.grok'), path.join(ad, 'Grok')],
      filter: rel => /\.(jsonl|json)$/i.test(rel) || /(^|\/)grok\.md$/i.test(rel),
    },
  ];
}

function collectEligible(rootDir: string, filter: (rel: string) => boolean, maxDepth = 4): { abs: string; rel: string; mtime: number; size: number }[] {
  const out: { abs: string; rel: string; mtime: number; size: number }[] = [];
  if (!fs.existsSync(rootDir)) return out;
  const walk = (dir: string, depth: number) => {
    if (depth > maxDepth || out.length >= 400) return;
    let entries: fs.Dirent[];
    try { entries = fs.readdirSync(dir, { withFileTypes: true }); } catch { return; }
    for (const ent of entries) {
      if (SKIP_NAMES.test(ent.name)) continue;
      if (ent.name === 'node_modules' || ent.name === '.git' || ent.name === 'browser_sandbox' || ent.name === '.user_uploaded') continue;
      const abs = path.join(dir, ent.name);
      const rel = path.relative(rootDir, abs).replace(/\\/g, '/');
      if (ent.isDirectory()) {
        walk(abs, depth + 1);
      } else if (ent.isFile() && filter(rel)) {
        try {
          const st = fs.statSync(abs);
          if (st.size > 0 && st.size <= MAX_FILE_BYTES) {
            out.push({ abs, rel, mtime: st.mtimeMs, size: st.size });
          }
        } catch { /* ignore */ }
      }
    }
  };
  walk(rootDir, 0);
  out.sort((a, b) => b.mtime - a.mtime);
  return out;
}

export function scanLocalImportSources(): LocalImportSource[] {
  return sourceSpecs().map(spec => {
    const seen = new Set<string>();
    let count = 0;
    for (const d of spec.dirs) {
      for (const f of collectEligible(d, spec.filter, spec.id === 'codex_cli' && d.endsWith('.codex') ? 1 : 4)) {
        if (!seen.has(f.abs)) { seen.add(f.abs); count++; }
      }
    }
    return {
      id: spec.id,
      label: spec.label,
      defaultPath: spec.dirs[0],
      found: count > 0,
      fileCount: count,
    };
  });
}

export function readLocalImportSource(sourceId: LocalImportSource['id']): { source: string; files: LocalImportFile[] } {
  const spec = sourceSpecs().find(s => s.id === sourceId);
  if (!spec) return { source: sourceId, files: [] };
  const all: { abs: string; rel: string; mtime: number; size: number }[] = [];
  const seen = new Set<string>();
  for (const d of spec.dirs) {
    for (const f of collectEligible(d, spec.filter, spec.id === 'codex_cli' && d.endsWith('.codex') ? 1 : 4)) {
      if (!seen.has(f.abs)) { seen.add(f.abs); all.push(f); }
    }
  }
  all.sort((a, b) => b.mtime - a.mtime);
  const files: LocalImportFile[] = [];
  let bytes = 0;
  for (const f of all) {
    if (files.length >= MAX_FILES || bytes + f.size > MAX_TOTAL_BYTES) break;
    try {
      const content = fs.readFileSync(f.abs, 'utf8');
      bytes += Buffer.byteLength(content, 'utf8');
      files.push({ path: `${spec.id}/${f.rel}`, content });
    } catch { /* ignore unreadable */ }
  }
  return { source: spec.id, files };
}

export function readLocalImportFolder(folder: string): { folder: string; files: LocalImportFile[] } {
  const all = collectEligible(folder, rel => /\.(jsonl|json|md|markdown|txt)$/i.test(rel), 4);
  const files: LocalImportFile[] = [];
  let bytes = 0;
  const baseName = path.basename(folder);
  for (const f of all) {
    if (files.length >= MAX_FILES || bytes + f.size > MAX_TOTAL_BYTES) break;
    try {
      const content = fs.readFileSync(f.abs, 'utf8');
      bytes += Buffer.byteLength(content, 'utf8');
      files.push({ path: `${baseName}/${f.rel}`, content });
    } catch { /* ignore */ }
  }
  return { folder, files };
}
