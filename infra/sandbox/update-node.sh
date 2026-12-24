#!/usr/bin/env bash
# 沙箱节点一次性更新（root 运行；也可由一次性开机单元调用）。用法：update-node.sh <新 agent 二进制> <期望 sha256>
# 步骤：校验 agent -> 备份旧 agent -> 构建镜像（先建新标签，成功后再切 latest）-> 安装防火墙与 agent 服务 -> 冒烟。任何一步失败即停止。
set -euo pipefail
BIN=${1:?agent binary}; WANT=${2:?sha256}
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
echo "$WANT  $BIN" | sha256sum -c -
TS=$(date +%Y%m%d-%H%M%S); RB=$PREFIX/rollback/sandbox-$TS; mkdir -p "$RB"
cp -a "$PREFIX/bin/lunaris-sandbox-agent" "$RB/" ; cp -a /etc/systemd/system/lunaris-sandbox-agent.service "$RB/" ; echo "rollback: $RB"
docker build -t lunaris-sandbox:new "$DIR"
install -m 0755 "$DIR/lunaris-sandbox-fw.sh" "$PREFIX/bin/lunaris-sandbox-fw.sh"
install_unit lunaris-sandbox-fw.service
install_unit lunaris-sandbox-agent.service
systemctl daemon-reload
systemctl enable --now lunaris-sandbox-fw
bash "$DIR/fw-smoke.sh" lunaris-sandbox:new lunaris-egress || { echo "冒烟失败：不切换镜像与 agent"; exit 1; }
docker tag lunaris-sandbox:new lunaris-sandbox:latest
install -m 0755 "$BIN" "$PREFIX/bin/lunaris-sandbox-agent"
systemctl restart lunaris-sandbox-agent; sleep 2; systemctl is-active lunaris-sandbox-agent
docker image ls lunaris-sandbox
echo "update-node: done"
