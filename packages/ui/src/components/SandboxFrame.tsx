import { useEffect, useState } from 'react';
import { getHost } from '../lib/api';

/**
 * 运行作品脚本的预览框架。没有 allow-same-origin：脚本在隔离的不透明源里运行，读不到本站数据。
 * 桌面端由主进程提供独立来源的地址，不继承主界面的内容安全策略；网页端直接用 srcDoc。
 */
export function SandboxFrame({ title, doc, sandbox, className }: { title: string; doc: string; sandbox: string; className?: string }) {
  const make = getHost().previewUrl;
  const [src, setSrc] = useState('');
  useEffect(() => {
    if (!make) return;
    let alive = true;
    make(doc).then(u => { if (alive) setSrc(u); }).catch(() => {});
    return () => { alive = false; };
  }, [make, doc]);
  if (!make) return <iframe title={title} sandbox={sandbox} srcDoc={doc} className={className} />;
  return src ? <iframe title={title} sandbox={sandbox} src={src} className={className} /> : <div className={className} />;
}
