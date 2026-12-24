#!/usr/bin/env bash
# 不用 Docker 安装 / 升级 Lunaris：Debian 12/13、Ubuntu 22.04/24.04，amd64 / arm64，systemd + PostgreSQL。
# 在代码仓库里执行：sudo ./deploy/native/install.sh        （所有选项见 --help，说明见 docs/DEPLOY.md）
# 可重复执行：密钥、数据库、数据目录不会被覆盖，重跑即升级。
# 不装 Docker，不改防火墙 / sysctl，不动系统里已有的 Go、Node 和其他数据库。
set -Eeuo pipefail

ETC=/etc/lunaris
ENV_FILE=$ETC/lunaris.env
STATE_FILE=$ETC/native-install.state      # 记录“哪些东西是本脚本创建的”，uninstall.sh 只删这些
TOKEN_FILE=$ETC/setup-token.txt
DATA=/var/lib/lunaris
SERVICE=lunaris-backend
UNIT=/etc/systemd/system/$SERVICE.service
MARK='# managed-by: lunaris deploy/native/install.sh'
BUILD_USER=lunaris-build
DB=lunaris                                # 数据库名与角色名
NODE_VERSION=${LUNARIS_NODE_VERSION:-24.24.0}

usage() {
  cat <<'EOF'
用法 / Usage: sudo ./deploy/native/install.sh [选项]

  --prefix DIR       程序目录，默认 /opt/lunaris
  --port N           监听端口，默认 8080
  --bind ADDR        监听地址，默认 127.0.0.1（0.0.0.0 = 明文 HTTP 对外，只建议内网）
  --public-url URL   对外访问地址，如 https://chat.example.com（也可以在向导里填）
  --user NAME        运行服务的系统用户，默认 lunaris
  --pg-port N        使用监听该端口的 PostgreSQL 集群；配合 --own-cluster 时是新集群的端口
  --own-cluster      新建独立的 PostgreSQL 集群（名为 lunaris，默认取 5433 起的空闲端口）
  --prebuilt DIR     不在本机编译，使用 DIR/lunaris-backend 和 DIR/web/（含 index.html）
  --no-build         不编译也不更新程序，只重新应用配置并重启（须已安装过）
  --yes              不询问，直接执行
  --dry-run          只打印将执行的操作，不做任何修改
  --help             显示本帮助

重跑时未给出的选项沿用上次的值；--prefix 与 --user 安装后不能更改。

环境变量 / Environment（sudo 默认不传递环境变量，请写成 sudo env 变量=值 ./deploy/native/install.sh）:
  LUNARIS_BUILD_NICE=10      编译的 nice 值
  LUNARIS_BUILD_PROCS=<核数> 编译并行度（GOMAXPROCS、go build -p、网页打包线程）
  LUNARIS_NPM_JOBS=8         npm 并行下载数
  LUNARIS_NODE_VERSION       换用其他 Node 版本（校验和从 nodejs.org 获取）
  LUNARIS_GO_MIRROR          Go 下载目录，默认 https://dl.google.com/go
  LUNARIS_NODE_MIRROR        Node 下载目录，默认 https://nodejs.org/dist
  GOPROXY                    默认 https://proxy.golang.org,direct
  NPM_CONFIG_REGISTRY        npm 镜像源
  http_proxy https_proxy no_proxy   会传给下载与编译步骤
EOF
}

say()  { printf '%s\n' "$*"; }
step() { printf '\n==> %s\n' "$*"; }
warn() { printf '注意：%s\n' "$*" >&2; }
die()  { printf '错误：%s\n' "$*" >&2; exit 1; }

# run：执行命令；--dry-run 时只打印。不要把密钥放进参数
run() {
  if [ "$DRY" = 1 ]; then printf '+'; printf ' %q' "$@"; printf '\n'; else "$@"; fi
}
have() { command -v "$1" >/dev/null 2>&1; }

# write_file <路径> <权限>：内容从标准输入读取，原子替换。只用于不含密钥的文件
write_file() {
  local path=$1 mode=$2 tmp
  if [ "$DRY" = 1 ]; then printf '+ 写入 %s（%s）\n' "$path" "$mode"; sed 's/^/  | /'; return; fi
  tmp=$(mktemp "$path.XXXXXX")
  cat >"$tmp"; chmod "$mode" "$tmp"; mv -f "$tmp" "$path"
}

# KEY=VALUE 文件：只按文本解析，不当脚本执行
get_kv() {
  if [ -r "$1" ]; then sed -n "s/^$2=//p" "$1" | tail -n 1; fi
}
set_kv() {
  local file=$1 key=$2 val=$3 tmp
  if [ "$DRY" = 1 ]; then
    if [ "$file" = "$ENV_FILE" ]; then printf '+ 设置 %s（%s，权限 600）\n' "$key" "$file"; fi
    return
  fi
  tmp=$(mktemp "$file.XXXXXX")            # mktemp 建出的文件就是 600
  if [ -f "$file" ]; then sed "/^$key=/d" "$file" >"$tmp"; fi
  # 原文件末行没有换行时补上
  if [ -s "$tmp" ] && [ -n "$(tail -c 1 "$tmp")" ]; then printf '\n' >>"$tmp"; fi
  printf '%s=%s\n' "$key" "$val" >>"$tmp"
  chmod 600 "$tmp"; mv -f "$tmp" "$file"
}
state()     { get_kv "$STATE_FILE" "$1"; }
set_state() { set_kv "$STATE_FILE" "$1" "$2"; }

gen_hex() { od -An -v -N"$1" -tx1 /dev/urandom | tr -d ' \n'; }
tcp_open() { (exec 3<>"/dev/tcp/$1/$2") 2>/dev/null; }

need_num() { [[ $2 =~ ^[1-9][0-9]{0,4}$ ]] || die "$1 需要正整数：$2"; }
need_port() { need_num "$1" "$2"; [ "$2" -le 65535 ] || die "$1 超出端口范围：$2"; }

# ---------------------------------------------------------------- 参数

PREFIX='' PORT='' BIND='' PUBLIC_URL='' SVC_USER='' PG_PORT='' PREBUILT=''
OWN_CLUSTER=0 NO_BUILD=0 YES=0 DRY=0
while [ $# -gt 0 ]; do
  case $1 in
    --prefix|--port|--bind|--public-url|--user|--pg-port|--prebuilt)
      [ $# -ge 2 ] && [ -n "$2" ] || die "$1 缺少参数"
      case $1 in
        --prefix) PREFIX=$2 ;; --port) PORT=$2 ;; --bind) BIND=$2 ;; --public-url) PUBLIC_URL=$2 ;;
        --user) SVC_USER=$2 ;; --pg-port) PG_PORT=$2 ;; --prebuilt) PREBUILT=$2 ;;
      esac
      shift 2 ;;
    --own-cluster) OWN_CLUSTER=1; shift ;;
    --no-build) NO_BUILD=1; shift ;;
    --yes|-y) YES=1; shift ;;
    --dry-run) DRY=1; shift ;;
    --help|-h) usage; exit 0 ;;
    *) usage >&2; die "未知选项：$1" ;;
  esac
done

ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
if [ -n "$PREBUILT" ]; then
  [ "$NO_BUILD" = 0 ] || die "--prebuilt 与 --no-build 不能同时使用"
  [ -d "$PREBUILT" ] || die "目录不存在：$PREBUILT"
  PREBUILT=$(cd "$PREBUILT" && pwd)
fi
cd /            # postgres、编译用户可能无权进入当前目录
umask 022
# 避免 root 环境里的 PG* 变量把管理命令引到别的数据库
unset PGHOST PGHOSTADDR PGPORT PGUSER PGDATABASE PGPASSWORD PGPASSFILE PGSERVICE PGSERVICEFILE PGOPTIONS PGCLUSTER
trap 'printf "错误：第 %s 行执行失败，已停止。修正后可直接重跑本脚本。\n" "$LINENO" >&2' ERR

if [ "$EUID" != 0 ]; then
  [ "$DRY" = 1 ] || die "请用 root 或 sudo 执行"
  warn "未以 root 运行：--dry-run 可能读不到现有配置"
fi

# 沿用上次安装的值
saved=$(state PREFIX)
if [ -n "$saved" ] && [ -n "$PREFIX" ] && [ "$saved" != "$PREFIX" ]; then die "已安装在 $saved，不能改为 $PREFIX；请先运行 uninstall.sh"; fi
PREFIX=${PREFIX:-${saved:-/opt/lunaris}}
saved=$(state SVC_USER)
if [ -n "$saved" ] && [ -n "$SVC_USER" ] && [ "$saved" != "$SVC_USER" ]; then die "服务用户已是 $saved，不能改为 $SVC_USER"; fi
SVC_USER=${SVC_USER:-${saved:-lunaris}}
OLD_ADDR=$(get_kv "$ENV_FILE" LUNARIS_ADDR)
OLD_PORT='' OLD_BIND=''
if [ -n "$OLD_ADDR" ]; then OLD_PORT=${OLD_ADDR##*:}; OLD_BIND=${OLD_ADDR%:*}; OLD_BIND=${OLD_BIND#[}; OLD_BIND=${OLD_BIND%]}; fi
PORT=${PORT:-${OLD_PORT:-8080}}
BIND=${BIND:-${OLD_BIND:-127.0.0.1}}

[[ $PREFIX =~ ^/[A-Za-z0-9._/-]+$ ]] || die "--prefix 须是绝对路径，且只含字母、数字和 . _ - /"
PREFIX=${PREFIX%/}
case "$PREFIX/" in
  *//*|*/./*|*/../*) die "--prefix 不能包含 //、. 或 .." ;;
  /home/*|/root/*|/tmp/*|/var/tmp/*|/run/*|/dev/*|/proc/*|/sys/*|/etc/*|/boot/*|/bin/*|/sbin/*|/lib/*|"$DATA"/*)
    die "--prefix 不能放在 $PREFIX（服务的沙盒保护会挡住，或与系统目录冲突）" ;;
  /usr/|/usr/local/|/usr/bin/|/usr/sbin/|/usr/lib/|/usr/share/|/var/|/var/lib/|/opt/|/srv/|/mnt/|/media/) die "--prefix 请用专属目录，如 /opt/lunaris" ;;
esac
need_port --port "$PORT"
[ -z "$PG_PORT" ] || need_port --pg-port "$PG_PORT"
[[ $BIND =~ ^[A-Za-z0-9.:-]+$ ]] || die "--bind 不合法：$BIND"
[[ $SVC_USER =~ ^[a-z_][a-z0-9_-]{0,31}$ ]] || die "--user 不合法：$SVC_USER"
case $SVC_USER in root|postgres|"$BUILD_USER") die "--user 不能是 $SVC_USER" ;; esac
if [ -n "$PUBLIC_URL" ]; then
  [[ $PUBLIC_URL =~ ^https?://[A-Za-z0-9.-]+(:[0-9]+)?/?$ ]] || die "--public-url 应形如 https://chat.example.com"
  PUBLIC_URL=${PUBLIC_URL%/}
fi

BUILD_NICE=${LUNARIS_BUILD_NICE:-10}
[[ $BUILD_NICE =~ ^1?[0-9]$ ]] || die "LUNARIS_BUILD_NICE 应为 0–19"
BUILD_PROCS=${LUNARIS_BUILD_PROCS:-$(nproc 2>/dev/null || echo 1)}
need_num LUNARIS_BUILD_PROCS "$BUILD_PROCS"
NPM_JOBS=${LUNARIS_NPM_JOBS:-8}
need_num LUNARIS_NPM_JOBS "$NPM_JOBS"
[[ $NODE_VERSION =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || die "LUNARIS_NODE_VERSION 应形如 24.24.0"

case $BIND in *:*) ADDR="[$BIND]:$PORT" ;; *) ADDR="$BIND:$PORT" ;; esac
case $BIND in 0.0.0.0) LOCAL_HOST=127.0.0.1 ;; ::) LOCAL_HOST=::1 ;; *) LOCAL_HOST=$BIND ;; esac
case $LOCAL_HOST in *:*) LOCAL_URL="http://[$LOCAL_HOST]:$PORT" ;; *) LOCAL_URL="http://$LOCAL_HOST:$PORT" ;; esac

# ---------------------------------------------------------------- 环境检查

# 环境不符合时：正式执行就停止，--dry-run 只提示
unsupported() { if [ "$DRY" = 1 ]; then warn "$1（正式执行会在这里停止）"; else die "$1"; fi; }

check_host() {
  local id='' ver='' m mem
  if [ -r /etc/os-release ]; then
    id=$(get_kv /etc/os-release ID | tr -d '"')
    ver=$(get_kv /etc/os-release VERSION_ID | tr -d '"')
  fi
  case "$id-$ver" in
    debian-12|debian-13|ubuntu-22.04|ubuntu-24.04) say "系统：$id $ver" ;;
    *) unsupported "只支持 Debian 12/13 与 Ubuntu 22.04/24.04，当前是 ${id:-未知} ${ver}" ;;
  esac
  m=$(uname -m)
  case $m in
    x86_64) GOARCH=amd64 NODEARCH=x64 ELF=3e00 ;;
    aarch64|arm64) GOARCH=arm64 NODEARCH=arm64 ELF=b700 ;;
    *) die "只支持 amd64 与 arm64，当前是 $m" ;;
  esac
  [ -d /run/systemd/system ] || unsupported "需要以 systemd 启动的系统"

  if [ -e "$UNIT" ] && ! grep -qF "$MARK" "$UNIT"; then
    die "$UNIT 已存在且不是本脚本创建的（可能是以前手动部署的）。迁移步骤见 docs/DEPLOY.md「从手动部署迁移」"
  fi
  if [ ! -e "$STATE_FILE" ]; then
    local p
    for p in "$PREFIX/bin/lunaris-backend" "$PREFIX/web"; do
      [ ! -e "$p" ] || die "$p 已存在且不是本脚本创建的。迁移步骤见 docs/DEPLOY.md「从手动部署迁移」，或换一个 --prefix"
    done
    if [ -e "$ETC/backend.env" ] && [ ! -e "$ENV_FILE" ]; then
      die "发现手动部署的 $ETC/backend.env。迁移步骤见 docs/DEPLOY.md「从手动部署迁移」"
    fi
  fi

  if tcp_open "$LOCAL_HOST" "$PORT"; then
    if ! { [ "$PORT" = "$OLD_PORT" ] && systemctl is-active --quiet "$SERVICE" 2>/dev/null; }; then
      die "端口 $PORT 已被其他程序占用，请用 --port 换一个"
    fi
  fi

  if [ -n "$PREBUILT" ]; then
    check_backend "$PREBUILT/lunaris-backend"
    [ -f "$PREBUILT/web/index.html" ] || die "缺少 $PREBUILT/web/index.html（应是 web/dist 的内容）"
  elif [ "$NO_BUILD" = 1 ]; then
    if [ ! -x "$PREFIX/bin/lunaris-backend" ] || [ ! -f "$PREFIX/web/index.html" ]; then
      unsupported "--no-build 需要 $PREFIX 里已有安装好的程序"
    fi
  else
    [ -f "$ROOT/server/go.mod" ] && [ -f "$ROOT/package-lock.json" ] || die "请在完整的代码仓库里运行，或使用 --prebuilt"
    if [ -r /proc/meminfo ]; then
      mem=$(sed -n 's/^MemTotal: *\([0-9]*\) kB.*/\1/p' /proc/meminfo)
      if [ "${mem:-9999999}" -lt 1800000 ]; then
        warn "内存不足 2 GB，编译可能失败；可设 LUNARIS_BUILD_PROCS=1，或在别的机器上编译后用 --prebuilt"
      fi
    fi
  fi
}

# 确认是本机架构的 Linux 可执行文件
check_backend() {
  [ -f "$1" ] || die "缺少 $1"
  if ! have od; then [ "$DRY" = 1 ] && return; die "缺少 od 命令"; fi
  [ "$(od -An -tx1 -N4 "$1" | tr -d ' \n')" = 7f454c46 ] || die "$1 不是 Linux 可执行文件"
  [ "$(od -An -tx1 -j18 -N2 "$1" | tr -d ' \n')" = "$ELF" ] || die "$1 的 CPU 架构与本机（$GOARCH）不符"
}

# ---------------------------------------------------------------- 软件包、用户、目录

export DEBIAN_FRONTEND=noninteractive NEEDRESTART_SUSPEND=1   # 不让 needrestart 顺手重启别的服务
APT_UPDATED=0
apt_install() {
  local p missing=()
  for p in "$@"; do
    if ! have dpkg-query || [ "$(dpkg-query -W -f='${db:Status-Status}' "$p" 2>/dev/null || true)" != installed ]; then missing+=("$p"); fi
  done
  [ ${#missing[@]} -gt 0 ] || return 0
  if [ "$APT_UPDATED" = 0 ]; then run apt-get update; APT_UPDATED=1; fi
  run apt-get install -y --no-install-recommends "${missing[@]}"
}

user_exists() { have getent && getent passwd "$1" >/dev/null; }

make_dir() { # <目录> <权限> [属主:组]；已存在的目录不改权限
  [ ! -d "$1" ] || return 0
  if [ -n "${3:-}" ]; then run install -d -m "$2" -o "${3%:*}" -g "${3#*:}" "$1"; else run install -d -m "$2" "$1"; fi
}

prepare_host() {
  step "目录与系统用户"
  make_dir "$ETC" 0755
  set_state PREFIX "$PREFIX"
  set_state SVC_USER "$SVC_USER"
  if user_exists "$SVC_USER"; then
    say "使用已有用户 $SVC_USER"
  else
    run useradd --system --user-group --no-create-home --home-dir "$DATA" --shell /usr/sbin/nologin "$SVC_USER"
    set_state USER_CREATED 1
  fi
  SVC_GROUP=$SVC_USER
  if user_exists "$SVC_USER"; then SVC_GROUP=$(id -gn "$SVC_USER"); fi
  make_dir "$PREFIX" 0755
  make_dir "$PREFIX/bin" 0755
  if [ ! -d "$DATA" ]; then
    make_dir "$DATA" 0750 "$SVC_USER:$SVC_GROUP"
    set_state DATA_CREATED 1
  fi
  make_dir "$DATA/media" 0750 "$SVC_USER:$SVC_GROUP"
  make_dir "$DATA/releases" 0750 "$SVC_USER:$SVC_GROUP"
}

# ---------------------------------------------------------------- 工具链与编译

fetch() { curl --proto '=https' --tlsv1.2 -fSL --retry 3 --connect-timeout 20 "$@"; }

# 已核对过的校验和写死在这里；其他版本从官方站点（不是镜像）取校验和
go_sha256() {
  case "$1-$GOARCH" in
    1.27.0-amd64) echo 675c26c449cbb18fc24b74650de1eabbae6e16f64326fd85a283fb3b58280685 ;;
    1.27.0-arm64) echo 51798d2c42d0e1c6ed7fd9f48728b4193abac9e8aad6dbac2fe96a81f5909bda ;;
    *) fetch -s "https://dl.google.com/go/go$1.linux-$GOARCH.tar.gz.sha256" ;;
  esac
}
node_sha256() {
  case "$1-$NODEARCH" in
    24.24.0-x64) echo e18f625c59096773a08eabc889e41a9b44a265478ca3ad36441b66f8216dde17 ;;
    24.24.0-arm64) echo 1d72b6c0f94bed300f455af7a57c373b1b899cf6768c51176b336a200db5de31 ;;
    *) fetch -s "https://nodejs.org/dist/v$1/SHASUMS256.txt" | sed -n "s/  node-v$1-linux-$NODEARCH\.tar\.xz\$//p" ;;
  esac
}

# install_tool <目录名> <下载地址> <校验和函数> VERSION：下载、校验、解压到 $PREFIX/toolchain/<目录名>
install_tool() {
  local dest="$PREFIX/toolchain/$1" url=$2 sum tmp old
  if [ -d "$dest" ]; then say "已有 $1"; return; fi
  if [ "$DRY" = 1 ]; then say "+ 下载 $url，核对 SHA256 后解压到 $dest"; return; fi
  make_dir "$PREFIX/toolchain" 0755
  sum=$("$3" "$4" | tr -d ' \r\n')
  [[ $sum =~ ^[0-9a-f]{64}$ ]] || die "没有取到 $1 的 SHA256"
  tmp="$PREFIX/toolchain/.tmp"
  rm -rf "$tmp"; mkdir "$tmp"
  say "下载 $url"
  fetch -o "$tmp/pkg" "$url"
  printf '%s  %s\n' "$sum" "$tmp/pkg" | sha256sum -c --quiet - || die "$1 的 SHA256 不符，已放弃"
  mkdir "$tmp/out"
  tar -xf "$tmp/pkg" -C "$tmp/out" --strip-components=1 --no-same-owner
  for old in "$PREFIX/toolchain/${1%%-*}"-*; do [ ! -e "$old" ] || rm -rf "$old"; done   # 清掉旧版本
  mv "$tmp/out" "$dest"
  rm -rf "$tmp"
}

# 以编译用户、干净的环境、较低优先级执行：build_as <工作目录> 命令…
build_as() {
  local dir=$1; shift
  if [ "$DRY" = 1 ]; then printf '+ (cd %s && nice -n %s' "$dir" "$BUILD_NICE"; printf ' %q' "$@"; printf ')\n'; return; fi
  # env 先设好变量再 exec runuser：代理地址等不会一直留在进程参数里
  env -i "${BUILD_ENV[@]}" "$(command -v runuser)" -u "$BUILD_USER" -- \
    env -C "$dir" HOME="$BUILD_HOME" PATH="$BUILD_PATH" nice -n "$BUILD_NICE" "$@"
}

build() {
  local go_ver b="$PREFIX/build" v
  go_ver=$(sed -n 's/^toolchain go\([0-9.]*\).*/\1/p' "$ROOT/server/go.mod")
  [ -n "$go_ver" ] || go_ver=$(sed -n 's/^go \([0-9.]*\).*/\1/p' "$ROOT/server/go.mod")
  [[ $go_ver =~ ^[0-9]+\.[0-9]+(\.[0-9]+)?$ ]] || die "无法从 server/go.mod 读出 Go 版本"
  [[ $go_ver =~ \..*\. ]] || go_ver=$go_ver.0

  step "编译工具（只放在 $PREFIX/toolchain）"
  install_tool "go-$go_ver" "${LUNARIS_GO_MIRROR:-https://dl.google.com/go}/go$go_ver.linux-$GOARCH.tar.gz" go_sha256 "$go_ver"
  install_tool "node-$NODE_VERSION" "${LUNARIS_NODE_MIRROR:-https://nodejs.org/dist}/v$NODE_VERSION/node-v$NODE_VERSION-linux-$NODEARCH.tar.xz" node_sha256 "$NODE_VERSION"

  step "编译（用户 $BUILD_USER，nice $BUILD_NICE，并行 $BUILD_PROCS）"
  # 单独的编译用户：npm 依赖的安装脚本既没有 root 权限，也读不到运行中服务的密钥
  if ! user_exists "$BUILD_USER"; then
    run useradd --system --user-group --no-create-home --home-dir "$b/home" --shell /usr/sbin/nologin "$BUILD_USER"
    set_state BUILD_USER_CREATED 1
  fi
  run rm -rf "$b/src" "$b/out"
  run install -d -m 0700 -o "$BUILD_USER" -g "$BUILD_USER" "$b" "$b/src" "$b/out" "$b/home"
  # 复制源码再编译，不在仓库里留下 root 属主的文件。排除项与 .dockerignore 一致
  if [ "$DRY" = 1 ]; then
    say "+ 复制 package.json package-lock.json packages web server 到 $b/src（不含 node_modules、dist、.env）"
  else
    tar -C "$ROOT" --exclude=node_modules --exclude=dist --exclude='.env' --exclude='.env.*' --exclude='*.pem' --exclude='*.ppk' \
      --exclude=server/bin --exclude=server/data -cf - package.json package-lock.json packages web server \
      | tar -C "$b/src" --no-same-owner -xf -
    chown -R "$BUILD_USER:$BUILD_USER" "$b/src"
  fi

  BUILD_HOME="$b/home"
  BUILD_PATH="$PREFIX/toolchain/node-$NODE_VERSION/bin:$PREFIX/toolchain/go-$go_ver/bin:/usr/bin:/bin"
  BUILD_ENV=(HOME="$BUILD_HOME" PATH="$BUILD_PATH" LANG=C.UTF-8 CI=1
    CGO_ENABLED=0 GOTOOLCHAIN=local GOPROXY="${GOPROXY:-https://proxy.golang.org,direct}"
    GOPATH="$b/home/go" GOCACHE="$b/home/go-build" GOMAXPROCS="$BUILD_PROCS" RAYON_NUM_THREADS="$BUILD_PROCS"
    npm_config_cache="$b/home/npm" npm_config_maxsockets="$NPM_JOBS" npm_config_jobs="$BUILD_PROCS" npm_config_update_notifier=false)
  v=${NPM_CONFIG_REGISTRY:-${npm_config_registry:-}}
  [ -z "$v" ] || BUILD_ENV+=("npm_config_registry=$v")
  for v in http_proxy https_proxy no_proxy HTTP_PROXY HTTPS_PROXY NO_PROXY; do
    [ -z "${!v:-}" ] || BUILD_ENV+=("$v=${!v}")
  done

  # 与根目录 Dockerfile 相同的两步
  build_as "$b/src" npm ci --no-audit --no-fund
  build_as "$b/src" npm run build:web
  build_as "$b/src/server" go build -p "$BUILD_PROCS" -trimpath -buildvcs=false -ldflags="-s -w" -o "$b/out/lunaris-backend" ./cmd/backend

  NEW_BIN="$b/out/lunaris-backend" NEW_WEB="$b/src/web/dist"
  [ "$DRY" = 1 ] || check_backend "$NEW_BIN"
}

# ---------------------------------------------------------------- 数据库

pg_admin() { runuser -u postgres -- psql -X -v ON_ERROR_STOP=1 -qAt -p "$PG_PORT" "$@"; }
db_login_ok() { PGPASSWORD=$DB_PASS PGCONNECT_TIMEOUT=5 psql -X -w -qAt -h 127.0.0.1 -p "$PG_PORT" -U "$DB" -d "$DB" -c 'SELECT 1' >/dev/null 2>&1; }
role_exists() { [ "$(pg_admin -d postgres -c "SELECT 1 FROM pg_roles WHERE rolname='$DB'")" = 1 ]; }
db_exists()   { [ "$(pg_admin -d postgres -c "SELECT 1 FROM pg_database WHERE datname='$DB'")" = 1 ]; }
clusters()    { if have pg_lsclusters; then pg_lsclusters -h; fi; }

pg_server_version() { # 已安装的最高服务端版本
  local d best=''
  for d in /usr/lib/postgresql/*/bin/initdb; do
    [ -x "$d" ] || continue
    d=${d#/usr/lib/postgresql/}; d=${d%%/*}
    [[ $d =~ ^[0-9]+$ ]] || continue
    if [ -z "$best" ] || [ "$d" -gt "$best" ]; then best=$d; fi
  done
  printf '%s' "$best"
}

need_pg14() { [ "$1" -ge 14 ] || die "需要 PostgreSQL 14 或更高版本，当前是 $1"; }

make_own_cluster() {
  local ver
  if [ "$(state PG_CLUSTER_CREATED)" = 1 ]; then     # 上次建好集群后中断
    PG_PORT=$(state PG_PORT); PG_VER=$(state PG_VERSION)
    run systemctl start "postgresql@$PG_VER-lunaris"
    return
  fi
  if clusters | grep -E '^[0-9]+ +lunaris ' >/dev/null; then die "已有名为 lunaris 的 PostgreSQL 集群，且不是本脚本创建的"; fi
  ver=$(pg_server_version)
  if [ -n "$ver" ]; then need_pg14 "$ver"; fi
  if [ -n "$PG_PORT" ]; then
    if tcp_open 127.0.0.1 "$PG_PORT"; then die "端口 $PG_PORT 已被占用，请换一个 --pg-port"; fi
  else
    PG_PORT=5433
    while tcp_open 127.0.0.1 "$PG_PORT" || clusters | grep -E "^[^ ]+ +[^ ]+ +$PG_PORT " >/dev/null; do PG_PORT=$((PG_PORT + 1)); done
  fi
  PG_VER=${ver:-VERSION}
  run pg_createcluster --port "$PG_PORT" --start-conf auto --locale C.UTF-8 --encoding UTF8 "$PG_VER" lunaris
  set_state PG_VERSION "$PG_VER"; set_state PG_PORT "$PG_PORT"; set_state PG_CLUSTER_CREATED 1
  run systemctl daemon-reload
  run systemctl start "postgresql@$PG_VER-lunaris"
}

pick_cluster() {
  local ver name port status rest found=()
  while read -r ver name port status rest; do
    [ -n "$ver" ] || continue
    if [ -n "$PG_PORT" ] && [ "$port" != "$PG_PORT" ]; then continue; fi
    case $status in *recovery*) continue ;; online*) found+=("$ver $name $port") ;; esac
  done < <(clusters)
  if [ ${#found[@]} = 0 ]; then
    if [ "$DRY" = 1 ]; then PG_PORT=${PG_PORT:-5432} PG_VER='VERSION'; return; fi
    die "没有找到正在运行${PG_PORT:+、端口为 $PG_PORT }的 PostgreSQL 集群（见 pg_lsclusters）。可启动它，或用 --own-cluster 新建独立集群"
  fi
  if [ ${#found[@]} -gt 1 ]; then
    printf '  %s\n' "${found[@]}" >&2
    die "有多个 PostgreSQL 集群在运行，请用 --pg-port 指定一个，或用 --own-cluster"
  fi
  read -r PG_VER name PG_PORT <<<"${found[0]}"
  say "使用 PostgreSQL $PG_VER 集群 $name（端口 $PG_PORT）"
  need_pg14 "$PG_VER"
}

create_db() { # 只建缺少的角色 / 数据库，从不修改已有的
  if [ "$DRY" = 1 ]; then
    say "+ 端口 $PG_PORT：CREATE ROLE $DB LOGIN（随机密码）；CREATE DATABASE $DB OWNER $DB；只允许该角色连接这个库"
    return
  fi
  # 密码走标准输入，不出现在进程参数里
  if ! role_exists; then printf "CREATE ROLE %s LOGIN PASSWORD '%s';\n" "$DB" "$DB_PASS" | pg_admin -d postgres; fi
  if ! db_exists; then
    pg_admin -d postgres -c "CREATE DATABASE $DB OWNER $DB TEMPLATE template0 ENCODING 'UTF8' LC_COLLATE 'C.UTF-8' LC_CTYPE 'C.UTF-8'"
    pg_admin -d postgres -c "REVOKE ALL ON DATABASE $DB FROM PUBLIC"
  fi
  db_login_ok || die "角色 $DB 无法用密码从 127.0.0.1:$PG_PORT 登录。请检查该集群的 listen_addresses 与 pg_hba.conf（本脚本不会修改它们），或改用 --own-cluster"
}

setup_database() {
  local url k
  step "数据库"
  url=$(get_kv "$ENV_FILE" LUNARIS_DATABASE_URL)
  if [ -n "$url" ]; then
    if [ "$OWN_CLUSTER" = 1 ] || [ -n "$PG_PORT" ]; then warn "$ENV_FILE 里已有数据库连接，忽略 --own-cluster / --pg-port"; fi
    local re="^postgres://$DB:([0-9a-f]+)@127\.0\.0\.1:([0-9]+)/$DB(\?.*)?\$"
    if [ "$(state DB_MANAGED)" = 1 ] && [[ $url =~ $re ]]; then
      DB_PASS=${BASH_REMATCH[1]} PG_PORT=${BASH_REMATCH[2]}
      if [ "$DRY" = 0 ] && db_login_ok; then say "沿用已有数据库（端口 $PG_PORT）"; else create_db; fi
    else
      say "使用 $ENV_FILE 里已配置的数据库，不做改动"
    fi
    return
  fi

  if [ -z "$(clusters)" ] && [ -z "$(pg_server_version)" ]; then
    apt_install postgresql
  fi
  if [ "$OWN_CLUSTER" = 1 ] || [ "$(state PG_CLUSTER_CREATED)" = 1 ]; then make_own_cluster; else pick_cluster; fi

  if [ "$DRY" = 0 ] && { role_exists || db_exists; }; then
    die "PostgreSQL（端口 $PG_PORT）里已有名为 $DB 的角色或数据库，而 $ENV_FILE 里没有它的连接信息。
本脚本不会改动已有的库。如果它就是 Lunaris 的库，请把 LUNARIS_DATABASE_URL、LUNARIS_SECRET_KEY、LUNARIS_JWT_SECRET 的原值写回 $ENV_FILE（权限 600）后重跑；否则请用 --own-cluster"
  fi

  # 先写密钥与连接串再建库：中途失败时重跑能接着用同一个密码。
  # 只有全新数据库才在这里生成密钥；已有库缺密钥时交给后端判断，它会拒绝用新密钥打开有数据的库
  for k in LUNARIS_JWT_SECRET LUNARIS_SECRET_KEY; do
    if [ -z "$(get_kv "$ENV_FILE" "$k")" ]; then
      if [ "$DRY" = 1 ]; then set_kv "$ENV_FILE" "$k" ''; else set_kv "$ENV_FILE" "$k" "$(gen_hex 32)"; fi
    fi
  done
  DB_PASS=
  [ "$DRY" = 1 ] || DB_PASS=$(gen_hex 24)
  set_state DB_MANAGED 1
  set_state PG_PORT "$PG_PORT"
  set_kv "$ENV_FILE" LUNARIS_DATABASE_URL "postgres://$DB:$DB_PASS@127.0.0.1:$PG_PORT/$DB?sslmode=disable"
  create_db
}

# ---------------------------------------------------------------- 配置、程序文件、服务

write_config() {
  step "配置 $ENV_FILE"
  set_kv "$ENV_FILE" LUNARIS_ADDR "$ADDR"
  set_kv "$ENV_FILE" LUNARIS_WEB_DIR "$PREFIX/web"
  [ -n "$(get_kv "$ENV_FILE" LUNARIS_CONFIG_FILE)" ] || set_kv "$ENV_FILE" LUNARIS_CONFIG_FILE "$DATA/config.json"
  [ -n "$(get_kv "$ENV_FILE" LUNARIS_MEDIA_DIR)" ] || set_kv "$ENV_FILE" LUNARIS_MEDIA_DIR "$DATA/media"
  [ -n "$(get_kv "$ENV_FILE" LUNARIS_RELEASE_DIR)" ] || set_kv "$ENV_FILE" LUNARIS_RELEASE_DIR "$DATA/releases"
  if [ -n "$PUBLIC_URL" ]; then set_kv "$ENV_FILE" LUNARIS_PUBLIC_URL "$PUBLIC_URL"; fi
}

install_files() {
  [ "$NO_BUILD" = 0 ] || return 0
  step "安装程序到 $PREFIX（上一版保留为 *.prev）"
  local bin="$PREFIX/bin/lunaris-backend" web="$PREFIX/web"
  run install -m 0755 -o root -g root "$NEW_BIN" "$bin.new"
  run rm -rf "$web.new"
  run cp -R -P "$NEW_WEB" "$web.new"
  if [ "$DRY" = 0 ]; then
    [ -z "$(find "$web.new" ! -type f ! -type d)" ] || die "网页文件里有符号链接或特殊文件，已停止"
    [ -f "$web.new/index.html" ] || die "网页构建结果里没有 index.html"
  fi
  run chown -R root:root "$web.new"
  run chmod -R u=rwX,go=rX "$web.new"
  # 到这里都准备好了再切换
  if [ -e "$bin" ]; then run cp -p "$bin" "$bin.prev"; fi
  run mv -f "$bin.new" "$bin"
  if [ -e "$web" ]; then run rm -rf "$web.prev"; run mv "$web" "$web.prev"; fi
  run mv "$web.new" "$web"
  [ -n "$PREBUILT" ] || run rm -rf "$PREFIX/build/src" "$PREFIX/build/out"   # 只留下载缓存，下次升级更快
}

write_unit() {
  step "systemd 服务 $SERVICE"
  local caps='CapabilityBoundingSet='
  if [ "$PORT" -lt 1024 ]; then caps=$'CapabilityBoundingSet=CAP_NET_BIND_SERVICE\nAmbientCapabilities=CAP_NET_BIND_SERVICE'; fi
  write_file "$UNIT" 0644 <<EOF
$MARK
# 重跑 install.sh 会覆盖本文件；自定义请用 systemctl edit $SERVICE
[Unit]
Description=Lunaris backend
After=network-online.target postgresql.service
Wants=network-online.target
StartLimitIntervalSec=300
StartLimitBurst=20

[Service]
User=$SVC_USER
Group=$SVC_GROUP
WorkingDirectory=$DATA
EnvironmentFile=$ENV_FILE
ExecStart=$PREFIX/bin/lunaris-backend
Restart=on-failure
RestartSec=3
UMask=0027

NoNewPrivileges=true
$caps
ProtectSystem=strict
ReadWritePaths=$DATA
ProtectHome=true
PrivateTmp=true
PrivateDevices=true
ProtectClock=true
ProtectControlGroups=true
ProtectHostname=true
ProtectKernelLogs=true
ProtectKernelModules=true
ProtectKernelTunables=true
ProtectProc=invisible
LockPersonality=true
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX AF_NETLINK
RestrictNamespaces=true
RestrictRealtime=true
RestrictSUIDSGID=true
SystemCallArchitectures=native
SystemCallFilter=@system-service
SystemCallErrorNumber=EPERM

[Install]
WantedBy=multi-user.target
EOF
  set_state UNIT_CREATED 1
  run systemctl daemon-reload
  run systemctl enable "$SERVICE"
  run systemctl reset-failed "$SERVICE" || true
  run systemctl restart "$SERVICE"
}

health() { curl --noproxy '*' -fsS -m 5 "$LOCAL_URL/api/v1/health" >/dev/null 2>&1; }

wait_healthy() {
  step "等待服务就绪"
  if [ "$DRY" = 1 ]; then say "+ 轮询 $LOCAL_URL/api/v1/health，最多 120 秒"; return; fi
  local i
  for ((i = 0; i < 60; i++)); do
    if health && systemctl is-active --quiet "$SERVICE"; then say "健康检查通过"; return; fi
    if systemctl is-failed --quiet "$SERVICE"; then break; fi
    sleep 2
  done
  local why # 后端说得出原因时直接显示（配置不对、密钥太弱、连不上数据库等）
  why=$(journalctl -o cat --no-pager -u "$SERVICE" -n 50 2>/dev/null | sed -n 's/.*"level":"ERROR".*"err":"\(.*\)"}.*/\1/p' | tail -n 1)
  [ -z "$why" ] || say "原因：$why" >&2
  say "服务未就绪。配置在 $ENV_FILE，查看日志：journalctl -u $SERVICE -n 50" >&2
  if [ -e "$PREFIX/bin/lunaris-backend.prev" ]; then
    say "上一版程序保留在 $PREFIX/bin/lunaris-backend.prev 与 $PREFIX/web.prev；数据库若已迁移，回退前请先恢复升级前的备份" >&2
  fi
  exit 1
}

# 与 Docker 安装相同：后端每次启动生成一次性令牌并写进日志，初始化完成后失效。
# 这里把带令牌的地址存成只有 root 可读的文件，不打印出来
SETUP_PENDING=0
save_setup_token() {
  if [ "$DRY" = 1 ]; then say "+ 若实例未初始化：把带一次性令牌的设置地址写入 $TOKEN_FILE（权限 600，不打印）"; return; fi
  local inv token='' i base=$LOCAL_URL
  if ! curl --noproxy '*' -fsS -m 10 "$LOCAL_URL/api/v1/setup/status" 2>/dev/null | grep -E '"needsSetup": *true' >/dev/null; then
    rm -f "$TOKEN_FILE"
    return
  fi
  SETUP_PENDING=1
  inv=$(systemctl show -p InvocationID --value "$SERVICE")
  for ((i = 0; i < 10; i++)); do
    token=$(journalctl -o cat --no-pager "_SYSTEMD_INVOCATION_ID=$inv" 2>/dev/null | sed -n 's/.*"setupToken":"\([0-9a-f]*\)".*/\1/p' | tail -n 1)
    [ -z "$token" ] || break
    sleep 1
  done
  if [ -z "$token" ]; then rm -f "$TOKEN_FILE"; return; fi
  [ -z "$(get_kv "$ENV_FILE" LUNARIS_PUBLIC_URL)" ] || base=$(get_kv "$ENV_FILE" LUNARIS_PUBLIC_URL)
  rm -f "$TOKEN_FILE"
  (umask 077; cat >"$TOKEN_FILE" <<EOF
# 首次设置地址。令牌在服务重启后更换，初始化完成后失效。
# 重启过服务请重跑 install.sh --no-build，或查看：journalctl -u $SERVICE | grep setupToken
${base%/}/app/#setup=$token
EOF
  )
}

summary() {
  local url shown=$LOCAL_URL
  url=$(get_kv "$ENV_FILE" LUNARIS_PUBLIC_URL); url=${PUBLIC_URL:-$url}
  case $BIND in 0.0.0.0|::) shown="http://<本机 IP>:$PORT" ;; esac
  step "$([ "$DRY" = 1 ] && echo '以上为预演，未做任何修改。安装完成后会显示：' || echo '完成')"
  say "访问地址：      $shown/app/"
  [ -z "$url" ] || say "对外地址：      $url/app/（需先配好反向代理）"
  if [ "$DRY" = 1 ] || [ -e "$TOKEN_FILE" ]; then
    say "首次设置：      一次性设置地址在文件 $TOKEN_FILE（只有 root 可读：sudo cat $TOKEN_FILE）"
  elif [ "$SETUP_PENDING" = 1 ]; then
    say "首次设置：      没能从日志取到令牌，请查看 journalctl -u $SERVICE | grep setupToken"
  else
    say "首次设置：      实例已经初始化过"
  fi
  say "配置与密钥：    $ENV_FILE —— 请连同数据库、$DATA 一起备份，丢失后已保存的渠道 Key 无法解密"
  say "日志：          journalctl -u $SERVICE -f"
  say "升级：          先备份，再 git pull && sudo $ROOT/deploy/native/install.sh"
  say "卸载：          sudo $ROOT/deploy/native/uninstall.sh（默认保留数据）"
  say ""
  say "本脚本没有配置 HTTPS，也没有改动防火墙。对公网开放前请按 docs/DEPLOY.md 的“反向代理与 HTTPS”一节配置 Caddy 或 nginx。"
  case $BIND in 127.*|::1|localhost) ;; *) warn "服务正以明文 HTTP 监听 $ADDR，请确认只在内网可达" ;; esac
}

# ---------------------------------------------------------------- 主流程

check_host

if [ -n "$PREBUILT" ]; then src="使用 $PREBUILT"; elif [ "$NO_BUILD" = 1 ]; then src="不更新程序"; else src="从 $ROOT 编译"; fi
if [ -n "$(get_kv "$ENV_FILE" LUNARIS_DATABASE_URL)" ]; then dbplan="沿用 $ENV_FILE 里的连接"
elif [ "$OWN_CLUSTER" = 1 ]; then dbplan="新建独立集群 lunaris（端口 ${PG_PORT:-自动选择}）"
else dbplan="在本机 PostgreSQL（没有则安装）里新建库和角色 $DB"; fi
step "将要执行"
say "程序：    $src → $PREFIX"
say "服务：    $SERVICE（用户 $SVC_USER，监听 $ADDR）"
say "数据库：  $dbplan"
say "配置：    $ENV_FILE    数据：$DATA"

if [ "$DRY" = 0 ]; then
  if [ "$YES" = 0 ]; then
    [ -t 0 ] || die "非交互运行请加 --yes"
    read -r -p "继续？[y/N] " answer
    case $answer in y|Y|yes|YES) ;; *) say "已取消"; exit 0 ;; esac
  fi
  exec 9>/run/lunaris-native-install.lock
  flock -n 9 || die "另一个安装或卸载正在进行"
fi

step "基础软件包"
apt_install curl ca-certificates tar xz-utils

prepare_host
if [ -n "$PREBUILT" ]; then
  NEW_BIN="$PREBUILT/lunaris-backend" NEW_WEB="$PREBUILT/web"
elif [ "$NO_BUILD" = 0 ]; then
  build
fi
setup_database
write_config
install_files
write_unit
wait_healthy
save_setup_token
summary
