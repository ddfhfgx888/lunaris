type Box = { left: number; right: number; top: number; bottom: number };

/** 客服按钮距窗口底部多少像素：默认 20；会压到输入框时移到输入框上方 */
export function supportBottom(composer: Box, vw: number, vh: number): number {
  const GAP = 20, BTN_H = 40, BTN_W = 140; // 按钮连同右边距最多占的宽度
  const hitsX = composer.right > vw - BTN_W;
  const hitsY = composer.bottom > vh - GAP - BTN_H - 8 && composer.top < vh - GAP;
  if (!hitsX || !hitsY) return GAP;
  return Math.round(Math.min(vh - composer.top + 8, vh - 100));
}
