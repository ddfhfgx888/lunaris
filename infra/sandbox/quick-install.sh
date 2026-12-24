#!/usr/bin/env bash
# 一条命令装好沙箱节点（Debian 13）：装 Docker、从源码编译 sandbox-agent、构建沙箱镜像、装 systemd 服务与出网防火墙。
# 先在“平台控制台 → 能力与扩展 → 代码沙箱 → 注册沙箱节点”拿到令牌，再在节点上的代码仓库里执行：
#   sudo ./infra/sandbox/quick-install.sh <agent 令牌> <监听地址，如 10.77.1.10:7070>
# 默认装到 /opt/lunaris、/etc/lunaris，用户 lunaris-agent；可用环境变量 LUNARIS_PREFIX、LUNARIS_ETC_DIR、LUNARIS_AGENT_USER 更改。
# 监听地址只用内网或 WireGuard 地址：拿到令牌的人可以在这台机器上启动容器。见 docs/SANDBOX.md。
set -euo pipefail
TOKEN=${1:?用法: quick-install.sh <agent 令牌> <监听地址>}
ADDR=${2:?请给出监听地址，如 10.77.1.10:7070}
DIR=$(cd "$(dirname "$0")" && pwd)
ROOT=$(cd "$DIR/../.." && pwd)

[ "$(id -u)" = 0 ] || { echo "请用 root 或 sudo 执行" >&2; exit 1; }
# 逐项检查：已经装了 Docker 的机器也可能没有防火墙脚本要用的 iptables
PKGS=
command -v docker >/dev/null || PKGS="docker.io docker-cli ca-certificates"
command -v iptables >/dev/null || PKGS="$PKGS iptables"
if [ -n "$PKGS" ]; then
  apt-get update
  # shellcheck disable=SC2086
  apt-get install -y $PKGS
fi
systemctl enable --now docker >/dev/null

OUT=$(mktemp -d)
trap 'rm -rf "$OUT"' EXIT
# 用官方 Go 镜像编译，节点上不需要装 Go
docker run --rm -v "$ROOT/server:/src:ro" -v "$OUT:/out" -w /src -e CGO_ENABLED=0 -e GOPROXY="${GOPROXY:-https://proxy.golang.org,direct}" golang:1.27-bookworm \
  go build -trimpath -buildvcs=false -o /out/lunaris-sandbox-agent ./cmd/sandbox-agent

bash "$DIR/install.sh" "$OUT/lunaris-sandbox-agent" "$TOKEN" "$ADDR"
