export interface Formatters {
  /** 计数使用千分位 */
  formatNumber: (value: number) => string;
  /** 作者：long。非 Token 计量允许小数，避免详情弹框把上游值四舍五入成整数。 */
  formatMeasurement: (value: number) => string;
  /** 紧凑计数，用于 Token 量与坐标轴 */
  formatTokens: (value: number) => string;
  /** 作者：long。成本统一显示八位小数，避免微小倍率和 Token 费用被格式化隐藏。 */
  formatCost: (usd: number) => string;
  /** 每 100 万 Token 的单价 */
  formatUnitPrice: (usdPerMillion: number) => string;
}

function createFormatters(): Formatters {
  // 作者：long。沿用默认 K/M 与美元展示，忽略已退役的持久化偏好；共享 Intl 实例避免表格逐行重复初始化。
  const compact = new Intl.NumberFormat("en-US", { notation: "compact", maximumFractionDigits: 2 });
  const plain = new Intl.NumberFormat("zh-CN");
  const measurement = new Intl.NumberFormat("zh-CN", { maximumFractionDigits: 8 });
  /** 精确整数，带语言对应的千分位 */
  const formatNumber = (value: number) => (Number.isFinite(value) ? plain.format(value) : "0");
  const formatMeasurement = (value: number) => (Number.isFinite(value) ? measurement.format(value) : "-");

  /** 紧凑计数，用于 Token 量与坐标轴 */
  const formatTokens = (value: number) => (Number.isFinite(value) && value !== 0 ? compact.format(value) : "0");

  /** 作者：long。模型价格按每百万 Token 折算后常低于美分，固定八位小数保留估算精度。 */
  const formatCost = (usd: number) => {
    if (!Number.isFinite(usd)) return "-";
    return `$${usd.toFixed(8)}`;
  };

  /** 每 100 万 Token 的单价，如 "$3" */
  const formatUnitPrice = (usdPerMillion: number) => {
    if (!Number.isFinite(usdPerMillion)) return "-";
    const value = usdPerMillion;
    if (value === 0) return `$0`;
    if (value < 1) return `$${value.toFixed(2).replace(/0$/, "")}`;
    return `$${Number.isInteger(value) ? value : value.toFixed(2)}`;
  };

  return { formatNumber, formatMeasurement, formatTokens, formatCost, formatUnitPrice };
}

export const formatters = createFormatters();
