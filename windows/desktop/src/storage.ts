import type { AppSettings } from '../electron/bridge.ts';
import { L } from './lunaris.ts';

/** 界面里的占位令牌：只含用户 ID（区分本机账号用），真实令牌在主进程（格式见 electron/api.ts 的 pageTokens） */
const placeholder = (userId: string) => JSON.stringify({ accessToken: `desktop.${btoa(JSON.stringify({ uid: userId }))}.-`, refreshToken: 'desktop:' + userId });

const TOKEN_KEY = 'lunaris.tokens';

/**
 * 界面包的存储适配：
 *  - 令牌由主进程保管（系统凭据加密）。界面里只放一个占位值，让它知道“已登录”。
 *  - 其余界面偏好（主题、侧边栏、上次模型…）同步读本地缓存，写入时异步交给主进程保存。
 */
export function createStorage(boot: { settings: AppSettings; signedIn: boolean; userId: string }) {
  const prefs: Record<string, string> = { ...boot.settings.prefs };
  let tokens = boot.signedIn ? placeholder(boot.userId) : null;
  return {
    get(key: string): string | null {
      if (key === TOKEN_KEY) return tokens;
      return prefs[key] ?? null;
    },
    set(key: string, value: string) {
      if (key === TOKEN_KEY) { tokens = value; return; }
      prefs[key] = value;
      L.prefs.set(key, value);
    },
    remove(key: string) {
      if (key === TOKEN_KEY) { if (tokens) { tokens = null; void L.auth.clear(); } return; }
      delete prefs[key];
      L.prefs.remove(key);
    },
  };
}
