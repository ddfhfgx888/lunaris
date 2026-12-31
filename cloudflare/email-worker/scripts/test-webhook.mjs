#!/usr/bin/env node
/**
 * Lunaris 邮件入站 Webhook 签名构造与联调脚本。
 *
 * 用法示例：
 *   LUNARIS_WEBHOOK_URL="https://www.lunariscloud.com/api/webhooks/email-inbound" \
 *   LUNARIS_WEBHOOK_SECRET="your-secret" \
 *   node scripts/test-webhook.mjs --scenario=ai
 *
 * 场景（--scenario）：
 *   ai        普通咨询邮件（进入 ai_handling 并由 AI 自动回复）
 *   refund    高置信度退款/人工诉求（自动切换 pending_human + billing 队列 + 发确认邮件）
 *   followup  携带 In-Reply-To / References 模拟同线程回复（需配合 --reply-to="<msg-id>"）
 *   loop      模拟 noreply@ / Auto-Submitted 防回环检测（应返回 ignored:true）
 *   curl      仅打印带正确 HMAC-SHA256 签名的 curl 命令，不发起网络请求
 */
import crypto from 'node:crypto';

const args = Object.fromEntries(
  process.argv.slice(2).map(a => {
    const [k, ...rest] = a.replace(/^--/, '').split('=');
    return [k, rest.join('=') || 'true'];
  }),
);

const url = process.env.LUNARIS_WEBHOOK_URL || 'https://www.lunariscloud.com/api/webhooks/email-inbound';
const secret = process.env.LUNARIS_WEBHOOK_SECRET || 'replace-with-your-hmac-secret';
const scenario = args.scenario || 'ai';
const nowSec = String(Math.floor(Date.now() / 1000));
const eventId = crypto.randomUUID();

const payloads = {
  ai: {
    eventId,
    messageId: `<test-ai-${nowSec}@example.com>`,
    inReplyTo: '',
    references: [],
    from: 'customer@example.com',
    fromName: 'Test Customer',
    to: 'support@lunariscloud.com',
    subject: '请问 Lunaris 支持哪些模型？',
    text: '你好，我想了解一下目前 Lunaris 支持哪些主力模型，以及如何开启额外用量？',
    html: '',
    headers: {},
    attachments: [],
    receivedAt: new Date().toISOString(),
  },
  refund: {
    eventId,
    messageId: `<test-refund-${nowSec}@example.com>`,
    inReplyTo: '',
    references: [],
    from: 'customer@example.com',
    fromName: 'Test Customer',
    to: 'support@lunariscloud.com',
    subject: '订单重复扣款申请退款',
    text: '你好，我刚才付款被重复扣了两次款，请转人工客服帮我核实并退款！',
    html: '',
    headers: {},
    attachments: [
      { filename: 'screen-recording.mp4', contentType: 'video/mp4', size: 8_400_000, filtered: true, reason: 'exceeds_5mb_limit' },
    ],
    receivedAt: new Date().toISOString(),
  },
  followup: {
    eventId,
    messageId: `<test-followup-${nowSec}@example.com>`,
    inReplyTo: args['reply-to'] || '<replace-with-previous-message-id@lunariscloud.com>',
    references: [args['reply-to'] || '<replace-with-previous-message-id@lunariscloud.com>'],
    from: 'customer@example.com',
    fromName: 'Test Customer',
    to: 'support@lunariscloud.com',
    subject: 'Re: 订单重复扣款申请退款',
    text: '补充一下我的订单号是 ORD-20261231-001，麻烦尽快处理。',
    html: '',
    headers: {},
    attachments: [],
    receivedAt: new Date().toISOString(),
  },
  loop: {
    eventId,
    messageId: `<test-loop-${nowSec}@example.com>`,
    inReplyTo: '',
    references: [],
    from: 'noreply@external-service.com',
    fromName: 'No Reply',
    to: 'support@lunariscloud.com',
    subject: 'Automatic reply: Out of Office',
    text: 'I am currently out of office.',
    html: '',
    headers: { 'auto-submitted': 'auto-replied' },
    attachments: [],
    receivedAt: new Date().toISOString(),
  },
};

const payload = payloads[scenario] || payloads.ai;
const rawBody = JSON.stringify(payload);
const sig = 'sha256=' + crypto.createHmac('sha256', secret).update(`${nowSec}.${rawBody}`).digest('hex');

if (scenario === 'curl' || args.dry === 'true') {
  console.log(`curl -i -X POST "${url}" \\`);
  console.log(`  -H "Content-Type: application/json" \\`);
  console.log(`  -H "X-Lunaris-Timestamp: ${nowSec}" \\`);
  console.log(`  -H "X-Lunaris-Signature: ${sig}" \\`);
  console.log(`  --data '${rawBody.replace(/'/g, "'\\''")}'`);
  process.exit(0);
}

console.log(`[test-webhook] POST ${url} (scenario=${scenario})`);
const res = await fetch(url, {
  method: 'POST',
  headers: {
    'Content-Type': 'application/json',
    'X-Lunaris-Timestamp': nowSec,
    'X-Lunaris-Signature': sig,
  },
  body: rawBody,
});
const text = await res.text();
console.log(`HTTP ${res.status}`);
console.log(text);
process.exit(res.ok ? 0 : 1);
