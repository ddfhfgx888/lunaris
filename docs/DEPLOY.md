# 部署指南（不用 Docker：systemd + PostgreSQL + nginx / Caddy）

下文用 `chat.example.com` 代表你的域名。用 Docker 的话看 [SETUP.md](SETUP.md)，不需要本文。

* **第 1–2 节**：用安装脚本部署（推荐）。
* **第 3 节**：反向代理与 HTTPS，两种方式都需要。
* **附录**：完全手动的步骤。

> 安装、重启、升级、卸载（保留数据后重装，以及 `--purge-data`）在 Debian 13 amd64 上实测过。Debian 12、Ubuntu、arm64、`--own-cluster`、`--prebuilt`、外部数据库、第 3 节的反向代理和附录的手动步骤没有实测，请先在测试机上试，并看一遍 `--dry-run` 的输出。

## 1. 用脚本安装

支持 Debian 12/13、Ubuntu 22.04/24.04，amd64 / arm64，需要 systemd。在代码仓库里执行：

```bash
./deploy/native/install.sh --dry-run        # 只打印将做什么，不修改系统，不需要 root
sudo ./deploy/native/install.sh --public-url https://chat.example.com
```

完成后服务监听 `127.0.0.1:8080`，网页也由后端提供。首次设置的一次性地址写在 `/etc/lunaris/setup-token.txt`（只有 root 可读，脚本不会打印令牌）：

```bash
sudo cat /etc/lunaris/setup-token.txt
```

令牌在服务每次重启后更换，初始化完成后失效。重启过服务时重跑 `install.sh --no-build`，或执行 `journalctl -u lunaris-backend | grep setupToken`。

### 常用选项

| 选项 | 说明 |
|---|---|
| `--port` / `--bind` | 监听端口与地址，默认 `8080` / `127.0.0.1` |
| `--public-url` | 对外访问地址，也可以在向导里填 |
| `--prefix` / `--user` | 程序目录与服务用户，默认 `/opt/lunaris` / `lunaris`；安装后不能更改 |
| `--pg-port` | 本机有多个 PostgreSQL 集群时指定用哪一个 |
| `--own-cluster` | 不用现有集群，新建一个独立的（名为 `lunaris`，默认取 5433 起的空闲端口） |
| `--prebuilt DIR` | 不在本机编译，见下 |
| `--no-build` | 不更新程序，只重新应用配置并重启 |
| `--yes` / `--dry-run` / `--help` | 不询问 / 只打印 / 完整说明（含环境变量） |

重跑时没写的选项沿用上次的值。

### 小内存服务器与下载镜像

编译以 `nice 10` 运行，可再限制并行度；下载慢时可换镜像（Go 与 Node 的校验和写死在脚本里，镜像内容不符会被拒绝）：

```bash
sudo env LUNARIS_BUILD_PROCS=1 LUNARIS_NPM_JOBS=2 \
  GOPROXY=https://goproxy.cn,direct NPM_CONFIG_REGISTRY=https://registry.npmmirror.com \
  LUNARIS_NODE_MIRROR=https://npmmirror.com/mirrors/node \
  ./deploy/native/install.sh
```

内存不足 2 GB 时建议在别的机器上编译（需要 `server/go.mod` 里的 Go 版本与 Node 22+），把目录传过去再用 `--prebuilt`：

```bash
npm ci && npm run build:web
mkdir prebuilt && cp -r web/dist prebuilt/web
(cd server && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -buildvcs=false -ldflags "-s -w" -o ../prebuilt/lunaris-backend ./cmd/backend)
# 服务器上（仍需要仓库里的 deploy/native/）：
sudo ./deploy/native/install.sh --prebuilt /path/to/prebuilt
```

### 哪些步骤需要 root，脚本改了什么

安装和卸载都要 root（写系统目录、装软件包、建用户、管理 systemd 与 PostgreSQL），`--dry-run` 与 `--help` 不需要。编译以无特权用户 `lunaris-build` 执行，服务以 `lunaris` 运行。

| 对象 | 改动 |
|---|---|
| apt 软件包 | 缺少时安装 `curl ca-certificates tar xz-utils`；本机没有 PostgreSQL 时安装 `postgresql`（会按发行版默认创建并启动 `main` 集群） |
| 系统用户 | `lunaris`（运行服务）、`lunaris-build`（只用于编译；`--prebuilt` 时不创建） |
| `/opt/lunaris` | `bin/lunaris-backend`、`web/`、上一版 `*.prev`、`toolchain/`（私有的 Go 与 Node）、`build/`（下载缓存） |
| `/etc/lunaris` | `lunaris.env`（配置与密钥，600）、`native-install.state`（安装记录，600）、`setup-token.txt`（600） |
| `/var/lib/lunaris` | 上传文件、媒体、客户端安装包 |
| systemd | `/etc/systemd/system/lunaris-backend.service`，开机自启 |
| PostgreSQL | 新建角色 `lunaris`（随机密码）与同名数据库；用 `--own-cluster` 时另建集群 `lunaris` |

不会做的事：安装 Docker、修改防火墙或 sysctl、改动系统已有的 Go / Node、改动其他数据库或 `pg_hba.conf`、配置 HTTPS。遇到同名但不是它创建的数据库、角色、服务或程序目录时，脚本会停止而不是覆盖。

### 升级与卸载

```bash
# 先备份（见第 4 节）
git pull && sudo ./deploy/native/install.sh

sudo ./deploy/native/uninstall.sh                # 删程序和服务，保留数据库、上传文件、配置，重装即可恢复
sudo ./deploy/native/uninstall.sh --purge-data   # 连数据一起永久删除，需要输入 delete 确认
```

编译失败不影响正在运行的旧版本。上一版程序保留为 `*.prev`；但新版本启动时会自动迁移数据库，要退回旧版请先恢复升级前的备份。

### 使用已有的外部数据库

安装前写好连接串，脚本就不会安装或改动任何 PostgreSQL（需要 14 或更高版本）：

```bash
sudo install -d -m 0755 /etc/lunaris
sudo install -m 0600 /dev/null /etc/lunaris/lunaris.env
sudoedit /etc/lunaris/lunaris.env     # LUNARIS_DATABASE_URL=postgres://用户:密码@主机:5432/库名
```

没有同时提供 `LUNARIS_SECRET_KEY` / `LUNARIS_JWT_SECRET` 时，后端首次启动会生成并保存到 `/var/lib/lunaris/config.json`（请一起备份）；如果库里已有数据而缺少 `LUNARIS_SECRET_KEY`，它会拒绝启动并提示填回原值。

签名密钥 `LUNARIS_JWT_SECRET` 少于 32 个字符、是示例值或明显不随机时，后端拒绝启动。升级后遇到这种情况：只删掉 `LUNARIS_JWT_SECRET` 这一行（会自动生成新的），保留 `LUNARIS_SECRET_KEY`，再重启。所有人会自动重新取得令牌，数据不受影响。

### 从手动部署迁移

以前按附录手动部署过的，先备份，再把旧文件让开，然后运行脚本（以 root 执行）：

```bash
systemctl disable --now lunaris-backend
mv /etc/systemd/system/lunaris-backend.service /root/lunaris-backend.service.old
mv /etc/lunaris/backend.env /etc/lunaris/lunaris.env     # 沿用原来的数据库和密钥
mv /opt/lunaris/bin/lunaris-backend /root/lunaris-backend.old
mv /opt/lunaris/web /root/lunaris-web.old
./deploy/native/install.sh
```

这样沿用的数据库和已有的 `/var/lib/lunaris` 不算脚本创建的，`--purge-data` 不会删除它们。

## 2. 组成

```
浏览器 / 客户端 ──HTTPS──> nginx 或 Caddy ──> lunaris-backend 127.0.0.1:8080 ── PostgreSQL
                                               /      官网（可在后台关闭）
                                               /app/  网页
                                               /api/  接口（含 SSE 与 WebSocket）
                                               /v1/   对外的 OpenAI 兼容接口
```

网页也可以由反向代理直接提供（目录 `/opt/lunaris/web`），下面的示例就是这样写的。

## 3. 反向代理与 HTTPS（二选一）

后端自己就能提供网页、接口、SSE 与 WebSocket，反向代理只需把整个站点转给它。`/api/v1/internal/` 是媒体处理节点用的内部接口，不要对公网开放。

### Caddy（自动申请证书）

```caddy
chat.example.com {
	encode zstd gzip
	handle /api/v1/internal/* {
		respond 404
	}
	handle {
		reverse_proxy 127.0.0.1:8080 {
			flush_interval -1
		}
	}
}
```

### nginx（证书用 certbot 或 acme.sh 另行申请）

```nginx
map $http_upgrade $connection_upgrade { default upgrade; '' ''; }

server {
    listen 443 ssl;
    http2 on;                         # nginx 1.25.1 以前写成 listen 443 ssl http2;
    server_name chat.example.com;
    ssl_certificate     /etc/ssl/lunaris/fullchain.pem;
    ssl_certificate_key /etc/ssl/lunaris/privkey.pem;
    client_max_body_size 100m;

    location ^~ /api/v1/internal/ { return 404; }
    location / {
        proxy_pass http://127.0.0.1:8080;
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $remote_addr;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection $connection_upgrade;
        proxy_buffering off;          # SSE 流式输出
        proxy_read_timeout 3600s;
    }
}
```

若在 Cloudflare 等 CDN 之后，请使用“完全（严格）”TLS 模式，并注意长连接超时与上传大小限制。

## 4. 首次使用与运维

打开 `/etc/lunaris/setup-token.txt` 里的地址，按向导创建管理员、填写站点信息（见 [SETUP.md](SETUP.md)）。服务只监听本机而你又还没配好域名时，可以先用 SSH 转发：`ssh -L 8080:127.0.0.1:8080 user@server`。

* 日志：`journalctl -u lunaris-backend -f`
* 模型服务在内网（如局域网里的 Ollama / vLLM）：在 `/etc/lunaris/lunaris.env` 加一行 `LUNARIS_ALLOW_PRIVATE_NET=1` 再重启。默认拒绝内网地址，防止服务被用来探测内网。
* **备份**（`lunaris.env` 含加密渠道 Key 的主密钥，丢失后已保存的 Key 无法解密）：

  ```bash
  cd / && sudo -u postgres pg_dump -Fc lunaris > /root/lunaris-$(date +%F).dump     # 数据库不在 5432 端口时加 -p 端口
  tar -czf /root/lunaris-files-$(date +%F).tar.gz -C / etc/lunaris var/lib/lunaris
  chmod 600 /root/lunaris-*
  ```

* 恢复：停掉后端，`cd / && sudo -u postgres pg_restore -d lunaris --clean --if-exists < 备份.dump`，把配置与数据目录放回原处，再启动。
* 升级、卸载：见第 1 节。

## 5. 可选组件

* **云端沙箱**：单独的主机或虚拟机，见 [SANDBOX.md](SANDBOX.md)。agent 端口只应在内网或 VPN 上可达。
* **媒体处理节点**：见 [`infra/media-worker/`](../infra/media-worker/)。
* **客户端**：Windows 默认连 `http://127.0.0.1:8080`，在菜单里改服务器地址；Android 首次打开时填写，也可构建时用 `-PlunarisServer=` 预填。

## 附录：完全手动部署

安装脚本不支持你的系统时参考。需要 PostgreSQL 14 或更高版本、systemd。以下步骤是示例，没有逐条在全新机器上验证。

在开发机的仓库根目录编译（需要 `server/go.mod` 里的 Go 版本与 Node 22+）：

```bash
npm ci && npm run build:web
(cd server && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -buildvcs=false -ldflags "-s -w" -o bin/lunaris-backend ./cmd/backend)
scp server/bin/lunaris-backend root@chat.example.com:/tmp/
scp -r web/dist root@chat.example.com:/tmp/lunaris-web
```

服务器上以 root 执行：

```bash
sudo -u postgres createuser --pwprompt lunaris
sudo -u postgres createdb --owner=lunaris lunaris
useradd --system --home /var/lib/lunaris --shell /usr/sbin/nologin lunaris
install -d /opt/lunaris/bin /opt/lunaris/web /etc/lunaris
install -d -o lunaris -g lunaris -m 0750 /var/lib/lunaris /var/lib/lunaris/media /var/lib/lunaris/releases
install -m 0755 /tmp/lunaris-backend /opt/lunaris/bin/
cp -r /tmp/lunaris-web/. /opt/lunaris/web/
install -m 0600 /dev/null /etc/lunaris/lunaris.env
```

`/etc/lunaris/lunaris.env`（数据库迁移在后端启动时自动执行）：

```ini
LUNARIS_ADDR=127.0.0.1:8080
LUNARIS_WEB_DIR=/opt/lunaris/web
LUNARIS_DATABASE_URL=postgres://lunaris:<数据库密码>@127.0.0.1:5432/lunaris
# openssl rand -hex 32（两个值分别生成）
LUNARIS_JWT_SECRET=<随机字符串，至少 32 字符>
LUNARIS_SECRET_KEY=<64 位十六进制>
LUNARIS_PUBLIC_URL=https://chat.example.com
LUNARIS_CONFIG_FILE=/var/lib/lunaris/config.json
LUNARIS_MEDIA_DIR=/var/lib/lunaris/media
LUNARIS_RELEASE_DIR=/var/lib/lunaris/releases
```

`/etc/systemd/system/lunaris-backend.service`：

```ini
[Unit]
Description=Lunaris backend
After=network-online.target postgresql.service
Wants=network-online.target

[Service]
User=lunaris
Group=lunaris
WorkingDirectory=/var/lib/lunaris
EnvironmentFile=/etc/lunaris/lunaris.env
ExecStart=/opt/lunaris/bin/lunaris-backend
Restart=always
RestartSec=3
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true
ReadWritePaths=/var/lib/lunaris

[Install]
WantedBy=multi-user.target
```

```bash
systemctl daemon-reload && systemctl enable --now lunaris-backend
curl http://127.0.0.1:8080/api/v1/health
journalctl -u lunaris-backend | grep setupToken     # 首次设置的一次性令牌：打开 /app/#setup=<令牌>
```
