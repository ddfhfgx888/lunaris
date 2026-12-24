// 生图模式下，提示词里“明确写了”的比例 / 张数就预选（只做轻量规则，不做推断；对话模式由模型调用 generate_image 时自己传参）。
// 纯函数，自检脚本：packages/ui/scripts/imgPrompt.check.ts（node --experimental-strip-types packages/ui/scripts/imgPrompt.check.ts）

type Media = { aspectRatios?: string[]; maxImages?: number };

const DIGIT: Record<string, number> = { 一: 1, 两: 2, 二: 2, 三: 3, 四: 4, 五: 5, 六: 6, 七: 7, 八: 8, 九: 9, 十: 10 };

/** 提示词里明确写出的比例：“16:9”“16比9”“竖版”“横版”“方形”；只返回该模型支持的值 */
export function aspectFromPrompt(text: string, media: Media = {}): string {
  const list = media.aspectRatios ?? [];
  if (!list.length) return '';
  const m = text.match(/(?<![\d.:：])(\d{1,2})\s*(?::|：|比|x|×|X)\s*(\d{1,2})(?![\d.:：])/);
  if (m) {
    const r = `${Number(m[1])}:${Number(m[2])}`;
    if (list.includes(r)) return r;
  }
  const pick = (...c: string[]) => c.find(x => list.includes(x)) ?? '';
  if (/正方形|方形|方图|1\s*[:：]\s*1/.test(text)) return pick('1:1');
  if (/竖版|竖屏|竖图|竖幅|手机壁纸/.test(text)) return pick('9:16', '2:3', '3:4');
  if (/横版|横屏|横图|横幅|电脑壁纸/.test(text)) return pick('16:9', '3:2', '4:3');
  return '';
}

/** 提示词里明确写出的张数：“来四张”“生成 3 张”“两张图”；超出模型上限时夹到上限，没写返回 0 */
export function countFromPrompt(text: string, media: Media = {}): number {
  const max = media.maxImages ?? 1;
  if (max < 2) return 0;
  const m = text.match(/(\d{1,2}|[一二两三四五六七八九十])\s*(?:张|幅|副)/);
  if (!m) return 0;
  const n = DIGIT[m[1]] ?? Number(m[1]);
  return n >= 1 ? Math.min(n, max) : 0;
}
