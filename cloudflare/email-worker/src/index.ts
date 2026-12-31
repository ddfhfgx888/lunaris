import PostalMime from 'postal-mime';

export interface Env {
  LUNARIS_WEBHOOK_URL: string;
  LUNARIS_WEBHOOK_SECRET: string;
  FALLBACK_EMAIL?: string;
  MAX_ATTACHMENT_BYTES?: string;
  R2_PUBLIC_BASE_URL?: string;
  WEBHOOK_TIMEOUT_MS?: string;
  ATTACHMENTS_BUCKET?: R2Bucket;
}

interface AttachmentMeta {
  filename: string;
  contentType: string;
  size: number;
  url?: string;
  storedInR2?: boolean;
  filtered?: boolean;
  reason?: string;
}

interface InboundWebhookPayload {
  eventId: string;
  messageId: string;
  inReplyTo: string;
  references: string[];
  from: string;
  fromName: string;
  to: string;
  subject: string;
  text: string;
  html: string;
  headers: Record<string, string>;
  attachments: AttachmentMeta[];
  receivedAt: string;
}

const DEFAULT_MAX_ATTACHMENT_BYTES = 5 * 1024 * 1024; // 5MB
const DEFAULT_WEBHOOK_TIMEOUT_MS = 15_000;

function toHex(buf: ArrayBuffer): string {
  return Array.from(new Uint8Array(buf))
    .map(b => b.toString(16).padStart(2, '0'))
    .join('');
}

async function computeHmacSha256(secret: string, timestamp: string, rawBody: string): Promise<string> {
  const enc = new TextEncoder();
  const key = await crypto.subtle.importKey(
    'raw',
    enc.encode(secret),
    { name: 'HMAC', hash: 'SHA-256' },
    false,
    ['sign'],
  );
  const sig = await crypto.subtle.sign('HMAC', key, enc.encode(`${timestamp}.${rawBody}`));
  return `sha256=${toHex(sig)}`;
}

function parseReferences(raw?: string): string[] {
  if (!raw) return [];
  return raw
    .split(/\s+/)
    .map(s => s.trim())
    .filter(Boolean);
}

function sanitizeFilename(name: string): string {
  return name.replace(/[^a-zA-Z0-9._-]+/g, '_').slice(0, 120) || 'attachment.bin';
}

async function processAttachments(
  attachments: Array<{ filename?: string; mimeType?: string; content: ArrayBuffer | Uint8Array | string }>,
  env: Env,
  eventId: string,
): Promise<AttachmentMeta[]> {
  const maxBytes = Number(env.MAX_ATTACHMENT_BYTES || DEFAULT_MAX_ATTACHMENT_BYTES) || DEFAULT_MAX_ATTACHMENT_BYTES;
  const r2Base = (env.R2_PUBLIC_BASE_URL || '').replace(/\/+$/, '');
  const out: AttachmentMeta[] = [];

  for (let i = 0; i < attachments.length; i++) {
    const att = attachments[i];
    const filename = att.filename || `attachment-${i + 1}.bin`;
    const contentType = att.mimeType || 'application/octet-stream';
    const bytes =
      typeof att.content === 'string'
        ? new TextEncoder().encode(att.content)
        : att.content instanceof Uint8Array
          ? att.content
          : new Uint8Array(att.content);
    const size = bytes.byteLength;

    if (size > maxBytes) {
      if (env.ATTACHMENTS_BUCKET) {
        const key = `support-inbound/${new Date().toISOString().slice(0, 10)}/${eventId}/${i + 1}-${sanitizeFilename(filename)}`;
        try {
          await env.ATTACHMENTS_BUCKET.put(key, bytes, {
            httpMetadata: { contentType },
            customMetadata: { originalFilename: filename },
          });
          out.push({
            filename,
            contentType,
            size,
            storedInR2: true,
            url: r2Base ? `${r2Base}/${key}` : `r2://${key}`,
          });
          continue;
        } catch (err) {
          console.error('[lunaris-email-worker] R2 upload failed:', err);
        }
      }
      out.push({
        filename,
        contentType,
        size,
        filtered: true,
        reason: `exceeds_${Math.round(maxBytes / (1024 * 1024))}mb_limit`,
      });
      continue;
    }

    // 小附件在绑定 R2 时也可选转存，方便客服直接点击查看；未绑定 R2 则只回传元信息
    if (env.ATTACHMENTS_BUCKET && r2Base) {
      const key = `support-inbound/${new Date().toISOString().slice(0, 10)}/${eventId}/${i + 1}-${sanitizeFilename(filename)}`;
      try {
        await env.ATTACHMENTS_BUCKET.put(key, bytes, {
          httpMetadata: { contentType },
          customMetadata: { originalFilename: filename },
        });
        out.push({
          filename,
          contentType,
          size,
          storedInR2: true,
          url: `${r2Base}/${key}`,
        });
        continue;
      } catch (err) {
        console.warn('[lunaris-email-worker] small attachment R2 upload skipped:', err);
      }
    }

    out.push({ filename, contentType, size });
  }

  return out;
}

async function postWithRetry(url: string, secret: string, rawBody: string, timeoutMs: number): Promise<Response> {
  let lastErr: unknown;
  for (let attempt = 1; attempt <= 2; attempt++) {
    const timestamp = String(Math.floor(Date.now() / 1000));
    const signature = await computeHmacSha256(secret, timestamp, rawBody);
    const controller = new AbortController();
    const timer = setTimeout(() => controller.abort(), timeoutMs);
    try {
      const res = await fetch(url, {
        method: 'POST',
        headers: {
          'Content-Type': 'application/json; charset=utf-8',
          'X-Lunaris-Timestamp': timestamp,
          'X-Lunaris-Signature': signature,
          'User-Agent': 'Lunaris-CF-Email-Worker/1.0',
        },
        body: rawBody,
        signal: controller.signal,
      });
      clearTimeout(timer);
      if (res.ok || (res.status >= 400 && res.status < 500 && res.status !== 429)) {
        return res;
      }
      lastErr = new Error(`Webhook HTTP ${res.status}: ${await res.text().catch(() => '')}`);
    } catch (err) {
      clearTimeout(timer);
      lastErr = err;
    }
    if (attempt < 2) {
      await new Promise(r => setTimeout(r, 800));
    }
  }
  throw lastErr instanceof Error ? lastErr : new Error(String(lastErr));
}

async function fallbackForward(message: ForwardableEmailMessage, env: Env, reason: string): Promise<void> {
  const target = (env.FALLBACK_EMAIL || '').trim();
  console.error(`[lunaris-email-worker] Fallback triggered (${reason}); forwarding to ${target || '(unset)'}`);
  if (target) {
    await message.forward(target);
  }
}

export default {
  async email(message: ForwardableEmailMessage, env: Env, _ctx: ExecutionContext): Promise<void> {
    const eventId = crypto.randomUUID();
    const webhookUrl = (env.LUNARIS_WEBHOOK_URL || '').trim();
    const secret = (env.LUNARIS_WEBHOOK_SECRET || '').trim();

    if (!webhookUrl || !secret) {
      await fallbackForward(message, env, 'missing LUNARIS_WEBHOOK_URL or LUNARIS_WEBHOOK_SECRET');
      return;
    }

    try {
      const rawBuf = await new Response(message.raw).arrayBuffer();
      const parser = new PostalMime();
      const parsed = await parser.parse(rawBuf);

      // 收集关键防回环与线程头
      const headers: Record<string, string> = {};
      for (const k of [
        'message-id',
        'in-reply-to',
        'references',
        'auto-submitted',
        'precedence',
        'x-auto-response-suppress',
        'x-lunaris-auto-reply',
        'return-path',
        'reply-to',
      ]) {
        const v = message.headers.get(k);
        if (v) headers[k] = v;
      }
      for (const h of parsed.headers || []) {
        const lk = h.key.toLowerCase();
        if (!headers[lk] && h.value) {
          if (
            lk === 'auto-submitted' ||
            lk === 'precedence' ||
            lk === 'x-auto-response-suppress' ||
            lk === 'x-lunaris-auto-reply' ||
            lk === 'in-reply-to' ||
            lk === 'references' ||
            lk === 'message-id'
          ) {
            headers[lk] = h.value;
          }
        }
      }

      const attachments = await processAttachments(parsed.attachments || [], env, eventId);
      const fromAddr = parsed.from?.address || message.from;
      const fromName = parsed.from?.name || '';
      const messageId = parsed.messageId || headers['message-id'] || `<cf-${eventId}@lunariscloud.com>`;
      const inReplyTo = parsed.inReplyTo || headers['in-reply-to'] || '';
      const references = parseReferences(parsed.references || headers['references']);

      const payload: InboundWebhookPayload = {
        eventId,
        messageId,
        inReplyTo,
        references,
        from: fromAddr,
        fromName,
        to: message.to,
        subject: parsed.subject || message.headers.get('subject') || '(No Subject)',
        text: (parsed.text || '').slice(0, 60_000),
        html: (parsed.html || '').slice(0, 120_000),
        headers,
        attachments,
        receivedAt: new Date().toISOString(),
      };

      const rawBody = JSON.stringify(payload);
      const timeoutMs = Number(env.WEBHOOK_TIMEOUT_MS || DEFAULT_WEBHOOK_TIMEOUT_MS) || DEFAULT_WEBHOOK_TIMEOUT_MS;
      const res = await postWithRetry(webhookUrl, secret, rawBody, timeoutMs);

      if (!res.ok) {
        const errBody = await res.text().catch(() => '');
        await fallbackForward(message, env, `webhook rejected HTTP ${res.status}: ${errBody.slice(0, 200)}`);
      }
    } catch (err) {
      await fallbackForward(message, env, err instanceof Error ? err.message : String(err));
    }
  },
};
