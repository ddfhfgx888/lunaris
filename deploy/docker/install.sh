#!/usr/bin/env bash
# 在 Debian 13 上一步部署 Lunaris（Docker Compose）。在代码仓库里执行：
#   sudo ./deploy/docker/install.sh                      # 只在本机 127.0.0.1:8080 可访问
#   sudo ./deploy/docker/install.sh chat.example.com     # 域名 + 自动 HTTPS（域名需已解析到本机，放行 80/443）
# 可重复执行：已有的 .env 和数据卷不会被覆盖。
set -euo pipefail
DOMAIN=${1:-}
DIR=$(cd "$(dirname "$0")" && pwd)

[ "$(id -u)" = 0 ] || { echo "请用 root 或 sudo 执行" >&2; exit 1; }
if ! docker compose version >/dev/null 2>&1 || ! command -v curl >/dev/null; then
  apt-get update
  apt-get install -y docker.io docker-cli docker-compose docker-buildx curl ca-certificates
fi
systemctl enable --now docker >/dev/null

cd "$DIR"
# .env 不存在、或你自己建的 .env 里还没有数据库密码时，生成一个随机密码（已有的值不会被覆盖）
if ! grep -q '^POSTGRES_PASSWORD=.' .env 2>/dev/null; then
  (umask 077; printf 'POSTGRES_PASSWORD=%s\n' "$(od -An -N24 -tx1 /dev/urandom | tr -d ' \n')" >> .env)
fi
if [ -n "$DOMAIN" ]; then
  sed -i '/^LUNARIS_DOMAIN=/d;/^LUNARIS_PUBLIC_URL=/d' .env
  printf 'LUNARIS_DOMAIN=%s\nLUNARIS_PUBLIC_URL=https://%s\n' "$DOMAIN" "$DOMAIN" >> .env
fi

PROFILE=()
grep -q '^LUNARIS_DOMAIN=' .env && PROFILE=(--profile https)
docker compose "${PROFILE[@]}" up -d --build

PORT=$(sed -n 's/^LUNARIS_PORT=//p' .env); PORT=${PORT:-8080}
echo "等待服务启动…"
for _ in $(seq 1 60); do
  curl -fsS "http://127.0.0.1:$PORT/api/v1/health" >/dev/null 2>&1 && break
  sleep 2
done
curl -fsS "http://127.0.0.1:$PORT/api/v1/health" >/dev/null || { echo "服务未就绪，查看日志：docker compose logs backend" >&2; exit 1; }

TOKEN=$(docker compose logs backend 2>/dev/null | grep -o '"setupToken":"[0-9a-f]*"' | tail -n 1 | cut -d'"' -f4 || true)
if [ -n "$DOMAIN" ]; then URL="https://$DOMAIN/app/"; else URL="http://127.0.0.1:$PORT/app/"; fi
if [ -n "$TOKEN" ]; then
  echo "打开下面的地址完成首次设置（令牌只在初始化完成前有效）："
  echo "  $URL#setup=$TOKEN"
else
  echo "实例已经初始化过：$URL"
fi
