import { useMemo, useState } from "react";
import { Tabs, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { formatters } from "@/lib/format";
import { buildActivityHeatmap, HEATMAP_WEEKS, type HeatmapMetric } from "@/lib/heatmap";
import { t } from "@/lib/messages";
import { costPerToken, type PricingTable } from "@/lib/pricing";
import { cn, formatDisplayDateKey } from "@/lib/utils";
import type { DashboardData } from "@/types";

const METRICS: HeatmapMetric[] = ["tokens", "requests", "cost"];

/** 强度分档：0 为空，其余四档递增透明度。 */
const LEVEL_CLASS = ["bg-muted/60", "bg-chart-3/25", "bg-chart-3/45", "bg-chart-3/70", "bg-chart-3"] as const;

/**
 * GitHub 风格活动热力图：按天统计，通过 tabs 切换 Token、请求、费用。
 * 费用来自模型聚合按天摊算，与其它页签的成本口径一致。
 */
export function ActivityHeatmap({
  summary,
  pricingTable,
  className,
}: {
  summary: DashboardData | null;
  pricingTable: PricingTable | null;
  className?: string;
}) {
  const { formatNumber, formatTokens, formatCost } = formatters;
  const [metric, setMetric] = useState<HeatmapMetric>("requests");

  // 作者：long。自定义价格更新不会替换价目表对象，每次渲染读取已缓存的模型计价，让费用图随编辑刷新。
  const costRate = metric === "cost" && pricingTable ? costPerToken(pricingTable, summary?.model_stats ?? []) : null;
  // 作者：long。跨午夜后即使查询复用了相同趋势数组，也要把日历窗口推进到北京时间的新一天。
  const todayKey = formatDisplayDateKey(new Date());
  const { weeks, monthLabels, max, total } = useMemo(
    () =>
      buildActivityHeatmap(
        summary?.trend ?? [],
        summary?.bucket === "hour",
        metric,
        costRate,
        new Date(`${todayKey}T12:00:00Z`),
      ),
    [metric, costRate, summary?.trend, summary?.bucket, todayKey],
  );

  const formatValue = (value: number) => {
    if (metric === "tokens") return formatTokens(value);
    if (metric === "requests") return formatNumber(value);
    return formatCost(value);
  };

  // 只标注周一/周三/周五，其余留空；用固定 key 保证行序稳定
  const weekdayLabels: { key: string; text: string }[] = [
    { key: "mon", text: t("heatmap.weekday_mon") },
    { key: "tue", text: "" },
    { key: "wed", text: t("heatmap.weekday_wed") },
    { key: "thu", text: "" },
    { key: "fri", text: t("heatmap.weekday_fri") },
    { key: "sat", text: "" },
    { key: "sun", text: "" },
  ];

  const hasData = max > 1 || total > 0;

  return (
    <div className={cn("space-y-3", className)}>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <span className="text-xs text-muted-foreground">
          {t("heatmap.summary", {
            total: formatValue(total),
            days: formatNumber(HEATMAP_WEEKS * 7),
          })}
        </span>
        <Tabs value={metric} onValueChange={(value) => value && setMetric(value as HeatmapMetric)}>
          <TabsList className="h-7">
            {METRICS.map((item) => (
              <TabsTrigger key={item} value={item} className="px-2 text-xs">
                {t(`heatmap.metric_${item}` as never)}
              </TabsTrigger>
            ))}
          </TabsList>
        </Tabs>
      </div>

      {!hasData ? (
        <div className="flex h-32 items-center justify-center text-xs text-muted-foreground">
          {metric === "cost" && !pricingTable ? t("usage_chart.cost_unavailable") : t("heatmap.empty")}
        </div>
      ) : (
        <div className="space-y-1.5 overflow-x-auto">
          <div className="flex min-w-140 gap-1.5">
            <div className="flex w-6 shrink-0 flex-col gap-1 pt-4">
              {weekdayLabels.map((label) => (
                <span key={label.key} className="h-3 text-[9px] leading-3 text-muted-foreground">
                  {label.text}
                </span>
              ))}
            </div>
            <div
              className="grid flex-1 gap-1"
              style={{ gridTemplateColumns: `repeat(${HEATMAP_WEEKS}, minmax(0, 1fr))` }}
            >
              {weeks.map((column, weekIndex) => {
                const label = monthLabels.find((item) => item.index === weekIndex);
                return (
                  <div key={column[0].key} className="flex min-w-0 flex-col gap-1">
                    <span className="h-3 text-[9px] leading-3 whitespace-nowrap text-muted-foreground">
                      {label?.text ?? ""}
                    </span>
                    {column.map((cell) => (
                      <Tooltip key={cell.key}>
                        <TooltipTrigger
                          render={
                            <span
                              className={cn(
                                "aspect-square w-full rounded-xs transition-colors hover:ring-1 hover:ring-ring",
                                LEVEL_CLASS[cell.level],
                              )}
                            />
                          }
                        />
                        <TooltipContent>
                          <span className="font-mono tabular-nums">
                            {formatDisplayDateKey(cell.date)} · {formatValue(cell.value)}
                          </span>
                        </TooltipContent>
                      </Tooltip>
                    ))}
                  </div>
                );
              })}
            </div>
          </div>
          <div className="flex items-center justify-end gap-1 text-[10px] text-muted-foreground">
            <span>{t("heatmap.less")}</span>
            {LEVEL_CLASS.map((level) => (
              <span key={level} className={cn("size-3.5 rounded-xs", level)} />
            ))}
            <span>{t("heatmap.more")}</span>
          </div>
        </div>
      )}
    </div>
  );
}
