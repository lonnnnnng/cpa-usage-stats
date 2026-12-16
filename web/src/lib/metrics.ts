import type { GroupStat, StoredRecord } from "@/types";

/** 维度分布可切换的排行指标；走势固定显示 Token 和请求。 */
export type UsageMetric = "tokens" | "cost" | "requests" | "speed" | "latency";

export const USAGE_METRICS: UsageMetric[] = ["tokens", "cost", "requests", "speed", "latency"];

/** 可参与维度分布的聚合维度。 */
export type UsageDimension = "model" | "provider" | "session" | "auth" | "key";

export const USAGE_DIMENSIONS: UsageDimension[] = ["model", "provider", "session", "auth", "key"];

export const DIMENSION_LABEL_KEY: Record<UsageDimension, string> = {
  model: "usage_chart.dim_model",
  provider: "usage_chart.dim_provider",
  session: "usage_chart.dim_session",
  auth: "usage_chart.dim_auth",
  key: "usage_chart.dim_key",
};

/** 速度分档：越快越绿，慢到影响体验才转黄/红 */
export function speedTone(speed: number | null): "success" | "warning" | "danger" | "muted" {
  if (speed === null || speed <= 0) return "muted";
  if (speed >= 40) return "success";
  if (speed >= 15) return "warning";
  return "danger";
}

/** 延迟分档：越快越绿 */
export function latencyTone(ms: number): ReturnType<typeof speedTone> {
  if (ms <= 0) return "muted";
  if (ms <= 2000) return "success";
  if (ms <= 8000) return "warning";
  return "danger";
}

/** 调用明细的耗时分档：10 秒内可接受，60 秒内需留意，其余标红。作者：long */
export function recordLatencyTone(ms: number | null): ReturnType<typeof speedTone> {
  if (ms === null || !Number.isFinite(ms) || ms <= 0) return "muted";
  if (ms < 10_000) return "success";
  if (ms < 60_000) return "warning";
  return "danger";
}

export type CacheSemantics = "subset" | "independent";

/**
 * CPA 的 OpenAI/Codex input_tokens 已包含缓存子集，Anthropic 则把未缓存、
 * 缓存读取和缓存写入分成三个桶；前端必须沿用同一口径，避免混算。作者：long
 */
export function classifyCacheSemantics(provider = "", executorType = "", source = ""): CacheSemantics {
  const value = `${provider} ${executorType} ${source}`.toLowerCase();
  return value.includes("anthropic") || value.includes("claude") ? "independent" : "subset";
}

export function cacheHitRatePercent(
  input: number,
  cacheRead: number,
  cacheCreation: number,
  provider = "",
  executorType = "",
  source = "",
): number | null {
  if (![input, cacheRead, cacheCreation].every(Number.isFinite) || input < 0 || cacheRead < 0 || cacheCreation < 0)
    return null;
  const semantics = classifyCacheSemantics(provider, executorType, source);
  const prompt = semantics === "independent" ? input + cacheRead + cacheCreation : input;
  return prompt > 0 && cacheRead <= prompt ? (cacheRead / prompt) * 100 : null;
}

/** 作者：long。缓存为输入子集时扣除读写缓存，Anthropic 独立上报未命中输入桶。 */
export function uncachedInputTokens(
  input: number,
  cacheRead: number,
  cacheCreation: number,
  provider = "",
  executorType = "",
  source = "",
): number {
  if (![input, cacheRead, cacheCreation].every(Number.isFinite) || input < 0 || cacheRead < 0 || cacheCreation < 0)
    return 0;
  if (classifyCacheSemantics(provider, executorType, source) === "independent") return input;
  return Math.max(0, input - cacheRead - cacheCreation);
}

/** 作者：long。与后端旧字段兼容规则一致，Anthropic 只写缓存时 cached_tokens 不能当作读取。 */
export function effectiveCacheRead(
  record: Pick<
    StoredRecord,
    "cache_read_tokens" | "cached_tokens" | "cache_creation_tokens" | "provider" | "executor_type" | "source"
  >,
): number {
  if (record.cache_read_tokens !== 0) return record.cache_read_tokens;
  if (
    classifyCacheSemantics(record.provider, record.executor_type, record.source) === "independent" &&
    record.cache_creation_tokens > 0
  )
    return 0;
  return record.cached_tokens;
}

type RequestTiming = Pick<StoredRecord, "latency_ms" | "ttft_ms" | "stream" | "failed" | "output_tokens">;

// 作者：long。短于三秒的明细容易受缓冲和毫秒计时误差影响，与后端汇总保持同一门槛。
const MIN_TPS_GENERATION_WINDOW_MS = 3000;

/** 作者：long。CPA 部分通道采首字节；非流式与矛盾计时不能展示成首字延迟。 */
export function recordTTFT(record: RequestTiming): number | null {
  return record.stream &&
    Number.isFinite(record.ttft_ms) &&
    Number.isFinite(record.latency_ms) &&
    record.ttft_ms > 0 &&
    record.ttft_ms <= record.latency_ms
    ? record.ttft_ms
    : null;
}

/** 作者：long。只展示至少三秒的成功流式估值；缺首字时间时不回退到端到端速度。 */
export function recordTPS(record: RequestTiming): number | null {
  const ttft = recordTTFT(record);
  if (record.failed || ttft === null || !Number.isFinite(record.output_tokens) || record.output_tokens <= 0)
    return null;
  const generationMs = record.latency_ms - ttft;
  return generationMs >= MIN_TPS_GENERATION_WINDOW_MS ? (record.output_tokens * 1000) / generationMs : null;
}

export type RequestProtocol = "anthropic_messages" | "openai_responses" | "openai_chat" | "openai_unknown" | "unknown";

/**
 * 仅根据 CPA 已提供的元数据标注协议族；请求 path 不在 usage hook 中，
 * 所以不能把它伪装成已确认的 /v1/chat/completions、/v1/responses 或 /v1/messages。作者：long
 */
export function classifyRequestProtocol(provider = "", executorType = "", source = ""): RequestProtocol {
  const value = `${provider} ${executorType} ${source}`.toLowerCase();
  if (value.includes("anthropic") || value.includes("claude")) return "anthropic_messages";
  if (value.includes("responses")) return "openai_responses";
  if (value.includes("chat/completions") || value.includes("chatcompletion")) {
    return "openai_chat";
  }
  if (value.includes("openai") || value.includes("codex")) return "openai_unknown";
  return "unknown";
}

export function toneTextClass(tone: ReturnType<typeof speedTone>): string {
  switch (tone) {
    case "success":
      return "text-success";
    case "warning":
      return "text-warning";
    case "danger":
      return "text-destructive";
    default:
      return "text-muted-foreground";
  }
}

/** 作者：long。直接使用后端与总览一致的时间加权 TPS，不再折算端到端速度。 */
export function groupSpeed(stat: GroupStat): number | null {
  return stat.tps_samples > 0 && stat.avg_output_tps > 0 ? stat.avg_output_tps : null;
}

export function groupMetricValue(stat: GroupStat, metric: UsageMetric, cost: number): number {
  switch (metric) {
    case "tokens":
      return stat.total_tokens;
    case "requests":
      return stat.requests;
    case "cost":
      return cost;
    case "latency":
      return stat.avg_latency_ms > 0 ? stat.avg_latency_ms : 0;
    default:
      return groupSpeed(stat) ?? 0;
  }
}
