import assert from "node:assert/strict";
import { test } from "node:test";
import { t } from "../src/lib/messages.ts";

test("fixed Chinese messages preserve nested, dotted and interpolated keys", () => {
  assert.equal(t("dashboard.tabs.overview"), "用量总览");
  assert.equal(t("usage_chart.metric_tokens"), "Token");
  assert.equal(t("overview.models.unmatched_title"), "未匹配定价的模型");
  assert.equal(t("records.count", { count: 0 }), "共 0 条记录");
  assert.equal(t("auth.title"), "需要管理密钥");
  assert.equal(t("missing.key"), "missing.key");
});
