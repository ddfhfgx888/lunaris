#!/usr/bin/env bash
# 沙箱出网防火墙（在沙箱节点上以 root 运行，幂等）。
# 作用：创建带保护的 Docker 网络 lunaris-egress（10.99.0.0/24），允许其容器访问公网，但禁止：
#   - 访问任何私有 / 保留地址：10/8（含 WireGuard 10.77.0.0/24）、172.16/12、192.168/16（局域网、路由器）、
#     169.254/16（云元数据）、100.64/10、127/8、组播等；
#   - 访问宿主本机（INPUT 全部丢弃：agent 7070、sshd、WireGuard 隧道端点都不可达）；
#   - 发邮件端口 25 / 465 / 587（防滥发垃圾邮件）；
#   - 单容器并发连接超过 300。
# 网络带标签 lunaris.egress=guarded，sandbox-agent 只有看到这个标签才会让容器联网（失败即关闭）。
set -euo pipefail
NET=${LUNARIS_SANDBOX_INTERNET_NET:-lunaris-egress}
SUBNET=10.99.0.0/24
GW=10.99.0.1
IPT=iptables

# 等 Docker 建好 DOCKER-USER 链
for _ in $(seq 1 30); do $IPT -S DOCKER-USER >/dev/null 2>&1 && break; sleep 1; done
$IPT -S DOCKER-USER >/dev/null

# --- 转发链（容器 -> 外部）---
$IPT -N LUNARIS-EGRESS 2>/dev/null || $IPT -F LUNARIS-EGRESS
for cidr in 0.0.0.0/8 10.0.0.0/8 100.64.0.0/10 127.0.0.0/8 169.254.0.0/16 172.16.0.0/12 192.0.0.0/24 192.168.0.0/16 198.18.0.0/15 224.0.0.0/4 240.0.0.0/4; do
  $IPT -A LUNARIS-EGRESS -d "$cidr" -j DROP
done
$IPT -A LUNARIS-EGRESS -p tcp -m multiport --dports 25,465,587 -j DROP
$IPT -A LUNARIS-EGRESS -p tcp --syn -m connlimit --connlimit-above 300 --connlimit-mask 32 -j DROP
$IPT -A LUNARIS-EGRESS -j RETURN
$IPT -C DOCKER-USER -s "$SUBNET" -j LUNARIS-EGRESS 2>/dev/null || $IPT -I DOCKER-USER 1 -s "$SUBNET" -j LUNARIS-EGRESS

# --- 输入链（容器 -> 宿主本机）：一律丢弃 ---
$IPT -N LUNARIS-IN 2>/dev/null || $IPT -F LUNARIS-IN
$IPT -A LUNARIS-IN -j DROP
$IPT -C INPUT -s "$SUBNET" -j LUNARIS-IN 2>/dev/null || $IPT -I INPUT 1 -s "$SUBNET" -j LUNARIS-IN

# --- 网络（规则装好之后才创建，带标签）---
if ! docker network inspect "$NET" >/dev/null 2>&1; then
  docker network create --subnet "$SUBNET" --gateway "$GW" --label lunaris.egress=guarded \
    -o com.docker.network.bridge.enable_icc=false "$NET" >/dev/null
fi
[ "$(docker network inspect -f '{{index .Labels "lunaris.egress"}}' "$NET")" = guarded ] || { echo "网络 $NET 已存在但没有 guarded 标签，请先删除它再运行本脚本" >&2; exit 1; }
echo "lunaris-sandbox-fw: ok ($NET $SUBNET)"
