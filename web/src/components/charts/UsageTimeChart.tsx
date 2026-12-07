import { useMemo } from "react";
import { Bar, CartesianGrid, ComposedChart, Line, XAxis, YAxis } from "recharts";
import { type ChartConfig, ChartContainer, ChartTooltip, ChartTooltipContent } from "@/components/ui/chart";
import { formatters } from "@/lib/format";
import { t } from "@/lib/messages";
import { cn, formatBucket } from "@/lib/utils";
import type { DashboardData } from "@/types";

interface UsageTimeChartProps {
  summary: DashboardData | null;
  className?: string;
}

// 作者：long。Token 和请求量级不同，分别绑定左右轴并同时显示，避免请求曲线被Token 刻度压扁。
export function UsageTimeChart({ summary, className }: UsageTimeChartProps) {
  const { formatNumber, formatTokens } = formatters;
  const hourly = summary?.bucket === "hour";
  const data = summary?.trend ?? [];
  const tokenLabel = t("overview.trend.tokens_axis");
  const requestLabel = t("overview.trend.requests_axis");
  const config = useMemo(
    () =>
      ({
        tokens: { label: tokenLabel, color: "var(--chart-1)" },
        requests: { label: requestLabel, color: "var(--chart-2)" },
      }) satisfies ChartConfig,
    [tokenLabel, requestLabel],
  );

  if (data.length === 0) {
    return (
      <div className={cn("flex h-88 w-full items-center justify-center text-xs text-muted-foreground", className)}>
        {t("overview.trend.empty")}
      </div>
    );
  }

  return (
    <div className={cn("flex h-88 w-full flex-col gap-1", className)}>
      <div className="flex justify-between px-2 text-xs text-muted-foreground">
        <span>{tokenLabel}</span>
        <span>{requestLabel}</span>
      </div>
      <ChartContainer config={config} className="min-h-0 w-full flex-1">
        <ComposedChart data={data} margin={{ left: 0, right: 0, top: 8, bottom: 0 }} accessibilityLayer>
          <CartesianGrid vertical={false} strokeDasharray="3 3" />
          <XAxis
            dataKey="bucket"
            tickLine={false}
            axisLine={false}
            tickMargin={8}
            minTickGap={24}
            tickFormatter={(value: string) => formatBucket(value, hourly)}
          />
          <YAxis
            yAxisId="tokens"
            domain={[0, "auto"]}
            tickLine={false}
            axisLine={false}
            tickMargin={6}
            width={48}
            tickFormatter={formatTokens}
          />
          <YAxis
            yAxisId="requests"
            orientation="right"
            domain={[0, "auto"]}
            allowDecimals={false}
            tickLine={false}
            axisLine={false}
            tickMargin={6}
            width={42}
            tickFormatter={formatNumber}
          />
          <ChartTooltip
            shared
            content={
              <ChartTooltipContent
                labelFormatter={(_, payload) => formatBucket(String(payload?.[0]?.payload?.bucket ?? ""), hourly)}
                formatter={(value, name) => (
                  <div className="flex w-full items-center justify-between gap-3">
                    <span className="text-muted-foreground">{name === "tokens" ? tokenLabel : requestLabel}</span>
                    <span className="font-mono font-medium tabular-nums">
                      {name === "tokens" ? formatTokens(Number(value)) : formatNumber(Number(value))}
                    </span>
                  </div>
                )}
              />
            }
          />
          <Bar
            dataKey="tokens"
            yAxisId="tokens"
            fill="var(--color-tokens)"
            radius={[3, 3, 0, 0]}
            maxBarSize={32}
            isAnimationActive={false}
          />
          <Line
            dataKey="requests"
            yAxisId="requests"
            type="linear"
            stroke="var(--color-requests)"
            strokeWidth={2}
            dot={{ r: 2, fill: "var(--color-requests)" }}
            activeDot={{ r: 4 }}
            isAnimationActive={false}
          />
        </ComposedChart>
      </ChartContainer>
      {/* 作者：long。图例同时标明形状和坐标轴，不只依赖颜色辨认两类单位。 */}
      <div className="flex h-6 shrink-0 items-center justify-center gap-4 text-xs text-muted-foreground">
        <span className="inline-flex items-center gap-1.5">
          <span className="h-3 w-2 rounded-xs bg-chart-1" />
          {t("overview.trend.tokens_legend")}
        </span>
        <span className="inline-flex items-center gap-1.5">
          <span className="relative w-4 border-t-2 border-chart-2">
            <span className="absolute -top-1 left-1.5 size-1.5 rounded-full bg-chart-2" />
          </span>
          {t("overview.trend.requests_legend")}
        </span>
      </div>
    </div>
  );
}
