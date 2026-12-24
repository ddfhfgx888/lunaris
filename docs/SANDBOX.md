# 沙箱节点 / Sandbox node

云端沙箱（运行代码、生成文件、云端编码引擎）跑在独立的节点上：后端通过节点上的 `sandbox-agent` 管理 Docker 容器。不装节点时其它功能不受影响。
Cloud sandboxes run on separate nodes; the backend drives Docker there through `sandbox-agent`. Everything else works without one.

**请用单独的虚拟机。** agent 能访问 `docker.sock`，等同于该机器的高权限；不要与后端、数据库装在一起。

## 安装 / Install（Debian 13）

1. 管理后台 → 功能 → 代码沙箱 → 注册沙箱节点：填名称、地址（如 `http://10.77.1.10:7070`）和最大沙箱数。复制只显示一次的令牌。
2. 在节点上取得代码，执行：

```bash
sudo ./infra/sandbox/quick-install.sh <令牌> 10.77.1.10:7070
```

脚本会安装 Docker，用 Go 官方镜像编译 agent，构建沙箱镜像（首次需要一些时间），安装 systemd 服务和出网防火墙。访问 proxy.golang.org 困难时在命令前加 `GOPROXY=https://goproxy.cn,direct`（用 `sudo env GOPROXY=… ./infra/sandbox/quick-install.sh …`）。

3. 回到控制台点节点的“检测”。

排查 / Troubleshooting：

```bash
systemctl status lunaris-sandbox-agent lunaris-sandbox-fw
journalctl -u lunaris-sandbox-agent -n 50
```

## 网络 / Networking

agent 默认是明文 HTTP + 令牌，只能监听内网或 VPN 地址，不要暴露到公网。需要时可配置 mTLS（`LUNARIS_AGENT_TLS_CERT` / `_KEY` / `_CLIENT_CA`，见 `server/cmd/sandbox-agent/main.go`）。

沙箱容器可访问公网，但被防火墙禁止访问内网地址、云元数据、节点本机和发信端口（`infra/sandbox/lunaris-sandbox-fw.sh`）。可用 `infra/sandbox/fw-smoke.sh` 验证。

容器用公共 DNS：安装脚本会实测 `1.1.1.1`、`8.8.8.8`，不通时改用节点自己配置的公共解析器，路由器拦截对外 UDP 53 时改用 TCP 查询；也可以自己指定：`sudo env LUNARIS_SANDBOX_DNS=223.5.5.5 ./infra/sandbox/quick-install.sh …`（只能填公网 IP）。沙箱默认不联网，在“沙箱规格”里勾选“允许出网”打开。

### 可选：WireGuard（后端与节点不在同一内网时）

两端各安装 `wireguard`，用 `wg genkey | tee privatekey | wg pubkey > publickey` 生成密钥。示例地址：后端 `10.77.0.1`，节点 `10.77.1.10`。

节点 `/etc/wireguard/wg0.conf`：

```ini
[Interface]
Address = 10.77.1.10/32
PrivateKey = <节点私钥>

[Peer]
PublicKey = <后端公钥>
Endpoint = backend.example.com:51820
AllowedIPs = 10.77.0.1/32
PersistentKeepalive = 25
```

后端服务器 `/etc/wireguard/wg0.conf`：

```ini
[Interface]
Address = 10.77.0.1/32
ListenPort = 51820
PrivateKey = <后端私钥>

[Peer]
PublicKey = <节点公钥>
AllowedIPs = 10.77.1.10/32
```

两端执行 `systemctl enable --now wg-quick@wg0`。后端用 Docker Compose 部署时，容器经宿主机路由访问 `10.77.1.10`。

## 更新节点 / Upgrade

重新执行 `quick-install.sh`（同一个令牌和地址）。带校验与冒烟测试的更新脚本见 `infra/sandbox/update-node.sh`。

## 卸载 / Uninstall

先在控制台删除节点，再在节点上以 root 执行（默认安装位置；不会卸载 Docker）：
Delete the node in the console, then run as root on the node (Docker itself stays):

```bash
systemctl disable --now lunaris-sandbox-agent lunaris-sandbox-fw
rm -f /etc/systemd/system/lunaris-sandbox-agent.service /etc/systemd/system/lunaris-sandbox-fw.service
systemctl daemon-reload
docker ps -aq --filter label=lunaris=1 | xargs -r docker rm -f
docker volume ls -q --filter name=lx-ws- | xargs -r docker volume rm     # 永久删除用户的沙箱文件 / deletes user files
docker network rm lunaris-egress
iptables -D DOCKER-USER -s 10.99.0.0/24 -j LUNARIS-EGRESS; iptables -F LUNARIS-EGRESS; iptables -X LUNARIS-EGRESS
iptables -D INPUT -s 10.99.0.0/24 -j LUNARIS-IN; iptables -F LUNARIS-IN; iptables -X LUNARIS-IN
rm -f /opt/lunaris/bin/lunaris-sandbox-agent /opt/lunaris/bin/lunaris-sandbox-fw.sh /etc/lunaris/sandbox-agent.env
userdel lunaris-agent
docker image rm lunaris-sandbox:latest
```

## 云端编码引擎 / Cloud coding engine

需要带 Pi 的镜像，按 `infra/sandbox/pi/Dockerfile` 文件头的说明构建，再在平台设置里把沙箱镜像设为 `lunaris-sandbox:pi` 并开启云端引擎。
