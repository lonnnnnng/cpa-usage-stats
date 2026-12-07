import assert from "node:assert/strict";
import { test } from "node:test";
import { buildActivityHeatmap } from "../src/lib/heatmap.ts";
import type { TrendPoint } from "../src/types/index.ts";

const now = new Date("2026-12-07T10:00:00Z");
const point = (bucket: string, requests: number, tokens = 100): TrendPoint => ({
  bucket,
  requests,
  tokens,
  failed: 0,
  input_tokens: tokens,
  output_tokens: 0,
  avg_latency_ms: 0,
  p95_latency_ms: 0,
});

test("today's hourly requests remain visible before the day has finished", () => {
  const result = buildActivityHeatmap(
    [point("2026-12-07 01", 3), point("2026-12-07 02", 4)],
    true,
    "requests",
    null,
    now,
  );
  assert.equal(result.total, 7);
  const today = result.weeks.flat().find((cell) => cell.key === "2026-12-07");
  assert.equal(today?.value, 7);
  assert.equal(today?.level, 4);
});

test("hourly buckets on either side of Beijing midnight belong to different dates", () => {
  const result = buildActivityHeatmap(
    [point("2026-12-06 15", 2), point("2026-12-06 16", 5)],
    true,
    "requests",
    null,
    now,
  );
  assert.equal(result.total, 7);
  assert.equal(result.weeks.flat().find((cell) => cell.key === "2026-12-06")?.value, 2);
  assert.equal(result.weeks.flat().find((cell) => cell.key === "2026-12-07")?.value, 5);
});

test("daily buckets retain totals and cost uses the supplied current rate", () => {
  const trend = [point("2026-12-06", 2, 1000), point("2026-12-07", 3, 2000)];
  assert.equal(buildActivityHeatmap(trend, false, "requests", null, now).total, 5);
  assert.equal(buildActivityHeatmap(trend, false, "tokens", null, now).total, 3000);
  assert.equal(buildActivityHeatmap(trend, false, "cost", 0.001, now).total, 3);
  assert.equal(buildActivityHeatmap(trend, false, "cost", 0.002, now).total, 6);
  assert.equal(buildActivityHeatmap(trend, false, "cost", null, now).total, 0);
});

test("empty, invalid, future and out-of-grid dates cannot create false activity", () => {
  const trend = [point("invalid", 1), point("2026-12-08", 2), point("2025-01-01", 3)];
  for (const points of [[], trend]) {
    const result = buildActivityHeatmap(points, false, "requests", null, now);
    assert.equal(result.total, 0);
    assert.equal(result.weeks.length, 26);
    assert.equal(result.weeks.flat().length, 182);
    assert.ok(result.weeks.flat().every((cell) => cell.level === 0));
  }
});
