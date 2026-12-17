import {
  Activity,
  AlertTriangle,
  ArrowDownToLine,
  ArrowUpFromLine,
  ChartColumn,
  CircleDollarSign,
  Clock,
  Database,
  Gauge,
  Info,
  Sigma,
  Timer,
  TrendingUp,
  Zap,
} from "lucide-react";
import type { ReactNode } from "react";
import { useState } from "react";
import { CustomPriceModal } from "@/components/CustomPriceModal";
import { DimensionBreakdown } from "@/components/charts/DimensionBreakdown";
import { UsageTimeChart } from "@/components/charts/UsageTimeChart";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Dialog, DialogContent, DialogDescription, DialogTitle } from "@/components/ui/dialog";
import { Skeleton } from "@/components/ui/skeleton";
import { Tabs, TabsList, TabsTrigger } from "@/components/ui/tabs";
import type { PricingState } from "@/hooks/use-pricing";
import { formatters } from "@/lib/format";
import { t } from "@/lib/messages";
import {
  DIMENSION_LABEL_KEY,
  latencyTone,
  speedTone,
  toneTextClass,
  USAGE_DIMENSIONS,
  USAGE_METRICS,
  type UsageDimension,
  type UsageMetric,
} from "@/lib/metrics";
import { groupCostDetails, type ModelPrice, type PriceSuggestion, suggestPrices, totalCost } from "@/lib/pricing";
import { formatBytes, formatDuration, formatPercent } from "@/lib/utils";
import type { DashboardData, GroupStat, TimeRange } from "@/types";

/** 概览拆成多个页签后，每块内容都吃同一份 summary，由 Dashboard 按页签分发。 */
interface OverviewSectionProps {
  summary: DashboardData | null;
  loading: boolean;
  pricing: PricingState;
  range: TimeRange;
  dimension: UsageDimension;
  onDimensionChange: (value: UsageDimension) => void;
  dimensionGroups: GroupStat[];
  dimensionLoading: boolean;
}

/**
 * 作者：long。指标共享外框并提供可聚焦的口径提示，避免把重叠 Token 当作互斥组成。
 */
function MetricCell({
  title,
  icon,
  value,
  sub,
  loading = false,
  hint,
  metric,
}: {
  title: string;
  icon: ReactNode;
  value: ReactNode;
  sub: ReactNode;
  loading?: boolean;
  hint?: string;
  metric?: string;
}) {
  const [hintOpen, setHintOpen] = useState(false);
  return (
    <div className="cpa-metric" data-metric={metric}>
      <div className="cpa-metric-label">
        <span className="[&_svg]:size-3.5">{icon}</span>
        <span className="truncate">{title}</span>
        {hint && (
          <>
            <button
              type="button"
              aria-label={`${title}：统计口径`}
              onClick={() => setHintOpen(true)}
              className="ml-auto inline-flex size-6 shrink-0 items-center justify-center rounded-full text-muted-foreground hover:bg-muted focus-visible:outline-2 focus-visible:outline-ring"
            >
              <Info className="size-3" />
            </button>
            <Dialog open={hintOpen} onOpenChange={setHintOpen}>
              <DialogContent>
                <DialogTitle>{title}</DialogTitle>
                <DialogDescription className="leading-relaxed">{hint}</DialogDescription>
              </DialogContent>
            </Dialog>
          </>
        )}
      </div>
      {loading ? (
        <div className="mt-2 space-y-1.5">
          <Skeleton className="h-6 w-24" />
          <Skeleton className="h-3 w-28" />
        </div>
      ) : (
        <>
          <div className="cpa-metric-value">{value}</div>
          <div className="cpa-metric-note">{sub}</div>
        </>
      )}
    </div>
  );
}

/** 作者：long。Token 原始计数集中展示，保留走势和按需维度排行。 */
export function OverviewSummary({
  summary,
  loading,
  pricing,
  range,
  dimension,
  onDimensionChange,
  dimensionGroups,
  dimensionLoading,
}: OverviewSectionProps) {
  const { formatNumber, formatTokens, formatCost } = formatters;
  const [metric, setMetric] = useState<UsageMetric>("tokens");

  const models = summary?.model_stats ?? [];
  const hourly = range === "today" || range === "yesterday";
  const costs = totalCost(pricing.table, models);
  const dropped = summary?.dropped_records ?? 0;

  return (
    <div className="space-y-6">
      {/* 作者：long。沿用 CPA 独立统计卡；Token 子项可能重叠，不强行凑成总量。 */}
      <div className="cpa-metrics">
        <MetricCell
          metric="requests"
          title={t("overview.kpi.requests")}
          icon={<Activity />}
          loading={loading}
          value={formatNumber(summary?.total_requests ?? 0)}
          sub={
            <>
              <span className="font-medium text-foreground">
                {summary?.total_requests ? formatPercent(summary.success_rate) : "—"}
              </span>
              <span>{t("overview.kpi.success_rate")}</span>
              {!!summary?.failed_requests && (
                <span className="font-medium text-destructive">
                  ({t("overview.kpi.failed_count", { count: formatNumber(summary.failed_requests) })})
                </span>
              )}
            </>
          }
        />
        <MetricCell
          metric="tokens"
          title={t("overview.kpi.tokens")}
          icon={<Zap />}
          loading={loading}
          value={formatTokens(summary?.total_tokens ?? 0)}
          sub={t("overview.kpi.reported_total")}
          hint={t("metrics.tokens_hint")}
        />
        <MetricCell
          metric="cost"
          title={t("overview.kpi.cost")}
          icon={<CircleDollarSign />}
          loading={loading || pricing.loading}
          value={costs.priced > 0 ? formatCost(costs.cost) : "—"}
          sub={
            !pricing.table && !pricing.loading
              ? t("overview.kpi.pricing_unavailable")
              : costs.total > 0
                ? t("overview.kpi.priced", { priced: costs.priced, total: costs.total })
                : t("overview.kpi.no_cost_data")
          }
          hint={t("pricing.cost_is_estimate")}
        />
        <MetricCell
          metric="latency"
          title={t("overview.kpi.latency")}
          icon={<Clock />}
          loading={loading}
          value={
            <span className={toneTextClass(latencyTone(summary?.avg_latency_ms ?? 0))}>
              {summary?.latency_samples ? formatDuration(summary.avg_latency_ms) : "—"}
            </span>
          }
          sub={
            <>
              P95 {summary?.latency_samples ? formatDuration(summary.p95_latency_ms) : "—"} ·{" "}
              {t("overview.kpi.samples", { count: formatNumber(summary?.latency_samples ?? 0) })}
            </>
          }
          hint={t("metrics.latency_hint")}
        />
        <MetricCell
          metric="ttft"
          title={t("overview.kpi.ttft")}
          icon={<Timer />}
          loading={loading}
          value={
            <span className={toneTextClass(latencyTone(summary?.avg_ttft_ms ?? 0))}>
              {summary?.ttft_samples ? formatDuration(summary.avg_ttft_ms) : "—"}
            </span>
          }
          sub={t("overview.kpi.samples", { count: formatNumber(summary?.ttft_samples ?? 0) })}
          hint={t("metrics.ttft_hint")}
        />
        <MetricCell
          metric="throughput"
          title={t("overview.kpi.throughput")}
          icon={<Gauge />}
          loading={loading}
          value={
            <span
              className={`inline-flex flex-wrap items-baseline gap-1 ${toneTextClass(speedTone(summary?.avg_output_tps ?? null))}`}
            >
              {summary?.tps_samples ? (
                <>
                  {summary.avg_output_tps.toFixed(1)}
                  <span className="text-xs">{t("overview.kpi.tps_unit")}</span>
                </>
              ) : (
                "—"
              )}
            </span>
          }
          sub={t("overview.kpi.samples", { count: formatNumber(summary?.tps_samples ?? 0) })}
          hint={t("metrics.tps_hint")}
        />
        {(
          [
            ["input", summary?.input_tokens, <ArrowDownToLine key="input" />, "input_note"],
            ["output", summary?.output_tokens, <ArrowUpFromLine key="output" />, "output_note"],
            ["reasoning", summary?.reasoning_tokens, <Sigma key="reasoning" />, "reasoning_note"],
            ["cache_read", summary?.cache_read_tokens, <Database key="read" />, "cache_read_note"],
            ["cache_write", summary?.cache_creation_tokens, <Database key="write" />, "cache_write_note"],
          ] as const
        ).map(([key, value, icon, note]) => (
          <MetricCell
            key={key}
            metric={key}
            title={t(`overview.kpi.${key}`)}
            icon={icon}
            loading={loading}
            value={formatTokens(value ?? 0)}
            sub={t(`overview.kpi.${note}`)}
            hint={t("metrics.tokens_hint")}
          />
        ))}
        <MetricCell
          metric="cache"
          title={t("overview.kpi.cache")}
          icon={<Gauge />}
          loading={loading}
          value={summary?.cache_prompt_tokens ? formatPercent(summary.cache_hit_rate) : "—"}
          sub={t("overview.kpi.cache_note")}
          hint={t("metrics.cache_hint")}
        />
        <MetricCell
          metric="request_body"
          title={t("overview.kpi.request_body")}
          icon={<ArrowUpFromLine />}
          loading={loading}
          value={summary?.request_body_samples ? formatBytes(summary.request_body_bytes) : "—"}
          sub={t("overview.kpi.transfer_samples", { count: formatNumber(summary?.request_body_samples ?? 0) })}
          hint={t("metrics.transfer_hint")}
        />
        <MetricCell
          metric="response_body"
          title={t("overview.kpi.response_body")}
          icon={<ArrowDownToLine />}
          loading={loading}
          value={summary?.response_body_samples ? formatBytes(summary.response_body_bytes) : "—"}
          sub={t("overview.kpi.transfer_samples", { count: formatNumber(summary?.response_body_samples ?? 0) })}
          hint={t("metrics.transfer_hint")}
        />
      </div>
      {!loading && <UnmatchedPricing models={models} pricing={pricing} />}

      {/* 第一排：用量走势 + 维度分布（窄屏自动上下排列） */}
      <div className="grid grid-cols-1 gap-4 lg:grid-cols-3">
        <Card className="flex min-w-0 flex-col lg:col-span-2">
          <CardHeader className="pb-2">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <CardTitle className="cpa-section-title flex items-center gap-2">
                <TrendingUp className="size-4 text-muted-foreground" />
                {hourly ? t("overview.trend.hourly") : t("overview.trend.daily")}
              </CardTitle>
            </div>
          </CardHeader>
          <CardContent className="pt-2">
            {loading ? <Skeleton className="h-88 w-full" /> : <UsageTimeChart summary={summary} range={range} />}
          </CardContent>
        </Card>

        <Card className="flex flex-col lg:col-span-1">
          <CardHeader className="gap-2 pb-2">
            <CardTitle className="cpa-section-title flex items-center gap-2">
              <ChartColumn className="size-4 text-muted-foreground" />
              {t("overview.dimension.title")}
            </CardTitle>
            <Tabs value={dimension} onValueChange={(value) => value && onDimensionChange(value as UsageDimension)}>
              <TabsList className="h-auto flex-wrap">
                {USAGE_DIMENSIONS.map((item) => (
                  <TabsTrigger key={item} value={item} className="h-8 px-2.5 text-xs">
                    {t(DIMENSION_LABEL_KEY[item] as never)}
                  </TabsTrigger>
                ))}
              </TabsList>
            </Tabs>
            <Tabs value={metric} onValueChange={(value) => value && setMetric(value as UsageMetric)}>
              <TabsList className="h-auto flex-wrap">
                {USAGE_METRICS.map((item) => (
                  <TabsTrigger key={item} value={item} className="h-8 px-2.5 text-xs">
                    {t(`usage_chart.metric_${item}` as never)}
                  </TabsTrigger>
                ))}
              </TabsList>
            </Tabs>
          </CardHeader>
          <CardContent className="pt-2">
            {loading || dimensionLoading ? (
              <div className="space-y-3">
                {["one", "two", "three", "four", "five"].map((row) => (
                  <div key={row} className="space-y-1">
                    <div className="flex items-center justify-between gap-3">
                      <Skeleton className="h-4 w-24" />
                      <Skeleton className="h-4 w-12" />
                    </div>
                    <Skeleton className="h-1.5 w-full" />
                    <Skeleton className="h-3 w-40" />
                  </div>
                ))}
              </div>
            ) : (
              <DimensionBreakdown
                stats={{
                  model: summary?.model_stats ?? [],
                  ...(dimension === "model" ? {} : { [dimension]: dimensionGroups }),
                }}
                dimension={dimension}
                metric={metric}
                pricing={pricing}
              />
            )}
          </CardContent>
        </Card>
      </div>

      {dropped > 0 && (
        <Alert variant="destructive">
          <AlertTriangle />
          <AlertTitle>{t("overview.dropped.title", { count: formatNumber(dropped) })}</AlertTitle>
          <AlertDescription>{t("overview.dropped.desc")}</AlertDescription>
        </Alert>
      )}
    </div>
  );
}

/** 未匹配定价的模型：模型表移除后保留唯一的改价入口，成本指标才能被修正。 */
function UnmatchedPricing({ models, pricing }: { models: DashboardData["model_stats"]; pricing: PricingState }) {
  const [editing, setEditing] = useState<{
    modelName: string;
    price: ModelPrice | null;
    suggestions: PriceSuggestion[];
    isCustom: boolean;
  } | null>(null);
  if (!pricing.table) return null;

  const unmatched = models.filter((model) => !groupCostDetails(pricing.table, model));
  if (unmatched.length === 0) return null;

  return (
    <>
      <section className="space-y-2">
        <div className="flex items-center justify-between gap-2 border-b pb-2">
          <h2 className="flex items-center gap-2 text-sm font-medium">
            <CircleDollarSign className="size-4 text-muted-foreground" />
            {t("overview.models.unmatched_title")}
          </h2>
          <span className="text-xs text-muted-foreground">
            {t("overview.models.unmatched_desc", { count: unmatched.length })}
          </span>
        </div>
        <div className="flex flex-wrap gap-1.5">
          {unmatched.slice(0, 24).map((model) => (
            <Button
              key={`${model.name}-${model.secondary ?? ""}`}
              variant="outline"
              size="xs"
              className="max-w-64 gap-1.5 font-mono"
              title={model.name}
              onClick={() =>
                setEditing({
                  modelName: model.name,
                  price: null,
                  suggestions: suggestPrices(pricing.table, { model: model.name, provider: model.secondary }),
                  isCustom: false,
                })
              }
            >
              <span className="truncate">{model.name}</span>
            </Button>
          ))}
        </div>
      </section>
      {editing && (
        <CustomPriceModal
          open
          modelName={editing.modelName}
          currentPrice={editing.price}
          suggestions={editing.suggestions}
          isCustom={editing.isCustom}
          onClose={() => setEditing(null)}
          onSaved={() => {
            setEditing(null);
            pricing.reload();
          }}
        />
      )}
    </>
  );
}
