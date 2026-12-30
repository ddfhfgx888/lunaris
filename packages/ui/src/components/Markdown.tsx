import { tr } from '../i18n';
import { safeHttpUrl } from '../lib/safeUrl';
import { Check, Copy, Image as ImageIcon } from 'lucide-react';
import { createContext, isValidElement, useContext, useMemo, useRef, useState } from 'react';
import ReactMarkdown from 'react-markdown';
import { useCopied } from '../lib/copy';
import remarkGfm from 'remark-gfm';
import remarkMath from 'remark-math';
import rehypeKatex from 'rehype-katex';
import { prepareMath } from '../lib/math';

export type Cite = { n: number; title: string; url: string; snippet?: string };

// 把正文里的 [1] 变成可悬停的引用角标（只处理确实有对应来源的编号）
function linkCitations(text: string, cites: Cite[]): string {
  if (!cites.length) return text;
  const known = new Set(cites.map(c => c.n));
  return text.replace(/\[(\d{1,2})\](?!\()/g, (m, n) => (known.has(Number(n)) ? `[${n}](cite:${n})` : m));
}

function CopyButton({ get, label }: { get: () => string; label: string }) {
  const { done, copy } = useCopied();
  return (
    <button type="button" aria-label={label} title={label} onClick={() => copy(get())}
      className="lx-nosel shrink-0 inline-flex items-center gap-1 h-6 px-1.5 rounded-md text-[12px] text-[var(--lx-text-2)] hover:bg-[var(--lx-hover)] hover:text-[var(--lx-text)]">
      {done ? <Check size={13} /> : <Copy size={13} />}{done ? tr('已复制') : tr('复制')}
    </button>
  );
}

/** 代码块：顶部显示语言并提供一键复制 */
function CodeBlock({ children }: { children?: React.ReactNode }) {
  const ref = useRef<HTMLPreElement>(null);
  const child = Array.isArray(children) ? children[0] : children;
  const cls = isValidElement(child) ? String((child.props as { className?: string }).className ?? '') : '';
  const lang = /language-([\w+#-]+)/.exec(cls)?.[1] ?? '';
  return (
    <div className="lx-codeblock">
      <div className="lx-codehead"><span>{lang || tr('代码')}</span><CopyButton label={tr('复制代码')} get={() => (ref.current?.innerText ?? '').replace(/\n$/, '')} /></div>
      <pre ref={ref}>{children}</pre>
    </div>
  );
}

/** 表格：可横向滚动，并能复制成制表符分隔文本（可直接粘贴进表格软件） */
function TableBlock({ children }: { children?: React.ReactNode }) {
  const ref = useRef<HTMLTableElement>(null);
  const tsv = () => [...(ref.current?.rows ?? [])].map(r => [...r.cells].map(c => c.innerText.trim().replace(/\s*\n\s*/g, ' ')).join('\t')).join('\n');
  return (
    <div className="lx-tablewrap">
      <div className="lx-codehead"><span>{tr('表格')}</span><CopyButton label={tr('复制表格')} get={tsv} /></div>
      <div className="overflow-x-auto"><table ref={ref}>{children}</table></div>
    </div>
  );
}

const CitesCtx = createContext<Cite[]>([]);

// 放在组件外：每次流式刷新都复用同一个组件类型，链接不会被卸载重建（否则正在选中的文字会丢失）
function Link({ href, children }: { href?: string; children?: React.ReactNode }) {
  const cites = useContext(CitesCtx);
  if (href?.startsWith('cite:')) {
    const c = cites.find(x => x.n === Number(href.slice(5)));
    const url = safeHttpUrl(c?.url);
    if (!url) return <span className="lx-cite">{children}</span>;
    return (
      <a href={url} target="_blank" rel="noreferrer noopener" title={c ? `${c.title}
${url}` : undefined}
        className="lx-cite">{children}</a>
    );
  }
  const safe = safeHttpUrl(href);
  if (!safe) return <span>{children}</span>;
  return <a href={safe} target="_blank" rel="noreferrer noopener">{children}</a>;
}

const ImagesCtx = createContext(false);

/** 外部图片默认不加载：网页或文件里的恶意内容可以让模型写出带有对话内容的图片地址，一显示就发送出去了 */
function RemoteImage({ src, alt }: { src?: string; alt?: string }) {
  const auto = useContext(ImagesCtx);
  const [shown, setShown] = useState(false);
  if (!src) return <>{alt}</>;
  if (auto || shown) return <img src={src} alt={alt ?? ''} referrerPolicy="no-referrer" />;
  let host = src;
  try { host = new URL(src).host; } catch { /* 显示原地址 */ }
  return (
    <button type="button" title={src} onClick={e => { e.preventDefault(); e.stopPropagation(); setShown(true); }}
      className="inline-flex max-w-full items-center gap-1.5 rounded-lg border border-[var(--lx-border)] px-2.5 py-1 text-[13px] text-[var(--lx-text-2)] hover:bg-[var(--lx-hover)]">
      <ImageIcon size={14} className="shrink-0" /><span className="truncate">{alt ? alt + ' · ' : ''}{tr('点击加载图片（来自 {0}）', host)}</span>
    </button>
  );
}

const components = { pre: CodeBlock, table: TableBlock, a: Link, img: RemoteImage };

// 公式：KaTeX 渲染失败（语法错误、流式中未写完）时显示原文而不是抛错；\(…\) / \[…\] 由 prepareMath 转成 $ 写法
const remarkPlugins = [remarkGfm, [remarkMath, { singleDollarTextMath: true }]];
const rehypePlugins = [[rehypeKatex, {
  throwOnError: false,
  strict: 'ignore',
  output: 'htmlAndMathml',
  errorColor: 'inherit',
  macros: {
    '\\overarc': '\\overset{\\frown}{#1}',
    '\\wideparen': '\\overset{\\frown}{#1}',
    '\\arc': '\\overset{\\frown}{#1}',
  },
}]];

/** autoImages：只用于管理员写的内容（公告），直接显示图片 */
export function Markdown({ text, cites = [], streaming = false, autoImages = false }: { text: string; cites?: Cite[]; streaming?: boolean; autoImages?: boolean }) {
  const ctx = useMemo(() => cites, [JSON.stringify(cites.map(c => c.n + c.url))]); // eslint-disable-line react-hooks/exhaustive-deps
  return (
    <ImagesCtx.Provider value={autoImages}><CitesCtx.Provider value={ctx}>
    <div className="lx-md">
      <ReactMarkdown
        remarkPlugins={remarkPlugins as never}
        rehypePlugins={rehypePlugins as never}
        urlTransform={u => (u.startsWith('cite:') ? u : /^(https?:|mailto:|#)/i.test(u) ? u : '')}
        components={components}
      >
        {linkCitations(prepareMath(text, streaming), cites)}
      </ReactMarkdown>
    </div>
    </CitesCtx.Provider></ImagesCtx.Provider>
  );
}
