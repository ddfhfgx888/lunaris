// 设置里的各个分类页。版式：左侧分类 + 右侧“标签—说明—控件”行，和 Claude 的设置一致。
import { LanguageSelect } from './LanguageSelect';
import { locale, tr } from '../i18n';
import { useCallback, useEffect, useRef, useState } from 'react';
import { api, ApiError, apiRaw, apiUpload, getHost, hostPlatform, isDesktopPlatform, prefs, rememberDevice, setRememberDevice, setTokens, type HostUpdaterState } from '../lib/api';
import { billingOn, money } from '../lib/money';
import { getAppearance, setAppearance } from '../lib/appearance';
import { Button } from './Button';
import { PlanCompare, PlanPanel } from './PlanPanel';
import { PurchaseSection, purchaseLedgerText } from './PurchasePanel';
import { SEARCH_MODE_LABEL, SEARCH_MODES, TIER_NAME, usePlan, type SearchMode } from '../lib/plan';
import { openSpaces, openTeamSettings, useApi, type TeamBillingState } from '../lib/team';
import { PERMISSIONS } from './Code';
import type { Theme } from './Sidebar';
import { streamSmoothEnabled, setStreamSmooth } from '../lib/smoothStream';
import { Avatar, Switch, cx, fieldCls, fieldStyle } from './ui';
import { useInputDraft } from '../lib/inputDraft';

const parseColors = (s: string): Record<string, string> => Object.fromEntries(s.split('\n').map(l => l.trim().split(/\s+/)).filter(p => p[0] && p[1]).map(p => [p[0], p[1]]));
const formatColors = (v: Record<string, string>) => Object.entries(v).map(([k, c]) => `${k} ${c}`).join('\n');
/** 每行“名称 颜色”；边打边解析，但不改动正在输入的文字 */
function ColorsInput({ value, onChange }: { value: Record<string, string>; onChange: (v: Record<string, string>) => void }) {
  const [text, setText] = useInputDraft(value, onChange, parseColors, formatColors);
  return <textarea className={cx(fieldCls, 'h-auto py-2 font-mono')} style={fieldStyle} rows={3} value={text} onChange={e => setText(e.target.value)} />;
}
import { AvatarCropper } from './AvatarCropper';
import { patchProfile, signOutAccount } from '../lib/accounts';
import { confirmDialog } from '../lib/dialogs';
import { isReducedMotion } from '../lib/overlay';

const failMsg = (e: unknown) => (e instanceof ApiError ? e.message : tr('操作失败'));
export const pick = 'h-9 min-w-[100px] max-w-[min(40vw,230px)] pl-2 pr-1 rounded-full text-right border-0 bg-transparent hover:bg-[var(--lx-hover)] focus-visible:ring-2 focus-visible:ring-[var(--lx-accent)] text-[14px] outline-none cursor-pointer';
const Input = (p: React.InputHTMLAttributes<HTMLInputElement>) => <input {...p} className={cx(fieldCls, p.className)} style={{ ...fieldStyle, height: 38 }} />;

export const H = ({ children }: { children: React.ReactNode }) => <h3 className="text-[16px] font-semibold mt-7 mb-1 first:mt-0">{children}</h3>;
export const SettingRow = ({ label, hint, children }: { label: string; hint?: string; children?: React.ReactNode }) => (
  <div className="flex items-center gap-6 py-3.5 border-b border-[var(--lx-border)] last:border-0">
    <div className="flex-1 min-w-0"><div className="text-[15px]">{label}</div>{hint && <div className="text-[13px] text-[var(--lx-text-2)] mt-0.5">{hint}</div>}</div>
    {children && <div className="shrink-0">{children}</div>}
  </div>
);
const Seg = <T extends string>({ value, onChange, options, label }: { value: T; onChange: (v: T) => void; options: [T, string][]; label: string }) => (
  <div className="inline-flex p-0.5 rounded-full bg-[var(--lx-hover)]" role="radiogroup" aria-label={label}>
    {options.map(([v, text]) => (
      <button key={v} type="button" role="radio" aria-checked={value === v} onClick={() => onChange(v)}
        className={cx('px-3 h-8 text-[14px] rounded-full', value === v ? 'bg-[var(--lx-surface)] shadow-sm' : 'text-[var(--lx-text-2)]')}>{text}</button>
    ))}
  </div>
);
const Empty = ({ children }: { children: React.ReactNode }) => <div className="text-sm text-[var(--lx-text-2)] py-2">{children}</div>;
const Note = ({ m }: { m: { ok: boolean; text: string } | null }) => m ? <div className={cx('text-sm mt-2', m.ok ? 'text-[var(--lx-success)]' : 'text-[var(--lx-danger)]')} role="status">{m.text}</div> : null;

async function savePrefs(patch: Record<string, unknown>) { await api('/me/preferences', 'PUT', patch); }

// ---------- 常规 ----------

export function VoicePanel(){
  const [lang, setLang] = useState(() => prefs.get('dictationLang', 'auto'));
  const [voice, setVoice] = useState(() => prefs.get('voice', 'alloy'));
  const [failed,setFailed]=useState(false);
  return <>
    {failed&&<p role="alert" className="text-sm text-red-500">{tr('设置仅保存在本机，账号同步失败。')}</p>}
      <H>{tr('语音')}</H>
      <SettingRow label={tr('听写语言')} hint={tr('语音输入时优先识别的语言。')}>
        <select className={pick} aria-label={tr('听写语言')} value={lang} onChange={e => { setLang(e.target.value); prefs.set('dictationLang', e.target.value); savePrefs({ dictationLang: e.target.value === 'auto' ? '' : e.target.value }).then(()=>setFailed(false)).catch(()=>setFailed(true)); }}>
          <option value="auto">{tr('自动')}</option><option value="zh">{tr('中文')}</option><option value="en">English</option><option value="ja">{tr('日本語')}</option>
        </select>
      </SettingRow>
      <SettingRow label={tr('朗读音色')} hint={tr('用于消息下方的“朗读”，需管理员配置语音合成模型。')}>
        <select className={pick} aria-label={tr('朗读音色')} value={voice} onChange={e => { setVoice(e.target.value); prefs.set('voice', e.target.value); savePrefs({ voice: e.target.value }).then(()=>setFailed(false)).catch(()=>setFailed(true)); }}>
          {['alloy', 'echo', 'fable', 'nova', 'onyx', 'shimmer'].map(v => <option key={v} value={v}>{v}</option>)}
        </select>
      </SettingRow>
  </>
}

export function General({ theme, onTheme, allowAuto, approval, onApproval, searchMode = 'auto', onSearchMode }: { theme: Theme; onTheme: (t: Theme) => void; allowAuto: boolean; approval: 'ask' | 'auto' | 'turbo'; onApproval: (a: 'ask' | 'auto' | 'turbo') => void; searchMode?: SearchMode; onSearchMode?: (m: SearchMode) => void }) {
  const [, force] = useState(0);
  const ap = (k: Parameters<typeof getAppearance>[0]) => ({ value: getAppearance(k), onChange: (e: React.ChangeEvent<HTMLSelectElement>) => { setAppearance(k, e.target.value); force(n => n + 1); } });
  // 对话中自动生图：服务端偏好 autoImageGen，默认开
  const [smooth, setSmooth] = useState(() => streamSmoothEnabled());
  const [autoImg, setAutoImg] = useState(true);
  const [effort, setEffort] = useState(() => prefs.get('effort', 'auto'));
  const [sandboxDef, setSandboxDef] = useState(() => prefs.get('sandbox') === '1');
  useEffect(() => { api<{ preferences?: { autoImageGen?: boolean } }>('/me').then(m => setAutoImg(m.preferences?.autoImageGen !== false)).catch(() => {}); }, []);
  const fonts = <><option value="default">{tr('默认')}</option><option value="system">{tr('系统字体')}</option></>;
  return (
    <div>
      <H>{tr('外观')}</H>
      <SettingRow label={tr('界面主题')}><Seg<Theme> label={tr('界面主题')} value={theme} onChange={onTheme} options={[['system', tr('自动')], ['light', tr('浅色')], ['dark', tr('深色')]]} /></SettingRow>
      <SettingRow label={tr('语言')}><LanguageSelect className={pick} /></SettingRow>
      <SettingRow label={tr('界面字体')}><select className={pick} aria-label={tr('界面字体')} {...ap('uiFont')}>{fonts}<option value="serif">{tr('衬线')}</option></select></SettingRow>
      <SettingRow label={tr('回复字体')}><select className={pick} aria-label={tr('回复字体')} {...ap('replyFont')}>{fonts}<option value="sans">{tr('无衬线')}</option><option value="serif">{tr('衬线')}</option></select></SettingRow>
      <SettingRow label={tr('文字大小')}><select className={pick} aria-label={tr('文字大小')} {...ap('textSize')}><option value="small">{tr('小')}</option><option value="medium">{tr('中')}</option><option value="large">{tr('大')}</option></select></SettingRow>
      <SettingRow label={tr('对话宽度')}><select className={pick} aria-label={tr('对话宽度')} {...ap('width')}><option value="narrow">{tr('窄')}</option><option value="wide">{tr('宽')}</option></select></SettingRow>
      <SettingRow label={tr('动效')} hint={tr('选“减少”会关闭渐显和过渡动画。')}><select className={pick} aria-label={tr('动效')} {...ap('motion')}><option value="auto">{tr('跟随系统')}</option><option value="reduce">{tr('减少')}</option></select></SettingRow>
      <SettingRow label={tr('流式输出平滑')} hint={tr('回复生成时文字匀速、逐字地出现，而不是随网络一段一段跳出来。关闭后按收到的内容直接显示；选了“减少动效”时自动关闭。')}>
        <Switch label={tr('流式输出平滑')} checked={smooth} onChange={v => { setSmooth(v); setStreamSmooth(v); }} />
      </SettingRow>
      <H>{tr('新对话默认值')}</H>
      <p className="text-[13px] text-[var(--lx-text-2)] mb-1">{tr('这里只决定新对话开始时的状态。具体某个对话里要开关联网搜索、云端沙箱、研究、记忆、人格或生图，用输入框左下角的“+”菜单，只影响当前对话。')}</p>
      {onSearchMode && (
        <SettingRow label={tr('联网搜索')} hint={tr('自动：模型判断需要最新信息时自己搜索；始终开启：回答前先搜索；关闭：不搜索。需要管理员开放联网搜索。')}>
          <Seg<SearchMode> label={tr('联网搜索')} value={searchMode} onChange={onSearchMode} options={SEARCH_MODES.map(m => [m, SEARCH_MODE_LABEL[m]] as [SearchMode, string])} />
        </SettingRow>
      )}
      <SettingRow label={tr('思考强度')} hint={tr('新对话默认的思考档位；在输入栏的模型选择器里调整后也会记住，模型不支持的档位自动忽略。')}>
        <select className={pick} aria-label={tr('默认思考强度')} value={effort} onChange={e => { setEffort(e.target.value); prefs.set('effort', e.target.value); }}>
          <option value="auto">{tr('自动')}</option><option value="low">{tr('低')}</option><option value="medium">{tr('中')}</option><option value="high">{tr('高')}</option>
        </select>
      </SettingRow>
      <SettingRow label={tr('云端沙箱')} hint={tr('新对话默认允许模型在云端沙箱里运行代码（需要管理员开放云端沙箱）。')}>
        <Switch label={tr('新对话默认开启云端沙箱')} checked={sandboxDef} onChange={v => { setSandboxDef(v); prefs.set('sandbox', v ? '1' : '0'); }} />
      </SettingRow>
      <SettingRow label={tr('对话中自动生图')} hint={tr('开启后，在对话里说想画图、生成海报等，模型会自动调用你选好的生图模型，不需要先手动打开“生成图片”。需要管理员开放图片生成。')}>
        <Switch label={tr('对话中自动生图')} checked={autoImg} onChange={v => { setAutoImg(v); savePrefs({ autoImageGen: v }).catch(() => setAutoImg(!v)); }} />
      </SettingRow>
      {allowAuto && (
        <>
          <SettingRow label={tr('工具执行模式')} hint={tr('手动询问：写入或命令先确认；自动：授权目录内自动放行；Turbo：放行任意非高危本机与工具操作（无需预授目录），高危操作始终需确认。所有模式均支持 AI 自主申报所需文件与操作。')}>
            <select className={pick} value={approval} onChange={e => onApproval(e.target.value as 'ask' | 'auto' | 'turbo')} aria-label={tr('工具执行模式')}>
              <option value="ask">{tr('手动询问')}</option>
              <option value="auto">{tr('自动')}</option>
              <option value="turbo">{tr('Turbo（非高危放行）')}</option>
            </select>
          </SettingRow>
        </>
      )}
      <DesktopUpdateSection />
    </div>
  );
}

function DesktopUpdateSection() {
  const updater = getHost().updater;
  const [st, setSt] = useState<HostUpdaterState | null>(null);
  useEffect(() => {
    if (!updater) return;
    void updater.get().then(setSt).catch(() => {});
    return updater.onState(setSt);
  }, [updater]);
  if (!updater) return null;
  const statusHint = !st ? tr('正在读取版本信息…')
    : st.status === 'disabled' ? tr('当前版本 v{0}（开发版不自动检查更新）', st.currentVersion)
    : st.status === 'checking' ? tr('当前版本 v{0} · 正在检查新版本…', st.currentVersion)
    : st.status === 'available' ? tr('发现新版本 v{0}，正在准备下载…', st.latestVersion ?? '')
    : st.status === 'downloading' ? tr('正在下载新版本 v{0}（{1}%）', st.latestVersion ?? '', st.percent ?? 0)
    : st.status === 'downloaded' ? tr('新版本 v{0} 已下载完成，重启应用即可安装', st.latestVersion ?? '')
    : st.status === 'installing' ? tr('正在安装新版本 v{0} 并准备重启…', st.latestVersion ?? '')
    : st.status === 'up_to_date' ? tr('当前版本 v{0} · 已是最新版本', st.currentVersion)
    : st.status === 'error' ? tr('当前版本 v{0} · 更新失败：{1}', st.currentVersion, st.error ?? tr('网络异常'))
    : tr('当前版本 v{0}', st.currentVersion);
  return (
    <>
      <H>{tr('软件更新')}</H>
      <SettingRow label={hostPlatform() === 'macos' ? tr('macOS 桌面端更新') : tr('Windows 桌面端更新')} hint={statusHint}>
        {st?.status === 'installing' ? (
          <Button variant="primary" disabled>{tr('正在重启安装…')}</Button>
        ) : st?.status === 'downloaded' ? (
          <Button variant="primary" onClick={() => void updater.install()}>{tr('重启并安装')}</Button>
        ) : (
          <Button disabled={st?.status === 'checking' || st?.status === 'downloading' || st?.status === 'disabled'} onClick={() => void updater.check(false)}>
            {st?.status === 'checking' ? tr('检查中…') : st?.status === 'downloading' ? tr('下载中 {0}%', st.percent ?? 0) : tr('检查更新')}
          </Button>
        )}
      </SettingRow>
      {st?.status === 'downloading' && (
        <div className="pt-1 pb-2">
          <div className="h-1.5 w-full rounded-full bg-[var(--lx-hover)] overflow-hidden">
            <div className="h-full bg-[var(--lx-accent)] transition-[width] duration-200" style={{ width: `${Math.max(4, st.percent ?? 0)}%` }} />
          </div>
        </div>
      )}
      {st?.notes && (st.status === 'available' || st.status === 'downloading' || st.status === 'downloaded') && (
        <div className="text-[13px] text-[var(--lx-text-2)] pt-1">{tr('更新内容：')}{st.notes}</div>
      )}
    </>
  );
}

// ---------- 账户 ----------

type MeFull = { id: string; email: string; displayName?: string; avatarUrl?: string | null; balance: number; balanceAmount?: number; plan?: string };

export function ProfilePanel({ email, onChanged }: { email: string; onChanged: () => void }) {
  const [me, setMe] = useState<MeFull | null>(null);
  const [name, setName] = useState('');
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null);
  const [del, setDel] = useState(false);
  const [pw, setPw] = useState('');
  const [cropFile, setCropFile] = useState<File | null>(null);
  useEffect(() => { api<MeFull>('/me').then(m => { setMe(m); setName(m.displayName ?? ''); }).catch(() => {}); }, []);

  async function saveName(e: React.FormEvent) {
    e.preventDefault(); setMsg(null);
    try { await api('/me', 'PATCH', { displayName: name.trim() }); patchProfile({ displayName: name.trim() }); setMsg({ ok: true, text: tr('已保存') }); onChanged(); } catch (x) { setMsg({ ok: false, text: failMsg(x) }); }
  }
  // 选图后先进裁剪框（自动铺满居中，可手动调整），确定后上传裁好的 512×512 图（POST /me/avatar）
  function avatar(e: React.ChangeEvent<HTMLInputElement>) {
    const f = e.target.files?.[0]; e.target.value = '';
    if (f) { setMsg(null); setCropFile(f); }
  }
  function avatarSaved(url: string) {
    setCropFile(null);
    setMe(m => (m ? { ...m, avatarUrl: url } : m));
    patchProfile({ avatarUrl: url }); // 侧边栏、账户菜单、账号列表立即换成新头像（新地址，不会命中旧缓存）
    setMsg({ ok: true, text: tr('头像已更新') });
  }
  async function clearAvatar() {
    setMsg(null);
    try { await api('/me/avatar', 'DELETE'); setMe(m => (m ? { ...m, avatarUrl: null } : m)); patchProfile({ avatarUrl: null }); setMsg({ ok: true, text: tr('已移除头像') }); } catch (x) { setMsg({ ok: false, text: failMsg(x) }); }
  }
  async function remove(e: React.FormEvent) {
    e.preventDefault(); setMsg(null);
    try {
      await api('/me', 'DELETE', { password: pw });
      // 账号已删除：从本机账号列表移除；有其它已保存账号时切过去，否则回登录页
      if (me?.id) await signOutAccount(me.id); else { setTokens(null); location.reload(); }
    } catch (x) { setMsg({ ok: false, text: failMsg(x) }); }
  }
  return (
    <div>
      <H>{tr('个人资料')}</H>
      <div className="flex items-center gap-4 py-3.5 border-b border-[var(--lx-border)]">
        <Avatar name={me?.displayName || email} src={me?.avatarUrl} size={56} className="text-xl" />
        <label className="inline-flex items-center h-9 px-3 rounded-lg border border-[var(--lx-border-strong)] bg-[var(--lx-surface)] text-[14px] cursor-pointer hover:bg-[var(--lx-hover)] focus-within:ring-2 focus-within:ring-[var(--lx-accent)]">
          {me?.avatarUrl ? tr('更换头像') : tr('上传头像')}<input type="file" accept="image/png,image/jpeg,image/webp,image/gif" className="sr-only" onChange={avatar} />
        </label>
        {me?.avatarUrl && <Button variant="ghost" size="sm" onClick={clearAvatar}>{tr('移除')}</Button>}
      </div>
      {cropFile && <AvatarCropper file={cropFile} onClose={() => setCropFile(null)} onDone={avatarSaved} />}
      <form onSubmit={saveName} className="py-3.5 border-b border-[var(--lx-border)]">
        <label className="flex flex-col gap-1.5 text-[15px]">{tr('显示名称')}<div className="flex gap-2"><Input value={name} maxLength={40} onChange={e => setName(e.target.value)} placeholder={tr('别人看到的名字')} /><Button type="submit" className="shrink-0">{tr('保存')}</Button></div>
        </label>
      </form>
      <SettingRow label={tr('邮箱')}>{email}</SettingRow>
      {hostPlatform() === 'web' && <RememberRow />}
      <Note m={msg} />
      <H>{tr('危险操作')}</H>
      <SettingRow label={tr('删除账户')} hint={tr('会永久删除你的对话、记忆、项目和文件，无法恢复。')}>
        <Button onClick={() => setDel(!del)}>{del ? tr('取消') : tr('删除账户…')}</Button>
      </SettingRow>
      {del && (
        <form onSubmit={remove} className="flex gap-2 mt-2">
          <Input type="password" autoComplete="current-password" placeholder={tr('输入密码以确认')} aria-label={tr('密码')} value={pw} onChange={e => setPw(e.target.value)} required />
          <Button type="submit" variant="quiet" className="!text-[var(--lx-danger)] shrink-0">{tr('永久删除')}</Button>
        </form>
      )}
    </div>
  );
}

/** 网页端“在此设备记住账号”：开启时登录状态与已添加的账号（只有刷新令牌，不含密码）存在本浏览器 localStorage，
 *  关闭后改存 sessionStorage，关闭标签页即需重新登录。桌面端令牌在系统凭据库里，不显示此项 */
function RememberRow() {
  const [on, setOn] = useState(rememberDevice);
  return (
    <SettingRow label={tr('在此设备记住账号')} hint={tr('开启后关闭浏览器也保持登录，并可在账户菜单里快速切换已添加的账号。公用电脑请关闭：关闭后只在当前标签页有效。')}>
      <Switch label={tr('在此设备记住账号')} checked={on} onChange={v => { setRememberDevice(v); setOn(v); }} />
    </SettingRow>
  );
}

// ---------- 隐私 ----------

export function PrivacyPanel({ onChanged }: { onChanged: () => void }) {
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null);
  const [busy, setBusy] = useState(false);
  const [keepPinned, setKeepPinned] = useState(true);
  async function exportData() {
    setBusy(true); setMsg(null);
    try {
      const r = await apiRaw('/me/export');
      if (!r.ok) throw new ApiError(r.status, 'export', tr('导出失败'));
      const blob = await r.blob();
      const a = document.createElement('a');
      a.href = URL.createObjectURL(blob); a.download = 'lunaris-export.zip'; a.click();
      setTimeout(() => URL.revokeObjectURL(a.href), 1000);
      setMsg({ ok: true, text: tr('已开始下载') });
    } catch (x) { setMsg({ ok: false, text: failMsg(x) }); } finally { setBusy(false); }
  }
  async function clearChats() {
    if (!(await confirmDialog({ title: tr('删除全部对话'), message: keepPinned ? tr('删除全部对话（置顶的保留）？此操作无法恢复。') : tr('删除全部对话？此操作无法恢复。'), danger: true }))) return;
    setBusy(true); setMsg(null);
    try { await api(`/chats?keepPinned=${keepPinned}`, 'DELETE'); setMsg({ ok: true, text: tr('已删除') }); onChanged(); } catch (x) { setMsg({ ok: false, text: failMsg(x) }); } finally { setBusy(false); }
  }
  return (
    <div>
      <p className="text-[13px] text-[var(--lx-text-2)] mb-2">{tr('记忆的查看、编辑、删除与导入在侧边栏“个性化市场 → 人格 → 我的”的“记忆”分区；某个对话不想读写记忆，用“+”菜单里的“临时对话”。')}</p>
      <H>{tr('你的数据')}</H>
      <SettingRow label={tr('导出我的数据')} hint={tr('打包下载你的资料、全部对话、记忆、项目和助手（不含密码与密钥）。')}><Button onClick={exportData} disabled={busy}>{tr('导出')}</Button></SettingRow>
      <SettingRow label={tr('删除全部对话')} hint={tr('只删除当前空间里属于你的对话。')}>
        <div className="flex items-center gap-3">
          <label className="inline-flex items-center gap-1.5 text-[13px] text-[var(--lx-text-2)]"><input type="checkbox" checked={keepPinned} onChange={e => setKeepPinned(e.target.checked)} />{tr('保留置顶')}</label>
          <Button variant="quiet" className="!text-[var(--lx-danger)]" onClick={clearChats} disabled={busy}>{tr('删除')}</Button>
        </div>
      </SettingRow>
      <Note m={msg} />
      <H>{tr('说明')}</H>
      <p className="text-[13px] text-[var(--lx-text-2)] leading-relaxed py-2">{tr('临时对话不会保存历史，也不会读取或写入记忆。你的对话仅用于向你提供服务；团队管理员只能看到用量合计，看不到你的私人对话。')}</p>
    </div>
  );
}

// ---------- 账单 / 使用情况 ----------

type Usage = { balance: number; balanceAmount?: number; currency?: string; plan?: string; planEndsAt?: string; records: { model: string; inputTokens: number; outputTokens: number; cachedInputTokens?: number; credits: number; costAmount?: number; createdAt: string }[] };
type Ledger = { id: number; delta: number; amount?: number; balanceAfterAmount?: number; reason: string; createdAt: string };
type Redemption = { redeemedAt: string; batchName?: string; type: string; kind?: string; credits?: number; amount?: number; plan?: string };

export function BillingPanel(p: { onChanged: () => void; focus?: 'buy' | 'redeem' }) {
  const { plan } = usePlan();
  return plan?.team ? <TeamBillingCard /> : <PersonalBilling {...p} />;
}

/** 当前空间是团队：个人套餐在个人空间里管理，团队套餐在团队设置里管理 */
function TeamBillingCard() {
  const { data: b } = useApi<TeamBillingState>('/team/billing');
  return (
    <div>
      <PlanPanel />
      <div className="mt-4 flex flex-wrap items-center gap-3">
        <p className="m-0 flex-1 min-w-[220px] text-[13px] text-[var(--lx-text-2)]">{tr('你现在在团队里，用量按团队套餐计算。要查看或购买个人套餐，请先切换到个人空间。')}</p>
        <Button onClick={openSpaces}>{tr('切换空间')}</Button>
        {b?.canManage && <Button variant="primary" onClick={() => openTeamSettings('billing')}>{tr('管理团队套餐')}</Button>}
      </div>
    </div>
  );
}

function RecurringPanel(){
  const {data:r}=useApi<{enabled:boolean;portal:boolean;status:string;cancelAtEnd:boolean;paidUntil?:string;offers:{name:string;price:string}[]}>('/billing/recurring');
  const {plan}=usePlan();
  const [busy,set]=useState(false);
  const [err,error]=useState(false);
  if(!r?.enabled)return null;
  async function open(price?:string){
    set(true);error(false);
    try{const result=await api<{url:string}>('/billing/recurring','POST',{portal:!price,price});
      getHost().openExternal(result.url);
    }catch{error(true)}finally{set(false)}
  }
  return <div className="py-4 border-b border-[var(--lx-border)]">
    <h3 className="font-medium">{tr('自动续订')}</h3>
    <p className="my-2 text-sm text-[var(--lx-text-2)]">{r.portal?(r.cancelAtEnd?tr('已安排到期停止续订'):r.status==='active'?tr('已开启自动续订'):r.status==='canceled'?tr('已取消自动续订'):tr('请前往账单门户核对付款状态')):plan?.endsAt?tr('当前套餐到期后可开通自动续订。'):tr('在 Stripe 确认价格、周期和付款方式后才会订阅。')}</p>
    <div className="flex gap-2 flex-wrap">
    {r.portal&&<Button disabled={busy} onClick={()=>open()}>{tr('付款方式与取消续订')}</Button>}
    {!plan?.endsAt&&['','expired','pending','incomplete_expired','canceled'].includes(r.status)&&r.offers.map(o=><Button key={o.price} disabled={busy} variant="primary" onClick={()=>open(o.price)}>{tr('订阅 {0}',o.name)}</Button>)}
    </div>
    {err&&<p role="alert" className="text-sm text-[var(--lx-danger)]">{tr('无法打开付款页面，请刷新并检查是否有未完成的订阅。')}</p>}
  </div>;
}

function PersonalBilling({ onChanged, focus }: { onChanged: () => void; focus?: 'buy' | 'redeem' }) {
  const [hist, setHist] = useState<{ ledger: Ledger[]; redemptions: Redemption[] } | null>(null);
  const [code, setCode] = useState('');
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null);
  const [gifts,setGifts]=useState<{kind:string;amount:number;code:string;expires:string}[]>([]);
  const redeemInput = useRef<HTMLInputElement>(null);
  const load = useCallback(() => {
    api<{gifts:typeof gifts}>('/me/gifts').then(x=>setGifts(x.gifts)).catch(()=>setGifts([]));
    api<{ ledger: Ledger[]; redemptions: Redemption[] }>('/billing/history?limit=50').then(setHist).catch(() => setHist({ ledger: [], redemptions: [] }));
  }, []);
  useEffect(load, [load]);
  const goRedeem = useCallback(() => {
    document.getElementById('lx-redeem')?.scrollIntoView({ behavior: isReducedMotion() ? 'auto' : 'smooth', block: 'start' });
    setTimeout(() => redeemInput.current?.focus({ preventScroll: true }), isReducedMotion() ? 50 : 350);
  }, []);
  // 从“升级套餐”/ 限额提示进来：滚到购买或兑换码
  useEffect(() => {
    if (!focus) return;
    const t = setTimeout(() => (focus === 'redeem' ? goRedeem() : document.getElementById('lx-buy')?.scrollIntoView({ block: 'start' })), 120);
    return () => clearTimeout(t);
  }, [focus, goRedeem]);
  async function redeem(e: React.FormEvent) {
    e.preventDefault(); setMsg(null);
    try {
      const r = await api<any>('/redeem', 'POST', { code });
      const kind = r.kind ?? r.type;
      // effect 是服务端给的中文效果说明，优先直接展示；没有时按类型拼
      setMsg({ ok: true, text: r.effect || (kind === 'credits' ? tr('已到账 {0} 额外用量积分', money(r.amount ?? r.credits)) : kind === 'reset' ? tr('已重置 5 小时与 7 天配额窗口') : tr('已开通套餐「{0}」，到期 {1}', r.plan, new Date(r.endsAt).toLocaleDateString(locale))) });
      setCode(''); load(); onChanged();
    } catch (x) { setMsg({ ok: false, text: failMsg(x) }); }
  }
  const kindText: Record<string, string> = { redeem: tr('兑换'), usage: tr('额外用量消耗'), admin_adjust: tr('管理员调整'), plan_grant: tr('套餐赠送'), invite_reward: tr('邀请奖励'), ...purchaseLedgerText };
  return (
    <div>
      <section id="lx-buy" className="scroll-mt-4" aria-label={tr('套餐与购买')}>
        <H>{tr('套餐对比与购买')}</H>
        <RecurringPanel/>
        <PlanCompare />
        <PurchaseSection onPaid={() => { load(); onChanged(); }} onRedeem={goRedeem} />
      </section>
      <section id="lx-redeem" className="scroll-mt-4" aria-label={tr('兑换码')}>
        <H>{tr('兑换码')}</H>
        <p className="text-[13px] text-[var(--lx-text-2)]">{tr('支持三类：套餐激活码（开通某档套餐）、额外用量积分码（给额外用量积分充值）、重置卡（立即重置 5 小时与 7 天配额窗口，不重置图片额度）。')}</p>
        {gifts.map(g=><button key={g.code} className="block text-sm py-2 hover:underline" type="button" onClick={()=>{setCode(g.code);goRedeem()}}>{g.kind==='credits'?tr('充值卡')+' · '+money(g.amount):tr('额度重置卡')} · {tr('{0} 到期',new Date(g.expires).toLocaleDateString(locale))} · {tr('填入兑换码')}</button>)}
        <form onSubmit={redeem} className="flex gap-2 mt-2">
          <input ref={redeemInput} placeholder={tr('输入兑换码')} aria-label={tr('兑换码')} value={code} onChange={e => setCode(e.target.value)} required className={fieldCls} style={{ ...fieldStyle, height: 38 }} />
          <Button variant="primary" type="submit" className="shrink-0">{tr('兑换')}</Button>
        </form>
        <Note m={msg} />
      </section>
      <H>{tr('当前套餐与用量')}</H>
      <PlanPanel />
      <H>{tr('账单记录')}</H>
      {hist?.ledger.length === 0 && <Empty>{tr('暂无记录')}</Empty>}
      <table className="w-full text-sm"><tbody>
        {hist?.ledger.map(r => (
          <tr key={r.id} className="border-t border-[var(--lx-border)]">
            <td className="py-2 text-[var(--lx-text-2)] whitespace-nowrap">{new Date(r.createdAt).toLocaleString(locale, { hour12: false, month: 'numeric', day: 'numeric', hour: '2-digit', minute: '2-digit' })}</td>
            <td className="py-2 px-3">{kindText[r.reason] ?? r.reason}</td>
            <td className={cx('py-2 text-right', (r.amount ?? r.delta) > 0 && 'text-[var(--lx-success)]')}>{(r.amount ?? r.delta) > 0 ? '+' : ''}{money(r.amount ?? r.delta)}</td>
          </tr>))}
      </tbody></table>
      {(hist?.redemptions.length ?? 0) > 0 && <>
        <H>{tr('兑换记录')}</H>
        {hist!.redemptions.map((r, i) => <div key={i} className="text-sm py-2 border-t border-[var(--lx-border)] flex"><span className="flex-1">{r.batchName || tr('兑换码')} · {(r.kind ?? r.type) === 'plan' ? tr('套餐「{0}」', r.plan) : (r.kind ?? r.type) === 'reset' ? tr('重置卡') : tr('{0} 额外用量积分', money(r.amount ?? r.credits))}</span><span className="text-[var(--lx-text-2)]">{new Date(r.redeemedAt).toLocaleDateString(locale)}</span></div>)}
      </>}
    </div>
  );
}

type Summary = { daily: { date: string; credits: number; costAmount?: number; inputTokens: number; outputTokens: number; cachedInputTokens?: number; requests: number; models: { model: string; credits: number; costAmount?: number; inputTokens: number; outputTokens: number; requests: number }[] }[]; totals: { credits: number; costAmount?: number; inputTokens: number; outputTokens: number; cachedInputTokens?: number; requests: number } };

export function UsagePanel() {
  const [days, setDays] = useState('30');
  const [s, setS] = useState<Summary | null>(null);
  const [failed, setFailed] = useState('');
  const tz = (() => { try { return Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'; } catch { return 'UTC'; } })();
  useEffect(() => {
    setFailed('');
    api<Summary>(`/usage/summary?days=${days}&tz=${encodeURIComponent(tz)}`).then(setS).catch(e => { setS(null); setFailed(failMsg(e)); });
  }, [days, tz]);
  const paid = billingOn(); // 计费关闭时只看 tokens 与次数，不显示金额
  const dayV = (d: Summary['daily'][number]) => paid ? d.costAmount ?? d.credits : d.inputTokens + d.outputTokens;
  const maxC = Math.max(1, ...(s?.daily ?? []).map(dayV));
  const byModel = new Map<string, { cost: number; requests: number; tokens: number }>();
  for (const d of s?.daily ?? []) for (const m of d.models ?? []) {
    const c = byModel.get(m.model) ?? { cost: 0, requests: 0, tokens: 0 };
    byModel.set(m.model, { cost: c.cost + (m.costAmount ?? m.credits), requests: c.requests + m.requests, tokens: c.tokens + m.inputTokens + m.outputTokens });
  }
  return (
    <div>
      {paid && <div className="mb-5"><PlanPanel /></div>}
      <div className="flex items-center gap-3 mb-4">
        <div className="flex-1 text-[var(--lx-text-2)] text-sm">{tr('用量明细')}</div>
        <Seg label={tr('时间范围')} value={days} onChange={setDays} options={[['7', tr('7 天')], ['30', tr('30 天')], ['90', tr('90 天')]]} />
      </div>
      {failed && <div className="text-sm text-[var(--lx-danger)] mb-3" role="alert">{failed}</div>}
      {s && <div className="grid grid-cols-2 sm:grid-cols-4 gap-3 mb-5">
        {([...(paid ? [[tr('消耗金额'), money(s.totals.costAmount ?? s.totals.credits)] as const] : []), ['Tokens', s.totals.inputTokens + s.totals.outputTokens], [tr('缓存命中输入'), s.totals.cachedInputTokens ?? 0], [tr('请求次数'), s.totals.requests]] as const).map(([k, v]) => <div key={k} className="p-4 rounded-xl bg-[var(--lx-card)]"><div className="text-xs text-[var(--lx-text-2)]">{k}</div><div className="lx-serif text-2xl mt-1">{v}</div></div>)}
      </div>}
      {(s?.daily.length ?? 0) > 0 && (
        <div className="flex items-end gap-[3px] h-28 mb-5" role="img" aria-label={tr('每日消耗')}>
          {s!.daily.map(d => <div key={d.date} title={`${d.date}${tr('：')}${paid ? money(d.costAmount ?? d.credits) : `${dayV(d)} tokens`}`} className="flex-1 min-w-[3px] rounded-sm bg-[var(--lx-accent)] opacity-80" style={{ height: `${Math.max(3, (dayV(d) / maxC) * 100)}%` }} />)}
        </div>
      )}
      <H>{tr('按模型')}</H>
      {s && byModel.size === 0 && <Empty>{tr('这段时间没有用量。')}</Empty>}
      <table className="w-full text-sm"><tbody>
        {[...byModel].map(([model, m]) => <tr key={model} className="border-t border-[var(--lx-border)]"><td className="py-2">{model}</td><td className="py-2 text-[var(--lx-text-2)]">{m.requests}{tr(' 次 · ')}{m.tokens} tokens</td>{paid && <td className="py-2 text-right">{m.cost > 0 ? "−" : ""}{money(m.cost)}</td>}</tr>)}
      </tbody></table>
    </div>
  );
}

// ---------- 价目表 ----------

type PriceItem = { id: string; displayName: string; kind: 'chat' | 'image' | 'video' | 'transcribe' | 'speech'; unit: string; locked?: boolean; minTier?: string; needTier?: string; needPlan?: { id: string; name: string; tier: number }; imageTier?: 'basic' | 'advanced'; priceInputPerM?: number; priceOutputPerM?: number; priceCacheReadPerM?: number; priceCacheWritePerM?: number; unitPrice?: number };
const kindTitle: Record<string, string> = { chat: tr('对话模型'), image: tr('图片生成'), video: tr('视频生成'), transcribe: tr('语音听写'), speech: tr('语音朗读') };

/** 价目表：当前账号可用的模型及单价（币种与符号来自服务端），不含渠道信息 */
export function PricingPanel() {
  const [d, setD] = useState<{ symbol: string; currency: string; data: PriceItem[] } | null>(null);
  const [err, setErr] = useState('');
  const [q, setQ] = useState('');
  useEffect(() => { api<{ symbol: string; currency: string; data: PriceItem[] }>('/pricing?includeLocked=1').then(setD).catch(e => setErr(failMsg(e))); }, []);
  const sym = d?.symbol;
  const m = (v?: number) => money(v ?? 0, { sym, max: 4 });
  const matched = (d?.data ?? []).filter(x => !q || x.displayName.toLowerCase().includes(q.toLowerCase()) || x.id.toLowerCase().includes(q.toLowerCase()));
  const items = matched.filter(x => !x.locked);
  const locked = matched.filter(x => x.locked);
  const kinds = (['chat', 'image', 'video', 'transcribe', 'speech'] as const).filter(k => items.some(x => x.kind === k));
  const th = 'text-left font-medium text-xs text-[var(--lx-text-2)] py-2 pr-3';
  return (
    <div>
      <p className="text-[13px] text-[var(--lx-text-2)] mb-3">{tr('按实际用量从余额中扣费，金额单位为 ')}{d ? `${d.currency}${tr('（')}${d.symbol}${tr('）')}` : '—'}{tr('。对话按每百万 tokens 计价；缓存命中的输入按“缓存读取”价，未单独定价的缓存项按输入价计。')}</p>
      {err && <div className="text-sm text-[var(--lx-danger)]" role="alert">{err}</div>}
      {d && <Input placeholder={tr('搜索模型')} aria-label={tr('搜索模型')} value={q} onChange={e => setQ(e.target.value)} className="mb-3" />}
      {d && items.length === 0 && locked.length === 0 && <Empty>{d.data.length === 0 ? tr('当前没有可用的模型。') : tr('没有匹配的模型。')}</Empty>}
      {kinds.map(k => (
        <div key={k} className="mb-5">
          <H>{kindTitle[k]}</H>
          <div className="overflow-x-auto">
            <table className="w-full text-sm">
              <thead><tr>
                <th className={th}>{tr('模型')}</th>
                {k === 'chat' ? <><th className={th}>{tr('输入 / 百万')}</th><th className={th}>{tr('输出 / 百万')}</th><th className={th}>{tr('缓存读取 / 百万')}</th><th className={th}>{tr('缓存写入 / 百万')}</th></> : <th className={th}>{tr('单价（')}{items.find(x => x.kind === k)?.unit ? tr('每{0}', items.find(x => x.kind === k)!.unit) : tr('每次')}{tr('）')}</th>}
              </tr></thead>
              <tbody>
                {items.filter(x => x.kind === k).map(x => (
                  <tr key={x.id} className="border-t border-[var(--lx-border)]">
                    <td className="py-2 pr-3">{x.displayName}{x.imageTier && <span className="ml-1.5 text-[11px] text-[var(--lx-text-2)]">{x.imageTier === 'advanced' ? tr('高级图片') : tr('基础图片')}</span>}</td>
                    {k === 'chat'
                      ? <><td className="py-2 pr-3 whitespace-nowrap">{m(x.priceInputPerM)}</td><td className="py-2 pr-3 whitespace-nowrap">{m(x.priceOutputPerM)}</td><td className="py-2 pr-3 whitespace-nowrap">{m(x.priceCacheReadPerM ?? x.priceInputPerM)}</td><td className="py-2 pr-3 whitespace-nowrap">{m(x.priceCacheWritePerM ?? x.priceInputPerM)}</td></>
                      : <td className="py-2 pr-3 whitespace-nowrap">{m(x.unitPrice)}</td>}
                  </tr>))}
              </tbody>
            </table>
          </div>
        </div>
      ))}
      {locked.length > 0 && (
        <div className="mb-5">
          <H>{tr('需升级后可用')}</H>
          <p className="text-[13px] text-[var(--lx-text-2)] mb-2">{tr('当前套餐档位不够的模型（含图片模型），灰显且不能选择；升级套餐或用套餐激活码兑换后解锁。')}</p>
          {locked.map(x => (
            <div key={x.id} className="flex items-center gap-3 py-2 border-t border-[var(--lx-border)] text-sm opacity-70">
              <span className="flex-1">{x.displayName}{x.kind !== 'chat' && <span className="ml-1.5 text-[11px] text-[var(--lx-text-2)]">{kindTitle[x.kind]}{x.imageTier ? `·${x.imageTier === 'advanced' ? tr('高级') : tr('基础')}` : ''}</span>}</span>
              <span className="text-xs text-[var(--lx-text-2)]">{tr('升级到 ')}{x.needPlan?.name ?? TIER_NAME[x.needTier ?? x.minTier ?? ''] ?? x.minTier}{tr(' 档可用')}</span>
            </div>
          ))}
        </div>
      )}
    </div>
  );
}

// ---------- 设计系统（在“产物 → 设计系统”里显示） ----------

type DS = { id: string; name: string; colors: Record<string, string>; fonts: { heading?: string; body?: string; mono?: string }; notes: string };

export function DesignPanel() {
  const [list, setList] = useState<DS[] | null>(null);
  const [edit, setEdit] = useState<Partial<DS> | null>(null);
  const [err, setErr] = useState('');
  const load = useCallback(() => { api<{ data: DS[] }>('/design-systems').then(r => setList(r.data)).catch(() => setList([])); }, []);
  useEffect(load, [load]);
  async function save(e: React.FormEvent) {
    e.preventDefault(); setErr('');
    const body = { name: edit!.name, colors: edit!.colors ?? {}, fonts: edit!.fonts ?? {}, notes: edit!.notes ?? '' };
    try { if (edit!.id) await api(`/design-systems/${edit!.id}`, 'PATCH', body); else await api('/design-systems', 'POST', body); setEdit(null); load(); } catch (x) { setErr(failMsg(x)); }
  }
  return (
    <div>
      <p className="text-[13px] text-[var(--lx-text-2)] mb-3">{tr('保存一套配色、字体和风格说明，生成网页、幻灯片等产物时让模型照着做。')}</p>
      {!edit && <Button onClick={() => setEdit({ name: '', colors: {}, fonts: {}, notes: '' })}>{tr('新建设计系统')}</Button>}
      {edit && (
        <form onSubmit={save} className="flex flex-col gap-3 p-4 rounded-xl bg-[var(--lx-card)] mb-4">
          <label className="flex flex-col gap-1 text-sm">{tr('名称')}<Input value={edit.name ?? ''} onChange={e => setEdit({ ...edit, name: e.target.value })} required maxLength={60} /></label>
          <label className="flex flex-col gap-1 text-sm">{tr('颜色（每行一个，如 primary #D97757）')}<ColorsInput value={edit.colors ?? {}} onChange={colors => setEdit({ ...edit, colors })} /></label>
          <div className="grid grid-cols-3 gap-2">
            {(['heading', 'body', 'mono'] as const).map(k => (
              <label key={k} className="flex flex-col gap-1 text-sm">{{ heading: tr('标题字体'), body: tr('正文字体'), mono: tr('等宽字体') }[k]}
                <Input value={edit.fonts?.[k] ?? ''} onChange={e => setEdit({ ...edit, fonts: { ...edit.fonts, [k]: e.target.value } })} /></label>
            ))}
          </div>
          <label className="flex flex-col gap-1 text-sm">{tr('风格说明')}<textarea className={cx(fieldCls, 'h-auto py-2')} style={fieldStyle} rows={4} value={edit.notes ?? ''} onChange={e => setEdit({ ...edit, notes: e.target.value })} placeholder={tr('圆角、留白、语气等')} /></label>
          {err && <div className="text-sm text-[var(--lx-danger)]">{err}</div>}
          <div className="flex gap-2 justify-end"><Button onClick={() => setEdit(null)}>{tr('取消')}</Button><Button type="submit" variant="primary">{tr('保存')}</Button></div>
        </form>
      )}
      {list?.length === 0 && !edit && <Empty>{tr('还没有设计系统。')}</Empty>}
      <div className="flex flex-col gap-2 mt-3">
        {list?.map(d => (
          <div key={d.id} className="p-4 rounded-xl bg-[var(--lx-card)] flex items-center gap-3">
            <div className="flex-1 min-w-0"><div className="font-medium">{d.name}</div><div className="text-xs text-[var(--lx-text-2)] truncate">{d.fonts?.heading || d.fonts?.body || tr('未设置字体')}</div></div>
            <div className="flex">{Object.values(d.colors ?? {}).slice(0, 6).map(c => <span key={c} title={c} className="h-5 w-5 rounded-full border border-[var(--lx-border-strong)] -ml-1 first:ml-0" style={{ background: c }} />)}</div>
            <button type="button" className="text-sm text-[var(--lx-text-2)] hover:text-[var(--lx-text)]" onClick={() => setEdit(d)}>{tr('编辑')}</button>
            <button type="button" className="text-sm text-[var(--lx-text-2)] hover:text-[var(--lx-text)]" onClick={async () => { if (await confirmDialog({ title: tr('删除设计系统'), message: tr('删除「{0}」？', d.name), danger: true })) { await api(`/design-systems/${d.id}`, 'DELETE'); load(); } }}>{tr('删除')}</button>
          </div>
        ))}
      </div>
    </div>
  );
}

// ---------- 回顾 ----------

type Reflection = { id: string; period: string; title?: string; content: string; createdAt: string };

export function ReflectPanel() {
  const [list, setList] = useState<Reflection[] | null>(null);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState('');
  const [open, setOpen] = useState<string | null>(null);
  const load = useCallback(() => { api<{ data: Reflection[] }>('/me/reflections').then(r => setList(r.data)).catch(() => setList([])); }, []);
  useEffect(load, [load]);
  async function gen(period: 'week' | 'month') {
    setBusy(true); setErr('');
    try { const r = await api<Reflection>('/me/reflect', 'POST', { period }); await load(); setOpen(r.id); } catch (x) { setErr(failMsg(x)); } finally { setBusy(false); }
  }
  return (
    <div>
      <p className="text-[13px] text-[var(--lx-text-2)] mb-3">{tr('让模型回顾你最近的对话，总结做了什么、有哪些进展和值得跟进的事。会调用模型，产生少量用量。')}</p>
      <div className="flex gap-2 mb-2"><Button onClick={() => gen('week')} disabled={busy}>{busy ? tr('生成中…') : tr('回顾本周')}</Button><Button onClick={() => gen('month')} disabled={busy}>{tr('回顾本月')}</Button></div>
      {err && <div className="text-sm text-[var(--lx-danger)] mb-2" role="alert">{err}</div>}
      {list?.length === 0 && <Empty>{tr('还没有回顾。')}</Empty>}
      <div className="flex flex-col gap-2 mt-3">
        {list?.map(r => (
          <div key={r.id} className="rounded-xl bg-[var(--lx-card)]">
            <button type="button" className="w-full text-left p-4 flex items-center gap-3" aria-expanded={open === r.id} onClick={() => setOpen(open === r.id ? null : r.id)}>
              <span className="flex-1">{r.title || (r.period === 'month' ? tr('月度回顾') : tr('周回顾'))}</span><span className="text-xs text-[var(--lx-text-3)]">{new Date(r.createdAt).toLocaleDateString(locale)}</span>
            </button>
            {open === r.id && <div className="px-4 pb-4 text-sm whitespace-pre-wrap leading-relaxed">{r.content}</div>}
          </div>
        ))}
      </div>
    </div>
  );
}

// ---------- 时间与专注 ----------

export type Focus = { enabled: boolean; startHour: number; endHour: number; reminderMinutes: number; breakEvery: number };
export const defaultFocus: Focus = { enabled: false, startHour: 9, endHour: 18, reminderMinutes: 0, breakEvery: 50 };

export function FocusPanel({ focus, onSaved }: { focus: Focus; onSaved: (f: Focus) => void }) {
  const [f, setF] = useState(focus);
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null);
  const hours = Array.from({ length: 24 }, (_, i) => i);
  async function save(next: Focus) {
    setF(next); setMsg(null);
    try { await savePrefs({ focus: next }); onSaved(next); } catch (x) { setMsg({ ok: false, text: failMsg(x) }); }
  }
  return (
    <div>
      <SettingRow label={tr('工作时段提醒')} hint={tr('在工作时段内，每隔一段时间提醒你休息一下。提醒只在应用打开时出现。')}><Switch label={tr('工作时段提醒')} checked={f.enabled} onChange={v => save({ ...f, enabled: v })} /></SettingRow>
      <SettingRow label={tr('工作时段')}>
        <span className="inline-flex items-center gap-2">
          <select className={pick} style={{ minWidth: 80 }} aria-label={tr('开始时间')} value={f.startHour} onChange={e => save({ ...f, startHour: Number(e.target.value) })}>{hours.map(h => <option key={h} value={h}>{String(h).padStart(2, '0')}:00</option>)}</select>{tr('至')}<select className={pick} style={{ minWidth: 80 }} aria-label={tr('结束时间')} value={f.endHour} onChange={e => save({ ...f, endHour: Number(e.target.value) })}>{hours.map(h => <option key={h} value={h}>{String(h).padStart(2, '0')}:00</option>)}</select>
        </span>
      </SettingRow>
      <SettingRow label={tr('休息提醒间隔')}>
        <select className={pick} aria-label={tr('休息提醒间隔')} value={f.breakEvery} onChange={e => save({ ...f, breakEvery: Number(e.target.value) })}>{[25, 45, 50, 60, 90].map(m => <option key={m} value={m}>{tr('每 ')}{m}{tr(' 分钟')}</option>)}</select>
      </SettingRow>
      <Note m={msg} />
    </div>
  );
}

// ---------- Code ----------

export function CodePanel() {
  const read = () => { try { return JSON.parse(prefs.get('code', '{}')); } catch { return {}; } };
  const [c, setC] = useState<{ environment?: string; permission?: string }>(read);
  const [git, setGit] = useState({ username: '', token: '', name: '', email: '' });
  const [gitSet, setGitSet] = useState<boolean | null>(null);
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null);
  useEffect(() => { api<{ configured: boolean; username?: string; name?: string; email?: string }>('/me/git').then(r => { setGitSet(r.configured); setGit(g => ({ ...g, username: r.username ?? '', name: r.name ?? '', email: r.email ?? '' })); }).catch(() => setGitSet(null)); }, []);
  const save = (n: typeof c) => { setC(n); prefs.set('code', JSON.stringify({ ...read(), ...n })); };
  async function saveGit(e: React.FormEvent) {
    e.preventDefault(); setMsg(null);
    try { await api('/me/git', 'PUT', git); setGitSet(true); setGit({ ...git, token: '' }); setMsg({ ok: true, text: tr('已保存') }); } catch (x) { setMsg({ ok: false, text: failMsg(x) }); }
  }
  return (
    <div>
      <H>{tr('新会话默认值')}</H>
      <SettingRow label={tr('运行环境')}><select className={pick} aria-label={tr('运行环境')} value={c.environment ?? 'cloud'} onChange={e => save({ ...c, environment: e.target.value })}><option value="cloud">{tr('云端沙箱')}</option>{isDesktopPlatform() && <option value="local">{tr('本机')}</option>}</select></SettingRow>
      <SettingRow label={tr('权限模式')}><select className={pick} aria-label={tr('权限模式')} value={c.permission ?? 'ask'} onChange={e => save({ ...c, permission: e.target.value })}>{PERMISSIONS.map(p => <option key={p.k} value={p.k}>{p.label}</option>)}</select></SettingRow>
      <H>{tr('Git 凭据')}</H>
      <p className="text-[13px] text-[var(--lx-text-2)] mb-3">{tr('用于在云端会话里提交和推送。令牌加密保存，保存后不会再显示。')}{gitSet ? tr('当前已配置。') : ''}</p>
      <form onSubmit={saveGit} className="grid grid-cols-2 gap-3 max-md:grid-cols-1">
        <label className="flex flex-col gap-1 text-sm">{tr('Git 用户名')}<Input value={git.username} onChange={e => setGit({ ...git, username: e.target.value })} required /></label>
        <label className="flex flex-col gap-1 text-sm">{tr('访问令牌')}<Input type="password" autoComplete="off" value={git.token} onChange={e => setGit({ ...git, token: e.target.value })} placeholder={gitSet ? tr('留空表示不修改') : ''} required={!gitSet} /></label>
        <label className="flex flex-col gap-1 text-sm">{tr('提交者名称')}<Input value={git.name} onChange={e => setGit({ ...git, name: e.target.value })} /></label>
        <label className="flex flex-col gap-1 text-sm">{tr('提交者邮箱')}<Input type="email" value={git.email} onChange={e => setGit({ ...git, email: e.target.value })} /></label>
        <div className="col-span-full flex items-center gap-3"><Button type="submit" variant="primary">{tr('保存')}</Button><Note m={msg} /></div>
      </form>
    </div>
  );
}

// ---------- 插件 ----------

type Plugin = { id: string; name: string; description: string; installed: boolean; mcpServers?: unknown[] };

export function PluginsPanel({ onChanged }: { onChanged: () => void }) {
  const [list, setList] = useState<Plugin[] | null>(null);
  const [err, setErr] = useState('');
  const load = useCallback(() => { api<{ data: Plugin[] }>('/plugins').then(r => setList(r.data)).catch(() => setList([])); }, []);
  useEffect(load, [load]);
  async function toggle(p: Plugin) {
    setErr('');
    try { await api(`/plugins/${p.id}/install`, p.installed ? 'DELETE' : 'POST'); load(); onChanged(); } catch (x) { setErr(failMsg(x)); }
  }
  return (
    <div>
      <p className="text-[13px] text-[var(--lx-text-2)] mb-3">{tr('插件由管理员配置，把一组连接器和技能打包在一起，一键安装或卸载。')}</p>
      {err && <div className="text-sm text-[var(--lx-danger)] mb-2" role="alert">{err}</div>}
      {list?.length === 0 && <Empty>{tr('管理员还没有提供插件。')}</Empty>}
      <div className="flex flex-col gap-2">
        {list?.map(p => (
          <div key={p.id} className="p-4 rounded-xl bg-[var(--lx-card)] flex items-center gap-3">
            <div className="flex-1 min-w-0"><div className="font-medium">{p.name}</div><div className="text-xs text-[var(--lx-text-2)]">{p.description}{p.mcpServers?.length ? tr(' · {0} 个连接器', p.mcpServers.length) : ''}</div></div>
            <Button onClick={() => toggle(p)} variant={p.installed ? undefined : 'primary'}>{p.installed ? tr('卸载') : tr('安装')}</Button>
          </div>
        ))}
      </div>
    </div>
  );
}
