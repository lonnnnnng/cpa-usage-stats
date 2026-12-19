import { queryOptions } from "@tanstack/react-query";
import type { DimensionData, RecordsFilters } from "../types/index.ts";
import {
  fetchDashboard,
  fetchDimension,
  fetchOptions,
  fetchRecords,
  fetchStats,
  keyFingerprint,
  UnauthorizedError,
} from "./api.ts";

// 作者：long。业务接口的401也撤销会话门控，防止用户切筛选后继续提交已失效密钥。
async function authorizedRequest<T>(request: () => Promise<T>, onUnauthorized?: () => void): Promise<T> {
  try {
    return await request();
  } catch (error) {
    if (error instanceof UnauthorizedError) onUnauthorized?.();
    throw error;
  }
}

// 作者：long。共享前缀让清理记录后的失效仍覆盖全部用量缓存；分页只参与明细键。
export function usageQueryOptions(
  key: string,
  range: string,
  filters: RecordsFilters,
  page: number,
  pageSize: number,
  onUnauthorized?: () => void,
  refresh = false,
) {
  const prefix = ["usage", keyFingerprint(key)] as const;
  const shared = {
    ...filters,
    range,
    failed: filters.status === "all" ? undefined : filters.status === "failed" ? "true" : "false",
    statusCode: filters.statusCode,
  };
  const retry = (count: number, error: Error) => !(error instanceof UnauthorizedError) && count < 1;
  // 作者：long。仅相同密钥下切筛选/分页保留旧结果，换密钥不能展示前一个密钥的数据。
  const sameKey = <T>(data: T | undefined, previous: { queryKey: readonly unknown[] } | undefined) =>
    previous?.queryKey[1] === prefix[1] ? data : undefined;
  return {
    stats: queryOptions({
      queryKey: [...prefix, "stats"],
      queryFn: ({ signal }) => fetchStats(key, signal),
      staleTime: 0,
      refetchOnReconnect: false,
      retry: false,
      retryOnMount: false,
    }),
    options: queryOptions({
      queryKey: [...prefix, "options"],
      queryFn: ({ signal }) => authorizedRequest(() => fetchOptions(key, signal), onUnauthorized),
      staleTime: 60_000,
      retry: false,
      retryOnMount: false,
    }),
    summary: queryOptions({
      queryKey: [...prefix, "summary", "dashboard", range, filters],
      queryFn: ({ signal }) => authorizedRequest(() => fetchDashboard(key, shared, signal, refresh), onUnauthorized),
      placeholderData: sameKey,
      retry,
    }),
    records: queryOptions({
      queryKey: [...prefix, "records", range, filters, page, pageSize],
      queryFn: ({ signal }) =>
        authorizedRequest(() => fetchRecords(key, shared, page, pageSize, signal), onUnauthorized),
      placeholderData: sameKey,
      retry,
    }),
    storageKey: [...prefix, "storage"],
  };
}

// 作者：long。未选择的维度不发请求，也不借用另一维度或另一密钥的占位结果。
export function dimensionQueryOptions(
  key: string,
  range: string,
  filters: RecordsFilters,
  dimension: DimensionData["dimension"],
  onUnauthorized?: () => void,
) {
  return queryOptions({
    queryKey: ["usage", keyFingerprint(key), "dimension", range, filters, dimension],
    queryFn: ({ signal }) =>
      authorizedRequest(
        () =>
          fetchDimension(
            key,
            {
              ...filters,
              range,
              failed: filters.status === "all" ? undefined : filters.status === "failed" ? "true" : "false",
            },
            dimension,
            signal,
          ),
        onUnauthorized,
      ),
    retry: (count, error) => !(error instanceof UnauthorizedError) && count < 1,
  });
}
