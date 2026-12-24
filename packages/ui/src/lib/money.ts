// 金额格式化：币种符号来自 GET /bootstrap 的 billing.symbol（启动后由 App 写入）。
// 后端金额是“币种单位”的数字（最多 6 位小数），这里只负责展示，不做换算。

let symbol = '¥';
let currency = 'CNY';
let enabled = true;

export function setBilling(b?: { symbol?: string; currency?: string; enabled?: boolean } | null) {
  if (b?.symbol) symbol = b.symbol;
  if (b?.currency) currency = b.currency;
  if (b?.enabled !== undefined) enabled = b.enabled;
}
/** 平台是否启用套餐与计费；关闭时界面不出现任何套餐、购买、余额与配额入口 */
export const billingOn = () => enabled;
export const currencySymbol = () => symbol;
export const currencyCode = () => currency;

/**
 * 格式化金额：符号 + 数字。
 * 大于等于 1 保留 2 位小数；很小的金额（如单次请求几厘）保留有效数字，最多 6 位，去掉多余的 0。
 */
export function money(v: number | null | undefined, opts: { sym?: string; max?: number } = {}): string {
  if (v === null || v === undefined || Number.isNaN(v)) return '—';
  const sym = opts.sym ?? symbol;
  const neg = v < 0;
  const a = Math.abs(v);
  let s: string;
  if (a === 0) s = '0.00';
  else if (a >= 1) s = a.toLocaleString('en-US', { minimumFractionDigits: 2, maximumFractionDigits: opts.max ?? 2 });
  else {
    s = a.toFixed(opts.max ?? 6).replace(/0+$/, '');
    if (s.endsWith('.')) s += '00';
    const dec = s.split('.')[1] ?? '';
    if (dec.length < 2) s = a.toFixed(2);
  }
  return `${neg ? '-' : ''}${sym}${s}`;
}

/** 单价：每百万 tokens 等，保留到 4 位小数并去掉末尾 0（至少 2 位） */
export function price(v: number | null | undefined): string {
  return money(v, { max: 4 });
}

/** 优先用金额字段，旧积分字段只作兜底（兜底时不显示币种符号以外的单位） */
export const amt = (primary: number | null | undefined, legacy?: number | null) => primary ?? legacy ?? 0;
