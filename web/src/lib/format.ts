export interface Formatters {
  /** 计数使用千分位 */
  formatNumber: (value: number) => string;
  /** 紧凑计数，用于 Token 量与坐标轴 */
  formatTokens: (value: number) => string;
  /** 金额，保留亚分级估算的精度 */
  formatCost: (usd: number) => string;
  /** 每 100 万 Token 的单价 */
  formatUnitPrice: (usdPerMillion: number) => string;
}

function createFormatters(): Formatters {
  // 作者：long。沿用默认 K/M 与美元展示，忽略已退役的持久化偏好；共享 Intl 实例避免表格逐行重复初始化。
  const compact = new Intl.NumberFormat("en-US", { notation: "compact", maximumFractionDigits: 2 });
  const plain = new Intl.NumberFormat("zh-CN");
  const whole = new Intl.NumberFormat("zh-CN", { maximumFractionDigits: 0 });
  /** 精确整数，带语言对应的千分位 */
  const formatNumber = (value: number) => (Number.isFinite(value) ? plain.format(value) : "0");

  /** 紧凑计数，用于 Token 量与坐标轴 */
  const formatTokens = (value: number) => (Number.isFinite(value) && value !== 0 ? compact.format(value) : "0");

  /**
   * 金额。刻意不用 Intl 的 style:"currency" —— 它强制两位小数，
   * 会把亚分级估算（$0.0034）抹成 0。
   */
  const formatCost = (usd: number) => {
    if (!Number.isFinite(usd)) return "-";
    const value = usd;
    if (value === 0) return `$0`;
    const abs = Math.abs(value);
    if (abs < 0.01) return `$${value.toFixed(4)}`;
    if (abs < 1) return `$${value.toFixed(3)}`;
    if (abs < 1000) return `$${value.toFixed(2)}`;
    return `$${whole.format(value)}`;
  };

  /** 每 100 万 Token 的单价，如 "$3" */
  const formatUnitPrice = (usdPerMillion: number) => {
    if (!Number.isFinite(usdPerMillion)) return "-";
    const value = usdPerMillion;
    if (value === 0) return `$0`;
    if (value < 1) return `$${value.toFixed(2).replace(/0$/, "")}`;
    return `$${Number.isInteger(value) ? value : value.toFixed(2)}`;
  };

  return { formatNumber, formatTokens, formatCost, formatUnitPrice };
}

export const formatters = createFormatters();
