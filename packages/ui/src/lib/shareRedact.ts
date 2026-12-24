// 分享前脱敏的逐条状态。只有纯函数，供 ChatShareModal 使用（测试见 packages/ui/test/shareRedact.test.ts）。

/** 某条消息的替换文字；clean 是脱敏返回的结果，用户之后又改过就与 text 不同 */
export interface Override { text: string; clean?: string }
export interface Shareable { id: string; text: string }
export type Overrides = Record<string, Override>;

/** raw：原文；clean：脱敏后未再改动；edited：用户手动改过 */
export function shareState(m: Shareable, o: Overrides): 'raw' | 'clean' | 'edited' {
  const v = o[m.id];
  if (!v) return 'raw';
  if (v.clean !== undefined && v.clean === v.text) return 'clean';
  return v.clean === undefined && v.text === m.text ? 'raw' : 'edited';
}

export const shareText = (m: Shareable, o: Overrides) => o[m.id]?.text ?? m.text;

/** 选中的每一条都经过脱敏且没有再改动，才能标为“已脱敏” */
export const allClean = (sel: Shareable[], o: Overrides) => sel.length > 0 && sel.every(m => shareState(m, o) === 'clean');

/** 用过脱敏之后才选中的消息：还是原文，不能直接发布 */
export const untouched = (sel: Shareable[], o: Overrides) => sel.filter(m => shareState(m, o) === 'raw');

/** 下一次脱敏要送出的消息：只送没处理过或改过的，用当前文字；都处理过则全部重做 */
export function redactInput<T extends Shareable>(sel: T[], o: Overrides): T[] {
  const todo = sel.filter(m => shareState(m, o) !== 'clean');
  return (todo.length > 0 ? todo : sel).map(m => ({ ...m, text: shareText(m, o) }));
}

/** 合入脱敏结果；等待期间用户又改过的那条不覆盖 */
export function applyRedaction(all: Shareable[], o: Overrides, sent: Shareable[], result: { id?: string; text: string }[]): Overrides {
  const next = { ...o };
  const sentText = new Map(sent.map(m => [m.id, m.text]));
  const byId = new Map(all.map(m => [m.id, m]));
  for (const r of result) {
    const m = r.id ? byId.get(r.id) : undefined;
    if (m && shareText(m, o) === sentText.get(m.id)) next[m.id] = { text: r.text, clean: r.text };
  }
  return next;
}
