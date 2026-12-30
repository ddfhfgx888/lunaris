import path from 'node:path';

export interface MacUpdateMeta {
  version: string;
  url: string;
  sha512: string;
  size: number;
  notes?: string;
}

export interface MacInstallTarget {
  /** 最终要替换并重启的 .app 路径 */
  targetApp: string;
  /** 当前正在运行的 .app 路径 */
  runningApp: string;
  /** 是否因 App Translocation 或只读卷（如 DMG）而自动重定向到 /Applications/Lunaris.app */
  redirected: boolean;
}

/**
 * 解析 electron-builder / 服务端生成的 latest-mac.yml。
 * 兼容相对路径（如 files/Lunaris-0.2.24-mac-arm64.zip）与绝对 URL，并透传 ?channel=intel 等渠道参数。
 */
export function parseLatestMacYml(yml: string, feedUrl: string): MacUpdateMeta | null {
  const version = /^version:\s*["']?([^\s"']+)["']?/m.exec(yml)?.[1]?.trim();
  const topPath = /^path:\s*["']?([^"'\r\n]+)["']?/m.exec(yml)?.[1]?.trim();
  const topSha512 = /^sha512:\s*["']?([^\s"']+)["']?/m.exec(yml)?.[1]?.trim() ?? '';
  // 解析 files: 区块里的每个条目，按 relPath 精准匹配 sha512 与 size（避免多产物 YAML 中错配 .dmg 与 .zip）
  const entries: { url: string; sha512: string; size: number }[] = [];
  for (const m of yml.matchAll(/^[ \t]*-\s*url:\s*["']?([^"'\r\n]+)["']?([\s\S]*?)(?=^[ \t]*-\s*url:|^\S|$)/gm)) {
    const block = m[2] ?? '';
    entries.push({
      url: m[1].trim(),
      sha512: /^[ \t]+sha512:\s*["']?([^\s"']+)["']?/m.exec(block)?.[1]?.trim() ?? '',
      size: Number(/^[ \t]+size:\s*(\d+)/m.exec(block)?.[1] ?? 0),
    });
  }
  const relPath = topPath ?? entries[0]?.url;
  const matched = entries.find(e => e.url === relPath);
  const sha512 = topSha512 || matched?.sha512 || '';
  const sizeStr = matched?.size ? String(matched.size) : /^\s*size:\s*(\d+)/m.exec(yml)?.[1];
  const notesRaw = /^releaseNotes:\s*"((?:[^"\\]|\\.)*)"/m.exec(yml)?.[1];
  let notes: string | undefined;
  if (notesRaw !== undefined) {
    try { notes = JSON.parse(`"${notesRaw}"`); } catch { notes = notesRaw; }
  }
  if (!version || !relPath) return null;
  const base = new URL(feedUrl);
  const ch = base.searchParams.get('channel');
  const cleanBase = `${base.origin}${base.pathname.replace(/\/+$/, '')}/`;
  const target = new URL(relPath, cleanBase);
  if (ch && !target.searchParams.has('channel')) target.searchParams.set('channel', ch);
  return { version, url: target.toString(), sha512, size: Number(sizeStr) || 0, notes };
}

/** 更新包和更新清单只能走 HTTPS（本机地址除外）：明文 HTTP 上清单和校验值都可以被中间人一起换掉。 */
export function updateUrlOk(url: string): boolean {
  try {
    const u = new URL(url);
    return u.protocol === 'https:' || (u.protocol === 'http:' && ['localhost', '127.0.0.1', '[::1]'].includes(u.hostname));
  } catch { return false; }
}

/** 清单没给校验值，或算出来的不一致，都不能安装。 */
export const sha512Ok = (expected: string, got: string): boolean => !!expected && expected === got;

/** 数字版本比较（忽略预发布后缀）：a<b 返回负数 */
export function compareVersions(a: string, b: string): number {
  const p = (v: string) => v.split('-')[0].split('.').map(n => parseInt(n, 10) || 0);
  const x = p(a), y = p(b);
  for (let i = 0; i < Math.max(x.length, y.length); i++) {
    const d = (x[i] ?? 0) - (y[i] ?? 0);
    if (d) return d;
  }
  return 0;
}

/**
 * 从 macOS 可执行文件路径定位当前 .app 根目录，并处理只读/隔离路径：
 * - Gatekeeper App Translocation（/private/var/folders/.../AppTranslocation/<UUID>/d/Lunaris.app）是只读挂载，
 *   无法原地替换，必须自动安装到 /Applications/Lunaris.app。
 * - 从只读 DMG（/Volumes/...）直接启动时同样重定向到 /Applications/Lunaris.app。
 */
export function resolveMacInstallTarget(
  execPath: string,
  opts?: { targetDirWritable?: boolean; fallbackApp?: string },
): MacInstallTarget | null {
  const normalized = execPath.replace(/\\/g, '/');
  const fallbackApp = opts?.fallbackApp ?? '/Applications/Lunaris.app';
  let cur = path.posix.resolve('/', normalized);
  let runningApp: string | null = null;
  while (cur && cur !== '/') {
    if (cur.endsWith('.app')) {
      runningApp = cur;
      break;
    }
    const parent = path.posix.dirname(cur);
    if (parent === cur) break;
    cur = parent;
  }
  if (!runningApp) return null;

  const isTranslocated = runningApp.includes('/AppTranslocation/');
  const isReadOnlyVolume = runningApp.startsWith('/Volumes/') && opts?.targetDirWritable === false;
  if (isTranslocated || isReadOnlyVolume) {
    return { targetApp: fallbackApp, runningApp, redirected: true };
  }
  return { targetApp: runningApp, runningApp, redirected: false };
}

/** POSIX sh 单引号安全转义，避免路径含空格、引号、$ 等字符时破坏脚本或 osascript。 */
export function shellSingleQuote(s: string): string {
  return `'${s.replace(/'/g, `'\\''`)}'`;
}

/**
 * 判断启动时是否应清理 userData/pending-update 下的历史暂存目录：
 * - 版本 <= 当前运行版本（已成功升级，或过时包）：立即清理；
 * - 超过 maxAgeMs（默认 24 小时）的残留目录：清理；
 * - 较新版本且 24 小时内的暂存目录：保留（避免刚更新失败打开访达让用户拖入时被旧版重启误删）。
 */
export function shouldCleanPendingStage(
  dirName: string,
  currentVersion: string,
  mtimeMs: number,
  nowMs: number,
  maxAgeMs = 24 * 3600_000,
): boolean {
  const m = /^lunaris-upd-([0-9]+(?:\.[0-9]+)*)/.exec(dirName);
  if (m && compareVersions(m[1], currentVersion) <= 0) return true;
  return nowMs - mtimeMs > maxAgeMs;
}

/**
 * 生成 macOS 独立安装脚本（由 /bin/sh 执行，所有路径均通过位置参数传入，零模板注入风险）：
 *  $1 OLD_PID     当前主进程 PID
 *  $2 TARGET_APP  目标 .app 路径（如 /Applications/Lunaris.app）
 *  $3 NEW_APP     已解压并校验通过的新版 Lunaris.app 路径
 *  $4 STAGE_DIR   本次更新暂存根目录（成功启动新版后删除；失败时保留并打开访达）
 *  $5 LOG_FILE    日志文件路径（/tmp/lunaris-mac-updater.log）
 *  $6 RUNNING_APP 当前正在运行的 .app 路径（用于等待 Helper 子进程退出）
 */
export function buildMacApplyScript(): string {
  return `#!/bin/sh
set -u
OLD_PID="$1"
TARGET_APP="$2"
NEW_APP="$3"
STAGE_DIR="$4"
LOG_FILE="$5"
RUNNING_APP="\${6:-$TARGET_APP}"
TARGET_DIR="$(dirname "$TARGET_APP")"
BACKUP_APP="\${TARGET_APP}.lunaris-old"

shq() {
  _s="$1"
  _q="'"
  printf "'"
  while :; do
    case "$_s" in
      *$_q*)
        printf '%s' "\${_s%%$_q*}"
        printf '%s' "'\\\\''"
        _s="\${_s#*$_q}"
        ;;
      *)
        printf '%s' "$_s"
        break
        ;;
    esac
  done
  printf "'"
}

restore_backup() {
  if [ -e "$BACKUP_APP" ] && [ ! -e "$TARGET_APP" ]; then
    /bin/mv "$BACKUP_APP" "$TARGET_APP" 2>/dev/null || true
  fi
}

swap_direct() {
  /bin/mkdir -p "$TARGET_DIR" 2>/dev/null || return 1
  /bin/rm -rf "$BACKUP_APP" 2>/dev/null || true
  if [ -e "$TARGET_APP" ]; then
    /bin/mv "$TARGET_APP" "$BACKUP_APP" 2>/dev/null || return 1
  fi
  if /bin/mv "$NEW_APP" "$TARGET_APP" 2>/dev/null; then
    :
  elif /usr/bin/ditto "$NEW_APP" "$TARGET_APP" 2>/dev/null; then
    :
  else
    restore_backup
    return 1
  fi
  if [ ! -x "$TARGET_APP/Contents/MacOS/Lunaris" ]; then
    /bin/rm -rf "$TARGET_APP" 2>/dev/null || true
    restore_backup
    return 1
  fi
  /bin/rm -rf "$BACKUP_APP" 2>/dev/null || true
  return 0
}

swap_privileged() {
  Q_DIR="$(shq "$TARGET_DIR")"
  Q_TARGET="$(shq "$TARGET_APP")"
  Q_BACKUP="$(shq "$BACKUP_APP")"
  Q_NEW="$(shq "$NEW_APP")"
  PRIV_CMD="set -e; /bin/mkdir -p $Q_DIR; /bin/rm -rf $Q_BACKUP; if [ -e $Q_TARGET ]; then /bin/mv $Q_TARGET $Q_BACKUP; fi; if /bin/mv $Q_NEW $Q_TARGET 2>/dev/null || /usr/bin/ditto $Q_NEW $Q_TARGET; then /bin/rm -rf $Q_BACKUP || true; /usr/bin/xattr -cr $Q_TARGET 2>/dev/null || true; else [ -e $Q_BACKUP ] && [ ! -e $Q_TARGET ] && /bin/mv $Q_BACKUP $Q_TARGET 2>/dev/null || true; exit 1; fi"
  /usr/bin/osascript -e 'on run argv' -e 'do shell script (item 1 of argv) with administrator privileges' -e 'end run' -- "$PRIV_CMD"
}

notify_failure() {
  /usr/bin/open -R "$NEW_APP" >/dev/null 2>&1 || true
  /usr/bin/osascript -e 'on run argv' -e 'display alert "Lunaris 自动更新未完成" message ("无法自动替换应用文件（可能缺少「应用程序」目录权限或取消了授权）。" & linefeed & "已在访达中为您定位新版本 Lunaris.app，请直接将其拖入「应用程序」文件夹替换。" & linefeed & linefeed & "诊断日志：" & (item 1 of argv)) as warning buttons {"好"}' -e 'end run' -- "$LOG_FILE" >/dev/null 2>&1 || true
}

{
  echo "[$(date)] apply-update pid=$OLD_PID running=$RUNNING_APP target=$TARGET_APP new=$NEW_APP"
  if [ ! -x "$NEW_APP/Contents/MacOS/Lunaris" ]; then
    echo "[$(date)] ERROR: new app executable missing: $NEW_APP"
    exit 1
  fi

  i=0
  while kill -0 "$OLD_PID" 2>/dev/null; do
    i=$((i + 1))
    [ "$i" -ge 150 ] && break
    sleep 0.15
  done

  # 等待同包内 Electron Helper / 子进程全部退出，避免占用句柄导致 mv 失败
  j=0
  while /usr/bin/pgrep -f "$RUNNING_APP/Contents/" >/dev/null 2>&1; do
    j=$((j + 1))
    [ "$j" -ge 20 ] && break
    sleep 0.15
  done
  sleep 0.25

  if swap_direct; then
    echo "[$(date)] swap_direct succeeded"
  else
    echo "[$(date)] swap_direct failed, trying privileged swap"
    restore_backup
    if swap_privileged; then
      echo "[$(date)] swap_privileged succeeded"
    else
      echo "[$(date)] ERROR: both swap_direct and swap_privileged failed"
      restore_backup
      notify_failure
      exit 1
    fi
  fi

  if [ ! -x "$TARGET_APP/Contents/MacOS/Lunaris" ]; then
    echo "[$(date)] ERROR: target app missing after swap"
    notify_failure
    exit 1
  fi

  /usr/bin/xattr -cr "$TARGET_APP" 2>/dev/null || true
  /usr/bin/touch "$TARGET_APP" 2>/dev/null || true
  /System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister -f "$TARGET_APP" >/dev/null 2>&1 || true

  if ! /usr/bin/open -n "$TARGET_APP"; then
    echo "[$(date)] open -n failed, falling back to direct binary launch"
    nohup "$TARGET_APP/Contents/MacOS/Lunaris" >/dev/null 2>&1 &
  fi

  /bin/rm -rf "$STAGE_DIR" 2>/dev/null || true
  echo "[$(date)] update applied successfully"
} >>"$LOG_FILE" 2>&1
`;
}
