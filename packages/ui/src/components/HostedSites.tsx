import { tr } from '../i18n';
import { useCallback, useEffect, useState } from 'react';
import { AnimatePresence } from 'motion/react';
import {
  Check, Copy, ExternalLink, Eye, Globe, Lock, Monitor, Plus, RefreshCw,
  Server, Share2, Smartphone, Trash2, Users,
} from 'lucide-react';
import { api, ApiError } from '../lib/api';
import { copyText, showToast } from '../lib/copy';
import { confirmThen } from '../lib/dialogs';
import { Button } from './Button';
import { SandboxFrame } from './SandboxFrame';
import { Modal, Switch, cx, fieldCls, fieldStyle } from './ui';

export type HostedSiteShare = {
  id?: string;
  targetType: 'email' | 'user' | 'org';
  targetValue: string;
  role: 'viewer' | 'editor';
};

export type HostedSite = {
  id: string;
  ownerId: string;
  ownerEmail?: string;
  chatId?: string;
  artifactIdentifier?: string;
  slug: string;
  title: string;
  description: string;
  runtime: 'html' | 'svg' | 'markdown' | 'react' | 'bundle';
  content?: string;
  visibility: 'private' | 'link' | 'org' | 'users' | 'public';
  published: boolean;
  nodeId?: string;
  nodeName?: string;
  nodeRegion?: string;
  customDomain?: string;
  url: string;
  previewUrl: string;
  version: number;
  views: number;
  shares: HostedSiteShare[];
  isOwner: boolean;
  createdAt: string;
  updatedAt: string;
};

export type SiteNodeBrief = {
  id: string;
  name: string;
  region: string;
  publicBaseUrl: string;
  isDefault: boolean;
  status: string;
};

export type SitesConfig = {
  enabled: boolean;
  allowPublic: boolean;
  allowCustomSlug: boolean;
  maxSitesPerUser: number;
  maxSizeKb: number;
  defaultBaseUrl: string;
  autoPublishDefault: HostedSite['visibility'];
  nodes: SiteNodeBrief[];
};

const VIS_LABEL: Record<HostedSite['visibility'], string> = {
  private: tr('仅自己可见'),
  link: tr('持链接可见'),
  org: tr('组织内可见'),
  users: tr('指定分享对象'),
  public: tr('公开可见'),
};

const fmtShortDate = (s: string) => {
  if (!s) return '';
  const d = new Date(s);
  return `${d.getMonth() + 1}/${d.getDate()}`;
};

/** 一键发布 / 编辑站点弹窗（可在 ArtifactPanel 或 产物 -> 站点 页调用） */
export function PublishSiteModal({
  initial,
  site,
  onClose,
  onSaved,
}: {
  initial?: { chatId?: string; artifactIdentifier?: string; title?: string; runtime?: string; content?: string };
  site?: HostedSite | null;
  onClose: () => void;
  onSaved?: (s: HostedSite) => void;
}) {
  const [cfg, setCfg] = useState<SitesConfig | null>(null);
  const [title, setTitle] = useState(site?.title ?? initial?.title ?? '');
  const [description, setDescription] = useState(site?.description ?? '');
  const [slug, setSlug] = useState(site?.slug ?? '');
  const [runtime, setRuntime] = useState<HostedSite['runtime']>(
    (site?.runtime ?? (initial?.runtime === 'svg' || initial?.runtime === 'markdown' ? initial.runtime : 'html')) as HostedSite['runtime'],
  );
  const [content, setContent] = useState(site?.content ?? initial?.content ?? '');
  const [visibility, setVisibility] = useState<HostedSite['visibility']>(site?.visibility ?? 'link');
  const [published, setPublished] = useState(site?.published ?? true);
  const [nodeId, setNodeId] = useState(site?.nodeId ?? '');
  const [shares, setShares] = useState<HostedSiteShare[]>(site?.shares ?? []);
  const [shareEmail, setShareEmail] = useState('');
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState('');

  useEffect(() => {
    api<SitesConfig>('/sites/config').then(c => {
      setCfg(c);
      if (!site) {
        setVisibility(c.autoPublishDefault || 'link');
        const defNode = c.nodes.find(n => n.isDefault) ?? c.nodes[0];
        if (defNode && !nodeId) setNodeId(defNode.id);
      }
    }).catch(() => {});
  }, [site]);

  useEffect(() => {
    if (site && !site.content) {
      api<{ site: HostedSite }>(`/sites/${site.id}`).then(r => {
        if (r.site.content) setContent(r.site.content);
      }).catch(() => {});
    }
  }, [site]);

  function addShare() {
    const email = shareEmail.trim().toLowerCase();
    if (!email || !email.includes('@')) {
      setErr(tr('请输入有效的分享对象邮箱'));
      return;
    }
    if (shares.some(s => s.targetType === 'email' && s.targetValue === email)) {
      setShareEmail('');
      return;
    }
    setErr('');
    setShares(prev => [...prev, { targetType: 'email', targetValue: email, role: 'viewer' }]);
    setShareEmail('');
  }

  async function submit() {
    if (!title.trim()) {
      setErr(tr('请填写站点名称'));
      return;
    }
    if (!content.trim() && !(initial?.chatId && initial?.artifactIdentifier)) {
      setErr(tr('请填写站点 HTML / 内容'));
      return;
    }
    setBusy(true);
    setErr('');
    try {
      const payload = {
        chatId: initial?.chatId,
        artifactIdentifier: initial?.artifactIdentifier,
        title: title.trim(),
        description: description.trim(),
        slug: slug.trim() || undefined,
        runtime,
        content,
        visibility,
        published,
        nodeId: nodeId || undefined,
        shares,
      };
      const res = site
        ? await api<{ site: HostedSite }>(`/sites/${site.id}`, 'PATCH', payload)
        : await api<{ site: HostedSite }>('/sites', 'POST', payload);
      showToast(site ? tr('站点已更新') : tr('站点已发布上线'));
      onSaved?.(res.site);
      onClose();
    } catch (e) {
      setErr(e instanceof ApiError ? e.message : tr('发布失败'));
    } finally {
      setBusy(false);
    }
  }

  const previewBase = cfg?.nodes.find(n => n.id === nodeId)?.publicBaseUrl || cfg?.defaultBaseUrl || `${location.origin}/s`;
  const previewUrl = previewBase.includes('{slug}')
    ? previewBase.replace('{slug}', slug.trim() || 'your-site')
    : `${previewBase.replace(/\/$/, '')}/${slug.trim() || 'your-site'}`;

  return (
    <Modal title={site ? tr('管理站点：{0}', site.title) : tr('发布为托管站点')} onClose={onClose} wide>
      <div className="flex flex-col gap-3.5 text-[13.5px]">
        <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
          <label className="flex flex-col gap-1">
            <span className="text-xs text-[var(--lx-text-2)]">{tr('站点标题')}</span>
            <input className={fieldCls} style={fieldStyle} value={title} onChange={e => setTitle(e.target.value)} placeholder={tr('例如：产品落地页')} />
          </label>
          <label className="flex flex-col gap-1">
            <span className="text-xs text-[var(--lx-text-2)]">{tr('访问路径 Slug（留空自动生成）')}</span>
            <input
              className={cx(fieldCls, 'font-mono text-xs')}
              style={fieldStyle}
              value={slug}
              disabled={cfg?.allowCustomSlug === false}
              onChange={e => setSlug(e.target.value.toLowerCase().replace(/[^a-z0-9-]/g, ''))}
              placeholder="my-app-demo"
            />
          </label>
        </div>

        <div className="px-3 py-2 rounded-lg bg-[var(--lx-card)] border border-[var(--lx-border)] text-xs text-[var(--lx-text-2)] flex items-center gap-2">
          <Globe size={14} className="text-[var(--lx-accent)] shrink-0" />
          <span className="truncate font-mono">{previewUrl}</span>
        </div>

        <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
          <label className="flex flex-col gap-1">
            <span className="text-xs text-[var(--lx-text-2)]">{tr('访问权限')}</span>
            <select className={fieldCls} style={fieldStyle} value={visibility} onChange={e => setVisibility(e.target.value as HostedSite['visibility'])}>
              <option value="link">{VIS_LABEL.link}</option>
              {cfg?.allowPublic !== false && <option value="public">{VIS_LABEL.public}</option>}
              <option value="users">{VIS_LABEL.users}</option>
              <option value="org">{VIS_LABEL.org}</option>
              <option value="private">{VIS_LABEL.private}</option>
            </select>
          </label>
          <label className="flex flex-col gap-1">
            <span className="text-xs text-[var(--lx-text-2)]">{tr('部署节点')}</span>
            <select className={fieldCls} style={fieldStyle} value={nodeId} onChange={e => setNodeId(e.target.value)}>
              <option value="">{tr('平台默认节点（自动调度）')}</option>
              {(cfg?.nodes ?? []).map(n => (
                <option key={n.id} value={n.id}>
                  {n.name}{n.region ? ` (${n.region})` : ''}{n.isDefault ? ` · ${tr('默认')}` : ''}
                </option>
              ))}
            </select>
          </label>
        </div>

        <label className="flex items-center justify-between gap-3 px-3 py-2 rounded-xl border border-[var(--lx-border)] bg-[var(--lx-surface)]">
          <div>
            <div className="text-[13px] font-medium">{tr('发布状态')}</div>
            <div className="text-xs text-[var(--lx-text-3)]">{published ? tr('已上线，授权访客可直接浏览') : tr('已下线，仅作者本人可预览')}</div>
          </div>
          <Switch label={tr('发布状态')} checked={published} onChange={setPublished} />
        </label>

        {/* 指定分享对象（用户邮箱） */}
        {(visibility === 'users' || shares.length > 0) && (
          <div className="p-3 rounded-xl border border-[var(--lx-border)] bg-[var(--lx-surface)] flex flex-col gap-2">
            <div className="text-xs font-medium text-[var(--lx-text-2)] flex items-center gap-1.5">
              <Users size={13} />{tr('分享对象（允许访问该站点的用户邮箱）')}
            </div>
            <div className="flex gap-2">
              <input
                className={cx(fieldCls, 'flex-1')}
                style={fieldStyle}
                value={shareEmail}
                onChange={e => setShareEmail(e.target.value)}
                onKeyDown={e => { if (e.key === 'Enter') { e.preventDefault(); addShare(); } }}
                placeholder="teammate@example.com"
              />
              <Button size="sm" onClick={addShare}><Plus size={14} />{tr('添加')}</Button>
            </div>
            {shares.length > 0 && (
              <div className="flex flex-wrap gap-1.5 pt-1">
                {shares.map((sh, i) => (
                  <span key={`${sh.targetType}:${sh.targetValue}:${i}`} className="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-full text-xs bg-[var(--lx-card)] border border-[var(--lx-border)]">
                    <span>{sh.targetValue}</span>
                    <button type="button" className="text-[var(--lx-text-3)] hover:text-[var(--lx-danger)]" onClick={() => setShares(prev => prev.filter((_, j) => j !== i))}>×</button>
                  </span>
                ))}
              </div>
            )}
          </div>
        )}

        <label className="flex flex-col gap-1">
          <span className="text-xs text-[var(--lx-text-2)]">{tr('简介（可选）')}</span>
          <input className={fieldCls} style={fieldStyle} value={description} onChange={e => setDescription(e.target.value)} placeholder={tr('一句话介绍这个站点')} />
        </label>

        {(!initial?.content || site) && (
          <div className="flex flex-col gap-1">
            <div className="flex items-center justify-between">
              <span className="text-xs text-[var(--lx-text-2)]">{tr('源码内容')}</span>
              <select
                className="text-xs bg-transparent border border-[var(--lx-border)] rounded px-2 py-0.5"
                value={runtime}
                onChange={e => setRuntime(e.target.value as HostedSite['runtime'])}
              >
                <option value="html">HTML</option>
                <option value="svg">SVG</option>
                <option value="markdown">Markdown</option>
              </select>
            </div>
            <textarea
              rows={7}
              className={cx(fieldCls, 'font-mono text-xs !h-auto py-2')}
              style={fieldStyle}
              value={content}
              onChange={e => setContent(e.target.value)}
              placeholder="<!doctype html><html><body>...</body></html>"
            />
          </div>
        )}

        {err && <div className="text-xs text-[var(--lx-danger)]">{err}</div>}
        <div className="flex justify-end gap-2 pt-1">
          <Button onClick={onClose}>{tr('取消')}</Button>
          <Button variant="primary" disabled={busy} onClick={() => void submit()}>
            <Globe size={14} />{busy ? tr('发布中…') : site ? tr('保存并更新') : tr('立即发布')}
          </Button>
        </div>
      </div>
    </Modal>
  );
}

/** 站点实时预浏览弹窗（支持桌面 / 手机视口切换 + 新标签页打开 + 复制链接） */
function SitePreviewModal({ site, onClose, onEdit }: { site: HostedSite; onClose: () => void; onEdit?: () => void }) {
  const [viewport, setViewport] = useState<'desktop' | 'mobile'>('desktop');
  const [full, setFull] = useState<HostedSite>(site);
  const [copied, setCopied] = useState(false);

  useEffect(() => {
    api<{ site: HostedSite }>(`/sites/${site.id}`).then(r => setFull(r.site)).catch(() => {});
  }, [site.id]);

  const doc = full.runtime === 'svg'
    ? `<!doctype html><html><body style="margin:0;display:grid;place-items:center;min-height:100vh;background:#faf9f6">${full.content ?? ''}</body></html>`
    : full.runtime === 'markdown'
      ? `<!doctype html><html><body style="max-width:760px;margin:28px auto;padding:0 18px;font-family:-apple-system,sans-serif;white-space:pre-wrap">${(full.content ?? '').replace(/</g, '&lt;')}</body></html>`
      : full.content ?? '';

  return (
    <Modal title={full.title} onClose={onClose} wide>
      <div className="flex flex-wrap items-center gap-2 mb-3">
        <div className="flex-1 min-w-[200px] px-2.5 h-8 rounded-lg bg-[var(--lx-card)] border border-[var(--lx-border)] flex items-center gap-2 text-xs font-mono text-[var(--lx-text-2)]">
          <Globe size={13} className="text-[var(--lx-accent)] shrink-0" />
          <span className="truncate flex-1">{full.url}</span>
          <button
            type="button"
            className="text-[var(--lx-text-2)] hover:text-[var(--lx-text)]"
            onClick={() => { copyText(full.url); setCopied(true); setTimeout(() => setCopied(false), 1400); }}
            title={tr('复制站点链接')}
          >
            {copied ? <Check size={13} className="text-[var(--lx-success)]" /> : <Copy size={13} />}
          </button>
        </div>
        <div className="inline-flex p-0.5 rounded-lg bg-[var(--lx-hover)]">
          <button type="button" onClick={() => setViewport('desktop')} className={cx('px-2 h-7 rounded-md text-xs inline-flex items-center gap-1', viewport === 'desktop' ? 'bg-[var(--lx-surface)] shadow-sm' : 'text-[var(--lx-text-2)]')}>
            <Monitor size={13} />{tr('桌面')}
          </button>
          <button type="button" onClick={() => setViewport('mobile')} className={cx('px-2 h-7 rounded-md text-xs inline-flex items-center gap-1', viewport === 'mobile' ? 'bg-[var(--lx-surface)] shadow-sm' : 'text-[var(--lx-text-2)]')}>
            <Smartphone size={13} />{tr('手机')}
          </button>
        </div>
        <Button size="sm" onClick={() => window.open(full.url, '_blank', 'noopener,noreferrer')}>
          <ExternalLink size={13} />{tr('打开站点')}
        </Button>
        {full.isOwner && onEdit && (
          <Button size="sm" variant="primary" onClick={onEdit}>
            <Share2 size={13} />{tr('发布与分享')}
          </Button>
        )}
      </div>
      <div className="w-full h-[62vh] rounded-xl border border-[var(--lx-border)] bg-[var(--lx-card)] flex justify-center overflow-hidden">
        {full.content !== undefined ? (
          <SandboxFrame
            title={full.title}
            sandbox="allow-scripts allow-forms"
            doc={doc}
            className={cx('h-full border-0 bg-white transition-all', viewport === 'mobile' ? 'w-[390px] border-x border-[var(--lx-border)] shadow-md' : 'w-full')}
          />
        ) : (
          <div className="grid place-items-center text-xs text-[var(--lx-text-3)]">{tr('正在载入预览…')}</div>
        )}
      </div>
    </Modal>
  );
}

/** 产物页「站点」子视图：展示我的托管站点与共享给我的站点，支持新建、预览、打开、分享与发布管理 */
export function SitesGrid({ q }: { q: string }) {
  const [sites, setSites] = useState<HostedSite[] | null>(null);
  const [editing, setEditing] = useState<HostedSite | null>(null);
  const [creating, setCreating] = useState(false);
  const [preview, setPreview] = useState<HostedSite | null>(null);

  const load = useCallback(() => {
    api<{ data: HostedSite[] }>('/sites?scope=all')
      .then(r => setSites(r.data))
      .catch(() => setSites([]));
  }, []);

  useEffect(() => { load(); }, [load]);

  const shown = (sites ?? []).filter(s => {
    if (!q.trim()) return true;
    const kw = q.trim().toLowerCase();
    return s.title.toLowerCase().includes(kw) || s.slug.toLowerCase().includes(kw) || s.url.toLowerCase().includes(kw);
  });

  async function togglePublish(s: HostedSite) {
    try {
      await api(`/sites/${s.id}`, 'PATCH', { published: !s.published });
      showToast(!s.published ? tr('站点已上线') : tr('站点已下线'));
      load();
    } catch (e) {
      showToast(e instanceof ApiError ? e.message : tr('操作失败'), 'err');
    }
  }

  async function remove(s: HostedSite) {
    if (await confirmThen(
      { title: tr('删除托管站点'), message: tr('删除站点「{0}」（{1}）后链接将立即失效，确定继续？', s.title, s.slug), confirmText: tr('删除') },
      () => api(`/sites/${s.id}`, 'DELETE'),
    )) {
      load();
    }
  }

  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <p className="text-[13.5px] text-[var(--lx-text-2)] m-0">
          {tr('将 AI 生成的网页与应用一键托管到平台域名或分布式节点，随时预览、分享或更新发布。')}
        </p>
        <div className="flex items-center gap-2">
          <Button size="sm" onClick={load}><RefreshCw size={13} />{tr('刷新')}</Button>
          <Button size="sm" variant="primary" onClick={() => setCreating(true)}><Plus size={14} />{tr('新建托管站点')}</Button>
        </div>
      </div>

      {sites === null ? (
        <div className="py-12 text-center text-sm text-[var(--lx-text-3)]">{tr('正在加载站点…')}</div>
      ) : shown.length === 0 ? (
        <div className="py-14 flex flex-col items-center gap-3 text-center text-[var(--lx-text-2)] rounded-2xl border border-dashed border-[var(--lx-border)] bg-[var(--lx-surface)]">
          <Globe size={36} strokeWidth={1.3} />
          <p className="m-0">{tr('还没有托管站点。在对话产物面板点击「发布站点」或点击上方按钮即可一键上线。')}</p>
          <Button size="sm" variant="primary" onClick={() => setCreating(true)}><Plus size={14} />{tr('创建第一个站点')}</Button>
        </div>
      ) : (
        <div className="grid gap-4 grid-cols-1 md:grid-cols-2 lg:grid-cols-3">
          {shown.map(s => (
            <div key={s.id} className="flex flex-col gap-2.5 p-3.5 rounded-2xl border border-[var(--lx-border)] bg-[var(--lx-surface)] hover:border-[var(--lx-border-strong)] transition-colors">
              <div className="flex items-start justify-between gap-2">
                <div className="min-w-0">
                  <div className="flex items-center gap-1.5">
                    <span className={cx('w-2 h-2 rounded-full shrink-0', s.published ? 'bg-[#16A34A]' : 'bg-[var(--lx-text-3)]')} />
                    <h3 className="text-[14.5px] font-medium truncate m-0">{s.title}</h3>
                  </div>
                  <div className="text-xs font-mono text-[var(--lx-text-3)] truncate mt-0.5">{s.url}</div>
                </div>
                <span className="shrink-0 inline-flex items-center gap-1 px-2 py-0.5 rounded-full text-[11px] bg-[var(--lx-card)] text-[var(--lx-text-2)] border border-[var(--lx-border)]">
                  {s.visibility === 'private' ? <Lock size={10} /> : s.visibility === 'users' || s.visibility === 'org' ? <Users size={10} /> : <Globe size={10} />}
                  {VIS_LABEL[s.visibility]}
                </span>
              </div>

              {s.description && <p className="text-xs text-[var(--lx-text-2)] line-clamp-2 m-0">{s.description}</p>}

              <div className="flex flex-wrap items-center gap-2 text-[11.5px] text-[var(--lx-text-3)]">
                <span>v{s.version}</span>
                <span>·</span>
                <span>{tr('{0} 次访问', s.views)}</span>
                {s.nodeName && (
                  <>
                    <span>·</span>
                    <span className="inline-flex items-center gap-1"><Server size={11} />{s.nodeName}</span>
                  </>
                )}
                {!s.isOwner && s.ownerEmail && (
                  <>
                    <span>·</span>
                    <span>{tr('来自 {0}', s.ownerEmail)}</span>
                  </>
                )}
                <span className="ml-auto">{fmtShortDate(s.updatedAt)}</span>
              </div>

              <div className="flex flex-wrap items-center gap-1.5 pt-2 border-t border-[var(--lx-border)]">
                <Button size="sm" onClick={() => setPreview(s)}><Eye size={13} />{tr('预览')}</Button>
                <Button size="sm" onClick={() => window.open(s.url, '_blank', 'noopener,noreferrer')}><ExternalLink size={13} />{tr('打开')}</Button>
                <Button size="sm" variant="quiet" onClick={() => { copyText(s.url); showToast(tr('已复制站点链接')); }}><Copy size={13} /></Button>
                {s.isOwner && (
                  <>
                    <Button size="sm" variant="quiet" onClick={() => setEditing(s)} title={tr('发布与分享管理')}><Share2 size={13} /></Button>
                    <Button size="sm" variant="quiet" onClick={() => void togglePublish(s)}>{s.published ? tr('下线') : tr('上线')}</Button>
                    <Button size="sm" variant="quiet" onClick={() => void remove(s)} className="ml-auto text-[var(--lx-danger)]"><Trash2 size={13} /></Button>
                  </>
                )}
              </div>
            </div>
          ))}
        </div>
      )}

      <AnimatePresence>
        {creating && <PublishSiteModal key="create-site" onClose={() => setCreating(false)} onSaved={() => load()} />}
        {editing && <PublishSiteModal key={`edit-${editing.id}`} site={editing} onClose={() => setEditing(null)} onSaved={() => load()} />}
        {preview && (
          <SitePreviewModal
            key={`preview-${preview.id}`}
            site={preview}
            onClose={() => setPreview(null)}
            onEdit={preview.isOwner ? () => { const target = preview; setPreview(null); setEditing(target); } : undefined}
          />
        )}
      </AnimatePresence>
    </div>
  );
}
