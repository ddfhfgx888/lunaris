<div align="center">

<img src="web/site/mark.svg" width="84" height="84" alt="Lunaris logo" />

# Lunaris

### 全功能开源 AI 工作台与独一无二的完整商业 SaaS 系统
**Web · Windows · macOS · Android · CLI — 一套代码，全栈自部署。**

*不止是一个开源聊天框，更是一套 **100% 开源免费（Apache-2.0）、支持自由商用与品牌白标自部署、无任何商业授权套路** 的完整商业 AI 平台。* 接入任意主流大模型原生协议或 OpenAI 兼容网关，直接拥有属于你自己的白标 AI 商业平台：**多租户团队与知识库、本地/云端编码 Agent、订阅计费与多渠道支付、真实套餐盈亏分析、AI + 人工客服台、次属 AI 运营、风控审核与内置官网**——全部集成在同一套私有部署架构中。

[在线实机演示](https://www.lunariscloud.com/) · [进入 Web 工作台](https://www.lunariscloud.com/app/) · [企业管理与客服入口说明](docs/ADMIN_PORTAL.md) · [下载三端客户端](https://www.lunariscloud.com/download/) · [English](README.md) · [快速部署](#快速开始) · [模型协议](docs/PROVIDERS.md) · [API 契约](api/openapi.yaml)

[![在线演示](https://img.shields.io/badge/%E5%AE%9E%E6%9C%BA%E6%BC%94%E7%A4%BA-www.lunariscloud.com-C95E38?style=flat-square)](https://www.lunariscloud.com/)
[![License](https://img.shields.io/badge/License-Apache--2.0-2563EB?style=flat-square)](LICENSE)
[![后端](https://img.shields.io/badge/%E5%90%8E%E7%AB%AF-Go%20%2B%20PostgreSQL-00ADD8?style=flat-square)](server/)
[![网页端](https://img.shields.io/badge/%E7%BD%91%E9%A1%B5%E7%AB%AF-React%20%2B%20TypeScript-61DAFB?style=flat-square)](packages/ui/)
[![桌面端](https://img.shields.io/badge/%E6%A1%8C%E9%9D%A2%E7%AB%AF-Windows%20%26%20macOS-1C1917?style=flat-square)](windows/desktop/)
[![Android](https://img.shields.io/badge/Android-Kotlin%20%2B%20Compose-3DDC84?style=flat-square)](android/)
[![CLI](https://img.shields.io/badge/CLI-Lunaris%20Code-6366F1?style=flat-square)](cli/)
[![双语](https://img.shields.io/badge/%E7%95%8C%E9%9D%A2-%E4%B8%AD%E6%96%87%20%7C%20English-8A63D2?style=flat-square)](README.md)

<br />

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="web/site/img/make-zh-dark.webp" />
  <source media="(prefers-color-scheme: light)" srcset="web/site/img/make-zh-light.webp" />
  <img src="web/site/img/make-zh-dark.webp" width="920" alt="Lunaris 工作台 — 对话与实时交互 Artifacts 预览" />
</picture>

</div>

---

## 在线实机演示

已完整部署上线，可直接体验内置官网、套餐展示、客户端下载中心（Windows `.exe`、macOS `arm64`/`x64`、Android `.apk`）以及全功能工作台：

| 入口 | 地址 | 说明 |
| --- | --- | --- |
| **官网与套餐页** | [www.lunariscloud.com](https://www.lunariscloud.com/) | 内置品牌官网、个人/团队套餐对比、帮助中心与合规协议页 |
| **Web 用户工作台** | [www.lunariscloud.com/app/](https://www.lunariscloud.com/app/) | 纯净面向用户的 AI 服务（对话、Artifacts、项目、Code、团队与设置，无任何后台入口） |
| **企业内部管理与客服入口** | `https://<你的域名>/app/admin`（或 `/admin`、`/app/support-desk`） | **独立企业内部系统**：管理员、运营专员与客服坐席统一账号登录，支持一键切换管理后台与客服工作台（详见 [管理入口文档](docs/ADMIN_PORTAL.md)） |
| **客户端下载** | [www.lunariscloud.com/download/](https://www.lunariscloud.com/download/) | Windows、macOS（Apple Silicon & Intel）、Android 原生包与 SHA-256 校验 |
| **测试账号** | `test@884864.xyz` / `Hbl888808` | 公开演示账号，数据共享，请勿存放隐私内容 |

> **双系统隔离架构与首次安装向导**：
> - **面向用户的 AI 服务（`/app/`）** 与 **面向企业内部的管理/客服系统（`/app/admin`、`/app/support-desk`）** 彻底分离：普通用户界面已移除所有管理后台与客服工作台入口；平台管理员、运营专员与客服坐席统一从企业门户登录，管理员一次登录即可在顶部栏一键切换「管理后台」与「客服工作台」。
> - **首次部署开箱即配**：初次安装完成后访问站点将直接进入**首次配置向导页**（数据库 → 初始管理员 → 站点品牌与注册策略 → 计费开关），完成后展示独立的 `/app/admin` 企业门户地址并引导配置首个模型渠道。详见 [docs/ADMIN_PORTAL.md](docs/ADMIN_PORTAL.md)。

---

## 为什么选择 Lunaris？开源界独一无二的完整商业 AI 系统

市面上的开源 AI 项目，要么只是单人使用的聊天壳子，要么只是没有终端体验的 API 中转网关——真要上线一套面向个人与企业客户的 AI 商业产品，你仍得从零拼接官网、账号、团队协作、套餐配额、支付退款、盈亏核算、客服系统、风控审核、运营机器人和桌面/手机客户端。

**Lunaris 将这一切做成了一整套原生融合的自部署商业系统**；同时只需后台一个开关即可彻底关闭计费，瞬间变身为纯净的企业内部或个人专属 AI 平台。

| 核心能力 | 常见开源聊天前端 | 常见 API 中转网关 | **Lunaris** |
| --- | :---: | :---: | :---: |
| **五端原生覆盖**（Web / Windows / macOS / Android / CLI） | 仅 Web | 无 | **全平台原生闭环** |
| **内置品牌官网、套餐橱窗与客户端下载中心** | — | — | **开箱即用（`web/site/`）** |
| **多厂商原生协议直连**（OpenAI/Responses、Gemini、Anthropic、Vertex、Azure、Bedrock） | 部分支持 | 部分支持 | **全原生适配器 + 能力表 `modelcaps.json`** |
| **零 Token 消耗混合路由（`auto`）与自动故障切换** | — | 基础轮询 | **5 槽位智能分工 + 套餐感知回退** |
| **桌面本地编码 Agent、本地 MCP 与跨设备远程控制** | — | — | **Pi 引擎 + stdio MCP + `/ws` 远程控制** |
| **独立云端 Docker 沙箱节点与出网防火墙** | — | — | **独立 `sandbox-agent` 隔离执行** |
| **多租户团队空间、席位计费、池化/分人额度与 PDF 知识库** | 简陋 / 无 | — | **完整组织与协作体系** |
| **完整商业支付体系**（Stripe 自动续费、易支付/支微、发卡网 Webhook） | — | 简单充值 | **订阅 + 积分 + 重置卡 + 退款 + 外部发货** |
| **真实套餐盈亏分析与亏损用户自动识别** | — | — | **按实收分摊对比真实上游成本** |
| **AI + 人工客服工作台、次属 AI 运营与钉钉/飞书/TG 运维机器人** | — | — | **全内置商业运营中台** |

---

## 实机界面一览

<table>
  <tr>
    <td width="50%">
      <strong>联网查证与来源引用</strong><br />
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="web/site/img/search-zh-dark.webp" />
        <source media="(prefers-color-scheme: light)" srcset="web/site/img/search-zh-light.webp" />
        <img src="web/site/img/search-zh-dark.webp" alt="联网搜索与引用来源" />
      </picture>
    </td>
    <td width="50%">
      <strong>项目空间、文件库与子线程</strong><br />
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="web/site/img/project-zh-dark.webp" />
        <source media="(prefers-color-scheme: light)" srcset="web/site/img/project-zh-light.webp" />
        <img src="web/site/img/project-zh-dark.webp" alt="项目与文件库界面" />
      </picture>
    </td>
  </tr>
  <tr>
    <td width="50%">
      <strong>团队主页、公告与共享资产</strong><br />
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="web/site/img/team-home-zh-dark.webp" />
        <source media="(prefers-color-scheme: light)" srcset="web/site/img/team-home-zh-light.webp" />
        <img src="web/site/img/team-home-zh-dark.webp" alt="团队工作区主页" />
      </picture>
    </td>
    <td width="50%">
      <strong>团队席位额度、5h/7d 滚动窗口与消费上限</strong><br />
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="web/site/img/team-usage-zh-dark.webp" />
        <source media="(prefers-color-scheme: light)" srcset="web/site/img/team-usage-zh-light.webp" />
        <img src="web/site/img/team-usage-zh-dark.webp" alt="团队额度分配与成员用量" />
      </picture>
    </td>
  </tr>
</table>

> **原生客户端与商业管理后台实机截图**：以下均截取自真实运行的 macOS 桌面端、商业管理后台与 Android 原生端，可前往 [www.lunariscloud.com/download/](https://www.lunariscloud.com/download/) 直接下载体验。

<table>
  <tr>
    <td width="50%">
      <strong>macOS 桌面端 — Code 模式与本地 Agent 已连接</strong><br />
      <img src="docs/assets/macos-desktop.png" alt="Lunaris macOS 桌面端，顶部显示 Local tools On 与 Local agent 在线" />
    </td>
    <td width="50%">
      <strong>商业管理后台 — 收入、真实上游成本与利润率监控</strong><br />
      <img src="docs/assets/admin-revenue.jpg" alt="Lunaris 管理后台收入与成本页面，展示利润、利润率、上游实际成本读取率与收款/积分明细" />
    </td>
  </tr>
</table>

<div align="center">
  <strong>Android 原生客户端（Kotlin + Jetpack Compose）— Chat/Code 切换、语音对话、MCP 连接器、技能与记忆</strong><br /><br />
  <img src="docs/assets/android-home.png" width="260" alt="Lunaris Android 主界面，支持 Chat/Code 切换与语音对话" />
  &nbsp;&nbsp;&nbsp;
  <img src="docs/assets/android-tools.png" width="260" alt="Lunaris Android 工具面板，涵盖相机、文件、权限、自动联网、深度研究、MCP 连接器、技能与记忆" />
</div>

---

## 全功能详解（基于代码实现）

### 一、独一无二的完整商业 SaaS 与运营中台
从公开官网获客、多渠道收款、真实毛利核算，到 AI 客服与自动运营，一套系统打通商业化全链路；不需要商业化时，后台一键关闭计费即可隐藏全部套餐与付费入口。

- **内置白标官网与商业门户（`web/site/`）**：
  - 根路径 `/` 为响应式双语深浅色官网，应用位于 `/app/`；动态读取后台套餐、价格、文案与客户端版本。
  - 内置帮助中心（`/help/`）、服务条款（`/terms/`）、隐私政策（`/privacy/`），支持在后台配置运营主体、适用地区、联系方式、数据留存规则、第三方处理器、ICP 备案与公安联网备案号；也可一键关闭官网直达应用。
- **精细化订阅、额度与营销体系**：
  - 个人多档套餐 + **按席位计费的团队套餐**（支持按成员独立额度或全队池化共享，叠加团队余额兜底与每人月消费上限）。
  - **5 小时 / 7 天双滚动窗口配额**、管理员定向临时加量（`0–500%` 及有效期）、按量余额扣费、按套餐控制模型与高级功能权限。
  - **兑换码、充值卡、新用户欢迎卡、额度重置卡**、首单优惠、限时特价折扣、好友邀请裂变体系。
- **多渠道支付、自动续费与外部电商/发卡对接**：
  - **Stripe 个人自动续费**：托管 Checkout、订阅门户（管理支付方式与取消）、Webhook 签名校验与幂等开通。
  - **易支付 / 彩虹易支付**：支持支付宝、微信支付一次性收款、回调二次查单核验与网关退款接口。
  - **外部发卡平台与聚合网关适配**：内置 HMAC 验签、SKU 映射与幂等发货适配器，支持对接**独角数卡、异次元发卡、通用发卡网、码支付/V免签、Lemon Squeezy、Paddle 及自定义 Webhook**。
  - 支持多币种汇率换算、下单频控与未支付订单上限、管理员退款审核台。
- **真实套餐盈亏分析与财务中台**：
  - 实收收益报表、用户收益/用量排行、上游成本覆盖率监控。
  - **订阅制盈亏分析（`profitability`）**：突破传统按次折算盲区，按订阅重叠天数分摊真实实收 + 加量包收入，精确对比上游实际 Token/媒体消耗，计算**净毛利、毛利率、消耗比，并自动揪出亏损用户**。
  - 内置官方参考价索引，支持从 **LiteLLM、models.dev、OpenRouter** 自动拉取并刷新模型预设与参考价。
- **次属 AI 运营（`管理后台 → 次属运营`）**：
  - 支持每日自动联网更新模型预设覆盖层与价格索引（不自动开通未经验证的新模型）。
  - 可选开启独立模型驱动的每日辅助运营：**支持「只预演」审计、24 小时写操作硬上限、对象脱敏隔离**，可辅助执行待审账号通过、风控用户临时限流、新用户欢迎卡发放、模型/套餐限幅调价与限时特价。
- **AI + 人工客服工作台**：
  - 内置客服入口（`/app/?support=1`）与帮助搜索；AI 优先接待，达到后台配置轮数后开放转人工，遇到高风险操作、模型异常或限额触发自动升级人工。
  - 独立人工客服工作台（`/app/support-desk`），配合细粒度的 `ops`（运营）与 `support`（客服）子角色权限分离。
- **企业级风控、登录与办公集成**：
  - **四大 OAuth / 第三方登录**：Google、GitHub、微信开放平台、QQ 互联（Web / 桌面 / Android 三端共用服务端授权码交换），配合邮箱验证码登录与找回密码。
  - **四大人机验证**：Cloudflare Turnstile、Google reCAPTCHA v2、hCaptcha、SmartCaptcha 一键切换。
  - **立体风控引擎**：支持「只记录」影子观察模式、IP/CIDR 黑白名单、单进程滑动分钟频控、跨午夜暂停时段、敏感词过滤与完整审计日志导出。
  - **邮件与 IM 运维推送**：SMTP 账户安全通知、72 小时到期续费提醒；支持 **钉钉 / 飞书 / Telegram / 通用 Webhook** 运营播报，以及**钉钉企业单聊机器人**（扫码/绑定码绑定员工后，在钉钉直接查个人额度、处理待办审批、看财报与拉起客服）。
  - **客户端发版与宿主机安全升级**：内置 Windows/macOS/Android 安装包发布与校验托管，以及独立的宿主机签名升级代理（`update-agent`，无需挂载 Docker socket）。

### 二、多协议 AI 模型网关与智能混合路由
- **全主流原生协议直连**（凭据加密存储永不回显，内置 `netguard` SSRF 防护，内网 Ollama/vLLM 可通过 `LUNARIS_ALLOW_PRIVATE_NET=1` 放行，详见 [docs/PROVIDERS.md](docs/PROVIDERS.md)）：
  - **OpenAI**：`/chat/completions` + 直连 `/responses`（含加密推理项多轮回传）
  - **Google Gemini**：原生 SSE + `thoughtSignature` 持久化落库（重启不失效）
  - **Anthropic**：原生 `/v1/messages`、新版 `adaptive` 思考档位与 **thinking 块绑定指纹防错重试**
  - **Google Vertex AI**：Express Key / 服务账号 RS256 JWT / Access Token，同时支持 Gemini 与 Vertex Claude（`rawPredict`）
  - **Azure OpenAI / Foundry**：v1 路由与旧版 `api-version` 部署名映射
  - **AWS Bedrock**：`Converse` / `ConverseStream` 二进制帧协议，支持 Bedrock API Key 与 IAM SigV4 签名
  - **OpenRouter**（Provider 路由偏好、回退列表、`reasoning_details` 与上游 `usage.cost` 直算）与 **New API / One API**（上游价格与余额同步）
- **数据驱动的模型能力表（`modelcaps.json`）**：不同厂商的思考参数（`budget` / `level` / `adaptive`）、采样限制不再写死代码，支持按渠道 JSON 覆盖；自动剥离模型不接受的参数并在测试渠道时清晰报告。
- **混合模式（`auto`）**：零额外 Token 消耗的规则路由，按每条消息自动分配到 `fast`（极速）、`standard`（标准）、`strong`（强推理）、`code`（编程）、`vision`（识图）五个槽位；自动结合用户套餐与组织权限筛选可用候选，输出前失败自动换路线，并通过 `model.routed` 透明展示实际响应模型。
- **线路分组、自动分流、路由诊断与对外开放 API**（`/v1/chat/completions`、个人 API Key 与会话级 Agent Token）。

### 三、全能多模态 AI 工作台与团队协作
- **旗舰对话体验**：SSE 流式输出、消息树分支与版本切换（`‹ 2/3 ›`）、Markdown + LaTeX + 表格、思考过程折叠与思考强度调节、联网搜索与深度研究（带来源编号卡片）、网页抓取、对话摘要、脱敏对话分享。
- **语音、生图与视频全链路**：
  - 语音听写（STT）、语音朗读（TTS）与**波形全双工语音对话模式**。
  - **图片生成与画廊**、**视频生成**（上游提交、轮询进度与产物落库）。
  - **视频理解**：支持直接上传视频或粘贴平台链接（`yt-dlp` → `ffprobe`、抽音轨、场景检测关键帧、语音转写与摘要），支持本机处理或卸载至独立 `media-worker` 节点。
- **Artifacts 创作台与项目空间**：对话旁实时预览 HTML / SVG / 代码 / 文档并支持多版本切换；项目空间聚合专属指令、项目文件库、关联 Code 会话与子线程。
- **通用迁移导入与个性化生态**：
  - **一键通用导入引擎**：支持导入 **ChatGPT、Claude Web/Desktop、Claude Code、Codex CLI、Grok、Antigravity、Markdown 与 JSON** 历史对话和项目。
  - 跨对话长期**记忆**（可搜索/编辑/删除）、个人用量**回顾统计（Reflect）**、**定时任务**（按计划自动执行并生成对话）、自定义**人格与人格市场**、**助手 / 技能 / 插件 / MCP 市场**（从 GitHub 固定 commit 拉取并执行自动化安全扫描）。
- **多租户团队空间**：独立组织上下文、Owner/Admin/Member 角色、邀请链接、团队公告、共享对话、共享项目与**团队知识库**（支持 PDF 与文档解析提取）。

### 四、五端客户端与本地/云端编码 Agent
- **Web 网页端（`web/`、`packages/ui/`）**：React + TypeScript 共用界面包，自适应桌面与手机视口，中英双语（覆盖 5,980+ 条校验文案）与深浅主题无缝切换。
- **Windows & macOS 桌面端（`windows/desktop/`）**：Electron 壳 + `@lunaris/ui` 共用界面，系统凭据库加密保存令牌（DPAPI / Keychain）；内置 **本地高级编码引擎（Pi）**（通过本机随机端口转发隔离真实令牌）、**本地 stdio MCP 连接器**、授权目录防符号链接越界、高危命令安全策略与 Diff 确认弹窗、**跨设备远程控制（`/api/v1/ws`）**（手机/网页只读访问电脑指定目录，执行时顶部橙色横幅 + 一键急停）、技能自动增量同步与自动更新。
- **Android 客户端（`android/`）**：Kotlin + Jetpack Compose 原生实现，支持流式对话、分支切换、思考强度、语音输入与朗读、相机/文件上传、WebView Artifacts、Code 模式、团队切换、商店支付、定时任务与 OTA 更新。
- **Lunaris Code CLI（`cli/`）**：命令行编码助手，与桌面端共享 Pi 引擎与安全扩展，支持只读计划模式 / `--ask` 确认模式、`--thinking`、`--skill` 与设备码授权登录。
- **可选云端沙箱节点（`server/cmd/sandbox-agent`、`infra/sandbox/`）**：独立 Linux 节点运行 Docker 隔离容器，自带出网防火墙（拦截内网、云元数据与发信端口），支持 WireGuard 组网与云端 Pi 编码引擎。

<details>
<summary><strong>查看系统架构图与代码仓库结构</strong></summary>

```mermaid
flowchart LR
  Web["Web 与内置官网"] & Desk["Windows / macOS 桌面端"] & And["Android 客户端"] & CLI["Lunaris Code CLI"] -->|HTTPS / SSE| API["Go 后端服务"]
  Desk -.->|WebSocket /ws| API
  API --> PG[("PostgreSQL")]
  API --> GW["多协议模型网关\nOpenAI · Gemini · Anthropic\nVertex · Azure · Bedrock · OpenRouter"]
  API --> PAY["商业与运营中台\nStripe · 易支付 · 发卡网\n盈亏分析 · 客服台 · 运维机器人"]
  API -.-> SBX["可选云端沙箱节点\nDocker + 出网防火墙 + Pi"]
  API -.-> MED["可选媒体处理节点\nFFmpeg · yt-dlp · 关键帧"]
```

| 路径 | 说明 |
| --- | --- |
| `server/` | Go 后端、`sandbox-agent`、`media-worker`、后台 worker 与 70 份 PostgreSQL 迁移 |
| `packages/ui/` | Web 与桌面端共用的 React + TypeScript 界面包 |
| `web/` | 网页应用入口与内置官网源码（`web/site/`） |
| `windows/desktop/` | Windows & macOS 桌面端（Electron、本地 Pi Agent、本地 MCP、远程控制、自动更新） |
| `android/` | Android 原生客户端（Kotlin + Jetpack Compose） |
| `cli/` | `Lunaris Code` 终端编码助手 |
| `api/` | OpenAPI 契约（`openapi.yaml`）、WebSocket 协议（`ws.md`）与变更记录 |
| `design-tokens/` | 全端统一的设计令牌、深浅主题与字体配置 |
| `deploy/`、`infra/` | Docker Compose 与原生 systemd 一键部署脚本、沙箱及媒体节点安装脚本 |
| `docs/` | 部署向导、手动部署、厂商协议矩阵、沙箱指南与运营功能手册 |

</details>

---

## 快速开始

### 方式一：Docker 一键部署（推荐）

在 Debian 13 服务器上拉取仓库并运行：

```bash
git clone https://github.com/ddfhfgx888/lunaris.git
cd lunaris

sudo ./deploy/docker/install.sh                    # 仅本机监听 127.0.0.1:8080
sudo ./deploy/docker/install.sh chat.example.com   # 绑定域名并自动申请 HTTPS
```

脚本会自动完成 Docker 编排、生成数据库密钥并打印带一次性令牌的**首次设置向导链接**。打开浏览器即可完成管理员创建、站点品牌、计费开关与首个模型渠道配置，无需手写繁琐配置文件。

### 方式二：无 Docker 原生部署（Debian / Ubuntu systemd）

```bash
sudo ./deploy/native/install.sh
```

更多反向代理、自定义域名、独立沙箱节点与升级指引，请参阅 [docs/SETUP.md](docs/SETUP.md)、[docs/DEPLOY.md](docs/DEPLOY.md) 与 [docs/SANDBOX.md](docs/SANDBOX.md)。

### 本地开发

环境要求：**Go**（版本见 `server/go.mod`）、**Node 22+**、**PostgreSQL 17**（或 14+），可选 [go-task](https://taskfile.dev)。

```bash
docker compose -f infra/dev/docker-compose.yml up -d   # 启动 PostgreSQL（端口 5433）
cp .env.example .env                                   # 填写本地密钥
set -a; . ./.env; set +a                               # 将环境变量导入当前 Shell
cd server && go run ./cmd/backend                      # 启动后端：http://127.0.0.1:8080
npm ci && npm run web                                  # 启动前端：http://localhost:5173
```

运行 `node scripts/fake-upstream.mjs` 可在 `http://127.0.0.1:9100/v1` 启动本地模拟上游模型（需设置 `LUNARIS_ALLOW_PRIVATE_NET=1`）。  
常用检查：`task check`、`npm run typecheck`、`npm run i18n:check`。

---

## 验证状态与安全提示

Lunaris 已在实际环境中完整部署运行（在线实机演示：[www.lunariscloud.com](https://www.lunariscloud.com/)），同时作为持续演进的开源发行版本，我们保持透明的工程说明：

- **自动化与集成验证**：覆盖 Go 后端及 PostgreSQL 全量接口测试、数据库迁移连续升级（已验证至 `00106`）、`@lunaris/ui` 单测、Electron 桌面端本地 Agent 与真实 Pi 引擎契约测试、Android 单测，以及双语文案完整性校验。
- **模型厂商与第三方接入说明**：各原生模型协议与运营/支付集成的测试范围透明记录在 [docs/PROVIDERS.md](docs/PROVIDERS.md) 与 [docs/PLATFORM-OPERATIONS.zh-CN.md](docs/PLATFORM-OPERATIONS.zh-CN.md)。对外正式运营前，请务必用你自己的上游 Key 与测试商户完成联调验证。
- **公网部署安全**：暴露到公网前请务必阅读 [SECURITY.md](SECURITY.md) —— 妥善备份主加密密钥（`data/config.json` / `LUNARIS_SECRET_KEY`）、正确配置 `LUNARIS_TRUSTED_PROXIES`，非内网模型场景保持 `LUNARIS_ALLOW_PRIVATE_NET` 关闭。

---

## 参与贡献与开源协议

欢迎提交 Issue、建议与 PR！贡献前请先阅读 [CONTRIBUTING.md](CONTRIBUTING.md)；发现安全漏洞请按 [SECURITY.md](SECURITY.md) 私下反馈。

本项目基于 **[Apache-2.0](LICENSE)** 协议 **100% 开源免费**，支持自由商用、二次开发与品牌白标自部署，无商业授权门槛、贡献代码无需签署 CLA（请按 [NOTICE](NOTICE) 保留必要的版权与归属声明）。第三方许可声明见 [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)，商标与 Logo 使用规范见 [TRADEMARKS.md](TRADEMARKS.md)。

<div align="center">
  <br />
  如果 Lunaris 帮你省下了数月的 AI 商业系统研发成本，欢迎点一颗 ⭐ Star 支持！
</div>
