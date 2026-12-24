/** 旧版本（0.2.2 及以前）默认服务器是本机测试后端 127.0.0.1:8080，首次运行时就存进了设置，之后改默认值也不会生效；
 *  打包版第一次启动时把它改成线上默认地址，只迁移一次（之后用户自己改的地址不再动）。返回是否需要保存。 */
export const OLD_DEV_SERVER = 'http://127.0.0.1:8080';

export function migrateServer(s: { serverUrl: string; serverMigrated?: boolean }, packaged: boolean, defaultUrl: string): boolean {
  if (!packaged || s.serverMigrated) return false;
  s.serverMigrated = true;
  if (s.serverUrl.trim().replace(/\/+$/, '') === OLD_DEV_SERVER) s.serverUrl = defaultUrl;
  return true;
}
