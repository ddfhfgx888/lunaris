# 部署与首次设置 / Deploy and first-run setup

不再需要先手写一堆配置：启动服务，打开网页，按向导填完即可。
Start the server, open the web page and follow the wizard.

## Docker Compose（推荐 / recommended）

在 Debian 13 上，于代码仓库目录执行 / On Debian 13, inside the repository:

```bash
sudo ./deploy/docker/install.sh                    # 仅本机 127.0.0.1:8080 / local only
sudo ./deploy/docker/install.sh chat.example.com   # 域名 + 自动 HTTPS / domain with automatic HTTPS
```

脚本会安装 Docker、生成数据库密码、启动服务，并打印带一次性令牌的设置地址。
The script installs Docker, generates the database password, starts the stack and prints a setup link with a one-time token.
首次运行要下载基础镜像并编译，视网速需要几分钟到几十分钟。The first run downloads base images and compiles; allow several minutes or more.

> **脚本对系统的影响 / What it changes on the host**：从 Debian 软件源安装 `docker.io docker-cli docker-compose docker-buildx curl ca-certificates`（已有 Docker Compose 时跳过），并设为开机自启。Docker 自己会开启 IP 转发（`net.ipv4.ip_forward=1`）、把 iptables 的 `FORWARD` 默认策略设为 `DROP` 并加入自己的规则。这台机器如果同时做路由器、VPN 网关或虚拟机桥接，请先确认不受影响，或换一台机器。
> Docker enables IP forwarding, sets the iptables `FORWARD` policy to `DROP` and adds its own rules. Do not run it on a machine that also routes traffic for others without checking first.

### 从别的电脑访问 / Access from another computer

默认只监听服务器本机。三选一 / By default only the server itself can connect. Choose one:

1. 域名 + HTTPS：上面的第二条命令。Domain with HTTPS: the second command above.
2. SSH 转发 / SSH tunnel：`ssh -L 8080:127.0.0.1:8080 user@server`，然后打开脚本打印的 `http://127.0.0.1:8080/app/#setup=…`。
3. 仅内网 / trusted LAN only（明文 HTTP / plain HTTP）：在 `deploy/docker/.env` 写 `LUNARIS_BIND=0.0.0.0`，再运行一次脚本，把地址里的 `127.0.0.1` 换成服务器 IP。

其他选项（端口、镜像源、访问内网里的模型服务等）见 `deploy/docker/.env.example`；改完 `.env` 后重新运行脚本即可生效。
Other options are listed in `deploy/docker/.env.example`; run the script again after changing `.env`.

已经装好 Docker 的系统也可以手动执行 / With Docker already installed:

```bash
cd deploy/docker
cp .env.example .env      # 填 POSTGRES_PASSWORD / set POSTGRES_PASSWORD
docker compose up -d --build
docker compose logs backend | grep setupToken
```

然后打开 `http://127.0.0.1:8080/app/`，把日志里的令牌填进向导。Then open that address and paste the token from the log.

## 不用 Docker / Without Docker

Debian 12/13、Ubuntu 22.04/24.04 用安装脚本（systemd + PostgreSQL，自带所需的编译工具），说明见 [DEPLOY.md](DEPLOY.md)。On Debian or Ubuntu use the installer:

```bash
sudo ./deploy/native/install.sh
```

只想在本机试跑 / Just trying it locally：需要 Go（版本见 `server/go.mod`）、Node 22 或更高版本、PostgreSQL 14 或更高版本。

```bash
npm ci && npm run build:web
cd server && go build -o lunaris-backend ./cmd/backend
LUNARIS_WEB_DIR=../web/dist ./lunaris-backend
```

没有设置 `LUNARIS_DATABASE_URL` 时服务进入初始化模式，数据库连接串在向导里填写。

## 向导步骤 / Wizard steps

| 步骤 | 内容 | 能否跳过 |
|---|---|---|
| 数据库 Database | 连接串，可先测试；随后自动建表。已设置 `LUNARIS_DATABASE_URL`（Compose 即是）时不出现 | — |
| 管理员 Admin | 邮箱与密码 | 否 |
| 站点 Site | 名称、访问地址、Logo、图标、主色、注册方式（默认关闭注册） | 全部可留默认 |
| 计费 Billing | 是否启用套餐；币种、新用户默认套餐 | 可跳过：不限额、不扣费 |
| 渠道 Channel | 第一个模型渠道：选接口类型，填地址与 Key（见 [PROVIDERS.md](PROVIDERS.md)） | 可稍后添加 |

完成后进入“渠道与模型”页：用“拉取模型”导入模型，再点“测试渠道”。之后在“管理后台”里修改这些设置。
After the wizard you land on the models page: import models, then test the channel.

## 官网 / Public website

站点根地址是官网，应用在 `/app/`。套餐页读取后台设置：在“管理后台 → 套餐与订单 → 套餐 → 官网展示”里调整显示哪些套餐、顺序、价格和中英文文案，刷新官网即可看到。名称、Logo、主色、联系方式和备案号来自品牌设置。不需要官网时，在同一处关闭“开启官网”，根地址会直接进入应用。
The site root is a public website and the app lives at `/app/`. Plans, order, prices and texts come from the admin panel (Plans & orders → Plans → website section); name, logo, colour and links come from the brand settings. Turn the website off in the same place to send visitors straight to the app.

页面源码在 `web/site/`，`npm run build:web` 会一起构建到 `web/dist/site`。
Page sources are in `web/site/` and are built into `web/dist/site` by `npm run build:web`.

跳过计费时，用户看不到任何套餐、升级、购买或配额提示。With billing skipped, users see no plan, upgrade, purchase or quota prompts.

## 团队套餐 / Team plans

启用计费时，会预置一个按席位计费的 Team 套餐。**它没有预设价格，对外开放前请先填好每席价格**：“管理后台 → 套餐与订单 → 套餐 → Team → 每席每月价格”。
With billing on, a seat-based Team plan is created for you. **It has no price. Set the price per seat before launch**: Plans & orders → Plans → Team.

- 没填价格时：官网显示“联系我们”，不能在线购买；仍可以用团队套餐码，或由管理员在“用户与团队 → 团队”里直接开通。Without a price the website shows “Contact us” and online checkout is refused; you can still use team codes or grant the plan yourself under Users & teams → Teams.
- 席位价按人民币结算，在线购买还需要先配置支付渠道。Seat prices are charged in CNY, and online checkout needs a payment channel.
- 团队没有生效的套餐时，成员可以查看已有内容，不能新建、共享、上传或邀请。Without an active plan, members can read existing content but cannot create, share, upload or invite.
- 新团队试用默认关闭，在“团队 → 默认设置”里打开。Trials are off by default; turn them on in Teams → Defaults.
- 从旧版本升级时，已有团队会得到 30 天 Team。Teams that exist when you upgrade get 30 days of Team.
- 关闭计费时，团队功能全部开放，不检查套餐与席位。With billing off, all team features are open and seats are not checked.

## 添加用户 / Adding users

默认关闭注册，用邀请链接添加 / Sign-up is closed by default; invite people instead:

1. 在侧栏左上角新建或切换到一个团队，打开团队设置 → 成员与席位 → 邀请。Create or switch to a team, open team settings → Members & seats → Invitations.
2. 创建邀请，把链接发给对方；对方打开后注册，并自动加入该团队。Send the link; the new user registers through it and joins the team.

想让任何人都能注册，在“管理后台 → 系统 → 设置”里改注册方式。To allow open sign-up, change the registration mode under System → Settings in the admin panel.

## 令牌与安全 / Token and security

- 初始化完成前，服务每次启动都会生成新的 `setupToken` 并写进日志；没有它无法完成设置。输错 10 次后锁定，重启服务解除。
- 完成后设置接口永久拒绝访问。空实例上不再是“第一个注册的人成为管理员”。
- 在公网服务器上请尽快完成设置，并使用 HTTPS。
- **备份两样东西**：PostgreSQL 数据库，以及配置文件（默认 `data/config.json`，Compose 里在 `appdata` 卷的 `/data/config.json`）。后者含加密渠道 Key 的主密钥，丢失后已保存的 Key 无法解密。

## 环境变量 / Environment variables

都是可选的，环境变量优先于配置文件。All optional; the environment overrides the config file.

| 变量 | 说明 |
|---|---|
| `LUNARIS_DATABASE_URL` | PostgreSQL 连接串；不设置则在向导里填 |
| `LUNARIS_JWT_SECRET` / `LUNARIS_SECRET_KEY` | 不设置则首次启动自动生成并保存。签名密钥少于 32 个字符、是示例值或明显不随机时拒绝启动 / generated on first start when unset; example or guessable signing secrets are refused |
| `LUNARIS_ADDR` | 监听地址，默认 `127.0.0.1:8080` |
| `LUNARIS_CONFIG_FILE` | 配置文件路径，默认 `data/config.json` |
| `LUNARIS_WEB_DIR` | 内置网页目录；不设置则由反向代理提供网页 |
| `LUNARIS_PUBLIC_URL` | 对外访问地址，优先于向导里填写的值 |
| `LUNARIS_ALLOW_PRIVATE_NET=1` | 允许渠道、MCP 等连接内网、本机或 Docker 地址（如局域网里的 Ollama）；默认拒绝，对话和 `/v1` 调用也会被拒绝，防止服务被用来探测内网 |
| `LUNARIS_TRUSTED_PROXIES` | 除本机回环外，还相信哪些反向代理给出的 `X-Forwarded-For`（IP / CIDR，逗号分隔；`subnet` = 本机网卡所在网段，Docker 镜像默认）。反代在另一台机器上时必须填它的地址，否则所有访客会被当成同一个 IP |
| `LUNARIS_DB_MAX_CONNS` | 数据库连接池上限，默认 10（1–1000）。同时在线人数多时可以调大，但所有服务加起来不要超过 PostgreSQL 的 `max_connections` / max pool size, default 10 |
| `LUNARIS_SOURCE_URL` | 本站所用版本的源代码地址，显示在“下载客户端”页，默认 `https://github.com/ddfhfgx888/lunaris`。改过代码并对外提供服务时，AGPL-3.0 第 13 条要求向用户提供你改过的源代码，请换成自己的地址 / URL of the source code this site runs, shown on the downloads page. Defaults to this project's repository; if you run a modified version, point it at your own source (AGPL-3.0 section 13) |
| `LUNARIS_SETUP=off` | 关闭向导，沿用“首个注册者为管理员”的旧行为 |
| `LUNARIS_AUTO_TITLE=off` | 未配置标题模型时不自动用对话模型生成标题 |

## 更新 / Upgrade

```bash
git pull && sudo ./deploy/docker/install.sh
```

数据库迁移在启动时自动执行。升级前先备份。
