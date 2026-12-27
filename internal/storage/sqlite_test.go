package storage

import (
	"database/sql"
	"fmt"
	"math"
	"path/filepath"
	"testing"
	"time"

	"cpa-usage-stats/internal/model"
)

func TestStorageSummaryRecordsAndRetention(t *testing.T) {
	store, err := New(filepath.Join(t.TempDir(), "usage.db"))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer store.Close()

	now := time.Now()
	records := []model.UsageRecord{
		{
			RequestID:       "req-1",
			Provider:        "openai",
			Model:           "gpt-5",
			ResponseModel:   "gpt-5.2",
			SessionID:       "sess-1",
			APIKey:          "sk-a",
			AuthIndex:       "0",
			ReasoningEffort: "high",
			ServiceTier:     "priority",
			RequestedAt:     now.Add(-2 * time.Hour),
			Latency:         1500 * time.Millisecond,
			TTFT:            300 * time.Millisecond,
			Stream:          true,
			Detail:          model.UsageDetail{InputTokens: 100, OutputTokens: 50, CachedTokens: 20, CacheReadTokens: 15, CacheCreationTokens: 5, TotalTokens: 150},
		},
		{
			RequestID:   "req-2",
			Provider:    "claude",
			Model:       "claude-sonnet-4-5",
			APIKey:      "sk-b",
			RequestedAt: now.Add(-1 * time.Hour).UTC(), // host may send UTC; must be stored as local wall time
			Latency:     2000 * time.Millisecond,
			Failed:      true,
			Failure:     model.UsageFailure{StatusCode: 429, Body: "rate limit exceeded"},
			Detail:      model.UsageDetail{InputTokens: 200, TotalTokens: 200},
		},
		{
			RequestID:   "req-old",
			Model:       "gpt-5",
			RequestedAt: now.AddDate(0, 0, -10),
		},
	}
	if err := store.InsertBatch(records); err != nil {
		t.Fatalf("InsertBatch: %v", err)
	}

	start := now.Add(-3 * time.Hour)
	summary, err := store.GetSummary(model.UsageFilter{StartTime: &start}, true)
	if err != nil {
		t.Fatalf("GetSummary: %v", err)
	}
	if summary.TotalRequests != 2 || summary.FailedRequests != 1 || summary.TotalTokens != 350 {
		t.Errorf("totals = %d req / %d failed / %d tokens, want 2/1/350", summary.TotalRequests, summary.FailedRequests, summary.TotalTokens)
	}
	if summary.SuccessRate != 50 {
		t.Errorf("success rate = %v, want 50", summary.SuccessRate)
	}
	if summary.CacheReadTokens != 15 || summary.CacheCreationTokens != 5 {
		t.Errorf("cache split = read %d / creation %d, want 15/5", summary.CacheReadTokens, summary.CacheCreationTokens)
	}
	if summary.AvgTTFTMs != 300 {
		t.Errorf("avg ttft = %v, want 300 (stream-only)", summary.AvgTTFTMs)
	}
	if len(summary.Models) != 2 || summary.Models[0].Name != "claude-sonnet-4-5" {
		t.Errorf("models should be ordered by tokens desc, got %+v", summary.Models)
	}
	if len(summary.Models) > 0 && summary.Models[0].Secondary != "claude" {
		t.Errorf("model group should carry provider in secondary, got %+v", summary.Models[0])
	}
	if len(summary.APIKeys) != 2 || len(summary.Providers) != 2 {
		t.Errorf("want 2 api keys and 2 providers, got %d / %d", len(summary.APIKeys), len(summary.Providers))
	}
	if summary.Bucket != "hour" || len(summary.Trend) == 0 || len(summary.Trend[0].Bucket) != len("2006-01-02 15") {
		t.Errorf("unexpected hourly trend: bucket=%s trend=%+v", summary.Bucket, summary.Trend)
	}
	if summary.Trend[0].InputTokens == 0 || summary.Trend[0].OutputTokens == 0 {
		t.Errorf("trend points should carry input/output tokens, got %+v", summary.Trend[0])
	}

	options, err := store.GetOptions()
	if err != nil {
		t.Fatalf("GetOptions: %v", err)
	}
	if len(options.Models) != 2 || options.Models[0] != "claude-sonnet-4-5" || len(options.APIKeys) != 2 {
		t.Errorf("options = %+v", options)
	}

	failedOnly := true
	list, err := store.GetRecords(model.UsageFilter{StartTime: &start, Failed: &failedOnly, Page: 1, PageSize: 10})
	if err != nil {
		t.Fatalf("GetRecords: %v", err)
	}
	if list.Total != 1 || list.Items[0].FailureBody != "rate limit exceeded" || !list.Items[0].Failed {
		t.Fatalf("failed filter returned %+v", list)
	}
	if got := list.Items[0].RequestedAt; got.Sub(records[1].RequestedAt).Abs() > time.Millisecond {
		t.Errorf("requested_at round trip = %v, want %v", got, records[1].RequestedAt)
	}

	if affected, err := store.CleanRetention(7); err != nil || affected != 1 {
		t.Errorf("CleanRetention(7) = %d, %v; want 1 old record removed", affected, err)
	}
}

func TestOptionsCacheTracksInsertDeleteAndProtectsSnapshots(t *testing.T) {
	store, err := New(filepath.Join(t.TempDir(), "options.db"))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer store.Close()

	if err := store.InsertBatch([]model.UsageRecord{{
		RequestID: "options-old", Model: "z-model", Provider: "z-provider", APIKey: "z-key", AuthID: "z-auth", AccountID: "z-account", RequestedAt: time.Now(),
	}}); err != nil {
		t.Fatalf("InsertBatch initial: %v", err)
	}
	first, err := store.GetOptions()
	if err != nil {
		t.Fatalf("GetOptions initial: %v", err)
	}
	first.Models[0] = "caller-mutation"
	first.AccountIDs[0] = "caller-account-mutation"
	second, err := store.GetOptions()
	if err != nil || len(second.Models) != 1 || second.Models[0] != "z-model" || len(second.AccountIDs) != 1 || second.AccountIDs[0] != "z-account" {
		t.Fatalf("cached options were mutated by caller: options=%+v err=%v", second, err)
	}

	if err := store.InsertBatch([]model.UsageRecord{{
		RequestID: "options-new", Model: "a-model", Provider: "a-provider", APIKey: "a-key", AuthID: "a-auth", AccountID: "a-account",
		RequestedAt: time.Now(), Failed: true, Failure: model.UsageFailure{StatusCode: 503},
	}}); err != nil {
		t.Fatalf("InsertBatch new: %v", err)
	}
	updated, err := store.GetOptions()
	if err != nil {
		t.Fatalf("GetOptions after insert: %v", err)
	}
	if len(updated.Models) != 2 || updated.Models[0] != "a-model" || updated.Models[1] != "z-model" ||
		len(updated.Providers) != 2 || updated.Providers[0] != "a-provider" ||
		len(updated.APIKeys) != 2 || updated.APIKeys[0] != "a-key" ||
		len(updated.Auths) != 2 || updated.Auths[0] != "a-auth" ||
		len(updated.AccountIDs) != 2 || updated.AccountIDs[0] != "a-account" || updated.AccountIDs[1] != "z-account" ||
		len(updated.FailureStatusCodes) != 1 || updated.FailureStatusCodes[0] != 503 {
		t.Fatalf("options did not include the committed record: %+v", updated)
	}

	deleted, err := store.DeleteFilter(model.UsageFilter{Model: "a-model"})
	if err != nil || deleted != 1 {
		t.Fatalf("DeleteFilter: deleted=%d err=%v", deleted, err)
	}
	rebuilt, err := store.GetOptions()
	if err != nil {
		t.Fatalf("GetOptions after delete: %v", err)
	}
	if len(rebuilt.Models) != 1 || rebuilt.Models[0] != "z-model" || len(rebuilt.Providers) != 1 ||
		len(rebuilt.APIKeys) != 1 || len(rebuilt.Auths) != 1 || len(rebuilt.AccountIDs) != 1 || rebuilt.AccountIDs[0] != "z-account" || len(rebuilt.FailureStatusCodes) != 0 {
		t.Fatalf("options retained deleted values: %+v", rebuilt)
	}
}

// 作者：long。非 Token 计量值必须以小数原样跨越 CPA payload、SQLite 和 records 返回模型。
func TestMeasurementsPersistenceAndFiltering(t *testing.T) {
	store, err := New(filepath.Join(t.TempDir(), "measurements.db"))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer store.Close()

	credits, zero, invalid := 1.25, 0.0, math.NaN()
	measurements := []model.UsageMeasurement{
		{Name: "  demo:credits ", Value: &credits, Unit: " credits "},
		{Name: "demo:zero", Value: &zero},
		{Name: "  ", Value: &credits},
		{Name: "missing-value", Value: nil},
		{Name: "not-finite", Value: &invalid},
	}
	if err := store.InsertBatch([]model.UsageRecord{
		{RequestID: "account-a", AccountID: "acct-a", RequestedAt: time.Now(), Detail: model.UsageDetail{Measurements: &measurements}},
		{RequestID: "account-b", AccountID: "acct-b", RequestedAt: time.Now()},
	}); err != nil {
		t.Fatalf("InsertBatch: %v", err)
	}

	filtered, err := store.GetRecords(model.UsageFilter{AccountID: "acct-a"})
	if err != nil || filtered.Total != 1 || filtered.Items[0].AccountID != "acct-a" {
		t.Fatalf("account filter = %+v, err=%v", filtered, err)
	}
	if len(filtered.Items[0].Measurements) != 2 {
		t.Fatalf("got %d valid measurements, want 2: %+v", len(filtered.Items[0].Measurements), filtered.Items[0].Measurements)
	}
	first, second := filtered.Items[0].Measurements[0], filtered.Items[0].Measurements[1]
	if first.Name != "demo:credits" || first.Value == nil || *first.Value != 1.25 || first.Unit != "credits" {
		t.Fatalf("first measurement = %+v", first)
	}
	if second.Name != "demo:zero" || second.Value == nil || *second.Value != 0 {
		t.Fatalf("explicit zero measurement was lost: %+v", second)
	}

	keyword, err := store.GetRecords(model.UsageFilter{Keyword: "acct-b"})
	if err != nil || keyword.Total != 1 || keyword.Items[0].AccountID != "acct-b" {
		t.Fatalf("account keyword search = %+v, err=%v", keyword, err)
	}
	options, err := store.GetOptions()
	if err != nil || len(options.AccountIDs) != 2 || options.AccountIDs[0] != "acct-a" || options.AccountIDs[1] != "acct-b" {
		t.Fatalf("account options = %+v, err=%v", options, err)
	}
}

func TestStorageStatsAndVacuum(t *testing.T) {
	store, err := New(filepath.Join(t.TempDir(), "usage.db"))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer store.Close()

	stats, err := store.Stats(90)
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}
	if stats.RecordCount != 0 || stats.RetentionDays != 90 || stats.DBSizeBytes <= 0 {
		t.Fatalf("empty stats = %+v", stats)
	}

	now := time.Now()
	if err := store.InsertBatch([]model.UsageRecord{{RequestID: "req-1", Model: "gpt-5", RequestedAt: now}}); err != nil {
		t.Fatalf("InsertBatch: %v", err)
	}
	stats, err = store.Stats(30)
	if err != nil {
		t.Fatalf("Stats after insert: %v", err)
	}
	if stats.RecordCount != 1 || stats.OldestRecordAt == "" || stats.NewestRecordAt == "" {
		t.Fatalf("stats after insert = %+v", stats)
	}
	if stats.TotalSizeBytes < stats.DBSizeBytes {
		t.Fatalf("total size %d < db size %d", stats.TotalSizeBytes, stats.DBSizeBytes)
	}

	if err := store.Vacuum(); err != nil {
		t.Fatalf("Vacuum: %v", err)
	}
	after, err := store.Stats(30)
	if err != nil {
		t.Fatalf("Stats after vacuum: %v", err)
	}
	if after.RecordCount != 1 {
		t.Fatalf("record count after vacuum = %d, want 1", after.RecordCount)
	}
}

func TestDeleteRangeRemovesOnlySelectedInterval(t *testing.T) {
	store, err := New(filepath.Join(t.TempDir(), "usage.db"))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer store.Close()

	now := time.Now()
	if err := store.InsertBatch([]model.UsageRecord{
		{RequestID: "old", RequestedAt: now.Add(-48 * time.Hour)},
		{RequestID: "keep", RequestedAt: now.Add(-12 * time.Hour)},
		{RequestID: "today", RequestedAt: now},
	}); err != nil {
		t.Fatalf("InsertBatch: %v", err)
	}
	start := now.Add(-24 * time.Hour)
	deleted, err := store.DeleteRange(&start, nil)
	if err != nil || deleted != 2 {
		t.Fatalf("DeleteRange = %d, %v; want 2", deleted, err)
	}
	list, err := store.GetRecords(model.UsageFilter{Page: 1, PageSize: 10})
	if err != nil {
		t.Fatalf("GetRecords: %v", err)
	}
	if list.Total != 1 || list.Items[0].RequestID != "old" {
		t.Fatalf("remaining records = %+v; want only old", list.Items)
	}
}

func TestDeleteFilterIgnoresPagination(t *testing.T) {
	s, err := New(filepath.Join(t.TempDir(), "usage.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.InsertBatch([]model.UsageRecord{
		{RequestID: "same-a", Model: "target", RequestedAt: time.Now()},
		{RequestID: "same-b", Model: "target", RequestedAt: time.Now()},
		{RequestID: "other", Model: "other", RequestedAt: time.Now()},
	}); err != nil {
		t.Fatal(err)
	}
	deleted, err := s.DeleteFilter(model.UsageFilter{Model: "target", Page: 2, PageSize: 1})
	if err != nil || deleted != 2 {
		t.Fatalf("DeleteFilter = %d, %v; want 2", deleted, err)
	}
	remaining, err := s.GetRecords(model.UsageFilter{})
	if err != nil || remaining.Total != 1 || remaining.Items[0].RequestID != "other" {
		t.Fatalf("remaining = %+v, %v", remaining, err)
	}
}

// TestLegacySchemaUpgraded verifies that a database created by an older plugin
// keeps its rows and has the missing columns added on open, instead of being
// dropped and rebuilt.
func TestLegacySchemaUpgraded(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "usage.db")

	// A pre-v8 layout: no trace/session/auth_index columns, no user_version.
	legacy := `
	CREATE TABLE usage_records (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		request_id TEXT NOT NULL,
		trace_id TEXT,
		provider TEXT,
		model TEXT,
		alias TEXT,
		api_key TEXT,
		auth_id TEXT,
		auth_type TEXT,
		source TEXT,
		stream INTEGER,
		requested_at DATETIME NOT NULL,
		latency_ms INTEGER,
		ttft_ms INTEGER,
		failed INTEGER,
		status_code INTEGER,
		failure_body TEXT,
		input_tokens INTEGER,
		output_tokens INTEGER,
		reasoning_tokens INTEGER,
		cached_tokens INTEGER,
		total_tokens INTEGER
	);
	INSERT INTO usage_records (request_id, model, requested_at) VALUES ('legacy-1', 'old-model', '2026-01-01 00:00:00.000');
	`
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open legacy db: %v", err)
	}
	if _, err := db.Exec(legacy); err != nil {
		t.Fatalf("create legacy table: %v", err)
	}
	_ = db.Close()

	store, err := New(dbPath)
	if err != nil {
		t.Fatalf("New on legacy db: %v", err)
	}
	defer store.Close()

	var version int
	if err := store.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != schemaVersion {
		t.Fatalf("user_version = %d, %v; want %d", version, err, schemaVersion)
	}
	// The pre-existing row must survive the upgrade.
	var count int
	if err := store.db.QueryRow("SELECT COUNT(*) FROM usage_records WHERE request_id = 'legacy-1'").Scan(&count); err != nil || count != 1 {
		t.Fatalf("legacy row lost: count = %d, %v; want 1", count, err)
	}
	// Every column this build expects must now be present.
	assertAllColumns(t, store)
	if err := store.InsertBatch([]model.UsageRecord{{RequestID: "new-1", Model: "gpt-5", RequestedAt: time.Now(), Detail: model.UsageDetail{TotalTokens: 1}}}); err != nil {
		t.Fatalf("insert into upgraded table: %v", err)
	}
}

// TestEnsureSchemaIdempotent verifies that opening an already-current database
// neither rewrites the schema nor touches the data.
func TestEnsureSchemaIdempotent(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "usage.db")

	store, err := New(dbPath)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if err := store.InsertBatch([]model.UsageRecord{{RequestID: "keep-1", Model: "gpt-5", RequestedAt: time.Now(), Detail: model.UsageDetail{TotalTokens: 42}}}); err != nil {
		t.Fatalf("InsertBatch: %v", err)
	}
	_ = store.Close()

	// Re-open: ensureSchema runs again and must be a no-op.
	store2, err := New(dbPath)
	if err != nil {
		t.Fatalf("re-open: %v", err)
	}
	defer store2.Close()

	var count, tokens int
	if err := store2.db.QueryRow("SELECT COUNT(*), COALESCE(SUM(total_tokens), 0) FROM usage_records").Scan(&count, &tokens); err != nil || count != 1 || tokens != 42 {
		t.Fatalf("rows/tokens after re-open = %d/%d, %v; want 1/42", count, tokens, err)
	}
	assertAllColumns(t, store2)
}

// TestNewerSchemaRefused verifies that a database written by a newer plugin is
// rejected instead of being silently downgraded.
func TestNewerSchemaRefused(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "usage.db")

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if _, err := db.Exec("PRAGMA user_version = " + fmt.Sprint(schemaVersion+1)); err != nil {
		t.Fatalf("set user_version: %v", err)
	}
	_ = db.Close()

	if _, err := New(dbPath); err == nil {
		t.Fatal("New accepted a database with a newer schema version")
	}
}

// assertAllColumns fails if usage_records is missing any declared column.
func assertAllColumns(t *testing.T, store *Storage) {
	t.Helper()
	present, err := store.existingColumns()
	if err != nil {
		t.Fatalf("existingColumns: %v", err)
	}
	for _, c := range tableColumns {
		if !present[c.name] {
			t.Errorf("column %q missing after ensureSchema", c.name)
		}
	}
}

// TestV8FieldsRoundTrip verifies the v8-only columns survive a write/read cycle.
func TestV8FieldsRoundTrip(t *testing.T) {
	store, err := New(filepath.Join(t.TempDir(), "usage.db"))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer store.Close()

	in := model.UsageRecord{
		RequestID:            "req-8",
		TraceID:              "ab12cd34",
		SessionID:            "sess-8",
		Provider:             "codex",
		BaseURL:              "https://upstream.example.com",
		Model:                "gpt-5",
		ResponseModel:        "gpt-5.2",
		Alias:                "my-gpt",
		APIKey:               "sk-v8",
		AuthID:               "auth-8",
		AuthIndex:            "3",
		AuthType:             "oauth",
		Source:               "openai",
		ReasoningEffort:      "medium",
		ServiceTier:          "default",
		EffectiveServiceTier: "priority",
		ResponseServiceTier:  "priority",
		Generate:             true,
		Stream:               true,
		RequestedAt:          time.Now(),
		Detail:               model.UsageDetail{InputTokens: 10, OutputTokens: 5, ReasoningTokens: 7, CachedTokens: 9, CacheReadTokens: 8, CacheCreationTokens: 2, TotalTokens: 15},
	}
	if err := store.InsertBatch([]model.UsageRecord{in}); err != nil {
		t.Fatalf("InsertBatch: %v", err)
	}

	list, err := store.GetRecords(model.UsageFilter{Keyword: "sess-8"})
	if err != nil {
		t.Fatalf("GetRecords: %v", err)
	}
	if list.Total != 1 {
		t.Fatalf("keyword over session_id found %d records, want 1", list.Total)
	}
	got := list.Items[0]
	if got.SessionID != in.SessionID || got.ResponseModel != in.ResponseModel || got.BaseURL != in.BaseURL ||
		got.AuthIndex != in.AuthIndex || got.ReasoningEffort != in.ReasoningEffort ||
		got.ServiceTier != in.ServiceTier || got.EffectiveServiceTier != in.EffectiveServiceTier ||
		got.ResponseServiceTier != in.ResponseServiceTier ||
		!got.Generate || !got.Stream ||
		got.CacheReadTokens != 8 || got.CacheCreationTokens != 2 || got.ReasoningTokens != 7 {
		t.Errorf("v8 fields round trip mismatch: %+v", got)
	}
}

// TestFailureHeadersSaved verifies response headers are only saved on failed requests,
// filtered for sensitive headers, and retrieved properly.
func TestFailureHeadersSaved(t *testing.T) {
	store, err := New(filepath.Join(t.TempDir(), "usage.db"))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer store.Close()

	successReq := model.UsageRecord{
		RequestID:   "req-success",
		Model:       "gpt-4o",
		Failed:      false,
		RequestedAt: time.Now(),
		ResponseHeaders: map[string][]string{
			"Content-Type": {"application/json"},
			"X-Request-Id": {"req-success"},
		},
	}

	failedReq := model.UsageRecord{
		RequestID:   "req-failed",
		Model:       "gpt-4o",
		Failed:      true,
		Failure:     model.UsageFailure{StatusCode: 429, Body: "rate limited"},
		RequestedAt: time.Now(),
		ResponseHeaders: map[string][]string{
			"Content-Type":                   {"application/json"},
			"Retry-After":                    {"30"},
			"X-Request-Id":                   {"trace-xyz"},
			"X-RateLimit-Remaining-Requests": {"12"},
			"Server":                         {"proxy-name"},
			"X-Api-Key":                      {"secret-api-key"},
			"Set-Cookie":                     {"secret_session=123"},
			"Authorization":                  {"Bearer secret"},
		},
	}

	if err := store.InsertBatch([]model.UsageRecord{successReq, failedReq}); err != nil {
		t.Fatalf("InsertBatch: %v", err)
	}

	list, err := store.GetRecords(model.UsageFilter{})
	if err != nil {
		t.Fatalf("GetRecords: %v", err)
	}
	if list.Total != 2 {
		t.Fatalf("expected 2 records, got %d", list.Total)
	}

	for _, item := range list.Items {
		if !item.Failed {
			if len(item.ResponseHeaders) != 0 {
				t.Errorf("successful request should not persist response headers, got %+v", item.ResponseHeaders)
			}
		} else {
			if len(item.ResponseHeaders) == 0 {
				t.Fatalf("failed request should persist response headers")
			}
			if _, ok := item.ResponseHeaders["Set-Cookie"]; ok {
				t.Errorf("Set-Cookie should have been filtered out")
			}
			if _, ok := item.ResponseHeaders["Authorization"]; ok {
				t.Errorf("Authorization should have been filtered out")
			}
			if _, ok := item.ResponseHeaders["X-Api-Key"]; ok {
				t.Errorf("non-standard API key header should have been filtered out")
			}
			if _, ok := item.ResponseHeaders["Server"]; ok {
				t.Errorf("unnecessary response header should have been filtered out")
			}
			if item.ResponseHeaders["Retry-After"][0] != "30" {
				t.Errorf("expected Retry-After 30, got %v", item.ResponseHeaders["Retry-After"])
			}
			if item.ResponseHeaders["X-Request-Id"][0] != "trace-xyz" {
				t.Errorf("expected X-Request-Id trace-xyz, got %v", item.ResponseHeaders["X-Request-Id"])
			}
			if item.ResponseHeaders["X-Ratelimit-Remaining-Requests"][0] != "12" {
				t.Errorf("expected rate-limit header to be kept, got %v", item.ResponseHeaders)
			}
		}
	}
}

// TestErrorTypeExtraction covers the upstream error shapes the dashboard
// groups by: nested under "error" (OpenAI/Anthropic), flat (Google/Azure),
// and bodies that carry no identifier at all.
func TestErrorTypeExtraction(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{"openai nested", `{"error":{"message":"rate limited","type":"rate_limit_error"}}`, "rate_limit_error"},
		{"anthropic nested code", `{"error":{"type":"api_error","code":"overloaded"}}`, "api_error"},
		{"flat type", `{"type":"invalid_request_error","message":"bad"}`, "invalid_request_error"},
		{"flat code", `{"code":"RESOURCE_EXHAUSTED"}`, "RESOURCE_EXHAUSTED"},
		{"response error code", `{"response":{"error":{"type":"server_error","code":"UPSTREAM_DOWN"}}}`, "server_error"},
		{"interaction error code", `{"interaction":{"status":"failed","error":{"code":"RESOURCE_EXHAUSTED","message":"monthly allowance reached"}}}`, "RESOURCE_EXHAUSTED"},
		{"interaction nested Google ErrorInfo", `{"interaction":{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"RATE_LIMIT_EXCEEDED"}]}}}`, "RATE_LIMIT_EXCEEDED"},
		{"response nested Google ErrorInfo", `{"response":{"error":{"code":403,"status":"PERMISSION_DENIED","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"TOS_VIOLATION"}]}}}`, "TOS_VIOLATION"},
		{"array skips successful and message-only frames", `[{"type":"message_start"},{"interaction":{"error":{"message":"pending"}}},{"response":{"error":{"status":"UNAVAILABLE"}}}]`, "UNAVAILABLE"},
		{"array flat Google details", `[{"candidates":[]},{"details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"RATE_LIMIT_EXCEEDED"}]}]`, "RATE_LIMIT_EXCEEDED"},
		{"malformed array", `[{"error":{"code":"bad"}}`, ""},
		{"non json", `<html>502 Bad Gateway</html>`, ""},
		{"empty", ``, ""},
		{"json without identifier", `{"message":"nope"}`, ""},
		{"numeric code is not an identifier", `{"code":429}`, ""},
	}
	for _, tc := range cases {
		if got := extractErrorType(tc.body); got != tc.want {
			t.Errorf("%s: extractErrorType(%q) = %q, want %q", tc.name, tc.body, got, tc.want)
		}
	}
}

func TestExtractGoogleErrorReasonPrefersStructuredReason(t *testing.T) {
	cases := []struct{ body, want string }{
		{`{"error":{"details":[{"reason":"FALLBACK"}]},"response":{"error":{"details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"STRUCTURED"}]}}}`, "STRUCTURED"},
		{`{"interaction":{"error":{"details":[{"reason":"INTERACTION_REASON"}]}}}`, "INTERACTION_REASON"},
	}
	for _, tc := range cases {
		if got := extractErrorType(tc.body); got != tc.want {
			t.Errorf("extractErrorType(%q) = %q, want %q", tc.body, got, tc.want)
		}
	}
}

// TestSummaryDerivedMetrics verifies percentiles, cache hit rate, streaming
// throughput and the new auth/session/failure groupings.
func TestSummaryDerivedMetrics(t *testing.T) {
	store, err := New(filepath.Join(t.TempDir(), "usage.db"))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer store.Close()

	now := time.Now()
	latencies := []time.Duration{100, 200, 300, 3200, 3500}
	records := make([]model.UsageRecord, 0, len(latencies))
	for i, latency := range latencies {
		records = append(records, model.UsageRecord{
			RequestID:   fmt.Sprintf("req-%d", i),
			Provider:    "openai",
			Model:       "gpt-5",
			SessionID:   "sess-shared",
			AuthID:      "auth-A",
			AuthIndex:   "0",
			AuthType:    "oauth",
			RequestedAt: now,
			Latency:     latency * time.Millisecond,
			TTFT:        50 * time.Millisecond,
			Stream:      true,
			Detail: model.UsageDetail{
				InputTokens:         1000,
				OutputTokens:        200,
				CacheReadTokens:     300,
				CacheCreationTokens: 100,
				TotalTokens:         600,
			},
		})
	}
	// One failure with a parseable error type.
	records = append(records, model.UsageRecord{
		RequestID:   "req-fail",
		Provider:    "openai",
		Model:       "gpt-5",
		SessionID:   "sess-shared",
		AuthID:      "auth-B",
		AuthIndex:   "1",
		AuthType:    "oauth",
		RequestedAt: now,
		Latency:     10 * time.Second,
		Failed:      true,
		Failure:     model.UsageFailure{StatusCode: 429, Body: `{"error":{"type":"rate_limit_error"}}`},
		Detail:      model.UsageDetail{TotalTokens: 0},
	})
	if err := store.InsertBatch(records); err != nil {
		t.Fatalf("InsertBatch: %v", err)
	}

	start := now.Add(-time.Hour)
	summary, err := store.GetSummary(model.UsageFilter{StartTime: &start}, true)
	if err != nil {
		t.Fatalf("GetSummary: %v", err)
	}

	if summary.P50LatencyMs != 300 {
		t.Errorf("p50 = %v, want 300", summary.P50LatencyMs)
	}
	if summary.P95LatencyMs != 10000 {
		t.Errorf("p95 = %v, want 10000 (the slow failure)", summary.P95LatencyMs)
	}
	if summary.P99LatencyMs != 10000 {
		t.Errorf("p99 = %v, want 10000", summary.P99LatencyMs)
	}
	// OpenAI input_tokens already includes cached input, so 300 / 1000 = 30%.
	if summary.CacheHitRate != 30 {
		t.Errorf("cache hit rate = %v, want 30", summary.CacheHitRate)
	}
	if summary.StreamRequests != 5 {
		t.Errorf("stream requests = %d, want 5", summary.StreamRequests)
	}
	// 作者：long。前三条生成窗口不足三秒不参与，后两条按 400 Token / 6600ms 加权。
	if want := 400.0 * 1000 / 6600; math.Abs(summary.AvgOutputTps-want) > 1e-9 || summary.TPSSamples != 2 {
		t.Errorf("avg output tps = %v (%d samples), want %v (2 samples)", summary.AvgOutputTps, summary.TPSSamples, want)
	}

	if len(summary.Auths) != 2 {
		t.Fatalf("auth groups = %d, want 2", len(summary.Auths))
	}
	var authA model.GroupStat
	for _, a := range summary.Auths {
		if a.Secondary == "0" {
			authA = a
		}
	}
	if authA.Name != "auth-A · oauth" {
		t.Errorf("auth name = %q, want %q", authA.Name, "auth-A · oauth")
	}
	if authA.Requests != 5 || authA.Failed != 0 {
		t.Errorf("auth-A = %d requests / %d failed, want 5/0", authA.Requests, authA.Failed)
	}

	if len(summary.Sessions) != 1 || summary.Sessions[0].Name != "sess-shared" || summary.Sessions[0].Requests != 6 {
		t.Errorf("session groups = %+v, want one sess-shared with 6 requests", summary.Sessions)
	}

	if len(summary.Failures) != 1 {
		t.Fatalf("failure groups = %+v, want 1", summary.Failures)
	}
	if summary.Failures[0].StatusCode != 429 || summary.Failures[0].ErrorType != "rate_limit_error" || summary.Failures[0].Requests != 1 {
		t.Errorf("failure stat = %+v", summary.Failures[0])
	}
	if summary.Failures[0].Sample == "" {
		t.Errorf("failure stat should carry a body sample")
	}

	// Trend points must carry latency stats for the chart tooltip.
	if len(summary.Trend) == 0 {
		t.Fatal("trend is empty")
	}
	point := summary.Trend[0]
	if point.AvgLatencyMs <= 0 || point.P95LatencyMs <= 0 {
		t.Errorf("trend point = %+v, want latency stats", point)
	}
}

func TestCacheHitRateUsesProviderSemantics(t *testing.T) {
	if got, ok := model.CacheHitRate(1000, 300, 100, model.CacheSubset); !ok || got != 30 {
		t.Errorf("OpenAI cache hit rate = %v/%v, want 30/true", got, ok)
	}
	// Anthropic input_tokens excludes cache reads and writes.
	if got, ok := model.CacheHitRate(100, 300, 100, model.CacheIndependent); !ok || got != 60 {
		t.Errorf("Anthropic cache hit rate = %v/%v, want 60/true", got, ok)
	}
}

func TestMixedCacheHitRateUsesPerRecordDenominator(t *testing.T) {
	store, err := New(filepath.Join(t.TempDir(), "usage.db"))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer store.Close()

	now := time.Now()
	records := []model.UsageRecord{
		{RequestID: "openai", Provider: "openai", RequestedAt: now, Detail: model.UsageDetail{InputTokens: 1000, CacheReadTokens: 500}},
		{RequestID: "anthropic", Provider: "anthropic", RequestedAt: now, Detail: model.UsageDetail{InputTokens: 100, CacheReadTokens: 300, CacheCreationTokens: 100}},
	}
	if err := store.InsertBatch(records); err != nil {
		t.Fatalf("InsertBatch: %v", err)
	}
	summary, err := store.GetSummary(model.UsageFilter{}, false)
	if err != nil {
		t.Fatalf("GetSummary: %v", err)
	}
	// OpenAI contributes 500/1000 and Anthropic contributes 300/500;
	// aggregate result is 800 / (1000 + 500) = 53.333...%.
	if want := 800.0 / 1500.0 * 100; summary.CacheHitRate != want {
		t.Errorf("mixed cache hit rate = %v, want %v", summary.CacheHitRate, want)
	}
}

// TestRecordsFilterByAuthAndSession covers the new exact-match filters.
func TestRecordsFilterByAuthAndSession(t *testing.T) {
	store, err := New(filepath.Join(t.TempDir(), "usage.db"))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer store.Close()

	now := time.Now()
	if err := store.InsertBatch([]model.UsageRecord{
		{RequestID: "a", AuthID: "auth-A", SessionID: "sess-1", RequestedAt: now},
		{RequestID: "b", AuthID: "auth-B", SessionID: "sess-1", RequestedAt: now},
		{RequestID: "c", AuthID: "auth-B", SessionID: "sess-2", RequestedAt: now},
	}); err != nil {
		t.Fatalf("InsertBatch: %v", err)
	}

	byAuth, err := store.GetRecords(model.UsageFilter{AuthID: "auth-B"})
	if err != nil {
		t.Fatalf("GetRecords(auth): %v", err)
	}
	if byAuth.Total != 2 {
		t.Errorf("auth filter total = %d, want 2", byAuth.Total)
	}

	bySession, err := store.GetRecords(model.UsageFilter{Session: "sess-1"})
	if err != nil {
		t.Fatalf("GetRecords(session): %v", err)
	}
	if bySession.Total != 2 {
		t.Errorf("session filter total = %d, want 2", bySession.Total)
	}
}

func TestRecordsNativeKeyAndAccessProvider(t *testing.T) {
	store, err := New(filepath.Join(t.TempDir(), "usage.db"))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer store.Close()

	now := time.Now()
	if err := store.InsertBatch([]model.UsageRecord{
		{
			RequestID:      "req-native",
			APIKey:         "sk-native-key",
			IsNativeKey:    true,
			AccessProvider: "config-inline",
			RequestedAt:    now,
		},
		{
			RequestID:      "req-plugin",
			APIKey:         "sk-plugin-key",
			IsNativeKey:    false,
			AccessProvider: "plugin-oauth",
			RequestedAt:    now,
		},
	}); err != nil {
		t.Fatalf("InsertBatch: %v", err)
	}

	res, err := store.GetRecords(model.UsageFilter{})
	if err != nil {
		t.Fatalf("GetRecords: %v", err)
	}
	if len(res.Items) != 2 {
		t.Fatalf("expected 2 items, got %d", len(res.Items))
	}
	// Descending order by id
	pluginRec := res.Items[0]
	nativeRec := res.Items[1]

	if pluginRec.IsNativeKey != false || pluginRec.AccessProvider != "plugin-oauth" {
		t.Errorf("pluginRec mismatch: %+v", pluginRec)
	}
	if nativeRec.IsNativeKey != true || nativeRec.AccessProvider != "config-inline" {
		t.Errorf("nativeRec mismatch: %+v", nativeRec)
	}
}

func TestMigrationAdditiveColumns(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "old_usage.db")
	// 模拟旧版建表: 缺少 is_native_key 和 access_provider
	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open raw db: %v", err)
	}
	_, err = rawDB.Exec(`
		CREATE TABLE usage_records (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			request_id TEXT NOT NULL,
			model TEXT,
			api_key TEXT,
			requested_at DATETIME NOT NULL
		);
		INSERT INTO usage_records (request_id, model, api_key, requested_at)
		VALUES ('old-1', 'gpt-4o', 'sk-old', '2026-10-16 12:00:00.000');
		PRAGMA user_version = 1;
	`)
	if err != nil {
		t.Fatalf("seed old table: %v", err)
	}
	_ = rawDB.Close()

	// 现版 New 会执行 ensureSchema()
	store, err := New(dbPath)
	if err != nil {
		t.Fatalf("New with legacy db: %v", err)
	}
	defer store.Close()

	res, err := store.GetRecords(model.UsageFilter{})
	if err != nil {
		t.Fatalf("GetRecords on migrated db: %v", err)
	}
	if len(res.Items) != 1 || res.Items[0].RequestID != "old-1" {
		t.Fatalf("old record lost after migration: %+v", res.Items)
	}
	if res.Items[0].IsNativeKey != false || res.Items[0].AccessProvider != "" || res.Items[0].AccountID != "" || len(res.Items[0].Measurements) != 0 {
		t.Errorf("migrated columns should have zero values: %+v", res.Items[0])
	}
}
