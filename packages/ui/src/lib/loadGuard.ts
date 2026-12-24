// 只有纯逻辑（测试见 packages/ui/test/loadGuard.test.ts）。

/**
 * 平台设置页先读一份完整设置，再按“项”整体覆盖保存。读取失败时表单里是默认值，这时保存会把真实设置冲掉。
 * 所以：最近一次读取失败、或第一次读取还没完成时，不允许保存。
 */
export function createLoadGuard() {
  let clock = 0;
  let failedAt = 0;
  let loaded = false;
  let inflight = 0;
  return {
    async track<T>(run: () => Promise<T>): Promise<T> {
      const start = ++clock;
      inflight++;
      try {
        const r = await run();
        loaded = true;
        // 只有失败之后才发出的读取成功了，才说明页面重新加载过；同时发出的另一个请求成功不算
        if (start > failedAt) failedAt = 0;
        return r;
      } catch (e) {
        failedAt = ++clock;
        throw e;
      } finally { inflight--; }
    },
    blocked: () => failedAt > 0 || (inflight > 0 && !loaded),
  };
}

type Pair = { accessToken: string; refreshToken: string };
/**
 * 多个标签页共用一份令牌，刷新令牌每次使用都会换新。刷新前先看存储里是不是已被别的标签页换过。
 * 'adopt' = 直接用存储里的；'reload' = 别的标签页切换了组织，用新令牌并重新加载页面；'refresh' = 自己去刷新。
 */
export function sharedTokens(mine: Pair, stored: Pair | null, claim: (accessToken: string) => { uid?: string; org?: string }): 'adopt' | 'reload' | 'refresh' {
  if (!stored?.refreshToken || !stored.accessToken || stored.refreshToken === mine.refreshToken) return 'refresh';
  const a = claim(mine.accessToken), b = claim(stored.accessToken);
  if (!a.uid || a.uid !== b.uid) return 'refresh';
  return a.org === b.org ? 'adopt' : 'reload';
}
