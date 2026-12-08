import type { PricingState } from "@/hooks/use-pricing";
import { formatters } from "@/lib/format";
import { t } from "@/lib/messages";
import { groupMetricValue, type UsageDimension, type UsageMetric } from "@/lib/metrics";
import { costPerToken, groupCostDetails } from "@/lib/pricing";
import { cn, displayAuthName, formatDuration, maskApiKey } from "@/lib/utils";
import type { GroupStat } from "@/types";

const VISIBLE_ROWS = 5;

/** 排名越高颜色越深：chart-1..5 是同一色相的 5 级深度。 */
function barColor(index: number): string {
  return `var(--chart-${Math.max(1, 5 - index)})`;
}

function shortLabel(dimension: UsageDimension, stat: GroupStat): string {
  const raw = stat.name || "-";
  let text = raw;
  if (dimension === "key") text = maskApiKey(raw);
  else if (dimension === "auth") text = displayAuthName(raw);
  if (dimension === "auth" && stat.secondary) text = `${text} #${stat.secondary}`;
  return text.length > 28 ? `${text.slice(0, 27)}…` : text;
}

function fullLabel(dimension: UsageDimension, stat: GroupStat): string {
  const raw = stat.name || "-";
  return dimension === "auth" && stat.secondary ? `${raw} #${stat.secondary}` : raw;
}

interface DimensionBreakdownProps {
  stats: Partial<Record<UsageDimension, GroupStat[]>>;
  dimension: UsageDimension;
  metric: UsageMetric;
  pricing: PricingState;
  className?: string;
}

/**
 * 维度分布：横向条形列表，展示当前维度的用量排行与请求/Token/费用明细。
 * 模型维度的费用按各自单价计算；其它维度没有逐模型数据，用整体混合单价估算。
 */
export function DimensionBreakdown({ stats, dimension, metric, pricing, className }: DimensionBreakdownProps) {
  const { formatNumber, formatTokens, formatCost } = formatters;

  const costRate = costPerToken(pricing.table, stats.model ?? []);

  const rows = (stats[dimension] ?? [])
    .map((stat) => {
      // 模型维度逐模型计价；其它维度没有逐模型数据，只能按整体混合单价估算。
      const cost =
        dimension === "model"
          ? (groupCostDetails(pricing.table, stat)?.cost ?? null)
          : costRate === null
            ? null
            : stat.total_tokens * costRate;
      return { stat, cost, value: groupMetricValue(stat, metric, cost ?? 0) };
    })
    .filter((row) => (metric === "cost" ? row.cost !== null && row.value >= 0 : row.value > 0))
    .sort((a, b) => b.value - a.value)
    .slice(0, VISIBLE_ROWS)
    .map((row, index) => ({ ...row, fill: barColor(index) }));

  const formatValue = (value: number) => {
    if (metric === "tokens") return formatTokens(value);
    if (metric === "requests") return formatNumber(value);
    if (metric === "cost") return formatCost(value);
    if (metric === "latency") return formatDuration(value);
    return t("usage_chart.tps", { value: value.toFixed(1) });
  };

  if (rows.length === 0) {
    return (
      <div className={cn("flex items-center justify-center py-8 text-xs text-muted-foreground", className)}>
        {metric === "cost" && !pricing.table ? t("usage_chart.cost_unavailable") : t("usage_chart.empty")}
      </div>
    );
  }

  const max = Math.max(1, rows[0].value);

  return (
    <div className={cn("space-y-3", className)}>
      {rows.map(({ stat, cost, value, fill }) => (
        <div key={`${stat.name}-${stat.secondary ?? ""}`} className="space-y-1">
          <div className="flex items-baseline justify-between gap-3">
            <span className="min-w-0 truncate font-mono text-xs text-foreground" title={fullLabel(dimension, stat)}>
              {shortLabel(dimension, stat)}
            </span>
            <span
              className="shrink-0 font-mono text-xs font-medium tabular-nums"
              title={metric === "speed" ? t("metrics.tps_hint") : undefined}
            >
              {formatValue(value)}
            </span>
          </div>
          <div className="h-1.5 overflow-hidden rounded-full bg-muted">
            <div
              className="h-full rounded-full transition-[width]"
              style={{ width: `${Math.max(2, (value / max) * 100)}%`, background: fill }}
            />
          </div>
          <div className="flex flex-wrap items-center gap-x-3 gap-y-0.5 text-[11px] text-muted-foreground">
            <span>
              {t("usage_chart.metric_requests")} {formatNumber(stat.requests)}
            </span>
            <span>
              {t("usage_chart.metric_tokens")} {formatTokens(stat.total_tokens)}
            </span>
            <span>
              {t("usage_chart.metric_cost")} {cost === null ? "—" : formatCost(cost)}
            </span>
            {stat.failed > 0 && (
              <span className="text-destructive">{t("overview.kpi.failed_count", { count: stat.failed })}</span>
            )}
          </div>
        </div>
      ))}
    </div>
  );
}
