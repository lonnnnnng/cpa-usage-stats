import assert from "node:assert/strict";
import { test } from "node:test";
import { formatters } from "../src/lib/format.ts";

// 作者：long。CPA Measurements 可能是分数或金额，详情格式化不能像 Token 计数一样抹掉小数。
test("measurement formatting preserves fractional values and explicit zero", () => {
  assert.equal(formatters.formatMeasurement(1.23456789), "1.23456789");
  assert.equal(formatters.formatMeasurement(0), "0");
  assert.equal(formatters.formatMeasurement(Number.NaN), "-");
});
