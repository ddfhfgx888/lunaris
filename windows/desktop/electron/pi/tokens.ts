import { tr } from '../i18n.ts';
import type { EngineDeps } from './types.ts';

/**
 * 代理令牌（docs/pi-desktop-integration.md §1）：
 *  - 只放主进程内存，绝不落盘；每个会话一对（访问令牌 lxa-… + 刷新令牌 lxr-…），绑定会话；
 *  - 到期前 5 分钟（或 /v1 返回 401 时）刷新；刷新令牌每次轮换，所以同一会话的刷新必须串行；
 *  - 刷新令牌也过期（24 小时）或被撤销时重新签发；会话关闭 / 退出登录 / 应用退出时撤销。
 */
export class TokenError extends Error {
  constructor(public code: string, message: string, public status = 0, public data: Record<string, unknown> = {}) { super(message); }
}

interface Entry { id: string; chatId?: string; access: string; refresh: string; expiresAt: number; refreshExpiresAt: number }
const SKEW_MS = 5 * 60_000;

export class AgentTokens {
  private entries = new Map<string, Entry>();
  private inflight = new Map<string, Promise<Entry>>();

  constructor(private deps: Pick<EngineDeps, 'origin' | 'authed' | 'fetch' | 'deviceId' | 'clientName'>) {}

  /** 取一个现在可用的访问令牌（没有就签发，快过期就刷新）。chatId 为空时签发不绑定会话的临时令牌（用于独立子任务）。 */
  async get(key: string, chatId: string | null = key): Promise<string> {
    const e = this.entries.get(key);
    if (e && e.expiresAt - Date.now() > SKEW_MS) return e.access;
    return (await this.renew(key, chatId ?? undefined, false)).access;
  }

  /** 上游返回 401：强制刷新（令牌被撤销 / 时钟偏差）。 */
  async refresh(key: string): Promise<string> {
    const cur = this.entries.get(key);
    return (await this.renew(key, cur?.chatId, true)).access;
  }

  has(chatId: string): boolean { return this.entries.has(chatId); }
  get size(): number { return this.entries.size; }

  private renew(key: string, chatId: string | undefined, force: boolean): Promise<Entry> {
    let p = this.inflight.get(key);
    if (!p) {
      p = this.doRenew(key, chatId, force).finally(() => this.inflight.delete(key));
      this.inflight.set(key, p);
    }
    return p;
  }

  private async doRenew(key: string, chatId: string | undefined, force: boolean): Promise<Entry> {
    const cur = this.entries.get(key);
    if (cur && !force && cur.expiresAt - Date.now() > SKEW_MS) return cur; // 等待期间别人已经刷新过了
    if (cur && cur.refreshExpiresAt > Date.now()) {
      const r = await this.deps.fetch(this.deps.origin() + '/api/v1/agent/tokens/refresh', {
        method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ refreshToken: cur.refresh }),
      }).catch(() => null);
      if (r?.ok) return this.store(key, cur.chatId, await r.json());
      await r?.body?.cancel().catch(() => {});
      if (r && r.status >= 500) throw new TokenError('network', tr('刷新代理令牌失败（服务器暂时不可用）'), r.status);
      // 刷新令牌被拒（过期 / 已撤销 / 被轮换过）：重新签发
    }
    return this.issue(key, chatId);
  }

  private async issue(key: string, chatId: string | undefined): Promise<Entry> {
    const body: Record<string, unknown> = { clientName: this.deps.clientName };
    if (chatId) body.chatId = chatId;
    const dev = this.deps.deviceId(); if (dev) body.deviceId = dev;
    const r = await this.deps.authed('POST', '/agent/tokens', body);
    if (r.status === 201 || r.status === 200) return this.store(key, chatId, r.json);
    const j = (r.json ?? {}) as Record<string, any>;
    throw new TokenError(String(j.code ?? 'token.issue_failed'), String(j.message ?? tr('无法获取高级编码令牌（HTTP {0}）', r.status)), r.status, j);
  }

  private store(key: string, chatId: string | undefined, j: any): Entry {
    const now = Date.now();
    const e: Entry = {
      id: String(j.id ?? ''), chatId, access: String(j.token), refresh: String(j.refreshToken),
      expiresAt: j.expiresAt ? Date.parse(j.expiresAt) : now + (Number(j.expiresIn) || 7200) * 1000,
      refreshExpiresAt: j.refreshExpiresAt ? Date.parse(j.refreshExpiresAt) : now + 24 * 3600_000,
    };
    if (!e.access || e.access === 'undefined') throw new TokenError('token.invalid', tr('服务器返回的代理令牌无效'));
    this.entries.set(key, e);
    return e;
  }

  /** 撤销该会话或子任务的全部令牌（会话关闭 / 退出登录 / 应用退出）；尽力而为，失败不影响清理。 */
  async revoke(key: string): Promise<void> {
    const e = this.entries.get(key);
    if (!e) return;
    this.entries.delete(key);
    if (e.chatId) {
      await this.deps.authed('DELETE', `/agent/tokens?chatId=${encodeURIComponent(e.chatId)}`).catch(() => {});
    } else if (e.id) {
      await this.deps.authed('DELETE', `/agent/tokens/${encodeURIComponent(e.id)}`).catch(() => {});
    }
  }

  async revokeAll(): Promise<void> {
    await Promise.all([...this.entries.keys()].map(id => this.revoke(id)));
  }

  /** 仅丢掉本地内存里的令牌（不通知服务器），用于登出后无法再认证的情况。 */
  forgetAll() { this.entries.clear(); }
}
