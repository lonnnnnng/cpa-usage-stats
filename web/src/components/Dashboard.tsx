import { useQuery, useQueryClient } from "@tanstack/react-query";
import { AlertTriangle, ChartColumn, KeyRound, RefreshCw } from "lucide-react";
import { useCallback, useEffect, useRef, useState } from "react";
import { KeyDialog } from "@/components/KeyDialog";
import { OverviewSummary } from "@/components/OverviewTab";
import { PricingSource } from "@/components/PricingSource";
import { RecordsTab } from "@/components/RecordsTab";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { useManagementKey } from "@/hooks/use-management-key";
import { usePricing } from "@/hooks/use-pricing";
import { keyFingerprint, UnauthorizedError } from "@/lib/api";
import { formatters } from "@/lib/format";
import { t } from "@/lib/messages";
import type { UsageDimension } from "@/lib/metrics";
import { dimensionQueryOptions, usageQueryOptions } from "@/lib/usage-queries";
import { cn } from "@/lib/utils";
import type { RecordsFilters, TimeRange } from "@/types";

type TabKey = "overview" | "records";

const PAGE_SIZE_OPTIONS = [10, 20, 30, 40, 50, 100, 200];

const RANGE_OPTIONS: TimeRange[] = ["today", "yesterday", "7d", "30d", "all"];

const REFRESH_OPTIONS = [
  { value: "0", labelKey: "dashboard.auto_refresh.off" },
  { value: "5", labelKey: "dashboard.auto_refresh.5" },
  { value: "10", labelKey: "dashboard.auto_refresh.10" },
  { value: "30", labelKey: "dashboard.auto_refresh.30" },
  { value: "60", labelKey: "dashboard.auto_refresh.60" },
] as const;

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

const AUTO_REFRESH_STORAGE_KEY = "cpa-usage-stats:auto-refresh";
const PAGE_SIZE_STORAGE_KEY = "cpa-usage-stats:page-size";

export function Dashboard() {
  const { formatNumber } = formatters;
  const { key, source, setKey, clear } = useManagementKey();
  const pricing = usePricing();

  const [tab, setTab] = useState<TabKey>("records");
  const [dimension, setDimension] = useState<UsageDimension>("model");
  const [range, setRange] = useState<TimeRange>("today");
  const [filters, setFilters] = useState<RecordsFilters>(EMPTY_FILTERS);
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(() => {
    const stored = typeof window === "undefined" ? 0 : Number(window.localStorage.getItem(PAGE_SIZE_STORAGE_KEY));
    return PAGE_SIZE_OPTIONS.includes(stored) ? stored : 20;
  });
  // 默认每 5 秒刷新一次，并保存用户选择，刷新页面后继续使用相同频率。作者：long
  const [autoRefresh, setAutoRefresh] = useState(() => {
    const stored = typeof window === "undefined" ? null : window.localStorage.getItem(AUTO_REFRESH_STORAGE_KEY);
    return REFRESH_OPTIONS.some((option) => option.value === stored) ? (stored ?? "5") : "5";
  });
  const [keyDialogOpen, setKeyDialogOpen] = useState(false);
  // 输入密钥后先保持弹窗，等这一轮请求成功再自动关闭，失败则原地显示错误
  const [savingKey, setSavingKey] = useState(false);
  const [rejectedKey, setRejectedKey] = useState<string | null>(null);
  const authEpoch = useRef(0);
  const selection = JSON.stringify([key, tab, range, dimension, filters, page, pageSize]);
  const currentSelection = useRef(selection);
  currentSelection.current = selection;
  const currentKey = useRef(key);
  currentKey.current = key;
  const rejectCurrentKey = useCallback(() => {
    // 作者：long。旧请求迟到的401只撤销它自己的身份，不能覆盖用户刚输入的新密钥。
    if (currentKey.current === key) setRejectedKey(keyFingerprint(key));
  }, [key]);

  const queryClient = useQueryClient();

  useEffect(() => {
    if (typeof window !== "undefined") window.localStorage.setItem(AUTO_REFRESH_STORAGE_KEY, autoRefresh);
  }, [autoRefresh]);

  useEffect(() => {
    if (typeof window !== "undefined") window.localStorage.setItem(PAGE_SIZE_STORAGE_KEY, String(pageSize));
  }, [pageSize]);
  const definitions = usageQueryOptions(key, range, filters, page, pageSize, rejectCurrentKey);
  // 作者：long。首屏只读取内存统计确认管理鉴权，不先扫描历史筛选选项。
  const authQuery = useQuery({ ...definitions.stats, enabled: Boolean(key) });
  const authorized =
    Boolean(key) &&
    !savingKey &&
    authQuery.data !== undefined &&
    authQuery.isFetchedAfterMount &&
    !(authQuery.error instanceof UnauthorizedError) &&
    rejectedKey !== keyFingerprint(key);
  const optionsQuery = useQuery({
    ...definitions.options,
    enabled: authorized && tab === "records",
    refetchInterval: (query) =>
      authorized && tab === "records" && !(query.state.error instanceof UnauthorizedError) ? 60_000 : false,
  });
  const interval = Number(autoRefresh) > 0 ? Number(autoRefresh) * 1000 : false;
  const summaryQuery = useQuery({
    // 作者：long。明细筛选只作用于明细，概览只有全局时间范围，避免出现不可见的隐藏筛选。
    ...usageQueryOptions(key, range, EMPTY_FILTERS, 1, pageSize, rejectCurrentKey).summary,
    enabled: authorized && tab === "overview",
    refetchInterval: (query) => (query.state.error instanceof UnauthorizedError ? false : interval),
  });
  const dimensionEnabled = authorized && tab === "overview" && dimension !== "model" && summaryQuery.data !== undefined;
  const dimensionQuery = useQuery({
    ...dimensionQueryOptions(key, range, EMPTY_FILTERS, dimension, rejectCurrentKey),
    enabled: dimensionEnabled,
    refetchInterval: (query) => (query.state.error instanceof UnauthorizedError ? false : interval),
  });
  const recordsQuery = useQuery({
    ...definitions.records,
    enabled: authorized && tab === "records",
    refetchInterval: (query) => (query.state.error instanceof UnauthorizedError ? false : interval),
  });
  const recordsSummaryQuery = useQuery({
    ...definitions.summary,
    enabled: authorized && tab === "records",
    refetchInterval: (query) => (query.state.error instanceof UnauthorizedError ? false : interval),
  });
  const activeQuery = tab === "records" ? recordsQuery : tab === "overview" ? summaryQuery : null;
  const error =
    authQuery.error ??
    (tab === "records" ? (optionsQuery.error ?? recordsSummaryQuery.error) : null) ??
    activeQuery?.error ??
    (tab === "overview" && dimension !== "model" ? dimensionQuery.error : null);
  const unauthorized = error instanceof UnauthorizedError || rejectedKey === keyFingerprint(key);
  const loading = Boolean(key) && !error && (authQuery.isPending || (summaryQuery.isPending && !summaryQuery.data));
  const recordsLoading =
    Boolean(key) && !error && (authQuery.isPending || (recordsQuery.isPending && !recordsQuery.data));
  const refreshing = recordsQuery.isFetching && Boolean(recordsQuery.data);
  const isFetching =
    authQuery.isFetching ||
    (tab === "records" && optionsQuery.isFetching) ||
    (tab === "records" && recordsSummaryQuery.isFetching) ||
    activeQuery?.isFetching ||
    (tab === "overview" && dimension !== "model" && dimensionQuery.isFetching);
  const summary = authorized ? (summaryQuery.data ?? null) : null;
  const records = authorized ? (recordsQuery.data ?? null) : null;
  const options = (authorized ? optionsQuery.data : undefined) ?? {
    models: [],
    providers: [],
    api_keys: [],
    auths: [],
    account_ids: [],
    failure_status_codes: [],
  };
  const empty = !summaryQuery.isPlaceholderData && summary !== null && summary.total_requests === 0;
  const hasCustomTime = tab === "records" && Boolean(filters.startTime || filters.endTime);

  const changeFilters = useCallback((next: RecordsFilters) => {
    setFilters(next);
    setPage(1);
  }, []);

  const refresh = async () => {
    if (!key) return;
    const epoch = authEpoch.current;
    const stillCurrent = () => epoch === authEpoch.current && currentSelection.current === selection;
    // 作者：long。等待中的刷新绑定原身份和页面选择；用户换密钥、日期或维度后不再续发旧操作的请求。
    await queryClient.fetchQuery({ ...definitions.stats, staleTime: 0 });
    if (!stillCurrent()) return;
    if (rejectedKey === keyFingerprint(key)) {
      await queryClient.resetQueries({
        queryKey: ["usage", keyFingerprint(key)],
        predicate: (query) => query.queryKey[2] !== "stats",
      });
      if (!stillCurrent()) return;
      setRejectedKey(null);
    }
    if (tab === "overview") {
      await queryClient.fetchQuery({
        ...usageQueryOptions(key, range, EMPTY_FILTERS, 1, pageSize, rejectCurrentKey, true).summary,
        staleTime: 0,
      });
      if (stillCurrent() && dimension !== "model") {
        await queryClient.fetchQuery({
          ...dimensionQueryOptions(key, range, EMPTY_FILTERS, dimension, rejectCurrentKey),
          staleTime: 0,
        });
      }
    } else if (tab === "records") {
      await Promise.all([
        queryClient.fetchQuery({ ...definitions.options, staleTime: 0 }),
        queryClient.fetchQuery({ ...definitions.records, staleTime: 0 }),
        queryClient.fetchQuery({ ...definitions.summary, staleTime: 0 }),
      ]);
    }
  };

  const saveKey = async (next: string) => {
    const value = next.trim();
    const epoch = ++authEpoch.current;
    currentKey.current = value;
    const stillCurrent = () => epoch === authEpoch.current && currentKey.current === value;
    setSavingKey(true);
    // 作者：long。保存相同密钥也显式重验；只有这次探针成功才能收起输入框，不能借用旧占位数据。
    try {
      setKey(value);
      const definition = usageQueryOptions(value, range, filters, page, pageSize).stats;
      await queryClient.fetchQuery({ ...definition, staleTime: 0 });
      if (!stillCurrent()) return;
      if (rejectedKey === keyFingerprint(value)) {
        await queryClient.resetQueries({
          queryKey: ["usage", keyFingerprint(value)],
          predicate: (query) => query.queryKey[2] !== "stats",
        });
        if (!stillCurrent()) return;
        setRejectedKey(null);
      }
      if (stillCurrent()) setKeyDialogOpen(false);
    } catch {
      // 错误保留在 stats query，输入框继续显示，便于用户修正或重试。
    } finally {
      if (stillCurrent()) setSavingKey(false);
    }
  };

  return (
    <main className="cpa-page">
      {unauthorized && (
        <Alert variant="destructive">
          <AlertTriangle />
          <AlertTitle>{t("dashboard.key.invalid")}</AlertTitle>
          <AlertDescription>
            <Button variant="outline" size="xs" onClick={() => setKeyDialogOpen(true)}>
              {t("dashboard.key.action")}
            </Button>
          </AlertDescription>
        </Alert>
      )}

      {error && !unauthorized && (
        <Alert variant="destructive">
          <AlertTriangle />
          <AlertTitle>{t("dashboard.load_failed", { message: (error as Error).message })}</AlertTitle>
        </Alert>
      )}

      {!key && (
        <Alert>
          <KeyRound />
          <AlertTitle>{t("auth.title")}</AlertTitle>
          <AlertDescription>
            <p>{t("auth.desc")}</p>
            <Button size="xs" className="mt-2" onClick={() => setKeyDialogOpen(true)}>
              {t("dashboard.key.submit")}
            </Button>
          </AlertDescription>
        </Alert>
      )}

      <Tabs value={tab} onValueChange={(value) => setTab(value as TabKey)} className="gap-5">
        <TabsList
          variant="line"
          aria-label={t("dashboard.navigation")}
          className="w-full justify-start border-b group-data-horizontal/tabs:h-11"
        >
          <TabsTrigger value="records">{t("dashboard.tabs.records")}</TabsTrigger>
          <TabsTrigger value="overview">{t("dashboard.tabs.overview")}</TabsTrigger>
        </TabsList>
        <div className="cpa-toolbar justify-start">
          <div className="flex flex-wrap items-center gap-3">
            {/* 作者：long。时间筛选独立于主页签，视觉层级与 CPA 工作台保持一致。 */}
            <Tabs
              value={hasCustomTime ? null : range}
              onValueChange={(value) => {
                if (!value) return;
                setRange(value as TimeRange);
                // 作者：long。选择预设时清除明细自定义边界，避免界面显示今日却继续使用上一次的自定义时间。
                if (hasCustomTime) setFilters((current) => ({ ...current, startTime: "", endTime: "" }));
                setPage(1);
              }}
              className="shrink-0 gap-0"
            >
              <TabsList aria-label={t("dashboard.range.label")}>
                {RANGE_OPTIONS.map((value) => (
                  <TabsTrigger key={value} value={value} className="h-8 px-3">
                    {t(`dashboard.range.${value}`)}
                  </TabsTrigger>
                ))}
              </TabsList>
            </Tabs>

            <Select
              items={REFRESH_OPTIONS.map((option) => ({ value: option.value, label: t(option.labelKey) }))}
              value={autoRefresh}
              onValueChange={(value) => setAutoRefresh(String(value))}
            >
              <SelectTrigger size="sm" className="w-36" aria-label={t("dashboard.auto_refresh.label")}>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {REFRESH_OPTIONS.map((option) => (
                  <SelectItem key={option.value} value={option.value}>
                    {t(option.labelKey)}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>

            <Button
              variant="default"
              size="sm"
              className="gap-1.5 rounded-full px-4"
              onClick={() => void refresh().catch(() => {})}
              disabled={!key || isFetching}
            >
              <RefreshCw className={cn(isFetching && "animate-spin")} />
              {t("common.refresh")}
            </Button>

            <Tooltip>
              <TooltipTrigger
                render={
                  <Button
                    variant="ghost"
                    size="sm"
                    className="gap-1.5 text-muted-foreground"
                    onClick={() => setKeyDialogOpen(true)}
                  />
                }
              >
                <span
                  className={cn(
                    "size-1.5 rounded-full",
                    key ? (unauthorized ? "bg-destructive" : "bg-success") : "bg-muted-foreground",
                  )}
                />
                <KeyRound className="size-3.5" />
                {t("dashboard.key.action")}
              </TooltipTrigger>
              <TooltipContent>
                {key
                  ? `${t("dashboard.key.status_connected")} · ${t("dashboard.key.source_label", {
                      source: t(`dashboard.key.source.${source}`),
                    })}`
                  : t("dashboard.key.status_missing")}
              </TooltipContent>
            </Tooltip>
            <PricingSource pricing={pricing} providers={options.providers ?? []} />
          </div>
        </div>

        <TabsContent value="overview" className="space-y-4">
          {!loading && empty && (
            <Alert>
              <ChartColumn />
              <AlertTitle>{t("dashboard.empty.title")}</AlertTitle>
              <AlertDescription>{t("dashboard.empty.desc")}</AlertDescription>
            </Alert>
          )}
          <OverviewSummary
            summary={summary}
            loading={loading || summaryQuery.isPlaceholderData}
            pricing={pricing}
            range={range}
            dimension={dimension}
            onDimensionChange={setDimension}
            dimensionGroups={authorized ? (dimensionQuery.data?.groups ?? []) : []}
            dimensionLoading={dimensionEnabled && dimensionQuery.isPending}
          />
        </TabsContent>

        <TabsContent value="records">
          <RecordsTab
            // 作者：long。时间切换时不让旧区间的明细或汇总充当新结果，避免用户误清理。
            data={recordsQuery.isPlaceholderData ? null : records}
            summary={authorized && !recordsSummaryQuery.isPlaceholderData ? (recordsSummaryQuery.data ?? null) : null}
            loading={recordsLoading || recordsQuery.isPlaceholderData}
            refreshing={refreshing}
            options={options}
            apiKey={key}
            range={range}
            filters={filters}
            onFiltersChange={changeFilters}
            page={page}
            onPageChange={setPage}
            pageSize={pageSize}
            onPageSizeChange={(size) => {
              setPageSize(size);
              setPage(1);
            }}
            pageSizeOptions={PAGE_SIZE_OPTIONS}
            pricing={pricing}
          />
        </TabsContent>
      </Tabs>

      <footer className="flex flex-wrap items-center justify-between gap-2 border-t pt-3 text-xs text-muted-foreground">
        <span>{t("pricing.cost_is_estimate")}</span>
        {summary?.updated_at && (
          <span>{t("dashboard.snapshot_at", { time: new Date(summary.updated_at).toLocaleTimeString() })}</span>
        )}
        {summary && <span>{t("records.count", { count: formatNumber(summary.total_requests) })}</span>}
      </footer>

      <KeyDialog
        open={keyDialogOpen}
        onOpenChange={(open) => {
          setKeyDialogOpen(open);
        }}
        hasKey={Boolean(key)}
        source={source}
        error={unauthorized ? t("dashboard.key.invalid") : (error?.message ?? "")}
        onSave={(next) => {
          if (!savingKey) void saveKey(next);
        }}
        onClear={() => {
          // 作者：long。撤销旧身份缓存后重新探针，面板回落到相同字符串也不能复用旧的认证结果。
          authEpoch.current++;
          void queryClient.cancelQueries({ queryKey: ["usage", keyFingerprint(key)] });
          queryClient.removeQueries({ queryKey: ["usage", keyFingerprint(key)] });
          setRejectedKey(null);
          clear();
          setSavingKey(false);
          setKeyDialogOpen(false);
        }}
      />
    </main>
  );
}
