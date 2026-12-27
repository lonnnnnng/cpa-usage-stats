import assert from "node:assert/strict";
import { afterEach, mock, test } from "node:test";
import { QueryClient, QueryObserver } from "@tanstack/react-query";
import { dimensionQueryOptions, usageQueryOptions } from "../src/lib/usage-queries.ts";
import type { DashboardData, RecordsFilters } from "../src/types/index.ts";

const filters: RecordsFilters = {
  model: "",
  provider: "",
  baseUrl: "",
  apiKey: "",
  source: "",
  authId: "",
  accountId: "",
  sessionId: "",
  traceId: "",
  selectionId: "",
  status: "all",
  keyword: "",
};
const overview: DashboardData = {
  total_requests: 7,
  success_requests: 7,
  failed_requests: 0,
  success_rate: 100,
  total_tokens: 0,
  input_tokens: 0,
  output_tokens: 0,
  reasoning_tokens: 0,
  cached_tokens: 0,
  cache_read_tokens: 0,
  cache_creation_tokens: 0,
  request_body_bytes: 0,
  request_body_samples: 0,
  response_body_bytes: 0,
  response_body_samples: 0,
  cache_hit_rate: 0,
  cache_prompt_tokens: 0,
  latency_samples: 0,
  ttft_samples: 0,
  tps_samples: 0,
  avg_latency_ms: 0,
  avg_ttft_ms: 0,
  p50_latency_ms: 0,
  p95_latency_ms: 0,
  p99_latency_ms: 0,
  avg_output_tps: 0,
  stream_requests: 0,
  dropped_records: 0,
  model_stats: [],
  updated_at: "2026-12-07T00:00:00Z",
  bucket: "day",
  trend: [],
};
const descriptors = Object.getOwnPropertyDescriptor(globalThis, "window");
afterEach(() => {
  mock.restoreAll();
  if (descriptors) Object.defineProperty(globalThis, "window", descriptors);
  else Reflect.deleteProperty(globalThis, "window");
});
function browser() {
  Object.defineProperty(globalThis, "window", {
    configurable: true,
    value: { location: { origin: "http://localhost:8317" } },
  });
}

test("pagination never changes summary or option cache keys; credentials isolate caches", () => {
  const a = usageQueryOptions("synthetic-a", "all", filters, 1, 15);
  const b = usageQueryOptions("synthetic-a", "all", filters, 2, 100);
  assert.deepEqual(a.summary.queryKey, b.summary.queryKey);
  assert.deepEqual(a.options.queryKey, b.options.queryKey);
  assert.notDeepEqual(a.records.queryKey, b.records.queryKey);
  assert.notDeepEqual(
    a.records.queryKey,
    usageQueryOptions("synthetic-a", "all", { ...filters, accountId: "account-a" }, 1, 15).records.queryKey,
  );
  assert.notDeepEqual(
    a.records.queryKey,
    usageQueryOptions("synthetic-a", "all", { ...filters, baseUrl: "gateway" }, 1, 15).records.queryKey,
  );
  assert.notDeepEqual(
    a.records.queryKey,
    usageQueryOptions("synthetic-a", "all", { ...filters, source: "api_key" }, 1, 15).records.queryKey,
  );
  assert.notDeepEqual(a.options.queryKey, usageQueryOptions("synthetic-b", "all", filters, 1, 15).options.queryKey);
});

test("invalid authentication probe has no retries or downstream requests", async () => {
  browser();
  const fetchMock = mock.method(globalThis, "fetch", async () => new Response("{}", { status: 401 }));
  const client = new QueryClient();
  try {
    await assert.rejects(client.fetchQuery(usageQueryOptions("synthetic-invalid", "all", filters, 1, 15).stats));
    assert.equal(fetchMock.mock.calls.length, 1);
    assert.ok(String(fetchMock.mock.calls[0].arguments[0]).endsWith("/stats"));
    assert.equal(usageQueryOptions("synthetic-invalid", "all", filters, 1, 15).stats.refetchOnReconnect, false);
  } finally {
    client.clear();
  }
});

test("a records 401 revokes authorization once; network errors do not revoke it", async () => {
  browser();
  const client = new QueryClient();
  let rejected = 0;
  const options = usageQueryOptions("synthetic-ok", "all", filters, 1, 15, () => rejected++).records;
  const fetchMock = mock.method(globalThis, "fetch", async () => new Response("{}", { status: 401 }));
  try {
    await assert.rejects(client.fetchQuery(options));
    assert.equal(rejected, 1);
    assert.equal(fetchMock.mock.calls.length, 1);
    fetchMock.mock.mockImplementation(async () => new Response("{}", { status: 503 }));
    await assert.rejects(client.fetchQuery({ ...options, retry: false }));
    assert.equal(rejected, 1);
  } finally {
    client.clear();
  }
});

test("refresh reuses pending request; changing filters aborts obsolete fetch", async () => {
  browser();
  const signals: AbortSignal[] = [];
  const pending: ((value: Response) => void)[] = [];
  mock.method(
    globalThis,
    "fetch",
    (_url: unknown, init?: RequestInit) =>
      new Promise<Response>((resolve, reject) => {
        signals.push(init?.signal as AbortSignal);
        pending.push(resolve);
        init?.signal?.addEventListener("abort", () => reject(new DOMException("cancelled", "AbortError")));
      }),
  );
  const client = new QueryClient();
  const first = usageQueryOptions("synthetic-ok", "all", filters, 1, 15).summary;
  client.setQueryData(first.queryKey, overview);
  const observer = new QueryObserver(client, { ...first, staleTime: 0 });
  const unsubscribe = observer.subscribe(() => {});
  try {
    const a = observer.refetch({ cancelRefetch: false });
    const b = observer.refetch({ cancelRefetch: false });
    assert.equal(signals.length, 1);
    pending[0](Response.json({ total_requests: 8 }));
    await Promise.all([a, b]);
    void observer.refetch({ cancelRefetch: false });
    assert.equal(signals.length, 2);
    observer.setOptions(usageQueryOptions("synthetic-ok", "today", filters, 1, 15).summary);
    assert.equal(signals[1].aborted, true);
    assert.equal(signals.length, 3);
    pending[2](Response.json({ total_requests: 1 }));
  } finally {
    unsubscribe();
    observer.destroy();
    client.clear();
  }
});

test("dimension keys isolate identities, ranges and selection without leaking placeholders", () => {
  const a = dimensionQueryOptions("key-a", "all", filters, "session");
  for (const b of [
    dimensionQueryOptions("key-b", "all", filters, "session"),
    dimensionQueryOptions("key-a", "today", filters, "session"),
    dimensionQueryOptions("key-a", "all", filters, "provider"),
  ]) {
    assert.notDeepEqual(a.queryKey, b.queryKey);
  }
  assert.equal(a.placeholderData, undefined);
  assert.equal(a.queryKey[0], "usage");
});

test("options and dimension 401 revoke authenticated session", async () => {
  browser();
  const client = new QueryClient();
  mock.method(globalThis, "fetch", async () => new Response("{}", { status: 401 }));
  let revoked = 0;
  try {
    await assert.rejects(client.fetchQuery(usageQueryOptions("key-a", "all", filters, 1, 15, () => revoked++).options));
    await assert.rejects(client.fetchQuery(dimensionQueryOptions("key-a", "all", filters, "session", () => revoked++)));
    assert.equal(revoked, 2);
  } finally {
    client.clear();
  }
});
