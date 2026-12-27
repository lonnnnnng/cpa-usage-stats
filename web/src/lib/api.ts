import type {
  DashboardData,
  DimensionData,
  OptionsResponse,
  OverviewData,
  RecordListResponse,
  RuntimeStats,
  StorageCleanupRange,
  StorageCleanupResponse,
  StorageStats,
  SummaryData,
} from "@/types";
import { resolveApiBase } from "./auth.ts";

const API_BASE = "/v0/management/plugins/cpa-usage-stats";

/** 401：密钥缺失或无效 */
export class UnauthorizedError extends Error {
  constructor() {
    super("management key required");
    this.name = "UnauthorizedError";
  }
}

export interface ApiFilters {
  range: string;
  model: string;
  provider: string;
  baseUrl?: string;
  apiKey: string;
  source?: string;
  authId: string;
  accountId?: string;
  sessionId: string;
  traceId?: string;
  selectionId?: string;
  failed?: string;
  statusCode?: string;
  keyword?: string;
  startTime?: string;
  endTime?: string;
}

async function request<T>(
  key: string,
  path: string,
  params: Record<string, string>,
  method = "GET",
  signal?: AbortSignal,
): Promise<T> {
  // 没有密钥就不发请求：CPA 会把无鉴权请求计入认证失败次数，连续 5 次会封禁该 IP
  if (!key) throw new UnauthorizedError();

  const query = new URLSearchParams(Object.entries(params).filter(([, value]) => value !== ""));
  const suffix = query.toString() ? `?${query}` : "";
  const res = await fetch(`${resolveApiBase()}${API_BASE}${path}${suffix}`, {
    method,
    signal,
    headers: { Authorization: `Bearer ${key}` },
    // 作者：long。管理接口只允许同源直达，部署层的跳转也不能携带管理密钥继续请求。
    mode: "same-origin",
    credentials: "same-origin",
    redirect: "error",
  });

  if (res.status === 401) throw new UnauthorizedError();
  if (!res.ok) {
    let message = `HTTP ${res.status}`;
    try {
      const body = (await res.json()) as { message?: string };
      if (body.message) message = body.message;
    } catch {
      // 非 JSON 错误体，保留 HTTP 状态
    }
    throw new Error(message);
  }
  return (await res.json()) as T;
}

function filterParams(filters: ApiFilters): Record<string, string> {
  return {
    range: filters.range,
    model: filters.model,
    provider: filters.provider,
    base_url: filters.baseUrl ?? "",
    api_key: filters.apiKey,
    source: filters.source ?? "",
    auth_id: filters.authId,
    account_id: filters.accountId ?? "",
    session_id: filters.sessionId,
    trace_id: filters.traceId ?? "",
    selection_id: filters.selectionId ?? "",
    failed: filters.failed ?? "",
    status_code: filters.statusCode ?? "",
    keyword: filters.keyword?.trim() ?? "",
    start_time: filters.startTime ?? "",
    end_time: filters.endTime ?? "",
  };
}

export function fetchSummary(key: string, filters: ApiFilters, signal?: AbortSignal): Promise<SummaryData> {
  return request<SummaryData>(key, "/summary", filterParams(filters), "GET", signal);
}

// 作者：long。概览保留图表所需的五维数据，关联明细只在完整汇总中生成。
export function fetchOverview(key: string, filters: ApiFilters, signal?: AbortSignal): Promise<OverviewData> {
  return request<OverviewData>(key, "/summary", { ...filterParams(filters), view: "overview" }, "GET", signal);
}

// 作者：long。首页只请求核心数据，维度切换仍取得完整分组，保留每种排行的排序和计价能力。
export function fetchDashboard(
  key: string,
  filters: ApiFilters,
  signal?: AbortSignal,
  refresh = false,
): Promise<DashboardData> {
  return request<DashboardData>(
    key,
    "/summary",
    { ...filterParams(filters), view: "dashboard", refresh: refresh ? "true" : "" },
    "GET",
    signal,
  );
}

export function fetchDimension(
  key: string,
  filters: ApiFilters,
  dimension: DimensionData["dimension"],
  signal?: AbortSignal,
): Promise<DimensionData> {
  return request<DimensionData>(
    key,
    "/summary",
    { ...filterParams(filters), view: "dimension", dimension },
    "GET",
    signal,
  );
}

export function fetchRecords(
  key: string,
  filters: ApiFilters,
  page: number,
  pageSize: number,
  signal?: AbortSignal,
): Promise<RecordListResponse> {
  return request<RecordListResponse>(
    key,
    "/records",
    {
      ...filterParams(filters),
      page: String(page),
      page_size: String(pageSize),
    },
    "GET",
    signal,
  );
}

export function fetchOptions(key: string, signal?: AbortSignal): Promise<OptionsResponse> {
  return request<OptionsResponse>(key, "/options", {}, "GET", signal);
}

export function fetchStats(key: string, signal?: AbortSignal): Promise<RuntimeStats> {
  return request<RuntimeStats>(key, "/stats", {}, "GET", signal);
}

export function fetchStorage(key: string, signal?: AbortSignal): Promise<StorageStats> {
  return request<StorageStats>(key, "/storage", {}, "GET", signal);
}

/** 执行 VACUUM 回收空闲页，返回回收后的最新占用。 */
export function reclaimStorage(key: string): Promise<StorageStats> {
  return request<StorageStats>(key, "/storage/reclaim", {}, "POST");
}

/** 删除指定时间范围的用量记录并压缩数据库。 */
export function clearStorage(key: string, range: StorageCleanupRange): Promise<StorageCleanupResponse> {
  return request<StorageCleanupResponse>(key, "/storage/clear", { range }, "POST");
}

/** 删除当前明细筛选条件命中的全部记录，并回收数据库空闲页。 */
export function clearRecords(key: string, filters: ApiFilters): Promise<StorageCleanupResponse> {
  return request<StorageCleanupResponse>(key, "/records/clear", filterParams(filters), "POST");
}

/**
 * 查询缓存按密钥分域：密钥变了缓存不能复用，但也不能把密钥本身写进
 * queryKey（会被 devtools/缓存序列化）。这里只留一个稳定的短指纹。
 */
export function keyFingerprint(key: string): string {
  let hash = 0x811c9dc5;
  for (let i = 0; i < key.length; i++) {
    hash ^= key.charCodeAt(i);
    hash = Math.imul(hash, 0x01000193) >>> 0;
  }
  return hash.toString(16);
}
