// 登录过期时没发出去的文字：回到登录页会卸载聊天界面，先存在本标签页里，同一账号重新登录后放回输入框。
export const SESSION_EXPIRED_EVENT = 'lx:session-expired';

const key = (userId: string) => `lx.draft.${userId}`;
export function stashDraft(userId: string | undefined, text: string) {
  if (!userId || !text.trim()) return;
  try { sessionStorage.setItem(key(userId), text); } catch { /* 无存储 */ }
}
export function takeDraft(userId: string | undefined): string {
  if (!userId) return '';
  try {
    const t = sessionStorage.getItem(key(userId)) ?? '';
    sessionStorage.removeItem(key(userId));
    return t;
  } catch { return ''; }
}
