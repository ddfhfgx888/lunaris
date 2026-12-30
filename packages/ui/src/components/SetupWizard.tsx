import { tr } from '../i18n';
import { LanguageSelect } from './LanguageSelect';
import { useState } from 'react';
import { CheckCircle2, Copy, ShieldCheck } from 'lucide-react';
import { api, ApiError, setTokens } from '../lib/api';
import { copyText } from '../lib/copy';
import { Button } from './Button';
import { fieldCls } from './ui';

/** 首次部署向导：数据库（仅在未配置时）→ 管理员 → 品牌 → 计费 → 完成。见 docs/SETUP.md。 */
const PLANS = [
  { slug: 'free', label: tr('Free（基础模型，轻度使用）') },
  { slug: 'plus', label: 'Plus' },
  { slug: 'pro', label: tr('Pro（全部模型）') },
  { slug: 'elite', label: tr('Elite（Pro 的 5 倍）') },
  { slug: 'ultra', label: tr('Ultra（Pro 的 20 倍）') },
  { slug: 'max', label: tr('Max（Pro 的 100 倍）') },
];
type Img = { filename: string; data: string };
type Step = 'database' | 'admin' | 'brand' | 'billing';

const readImage = (f: File) => new Promise<Img>((ok, fail) => {
  const r = new FileReader();
  r.onload = () => ok({ filename: f.name, data: String(r.result).split(',')[1] ?? '' });
  r.onerror = () => fail(r.error);
  r.readAsDataURL(f);
});

/** 数据库步骤结束后向导会重新挂载，令牌和步数留在内存里（不落盘） */
let remembered = '';
let didDatabase = false;
// 切换语言会刷新页面：令牌另存在本标签页的 sessionStorage 里，完成设置后删除
const TOKEN_KEY = 'lx-setup-token';
const keepToken = (v: string) => { try { if (v) sessionStorage.setItem(TOKEN_KEY, v); else sessionStorage.removeItem(TOKEN_KEY); } catch { /* 禁用存储时只是要重新填写 */ } };
const keptToken = () => { try { return sessionStorage.getItem(TOKEN_KEY) ?? ''; } catch { return ''; } };

/** 令牌可以放在地址的 #setup=…（不会发给服务器日志），读出后从地址栏抹掉 */
function takeToken() {
  const m = /[#&]setup=([0-9a-zA-Z_-]+)/.exec(location.hash);
  if (m) { history.replaceState(null, '', location.pathname + location.search); remembered = m[1]; keepToken(m[1]); }
  return remembered || keptToken();
}
export function SetupWizard({ needsDatabase, onDone }: { needsDatabase: boolean; onDone: () => void }) {
  const steps: Step[] = needsDatabase ? ['database', 'admin', 'brand', 'billing'] : ['admin', 'brand', 'billing'];
  const [step, setStep] = useState<Step>(steps[0]);
  const [token, setToken] = useState(takeToken);
  const [dbUrl, setDbUrl] = useState('postgres://lunaris:password@postgres:5432/lunaris?sslmode=disable');
  const [admin, setAdmin] = useState({ email: '', password: '', password2: '' });
  const [brand, setBrand] = useState({ name: '', siteUrl: location.origin, accent: '', registration: 'closed' });
  const [logo, setLogo] = useState<Img | null>(null);
  const [favicon, setFavicon] = useState<Img | null>(null);
  const [billing, setBilling] = useState({ enabled: false, currency: 'CNY', defaultPlan: 'free' });
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState('');
  const [ok, setOk] = useState('');
  const [completed, setCompleted] = useState(false);
  const index = steps.indexOf(step);
  const done = !needsDatabase && didDatabase ? 1 : 0;
  const adminPortalUrl = `${(brand.siteUrl.trim().replace(/\/+$/, '') || location.origin)}/app/admin`;

  const run = async (fn: () => Promise<void>) => {
    setBusy(true); setErr(''); setOk('');
    try { await fn(); } catch (e) { setErr(e instanceof ApiError ? e.message : tr('网络错误')); } finally { setBusy(false); }
  };

  const database = (test: boolean) => run(async () => {
    await api('/setup/database', 'POST', { token, url: dbUrl.trim(), test });
    if (test) { setOk(tr('连接成功')); return; }
    remembered = token; didDatabase = true;
    onDone(); // 服务已切换到完整模式：重新读取 bootstrap，从管理员步骤继续
  });

  const finish = () => run(async () => {
    const pair = await api<{ accessToken: string; refreshToken: string }>('/setup/complete', 'POST', {
      token,
      admin: { email: admin.email.trim(), password: admin.password },
      brand: { name: brand.name.trim(), siteUrl: brand.siteUrl.trim(), accent: brand.accent, logo, favicon },
      registration: brand.registration,
      billing: billing.enabled ? billing : { enabled: false },
    });
    keepToken('');
    setTokens(pair);
    setCompleted(true);
  });

  const submit = (e: React.FormEvent) => {
    e.preventDefault();
    if (step === 'database') { void database(false); return; }
    if (step === 'admin' && admin.password !== admin.password2) { setErr(tr('两次输入的密码不一致')); return; }
    if (index < steps.length - 1) { setErr(''); setStep(steps[index + 1]); return; }
    void finish();
  };

  const file = (set: (v: Img | null) => void) => async (e: React.ChangeEvent<HTMLInputElement>) => {
    const f = e.target.files?.[0];
    if (!f) { set(null); return; }
    if (f.size > 2 * 1024 * 1024) { setErr(tr('图片不能超过 2 MB')); e.target.value = ''; return; }
    set(await readImage(f));
  };

  const lbl = 'flex flex-col gap-1.5 text-sm';
  const hint = 'text-xs text-[var(--lx-text-3)]';
  const titles: Record<Step, [string, string]> = {
    database: [tr('连接数据库'), tr('使用 docker compose 自带的 PostgreSQL，或填写你自己的连接串。')],
    admin: [tr('创建管理员账号'), tr('这个账号拥有平台的全部管理权限。')],
    brand: [tr('站点信息'), tr('都可以保持默认，之后在“管理后台 → 系统 → 品牌”里修改。')],
    billing: [tr('计费（可选）'), tr('只给自己或团队用可以直接跳过：不限额、不扣费。')],
  };

  if (completed) {
    return (
      <div className="h-full overflow-y-auto bg-[var(--lx-bg)]">
        <div className="min-h-full grid place-items-center p-6">
          <div className="w-full max-w-md flex flex-col gap-4 rounded-2xl border border-[var(--lx-border)] bg-[var(--lx-surface)] p-6">
            <div className="flex items-center gap-2.5 text-[#16A34A]">
              <CheckCircle2 size={22} />
              <span className="text-xs font-medium uppercase tracking-wider">{tr('初始化完成')}</span>
            </div>
            <h1 className="lx-serif text-2xl">{tr('系统已准备就绪')}</h1>
            <p className="text-sm text-[var(--lx-text-2)] leading-relaxed">
              {tr('本系统采用用户端与企业内部门户分离设计：普通用户端不包含管理或客服入口，请妥善收藏下方企业内部管理入口。')}
            </p>
            <div className="rounded-xl border border-[var(--lx-border)] bg-[var(--lx-bg)] p-3.5 flex flex-col gap-2">
              <div className="flex items-center gap-1.5 text-xs font-medium text-[var(--lx-text-2)]">
                <ShieldCheck size={14} className="text-[var(--lx-accent)]" />
                {tr('企业内部管理与客服入口')}
              </div>
              <div className="flex items-center gap-2">
                <code className="flex-1 min-w-0 truncate text-xs font-mono text-[var(--lx-text)]">{adminPortalUrl}</code>
                <Button size="sm" onClick={() => copyText(adminPortalUrl)}><Copy size={13} />{tr('复制')}</Button>
              </div>
              <div className="text-[11.5px] text-[var(--lx-text-3)]">
                {tr('管理员、运营专员与客服坐席统一从此入口登录；用户端地址为 {0}', `${(brand.siteUrl.trim().replace(/\/+$/, '') || location.origin)}/app/`)}
              </div>
            </div>
            <div className="flex flex-col gap-2 pt-1">
              <Button variant="primary" onClick={() => { location.assign('/app/admin'); }}>
                {tr('进入企业管理后台并配置模型')}
              </Button>
              <Button onClick={onDone}>{tr('前往用户端')}</Button>
            </div>
          </div>
        </div>
      </div>
    );
  }

  return (
    <div className="h-full overflow-y-auto bg-[var(--lx-bg)]">
      <div className="min-h-full grid place-items-center p-6">
        <form onSubmit={submit} className="w-full max-w-md flex flex-col gap-4">
          <div className="flex items-center justify-between gap-3">
            <div className={hint}>{tr('首次设置 · 第 ')}{index + 1 + done} / {steps.length + done}{tr(' 步')}</div>
            <LanguageSelect className="text-xs bg-transparent text-[var(--lx-text-2)] rounded-md px-1 py-0.5" />
          </div>
          <h1 className="lx-serif text-3xl">{titles[step][0]}</h1>
          <p className="text-sm text-[var(--lx-text-2)] -mt-2">{titles[step][1]}</p>

          {index === 0 && (
            <label className={lbl}>{tr('初始化令牌')}<input className={fieldCls} value={token} onChange={e => { setToken(e.target.value); keepToken(e.target.value); }} required autoComplete="off" />
              <span className={hint}>{tr('在服务启动日志里（字段 setupToken）。用 docker 部署时执行 docker compose logs backend。')}</span>
            </label>
          )}

          {step === 'database' && (
            <label className={lbl}>{tr('PostgreSQL 连接串')}<input className={fieldCls} value={dbUrl} onChange={e => setDbUrl(e.target.value)} required autoComplete="off" spellCheck={false} />
              <span className={hint}>{tr('保存在服务器本地的配置文件里，不会回传。')}</span>
            </label>
          )}

          {step === 'admin' && (<>
            <label className={lbl}>{tr('邮箱')}<input className={fieldCls} type="email" autoComplete="username" value={admin.email} onChange={e => setAdmin({ ...admin, email: e.target.value })} required /></label>
            <label className={lbl}>{tr('密码（至少 8 位）')}<input className={fieldCls} type="password" autoComplete="new-password" minLength={8} value={admin.password} onChange={e => setAdmin({ ...admin, password: e.target.value })} required /></label>
            <label className={lbl}>{tr('再输一次')}<input className={fieldCls} type="password" autoComplete="new-password" minLength={8} value={admin.password2} onChange={e => setAdmin({ ...admin, password2: e.target.value })} required /></label>
          </>)}

          {step === 'brand' && (<>
            <label className={lbl}>{tr('产品名称')}<input className={fieldCls} placeholder="Lunaris" maxLength={40} value={brand.name} onChange={e => setBrand({ ...brand, name: e.target.value })} /></label>
            <label className={lbl}>{tr('对外访问地址（域名）')}<input className={fieldCls} type="url" placeholder="https://chat.example.com" value={brand.siteUrl} onChange={e => setBrand({ ...brand, siteUrl: e.target.value })} /></label>
            <label className={lbl}>{tr('Logo（PNG / SVG / WebP，可不传）')}<input className={fieldCls} type="file" accept="image/png,image/svg+xml,image/webp,image/jpeg" onChange={file(setLogo)} /></label>
            <label className={lbl}>{tr('网站图标（可不传）')}<input className={fieldCls} type="file" accept="image/png,image/svg+xml,image/x-icon" onChange={file(setFavicon)} /></label>
            <label className={lbl}>{tr('主色（可留空）')}<input className={fieldCls} placeholder="#3366ff" pattern="#[0-9a-fA-F]{6}" value={brand.accent} onChange={e => setBrand({ ...brand, accent: e.target.value })} /></label>
            <label className={lbl}>{tr('注册方式')}<select className={fieldCls} value={brand.registration} onChange={e => setBrand({ ...brand, registration: e.target.value })}>
                <option value="closed">{tr('不开放注册（仅管理员邀请）')}</option>
                <option value="open">{tr('开放注册')}</option>
                <option value="approval">{tr('注册后需审核')}</option>
                <option value="invite_only">{tr('凭邀请码注册')}</option>
              </select>
            </label>
          </>)}

          {step === 'billing' && (<>
            <label className="flex items-center gap-2 text-sm"><input type="checkbox" checked={billing.enabled} onChange={e => setBilling({ ...billing, enabled: e.target.checked })} />{tr('启用套餐与计费')}</label>
            {billing.enabled && (<>
              <label className={lbl}>{tr('币种')}<select className={fieldCls} value={billing.currency} onChange={e => setBilling({ ...billing, currency: e.target.value })}>
                  {['CNY', 'USD', 'EUR', 'GBP', 'JPY'].map(c => <option key={c}>{c}</option>)}
                </select>
              </label>
              <label className={lbl}>{tr('新用户默认套餐')}<select className={fieldCls} value={billing.defaultPlan} onChange={e => setBilling({ ...billing, defaultPlan: e.target.value })}>
                  {PLANS.map(p => <option key={p.slug} value={p.slug}>{p.label}</option>)}
                </select>
                <span className={hint}>{tr('额度、价格和支付渠道之后在“管理后台”里调整。')}</span>
              </label>
            </>)}
            <p className={hint}>{tr('完成后会引导你添加第一个模型渠道：选择接口类型（OpenAI 兼容、Gemini、Anthropic、Vertex、Azure、Bedrock、OpenRouter…），填写地址和 Key。')}</p>
          </>)}

          {err && <div className="text-sm text-[var(--lx-danger)]" role="alert">{err}</div>}
          {ok && <div className="text-sm text-[var(--lx-text-2)]" role="status">{ok}</div>}

          <div className="flex gap-2 justify-end">
            {index > 0 && <Button onClick={() => { setErr(''); setStep(steps[index - 1]); }} disabled={busy}>{tr('上一步')}</Button>}
            {step === 'database' && <Button onClick={() => void database(true)} disabled={busy || !token}>{tr('测试连接')}</Button>}
            <Button variant="primary" type="submit" disabled={busy}>{step === 'database' ? tr('保存并继续') : index < steps.length - 1 ? tr('下一步') : tr('完成设置')}</Button>
          </div>
        </form>
      </div>
    </div>
  );
}
