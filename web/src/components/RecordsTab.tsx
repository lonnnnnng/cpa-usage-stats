import { useMutation, useQueryClient } from "@tanstack/react-query";
import {
  AlertCircle,
  ArrowDownToLine,
  ArrowUpFromLine,
  Check,
  Copy,
  Database,
  Percent,
  RotateCcw,
  Search,
  Sigma,
  Trash2,
} from "lucide-react";
import { type MouseEvent, useEffect, useState } from "react";
import { toast } from "sonner";
import { TimeRangeFilter } from "@/components/TimeRangeFilter";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader } from "@/components/ui/card";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Empty, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty";
import { Input } from "@/components/ui/input";
import {
  Pagination,
  PaginationContent,
  PaginationFirst,
  PaginationItem,
  PaginationLast,
  PaginationNext,
  PaginationPrevious,
} from "@/components/ui/pagination";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Skeleton } from "@/components/ui/skeleton";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import type { PricingState } from "@/hooks/use-pricing";
import { clearRecords } from "@/lib/api";
import { failureDetails } from "@/lib/failure-reason";
import { formatters } from "@/lib/format";
import { t } from "@/lib/messages";
import {
  cacheHitRatePercent,
  classifyRequestProtocol,
  effectiveCacheRead,
  recordLatencyTone,
  recordTPS,
  recordTTFT,
  speedTone,
  toneTextClass,
  uncachedInputTokens,
} from "@/lib/metrics";
import { type RecordCost, recordCost, totalCost } from "@/lib/pricing";
import { cn, copyToClipboard, formatBytes, formatDateTimeFull, formatDuration, maskApiKey } from "@/lib/utils";
import type { DashboardData, OptionsResponse, RecordListResponse, RecordsFilters, StoredRecord } from "@/types";

interface RecordsTabProps {
  apiKey: string;
  range: string;
  data: RecordListResponse | null;
  summary: DashboardData | null;
  loading: boolean;
  refreshing?: boolean;
  options: OptionsResponse;
  filters: RecordsFilters;
  onFiltersChange: (filters: RecordsFilters) => void;
  page: number;
  onPageChange: (page: number) => void;
  pageSize: number;
  onPageSizeChange: (size: number) => void;
  pageSizeOptions: number[];
  pricing: PricingState;
}

const EMPTY_FILTERS: RecordsFilters = {
  model: "",
  provider: "",
  baseUrl: "",
  apiKey: "",
  source: "",
  authId: "",
  accountId: "",
  sessionId: "",
  traceId: "",
  selectionId: "",
  status: "all",
  statusCode: "",
  keyword: "",
  startTime: "",
  endTime: "",
};

const ROW_SKELETON_KEYS = ["row-a", "row-b", "row-c", "row-d", "row-e"];

/** base-ui Select 不接受空串作为选项值，这里用一个不会与真实值冲突的哨兵表示「全部」 */
const ALL_VALUE = "\u0000all";

/**
 * 筛选下拉。base-ui 的 SelectValue 需要 `items` 才能显示当前项标签，
 * 所以选项统一在这里构造，空串在边界处映射为「全部」。
 */
function FilterSelect({
  value,
  onChange,
  options,
  allLabel,
  label,
  className,
}: {
  value: string;
  onChange: (value: string) => void;
  options: { value: string; label: string }[];
  allLabel: string;
  label: string;
  className?: string;
}) {
  const hasSelected = Boolean(value) && value !== ALL_VALUE && !options.some((o) => o.value === value);
  const items = [{ value: ALL_VALUE, label: allLabel }, ...(hasSelected ? [{ value, label: value }] : []), ...options];
  return (
    <Select
      items={items}
      value={value || ALL_VALUE}
      onValueChange={(next) => {
        if (next === null || next === undefined || next === ALL_VALUE) {
          onChange("");
        } else {
          onChange(String(next));
        }
      }}
    >
      <SelectTrigger
        aria-label={`${label}：${items.find((item) => item.value === (value || ALL_VALUE))?.label ?? value}`}
        className={className}
      >
        <SelectValue />
      </SelectTrigger>
      <SelectContent>
        {items.map((item) => (
          <SelectItem key={item.value} value={item.value}>
            {item.label}
          </SelectItem>
        ))}
      </SelectContent>
    </Select>
  );
}

/** 单条字段：标签 + 值 + 复制。长值默认单行截断，完整内容交给原生 title。 */
function CostCell({ cost }: { cost: RecordCost | null }) {
  const { formatCost, formatUnitPrice } = formatters;
  if (!cost) return <span className="text-muted-foreground">-</span>;
  const multiplierLabel = Number.isInteger(cost.multiplier) ? cost.multiplier.toFixed(1) : String(cost.multiplier);

  const matchLabel = priceMatchLabel(cost);

  return (
    <Tooltip>
      <TooltipTrigger render={<div className="cursor-help" />}>
        <div className="text-xs font-semibold text-[var(--metric-cost)]">{formatCost(cost.cost)}</div>
        <div className="truncate text-[10px] text-muted-foreground">
          {formatUnitPrice(cost.match.price.input)} / {formatUnitPrice(cost.match.price.output)} ×{multiplierLabel}
        </div>
      </TooltipTrigger>
      <TooltipContent className="text-left">
        <div className="space-y-0.5">
          <div className="font-sans text-muted-foreground">{matchLabel}</div>
          <div className="font-mono tabular-nums">
            {t("pricing.breakdown.input")}: {formatCost(cost.breakdown.uncachedCost)}
          </div>
          <div className="font-mono tabular-nums">
            {t("pricing.breakdown.output")}: {formatCost(cost.breakdown.outputCost)}
          </div>
          {cost.breakdown.reasoningCost > 0 && (
            <div className="font-mono tabular-nums">
              {t("pricing.breakdown.reasoning")}: {formatCost(cost.breakdown.reasoningCost)}
            </div>
          )}
          {cost.breakdown.cacheReadCost > 0 && (
            <div className="font-mono tabular-nums">
              {t("pricing.breakdown.cache_read")}: {formatCost(cost.breakdown.cacheReadCost)}
            </div>
          )}
        </div>
      </TooltipContent>
    </Tooltip>
  );
}

function priceMatchLabel(cost: RecordCost): string {
  if (cost.match.matchType === "custom") return t("pricing.match.custom");
  const id = `${cost.match.providerId}/${cost.match.modelId}`;
  return cost.match.matchType === "fuzzy" ? t("pricing.match.fuzzy", { id }) : t("pricing.match.exact", { id });
}

function RecordDetails({
  record,
  cost,
  throughput,
}: {
  record: StoredRecord;
  cost: RecordCost | null;
  throughput: string | null;
}) {
  const { formatNumber, formatCost, formatUnitPrice } = formatters;
  const cacheRead = effectiveCacheRead(record);
  const cacheReadFallback = cacheRead !== record.cache_read_tokens;
  const status = record.failed
    ? record.status_code >= 100 && record.status_code <= 599
      ? `HTTP ${record.status_code}`
      : t("records.detail.unknown_status")
    : t("records.detail.status_success");
  const multiplierLabel = cost
    ? Number.isInteger(cost.multiplier)
      ? cost.multiplier.toFixed(1)
      : String(cost.multiplier)
    : "";

  // 作者：long。详情弹框必须能单独识别这条调用，别名和响应模型只在与请求模型不同时增加。
  const metaItems: { label: string; value: string; badge?: boolean }[] = [
    { label: t("records.detail.provider"), value: record.provider },
    { label: t("records.detail.model"), value: record.model },
    ...(record.alias && record.alias !== record.model
      ? [{ label: t("records.detail.alias"), value: record.alias }]
      : []),
    ...(record.response_model && record.response_model !== record.model
      ? [{ label: t("records.detail.response_model"), value: record.response_model }]
      : []),
    { label: t("records.detail.requested_at"), value: formatDateTimeFull(record.requested_at) },
    { label: t("records.detail.status"), value: status, badge: record.failed },
    { label: t("records.detail.latency"), value: record.latency_ms > 0 ? formatDuration(record.latency_ms) : "—" },
    { label: t("records.detail.ttft"), value: recordTTFT(record) === null ? "—" : formatDuration(record.ttft_ms) },
    { label: t("records.detail.tps"), value: throughput ? t("records.row.throughput", { value: throughput }) : "—" },
    {
      label: t("records.detail.request_size"),
      value: record.request_body_bytes == null ? "—" : formatBytes(record.request_body_bytes, 3),
    },
    {
      label: t("records.detail.response_size"),
      value: record.response_body_bytes == null ? "—" : formatBytes(record.response_body_bytes, 3),
    },
    { label: t("records.detail.request_id"), value: record.request_id },
    { label: t("records.detail.trace_id"), value: record.trace_id },
    { label: t("records.detail.selection_id"), value: record.selection_id },
    { label: t("records.detail.session_id"), value: record.session_id },
    ...(record.parent_session_id
      ? [{ label: t("records.detail.parent_session"), value: record.parent_session_id }]
      : []),
    {
      label: t("records.detail.protocol"),
      value: t(
        `records.detail.protocol_${classifyRequestProtocol(record.provider, record.executor_type, record.source)}`,
      ),
      badge: true,
    },
    { label: t("records.detail.outbound_url"), value: record.base_url },
    {
      label: t("records.detail.auth"),
      value: [record.auth_id, record.auth_index && `#${record.auth_index}`, record.auth_type]
        .filter(Boolean)
        .join(" · "),
    },
    ...(record.account_id ? [{ label: t("records.detail.account_id"), value: record.account_id }] : []),
    { label: t("records.detail.executor"), value: record.executor_type },
    { label: t("records.detail.source"), value: record.source },
    { label: t("records.detail.reasoning_effort"), value: record.reasoning_effort },
    ...(record.service_tier ? [{ label: t("records.detail.request_service_tier"), value: record.service_tier }] : []),
    ...(record.effective_service_tier
      ? [{ label: t("records.detail.effective_service_tier"), value: record.effective_service_tier }]
      : []),
    ...(record.response_service_tier
      ? [{ label: t("records.detail.response_service_tier"), value: record.response_service_tier }]
      : []),
    {
      label: t("records.detail.mode"),
      value: [
        record.stream ? t("records.detail.stream") : t("records.detail.non_stream"),
        record.generate ? t("records.detail.generate") : t("records.detail.not_generate"),
      ].join(" · "),
    },
    ...(record.failed && record.error_type
      ? [{ label: t("records.detail.error_type"), value: record.error_type, badge: true }]
      : []),
    {
      label: t("records.detail.pricing_source"),
      value: cost
        ? `${cost.match.providerId}/${cost.match.modelId} (${cost.match.matchType})`
        : t("records.detail.unmatched"),
      badge: Boolean(cost),
    },
    {
      label: t("records.detail.auth_source"),
      value: record.is_native_key ? t("records.detail.native_key") : record.access_provider || "-",
      badge: record.is_native_key || Boolean(record.access_provider),
    },
  ];

  // Token与费用压成一行 KV，与上面的元信息用一条分隔线区分
  const tokenItems: { label: string; value: string; emphasis?: boolean; color?: string }[] = [
    { label: t("records.detail.token_input"), color: "var(--metric-input)", value: formatNumber(record.input_tokens) },
    {
      label: t("records.detail.token_output"),
      color: "var(--metric-output)",
      value: formatNumber(record.output_tokens),
    },
    {
      label: t("records.detail.token_reasoning"),
      color: "var(--metric-reasoning)",
      value:
        record.reasoning_tokens > 0 ? formatNumber(record.reasoning_tokens) : t("records.detail.zero_or_unreported"),
    },
    {
      label: t(cacheReadFallback ? "records.detail.token_cache_read_compat" : "records.detail.token_cache_read"),
      color: "var(--metric-cache)",
      value: cacheRead > 0 ? formatNumber(cacheRead) : t("records.detail.zero_or_unreported"),
    },
    {
      label: t("records.detail.token_cache_write"),
      color: "var(--metric-write)",
      value:
        record.cache_creation_tokens > 0
          ? formatNumber(record.cache_creation_tokens)
          : t("records.detail.zero_or_unreported"),
    },
    // 作者：long。显式零值也展示，只有上游未提供的细分才隐藏，避免混淆未知与零消耗。
    ...(record.cache_creation_5m_tokens != null
      ? [
          {
            label: t("records.detail.token_cache_write_5m"),
            color: "var(--metric-write)",
            value: formatNumber(record.cache_creation_5m_tokens),
          },
        ]
      : []),
    ...(record.cache_creation_1h_tokens != null
      ? [
          {
            label: t("records.detail.token_cache_write_1h"),
            color: "var(--metric-write)",
            value: formatNumber(record.cache_creation_1h_tokens),
          },
        ]
      : []),
    ...(record.text_input_tokens != null
      ? [{ label: t("records.detail.token_text_input"), value: formatNumber(record.text_input_tokens) }]
      : []),
    ...(record.image_input_tokens != null
      ? [{ label: t("records.detail.token_image_input"), value: formatNumber(record.image_input_tokens) }]
      : []),
    ...(record.audio_input_tokens != null
      ? [{ label: t("records.detail.token_audio_input"), value: formatNumber(record.audio_input_tokens) }]
      : []),
    ...(record.video_input_tokens != null
      ? [{ label: t("records.detail.token_video_input"), value: formatNumber(record.video_input_tokens) }]
      : []),
    ...(record.file_input_tokens != null
      ? [{ label: t("records.detail.token_file_input"), value: formatNumber(record.file_input_tokens) }]
      : []),
    ...(record.cached_text_tokens != null
      ? [{ label: t("records.detail.token_cached_text"), value: formatNumber(record.cached_text_tokens) }]
      : []),
    ...(record.cached_image_tokens != null
      ? [{ label: t("records.detail.token_cached_image"), value: formatNumber(record.cached_image_tokens) }]
      : []),
    ...(record.cached_audio_tokens != null
      ? [{ label: t("records.detail.token_cached_audio"), value: formatNumber(record.cached_audio_tokens) }]
      : []),
    ...(record.text_output_tokens != null
      ? [{ label: t("records.detail.token_text_output"), value: formatNumber(record.text_output_tokens) }]
      : []),
    ...(record.image_output_tokens != null
      ? [{ label: t("records.detail.token_image_output"), value: formatNumber(record.image_output_tokens) }]
      : []),
    ...(record.audio_output_tokens != null
      ? [{ label: t("records.detail.token_audio_output"), value: formatNumber(record.audio_output_tokens) }]
      : []),
    {
      label: t("records.detail.token_total"),
      color: "var(--metric-total)",
      value: formatNumber(record.total_tokens),
      emphasis: true,
    },
    ...(cost
      ? [
          {
            label: t("records.detail.estimate_label"),
            color: "var(--metric-cost)",
            value: formatCost(cost.cost),
            emphasis: true,
          },
        ]
      : []),
  ];

  return (
    <div className="min-w-0 space-y-3">
      {/* Token与费用放在最上方，保持一行，便于快速扫读 */}
      <div className="flex flex-wrap items-baseline gap-x-4 gap-y-1.5">
        {tokenItems.map((item) => (
          <span key={item.label} className="inline-flex items-baseline gap-1 text-xs">
            <span className="text-muted-foreground">{item.label}</span>
            <span
              className={cn("font-mono tabular-nums", item.emphasis && "font-semibold")}
              style={{ color: item.color }}
            >
              {item.value}
            </span>
          </span>
        ))}
      </div>

      {[
        record.input_tokens,
        record.output_tokens,
        record.total_tokens,
        record.reasoning_tokens,
        record.cache_read_tokens,
        record.cache_creation_tokens,
      ].some((value) => value === 0) && (
        <p className="text-[10px] text-muted-foreground">{t("records.detail.token_zero_note")}</p>
      )}
      {(record.request_body_bytes != null || record.response_body_bytes != null) && (
        <p className="text-[10px] text-muted-foreground">{t("records.detail.body_size_note")}</p>
      )}
      {(record.cache_creation_5m_tokens != null || record.cache_creation_1h_tokens != null) && (
        <p className="text-[10px] text-muted-foreground">{t("records.detail.cache_write_ttl_note")}</p>
      )}

      {cost && (
        <div className="space-y-1 border-t pt-2 text-xs">
          <div className="flex flex-wrap items-center justify-between gap-x-3 gap-y-1">
            <span className="font-medium">{t("records.detail.cost_breakdown")}</span>
            <span className="text-[10px] text-muted-foreground">
              {priceMatchLabel(cost)} · {t("records.detail.multiplier", { value: multiplierLabel })}
            </span>
          </div>
          <p className="text-[10px] text-muted-foreground">{t("records.detail.cost_estimate_note")}</p>
          <div className="grid grid-cols-2 gap-x-4 gap-y-1 sm:grid-cols-5">
            <CostPart
              label={t("pricing.breakdown.input")}
              value={cost.breakdown.uncachedCost}
              formatCost={formatCost}
            />
            <CostPart
              label={t("pricing.breakdown.cache_read")}
              value={cost.breakdown.cacheReadCost}
              formatCost={formatCost}
            />
            <CostPart
              label={t("records.detail.cost_cache_write")}
              value={cost.breakdown.cacheWriteCost}
              formatCost={formatCost}
            />
            <CostPart label={t("pricing.breakdown.output")} value={cost.breakdown.outputCost} formatCost={formatCost} />
            <CostPart
              label={t("pricing.breakdown.reasoning")}
              value={cost.breakdown.reasoningCost}
              formatCost={formatCost}
            />
          </div>
          <div className="text-[10px] text-muted-foreground">
            {t("records.detail.unit_prices", {
              input: formatUnitPrice(cost.match.price.input),
              cacheRead: formatUnitPrice(cost.match.price.cacheRead ?? cost.match.price.input),
              cacheWrite: formatUnitPrice(cost.match.price.cacheWrite ?? cost.match.price.input),
              output: formatUnitPrice(cost.match.price.output),
              reasoning: formatUnitPrice(cost.match.price.reasoning ?? cost.match.price.output),
            })}
          </div>
        </div>
      )}

      {record.measurements && record.measurements.length > 0 && (
        <div className="flex flex-wrap items-baseline gap-x-3 gap-y-1 border-t pt-2 text-xs">
          <span className="text-muted-foreground">{t("records.detail.measurements")}</span>
          {(() => {
            const occurrences = new Map<string, number>();
            return record.measurements?.map((measurement) => {
              const identity = `${measurement.name}-${measurement.unit ?? ""}-${measurement.value}`;
              const occurrence = occurrences.get(identity) ?? 0;
              occurrences.set(identity, occurrence + 1);
              return (
                <span key={`${identity}-${occurrence}`} className="inline-flex items-baseline gap-1">
                  <span className="font-mono text-foreground">{measurement.name}</span>
                  <span className="font-mono font-medium tabular-nums text-primary">
                    {formatters.formatMeasurement(measurement.value)}
                    {measurement.unit ? ` ${measurement.unit}` : ""}
                  </span>
                </span>
              );
            });
          })()}
        </div>
      )}

      {/* 其余元信息一行一项，固定标签列让值左对齐 */}
      <div className="grid gap-1.5 border-t pt-2.5">
        {metaItems.map((item) => (
          <CompactItem key={item.label} label={item.label} value={item.value} badge={item.badge} />
        ))}
      </div>
    </div>
  );
}

function CostPart({
  label,
  value,
  formatCost,
}: {
  label: string;
  value: number;
  formatCost: (value: number) => string;
}) {
  return (
    <span className="flex min-w-0 items-baseline justify-between gap-2">
      <span className="text-muted-foreground">{label}</span>
      <span className="font-mono tabular-nums">{formatCost(value)}</span>
    </span>
  );
}

/** 单行内联字段：标签在前、值在后，长值截断并保留完整内容供悬浮查看。 */
function CompactItem({ label, value, badge }: { label: string; value: string; badge?: boolean }) {
  const [copied, setCopied] = useState(false);
  const text = value || "-";

  const handleCopy = async () => {
    if (!value || !(await copyToClipboard(value))) return;
    setCopied(true);
    setTimeout(() => setCopied(false), 1800);
  };

  return (
    <div className="grid min-w-0 grid-cols-[6.5rem_minmax(0,1fr)_auto] items-baseline gap-2 text-xs sm:grid-cols-[11rem_minmax(0,1fr)_auto]">
      <span className="min-w-0 text-muted-foreground">{label}</span>
      {badge ? (
        <Badge variant="secondary" title={text} className="max-w-48 justify-self-start truncate font-mono font-normal">
          {text}
        </Badge>
      ) : (
        <span className="min-w-0 truncate font-mono text-foreground" title={text}>
          {text}
        </span>
      )}
      {value && (
        <Button
          variant="ghost"
          size="icon-xs"
          className="shrink-0 text-muted-foreground hover:text-foreground"
          title={t("common.copy")}
          aria-label={`${t("common.copy")} ${label}`}
          onClick={handleCopy}
        >
          {copied ? <Check className="size-3 text-primary" /> : <Copy className="size-3" />}
        </Button>
      )}
    </div>
  );
}

export function RecordsTab({
  apiKey,
  range,
  data,
  summary,
  loading,
  refreshing = false,
  options,
  filters,
  onFiltersChange,
  page,
  onPageChange,
  pageSize,
  onPageSizeChange,
  pageSizeOptions,
  pricing,
}: RecordsTabProps) {
  const { formatNumber } = formatters;
  const queryClient = useQueryClient();
  // 关键字和站源文本先留在本地并防抖，避免每个输入字符都触发一次查询。
  const [keyword, setKeyword] = useState(filters.keyword);
  const [providerSearch, setProviderSearch] = useState(filters.provider);
  const [baseUrlSearch, setBaseUrlSearch] = useState(filters.baseUrl);
  const [sourceSearch, setSourceSearch] = useState(filters.source);

  const [jumpPage, setJumpPage] = useState(String(page));
  const [clearOpen, setClearOpen] = useState(false);

  useEffect(() => {
    setJumpPage(String(page));
  }, [page]);

  const handleJump = () => {
    const target = Number.parseInt(jumpPage, 10);
    if (!Number.isNaN(target) && target >= 1 && target <= totalPages) {
      if (target !== page) {
        onPageChange(target);
      }
    } else {
      setJumpPage(String(page));
    }
  };
  // 作者：long。保留一个短防抖关键字，避免用户快速输入时重复扫描匹配记录。
  useEffect(() => {
    const next = {
      ...filters,
      keyword: keyword.trim(),
    };
    if (next.keyword === filters.keyword) return;
    const timer = setTimeout(() => onFiltersChange(next), 300);
    return () => clearTimeout(timer);
  }, [keyword, filters, onFiltersChange]);

  // 作者：long。站源字段按各自语义防抖，连续输入时只提交完整子串，来源值仍按完整字符串精确匹配。
  useEffect(() => {
    const provider = providerSearch.trim();
    const baseUrl = baseUrlSearch.trim();
    const source = sourceSearch.trim();
    if (provider === filters.provider && baseUrl === filters.baseUrl && source === filters.source) return;
    const timer = setTimeout(() => onFiltersChange({ ...filters, provider, baseUrl, source }), 300);
    return () => clearTimeout(timer);
  }, [providerSearch, baseUrlSearch, sourceSearch, filters, onFiltersChange]);

  useEffect(() => {
    setProviderSearch(filters.provider);
    setBaseUrlSearch(filters.baseUrl);
    setSourceSearch(filters.source);
  }, [filters.provider, filters.baseUrl, filters.source]);

  const setFilter = (patch: Partial<RecordsFilters>) => {
    onFiltersChange({ ...filters, ...patch });
    onPageChange(1);
  };

  const resetFilters = () => {
    setKeyword("");
    onFiltersChange(EMPTY_FILTERS);
    onPageChange(1);
  };

  const cleanup = useMutation({
    mutationFn: () =>
      clearRecords(apiKey, {
        range,
        model: filters.model,
        provider: filters.provider,
        baseUrl: filters.baseUrl,
        apiKey: filters.apiKey,
        source: filters.source,
        authId: filters.authId,
        accountId: filters.accountId,
        sessionId: filters.sessionId,
        traceId: filters.traceId,
        selectionId: filters.selectionId,
        failed: filters.status === "all" ? "" : filters.status === "failed" ? "true" : "false",
        statusCode: filters.statusCode ?? "",
        keyword: filters.keyword,
        startTime: filters.startTime,
        endTime: filters.endTime,
      }),
    onSuccess: ({ deleted_records }) => {
      setClearOpen(false);
      void queryClient.invalidateQueries({ queryKey: ["usage"], predicate: (query) => query.queryKey[2] !== "stats" });
      toast.success(t("records.cleared", { count: formatNumber(deleted_records) }));
    },
    onError: (error: Error) => {
      setClearOpen(false);
      toast.error(t("records.clear_failed", { message: error.message }));
    },
  });

  const total = data?.total ?? 0;
  const totalPages = Math.max(1, Math.ceil(total / pageSize));
  const items = data?.items ?? [];
  const costSummary = totalCost(pricing.table, summary?.model_stats ?? []);
  const hasActiveFilters =
    Boolean(keyword.trim()) ||
    Boolean(filters.model) ||
    Boolean(filters.provider) ||
    Boolean(filters.baseUrl) ||
    Boolean(filters.apiKey) ||
    Boolean(filters.source) ||
    Boolean(filters.authId) ||
    Boolean(filters.accountId) ||
    filters.status !== "all" ||
    Boolean(filters.statusCode) ||
    Boolean(filters.startTime) ||
    Boolean(filters.endTime);
  const statusOptions = [
    { value: "success", label: t("records.filter.status_success") },
    { value: "failed", label: t("records.filter.status_failed") },
    ...(options.failure_status_codes ?? []).map((statusCode) => ({
      value: `failed:${statusCode}`,
      label: statusCode === 0 ? t("records.filter.status_unknown") : `HTTP ${statusCode}`,
    })),
  ];
  const selectedStatus = filters.statusCode ? `failed:${filters.statusCode}` : filters.status;

  return (
    <Card>
      <CardHeader className="gap-3">
        <div className="cpa-record-filter-scroll">
          <div className="cpa-record-filters">
            <div className="relative min-w-0">
              <Search className="absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-muted-foreground" />
              <Input
                value={keyword}
                onChange={(event) => setKeyword(event.target.value)}
                placeholder={t("records.search_placeholder")}
                aria-label={t("common.search")}
                className="cpa-record-filter-control pl-8"
              />
            </div>

            <TimeRangeFilter startTime={filters.startTime ?? ""} endTime={filters.endTime ?? ""} onChange={setFilter} />

            <FilterSelect
              value={filters.model}
              onChange={(value) => setFilter({ model: value })}
              label={t("records.filter.model_label")}
              allLabel={t("records.filter.model_all")}
              options={options.models.map((model) => ({ value: model, label: model }))}
              className="cpa-record-filter-control w-full min-w-0"
            />

            <Input
              value={providerSearch}
              onChange={(event) => setProviderSearch(event.target.value)}
              placeholder={t("records.filter.provider_placeholder")}
              aria-label={t("records.filter.provider_label")}
              title={t("records.filter.provider_hint")}
              className="cpa-record-filter-control w-full min-w-0"
            />

            <Input
              value={baseUrlSearch}
              onChange={(event) => setBaseUrlSearch(event.target.value)}
              placeholder={t("records.filter.base_url_placeholder")}
              aria-label={t("records.filter.base_url_label")}
              title={t("records.filter.base_url_hint")}
              className="cpa-record-filter-control w-full min-w-0"
            />

            <FilterSelect
              value={filters.apiKey}
              onChange={(value) => setFilter({ apiKey: value })}
              label={t("records.filter.key_label")}
              allLabel={t("records.filter.key_all")}
              options={options.api_keys.map((key) => ({ value: key, label: maskApiKey(key) }))}
              className="cpa-record-filter-control w-full min-w-0"
            />

            <Input
              value={sourceSearch}
              onChange={(event) => setSourceSearch(event.target.value)}
              placeholder={t("records.filter.source_placeholder")}
              aria-label={t("records.filter.source_label")}
              title={t("records.filter.source_hint")}
              className="cpa-record-filter-control w-full min-w-0"
            />

            {/* 作者：long。凭据与账户 ID 共用一格，站源三项独立筛选后仍保持单行栅格。 */}
            <FilterSelect
              value={
                filters.accountId ? `account:${filters.accountId}` : filters.authId ? `auth:${filters.authId}` : ""
              }
              onChange={(value) => {
                if (value.startsWith("account:")) {
                  setFilter({ accountId: value.slice("account:".length), authId: "" });
                } else {
                  setFilter({ authId: value.startsWith("auth:") ? value.slice("auth:".length) : "", accountId: "" });
                }
              }}
              label={t("records.filter.auth_label")}
              allLabel={t("records.filter.auth_all")}
              options={[
                ...options.auths.map((auth) => ({
                  value: `auth:${auth}`,
                  label: `${t("records.filter.auth_label")} · ${auth}`,
                })),
                ...(options.account_ids ?? []).map((id) => ({
                  value: `account:${id}`,
                  label: `${t("records.detail.account_id")} · ${id}`,
                })),
              ]}
              className="cpa-record-filter-control w-full min-w-0"
            />

            <FilterSelect
              value={selectedStatus === "all" ? "" : selectedStatus}
              onChange={(value) => {
                if (value.startsWith("failed:")) {
                  setFilter({ status: "failed", statusCode: value.slice("failed:".length) });
                } else {
                  setFilter({ status: (value || "all") as RecordsFilters["status"], statusCode: "" });
                }
              }}
              label={t("records.filter.status_label")}
              allLabel={t("records.filter.status_all")}
              options={statusOptions}
              className="cpa-record-filter-control w-full min-w-0"
            />
          </div>
        </div>

        <div className="cpa-record-summary" aria-live="polite">
          <RecordSummaryMetric
            label=""
            value={data ? t("records.summary.records_value", { count: formatNumber(total) }) : "—"}
            valueClass="text-[var(--metric-requests)]"
          />
          <RecordSummaryMetric
            label=""
            value={
              summary ? t("records.summary.success_value", { count: formatNumber(summary.success_requests) }) : "—"
            }
            valueClass="text-[var(--metric-cache)]"
          />
          <RecordSummaryMetric
            label=""
            value={summary ? t("records.summary.failure_value", { count: formatNumber(summary.failed_requests) }) : "—"}
            valueClass="text-[var(--metric-output)]"
          />
          <RecordSummaryMetric
            label={t("records.summary.cost")}
            value={summary && costSummary.priced > 0 ? formatters.formatCost(costSummary.cost) : "—"}
            valueClass="text-[var(--metric-cost)]"
          />
          <RecordSummaryMetric
            label={t("records.summary.tokens")}
            value={summary ? formatNumber(summary.total_tokens) : "—"}
            valueClass="text-[var(--metric-total)]"
          />
          <RecordSummaryMetric
            label={t("records.summary.input")}
            value={summary ? formatNumber(summary.input_tokens) : "—"}
            valueClass="text-[var(--metric-input)]"
          />
          <RecordSummaryMetric
            label={t("records.summary.output")}
            value={summary ? formatNumber(summary.output_tokens) : "—"}
            valueClass="text-[var(--metric-output)]"
          />
          <div className="cpa-record-summary-actions">
            {hasActiveFilters && (
              <Button variant="ghost" size="xs" className="gap-1 text-muted-foreground" onClick={resetFilters}>
                <RotateCcw />
                {t("records.reset_filters")}
              </Button>
            )}
            <Button
              variant="outline"
              size="xs"
              className="gap-1 text-destructive"
              disabled={!apiKey || !data || cleanup.isPending}
              onClick={() => setClearOpen(true)}
            >
              <Trash2 />
              {t("records.clear_results")}
            </Button>
          </div>
        </div>
      </CardHeader>

      <CardContent className="px-0">
        {!loading && items.length === 0 ? (
          <Empty className="py-12">
            <EmptyHeader>
              <EmptyMedia variant="icon">
                <Search />
              </EmptyMedia>
              <EmptyTitle>{t("records.empty")}</EmptyTitle>
              <EmptyDescription>{t("dashboard.empty.desc")}</EmptyDescription>
            </EmptyHeader>
          </Empty>
        ) : (
          <div className="relative" aria-busy={refreshing}>
            <Table className="min-w-[1360px] table-fixed">
              <TableHeader>
                <TableRow>
                  <TableHead className="w-48 pl-4">{t("records.th.time")}</TableHead>
                  <TableHead className="w-56">{t("records.th.model")}</TableHead>
                  <TableHead className="w-[296px]">{t("records.th.source")}</TableHead>
                  <TableHead className="w-[268px]">{t("records.th.tokens")}</TableHead>
                  <TableHead className="w-32">{t("records.th.data_transfer")}</TableHead>
                  <TableHead className="w-28 text-right">{t("records.th.cost")}</TableHead>
                  <TableHead className="w-40 pr-4 text-right">{t("records.th.latency")}</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {loading
                  ? ROW_SKELETON_KEYS.map((rowKey) => (
                      <TableRow key={rowKey}>
                        <TableCell colSpan={7} className="px-4">
                          <Skeleton className="h-5 w-full" />
                        </TableCell>
                      </TableRow>
                    ))
                  : items.map((record) => {
                      const cost = recordCost(pricing.table, record);
                      const throughput = recordTPS(record)?.toFixed(1) ?? null;

                      return <RecordRow key={record.id} record={record} cost={cost} throughput={throughput} />;
                    })}
              </TableBody>
            </Table>
            {refreshing && (
              <>
                <div className="pointer-events-none absolute inset-x-0 top-0 h-0.5 animate-pulse bg-primary/70" />
                <span className="sr-only" role="status">
                  {t("common.refresh")}
                </span>
              </>
            )}
          </div>
        )}

        {total > 0 && (
          <div className="flex flex-wrap items-center justify-between gap-3 border-t px-4 py-3">
            <span className="text-xs text-muted-foreground">
              {t("records.pagination.summary", { page, pages: totalPages, size: pageSize })}
            </span>
            <div className="flex flex-wrap items-center gap-3">
              <div className="flex items-center gap-1.5 text-xs text-muted-foreground">
                <span>{t("records.pagination.page_size")}</span>
                <Select
                  items={pageSizeOptions.map((size) => ({ value: String(size), label: String(size) }))}
                  value={String(pageSize)}
                  onValueChange={(value) => value && onPageSizeChange(Number(value))}
                >
                  <SelectTrigger size="sm" className="w-18" aria-label={t("records.pagination.page_size")}>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    {pageSizeOptions.map((size) => (
                      <SelectItem key={size} value={String(size)}>
                        {size}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </div>
              <div className="flex items-center gap-1.5 text-xs text-muted-foreground">
                <span>{t("records.pagination.jump")}</span>
                <Input
                  type="number"
                  min={1}
                  max={totalPages}
                  value={jumpPage}
                  onChange={(e) => setJumpPage(e.target.value)}
                  onKeyDown={(e) => {
                    if (e.key === "Enter") {
                      e.preventDefault();
                      handleJump();
                    }
                  }}
                  onBlur={handleJump}
                  className="h-7 w-14 px-1 text-center font-mono text-xs tabular-nums"
                  aria-label={t("records.pagination.jump")}
                />
                <span>{t("records.pagination.page_unit")}</span>
              </div>
              <Pagination className="mx-0 w-auto justify-end">
                <PaginationContent>
                  <PaginationItem>
                    <PaginationFirst
                      text={t("records.pagination.first")}
                      aria-label={t("records.pagination.first")}
                      aria-disabled={page <= 1}
                      className={cn(page <= 1 && "pointer-events-none opacity-50")}
                      onClick={() => page > 1 && onPageChange(1)}
                    />
                  </PaginationItem>
                  <PaginationItem>
                    <PaginationPrevious
                      text={t("records.pagination.prev")}
                      aria-label={t("records.pagination.prev")}
                      aria-disabled={page <= 1}
                      className={cn(page <= 1 && "pointer-events-none opacity-50")}
                      onClick={() => page > 1 && onPageChange(page - 1)}
                    />
                  </PaginationItem>
                  <PaginationItem>
                    <span className="px-2 font-mono text-xs tabular-nums">
                      {page} / {totalPages}
                    </span>
                  </PaginationItem>
                  <PaginationItem>
                    <PaginationNext
                      text={t("records.pagination.next")}
                      aria-label={t("records.pagination.next")}
                      aria-disabled={page >= totalPages}
                      className={cn(page >= totalPages && "pointer-events-none opacity-50")}
                      onClick={() => page < totalPages && onPageChange(page + 1)}
                    />
                  </PaginationItem>
                  <PaginationItem>
                    <PaginationLast
                      text={t("records.pagination.last")}
                      aria-label={t("records.pagination.last")}
                      aria-disabled={page >= totalPages}
                      className={cn(page >= totalPages && "pointer-events-none opacity-50")}
                      onClick={() => page < totalPages && onPageChange(totalPages)}
                    />
                  </PaginationItem>
                </PaginationContent>
              </Pagination>
            </div>
          </div>
        )}
      </CardContent>
      <Dialog open={clearOpen} onOpenChange={(open) => !cleanup.isPending && setClearOpen(open)}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{t("records.clear_title")}</DialogTitle>
            <DialogDescription>{t("records.clear_desc")}</DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button variant="outline" onClick={() => setClearOpen(false)} disabled={cleanup.isPending}>
              {t("common.cancel")}
            </Button>
            <Button variant="destructive" onClick={() => cleanup.mutate()} disabled={cleanup.isPending}>
              {cleanup.isPending && <Trash2 className="animate-pulse" />}
              {cleanup.isPending ? t("records.clearing") : t("records.clear_confirm")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </Card>
  );
}

function RecordRow({
  record,
  cost,
  throughput,
}: {
  record: StoredRecord;
  cost: RecordCost | null;
  throughput: string | null;
}) {
  const { formatNumber } = formatters;
  const cacheRead = effectiveCacheRead(record);
  const ttft = recordTTFT(record);
  const cacheRate = cacheHitRatePercent(
    record.input_tokens,
    cacheRead,
    record.cache_creation_tokens,
    record.provider,
    record.executor_type,
    record.source,
  );
  const aliasNote =
    (record.alias && record.alias !== record.model) || (record.response_model && record.response_model !== record.model)
      ? [
          record.alias && record.alias !== record.model ? t("records.row.alias", { name: record.alias }) : "",
          record.response_model && record.response_model !== record.model
            ? t("records.row.upstream", { name: record.response_model })
            : "",
        ]
          .filter(Boolean)
          .join(" · ")
      : "";
  const streamLabel = record.stream ? t("records.detail.stream") : t("records.detail.non_stream");
  // 作者：long。完整记录和失败诊断都在弹框打开，列表行始终保留三行以内。
  const [detailView, setDetailView] = useState<"record" | "failure" | null>(null);
  const status = record.status_code >= 100 && record.status_code <= 599 ? `HTTP ${record.status_code}` : undefined;
  const failureReason = record.failed ? failureDetails(record).join(" · ") : "";

  return (
    <>
      <TableRow
        tabIndex={0}
        onClick={() => setDetailView("record")}
        onKeyDown={(event) => {
          if (event.target !== event.currentTarget || (event.key !== "Enter" && event.key !== " ")) return;
          event.preventDefault();
          setDetailView("record");
        }}
        aria-haspopup="dialog"
        className={cn(
          "cursor-pointer",
          record.failed ? "bg-destructive/10 hover:bg-destructive/15" : "hover:bg-muted/40",
        )}
      >
        <TableCell className="pl-4 font-mono text-xs text-muted-foreground">
          <div className="space-y-0.5">
            <div className="truncate whitespace-nowrap" title={formatDateTimeFull(record.requested_at)}>
              {formatDateTimeFull(record.requested_at)}
            </div>
            <Badge
              variant={record.failed ? "destructive" : "success"}
              className="w-fit max-w-full truncate border text-[11px] font-normal"
              title={status}
            >
              {record.failed
                ? [t("records.row.status_failed"), status ?? t("records.detail.unknown_status")].join(" · ")
                : t("records.row.status_success")}
            </Badge>
            {record.failed && (
              <button
                type="button"
                className="flex min-w-0 max-w-full items-center gap-1 text-left text-[11px] leading-4 text-destructive hover:underline focus-visible:outline-2 focus-visible:outline-destructive"
                aria-label={t("records.detail.failure_action")}
                aria-haspopup="dialog"
                onClick={(event) => {
                  event.stopPropagation();
                  setDetailView("failure");
                }}
              >
                <AlertCircle className="size-3 shrink-0" aria-hidden="true" />
                <span className="min-w-0 truncate">{failureReason || t("records.detail.failure_action")}</span>
              </button>
            )}
          </div>
        </TableCell>
        <TableCell className="font-medium">
          <div className="min-w-0 space-y-0.5 text-xs">
            <span className="block truncate text-sm" title={record.model}>
              {record.model}
            </span>
            <span className="block truncate text-muted-foreground" title={record.reasoning_effort || undefined}>
              {record.reasoning_effort || "-"}
            </span>
            <span className="block truncate text-muted-foreground" title={streamLabel}>
              {streamLabel}
            </span>
            {aliasNote && <span className="sr-only">{aliasNote}</span>}
          </div>
        </TableCell>
        <TableCell className="font-mono text-xs text-muted-foreground">
          <div className="min-w-0 space-y-0.5">
            <CopyableLine parts={[{ text: record.provider || "-", copyValue: record.provider }]} />
            <CopyableLine parts={[{ text: record.base_url || "-", copyValue: record.base_url }]} />
            <CopyableLine parts={[{ text: record.source || "-", copyValue: record.source }]} />
          </div>
        </TableCell>
        <TableCell className="font-mono tabular-nums">
          <div className="grid grid-cols-2 gap-x-2 gap-y-0.5">
            <TokenMetric
              icon={ArrowDownToLine}
              label={t("records.row.token_input")}
              value={record.input_tokens}
              className="text-[var(--metric-input)]"
              formatNumber={formatNumber}
            />
            <TokenMetric
              icon={ArrowUpFromLine}
              label={t("records.row.token_output")}
              value={record.output_tokens}
              className="text-[var(--metric-output)]"
              formatNumber={formatNumber}
            />
            <TokenMetric
              icon={ArrowDownToLine}
              label={t("records.row.token_uncached_input")}
              value={uncachedInputTokens(
                record.input_tokens,
                cacheRead,
                record.cache_creation_tokens,
                record.provider,
                record.executor_type,
                record.source,
              )}
              className="text-[var(--metric-write)]"
              formatNumber={formatNumber}
            />
            <TokenMetric
              icon={Database}
              label={t("records.row.token_cache")}
              value={cacheRead}
              className="text-[var(--metric-cache)]"
              formatNumber={formatNumber}
            />
            <TokenMetric
              icon={Sigma}
              label={t("records.row.token_total")}
              value={record.total_tokens}
              className="font-semibold text-[var(--metric-total)]"
              formatNumber={formatNumber}
            />
            <div
              className="flex min-w-0 items-center gap-1 overflow-hidden text-foreground"
              title={t("metrics.cache_hint")}
            >
              <Percent className="size-3 shrink-0 text-muted-foreground" aria-hidden="true" />
              <span className="min-w-0 truncate text-[10px] text-muted-foreground">
                {t("records.row.token_cache_rate")}
              </span>
              <span className="min-w-0 truncate text-xs font-medium tabular-nums text-success">
                {cacheRate === null ? "—" : `${cacheRate.toFixed(1)}%`}
              </span>
            </div>
          </div>
        </TableCell>
        <TableCell className="font-mono text-[10px] tabular-nums">
          <div className="space-y-1">
            <div className="flex items-center gap-1">
              <span className="text-muted-foreground">{t("records.row.request_body")}:</span>
              <span className="text-[var(--metric-input)]">
                {record.request_body_bytes == null ? "—" : formatBytes(record.request_body_bytes, 3)}
              </span>
            </div>
            <div className="flex items-center gap-1">
              <span className="text-muted-foreground">{t("records.row.response_body")}:</span>
              <span className="text-[var(--metric-output)]">
                {record.response_body_bytes == null ? "—" : formatBytes(record.response_body_bytes, 3)}
              </span>
            </div>
          </div>
        </TableCell>
        <TableCell className="whitespace-nowrap text-right font-mono tabular-nums">
          <CostCell cost={cost} />
        </TableCell>
        <TableCell className="pr-4 whitespace-nowrap text-right font-mono tabular-nums">
          <div className="space-y-1 text-xs">
            <div
              title={t("metrics.ttft_hint")}
              className={cn("flex items-center justify-end gap-1", toneTextClass(recordLatencyTone(ttft)))}
            >
              <span className="text-muted-foreground">{t("records.row.first_token")}</span>
              <span>{ttft === null ? "—" : formatDuration(ttft)}</span>
            </div>
            <div
              title={t("metrics.latency_hint")}
              className={cn("flex items-center justify-end gap-1", toneTextClass(recordLatencyTone(record.latency_ms)))}
            >
              <span className="text-muted-foreground">{t("records.row.total_duration")}</span>
              <span>{record.latency_ms > 0 ? formatDuration(record.latency_ms) : "—"}</span>
            </div>
            <div className="flex items-center justify-end gap-1 text-muted-foreground" title={t("metrics.tps_hint")}>
              <span>{t("records.row.tps")}</span>
              <span className={toneTextClass(speedTone(throughput === null ? null : Number(throughput)))}>
                {throughput ? t("records.row.throughput", { value: throughput }) : "—"}
              </span>
            </div>
          </div>
        </TableCell>
      </TableRow>
      <Dialog open={detailView !== null} onOpenChange={(open) => !open && setDetailView(null)}>
        <DialogContent className="min-w-0 sm:max-w-3xl">
          {detailView === "failure" ? (
            <FailureDetails record={record} reason={failureReason} status={status} />
          ) : (
            <>
              <DialogTitle>{t("records.title")}</DialogTitle>
              <RecordDetails record={record} cost={cost} throughput={throughput} />
            </>
          )}
        </DialogContent>
      </Dialog>
    </>
  );
}

function FailureDetails({ record, reason, status }: { record: StoredRecord; reason: string; status?: string }) {
  return (
    <>
      <DialogTitle>
        {t("records.detail.failure_title", { status: status ?? t("records.detail.unknown_status") })}
      </DialogTitle>
      <DialogDescription className="line-clamp-2 wrap-anywhere">
        {reason || t("records.detail.failure_unknown")}
      </DialogDescription>
      <div className="min-w-0 space-y-3">
        {record.failure_body && (
          <pre className="max-h-[55dvh] overflow-auto rounded-md bg-muted/50 p-3 font-mono text-xs whitespace-pre-wrap break-all">
            {record.failure_body}
          </pre>
        )}
        {record.response_headers && Object.keys(record.response_headers).length > 0 && (
          <div className="flex flex-wrap gap-1.5 font-mono text-xs">
            {Object.entries(record.response_headers).map(([name, values]) => (
              <span
                key={name}
                className="inline-flex max-w-full min-w-0 items-baseline gap-1 rounded-md border bg-background px-2 py-0.5 whitespace-normal"
              >
                <span className="shrink-0 font-semibold">{name}:</span>
                <span className="min-w-0 break-all text-muted-foreground">{values.join(", ")}</span>
              </span>
            ))}
          </div>
        )}
      </div>
    </>
  );
}

function TokenMetric({
  icon: Icon,
  label,
  value,
  className,
  formatNumber,
}: {
  icon: typeof ArrowDownToLine;
  label: string;
  value: number;
  className: string;
  formatNumber: (value: number) => string;
}) {
  return (
    <span
      className={cn("inline-flex min-w-0 items-center justify-start gap-1 overflow-hidden", className)}
      title={label}
    >
      <Icon className="size-3 shrink-0" aria-hidden="true" />
      <span className="min-w-0 truncate text-[10px] text-muted-foreground">{label}</span>
      <span className="min-w-0 truncate text-xs font-medium">{formatNumber(value)}</span>
    </span>
  );
}

function RecordSummaryMetric({ label, value, valueClass }: { label: string; value: string; valueClass: string }) {
  return (
    <div className="cpa-record-summary-metric">
      {label && <span className="text-xs text-muted-foreground">{label}</span>}
      <span className={cn("truncate font-mono text-sm font-medium tabular-nums", valueClass)} title={value}>
        {value}
      </span>
    </div>
  );
}

function CopyableLine({ parts }: { parts: { text: string; copyValue?: string }[] }) {
  return (
    <div className="group flex min-w-0 items-center gap-1">
      {parts.map((part) => (
        <CopyablePart key={`${part.copyValue ?? "text"}:${part.text}`} part={part} copyLabel={t("common.copy")} />
      ))}
    </div>
  );
}

function CopyablePart({ part, copyLabel }: { part: { text: string; copyValue?: string }; copyLabel: string }) {
  const [copied, setCopied] = useState(false);

  const handleCopy = async (event: MouseEvent<HTMLButtonElement>) => {
    event.stopPropagation();
    if (!part.copyValue || !(await copyToClipboard(part.copyValue))) return;
    setCopied(true);
    setTimeout(() => setCopied(false), 1800);
  };

  return (
    <span className="group/part inline-flex min-w-0 items-center gap-0.5">
      <span className="min-w-0 truncate" title={part.text}>
        {part.text}
      </span>
      {part.copyValue && (
        <Button
          variant="ghost"
          size="icon-xs"
          className="size-5 shrink-0 text-muted-foreground opacity-0 transition-opacity group-hover/part:opacity-100 focus:opacity-100"
          title={copyLabel}
          aria-label={copyLabel}
          onClick={handleCopy}
        >
          {copied ? <Check className="size-3 text-primary" /> : <Copy className="size-3" />}
        </Button>
      )}
    </span>
  );
}
