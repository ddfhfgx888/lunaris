#!/usr/bin/env bash
# 卸载 deploy/native/install.sh 安装的 Lunaris。只删安装脚本记录为自己创建的东西。
#   sudo ./deploy/native/uninstall.sh                # 删程序和服务，保留数据库、数据目录、配置（重装即可恢复）
#   sudo ./deploy/native/uninstall.sh --purge-data   # 连数据一起永久删除（需要输入确认）
set -Eeuo pipefail

ETC=/etc/lunaris
ENV_FILE=$ETC/lunaris.env
STATE_FILE=$ETC/native-install.state
TOKEN_FILE=$ETC/setup-token.txt
DATA=/var/lib/lunaris
SERVICE=lunaris-backend
UNIT=/etc/systemd/system/$SERVICE.service
MARK='# managed-by: lunaris deploy/native/install.sh'
BUILD_USER=lunaris-build
DB=lunaris

usage() {
  cat <<'EOF'
用法 / Usage: sudo ./deploy/native/uninstall.sh [选项]

  --purge-data   同时永久删除数据库、上传文件、配置与密钥（需要输入 delete 确认）
  --yes          不询问；与 --purge-data 同用时视为已确认删除数据
  --dry-run      只打印将执行的操作
  --help         显示本帮助

不会删除 apt 安装的软件包（PostgreSQL、curl 等），也不会动其他数据库和沙箱 agent。
EOF
}

say()  { printf '%s\n' "$*"; }
die()  { printf '错误：%s\n' "$*" >&2; exit 1; }
run()  { if [ "$DRY" = 1 ]; then printf '+'; printf ' %q' "$@"; printf '\n'; else "$@"; fi; }
get_kv() { if [ -r "$1" ]; then sed -n "s/^$2=//p" "$1" | tail -n 1; fi; }
state()  { get_kv "$STATE_FILE" "$1"; }
clear_state() { if [ "$DRY" = 0 ]; then sed -i "/^$1=/d" "$STATE_FILE"; fi; }
remove_empty() { if [ -d "$1" ]; then run rmdir --ignore-fail-on-non-empty "$1"; fi; }

PURGE=0 YES=0 DRY=0
for a in "$@"; do
  case $a in
    --purge-data) PURGE=1 ;;
    --yes|-y) YES=1 ;;
    --dry-run) DRY=1 ;;
    --help|-h) usage; exit 0 ;;
    *) usage >&2; die "未知选项：$a" ;;
  esac
done
[ "$DRY" = 1 ] || [ "$EUID" = 0 ] || die "请用 root 或 sudo 执行"
[ -r "$STATE_FILE" ] || die "没有找到 $STATE_FILE：本机没有用 install.sh 安装过，或已经彻底卸载"
cd /
unset PGHOST PGHOSTADDR PGPORT PGUSER PGDATABASE PGPASSWORD PGPASSFILE PGSERVICE PGSERVICEFILE PGOPTIONS PGCLUSTER
trap 'printf "错误：第 %s 行执行失败，已停止。可以重跑本脚本。\n" "$LINENO" >&2' ERR

PREFIX=$(state PREFIX)
SVC_USER=$(state SVC_USER)
[[ $PREFIX =~ ^/[A-Za-z0-9._-]+(/[A-Za-z0-9._-]+)*$ ]] && [[ "$PREFIX/" != */../* ]] || die "$STATE_FILE 里的 PREFIX 不正常，已停止"
[[ $SVC_USER =~ ^[a-z_][a-z0-9_-]{0,31}$ ]] || die "$STATE_FILE 里的 SVC_USER 不正常，已停止"

# 数据库怎么处理：none 不动，db 删库和角色，cluster 删独立集群
DB_ACTION=none
PG_PORT=$(state PG_PORT)
PG_VER=$(state PG_VERSION)
url=$(get_kv "$ENV_FILE" LUNARIS_DATABASE_URL)
if [ "$(state PG_CLUSTER_CREATED)" = 1 ]; then
  DB_ACTION=cluster
elif [ "$(state DB_MANAGED)" = 1 ] && [[ $url =~ ^postgres://$DB:[^@]*@127\.0\.0\.1:([0-9]+)/$DB(\?.*)?$ ]]; then
  DB_ACTION=db PG_PORT=${BASH_REMATCH[1]}
fi

say "将删除：服务 $SERVICE、$PREFIX 下由安装脚本放置的 bin/lunaris-backend、web、toolchain、build"
if [ "$PURGE" = 1 ]; then
  say ""
  say "以及以下数据，永久删除、无法恢复："
  case $DB_ACTION in
    cluster) say "  - PostgreSQL 独立集群 $PG_VER/lunaris（其中的所有数据库）" ;;
    db)      say "  - PostgreSQL（端口 $PG_PORT）里的数据库和角色 $DB" ;;
    none)    say "  - （数据库不是安装脚本创建的，不会删除）" ;;
  esac
  if [ "$(state DATA_CREATED)" = 1 ]; then say "  - $DATA（上传文件、媒体、安装包）"; else say "  - （$DATA 在安装前就存在，不会删除）"; fi
  say "  - $ENV_FILE（含加密渠道 Key 的主密钥）"
else
  say "保留：数据库、$DATA、$ENV_FILE、用户 $SVC_USER（用 --purge-data 才会删除）"
fi

if [ "$DRY" = 0 ]; then
  if [ "$YES" = 0 ]; then
    [ -t 0 ] || die "非交互运行请加 --yes"
    if [ "$PURGE" = 1 ]; then
      read -r -p "输入 delete 确认永久删除数据： " answer
      [ "$answer" = delete ] || { say "已取消"; exit 0; }
    else
      read -r -p "继续？[y/N] " answer
      case $answer in y|Y|yes|YES) ;; *) say "已取消"; exit 0 ;; esac
    fi
  fi
  exec 9>/run/lunaris-native-install.lock
  flock -n 9 || die "另一个安装或卸载正在进行"
fi

# ---- 服务与程序 ----
if [ -e "$UNIT" ] && grep -qF "$MARK" "$UNIT"; then
  run systemctl disable --now "$SERVICE"
  run rm -f "$UNIT"
  run systemctl daemon-reload
fi
run rm -rf "$PREFIX/bin/lunaris-backend" "$PREFIX/bin/lunaris-backend.prev" "$PREFIX/bin/lunaris-backend.new" \
  "$PREFIX/web" "$PREFIX/web.prev" "$PREFIX/web.new" "$PREFIX/toolchain" "$PREFIX/build"
remove_empty "$PREFIX/bin"
remove_empty "$PREFIX"
run rm -f "$TOKEN_FILE"
if [ "$(state BUILD_USER_CREATED)" = 1 ]; then
  if getent passwd "$BUILD_USER" >/dev/null 2>&1; then run userdel "$BUILD_USER"; fi
  clear_state BUILD_USER_CREATED
fi

if [ "$PURGE" = 0 ]; then
  say ""
  say "已卸载程序，数据保留。重新运行 install.sh 可恢复；彻底删除：sudo $0 --purge-data"
  exit 0
fi

# ---- 数据 ----
pg_admin() { run runuser -u postgres -- psql -X -v ON_ERROR_STOP=1 -q -p "$PG_PORT" -d postgres "$@"; }
case $DB_ACTION in
  cluster)
    if pg_lsclusters -h 2>/dev/null | grep -E "^$PG_VER +lunaris " >/dev/null; then
      run pg_dropcluster --stop "$PG_VER" lunaris
      run systemctl daemon-reload
    else
      say "没有找到集群 $PG_VER/lunaris，跳过（若升级过大版本，请自行用 pg_dropcluster 删除）"
    fi
    clear_state PG_CLUSTER_CREATED ;;
  db)
    pg_admin -c "DROP DATABASE IF EXISTS $DB"
    pg_admin -c "DROP ROLE IF EXISTS $DB" ;;
esac
clear_state DB_MANAGED
if [ "$(state DATA_CREATED)" = 1 ]; then run rm -rf "$DATA"; fi
if [ "$(state USER_CREATED)" = 1 ] && getent passwd "$SVC_USER" >/dev/null 2>&1; then run userdel "$SVC_USER"; fi
run rm -f "$ENV_FILE" "$STATE_FILE"
remove_empty "$ETC"
say ""
say "已彻底卸载。apt 安装的软件包（如 postgresql）保留，不需要时请自行删除。"
