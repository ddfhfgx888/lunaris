import { tr } from '@lunaris/ui';
import { confirmDialog, useEscapeLayer, useFocusTrap } from '@lunaris/ui';
import { FolderPlus, MoreHorizontal, Pencil, Plus, RefreshCw, Trash2, X } from 'lucide-react';
import { useEffect, useRef, useState, type ReactNode } from 'react';
import type { AgentServerInfo, AgentState, AppSettings, Mode } from '../electron/bridge.ts';
import { L } from './lunaris.ts';

const MODES: Array<{ v: Mode; label: string }> = [{ v: 'allow', label: tr('允许') }, { v: 'ask', label: tr('询问') }, { v: 'deny', label: tr('禁止') }];

function Switch({ on, onChange, label }: { on: boolean; onChange: (v: boolean) => void; label: string }) {
  return <button role="switch" aria-checked={on} aria-label={label} className={`dk-switch ${on ? 'on' : ''}`} onClick={() => onChange(!on)}><span /></button>;
}

function ModeSelect({ value, onChange, label }: { value: Mode; onChange: (m: Mode) => void; label: string }) {
  return (
    <select className="dk-select" value={value} aria-label={label} onChange={e => onChange(e.target.value as Mode)}>
      {MODES.map(m => <option key={m.v} value={m.v}>{m.label}</option>)}
    </select>
  );
}

function Card({ title, sub, children, action }: { title: string; sub?: string; children: ReactNode; action?: ReactNode }) {
  return (
    <section className="dk-card">
      <div className="dk-card-head">
        <div><h3>{title}</h3>{sub && <p>{sub}</p>}</div>
        {action}
      </div>
      {children}
    </section>
  );
}

const STATUS: Record<AgentState['connection'], string> = { online: tr('已连接'), connecting: tr('正在连接…'), retrying: tr('连接断开，正在重试…'), off: tr('未连接') };

export function AgentPanel({ state, settings, onSettings, onClose }: {
  state: AgentState; settings: AppSettings; onSettings: (patch: Partial<AppSettings>) => void; onClose: () => void;
}) {
  const [editing, setEditing] = useState<AgentServerInfo | 'new' | null>(null);
  const [busy, setBusy] = useState<string | null>(null);
  const [notice, setNotice] = useState('');
  const panelRef = useRef<HTMLDivElement>(null);
  useEscapeLayer(!editing, onClose);
  useFocusTrap(panelRef, !editing);

  const run = async (key: string, f: () => Promise<string | null | void>) => {
    setBusy(key); setNotice('');
    try { const err = await f(); if (err) setNotice(err); } catch (e) { setNotice(e instanceof Error ? e.message : String(e)); }
    setBusy(null);
  };

  return (
    <div className="dk-backdrop" onPointerDown={e => { if (e.target === e.currentTarget) onClose(); }}>
      <div ref={panelRef} tabIndex={-1} className="dk-modal dk-panel" role="dialog" aria-modal="true" aria-label={tr('本地 Agent 与连接器')}>
        <header className="dk-panel-head">
          <h2 className="lx-serif">{tr('本地 Agent 与连接器')}</h2>
          <button className="dk-icon" onClick={onClose} aria-label={tr('关闭')}><X size={18} strokeWidth={1.7} /></button>
        </header>
        <div className="dk-panel-body">
          <Card title={tr('本地 Agent')} sub={tr('开启后，AI 可在授权目录中读写文件、执行终端命令并调用本机 MCP 服务。切换到 Turbo 模式可直接执行任意非高危操作；其他模式下 AI 也可主动申报所需文件与操作，高危操作始终需确认。')}>
            <div className="dk-row">
              <span>{tr('启用本地 Agent')}</span>
              <Switch on={state.enabled} label={tr('启用本地 Agent')} onChange={v => void run('enable', () => L.agent.setEnabled(v))} />
            </div>
            <div className="dk-row">
              <span>{tr('在聊天里允许 AI 使用本机工具')}<small>{tr('关闭后 AI 看不到这台电脑上的任何工具')}</small></span>
              <Switch on={settings.desktopTools} label={tr('在聊天里使用本机工具')} onChange={v => onSettings({ desktopTools: v })} />
            </div>
            <div className={`dk-status ${state.connection}`}>
              <i /> {state.enabled ? `${STATUS[state.connection]}${state.connection === 'online' ? tr(' · 本机名「{0}」· 已向服务器声明 {1} 个工具', state.deviceName, state.registered) : state.error ? `${tr('（')}${state.error}${tr('）')}` : ''}` : tr('已关闭，AI 不会在本机执行任何操作')}
            </div>
            {state.halted && (
              <div className="dk-warn">
                {state.halted} <button className="dk-btn sm" onClick={() => void run('reconnect', () => L.agent.reconnect())}>{tr('重新连接')}</button>
              </div>
            )}
          </Card>

          <Card title={tr('远程控制（只读）')} sub={tr('允许你登录同一账号的其他设备（手机、网页）让 AI 读取下面勾选的文件夹。默认开启，但只有你勾选的文件夹才能被读取（一个都不勾就什么也读不到）；只能读，不能写入、删除或执行命令。')}>
            <div className="dk-row">
              <span>{tr('允许从其他设备远程控制这台电脑（只读）')}<small>{tr('开启后，其他设备上的对话可以读取你勾选的文件夹里的文件')}</small></span>
              <Switch on={state.remote.enabled} label={tr('允许从其他设备远程控制这台电脑')} onChange={async v => {
                if (v && !(await confirmDialog({
                  title: tr('开启远程只读访问'),
                  message: tr('开启后，你登录同一账号的其他设备（手机、网页）可以让 AI 读取你勾选的文件夹里的文件。\n\n文件内容会经过服务器转给模型供应商处理；服务器只保存截断后的结果。默认只读，不会修改文件或执行命令。\n\n你可以随时在窗口顶部的橙色横条点“停止”，或在这里关闭。'),
                  confirmText: tr('确定开启'),
                  danger: false,
                }))) return;
                void L.agent.setRemote({ enabled: v });
              }} />
            </div>
            {state.remote.enabled && (
              <>
                {state.proto === 1 && <div className="dk-warn">{tr('这台电脑当前只能本机自用（已注册的电脑数量达到上限），其他设备暂时看不到它。')}</div>}
                {state.roots.length === 0 && <div className="dk-muted">{tr('先在上面的“授权文件夹”里添加文件夹，再回来勾选允许远程访问的。')}</div>}
                {state.roots.map(r => (
                  <label key={r} className="dk-row">
                    <code className="dk-path" title={r}>{r}</code>
                    <input type="checkbox" aria-label={tr('允许远程访问 {0}', r)} checked={state.remote.roots.includes(r)}
                      onChange={e => void L.agent.setRemote({ roots: e.target.checked ? [...state.remote.roots, r] : state.remote.roots.filter(x => x !== r) })} />
                  </label>
                ))}
                {state.roots.length > 0 && state.remote.roots.length === 0 && <div className="dk-warn">{tr('还没有勾选任何文件夹，其他设备暂时读不到东西。')}</div>}
                <div className="dk-row">
                  <span>{tr('远程操作上限')}<small>{tr('当前版本远程只支持只读；写入、删除和命令之后开放，到时也会按这个上限和你的确认来')}</small></span>
                  <select className="dk-select" aria-label={tr('远程操作上限')} value={state.remote.maxMode} onChange={e => void L.agent.setRemote({ maxMode: e.target.value as 'plan' | 'ask' | 'auto' })}>
                    <option value="plan">{tr('只读')}</option><option value="ask">{tr('每次询问')}</option><option value="auto">{tr('自动')}</option>
                  </select>
                </div>
              </>
            )}
          </Card>

          <Card title={tr('授权文件夹')} sub={tr('文件工具只能访问这些文件夹及其子文件夹；命令的工作目录也必须在其中。')}
            action={<button className="dk-btn sm" onClick={() => void L.agent.addRoot()}><FolderPlus size={15} strokeWidth={1.8} />{tr(' 添加文件夹')}</button>}>
            {state.roots.length === 0 && <div className="dk-muted">{tr('还没有授权文件夹，文件和命令工具暂不可用。')}</div>}
            {state.roots.map(r => (
              <div key={r} className="dk-row">
                <code className="dk-path" title={r}>{r}</code>
                <button className="dk-btn sm" onClick={() => void L.agent.removeRoot(r)}>{tr('移除')}</button>
              </div>
            ))}
          </Card>

          <Card title={tr('工具权限')} sub={tr('允许：直接执行；询问：每次弹出确认；禁止：不向 AI 提供该工具。删除和高风险命令始终会询问。')}>
            {state.tools.map(t => (
              <div key={t.name} className="dk-row">
                <span>{t.label}<small>{t.name} · {t.description}</small></span>
                <ModeSelect value={t.mode} label={tr('{0} 权限', t.label)} onChange={m => void L.agent.setMode(t.name, m)} />
              </div>
            ))}
          </Card>

          <Card title={tr('技能同步')} sub={tr('把你启用的技能下载到本机（{0}），登录后会自动同步一次。', /mac/i.test(navigator.userAgent) ? '~/Library/Application Support/Lunaris/skills' : '%APPDATA%\\Lunaris\\skills')}>
            <SkillSyncRow />
          </Card>

          <Card title={tr('本地 MCP 服务器')} sub={tr('在本机启动的 stdio 服务器（npx、uvx 等）。可直接粘贴 Claude Desktop 格式的 mcpServers 配置。远程 MCP 请在「个性化市场」里添加。')}
            action={<button className="dk-btn sm" onClick={() => setEditing('new')}><Plus size={15} strokeWidth={1.8} />{tr(' 添加服务器')}</button>}>
            <RuntimeRow state={state} settings={settings} onSettings={onSettings} onNotice={setNotice} />
            {notice && <div className="dk-warn">{notice}</div>}
            {state.servers.length === 0 && <div className="dk-muted">{tr('还没有本地 MCP 服务器。')}</div>}
            {state.servers.map(s => (
              <div key={s.name} className="dk-server">
                <div className="dk-row">
                  <span>
                    {s.name}
                    <small className="mono">{s.command} {s.args.join(' ')}{s.envKeys.length ? tr('  · 环境变量 {0}（已加密）', s.envKeys.join(', ')) : ''}</small>
                    <small className={s.running ? 'ok' : s.error ? 'err' : ''}>{!s.enabled ? tr('已停用') : s.running ? tr('运行中 · {0} 个工具', s.tools.length) : s.error ? tr('启动失败：{0}', s.error) : tr('正在启动…')}</small>
                  </span>
                  <span className="dk-tools">
                    <Switch on={s.enabled} label={tr('启用 {0}', s.name)} onChange={v => void run(`t${s.name}`, () => L.agent.mcpToggle(s.name, v))} />
                    <button className="dk-icon" disabled={busy === `r${s.name}`} aria-label={tr('重启')} title={tr('重启')} onClick={() => void run(`r${s.name}`, () => L.agent.mcpRestart(s.name))}><RefreshCw size={15} strokeWidth={1.8} /></button>
                    <button className="dk-icon" aria-label={tr('编辑')} title={tr('编辑')} onClick={() => setEditing(s)}><Pencil size={15} strokeWidth={1.8} /></button>
                    <button className="dk-icon" aria-label={tr('删除')} title={tr('删除')} onClick={async () => { if (await confirmDialog({ title: tr('删除本地 MCP 服务器'), message: tr('确定删除「{0}」吗？', s.name), danger: true })) void L.agent.mcpRemove(s.name); }}><Trash2 size={15} strokeWidth={1.8} /></button>
                  </span>
                </div>
                {s.tools.length > 0 && (
                  <details className="dk-details">
                    <summary>{tr('工具（')}{s.tools.length}{tr('）')}</summary>
                    {s.tools.map(t => (
                      <div key={t.name} className="dk-row sub">
                        <span>{t.toolName}<small>{t.description}</small></span>
                        <ModeSelect value={t.mode} label={tr('{0} 权限', t.toolName)} onChange={m => void L.agent.setMode(t.name, m)} />
                      </div>
                    ))}
                  </details>
                )}
              </div>
            ))}
          </Card>

          <Card title={tr('执行记录')} sub={tr('最近在这台电脑上执行的操作。')}>
            {state.log.length === 0 && <div className="dk-muted">{tr('暂无记录')}</div>}
            {state.log.slice(0, 50).map(e => (
              <div key={`${e.callId}${e.at}`} className="dk-log" title={e.output}>
                <i className={e.status} />
                <span className="t">{new Date(e.at).toLocaleTimeString()}</span>
                <span className="n">{e.remote ? tr('远程·{0} ', e.remote) : ''}{e.tool}</span>
                <span className="s">{e.summary}</span>
              </div>
            ))}
          </Card>
        </div>
      </div>
      {editing && <ServerForm initial={editing === 'new' ? null : editing} onClose={() => setEditing(null)} onNotice={setNotice} />}
    </div>
  );
}

/** 本地 MCP 常用 npx / uvx 启动；本机没有时可以一键下载托管的 bun / uv（先校验 SHA-256）。 */
function SkillSyncRow() {
  const [busy, setBusy] = useState(false);
  const [msg, setMsg] = useState('');
  const run = async () => { setBusy(true); setMsg(await L.agent.syncSkills()); setBusy(false); };
  return (
    <div className="dk-row" style={{ borderTop: 0 }}>
      <span>{tr('启用的技能')}<small>{msg || tr('点击“立即同步”下载新增和更新的技能')}</small></span>
      <button className="dk-btn sm" disabled={busy} onClick={() => void run()}>{busy ? tr('同步中…') : tr('立即同步')}</button>
    </div>
  );
}

function RuntimeRow({ state, settings, onSettings, onNotice }: { state: AgentState; settings: AppSettings; onSettings: (p: Partial<AppSettings>) => void; onNotice: (m: string) => void }) {
  const [busy, setBusy] = useState<'bun' | 'uv' | null>(null);
  const [progress, setProgress] = useState('');
  const [mirror, setMirror] = useState(false);
  useEffect(() => L.agent.onRuntimeProgress(p => setProgress(p.text)), []);
  const install = async (id: 'bun' | 'uv') => {
    setBusy(id); setProgress(''); onNotice('');
    const err = await L.agent.installRuntime(id);
    setBusy(null);
    onNotice(err ? tr('安装 {0} 失败：{1}', id, err) : '');
    setProgress(err ? '' : tr('{0} 已安装', id));
  };
  const r = state.runtimes;
  return (
    <div className="dk-runtime">
      <div className="dk-row" style={{ borderTop: 0 }}>
        <span>{tr('运行环境')}<small>npx{tr('（')}Node.js{tr('）')}{r.npx ? tr('可用') : tr('不可用')} · uvx{tr('（')}uv{tr('）')}{r.uvx ? tr('可用') : tr('不可用')}{tr('；缺少时可下载托管版 bun / uv 代替')}</small></span>
        <span className="dk-tools">
          {r.bun !== 'system' && <button className="dk-btn sm" disabled={!!busy || r.bun === 'managed'} onClick={() => void install('bun')}>{r.bun === 'managed' ? tr('bun 已安装') : busy === 'bun' ? tr('安装中…') : tr('安装 bun')}</button>}
          {r.uv !== 'system' && <button className="dk-btn sm" disabled={!!busy || r.uv === 'managed'} onClick={() => void install('uv')}>{r.uv === 'managed' ? tr('uv 已安装') : busy === 'uv' ? tr('安装中…') : tr('安装 uv')}</button>}
          <button className="dk-icon sm" title={tr('下载镜像')} aria-label={tr('下载镜像')} onClick={() => setMirror(m => !m)}><MoreHorizontal size={15} /></button>
        </span>
      </div>
      {(busy || progress) && <div className="dk-muted">{progress || tr('准备中…')}</div>}
      {mirror && (
        <label className="dk-mirror">{tr('GitHub 镜像前缀（国内网络下载慢时填写；留空用官方地址）')}<input className="dk-input" defaultValue={settings.githubMirror} placeholder={tr('https://你的镜像域名')} onBlur={e => onSettings({ githubMirror: e.target.value.trim() })} />
        </label>
      )}
    </div>
  );
}

function ServerForm({ initial, onClose, onNotice }: { initial: AgentServerInfo | null; onClose: () => void; onNotice: (m: string) => void }) {
  const [json, setJson] = useState('');
  const [name, setName] = useState(initial?.name ?? '');
  const [command, setCommand] = useState(initial?.command ?? '');
  const [args, setArgs] = useState((initial?.args ?? []).join('\n'));
  const [env, setEnv] = useState('');
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  const formRef = useRef<HTMLDivElement>(null);
  useEscapeLayer(true, onClose);
  useFocusTrap(formRef, true);

  const save = async () => {
    setBusy(true); setError('');
    try {
      const envObj = Object.fromEntries(env.split(/\r?\n/).map(l => l.trim()).filter(l => l.includes('=')).map(l => [l.slice(0, l.indexOf('=')).trim(), l.slice(l.indexOf('=') + 1)]));
      const r = await L.agent.mcpAdd(json.trim()
        ? { json }
        : { form: { name, command, args: args.split(/\r?\n/).map(a => a.trim()).filter(Boolean), env: envObj, replacing: initial?.name } });
      const msgs = [...r.errors, ...(r.skipped.length ? [tr('已跳过远程服务器：{0}（请在「个性化市场」里添加）', r.skipped.join(tr('、')))] : [])];
      if (msgs.length) onNotice(msgs.join('\n'));
      onClose();
    } catch (e) { setError((e instanceof Error ? e.message : String(e)).replace(/^Error invoking remote method '[^']+': (Error: )?/, '')); }
    setBusy(false);
  };

  return (
    <div className="dk-backdrop top" onPointerDown={e => { if (e.target === e.currentTarget) onClose(); }}>
      <div ref={formRef} tabIndex={-1} className="dk-modal dk-form" role="dialog" aria-modal="true" aria-label={initial ? tr('编辑 MCP 服务器') : tr('添加 MCP 服务器')}>
        <h2 className="lx-serif">{initial ? tr('编辑「{0}」', initial.name) : tr('添加本地 MCP 服务器')}</h2>
        {!initial && <label>{tr('粘贴 JSON（可选）')}<textarea className="dk-input mono" rows={6} value={json} onChange={e => setJson(e.target.value)} placeholder={'{\n  "mcpServers": {\n    "filesystem": { "command": "npx", "args": ["-y", "@modelcontextprotocol/server-filesystem", "C:/work"] }\n  }\n}'} /></label>}
        <label>{tr('名称')}<input className="dk-input" value={name} onChange={e => setName(e.target.value)} disabled={!!json.trim()} /></label>
        <label>{tr('命令')}<input className="dk-input" value={command} onChange={e => setCommand(e.target.value)} placeholder={tr('npx / uvx / 可执行文件路径')} disabled={!!json.trim()} /></label>
        <label>{tr('参数（每行一个）')}<textarea className="dk-input mono" rows={3} value={args} onChange={e => setArgs(e.target.value)} disabled={!!json.trim()} /></label>
        <label>{tr('环境变量（每行 KEY=VALUE，加密保存')}{initial?.envKeys.length ? tr('；留空则保留现有的 {0}', initial.envKeys.join(', ')) : ''}{tr('）')}<textarea className="dk-input mono" rows={2} value={env} onChange={e => setEnv(e.target.value)} disabled={!!json.trim()} /></label>
        <p className="dk-muted">{tr('安装和启动本地命令会在你的电脑上运行程序，请只添加可信的服务器。')}</p>
        {error && <div className="dk-warn">{error}</div>}
        <div className="dk-actions">
          <button className="dk-btn" onClick={onClose}>{tr('取消')}</button>
          <button className="dk-btn dk-primary" disabled={busy} onClick={() => void save()}>{busy ? tr('正在启动…') : tr('保存并启动')}</button>
        </div>
      </div>
    </div>
  );
}
