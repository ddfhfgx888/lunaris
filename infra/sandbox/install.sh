#!/usr/bin/env bash
# 在沙箱节点（Debian 13 VM）上安装 agent。用法：sudo ./install.sh <sandbox-agent 二进制> <agent 令牌> [监听地址]
# 令牌来自平台控制台「沙箱节点」页面（创建节点时显示一次）。监听地址请使用内网 / WireGuard 地址，例如 10.77.1.10:7070
set -euo pipefail
BIN=${1:?sandbox-agent binary}
TOKEN=${2:?agent token}
ADDR=${3:-0.0.0.0:7070}
DIR=$(cd "$(dirname "$0")" && pwd)
# 可用环境变量改安装位置（默认值不变；安装与更新时要用同样的值）
PREFIX=${LUNARIS_PREFIX:-/opt/lunaris}
ETC=${LUNARIS_ETC_DIR:-/etc/lunaris}
AGENT_USER=${LUNARIS_AGENT_USER:-lunaris-agent}
for p in "$PREFIX" "$ETC"; do
  [[ $p =~ ^/[A-Za-z0-9._/-]+$ ]] || { echo "路径须是绝对路径，且只含字母、数字和 . _ - /：$p" >&2; exit 1; }
done
[[ $AGENT_USER =~ ^[a-z_][a-z0-9_-]*$ ]] || { echo "LUNARIS_AGENT_USER 不合法：$AGENT_USER" >&2; exit 1; }
# 安装 systemd 单元，把模板里的默认路径和用户换成上面的值
install_unit() {
  sed -e "s|/opt/lunaris/|$PREFIX/|g" -e "s|/etc/lunaris/|$ETC/|g" -e "s|^User=lunaris-agent\$|User=$AGENT_USER|" "$DIR/$1" > "/etc/systemd/system/$1"
  chmod 0644 "/etc/systemd/system/$1"
}

if ! command -v docker >/dev/null; then
  apt-get update && apt-get install -y docker.io
fi
id "$AGENT_USER" >/dev/null 2>&1 || useradd --system --home "$PREFIX" --shell /usr/sbin/nologin -G docker "$AGENT_USER"
install -d "$PREFIX/bin" "$ETC"
install -m 0755 "$BIN" "$PREFIX/bin/lunaris-sandbox-agent"
umask 077
cat > "$ETC/sandbox-agent.env" <<EOF
LUNARIS_AGENT_ADDR=$ADDR
LUNARIS_AGENT_TOKEN=$TOKEN
LUNARIS_SANDBOX_IMAGE=lunaris-sandbox:latest
EOF
chgrp docker "$ETC/sandbox-agent.env" && chmod 0640 "$ETC/sandbox-agent.env"

docker build -t lunaris-sandbox:latest "$DIR"
# 出网防火墙：创建带保护的 lunaris-egress 网络（允许公网，禁止内网 / WireGuard / 元数据 / 宿主），agent 只在看到它时才让沙箱联网
install -m 0755 "$DIR/lunaris-sandbox-fw.sh" "$PREFIX/bin/lunaris-sandbox-fw.sh"
install_unit lunaris-sandbox-fw.service
install_unit lunaris-sandbox-agent.service
systemctl daemon-reload
systemctl enable lunaris-sandbox-fw
systemctl restart lunaris-sandbox-fw

# 联网沙箱用公共 DNS。默认的 1.1.1.1 / 8.8.8.8 在有的网络里连不上，这里实测，不通就用节点自己配置的公共解析器；
# 有的路由器拦截对外的 UDP 53，再改用 TCP 查询
node_dns=$({ resolvectl dns 2>/dev/null || true; sed -n 's/^nameserver//p' /etc/resolv.conf; } | grep -oE '\b[0-9]+(\.[0-9]+){3}\b' \
  | grep -vE '^(0|10|127|169\.254|192\.168|172\.(1[6-9]|2[0-9]|3[01])|100\.(6[4-9]|[7-9][0-9]|1[01][0-9]|12[0-7]))\.' | awk '!seen[$0]++' | paste -sd, - || true)
dns_works() { # <解析器，逗号分隔> <1 = 用 TCP>
  local args=() ip
  for ip in ${1//,/ }; do args+=(--dns "$ip"); done
  if [ "$2" = 1 ]; then args+=(--dns-option use-vc); fi
  timeout 30 docker run --rm --network lunaris-egress "${args[@]}" lunaris-sandbox:latest timeout 12 getent hosts example.com >/dev/null 2>&1
}
SANDBOX_DNS='' DNS_TCP=''
for tcp in 0 1; do
  for c in "${LUNARIS_SANDBOX_DNS:-}" 1.1.1.1,8.8.8.8 "$node_dns"; do
    if [ -n "$c" ] && dns_works "$c" "$tcp"; then SANDBOX_DNS=$c DNS_TCP=$tcp; break 2; fi
  done
done
if [ -n "$SANDBOX_DNS" ]; then
  echo "沙箱 DNS：$SANDBOX_DNS（$([ "$DNS_TCP" = 1 ] && echo TCP || echo UDP)）"
  printf 'LUNARIS_SANDBOX_DNS=%s\nLUNARIS_SANDBOX_DNS_TCP=%s\n' "$SANDBOX_DNS" "$DNS_TCP" >> "$ETC/sandbox-agent.env"
else
  echo "警告：联网沙箱无法解析域名。请用能连通的公共 DNS 重新执行：sudo env LUNARIS_SANDBOX_DNS=<公网 IP> …" >&2
fi
systemctl enable lunaris-sandbox-agent
systemctl restart lunaris-sandbox-agent
echo "完成。回到平台控制台点击节点的「检测」确认状态为正常。"
