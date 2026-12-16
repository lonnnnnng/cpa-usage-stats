import assert from "node:assert/strict";
import { test } from "node:test";
import { formatters } from "../src/lib/format.ts";
import {
  cacheHitRatePercent,
  classifyRequestProtocol,
  effectiveCacheRead,
  groupSpeed,
  recordLatencyTone,
  recordTPS,
  recordTTFT,
  uncachedInputTokens,
} from "../src/lib/metrics.ts";
import { formatBytes } from "../src/lib/utils.ts";

test("record latency uses the requested green/orange/danger thresholds", () => {
  assert.equal(recordLatencyTone(9_999), "success");
  assert.equal(recordLatencyTone(10_000), "warning");
  assert.equal(recordLatencyTone(59_999), "warning");
  assert.equal(recordLatencyTone(60_000), "danger");
  assert.equal(recordLatencyTone(null), "muted");
});

test("cache hit rate uses OpenAI subset and Anthropic independent semantics", () => {
  assert.equal(cacheHitRatePercent(1_000, 300, 100, "openai"), 30);
  assert.equal(cacheHitRatePercent(100, 300, 100, "anthropic"), 60);
  assert.equal(cacheHitRatePercent(0, 0, 0), null);
});

test("fixed display preserves compact units and small dollar amounts", () => {
  assert.equal(formatters.formatTokens(12345), "12.35K");
  assert.equal(formatters.formatNumber(12345), "12,345");
  assert.equal(formatters.formatCost(0.004), "$0.00400000");
  assert.equal(formatters.formatUnitPrice(3), "$3");
});

test("body sizes use 1024-based B, KB, MB and GB units", () => {
  assert.equal(formatBytes(0), "0 B");
  assert.equal(formatBytes(1023), "1023 B");
  assert.equal(formatBytes(1024), "1.0 KB");
  assert.equal(formatBytes(1536), "1.5 KB");
  assert.equal(formatBytes(1024 ** 2), "1.0 MB");
  assert.equal(formatBytes(3.6 * 1024 ** 2), "3.6 MB");
  assert.equal(formatBytes(1024 ** 3), "1.0 GB");
});

test("protocol labels expose provider family without inventing an inbound path", () => {
  assert.equal(classifyRequestProtocol("anthropic"), "anthropic_messages");
  assert.equal(classifyRequestProtocol("openai"), "openai_unknown");
});

// 作者：long。明细在 2999ms 排除、3000ms 纳入，确保与后端汇总使用同一边界。
test("record timing requires a three-second streaming TPS window", () => {
  const record = { stream: true, failed: false, latency_ms: 3100, ttft_ms: 100, output_tokens: 100 };
  assert.equal(recordTTFT(record), 100);
  assert.equal(recordTPS(record), 100_000 / 3000);
  for (const override of [
    { stream: false },
    { failed: true },
    { ttft_ms: 0 },
    { ttft_ms: -1 },
    { ttft_ms: 3200 },
    { latency_ms: 200 },
    { latency_ms: 100 },
    { latency_ms: NaN },
    { output_tokens: 0 },
  ]) {
    assert.equal(recordTPS({ ...record, ...override }), null);
  }
  assert.equal(recordTPS({ ...record, latency_ms: 3099 }), null);
  assert.equal(recordTPS({ ...record, latency_ms: 3101 }), 100_000 / 3001);
  assert.equal(recordTTFT({ ...record, stream: false }), null);
  assert.equal(recordTTFT({ ...record, ttft_ms: 3200 }), null);
  assert.equal(recordTTFT({ ...record, failed: true }), 100);
  assert.equal(groupSpeed({ tps_samples: 2, avg_output_tps: 200 / 11 } as Parameters<typeof groupSpeed>[0]), 200 / 11);
  assert.equal(groupSpeed({ tps_samples: 0, avg_output_tps: 0 } as Parameters<typeof groupSpeed>[0]), null);
});

test("legacy cache fallback never counts Anthropic cache creation as a hit", () => {
  const record = {
    provider: "anthropic",
    executor_type: "",
    source: "",
    cache_read_tokens: 0,
    cached_tokens: 100,
    cache_creation_tokens: 100,
  };
  assert.equal(effectiveCacheRead(record), 0);
  assert.equal(cacheHitRatePercent(100, effectiveCacheRead(record), 100, "anthropic"), 0);
  assert.equal(effectiveCacheRead({ ...record, cache_creation_tokens: 0 }), 100);
  assert.equal(effectiveCacheRead({ ...record, provider: "openai" }), 100);
  assert.equal(effectiveCacheRead({ ...record, cache_read_tokens: 50 }), 50);
  for (const [input, read, write] of [
    [0, 100, 0],
    [-100, 10, 0],
    [100, 200, 0],
    [100, -1, 0],
    [100, 0, -1],
    [NaN, 0, 0],
  ]) {
    assert.equal(cacheHitRatePercent(input, read, write, "openai"), null);
  }
});

test("uncached input uses provider-specific cache buckets", () => {
  assert.equal(uncachedInputTokens(1000, 300, 100, "openai"), 600);
  assert.equal(uncachedInputTokens(100, 300, 100, "anthropic"), 100);
  assert.equal(uncachedInputTokens(100, 0, 0, "anthropic"), 100);
  assert.equal(uncachedInputTokens(100, 200, 0, "openai"), 0);
});
