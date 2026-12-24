// 人格的“最近使用”和“收藏”：只存在本机浏览器里（每个设备各自一份），读写都容错（隐私模式 / 配额满时当作没有）。
export type PersonaRef = { id: string; name: string };
const RECENT = 'lx.persona.recent';
const FAV = 'lx.persona.fav';

function read(key: string): PersonaRef[] {
  try {
    const v = JSON.parse(localStorage.getItem(key) || '[]');
    return Array.isArray(v) ? v.filter(x => x && typeof x.id === 'string' && typeof x.name === 'string').slice(0, 20) : [];
  } catch { return []; }
}
function write(key: string, list: PersonaRef[]) { try { localStorage.setItem(key, JSON.stringify(list)); } catch { /* 忽略 */ } }

export const recentPersonas = () => read(RECENT);
export const favPersonas = () => read(FAV);
export const isFavPersona = (id: string) => read(FAV).some(x => x.id === id);

export function touchRecentPersona(p: PersonaRef) {
  write(RECENT, [p, ...read(RECENT).filter(x => x.id !== p.id)].slice(0, 6));
}
/** 切换收藏，返回切换后是否已收藏 */
export function toggleFavPersona(p: PersonaRef): boolean {
  const cur = read(FAV);
  const has = cur.some(x => x.id === p.id);
  write(FAV, has ? cur.filter(x => x.id !== p.id) : [p, ...cur].slice(0, 20));
  return !has;
}
