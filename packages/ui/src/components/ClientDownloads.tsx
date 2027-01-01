// 设置 → 下载客户端 & 侧边栏快捷下载弹窗：列出各端最新安装包（来自公开接口 GET /downloads）。
import { locale, tr } from '../i18n';
import { useEffect, useState } from 'react';
import { Check, Copy, Download, ExternalLink, Globe, Laptop, Monitor, Smartphone, Terminal } from 'lucide-react';
import { api, apiUrl, getHost, hostPlatform } from '../lib/api';
import { copyText, showToast } from '../lib/copy';
import { Button } from './Button';

type ClientVariant = { arch: string; label: string; url: string; size?: number; sha256?: string };
type Client = { platform: 'windows' | 'macos' | 'android'; version: string; notes?: string; url: string; size?: number; sha256?: string; publishedAt?: string; variants?: ClientVariant[] };

const sz = { size: 18, strokeWidth: 1.6 };
const meta = {
  macos: {
    name: tr('macOS 桌面版'),
    desc: tr('原生支持 Apple Silicon / Intel、本地 Agent、本机编码（Pi）与远程操控主机'),
    ext: tr('安装包 (.zip)'),
    icon: <Laptop {...sz} />,
  },
  windows: {
    name: tr('Windows 桌面版'),
    desc: tr('支持本地 Agent、本机编码（Pi）与开启远程操控主机'),
    ext: tr('安装包 (.exe)'),
    icon: <Monitor {...sz} />,
  },
  android: {
    name: tr('Android 客户端'),
    desc: tr('随时随地对话、查看项目子线程并远程访问你的电脑'),
    ext: tr('安装包 (.apk)'),
    icon: <Smartphone {...sz} />,
  },
} as const;

const mb = (n?: number) => (n ? (n >= 1 << 30 ? `${(n / (1 << 30)).toFixed(2)} GB` : `${(n / (1 << 20)).toFixed(1)} MB`) : '');
/** 下载地址可能是站内相对路径：以 API 所在站点为准补全（网页同源、桌面壳指向服务器域名）。 */
const absolute = (u: string) => { try { return new URL(u, new URL(apiUrl(''), location.href)).href; } catch { return u; } };
const siteUrl = () => { try { return new URL(apiUrl(''), location.href).origin; } catch { return location.origin; } };

export function DownloadsPanel() {
  const [clients, setClients] = useState<Client[] | null>(null);
  const [failed, setFailed] = useState(false);
  const [copied, setCopied] = useState('');
  const [source, setSource] = useState('');
  useEffect(() => {
    api<{ clients: Client[]; sourceUrl?: string }>('/downloads')
      .then(r => { setClients(r.clients); setSource(r.sourceUrl ?? ''); })
      .catch(() => { setClients([]); setFailed(true); });
  }, []);
  const here = hostPlatform();
  const open = (u: string) => getHost().openExternal(absolute(u));
  const copyLink = async (key: string, u: string) => {
    const full = absolute(u);
    if (await copyText(full)) {
      setCopied(key);
      showToast(tr('已复制下载链接'));
      setTimeout(() => setCopied(cur => (cur === key ? '' : cur)), 1800);
    }
  };
  const isMacBrowser = typeof navigator !== 'undefined' && /mac|darwin/i.test(navigator.platform || navigator.userAgent);
  const ordered = (isMacBrowser ? ['macos', 'windows', 'android'] : ['windows', 'macos', 'android']) as readonly ('windows' | 'macos' | 'android')[];
  const platforms = ordered.filter(p => p !== here);

  return (
    <div className="flex flex-col gap-3.5">
      <p className="text-[13px] text-[var(--lx-text-2)]">{tr('账号、对话、项目与定时任务在全端实时同步。安装后使用同一账号登录即可无缝衔接。')}</p>
      <div className="grid gap-3">
        {platforms.map(p => {
          const c = clients?.find(x => x.platform === p);
          const info = meta[p];
          const detail = !clients
            ? tr('正在获取最新版本…')
            : c
              ? [`v${c.version}`, mb(c.size), c.publishedAt && new Date(c.publishedAt).toLocaleDateString(locale)].filter(Boolean).join(' · ')
              : failed ? tr('暂时无法获取版本信息') : tr('即将发布');
          const variants = c?.variants && c.variants.length > 0 ? c.variants : null;
          return (
            <div key={p} className="rounded-xl border border-[var(--lx-border)] bg-[var(--lx-card)] p-4 flex flex-col gap-3">
              <div className="flex items-start gap-3">
                <span className="grid place-items-center h-10 w-10 shrink-0 rounded-xl bg-[var(--lx-surface)] border border-[var(--lx-border)] text-[var(--lx-text)]">
                  {info.icon}
                </span>
                <div className="flex-1 min-w-0">
                  <div className="flex items-center gap-2 flex-wrap">
                    <span className="text-[15px] font-medium">{info.name}</span>
                    {c && <span className="text-[11px] px-1.5 py-0.5 rounded-md bg-[var(--lx-surface)] border border-[var(--lx-border)] text-[var(--lx-text-2)]">v{c.version}</span>}
                  </div>
                  <div className="text-[13px] text-[var(--lx-text-2)] mt-0.5">{info.desc}</div>
                  <div className="text-[12px] text-[var(--lx-text-3)] mt-1">{detail}</div>
                </div>
              </div>
              {c?.notes && (
                <div className="text-[12.5px] text-[var(--lx-text-2)] bg-[var(--lx-surface)] rounded-lg px-3 py-2 border border-[var(--lx-border)] leading-relaxed">
                  {c.notes}
                </div>
              )}
              <div className="flex items-center gap-2 flex-wrap">
                {c ? (
                  variants ? (
                    <>
                      {variants.map((v, i) => (
                        <Button key={v.arch} variant={i === 0 ? 'primary' : undefined} size="sm" onClick={() => open(v.url)}>
                          <Download size={14} />{v.label}{v.size ? ` (${mb(v.size)})` : ''}
                        </Button>
                      ))}
                      <Button size="sm" onClick={() => void copyLink(p, variants[0].url)}>
                        {copied === p ? <Check size={14} /> : <Copy size={14} />}{copied === p ? tr('已复制链接') : tr('复制链接')}
                      </Button>
                    </>
                  ) : (
                    <>
                      <Button variant="primary" size="sm" onClick={() => open(c.url)}>
                        <Download size={14} />{tr('下载 ')}{info.ext}
                      </Button>
                      <Button size="sm" onClick={() => void copyLink(p, c.url)}>
                        {copied === p ? <Check size={14} /> : <Copy size={14} />}{copied === p ? tr('已复制链接') : tr('复制下载链接')}
                      </Button>
                    </>
                  )
                ) : (
                  <span className="text-[13px] text-[var(--lx-text-3)]">{clients ? (failed ? '—' : tr('即将发布')) : tr('加载中…')}</span>
                )}
              </div>
              {p === 'macos' && c && (
                <div className="text-[12px] text-[var(--lx-text-3)] leading-relaxed">{tr('解压后拖入「应用程序」。首次打开若提示来自未识别开发者，右键应用选「打开」或运行 ')}<code className="px-1 py-0.5 rounded bg-[var(--lx-surface)]">xattr -cr /Applications/Lunaris.app</code>{tr(' 即可。')}</div>
              )}
            </div>
          );
        })}
        <div className="rounded-xl border border-[var(--lx-border)] bg-[var(--lx-card)] p-4 flex flex-col gap-3">
          <div className="flex items-start gap-3">
            <span className="grid place-items-center h-10 w-10 shrink-0 rounded-xl bg-[var(--lx-surface)] border border-[var(--lx-border)] text-[var(--lx-text)]">
              <Terminal {...sz} />
            </span>
            <div className="flex-1 min-w-0">
              <div className="flex items-center gap-2 flex-wrap">
                <span className="text-[15px] font-medium">{tr('Lunaris Code CLI')}</span>
                <span className="text-[11px] px-1.5 py-0.5 rounded-md bg-[var(--lx-surface)] border border-[var(--lx-border)] text-[var(--lx-text-2)]">Node.js 22+</span>
              </div>
              <div className="text-[13px] text-[var(--lx-text-2)] mt-0.5">{tr('终端交互式 AI 编程代理：默认只读计划模式，支持 --ask 逐次确认修改、加载本地 SKILL.md，并与全站风控及配额权限统一同步。')}</div>
            </div>
          </div>
          <div className="flex items-center gap-2 px-3 py-2 rounded-lg bg-[var(--lx-surface)] border border-[var(--lx-border)] font-mono text-xs text-[var(--lx-text)] overflow-x-auto">
            <code className="flex-1 whitespace-nowrap">{`npm i -g ${siteUrl()}/download/lunaris-code-latest.tgz --ignore-scripts && lunaris --setup --host ${siteUrl()}`}</code>
            <Button size="sm" variant="quiet" onClick={() => void copyLink('cli', `npm i -g ${siteUrl()}/download/lunaris-code-latest.tgz --ignore-scripts && lunaris --setup --host ${siteUrl()}`)}>
              {copied === 'cli' ? <Check size={13} /> : <Copy size={13} />}
            </Button>
          </div>
          <div className="text-[12px] text-[var(--lx-text-3)] leading-relaxed">
            {tr('也可在仓库中运行 ')}<code className="px-1 py-0.5 rounded bg-[var(--lx-surface)]">npm run code -- --host {siteUrl()} --dir ./project --ask</code>{tr('，启动后按浏览器设备码提示完成授权即可使用。')}
          </div>
        </div>
        {here !== 'web' && (
          <div className="rounded-xl border border-[var(--lx-border)] bg-[var(--lx-card)] p-4 flex items-center gap-3">
            <span className="grid place-items-center h-10 w-10 shrink-0 rounded-xl bg-[var(--lx-surface)] border border-[var(--lx-border)] text-[var(--lx-text)]"><Globe {...sz} /></span>
            <div className="flex-1 min-w-0">
              <div className="text-[15px] font-medium">{tr('网页版')}</div>
              <div className="text-[13px] text-[var(--lx-text-2)]">{tr('无需安装，在任意浏览器直接使用')}</div>
            </div>
            <Button size="sm" onClick={() => open(siteUrl())}><ExternalLink size={14} />{tr('打开网页版')}</Button>
          </div>
        )}
      </div>
      <div className="flex items-center justify-between pt-1 text-[12.5px] text-[var(--lx-text-3)]">
        <span>{tr('Windows / macOS 桌面端支持应用内检查更新')}{source && <>{' · '}<button type="button" onClick={() => open(source)} className="underline underline-offset-4 hover:text-[var(--lx-text)]">{tr('源代码（Apache-2.0）')}</button></>}</span>
        <button type="button" onClick={() => open(`${siteUrl()}/download/`)} className="inline-flex items-center gap-1 text-[var(--lx-text-2)] hover:text-[var(--lx-text)] underline underline-offset-4">{tr('完整下载页')}<ExternalLink size={12} />
        </button>
      </div>
    </div>
  );
}
