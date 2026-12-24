<div align="center">

# 🌙 Lunaris

**可私有部署的多用户 AI 工作台，Web / Windows / Android 三端原生。**
自带模型：OpenAI 兼容端点，或 Gemini、Anthropic、Vertex AI、Azure、Bedrock 原生协议。数据留在自己手里。

[English](README.md) · [部署与首次设置](docs/SETUP.md) · [手动部署](docs/DEPLOY.md) · [API](api/openapi.yaml) · [贡献指南](CONTRIBUTING.md) · [安全](SECURITY.md)

![License](https://img.shields.io/badge/license-AGPL--3.0-blue)
![Go](https://img.shields.io/badge/backend-Go-00ADD8)
![React](https://img.shields.io/badge/web-React%20%2B%20TypeScript-61DAFB)
![Android](https://img.shields.io/badge/android-Kotlin%20%2B%20Compose-3DDC84)
![i18n](https://img.shields.io/badge/%E7%95%8C%E9%9D%A2-%E4%B8%AD%E6%96%87%20%7C%20English-8A63D2)
![Status](https://img.shields.io/badge/status-pre--release-orange)

</div>

---

## 为什么选 Lunaris

多数 AI 前端要么只是单人聊天框，要么是需要租用的托管服务。Lunaris 是一整套**自己部署的平台**：账号与团队、管理后台、用量统计、模型路由、工具扩展和原生客户端。

- 🔌 **任意模型，不被绑定**：接入任何 OpenAI 兼容端点（OpenRouter、各厂商、自建网关），或使用 Google Gemini、Anthropic、Vertex AI、Azure OpenAI / Foundry、AWS Bedrock 的原生协议（哪些测过、哪些没有，见 [docs/PROVIDERS.md](docs/PROVIDERS.md)）。不预置任何供应商，渠道密钥加密保存。
- 🚀 **打开网页就能配置**：一个脚本拉起全套服务，首次设置向导引导创建管理员、品牌、计费和第一个模型渠道。
- 🧠 **混合模式**：选 `auto`，每个请求按任务类型分给快速、标准、强力、代码或识图模型，上游失败自动换候选。
- 🧑‍🤝‍🧑 **为团队而做**：角色、组织、团队知识库、共享助手、审计日志。
- 🧰 **扩展模型能力**：[MCP](https://modelcontextprotocol.io) 连接器、技能、插件、桌面端本地 Agent、可选云端沙箱。
- 💳 **计费可开可关**：套餐、额度、兑换码、在线支付，不需要就整体关掉。
- 🌏 **中英双语**：默认跟随系统语言，每个用户可以自己改。
- 🎨 **品牌可配置**：名称、Logo、图标、主色都是后台设置，不写死在代码里。

## 功能概览

| 方向 | 亮点 |
| --- | --- |
| 对话 | 流式输出、Markdown + LaTeX、附件、语音输入与朗读、图片生成、Artifacts、记忆、自动标题 |
| 模型 | OpenAI 兼容与原生协议渠道（Gemini、Anthropic、Vertex、Azure、Bedrock）、模型能力表、模型预设库、线路分组、混合模式、按套餐控制可用模型 |
| 项目与编码 | 项目与子线程；在自己电脑或沙箱里的编码会话 |
| 团队 | 独立的团队空间和按席位计费的套餐，角色与邀请，共享对话、项目和知识库（文档与 PDF），额度可每人一份或全队共用。上线前请先[设置席位价格](docs/SETUP.md) |
| 管理 | 用户、渠道、套餐、审计、兑换码、用量与收益报表、定时任务 |
| 客户端 | 网页、Windows 桌面端（Electron）、Android（Kotlin + Compose） |

## 架构

```mermaid
flowchart LR
  W[网页] & D[Windows 桌面端] & A[Android] -->|HTTPS / SSE| B[Go 后端]
  B --> P[(PostgreSQL)]
  B --> U[模型上游]
  B -.-> S[沙箱节点]
  B -.-> M[媒体处理节点]
  D -.->|WebSocket| B
```

## 快速开始

在 Debian 13 服务器上，进入代码仓库目录：

```bash
sudo ./deploy/docker/install.sh                    # 仅本机访问 127.0.0.1:8080
sudo ./deploy/docker/install.sh chat.example.com   # 用你的域名，自动申请 HTTPS
```

脚本会打印带一次性令牌的设置地址，打开后按向导填写即可。
已经装好 Docker，或想用 systemd：见 [docs/SETUP.md](docs/SETUP.md) 与 [docs/DEPLOY.md](docs/DEPLOY.md)。
云端沙箱节点是可选项，单独安装：[docs/SANDBOX.md](docs/SANDBOX.md)。

## 本地开发

需要 **Go**（版本见 `server/go.mod`）、**Node 22+**、**PostgreSQL 17**，可选 [go-task](https://taskfile.dev)。

```bash
docker compose -f infra/dev/docker-compose.yml up -d   # PostgreSQL，端口 5433
cp .env.example .env                                   # 填写密钥
set -a; . ./.env; set +a                               # 后端读环境变量，不会自动读这个文件
cd server && go run ./cmd/backend                      # http://127.0.0.1:8080
npm ci && npm run web                                  # 在仓库根目录执行：http://localhost:5173
```

`node scripts/fake-upstream.mjs` 可以起一个假的模型服务 `http://127.0.0.1:9100/v1`（需设置 `LUNARIS_ALLOW_PRIVATE_NET=1`）。

检查命令：`task check`、`npm run typecheck`、`npm run i18n:check`。

## 目录结构

| 路径 | 内容 |
| --- | --- |
| `server/` | Go 后端、沙箱 Agent、媒体 worker |
| `packages/ui/` | 网页与桌面端共用的 React 界面包 |
| `web/` | 网页入口；官网源码在 `web/site/` |
| `windows/desktop/` | 桌面端（Electron、本地 Agent、本地 MCP） |
| `android/` | Android 客户端 |
| `api/` | OpenAPI 契约与变更记录 |
| `design-tokens/` | 设计令牌，生成三端主题 |
| `deploy/`、`infra/` | Docker 部署、沙箱与媒体节点安装脚本 |
| `docs/` | 指南与设计说明 |

## 状态与路线图

目前是**预发布版本**。

已在一台 Debian 13（amd64）虚拟机上实测：Docker 与 systemd 两种安装、首次设置向导、对话与文件上传、邀请用户、重启后登录、升级，systemd 方式的卸载，以及沙箱节点。

### 已知限制

- **真实服务**：模型厂商、支付网关和 Google 登录只用模拟服务测过。
- **没有验证的平台**：Ubuntu、Debian 12、arm64、自动申请 HTTPS 证书，以及整机重启后的自动恢复。
- **重置密码**：已有的 API Key 和 agent 令牌仍然有效。账号被盗时请另外吊销。
- **退款**：网关退款超时后，订单会等管理员到网关核对，Lunaris 不会自动核对或重发。
- **语言**：英文界面里仍有少量中文，例如内置套餐的介绍和人格名称。

欢迎反馈。

### 路线图

- [ ] 在 Ubuntu、Debian 12 与 arm64 上验证安装脚本
- [ ] 用真实账号联调各厂商
- [ ] 截图与在线演示
- [ ] 更多界面语言
- [ ] 正式签名的客户端发行版

## 参与贡献

欢迎提 Issue 和 PR，请先阅读 [CONTRIBUTING.md](CONTRIBUTING.md)。安全问题请按 [SECURITY.md](SECURITY.md) 私下报告。

## 许可证

[GNU AGPL-3.0](LICENSE)。如果你修改了代码并对外提供服务，请把 `LUNARIS_SOURCE_URL` 设为你自己的源代码地址。第三方许可见 [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)，名称与 Logo 见 [TRADEMARKS.md](TRADEMARKS.md)。

> ⚠️ 暴露到公网之前，请先读一遍[安全清单](SECURITY.md)。
