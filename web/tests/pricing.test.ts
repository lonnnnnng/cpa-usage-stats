import assert from "node:assert/strict";
import { afterEach, test } from "node:test";
import {
  costPerToken,
  groupCostDetails,
  invalidateCustomPricing,
  loadPricingMultipliers,
  type PricingTable,
  priceFor,
  recordCost,
  refreshPricingMultipliers,
  removeCustomPrice,
  savePricingMultipliers,
  setCustomPrice,
  totalCost,
} from "../src/lib/pricing.ts";

const descriptor = Object.getOwnPropertyDescriptor(globalThis, "localStorage");
afterEach(() => {
  if (descriptor) Object.defineProperty(globalThis, "localStorage", descriptor);
  else Reflect.deleteProperty(globalThis, "localStorage");
});

test("Kimi aliases prefer Moonshot pricing over earlier third-party entries", () => {
  Object.defineProperty(globalThis, "localStorage", { configurable: true, value: { getItem: () => null } });
  for (const official of ["moonshotai", "moonshot"]) {
    const table: PricingTable = {
      fetchedAt: 0,
      models: { "kimi-test": { reseller: { input: 99, output: 99 }, [official]: { input: 2, output: 3 } } },
    };
    for (const provider of ["kimi", "kimi-ai"]) {
      const match = priceFor(table, { model: "kimi-test", provider });
      assert.equal(match?.providerId, official);
      assert.deepEqual(match?.price, { input: 2, output: 3 });
    }
  }
});

test("custom Kimi prices retain priority and missing Moonshot entries keep fallback", () => {
  const table: PricingTable = { fetchedAt: 0, models: { "kimi-test": { reseller: { input: 9, output: 10 } } } };
  Object.defineProperty(globalThis, "localStorage", { configurable: true, value: { getItem: () => null } });
  assert.equal(priceFor(table, { model: "kimi-test", provider: "kimi" })?.providerId, "reseller");
  Object.defineProperty(globalThis, "localStorage", {
    configurable: true,
    value: { getItem: () => JSON.stringify({ "kimi-test": { input: 1, output: 2 } }) },
  });
  const match = priceFor(table, { model: "kimi-test", provider: "kimi-ai" });
  assert.equal(match?.providerId, "custom");
  assert.deepEqual(match?.price, { input: 1, output: 2 });
});

test("pricing shares storage and calculation, but custom edits and new catalog invalidate results", () => {
  const values = new Map<string, string>();
  let reads = 0;
  Object.defineProperty(globalThis, "localStorage", {
    configurable: true,
    value: {
      getItem: (key: string) => {
        reads++;
        return values.get(key) ?? null;
      },
      setItem: (key: string, value: string) => values.set(key, value),
    },
  });
  const table: PricingTable = { fetchedAt: 1, models: { model: { openai: { input: 2, output: 3 } } } };
  const group = {
    name: "model",
    secondary: "openai",
    requests: 1,
    failed: 0,
    total_tokens: 1_000_000,
    input_tokens: 1_000_000,
    output_tokens: 0,
    reasoning_tokens: 0,
    cached_tokens: 0,
    cache_read_tokens: 0,
    cache_creation_tokens: 0,
    avg_latency_ms: 0,
    p95_latency_ms: 0,
    avg_ttft_ms: 0,
    stream_requests: 0,
    avg_output_tps: 0,
    tps_samples: 0,
  };
  const first = groupCostDetails(table, group);
  assert.equal(first?.cost, 2);
  assert.equal(groupCostDetails(table, group), first);
  assert.equal(totalCost(table, [group]).cost, 2);
  assert.equal(costPerToken(table, [group]), 2 / 1_000_000);
  assert.equal(reads, 2);
  setCustomPrice("model", { input: 5, output: 6 });
  assert.equal(groupCostDetails(table, group)?.cost, 5);
  removeCustomPrice("model");
  assert.equal(groupCostDetails(table, group)?.cost, 2);
  const replacement: PricingTable = { fetchedAt: 2, models: { model: { openai: { input: 7, output: 8 } } } };
  assert.equal(groupCostDetails(replacement, group)?.cost, 7);
  values.set("cpa-usage-stats.custom-pricing.v1", JSON.stringify({ model: { input: 9, output: 10 } }));
  invalidateCustomPricing();
  assert.equal(groupCostDetails(replacement, group)?.cost, 9);
  const zero = { ...group, total_tokens: 0 };
  assert.equal(totalCost(replacement, [zero]).priced, 1);
  assert.equal(costPerToken(replacement, [zero]), null);
});

test("provider pricing multipliers override the default and update record estimates", () => {
  const values = new Map<string, string>();
  Object.defineProperty(globalThis, "localStorage", {
    configurable: true,
    value: {
      getItem: (key: string) => values.get(key) ?? null,
      setItem: (key: string, value: string) => values.set(key, value),
    },
  });
  invalidateCustomPricing();
  refreshPricingMultipliers();
  assert.deepEqual(loadPricingMultipliers(), { defaultMultiplier: 1, providers: {} });

  const table: PricingTable = {
    fetchedAt: 0,
    models: { test: { openai: { input: 2, output: 3, cacheRead: 0.5 } } },
  };
  const record = {
    model: "test",
    provider: "OpenAI",
    executor_type: "",
    source: "",
    input_tokens: 1000,
    output_tokens: 0,
    reasoning_tokens: 0,
    cache_read_tokens: 300,
    cached_tokens: 300,
    cache_creation_tokens: 0,
  } as Parameters<typeof recordCost>[1];
  assert.equal(recordCost(table, record)?.cost, 0.00155);

  savePricingMultipliers({ defaultMultiplier: 2, providers: { openai: 3.5 } });
  const multiplied = recordCost(table, record);
  assert.equal(multiplied?.multiplier, 3.5);
  assert.ok(Math.abs((multiplied?.cost ?? 0) - 0.005425) < 1e-12);
  const otherProvider = recordCost(table, { ...record, provider: "other" });
  assert.equal(otherProvider?.multiplier, 2);
  assert.equal(otherProvider?.cost, 0.0031);
});

test("saving a custom price re-reads another tab's pending edit", () => {
  const values = new Map<string, string>();
  Object.defineProperty(globalThis, "localStorage", {
    configurable: true,
    value: {
      getItem: (key: string) => values.get(key) ?? null,
      setItem: (key: string, value: string) => values.set(key, value),
    },
  });
  assert.equal(priceFor(null, { model: "local" }), null);
  values.set("cpa-usage-stats.custom-pricing.v1", JSON.stringify({ remote: { input: 2, output: 3 } }));
  setCustomPrice("local", { input: 5, output: 6 });
  const saved = JSON.parse(values.get("cpa-usage-stats.custom-pricing.v1") ?? "{}");
  assert.deepEqual(saved.remote, { input: 2, output: 3 });
  assert.deepEqual(saved.local, { input: 5, output: 6 });
});

// 作者：long。明细与聚合必须共享旧缓存读的兼容口径，否则同一用量会出现不同费用。
test("record pricing uses effective legacy cache reads and excludes Anthropic write fallback", () => {
  Object.defineProperty(globalThis, "localStorage", { configurable: true, value: { getItem: () => null } });
  refreshPricingMultipliers();
  const table: PricingTable = {
    fetchedAt: 0,
    models: { test: { openai: { input: 2, output: 3, cacheRead: 0.5, cacheWrite: 4 } } },
  };
  const record = {
    model: "test",
    provider: "openai",
    executor_type: "",
    source: "",
    input_tokens: 1000,
    output_tokens: 0,
    reasoning_tokens: 0,
    cache_read_tokens: 0,
    cached_tokens: 300,
    cache_creation_tokens: 0,
  } as Parameters<typeof recordCost>[1];
  assert.equal(recordCost(table, record)?.breakdown.cacheReadTokens, 300);
  assert.equal(recordCost(table, record)?.cost, 0.00155);
  const creation = {
    ...record,
    provider: "anthropic",
    input_tokens: 100,
    cached_tokens: 100,
    cache_creation_tokens: 100,
  };
  assert.equal(recordCost(table, creation)?.breakdown.cacheReadTokens, 0);
  assert.ok(Math.abs((recordCost(table, creation)?.cost ?? -1) - 0.0006) < 1e-12);
});
