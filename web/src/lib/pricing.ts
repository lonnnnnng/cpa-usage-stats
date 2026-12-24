import type { GroupStat, StoredRecord } from "@/types";
import { effectiveCacheRead } from "./metrics.ts";

/**
 * Model pricing from models.dev (https://github.com/anomalyco/models.dev)
 * with multi-tier fuzzy matching and user custom price override support.
 */

const PRICING_URL = "https://models.dev/api.json";
const CACHE_KEY = "cpa-usage-stats.pricing.v1";
const CACHE_TTL_MS = 24 * 60 * 60 * 1000;
const CUSTOM_PRICING_KEY = "cpa-usage-stats.custom-pricing.v1";
const MULTIPLIER_KEY = "cpa-usage-stats.pricing-multipliers.v1";

export interface PricingMultiplierSettings {
  defaultMultiplier: number;
  providers: Record<string, number>;
}

/** USD per 1M tokens. */
export type ModelPrice = {
  input: number;
  output: number;
  reasoning?: number;
  cacheRead?: number;
  cacheWrite?: number;
};

export type PricingTable = {
  fetchedAt: number;
  /** model id -> models.dev provider id -> price */
  models: Record<string, Record<string, ModelPrice>>;
};

export type PriceMatch = {
  /** Matched model identifier. */
  modelId: string;
  /** Provider identifier or 'custom'. */
  providerId: string;
  price: ModelPrice;
  /** Match confidence / origin. */
  matchType: "exact" | "fuzzy" | "custom";
};

/** Token buckets used for costing. */
type TokenUsage = {
  input: number;
  output: number;
  reasoning: number;
  cacheRead: number;
  cacheWrite: number;
};

type CostBreakdown = {
  uncachedTokens: number;
  uncachedCost: number;
  cacheReadTokens: number;
  cacheReadCost: number;
  cacheReadSavings: number;
  cacheWriteTokens: number;
  cacheWriteCost: number;
  outputTokens: number;
  outputCost: number;
  reasoningTokens: number;
  reasoningCost: number;
  totalCost: number;
};

type TokenSemantics = "subset" | "independent" | "separateReasoning";

const PROVIDER_HINTS: Record<string, string[]> = {
  claude: ["anthropic"],
  anthropic: ["anthropic"],
  codex: ["openai", "github-copilot"],
  openai: ["openai"],
  "openai-compatibility": ["openai"],
  gemini: ["google"],
  aistudio: ["google"],
  antigravity: ["google"],
  vertex: ["google-vertex", "google"],
  interactions: ["google"],
  xai: ["xai"],
  // 作者：long。CPA的Kimi别名对应Moonshot官方定价，避免同名模型误取其他渠道价格。
  kimi: ["moonshotai", "moonshot"],
  "kimi-ai": ["moonshotai", "moonshot"],
  meta: ["meta", "meta-llama"],
  // 作者：long。Devin 代理模型可能按原厂计费，依次匹配其自有目录与 canonical 上游价格。
  devin: ["devin", "cognition", "anthropic", "openai", "google", "moonshotai", "zhipuai", "nvidia", "deepseek", "xai"],
  // 作者：long。Copilot 代理价格优先按底层模型厂商匹配，没有厂商项时才回退到 Copilot 目录。
  copilot: ["anthropic", "openai", "google", "xai", "moonshotai", "github-copilot"],
  // 作者：long。Google AI Ultra 通过 Interactions 使用 Google 模型目录和对应 Token 计价语义。
  "google-ultra": ["google"],
  google_ultra: ["google"],
};

/** Common model shorthand aliases mapping to canonical models.dev IDs. */
const COMMON_ALIASES: Record<string, string[]> = {
  "4o": ["gpt-4o"],
  "4o-mini": ["gpt-4o-mini"],
  "gpt-4o-mini": ["gpt-4o-mini"],
  o1: ["o1"],
  "o1-mini": ["o1-mini"],
  o3: ["o3"],
  "o3-mini": ["o3-mini"],
  sonnet: ["claude-3-7-sonnet", "claude-3-5-sonnet", "claude-sonnet-4-5"],
  haiku: ["claude-3-5-haiku", "claude-3-haiku"],
  opus: ["claude-3-opus", "claude-opus-4-5"],
  flash: ["gemini-2.5-flash", "gemini-2.0-flash", "gemini-1.5-flash"],
  "flash-lite": ["gemini-2.5-flash-lite", "gemini-2.0-flash-lite"],
  pro: ["gemini-2.5-pro", "gemini-1.5-pro"],
  "deepseek-v3": ["deepseek-chat", "deepseek-v3"],
  v3: ["deepseek-chat", "deepseek-v3"],
  "deepseek-r1": ["deepseek-reasoner", "deepseek-r1"],
  r1: ["deepseek-reasoner", "deepseek-r1"],
  grok: ["grok-2", "grok-3", "grok-latest"],
};

type RawCost = {
  input?: unknown;
  output?: unknown;
  reasoning?: unknown;
  cache_read?: unknown;
  cache_write?: unknown;
};

type RawModel = { cost?: RawCost; canonical_model_id?: unknown };
type RawProvider = { models?: Record<string, RawModel> };

function numberOrUndefined(value: unknown): number | undefined {
  return typeof value === "number" && Number.isFinite(value) ? value : undefined;
}

function toPrice(cost: RawCost | undefined): ModelPrice | null {
  const input = numberOrUndefined(cost?.input);
  const output = numberOrUndefined(cost?.output);
  if (input === undefined || output === undefined) return null;
  const price: ModelPrice = { input, output };
  const reasoning = numberOrUndefined(cost?.reasoning);
  const cacheRead = numberOrUndefined(cost?.cache_read);
  const cacheWrite = numberOrUndefined(cost?.cache_write);
  if (reasoning !== undefined) price.reasoning = reasoning;
  if (cacheRead !== undefined) price.cacheRead = cacheRead;
  if (cacheWrite !== undefined) price.cacheWrite = cacheWrite;
  return price;
}

// ---------- Local Custom Pricing ----------

let customStorage: Storage | null = null;
let customSnapshot: Record<string, ModelPrice> | null = null;
let customRevision = 0;
let multiplierSnapshot: PricingMultiplierSettings | null = null;

function normalizeProviderId(provider: string): string {
  return provider.trim().toLocaleLowerCase();
}

function isValidMultiplier(value: unknown): value is number {
  return typeof value === "number" && Number.isFinite(value) && value >= 0;
}

/** 作者：long。倍率配置只保留有限非负值，损坏或不可读的存储使用 1 倍。 */
export function loadPricingMultipliers(): PricingMultiplierSettings {
  if (multiplierSnapshot) return multiplierSnapshot;
  try {
    const parsed: unknown = JSON.parse(localStorage.getItem(MULTIPLIER_KEY) ?? "null");
    if (parsed && typeof parsed === "object" && !Array.isArray(parsed)) {
      const value = parsed as { defaultMultiplier?: unknown; providers?: unknown };
      const providers: Record<string, number> = {};
      if (value.providers && typeof value.providers === "object" && !Array.isArray(value.providers)) {
        for (const [provider, multiplier] of Object.entries(value.providers)) {
          const key = normalizeProviderId(provider);
          if (key && isValidMultiplier(multiplier)) providers[key] = multiplier;
        }
      }
      multiplierSnapshot = {
        defaultMultiplier: isValidMultiplier(value.defaultMultiplier) ? value.defaultMultiplier : 1,
        providers,
      };
    } else {
      multiplierSnapshot = { defaultMultiplier: 1, providers: {} };
    }
  } catch {
    multiplierSnapshot = { defaultMultiplier: 1, providers: {} };
  }
  return multiplierSnapshot;
}

export function savePricingMultipliers(settings: PricingMultiplierSettings): void {
  const providers: Record<string, number> = {};
  for (const [provider, multiplier] of Object.entries(settings.providers)) {
    const key = normalizeProviderId(provider);
    if (key && isValidMultiplier(multiplier)) providers[key] = multiplier;
  }
  multiplierSnapshot = {
    defaultMultiplier: isValidMultiplier(settings.defaultMultiplier) ? settings.defaultMultiplier : 1,
    providers,
  };
  try {
    localStorage.setItem(MULTIPLIER_KEY, JSON.stringify(multiplierSnapshot));
  } catch {
    // 作者：long。隐私模式或存储配额限制不能中断计价，当前标签页仍沿用刚提交的设置。
  }
  customRevision++;
}

export function refreshPricingMultipliers(): void {
  multiplierSnapshot = null;
  customRevision++;
}

function providerMultiplier(provider: string): number {
  const settings = loadPricingMultipliers();
  return settings.providers[normalizeProviderId(provider)] ?? settings.defaultMultiplier;
}

// 作者：long。价格版本变化时统一失效，单次界面刷新不再为每个模型反复读取和解析同一份自定义价格。
export function invalidateCustomPricing(): void {
  customSnapshot = null;
  customRevision++;
}

function getCustomPrices(): Record<string, ModelPrice> {
  try {
    if (customStorage !== localStorage) {
      customStorage = localStorage;
      invalidateCustomPricing();
    }
    if (customSnapshot) return customSnapshot;
    const raw = localStorage.getItem(CUSTOM_PRICING_KEY);
    if (!raw) {
      customSnapshot = {};
      return customSnapshot;
    }
    const parsed: unknown = JSON.parse(raw);
    if (parsed && typeof parsed === "object" && !Array.isArray(parsed)) {
      customSnapshot = parsed as Record<string, ModelPrice>;
      return customSnapshot;
    }
  } catch {
    // 作者：long。存储权限被撤回时不能继续复用此前的自定义报价。
    if (customStorage !== null) {
      customStorage = null;
      invalidateCustomPricing();
    }
  }
  return {};
}

export function setCustomPrice(modelName: string, price: ModelPrice): void {
  const norm = modelName.trim().toLowerCase();
  if (!norm) return;
  // 作者：long。写入前重读持久值，避免另一标签页已保存而 storage 事件尚未到达时覆盖其新增模型。
  invalidateCustomPricing();
  const current = { ...getCustomPrices() };
  current[norm] = price;
  try {
    localStorage.setItem(CUSTOM_PRICING_KEY, JSON.stringify(current));
    invalidateCustomPricing();
  } catch {
    // Storage unavailable
  }
}

export function removeCustomPrice(modelName: string): void {
  const norm = modelName.trim().toLowerCase();
  if (!norm) return;
  // 作者：long。写入前重读持久值，避免另一标签页已保存而 storage 事件尚未到达时覆盖其新增模型。
  invalidateCustomPricing();
  const current = { ...getCustomPrices() };
  delete current[norm];
  try {
    localStorage.setItem(CUSTOM_PRICING_KEY, JSON.stringify(current));
    invalidateCustomPricing();
  } catch {
    // Storage unavailable
  }
}

/** 当前浏览器保存的自定义价，key 为小写模型名。 */
export function listCustomPrices(): Record<string, ModelPrice> {
  return structuredClone(getCustomPrices());
}

/**
 * 目录里已有同名模型、可以精确命中的自定义价。
 * 这些覆盖已经没用了，重置匹配时优先清掉，其余（目录没有的）保留。
 */
export function redundantCustomPriceKeys(table: PricingTable | null): string[] {
  if (!table) return [];
  return Object.keys(getCustomPrices()).filter((key) => table.models[key] !== undefined);
}

/** 批量删除自定义价；不传 keys 时清空全部。返回实际删除条数。 */
export function removeCustomPrices(keys?: string[]): number {
  // 作者：long。写入前重读持久值，避免另一标签页已保存而 storage 事件尚未到达时覆盖其新增模型。
  invalidateCustomPricing();
  const current = { ...getCustomPrices() };
  const targets = keys ?? Object.keys(current);
  let removed = 0;
  for (const key of targets) {
    const norm = key.trim().toLowerCase();
    if (norm in current) {
      delete current[norm];
      removed += 1;
    }
  }
  if (removed === 0) return 0;
  try {
    localStorage.setItem(CUSTOM_PRICING_KEY, JSON.stringify(current));
    invalidateCustomPricing();
  } catch {
    // Storage unavailable
  }
  return removed;
}

// ---------- models.dev Catalog ----------

/** Reduces the models.dev catalog to the price map the dashboard needs. */
function buildPricingTable(catalog: unknown, fetchedAt = Date.now()): PricingTable {
  const models: Record<string, Record<string, ModelPrice>> = {};
  if (!catalog || typeof catalog !== "object") return { fetchedAt, models };

  const add = (key: string, providerId: string, price: ModelPrice) => {
    const id = key.trim().toLowerCase();
    if (!id) return;
    if (!models[id]) models[id] = {};
    models[id][providerId] = price;
  };

  for (const [providerId, provider] of Object.entries(catalog as Record<string, RawProvider>)) {
    for (const [modelId, model] of Object.entries(provider?.models ?? {})) {
      const price = toPrice(model?.cost);
      if (!price) continue;
      add(modelId, providerId, price);
      const canonical = model?.canonical_model_id;
      if (typeof canonical === "string") {
        const short = canonical.slice(canonical.lastIndexOf("/") + 1);
        if (short && short !== modelId) add(short, providerId, price);
      }
    }
  }
  return { fetchedAt, models };
}

function readCache(): PricingTable | null {
  try {
    const raw = localStorage.getItem(CACHE_KEY);
    if (!raw) return null;
    const parsed: unknown = JSON.parse(raw);
    if (!parsed || typeof parsed !== "object") return null;
    const record = parsed as Partial<PricingTable>;
    if (typeof record.fetchedAt !== "number" || !record.models) return null;
    return { fetchedAt: record.fetchedAt, models: record.models };
  } catch {
    return null;
  }
}

function writeCache(table: PricingTable) {
  try {
    localStorage.setItem(CACHE_KEY, JSON.stringify(table));
  } catch {
    // Storage full or unavailable
  }
}

/**
 * Loads the price table, preferring a fresh cache entry. Returns the stale
 * cache when the network call fails so the dashboard keeps working offline.
 */
export async function loadPricing(force = false): Promise<PricingTable> {
  const cached = readCache();
  if (!force && cached && Date.now() - cached.fetchedAt < CACHE_TTL_MS) return cached;

  try {
    const res = await fetch(PRICING_URL, {
      headers: { Accept: "application/json" },
      signal: AbortSignal.timeout(30_000),
    });
    if (!res.ok) throw new Error(`models.dev HTTP ${res.status}`);
    const table = buildPricingTable(await res.json());
    if (Object.keys(table.models).length === 0) throw new Error("models.dev 返回了空的价格表");
    writeCache(table);
    return table;
  } catch (err) {
    if (cached) return cached;
    throw err;
  }
}

// ---------- Matching Engine ----------

/** Generates candidate lookup keys for fuzzy matching. */
function lookupCandidates(value: string): {
  exact: string[];
  derived: string[];
  aliases: string[];
} {
  const base = value.trim().toLowerCase().replace(/\s+/g, "");
  if (!base) return { exact: [], derived: [], aliases: [] };

  const exact = [base];
  const derivedSet = new Set<string>();
  const addDerived = (candidate: string) => {
    if (candidate && candidate !== base) derivedSet.add(candidate);
  };

  const withoutPrefix = base.includes("/") ? base.slice(base.indexOf("/") + 1) : "";
  if (withoutPrefix) {
    addDerived(withoutPrefix);
  }

  const baseVariants = [base, withoutPrefix].filter(Boolean);
  for (const v of baseVariants) {
    // Strip date suffixes like -20250929
    addDerived(v.replace(/[-_.:]?\d{8}$/, ""));
    // Strip version tags like -v1, -v1.2
    addDerived(v.replace(/[-_.:]?v?\d{1,3}(\.\d+)*$/, ""));
    // Strip common preview/latest tags
    addDerived(v.replace(/[-_.]?(latest|preview|beta|exp|experimental|chat|instruct)$/, ""));
    // Convert dots to dashes (e.g. 3.5 -> 3-5) and vice versa
    if (v.includes(".")) addDerived(v.replace(/\./g, "-"));
    if (v.includes("-")) addDerived(v.replace(/-/g, "."));
  }

  // Common shorthand aliases
  const aliasList = COMMON_ALIASES[base] ?? COMMON_ALIASES[withoutPrefix] ?? [];

  return { exact, derived: [...derivedSet], aliases: aliasList };
}

function providerCandidates(provider: string | undefined): string[] {
  const raw = (provider ?? "").trim().toLowerCase();
  if (!raw) return [];
  const hints = PROVIDER_HINTS[raw] ?? [];
  return [...new Set([...hints, raw])];
}

function pickPrice(
  providers: Record<string, ModelPrice>,
  hints: string[],
): { providerId: string; price: ModelPrice } | null {
  for (const hint of hints) {
    const price = providers[hint];
    if (price) return { providerId: hint, price };
  }
  const fallback = Object.entries(providers)[0];
  return fallback ? { providerId: fallback[0], price: fallback[1] } : null;
}

/** Resolves a record/group to an exact, fuzzy, or custom price entry. */
type PriceReference = { model?: string; responseModel?: string; alias?: string; provider?: string };
type MatchCache = { revision: number; values: Map<string, PriceMatch | null> };
const matchCaches = new WeakMap<PricingTable, MatchCache>();
let nullMatchCache: MatchCache = { revision: -1, values: new Map() };

export function priceFor(table: PricingTable | null, ref: PriceReference): PriceMatch | null {
  const customPrices = getCustomPrices();
  let cache = table ? matchCaches.get(table) : nullMatchCache;
  if (!cache || cache.revision !== customRevision) {
    cache = { revision: customRevision, values: new Map() };
    if (table) matchCaches.set(table, cache);
    else nullMatchCache = cache;
  }
  const key = JSON.stringify([ref.model, ref.responseModel, ref.alias, ref.provider]);
  if (cache.values.has(key)) return cache.values.get(key) ?? null;
  const match = resolvePrice(table, ref, customPrices);
  if (cache.values.size >= 512) cache.values.clear();
  cache.values.set(key, match);
  return match;
}

function resolvePrice(
  table: PricingTable | null,
  ref: PriceReference,
  customPrices: Record<string, ModelPrice>,
): PriceMatch | null {
  // 1. Check custom price overrides first
  for (const raw of [ref.responseModel, ref.model, ref.alias]) {
    const value = (raw ?? "").trim().toLowerCase();
    if (!value) continue;
    if (customPrices[value]) {
      return {
        modelId: value,
        providerId: "custom",
        price: customPrices[value],
        matchType: "custom",
      };
    }
    const clean = value.includes("/") ? value.slice(value.indexOf("/") + 1) : "";
    if (clean && customPrices[clean]) {
      return {
        modelId: clean,
        providerId: "custom",
        price: customPrices[clean],
        matchType: "custom",
      };
    }
  }

  if (!table) return null;
  const hints = providerCandidates(ref.provider);

  // 2. Exact match check
  for (const raw of [ref.responseModel, ref.model, ref.alias]) {
    const value = (raw ?? "").trim();
    if (!value) continue;
    const { exact } = lookupCandidates(value);
    for (const key of exact) {
      const providers = table.models[key];
      if (providers) {
        const picked = pickPrice(providers, hints);
        if (picked)
          return {
            modelId: key,
            providerId: picked.providerId,
            price: picked.price,
            matchType: "exact",
          };
      }
    }
  }

  // 3. Derived fuzzy match (punctuation, date/tag stripping)
  for (const raw of [ref.responseModel, ref.model, ref.alias]) {
    const value = (raw ?? "").trim();
    if (!value) continue;
    const { derived } = lookupCandidates(value);
    for (const key of derived) {
      const providers = table.models[key];
      if (providers) {
        const picked = pickPrice(providers, hints);
        if (picked)
          return {
            modelId: key,
            providerId: picked.providerId,
            price: picked.price,
            matchType: "fuzzy",
          };
      }
    }
  }

  // 4. Shorthand alias match
  for (const raw of [ref.responseModel, ref.model, ref.alias]) {
    const value = (raw ?? "").trim();
    if (!value) continue;
    const { aliases } = lookupCandidates(value);
    for (const targetId of aliases) {
      const providers = table.models[targetId];
      if (providers) {
        const picked = pickPrice(providers, hints);
        if (picked)
          return {
            modelId: targetId,
            providerId: picked.providerId,
            price: picked.price,
            matchType: "fuzzy",
          };
      }
    }
  }

  return null;
}

// ---------- Similar Model Suggestions ----------

/** 归一化：小写、去掉渠道前缀，分隔符统一成 '-'。 */
function normalizeName(value: string): string {
  return value
    .trim()
    .toLowerCase()
    .replace(/^.*\//, "")
    .replace(/[._:\s]+/g, "-")
    .replace(/-+/g, "-")
    .replace(/^-|-$/g, "");
}

function nameTokens(value: string): string[] {
  const normalized = normalizeName(value);
  return normalized ? normalized.split("-") : [];
}

/** Token重合度 + 共同前缀长度，额外后缀（推理强度、日期等）不会拉低太多分。 */
function nameSimilarity(a: string[], b: string[]): number {
  const left = new Set(a);
  const right = new Set(b);
  let shared = 0;
  for (const token of left) if (right.has(token)) shared += 1;
  let prefix = 0;
  while (prefix < a.length && prefix < b.length && a[prefix] === b[prefix]) prefix += 1;
  return shared / (left.size + right.size - shared) + Math.min(prefix, 3) * 0.15;
}

export type PriceSuggestion = {
  /** models.dev 中的模型名，仅用于展示。 */
  modelId: string;
  price: ModelPrice;
};

const SUGGESTION_COUNT = 4;
const SUGGESTION_MIN_SCORE = 0.45;

/** 为缺价模型挑几个目录里最相近的模型，供用户点选后复用其单价。 */
export function suggestPrices(
  table: PricingTable | null,
  ref: { model: string; provider?: string },
  limit = SUGGESTION_COUNT,
): PriceSuggestion[] {
  if (!table) return [];
  const target = nameTokens(ref.model);
  if (target.length === 0) return [];

  const hints = providerCandidates(ref.provider);
  const best = new Map<string, { modelId: string; price: ModelPrice; score: number; hinted: boolean }>();

  for (const [modelId, providers] of Object.entries(table.models)) {
    const picked = pickPrice(providers, hints);
    if (!picked) continue;
    const score = nameSimilarity(target, nameTokens(modelId));
    if (score < SUGGESTION_MIN_SCORE) continue;

    const hinted = hints.includes(picked.providerId);
    const key = normalizeName(modelId);
    const current = best.get(key);
    // 同一模型的不同渠道别名只保留一条：优先本渠道价，其次更短的 ID。
    if (
      !current ||
      (hinted && !current.hinted) ||
      (hinted === current.hinted &&
        (score > current.score || (score === current.score && modelId.length < current.modelId.length)))
    ) {
      best.set(key, { modelId, price: picked.price, score, hinted });
    }
  }

  return [...best.values()]
    .sort((a, b) => b.score - a.score || a.modelId.localeCompare(b.modelId))
    .slice(0, limit)
    .map(({ modelId, price }) => ({ modelId, price }));
}

// ---------- Cost Calculations ----------

function tokenSemantics(provider: string | undefined, model?: string): TokenSemantics {
  const value = (provider ?? "").trim().toLowerCase();
  if (value.startsWith("openai-compat") || value.includes("openaicompat")) return "subset";
  if (value.includes("claude") || value.includes("anthropic")) return "independent";
  // 作者：long。Copilot 的 Claude 缓存独立计量，OpenAI 兼容模型则包含在输入 Token 中。
  if (value === "copilot") {
    const bareModel = (model ?? "").trim().toLowerCase().replace(/^.*\//, "");
    return bareModel.startsWith("claude-") ? "independent" : "subset";
  }
  // 作者：long。Interactions 的 reasoning tokens 按独立输出项计价，不从输入 Token 中扣减。
  for (const marker of ["gemini", "aistudio", "antigravity", "google-ultra", "google_ultra", "vertex", "interaction"]) {
    if (value.includes(marker)) return "separateReasoning";
  }
  return "subset";
}

function perMillion(tokens: number, pricePerMillion: number): number {
  return (tokens / 1_000_000) * pricePerMillion;
}

function calculateBreakdown(price: ModelPrice, usage: TokenUsage, semantics: TokenSemantics): CostBreakdown {
  const cacheInsideInput = semantics !== "independent";
  const uncachedTokens = cacheInsideInput ? Math.max(0, usage.input - usage.cacheRead - usage.cacheWrite) : usage.input;
  const reasoningTokens = semantics === "separateReasoning" ? usage.reasoning : 0;

  const uncachedCost = perMillion(uncachedTokens, price.input);
  const cacheReadPrice = price.cacheRead ?? price.input;
  const cacheReadCost = perMillion(usage.cacheRead, cacheReadPrice);
  const cacheReadSavings = Math.max(0, perMillion(usage.cacheRead, price.input) - cacheReadCost);
  const cacheWriteCost = perMillion(usage.cacheWrite, price.cacheWrite ?? price.input);
  const outputCost = perMillion(usage.output, price.output);
  const reasoningCost = perMillion(reasoningTokens, price.reasoning ?? price.output);
  const totalCost = uncachedCost + cacheReadCost + cacheWriteCost + outputCost + reasoningCost;

  return {
    uncachedTokens,
    uncachedCost,
    cacheReadTokens: usage.cacheRead,
    cacheReadCost,
    cacheReadSavings,
    cacheWriteTokens: usage.cacheWrite,
    cacheWriteCost,
    outputTokens: usage.output,
    outputCost,
    reasoningTokens,
    reasoningCost,
    totalCost,
  };
}

function usageOfRecord(record: StoredRecord): TokenUsage {
  return {
    input: record.input_tokens,
    output: record.output_tokens,
    reasoning: record.reasoning_tokens,
    cacheRead: effectiveCacheRead(record),
    cacheWrite: record.cache_creation_tokens,
  };
}

function usageOfGroup(group: GroupStat): TokenUsage {
  return {
    input: group.input_tokens,
    output: group.output_tokens,
    reasoning: group.reasoning_tokens,
    cacheRead: group.cache_read_tokens,
    cacheWrite: group.cache_creation_tokens,
  };
}

export type RecordCost = {
  match: PriceMatch;
  cost: number;
  multiplier: number;
  breakdown: CostBreakdown;
};

/** Estimated cost of a single stored record, or null when no price is known. */
export function recordCost(table: PricingTable | null, record: StoredRecord): RecordCost | null {
  const match = priceFor(table, {
    model: record.model,
    responseModel: record.response_model,
    alias: record.alias,
    provider: record.provider,
  });
  if (!match) return null;
  const semantics = tokenSemantics(record.provider, record.response_model || record.model || record.alias);
  const usage = usageOfRecord(record);
  const multiplier = providerMultiplier(record.provider);
  const breakdown = calculateBreakdown(match.price, usage, semantics);
  scaleBreakdown(breakdown, multiplier);
  return { match, cost: breakdown.totalCost, multiplier, breakdown };
}

function scaleBreakdown(breakdown: CostBreakdown, multiplier: number): void {
  breakdown.uncachedCost *= multiplier;
  breakdown.cacheReadCost *= multiplier;
  breakdown.cacheReadSavings *= multiplier;
  breakdown.cacheWriteCost *= multiplier;
  breakdown.outputCost *= multiplier;
  breakdown.reasoningCost *= multiplier;
  breakdown.totalCost *= multiplier;
}

type GroupCostResult = {
  match: PriceMatch;
  cost: number;
  breakdown: CostBreakdown;
};

const groupCosts = new WeakMap<
  GroupStat,
  { table: PricingTable | null; revision: number; result: GroupCostResult | null }
>();

export function groupCostDetails(table: PricingTable | null, group: GroupStat): GroupCostResult | null {
  getCustomPrices();
  const cached = groupCosts.get(group);
  if (cached?.table === table && cached.revision === customRevision) return cached.result;
  const result = calculateGroupCost(table, group);
  groupCosts.set(group, { table, revision: customRevision, result });
  return result;
}

function calculateGroupCost(table: PricingTable | null, group: GroupStat): GroupCostResult | null {
  const provider = group.secondary ?? "";
  const match = priceFor(table, { model: group.name, provider });
  if (!match) return null;
  const semantics = tokenSemantics(provider, group.name);
  const usage = usageOfGroup(group);
  const multiplier = providerMultiplier(provider);
  const breakdown = calculateBreakdown(match.price, usage, semantics);
  scaleBreakdown(breakdown, multiplier);
  return { match, cost: breakdown.totalCost, breakdown };
}

function groupCost(table: PricingTable | null, group: GroupStat): number | null {
  const res = groupCostDetails(table, group);
  return res ? res.cost : null;
}

type CostTotal = { cost: number; priced: number; total: number };

/** Sums the cost of every priced group, reporting how many groups matched a price. */
export function totalCost(table: PricingTable | null, groups: GroupStat[]): CostTotal {
  let cost = 0;
  let priced = 0;
  for (const group of groups) {
    const value = groupCost(table, group);
    if (value === null) continue;
    cost += value;
    priced += 1;
  }
  return { cost, priced, total: groups.length };
}

/**
 * 作者：long。其他维度缺少逐模型数据，用已定价模型的混合单价估算费用。
 */
export function costPerToken(table: PricingTable | null, groups: GroupStat[]): number | null {
  let cost = 0;
  let tokens = 0;
  for (const group of groups) {
    const value = groupCost(table, group);
    if (value === null || group.total_tokens <= 0) continue;
    cost += value;
    tokens += group.total_tokens;
  }
  return tokens > 0 ? cost / tokens : null;
}
