import { tr } from './i18n.ts';
import { app, dialog, net, Notification, shell, type BrowserWindow } from 'electron';
import { execFile, spawn } from 'node:child_process';
import { createHash } from 'node:crypto';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { promisify } from 'node:util';
import { autoUpdater } from 'electron-updater';
import type { UpdaterState } from './bridge.ts';
import {
  buildMacApplyScript,
  compareVersions,
  parseLatestMacYml,
  resolveMacInstallTarget,
  sha512Ok,
  shouldCleanPendingStage,
  updateUrlOk,
  type MacUpdateMeta,
} from './updaterMac.ts';

export { compareVersions, parseLatestMacYml };

const execFileAsync = promisify(execFile);
const isMac = process.platform === 'darwin';

/** 主进程发往更新服务的请求经由 Electron net.fetch（自动遵循系统代理，且绕过自定义协议防回环）。 */
const netFetch = (url: string, init?: RequestInit & { signal?: AbortSignal }) =>
  net.fetch(url, { ...init, bypassCustomProtocolHandlers: true });

interface MacPrepared {
  version: string;
  stageDir: string;
  appPath: string;
}

/**
 * 自动更新：
 * - Windows：使用 electron-updater（NSIS 差分/全量更新）；
 * - macOS：Squirrel.Mac（ShipIt）在 ad-hoc 签名下会因 SecCodeCheckValidity 静默拒装导致「重启并安装」无效，
 *   因此 macOS 走原生自更新流程：通过系统代理拉取 latest-mac.yml → 暂存至 userData/pending-update → 下载 zip 并严格校验 SHA-512
 *   → ditto 原生解压并清 quarantine → 清理子进程后退出 → 独立脚本原子替换当前 .app（支持 App Translocation/只读卷重定向与提权兜底）
 *   → 刷新 LaunchServices 并自动重启新版；若替换失败则弹窗并打开访达定位新版，绝不静默失效。
 */
export class Updater {
  private ready = false;
  private checking = false;
  private downloading = false;
  private installing = false;
  private macPrepared: MacPrepared | null = null;
  private state: UpdaterState = { status: app.isPackaged ? 'idle' : 'disabled', currentVersion: app.getVersion() };

  constructor(
    private feedUrl: () => string,
    private win: () => BrowserWindow | null,
    private onEmit?: (s: UpdaterState) => void,
    private beforeInstall?: () => Promise<void> | void,
  ) {}

  get enabled() { return app.isPackaged; }

  getState(): UpdaterState { return { ...this.state }; }

  private setState(patch: Partial<UpdaterState>) {
    this.state = { ...this.state, ...patch, currentVersion: app.getVersion() };
    this.onEmit?.(this.getState());
  }

  private pendingRoot(): string {
    return path.join(app.getPath('userData'), 'pending-update');
  }

  private cleanupStalePending() {
    if (!isMac) return;
    try {
      const root = this.pendingRoot();
      if (!fs.existsSync(root)) return;
      const now = Date.now();
      for (const entry of fs.readdirSync(root, { withFileTypes: true })) {
        if (!entry.isDirectory()) continue;
        const full = path.join(root, entry.name);
        if (this.macPrepared?.stageDir === full) continue;
        try {
          const st = fs.statSync(full);
          if (shouldCleanPendingStage(entry.name, app.getVersion(), st.mtimeMs, now)) {
            fs.rmSync(full, { recursive: true, force: true });
          }
        } catch { /* 忽略单个残留目录清理失败 */ }
      }
    } catch { /* 忽略清理异常 */ }
  }

  async install(): Promise<void> {
    if (!this.ready || this.installing) return;
    if (isMac) {
      await this.installMac();
      return;
    }
    this.installing = true;
    this.setState({ status: 'installing', error: undefined });
    autoUpdater.quitAndInstall();
  }

  /** macOS 原生原子替换并重启：先结束子进程 → 独立脚本替换 .app → 清理隔离属性并刷新 LaunchServices → 拉起新版本。 */
  private async installMac(): Promise<void> {
    const win = this.win() ?? undefined;
    const prep = this.macPrepared;
    if (!prep || !fs.existsSync(path.join(prep.appPath, 'Contents', 'MacOS', 'Lunaris'))) {
      this.ready = false;
      this.macPrepared = null;
      this.setState({ status: 'error', error: tr('更新包已丢失，请重新检查更新') });
      const opts = {
        type: 'warning' as const,
        title: tr('无法安装更新'),
        message: tr('已下载的更新包不存在或已被清理'),
        detail: tr('请重新下载最新版本后再试。'),
        buttons: [tr('重新检查并下载'), tr('取消')],
        defaultId: 0,
        cancelId: 1,
      };
      const r = win ? await dialog.showMessageBox(win, opts) : await dialog.showMessageBox(opts);
      if (r.response === 0) void this.check(true);
      return;
    }

    const baseTarget = resolveMacInstallTarget(process.execPath);
    let targetDirWritable = true;
    if (baseTarget) {
      try {
        fs.accessSync(path.dirname(baseTarget.runningApp), fs.constants.W_OK);
      } catch {
        targetDirWritable = false;
      }
    }
    const target = resolveMacInstallTarget(process.execPath, { targetDirWritable });
    if (!target) {
      const msg = tr('无法定位应用包路径：{0}', process.execPath);
      this.setState({ status: 'error', error: msg });
      const opts = {
        type: 'error' as const,
        title: tr('无法自动替换应用'),
        message: tr('未能在当前运行路径中定位 Lunaris.app'),
        detail: tr('{0}\n\n已为您准备好了新版本，点击「在访达中显示」即可手动拖入「应用程序」。', msg),
        buttons: [tr('在访达中显示'), tr('取消')],
        defaultId: 0,
        cancelId: 1,
      };
      const r = win ? await dialog.showMessageBox(win, opts) : await dialog.showMessageBox(opts);
      if (r.response === 0) shell.showItemInFolder(prep.appPath);
      return;
    }

    this.installing = true;
    this.setState({ status: 'installing', error: undefined });

    const scriptPath = path.join(prep.stageDir, 'apply-update.sh');
    const logPath = path.join(os.tmpdir(), 'lunaris-mac-updater.log');
    try {
      fs.writeFileSync(scriptPath, buildMacApplyScript(), { mode: 0o755 });
      if (target.redirected) {
        fs.appendFileSync(logPath, `[${new Date().toISOString()}] redirected readonly/translocated app ${target.runningApp} -> ${target.targetApp}\n`);
      }
    } catch (e) {
      this.installing = false;
      const msg = tr('写入更新脚本失败：{0}', (e as Error).message);
      this.setState({ status: 'error', error: msg });
      const opts = {
        type: 'error' as const,
        title: tr('安装更新失败'),
        message: tr('准备安装脚本时出错'),
        detail: msg,
        buttons: [tr('在访达中显示新版'), tr('关闭')],
        defaultId: 0,
        cancelId: 1,
      };
      const r = win ? await dialog.showMessageBox(win, opts) : await dialog.showMessageBox(opts);
      if (r.response === 0) shell.showItemInFolder(prep.appPath);
      return;
    }

    try {
      await this.beforeInstall?.();
    } catch { /* 清理失败不阻断更新 */ }

    try {
      const child = spawn(
        '/bin/sh',
        [scriptPath, String(process.pid), target.targetApp, prep.appPath, prep.stageDir, logPath, target.runningApp],
        { detached: true, stdio: 'ignore' },
      );
      await new Promise<void>((resolve, reject) => {
        child.once('spawn', () => resolve());
        child.once('error', err => reject(err));
      });
      child.unref();
    } catch (e) {
      this.installing = false;
      const msg = tr('启动更新进程失败：{0}', (e as Error).message);
      this.setState({ status: 'error', error: msg });
      const opts = {
        type: 'error' as const,
        title: tr('安装更新失败'),
        message: tr('无法拉起更新安装程序'),
        detail: tr('{0}\n\n您可以点击下方按钮在访达中打开新版本 Lunaris.app 并拖入「应用程序」。', msg),
        buttons: [tr('在访达中显示新版'), tr('关闭')],
        defaultId: 0,
        cancelId: 1,
      };
      const r = win ? await dialog.showMessageBox(win, opts) : await dialog.showMessageBox(opts);
      if (r.response === 0) shell.showItemInFolder(prep.appPath);
      return;
    }

    // 留出极短时间让渲染进程收到 installing 状态并完成子进程交接，随后退出让独立脚本替换 .app 并拉起新版
    setTimeout(() => app.exit(0), 120);
  }

  start() {
    if (!this.enabled) {
      this.setState({ status: 'disabled' });
      return;
    }
    this.cleanupStalePending();
    if (!isMac) {
      autoUpdater.autoDownload = true;
      autoUpdater.autoInstallOnAppQuit = true;
      autoUpdater.on('checking-for-update', () => this.setState({ status: 'checking', error: undefined }));
      autoUpdater.on('update-available', info => {
        const notes = typeof info.releaseNotes === 'string' ? info.releaseNotes : undefined;
        this.setState({ status: 'available', latestVersion: info.version, notes, percent: 0, error: undefined });
      });
      autoUpdater.on('update-not-available', info => {
        if (!this.ready) this.setState({ status: 'up_to_date', latestVersion: info?.version ?? app.getVersion(), percent: undefined, error: undefined });
      });
      autoUpdater.on('download-progress', p => {
        this.setState({ status: 'downloading', percent: Math.max(0, Math.min(100, Math.round(p.percent))) });
      });
      autoUpdater.on('update-downloaded', info => {
        this.ready = true;
        const notes = typeof info.releaseNotes === 'string' ? info.releaseNotes : this.state.notes;
        this.setState({ status: 'downloaded', latestVersion: info.version, percent: 100, notes, error: undefined });
        void this.onDownloaded(info.version);
      });
      autoUpdater.on('error', e => {
        console.error('[updater]', e.message);
        if (!this.ready) this.setState({ status: 'error', error: e.message });
      });
    }
    // 验收：LUNARIS_UPDATER_LOG=文件 时把更新过程写进文件，并在 3 秒后立即检查一次
    const logFile = process.env.LUNARIS_UPDATER_LOG;
    if (logFile) {
      const log = (m: string) => fs.appendFileSync(logFile, m + '\n');
      if (!isMac) {
        for (const ev of ['checking-for-update', 'update-available', 'update-not-available', 'update-downloaded'] as const)
          autoUpdater.on(ev as 'update-available', (info?: { version?: string }) => log(`${ev} ${info?.version ?? ''}`));
        autoUpdater.on('error', e => log(`error ${e.message}`));
      }
      log(`start version=${app.getVersion()} feed=${this.feedUrl()}`);
      setTimeout(() => void this.check(false), 3000);
    }
    setTimeout(() => void this.check(false), 15_000);
    setInterval(() => void this.check(false), 4 * 3600_000);
  }

  /** 低于 minVersion 时必须更新：弹出只能“重启并安装”的窗口，不关就退出。 */
  private async forced(): Promise<boolean> {
    try {
      const u = new URL(this.feedUrl());
      const base = `${u.origin}${u.pathname.replace(/\/+$/, '')}`;
      if (/\/api\/v1\/updates\/(windows|macos)$/.test(base)) {
        const ch = u.searchParams.get('channel');
        const qs = new URLSearchParams({ current: app.getVersion(), ...(ch ? { channel: ch } : {}) });
        const j = await netFetch(`${base}/latest?${qs}`, { signal: AbortSignal.timeout(8000) });
        return j.ok && ((await j.json()) as { force?: boolean }).force === true;
      }
      const r = await netFetch(base + '/policy.json', { signal: AbortSignal.timeout(8000) });
      if (!r.ok) return false;
      const min = ((await r.json()) as { minVersion?: string }).minVersion;
      return !!min && compareVersions(app.getVersion(), min) < 0;
    } catch { return false; }
  }

  private async onDownloaded(version: string) {
    this.ready = true;
    const force = await this.forced();
    if (process.env.LUNARIS_UPDATER_AUTOINSTALL) {
      if (process.env.LUNARIS_UPDATER_LOG) fs.appendFileSync(process.env.LUNARIS_UPDATER_LOG, `autoinstall force=${force}\n`);
      void this.install();
      return;
    }
    const win = this.win() ?? undefined;
    const opts = {
      type: 'info' as const, title: tr('更新'), message: tr('Lunaris {0} 已下载', version),
      detail: force ? tr('当前版本过旧，需要更新后才能继续使用。') : tr('现在重启并安装新版本，或稍后在顶部点击更新按钮安装。'),
      buttons: force ? [tr('重启并安装')] : [tr('重启并安装'), tr('稍后')], defaultId: 0, cancelId: force ? 0 : 1, noLink: true,
    };
    const c = win ? await dialog.showMessageBox(win, opts) : await dialog.showMessageBox(opts);
    if (c.response === 0) void this.install();
    else new Notification({ title: tr('Lunaris {0} 已下载', version), body: tr('点击窗口顶部的更新按钮即可重启安装。') }).show();
  }

  /** macOS 原生拉取 latest-mac.yml、下载并校验 SHA-512、ditto 解压准备替换。 */
  private async checkMac(url: string, manual: boolean, say: (m: string, d?: string) => Promise<unknown>): Promise<UpdaterState> {
    const u = new URL(url);
    const ch = u.searchParams.get('channel');
    const ymlUrl = `${u.origin}${u.pathname.replace(/\/+$/, '')}/latest-mac.yml${ch ? `?channel=${encodeURIComponent(ch)}` : ''}`;
    const r = await netFetch(ymlUrl, { signal: AbortSignal.timeout(15_000), cache: 'no-store' });
    if (!r.ok) throw new Error(tr('拉取更新清单失败（HTTP {0}）', r.status));
    const meta = parseLatestMacYml(await r.text(), url);
    if (!meta) throw new Error(tr('更新清单格式无效'));
    const newer = compareVersions(app.getVersion(), meta.version) < 0;

    if (!newer) {
      this.setState({ status: 'up_to_date', latestVersion: meta.version, percent: undefined, error: undefined });
      if (manual) await say(tr('已经是最新版本'), tr('当前版本 {0}', app.getVersion()));
      return this.getState();
    }

    if (this.ready && this.macPrepared?.version === meta.version && fs.existsSync(path.join(this.macPrepared.appPath, 'Contents', 'MacOS', 'Lunaris'))) {
      this.setState({ status: 'downloaded', latestVersion: meta.version, percent: 100, notes: meta.notes, error: undefined });
      if (manual) {
        const win = this.win() ?? undefined;
        const opts = { type: 'info' as const, title: tr('检查更新'), message: tr('新版本 {0} 已下载', meta.version), buttons: [tr('重启并安装'), tr('稍后')], defaultId: 0, cancelId: 1 };
        const c = win ? await dialog.showMessageBox(win, opts) : await dialog.showMessageBox(opts);
        if (c.response === 0) void this.install();
      }
      return this.getState();
    }

    this.setState({ status: 'available', latestVersion: meta.version, notes: meta.notes, percent: 0, error: undefined });
    if (manual) void say(tr('发现新版本 {0}', meta.version), tr('正在后台下载，完成后会提示你重启并安装。'));
    if (!this.downloading) void this.downloadMac(meta);
    return this.getState();
  }

  private async downloadMac(meta: MacUpdateMeta) {
    if (!meta.sha512 || !updateUrlOk(meta.url)) {
      this.setState({ status: 'error', error: meta.sha512 ? tr('更新地址不是 HTTPS，已停止更新') : tr('更新清单缺少校验值，已停止更新') });
      return;
    }
    this.downloading = true;
    const pendingRoot = this.pendingRoot();
    fs.mkdirSync(pendingRoot, { recursive: true });
    const stageDir = fs.mkdtempSync(path.join(pendingRoot, `lunaris-upd-${meta.version}-`));
    const zipPath = path.join(stageDir, 'update.zip');
    const extractDir = path.join(stageDir, 'extracted');
    try {
      this.setState({ status: 'downloading', latestVersion: meta.version, notes: meta.notes, percent: 0, error: undefined });
      const resp = await netFetch(meta.url, { signal: AbortSignal.timeout(10 * 60_000) });
      if (!resp.ok || !resp.body) throw new Error(tr('下载安装包失败（HTTP {0}）', resp.status));
      const total = Number(resp.headers.get('content-length')) || meta.size || 0;
      const hash = createHash('sha512');
      const out = fs.createWriteStream(zipPath);
      let loaded = 0;
      let lastPct = -1;
      const reader = resp.body.getReader();
      try {
        for (;;) {
          const { value, done } = await reader.read();
          if (done) break;
          const buf = Buffer.from(value);
          hash.update(buf);
          if (!out.write(buf)) await new Promise<void>(res => out.once('drain', () => res()));
          loaded += buf.length;
          if (total > 0) {
            const pct = Math.min(99, Math.round((loaded / total) * 100));
            if (pct !== lastPct) { lastPct = pct; this.setState({ status: 'downloading', percent: pct }); }
          }
        }
      } finally {
        await new Promise<void>(res => out.end(() => res()));
      }

      if (!sha512Ok(meta.sha512, hash.digest('base64'))) throw new Error(tr('安装包完整性校验失败（SHA-512 不匹配）'));

      fs.mkdirSync(extractDir, { recursive: true });
      await execFileAsync('/usr/bin/ditto', ['-xk', zipPath, extractDir]);
      fs.rmSync(zipPath, { force: true });
      const appPath = path.join(extractDir, 'Lunaris.app');
      if (!fs.existsSync(path.join(appPath, 'Contents', 'MacOS', 'Lunaris'))) {
        throw new Error(tr('更新包内容异常（缺少 Lunaris.app）'));
      }
      await execFileAsync('/usr/bin/xattr', ['-cr', appPath]).catch(() => {});

      // 清理旧的未安装暂存目录
      if (this.macPrepared && this.macPrepared.stageDir !== stageDir) {
        fs.rmSync(this.macPrepared.stageDir, { recursive: true, force: true });
      }
      this.macPrepared = { version: meta.version, stageDir, appPath };
      this.ready = true;
      this.setState({ status: 'downloaded', latestVersion: meta.version, percent: 100, notes: meta.notes, error: undefined });
      void this.onDownloaded(meta.version);
    } catch (e) {
      fs.rmSync(stageDir, { recursive: true, force: true });
      const msg = (e as Error).message || tr('下载更新失败');
      console.error('[updater:mac]', msg);
      if (!this.ready) this.setState({ status: 'error', error: msg });
    } finally {
      this.downloading = false;
    }
  }

  /** manual=true（菜单里点的）会弹窗告诉结果；界面按钮调用传 false 则只更新状态不弹窗。 */
  async check(manual: boolean): Promise<UpdaterState> {
    const win = this.win() ?? undefined;
    const say = (message: string, detail?: string) => win ? dialog.showMessageBox(win, { type: 'info', title: tr('检查更新'), message, detail, buttons: [tr('好')] }) : dialog.showMessageBox({ type: 'info', title: tr('检查更新'), message, detail, buttons: [tr('好')] });
    if (!this.enabled) {
      this.setState({ status: 'disabled' });
      if (manual) await say(tr('开发版不检查更新'), tr('安装版会自动检查并下载新版本。'));
      return this.getState();
    }
    if (this.installing) return this.getState();
    const url = this.feedUrl();
    if (!/^https?:\/\//i.test(url)) {
      this.setState({ status: 'error', error: tr('没有可用的更新地址') });
      if (manual) await say(tr('没有可用的更新地址'), tr('请先填写服务器地址，或在设置里指定更新地址。'));
      return this.getState();
    }
    if (!updateUrlOk(url)) {
      this.setState({ status: 'error', error: tr('更新地址不是 HTTPS，已停止更新') });
      if (manual) await say(tr('更新地址不是 HTTPS，已停止更新'), tr('明文 HTTP 上的安装包可能被替换。请让服务器启用 HTTPS，或手动下载安装包。'));
      return this.getState();
    }
    if (this.checking) return this.getState();
    this.checking = true;
    this.setState({ status: 'checking', error: undefined });
    try {
      if (isMac) {
        return await this.checkMac(url, manual, say);
      }
      autoUpdater.setFeedURL({ provider: 'generic', url });
      const r = await autoUpdater.checkForUpdates();
      const latest = r?.updateInfo.version;
      const newer = !!latest && compareVersions(app.getVersion(), latest) < 0;
      if (this.ready) {
        this.setState({ status: 'downloaded', latestVersion: latest ?? this.state.latestVersion, percent: 100 });
      } else if (newer) {
        if (this.state.status === 'checking') this.setState({ status: 'available', latestVersion: latest });
      } else {
        this.setState({ status: 'up_to_date', latestVersion: latest ?? app.getVersion(), percent: undefined });
      }
      if (manual) {
        if (this.ready) {
          const opts = { type: 'info' as const, title: tr('检查更新'), message: tr('新版本 {0} 已下载', latest), buttons: [tr('重启并安装'), tr('稍后')], defaultId: 0, cancelId: 1 };
          const c = win ? await dialog.showMessageBox(win, opts) : await dialog.showMessageBox(opts);
          if (c.response === 0) void this.install();
        } else if (newer) await say(tr('发现新版本 {0}', latest), tr('正在后台下载，完成后会通知你。'));
        else await say(tr('已经是最新版本'), tr('当前版本 {0}', app.getVersion()));
      }
    } catch (e) {
      const msg = (e as Error).message || tr('检查更新失败');
      this.setState({ status: 'error', error: msg });
      if (manual) await say(tr('检查更新失败'), msg);
      else console.error('[updater]', msg);
    } finally { this.checking = false; }
    return this.getState();
  }
}
