import { useState } from 'react';

/**
 * 输入框里保留用户正在打的原文（含末尾的逗号、空格、换行），对外只给解析后的值。
 * 外面的值真的变了（载入、重置）才用它重新生成文字。
 */
export function draftText<T>(text: string, value: T, parse: (s: string) => T, format: (v: T) => string): string {
  const now = format(value);
  return format(parse(text)) === now ? text : now;
}

export function useInputDraft<T>(value: T, onValue: (v: T) => void, parse: (s: string) => T, format: (v: T) => string): [string, (raw: string) => void] {
  const [text, setText] = useState(() => format(value));
  return [draftText(text, value, parse, format), raw => { setText(raw); onValue(parse(raw)); }];
}
