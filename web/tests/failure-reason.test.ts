import assert from "node:assert/strict";
import { test } from "node:test";
import { failureDetails } from "../src/lib/failure-reason.ts";

test("failure details show both machine-readable type and upstream message", () => {
  assert.deepEqual(
    failureDetails({
      error_type: "insufficient_quota",
      failure_body: JSON.stringify({ error: { message: "Account balance is insufficient" } }),
    }),
    ["insufficient_quota", "Account balance is insufficient"],
  );
});

test("failure details accept plain text and string error payloads", () => {
  assert.deepEqual(failureDetails({ failure_body: "upstream unavailable" }), ["upstream unavailable"]);
  assert.deepEqual(failureDetails({ failure_body: JSON.stringify({ error: "invalid api key" }) }), ["invalid api key"]);
});

test("missing failure body does not invent an error cause", () => {
  assert.deepEqual(failureDetails({ error_type: "rate_limit_error" }), ["rate_limit_error"]);
  assert.deepEqual(failureDetails({}), []);
});
