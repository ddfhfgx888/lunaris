// 官网与手机端直达“团队套餐”的地址：/?view=team-plan，可以再带 &team=<团队 id>。
// 登录、注册、第三方登录回跳都会改写地址栏，所以先记在这个标签页里，登录后再处理；处理一次就清掉。
const KEY = 'lx:team-link';
const TTL = 60 * 60_000; // 一小时后不再自动打开，避免很久以后登录时突然跳转

export type TeamLink = { team?: string };

/** 进入应用时调用：地址里有直达参数就记下来 */
export function rememberTeamLink() {
  const q = new URLSearchParams(location.search);
  if (q.get('view') !== 'team-plan') return;
  const team = q.get('team') ?? '';
  try { sessionStorage.setItem(KEY, JSON.stringify({ team: /^[0-9a-f-]{36}$/i.test(team) ? team.toLowerCase() : undefined, at: Date.now() })); } catch { /* 存储不可用时只在本次打开内有效 */ }
}

/** 登录完成后取出并清掉，同时去掉地址里的参数 */
export function takeTeamLink(): TeamLink | null {
  rememberTeamLink();
  const q = new URLSearchParams(location.search);
  if (q.get('view') === 'team-plan') {
    q.delete('view'); q.delete('team');
    const s = q.toString();
    history.replaceState(null, '', location.pathname + (s ? `?${s}` : '') + location.hash);
  }
  try {
    const v = JSON.parse(sessionStorage.getItem(KEY) ?? 'null') as (TeamLink & { at: number }) | null;
    sessionStorage.removeItem(KEY);
    return v && Date.now() - v.at < TTL ? { team: v.team } : null;
  } catch { return null; }
}
