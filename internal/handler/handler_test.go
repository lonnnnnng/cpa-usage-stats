package handler

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"cpa-usage-stats/internal/model"
	"cpa-usage-stats/internal/storage"
	"cpa-usage-stats/internal/timezone"
)

func TestDashboardAndDimensionProjection(t *testing.T) {
	s, err := storage.New(filepath.Join(t.TempDir(), "usage.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.InsertBatch([]model.UsageRecord{{RequestID: "one", SessionID: "session", Model: "model", RequestedAt: time.Now()}}); err != nil {
		t.Fatal(err)
	}
	request := func(view, dimension string, dropped int64) map[string]json.RawMessage {
		t.Helper()
		response := Handle(s, nil, model.ManagementRequest{Path: APIBasePath + "/summary", Query: map[string][]string{"range": {"all"}, "view": {view}, "dimension": {dimension}}}, 90, model.RuntimeStats{DroppedRecords: dropped})
		var body map[string]json.RawMessage
		if err := json.Unmarshal(response.Body, &body); err != nil || response.StatusCode != 200 {
			t.Fatalf("response %d %v", response.StatusCode, err)
		}
		return body
	}
	body := request("dashboard", "", 1)
	for _, name := range []string{"provider_stats", "api_key_stats", "auth_stats", "session_stats", "trace_stats", "selection_stats", "failure_stats"} {
		if _, exists := body[name]; exists {
			t.Fatal("unexpected dashboard field " + name)
		}
	}
	for _, name := range []string{"model_stats", "trend", "total_requests", "p95_latency_ms", "updated_at"} {
		if _, exists := body[name]; !exists {
			t.Fatal("missing field " + name)
		}
	}
	dimension := request("dimension", "session", 0)
	if string(dimension["updated_at"]) != string(body["updated_at"]) {
		t.Fatal("views did not share snapshot")
	}
	var groups []model.GroupStat
	if json.Unmarshal(dimension["groups"], &groups) != nil || len(groups) != 1 || groups[0].Name != "session" {
		t.Fatal("session data lost")
	}
	var wg sync.WaitGroup
	for i := int64(0); i < 12; i++ {
		wg.Add(1)
		go func(dropped int64) {
			defer wg.Done()
			body := request("dashboard", "", dropped)
			var got int64
			json.Unmarshal(body["dropped_records"], &got)
			if got != dropped {
				t.Errorf("runtime counters shared: %d != %d", got, dropped)
			}
		}(i)
	}
	wg.Wait()
	bad := Handle(s, nil, model.ManagementRequest{Path: APIBasePath + "/summary", Query: map[string][]string{"view": {"dimension"}, "dimension": {"trace"}}}, 90, model.RuntimeStats{})
	if bad.StatusCode != 400 {
		t.Fatal("unknown dimension accepted")
	}
}

func TestOverviewProjectionPreservesFullSummary(t *testing.T) {
	s, err := storage.New(filepath.Join(t.TempDir(), "usage.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.InsertBatch([]model.UsageRecord{{RequestID: "one", TraceID: "trace", SessionID: "session", RequestedAt: time.Now()}}); err != nil {
		t.Fatal(err)
	}
	for _, compact := range []bool{false, true} {
		query := map[string][]string{"range": {"all"}}
		if compact {
			query["view"] = []string{"overview"}
		}
		response := Handle(s, nil, model.ManagementRequest{Path: APIBasePath + "/summary", Query: query}, 90, model.RuntimeStats{DroppedRecords: 3})
		var body map[string]json.RawMessage
		if err := json.Unmarshal(response.Body, &body); err != nil || response.StatusCode != 200 {
			t.Fatalf("response=%+v err=%v", response, err)
		}
		if string(body["dropped_records"]) != "3" {
			t.Fatal("missing runtime counters")
		}
		_, hasTrace := body["trace_stats"]
		if hasTrace == compact {
			t.Fatalf("compact=%v trace=%v", compact, hasTrace)
		}
		for _, name := range []string{"model_stats", "provider_stats", "api_key_stats", "auth_stats", "session_stats", "trend", "p95_latency_ms"} {
			if _, ok := body[name]; !ok {
				t.Fatal("missing overview field " + name)
			}
		}
	}
}

func TestParseFilterUsesBeijingTodayAndYesterday(t *testing.T) {
	now := time.Date(2026, 10, 24, 16, 30, 0, 0, time.UTC) // 2026-10-25 00:30 Beijing

	today, hourly := parseFilterAt(map[string][]string{"range": {"today"}}, now)
	if !hourly || today.StartTime == nil || today.EndTime != nil {
		t.Fatalf("today filter = %+v, hourly=%v", today, hourly)
	}
	if got := timezone.FormatStorage(*today.StartTime); got != "2026-10-24 16:00:00.000" {
		t.Fatalf("today start = %s, want Beijing midnight converted to storage", got)
	}

	yesterday, hourly := parseFilterAt(map[string][]string{"range": {"yesterday"}}, now)
	if !hourly || yesterday.StartTime == nil || yesterday.EndTime == nil {
		t.Fatalf("yesterday filter = %+v, hourly=%v", yesterday, hourly)
	}
	if got := timezone.FormatStorage(*yesterday.StartTime); got != "2026-10-23 16:00:00.000" {
		t.Fatalf("yesterday start = %s", got)
	}
	if got := timezone.FormatStorage(*yesterday.EndTime); got != "2026-10-24 16:00:00.000" {
		t.Fatalf("yesterday end = %s", got)
	}
}

func TestParseFilterUsesCustomBeijingTimeInterval(t *testing.T) {
	filter, hourly, err := parseFilterAtWithError(map[string][]string{
		"range":      {"all"},
		"start_time": {"2026-10-25T09:30"},
		"end_time":   {"2026-10-25T10:45"},
	}, time.Date(2026, 10, 25, 1, 0, 0, 0, time.UTC))
	if err != nil || hourly || filter.StartTime == nil || filter.EndTime == nil {
		t.Fatalf("custom interval = %+v, hourly=%v, err=%v", filter, hourly, err)
	}
	if got := timezone.FormatStorage(*filter.StartTime); got != "2026-10-25 01:30:00.000" {
		t.Fatalf("custom start = %s", got)
	}
	if got := timezone.FormatStorage(*filter.EndTime); got != "2026-10-25 02:45:00.000" {
		t.Fatalf("custom end = %s", got)
	}
	if _, _, err := parseFilterAtWithError(map[string][]string{"start_time": {"bad"}}, time.Now()); err == nil {
		t.Fatal("invalid custom interval accepted")
	}
}

// 作者：long。AccountID 由调用明细复用凭据筛选控件传入，解析后必须仍是独立过滤维度。
func TestParseFilterIncludesAccountID(t *testing.T) {
	filter, _, err := parseFilterAtWithError(map[string][]string{
		"range":      {"all"},
		"auth_id":    {"auth-a"},
		"account_id": {"account-b"},
		"provider":   {"provider-fragment"},
		"base_url":   {"gateway.example"},
		"source":     {"api_key"},
	}, time.Now())
	if err != nil {
		t.Fatalf("parse filter: %v", err)
	}
	if filter.AuthID != "auth-a" || filter.AccountID != "account-b" || filter.Provider != "provider-fragment" || filter.BaseURL != "gateway.example" || filter.Source != "api_key" {
		t.Fatalf("parsed filters = %+v", filter)
	}
}

// 作者：long。检查 account_id 从 HTTP 查询参数到记录响应的完整路径，并确认 Measurements 对浏览器可见。
func TestRecordsEndpointAccountIDAndMeasurements(t *testing.T) {
	s, err := storage.New(filepath.Join(t.TempDir(), "account-records.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var incoming model.UsageRecord
	if err := json.Unmarshal([]byte(`{"AccountID":"acct-a","Detail":{"measurements":[{"name":"credits","value":1.25,"unit":"credits"}]}}`), &incoming); err != nil {
		t.Fatalf("unmarshal CPA payload: %v", err)
	}
	incoming.RequestID = "acct-a-record"
	incoming.RequestedAt = time.Now()
	if err := s.InsertBatch([]model.UsageRecord{
		incoming,
		{RequestID: "acct-b-record", AccountID: "acct-b", RequestedAt: time.Now()},
	}); err != nil {
		t.Fatalf("InsertBatch: %v", err)
	}

	response := Handle(s, nil, model.ManagementRequest{
		Method: http.MethodGet,
		Path:   APIBasePath + "/records",
		Query:  map[string][]string{"range": {"all"}, "account_id": {"acct-a"}},
	}, 90, model.RuntimeStats{})
	var records model.RecordListResponse
	if response.StatusCode != http.StatusOK || json.Unmarshal(response.Body, &records) != nil {
		t.Fatalf("records response %d: %s", response.StatusCode, response.Body)
	}
	if records.Total != 1 || len(records.Items) != 1 || records.Items[0].AccountID != "acct-a" ||
		len(records.Items[0].Measurements) != 1 || records.Items[0].Measurements[0].Value == nil || *records.Items[0].Measurements[0].Value != 1.25 {
		t.Fatalf("records response lost account or measurement: %+v", records)
	}
}

func TestParseCleanupRangeUsesSameBeijingBoundaries(t *testing.T) {
	now := time.Date(2026, 10, 24, 16, 30, 0, 0, time.UTC)
	start, end, err := parseCleanupRangeAt(map[string][]string{"range": {"7d"}}, now)
	if err != nil || start == nil || end == nil {
		t.Fatalf("cleanup range = %v, %v, %v", start, end, err)
	}
	if got := timezone.FormatStorage(*start); got != "2026-10-18 16:00:00.000" {
		t.Fatalf("7d start = %s", got)
	}
	if got := timezone.FormatStorage(*end); got != "2026-10-25 16:00:00.000" {
		t.Fatalf("7d end = %s", got)
	}
}

func TestRetiredRouteAndUsageCleanup(t *testing.T) {
	s, err := storage.New(filepath.Join(t.TempDir(), "usage.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	req := model.ManagementRequest{Method: "GET", Path: APIBasePath + "/lifecycle"}
	if response := Handle(s, nil, req, 90, model.RuntimeStats{}); response.StatusCode != 404 {
		t.Fatal("retired route remains available")
	}
	if err = s.InsertBatch([]model.UsageRecord{{RequestID: "usage", RequestedAt: time.Now()}}); err != nil {
		t.Fatal(err)
	}
	req.Method = "POST"
	req.Path = APIBasePath + "/storage/clear"
	req.Query = map[string][]string{"range": {"all"}}
	response := Handle(s, nil, req, 90, model.RuntimeStats{})
	var cleanup model.StorageCleanupResponse
	if json.Unmarshal(response.Body, &cleanup) != nil || response.StatusCode != 200 || cleanup.DeletedRecords != 1 || cleanup.Stats.RecordCount != 0 {
		t.Fatalf("cleanup=%s", response.Body)
	}
}
