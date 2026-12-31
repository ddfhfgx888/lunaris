# Lunaris Cloudflare Email Worker（邮件客服自动化）

本目录为独立 Cloudflare Email Routing Worker 工程，用于接收 `support@lunariscloud.com` 的入站邮件，解析 MIME 与邮件线程头，携带 HMAC-SHA256 签名推送至 Lunaris 后端 `POST /api/webhooks/email-inbound`，并在异常时自动兜底转发至备用人工邮箱。

## 架构链路

```
用户发信至 support@lunariscloud.com
  │
  ▼
Cloudflare Email Routing（MX 托管于 Cloudflare）
  │
  ▼
Cloudflare Email Worker（本工程）
  ├─ PostalMime 解析正文 / HTML / Message-ID / In-Reply-To / References / 附件
  ├─ >5MB 大附件自动转存 R2（若已绑定 ATTACHMENTS_BUCKET）或过滤标注
  ├─ 计算 X-Lunaris-Timestamp + X-Lunaris-Signature (HMAC-SHA256)
  ├─ POST https://www.lunariscloud.com/api/webhooks/email-inbound（含超时与重试）
  └─ 推送失败 / 异常 → message.forward(FALLBACK_EMAIL) 兜底转发不丢信
  │
  ▼
Lunaris 后端 (/api/webhooks/email-inbound)
  ├─ HMAC 验签 + ±5 分钟防重放 + Message-ID 幂等去重
  ├─ 防回环（自动忽略 noreply@ / mailer-daemon@ / Auto-Submitted / 自身邮箱）
  ├─ 按 In-Reply-To / References / [#单号] 串联同一工单
  ├─ human_handling / pending_human → 仅追加消息并通知人工，不触发 AI
  └─ ai_handling → 结构化意图识别（need_human / intent / confidence / summary）
       ├─ 转人工意图 → pending_human + 分配队列 + 通过 Resend 原线程发确认邮件
       └─ 可自助解决 → AI + 知识库生成回复 + 通过 Resend 原线程回信
```

## 1. 环境变量与 Secret 说明

### Cloudflare Worker（`wrangler.toml` + Secret）

| 名称 | 类型 | 说明 |
| --- | --- | --- |
| `LUNARIS_WEBHOOK_URL` | Var | Lunaris 入站接口，默认 `https://www.lunariscloud.com/api/webhooks/email-inbound` |
| `LUNARIS_WEBHOOK_SECRET` | **Secret** | 与 Lunaris 后台一致的 HMAC-SHA256 密钥（32+ 字节随机串） |
| `FALLBACK_EMAIL` | Var | 推送失败时兜底转发的目标邮箱（需先在 Cloudflare Email Routing 验证） |
| `MAX_ATTACHMENT_BYTES` | Var | 单附件体积阈值，默认 `5242880`（5MB） |
| `R2_PUBLIC_BASE_URL` | Var | 可选，R2 Bucket 公开访问域名（配合 `ATTACHMENTS_BUCKET` 绑定） |
| `WEBHOOK_TIMEOUT_MS` | Var | Webhook 超时毫秒数，默认 `15000` |

### Lunaris 后端（管理后台或环境变量二选一）

可在 **管理后台 → 客服与工单 → AI 客服与规则 → 邮件客服自动化** 中直接配置（推荐，密钥经 Vault 加密存库），也可通过服务端环境变量兜底：

- `LUNARIS_EMAIL_WEBHOOK_SECRET`：与 Worker 相同的 HMAC 密钥
- `LUNARIS_SUPPORT_FROM_EMAIL`：默认 `support@lunariscloud.com`
- `LUNARIS_RESEND_API_KEY`：可选，填写后客服回信直连 Resend REST API（留空时自动复用管理后台已配置的 Resend SMTP 发信通道）

## 2. 安装与部署步骤

```bash
cd cloudflare/email-worker
npm install

# 1) 生成强随机 HMAC 密钥（同时填入 Lunaris 管理后台 -> 客服 -> 邮件客服自动化）
openssl rand -hex 32

# 2) 将密钥写入 Cloudflare Worker Secret（切勿提交进 git）
npx wrangler secret put LUNARIS_WEBHOOK_SECRET

# 3) （可选）如需 R2 托管 >5MB 大附件
npx wrangler r2 bucket create lunaris-support-attachments
# 然后取消 wrangler.toml 中 [[r2_buckets]] 注释并配置 R2_PUBLIC_BASE_URL

# 4) 类型检查并部署
npm run typecheck
npm run deploy
```

## 3. 配置 Cloudflare Email Routing

1. 登录 Cloudflare Dashboard → 选择域名 `lunariscloud.com` → **Email** → **Email Routing**。
2. 确认 MX 与 SPF 记录已启用（同时保留 Resend 的 DKIM / SPF / DMARC 发信验证记录，确保 `support@lunariscloud.com` 出站不被拒信）。
3. 在 **Destination addresses** 中验证兜底邮箱 `FALLBACK_EMAIL`。
4. 在 **Routing rules** → **Custom addresses** 中创建规则：
   - Custom address：`support@lunariscloud.com`
   - Action：**Send to a Worker**
   - Destination：`lunaris-email-support-worker`

## 4. 联调与测试

使用内置签名联调脚本 `scripts/test-webhook.mjs`：

```bash
# 生成带有效 HMAC 签名的 curl 命令（不发请求）
LUNARIS_WEBHOOK_SECRET="你的密钥" node scripts/test-webhook.mjs --scenario=curl

# 测试普通咨询（触发 AI 结合知识库自动回复）
LUNARIS_WEBHOOK_URL="https://www.lunariscloud.com/api/webhooks/email-inbound" \
LUNARIS_WEBHOOK_SECRET="你的密钥" \
node scripts/test-webhook.mjs --scenario=ai

# 测试高置信度退款转人工（进入 pending_human + billing 队列 + 发送确认回信）
LUNARIS_WEBHOOK_URL="https://www.lunariscloud.com/api/webhooks/email-inbound" \
LUNARIS_WEBHOOK_SECRET="你的密钥" \
node scripts/test-webhook.mjs --scenario=refund

# 测试同线程续回（使用上一步返回的 outboundMessageId，应追加到同工单且 aiTriggered=false）
LUNARIS_WEBHOOK_URL="https://www.lunariscloud.com/api/webhooks/email-inbound" \
LUNARIS_WEBHOOK_SECRET="你的密钥" \
node scripts/test-webhook.mjs --scenario=followup --reply-to="<上一步返回的outboundMessageId>"

# 测试防回环过滤（应返回 ignored:true）
LUNARIS_WEBHOOK_URL="https://www.lunariscloud.com/api/webhooks/email-inbound" \
LUNARIS_WEBHOOK_SECRET="你的密钥" \
node scripts/test-webhook.mjs --scenario=loop
```
