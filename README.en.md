# cpa-usage-stats

[中文](README.md)

CLIProxyAPI (CPA 8.2.0+) usage statistics plugin: collects request and token usage through the ABI v2 usage API, persists it asynchronously to SQLite, and ships an embedded dashboard. It exports only the CPA ABI v2 initialization entry point and does not support ABI v1 hosts.

## Fork fixes

Forked from [tom2almighty/cpa-usage-stats](https://github.com/tom2almighty/cpa-usage-stats), preserving upstream attribution and the AGPL-3.0 license.

- Management requests are same-origin only and reject redirects. The `api_base` page parameter, which could send a management key to another server, is removed.
- Runtime statistics use per-instance snapshots, avoiding recursive read-lock deadlocks during concurrent statistics queries and reconfiguration/quiesce.
- Summaries use one scan of the required columns while preserving grouping, cache billing and percentile semantics. Separate count/time endpoint queries speed up storage reads.
- Overview, records and filter options load independently. Pagination does not recalculate summaries, and periodic refresh reuses an in-flight request.
- Added frontend security and backend concurrency regression tests. This repository's store source and Releases distribute the fixed fork; the original upstream source does not include this fork's independent changes.

### Integrated upstream improvements

- Management Center v2 persisted credentials (`a8ee040`): reads remembered v2 state bound to the current host, preserving plugin and panel key precedence.
- Kimi/Moonshot pricing mapping (`ca686b3`) and Google RPC error classification (`136d895`). Error classification applies to new records; existing records are not backfilled.
- Modality token counters (`a1a1c70`) and 5-minute/1-hour cache write TTL counters (`ace0ed1`): persists optional breakdowns and displays them in record details. Missing counters are omitted; explicit zero values are displayed.

These improvements come from [tom2almighty/cpa-usage-stats](https://github.com/tom2almighty/cpa-usage-stats) and retain this fork's summary optimization, time handling and security tests. Migration adds 13 nullable columns while preserving existing records. Availability depends on host/provider reporting; historical breakdowns cannot be recovered from totals. Cost estimates continue to use the existing aggregate token pricing.

## Overview

- Collects requests, tokens, latency and failures, then writes them to SQLite in asynchronous batches.
- Embedded dashboard with metric cards, usage trends, dimension rankings, request details and storage usage.
- Configurable retention, excluded models and batch-write parameters.

### Usage reliability and migration

Completion-event functionality is removed, including the callback capability, API and response fields. On first opening an older database, schema v2 permanently drops `request_lifecycle` and its indexes, then runs VACUUM and truncates the WAL to reclaim disk space. Usage records are preserved. The version advances only after reclamation succeeds, allowing retries after failure. Older plugins cannot open the migrated database.

Repeated usage with the same nonempty execution Request ID is ignored while its first record is retained. Historical duplicates and records without IDs are preserved. A full queue or paused plugin returns a rejection so retry-capable host paths can retry; ordinary local delivery does not guarantee retries. Successful acknowledgment means queued, not yet durable.

### Usage record filters

Provider and outbound base URL use case-insensitive literal substring matching; source and client key use exact matching. Model, credential and execution-result filters remain exact. Exact trace/session/selection IDs are under Advanced filters; selection IDs require scheduler reporting. Search matches literal substrings in request/trace/selection/session IDs, model, alias, client key and failure body; `%` and `_` are literal characters. Each of the three station-source text filters uses a 300 ms debounce, as does the keyword input. Filters apply to records, matching summary requests and filtered cleanup. Options refresh every 60 seconds while viewing records, stopping on authentication failure.

The record detail dialog is self-contained with requested model, provider, timestamp, result, latency/TPS, observed body sizes, token values and a pricing breakdown. Alias and response model appear when they differ from the requested model. Legacy cache-read fallback is labeled. Base token counters cannot distinguish a reported zero from an omitted value. Costs use the current price catalog and multiplier and are not upstream billing records. Inbound paths and successful HTTP status codes have no source in CPA usage data and are not fabricated. Failed response headers are stored from a diagnostic allowlist only.

### Summary API

`GET /v0/management/plugins/cpa-usage-stats/summary` retains the complete response and existing range/filter parameters.

The dashboard uses `summary?range=all&view=dashboard` (all existing ranges also work), returning KPIs, complete model groups, trends and snapshot time `updated_at`. Other dimensions load on selection through `view=dimension&dimension=provider|key|auth|session`; `model` is also supported. Dimension responses contain `dimension`, `groups` and `updated_at`. Groups are not truncated, preserving pricing and all ranking metrics.

New views share an aggregate snapshot per storage instance, normalized range and effective filters, coalescing concurrent identical requests. Without new data, reads reuse the snapshot. Committed usage marks it dirty: background refresh starts after about 5 seconds; once missing data reaches 10 seconds, new reads wait for a refresh. `refresh=true` waits for a snapshot covering usage committed before the refresh request; queued usage must first reach SQLite. Deletion, retention cleanup and reconfiguration invalidate immediately and discard obsolete in-flight results. The cache holds up to 8 entries and roughly 16 MiB of estimated result memory, evicting entries idle for one minute. Oversized results are returned in full without retention. Cold, invalidated and evicted queries still scan and aggregate; the 5–10 second window is not a cold-query latency guarantee.

Initial authentication uses lightweight `/stats`; filter `/options` loads on the records page. `updated_at` is snapshot construction time, not the last request time. Storage read locks are released before exact percentile calculation and sorting. Frontend model pricing is reused and invalidated after custom-price edits, including edits from another tab.

Legacy `view=overview` still immediately returns all five dimensions, KPIs and trends. Omitting `view` keeps the complete legacy response. Both legacy endpoints remain uncached. All endpoints require the existing management key.

### Display and charts

The dashboard uses fixed Simplified Chinese, K/M units and USD. When embedded in the same-origin CPA plugin page, colors follow the host theme; standalone pages follow the operating system. Display, language and theme switchers and their saved preferences are removed. System fonts and static message interpolation replace the embedded font, language runtime, detector and English bundle; unused UI components are removed.

- Hourly/daily trends show token usage as bars on the left axis and request counts as a line on the right axis, with both values in the tooltip and no metric switcher.
- Dimension rankings retain their own token/cost/request/speed/latency selector.

The visual language follows CPA Management Center: Prussian blue, host theme synchronization, workbench headers, underline navigation, separate metric cards and consistent form/dialog controls. Embedded pages reserve space for the host floating header. See [DESIGN.md](DESIGN.md) and [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md).

### Metric definitions

- Token cards retain CPA-reported total, input, output, reasoning, cache-read and cache-write counters. They may overlap: OpenAI/Codex include cache in input and reasoning in output; Anthropic separates cache; Gemini separates reasoning. Never add them to reconstruct the reported total. The activity heatmap, its dedicated aggregation and the token composition chart are removed.
- Cache hit rate is token-weighted, not the fraction of requests hitting cache. Its denominator is input for OpenAI/Codex, or input + read + write for Anthropic. Legacy Anthropic cache creation is not mistaken for a read. Missing/negative/inconsistent prompt samples are excluded; `cache_prompt_tokens` exposes the valid denominator. Custom channels still depend on protocol metadata.
- Latency averages and nearest-rank percentiles include successful and failed requests with positive upstream execution duration, not client end-to-end latency. `latency_samples` reports coverage.
- TTFT includes streaming samples with `0 < ttft_ms <= latency_ms`, including failures with valid timing. `ttft_samples` reports coverage. CPA may capture the first content event or the first response-body byte, depending on the executor. It is not guaranteed to be the first text token. Non-streaming, missing or inconsistent record TTFT displays `—` without changing raw records.
- TPS uses successful streaming samples with positive output, valid TTFT and a generation window of at least 3 seconds (`latency_ms - ttft_ms >= 3000`). A record uses `output_tokens * 1000 / (latency_ms - ttft_ms)`; overview and dimension groups use `SUM(output_tokens) * 1000 / SUM(latency_ms - ttft_ms)` over the same samples. `tps_samples` reports coverage; groups also expose `avg_output_tps`. Requiring a 3-second window reduces spikes caused by buffering and timer precision in short calls, while shorter detail rows show no TPS. This time-weighted estimate remains sensitive to clock origins and provider output semantics; it is not native model decoding speed. Missing TTFT never falls back to end-to-end TPS.
- Missing valid samples display `—`; a real zero cache hit rate remains `0.0%`. Cost is a catalog-price estimate over priced models with coverage shown; no matched models displays `—`. Pricing uses model/provider groups; custom channels without identifiable protocol labels can still have cache/reasoning cost discrepancies. This is not an actual bill.

## Development

### Request and response body sizes

The records table shows request and response payload sizes in a Data Transfer column. The overview adds total request and response body sizes with sample coverage, using a compact 7-column, 2-row desktop grid. Sizes use a 1024 base with B, KB, MB and GB.

Request size comes from the after-auth request interceptor. Successful non-streaming responses use the response interceptor body length. Streaming responses accumulate payload chunks by RequestID and skip header initialization. CPA generates separate RequestIDs for usage records and interceptor hooks, so the plugin correlates them with their shared TraceID and model. When one trace and model produce multiple usage records, only the first receives sizes. Ambiguous hook matches remain empty to avoid duplicate totals. Failed calls can have missing or partial observed response sizes. These counters measure payload bytes observed by the plugin hooks.

Asynchronous usage events and response hooks can arrive in either order. Batched background updates complete stored records and invalidate overview caches. In-memory associations retain counters for up to 8192 executions and expire after 30 idle minutes. Nullable columns preserve missing historical values as —, while observed empty bodies show 0 B. Overview totals sum collected samples in the selected time range.

The plugin negotiates RPC schema up to 16. CPA 8.2.0 ABI v2 provides typed frames and binary body segments. Usage and management calls are decoded directly as records, while body-size hooks borrow segments and read their lengths without JSON/Base64 encoding or copying the full body. Schema 13 request-body omission remains available. Session-binding capabilities added in schemas 14–16 require explicit opt-in, which this plugin does not declare.

Requirements:

- Go 1.26.10+ with CGO (GCC or Clang)
- Node.js 24+ / pnpm 12+

```bash
./build.sh                              # build frontend and shared library
go test ./...                           # backend tests
cd web && pnpm install --frozen-lockfile && pnpm run dev  # frontend only
```

API requests always target the page origin; `?api_base=` is ignored. For development, open `http://127.0.0.1:5173`. Vite listens on loopback only and proxies plugin management requests to `http://127.0.0.1:8317` without following redirects. For remote CPA instances, forward their port to local port 8317 over SSH. Do not expose the development server publicly.

Run `pnpm test` in `web/` for security regressions and `go test -race ./internal/...` for backend regressions. Tests use synthetic keys and local HTTP servers, never a production CPA instance.

The `range=all` aggregation benchmark is in `internal/storage/summary_benchmark_test.go`. It uses fixed synthetic datasets of 10,000 and 100,000 records and separately measures the complete compatibility summary, overview rebuild, forced dashboard refresh and dashboard cache hit. Database creation, batch inserts and the WAL checkpoint are outside the timed section. Results include query time, bytes allocated and allocation count per operation. For repeatable comparisons on the same machine and Go version, run `go test ./internal/storage -run '^$' -bench '^BenchmarkSummaryAll$' -benchmem -count=5 -cpu=1`. Cache-hit results measure reuse cost and do not replace cold aggregation or rebuild measurements.

Frontend stack: React 19, TypeScript, Vite, Tailwind CSS v4, Base UI, Recharts.

## Build and deployment

### Install from the plugin store

Add this repository's store source to CPA, then select `CPA Usage Stats` from that source in the Management Center. The official source may list a plugin with the same name; it is not a substitute for this fork source:

```yaml
plugins:
  enabled: true
  dir: "plugins"
  store-sources:
    - "https://raw.githubusercontent.com/lonnnnnng/cpa-usage-stats/main/plugin-store/registry.json"
```

### Manual install

The Release workflow only builds Linux ARM64 packages. Download `cpa-usage-stats_<version>_linux_arm64.zip` from [this fork's Releases](https://github.com/lonnnnnng/cpa-usage-stats/releases), verify it against `checksums.txt`, and place `cpa-usage-stats.so` into CPA's `plugins` directory. For Docker, place the shared library in the mounted plugin directory. Manual installation does not establish store provenance; prefer the store source above if you want to update through the store later.

```bash
mkdir -p /path/to/cliproxyapi/plugins
cp cpa-usage-stats.so /path/to/cliproxyapi/plugins/
```

### Configuration

```yaml
plugins:
  enabled: true
  dir: "plugins"
  configs:
    cpa-usage-stats:
      enabled: true
      priority: 10
      db_path: "plugins/cpa-usage-stats/usage.db" # SQLite path, relative to the CPA working directory
      batch_size: 100                             # batch write threshold
      flush_interval_ms: 1000                     # maximum buffering time in milliseconds
      channel_size: 10000                         # in-memory queue capacity; new records are dropped when full
      retention_days: 90                          # retention in days; 0 keeps data forever
      exclude_models: []                          # models or aliases that should not be recorded
      dashboard_path: "/dashboard"                # dashboard resource path
      dashboard_title: "Usage Stats"              # Management Center menu label
```

### Local packaging

```bash
./scripts/package-release.sh 0.6.3
```

Artifacts are written to `release-dist/` with platform archives and `checksums.txt`.

Workflows are manual-only: branch pushes, tag pushes and pull requests do not automatically start CI or Release. When a release is explicitly requested, run Release exactly once from GitHub Actions with the corresponding `v*` tag. Release performs its build checks and publishes the Linux ARM64 package. CI remains a separate manual check and is not dispatched alongside a routine release.

### Usage

Open `Usage Stats` from the Management Center plugin list, or visit:

```text
http://127.0.0.1:8317/v0/resource/plugins/cpa-usage-stats/dashboard
```

- The dashboard reads data through the plugin management API (`/v0/management/plugins/cpa-usage-stats/*`, management key required).
- The management key is resolved in this order: saved by this plugin (`localStorage`) → saved by cpa-dashboard → saved by the official Management Center.
- Without a key the dashboard still renders but sends no requests; use the "Management key" action in the top-right corner.
- CPA temporarily bans an IP for about 30 minutes after five consecutive authentication failures, so the dashboard never sends requests without a key.

### Docker

```yaml
services:
  cli-proxy-api:
    image: ghcr.io/router-for-me/cliproxyapi:latest
    volumes:
      - ./plugins:/app/plugins
      - ./config.yaml:/app/config.yaml
    ports:
      - "8317:8317"
```

Place the shared library in `./plugins` and restart the container.

## License

[AGPL-3.0](LICENSE)
