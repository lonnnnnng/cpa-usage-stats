import assert from "node:assert/strict";
import { test } from "node:test";
import { completeHourlyTrend } from "../src/lib/hourly-trend.ts";

test("today hourly trend contains all 24 Beijing hours and preserves matching data", () => {
  const point = {
    bucket: "2026-12-16 16",
    requests: 3,
    failed: 1,
    tokens: 120,
    input_tokens: 100,
    output_tokens: 20,
    avg_latency_ms: 500,
    p95_latency_ms: 800,
  };
  const trend = completeHourlyTrend([point], "today", new Date("2026-12-16T17:30:00Z"));

  assert.equal(trend.length, 24);
  assert.deepEqual(trend[0], point);
  assert.equal(trend[23].requests, 0);
  assert.equal(trend[23].bucket, "2026-12-17 15");
});

test("yesterday hourly buckets use the previous Beijing calendar date", () => {
  const trend = completeHourlyTrend([], "yesterday", new Date("2026-12-16T17:30:00Z"));

  assert.equal(trend.length, 24);
  assert.equal(trend[0].bucket, "2026-12-15 16");
  assert.equal(trend[23].bucket, "2026-12-16 15");
  assert.equal(
    trend.every((point) => point.requests === 0 && point.tokens === 0),
    true,
  );
});

test("daily ranges retain the backend series without hourly padding", () => {
  const trend = [
    {
      bucket: "2026-12-16",
      requests: 1,
      failed: 0,
      tokens: 5,
      input_tokens: 4,
      output_tokens: 1,
      avg_latency_ms: 10,
      p95_latency_ms: 10,
    },
  ];

  assert.equal(completeHourlyTrend(trend, "7d"), trend);
});
