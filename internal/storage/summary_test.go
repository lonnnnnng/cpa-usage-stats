package storage

import (
	"encoding/json"
	"fmt"
	"math"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"cpa-usage-stats/internal/model"
)

func TestSummaryScanKeepsIndependentRows(t *testing.T) {
	s := cachedStore(t)
	start := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
	zero, requestBytes, responseBytes := int64(0), int64(100), int64(200)
	records := make([]model.UsageRecord, 3)
	for i := range records {
		name := fmt.Sprintf("row-%d", i)
		records[i] = model.UsageRecord{RequestID: name, Model: name, Provider: name, APIKey: name, AuthID: name,
			SessionID: name, TraceID: name, SelectionID: name, RequestedAt: start.Add(time.Duration(i) * 24 * time.Hour),
			Latency: time.Duration(i+1) * time.Second, Detail: model.UsageDetail{TotalTokens: int64(i + 1)}}
	}
	records[0].RequestBodyBytes = &requestBytes
	records[1].ResponseBodyBytes = &responseBytes
	records[2].RequestBodyBytes, records[2].ResponseBodyBytes = &zero, &zero
	if err := s.InsertBatch(records); err != nil {
		t.Fatal(err)
	}
	for _, overview := range []bool{false, true} {
		v, err := s.summary(model.UsageFilter{}, false, overview)
		if err != nil {
			t.Fatal(err)
		}
		// 作者：long。逐行复用不能串用身份或把上一行的字节数带入 NULL，显式零值仍应计为已采集样本。
		if v.TotalRequests != 3 || v.TotalTokens != 6 || v.RequestBodySamples != 2 || v.ResponseBodySamples != 2 ||
			v.RequestBodyBytes != 100 || v.ResponseBodyBytes != 200 {
			t.Fatalf("scan leaked previous row: %+v", v)
		}
		for _, group := range [][]model.GroupStat{v.Models, v.Providers, v.APIKeys, v.Auths, v.Sessions, v.Traces, v.Selections} {
			if overview && len(group) == 0 {
				continue
			}
			if len(group) != 3 {
				t.Fatalf("lost identities: %+v", group)
			}
			for i, g := range group {
				n := int64(3 - i)
				if g.Name != fmt.Sprintf("row-%d", n-1) || g.Requests != 1 || g.TotalTokens != n || g.P95LatencyMs != float64(n*1000) {
					t.Fatalf("group mixed rows: %+v", g)
				}
			}
		}
		if len(v.Trend) != 3 || v.Trend[0].Tokens != 1 || v.Trend[1].Tokens != 2 || v.Trend[2].Tokens != 3 {
			t.Fatalf("buckets mixed rows: %+v", v.Trend)
		}
	}
}

func TestSummaryPercentilesRetainExactRanks(t *testing.T) {
	for _, count := range []int{0, 1, 2, 19, 20, 99, 100, 101, 1000} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			a := &summaryTotals{}
			for i := 0; i < count; i++ {
				// 作者：long。逆序和重复延迟一起覆盖最近秩边界，排序优化不能变为近似分位数。
				a.add(&summaryRow{latency: int64((count-i)/3 + 1)})
			}
			sorted := append([]int64(nil), a.latencies...)
			sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
			var want [3]float64
			if count > 0 {
				for i, percent := range []int{50, 95, 99} {
					want[i] = float64(sorted[(count*percent+99)/100-1])
				}
			}
			p50, p95, p99 := a.percentiles()
			if got := [3]float64{p50, p95, p99}; got != want || !reflect.DeepEqual(a.latencies, sorted) {
				t.Fatalf("percentiles=%v want=%v", got, want)
			}
		})
	}
}

func TestSummaryUnchangedCountersMatchReleasedSQL(t *testing.T) {
	s, err := New(filepath.Join(t.TempDir(), "usage.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	now := time.Date(2026, 11, 19, 15, 59, 0, 0, time.UTC)
	records := make([]model.UsageRecord, 257)
	for i := range records {
		r := model.UsageRecord{RequestID: fmt.Sprint(i), TraceID: fmt.Sprintf("t%d", i%41), SelectionID: fmt.Sprintf("x%d", i%7),
			SessionID: fmt.Sprintf("s%d", i%9), Provider: []string{"openai", "claude", "custom"}[i%3],
			Model: fmt.Sprintf("m%d", i%5), AuthID: fmt.Sprintf("a%d", i%4), AuthIndex: fmt.Sprint(i % 3), AuthType: "oauth",
			APIKey: fmt.Sprintf("k%d", i%2), RequestedAt: now.Add(-time.Duration(i) * time.Hour),
			Latency: time.Duration(i%13) * time.Millisecond, TTFT: time.Duration(i%4) * time.Millisecond, Stream: i%3 != 0,
			Failed: i%11 == 0, Detail: model.UsageDetail{InputTokens: int64(i%5) * 100, OutputTokens: int64(i%9) * 10,
				ReasoningTokens: int64(i % 7), CachedTokens: int64(i%4) * 20, CacheReadTokens: int64(i%3) * 30,
				CacheCreationTokens: int64(i%6) * 10, TotalTokens: int64(i%9) * 110}}
		if i%17 == 0 {
			r.TraceID, r.SessionID, r.SelectionID = "", "", ""
		}
		if r.Failed {
			r.Failure = model.UsageFailure{StatusCode: 429, Body: `{"error":{"type":"rate_limit_error"}}`}
		}
		records[i] = r
	}
	if err := s.InsertBatch(records); err != nil {
		t.Fatal(err)
	}
	start, end := now.Add(-150*time.Hour), now.Add(-24*time.Hour)
	failed := true
	for i, filter := range []model.UsageFilter{{}, {StartTime: &start}, {StartTime: &start, EndTime: &end},
		{Model: "m1"}, {Provider: "claude", APIKey: "k1"}, {AuthID: "a1"}, {Session: "s1"},
		{Trace: "t1"}, {Selection: "x1"}, {Failed: &failed}, {Keyword: "rate_limit"}, {Model: "absent"}} {
		for _, hourly := range []bool{false, true} {
			t.Run(fmt.Sprintf("filter%d/hourly%v", i, hourly), func(t *testing.T) {
				want, err := s.legacySummary(filter, hourly)
				if err != nil {
					t.Fatal(err)
				}
				got, err := s.GetSummary(filter, hourly)
				if err != nil {
					t.Fatal(err)
				}
				overview, err := s.GetOverview(filter, hourly)
				if err != nil {
					t.Fatal(err)
				}
				canonical := func(v *model.SummaryResponse, compact bool) map[string]any {
					// 作者：long。旧 SQL 只对照未改变的计数、分组与筛选；新统计口径由独立已知样本校验。
					v.AvgLatencyMs, v.AvgTTFTMs, v.AvgOutputTps = 0, 0, 0
					v.P50LatencyMs, v.P95LatencyMs, v.P99LatencyMs, v.CacheHitRate = 0, 0, 0, 0
					v.LatencySamples, v.TTFTSamples, v.TPSSamples, v.CachePromptTokens = 0, 0, 0, 0
					for i := range v.Trend {
						v.Trend[i].AvgLatencyMs, v.Trend[i].P95LatencyMs = 0, 0
					}
					if compact {
						v.Traces, v.Selections, v.Failures = nil, nil, nil
						v.UniqueTraces, v.UniqueSessions = 0, 0
					}
					for _, group := range []*[]model.GroupStat{&v.Models, &v.Providers, &v.APIKeys, &v.Auths, &v.Sessions, &v.Traces, &v.Selections} {
						for i := range *group {
							g := &(*group)[i]
							g.AvgLatencyMs, g.P95LatencyMs, g.AvgTtftMs, g.AvgOutputTps, g.TPSSamples = 0, 0, 0, 0, 0
						}
						sort.Slice(*group, func(i, j int) bool {
							a, _ := json.Marshal((*group)[i])
							b, _ := json.Marshal((*group)[j])
							return string(a) < string(b)
						})
					}
					raw, _ := json.Marshal(v)
					var result map[string]any
					_ = json.Unmarshal(raw, &result)
					return result
				}
				compareJSON(t, canonical(got, false), canonical(want, false), "full")
				compareJSON(t, canonical(overview, true), canonical(want, true), "overview")
			})
		}
	}
}

// 作者：long。SQL AVG 与逐行浮点累加的末位允许误差，整数计数与全部JSON结构必须完全一致。
func compareJSON(t *testing.T, got, want any, path string) {
	t.Helper()
	switch w := want.(type) {
	case map[string]any:
		g, ok := got.(map[string]any)
		if !ok || len(g) != len(w) {
			t.Fatalf("%s shape differs", path)
		}
		for k, v := range w {
			compareJSON(t, g[k], v, path+"/"+k)
		}
	case []any:
		g, ok := got.([]any)
		if !ok || len(g) != len(w) {
			t.Fatalf("%s lengths differ", path)
		}
		for i, v := range w {
			compareJSON(t, g[i], v, fmt.Sprintf("%s/%d", path, i))
		}
	case float64:
		g, ok := got.(float64)
		if !ok || math.Abs(g-w) > 1e-9*math.Max(1, math.Abs(w)) {
			t.Fatalf("%s got=%v want=%v", path, got, w)
		}
	default:
		if got != want {
			t.Fatalf("%s got=%v want=%v", path, got, want)
		}
	}
}

func TestPaginationAndStorageBounds(t *testing.T) {
	s, err := New(filepath.Join(t.TempDir(), "usage.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	stats, err := s.Stats(90)
	if err != nil || stats.RecordCount != 0 || stats.OldestRecordAt != "" || stats.NewestRecordAt != "" {
		t.Fatalf("empty stats=%+v err=%v", stats, err)
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	if err := s.InsertBatch([]model.UsageRecord{{RequestID: "later", RequestedAt: now}, {RequestID: "earlier", RequestedAt: now.Add(-time.Hour)}}); err != nil {
		t.Fatal(err)
	}
	stats, err = s.Stats(90)
	if err != nil || stats.RecordCount != 2 || !strings.HasPrefix(stats.OldestRecordAt, now.Add(-time.Hour).Format("2006-01-02 15:04:05")) {
		t.Fatalf("stats=%+v err=%v", stats, err)
	}
	for _, page := range []int{2, int(^uint(0) >> 1)} {
		r, err := s.GetRecords(model.UsageFilter{Page: page, PageSize: 100})
		if err != nil || r.Total != 2 || len(r.Items) != 0 || r.Items == nil {
			t.Fatalf("empty records=%+v err=%v", r, err)
		}
	}
	r, err := s.GetRecords(model.UsageFilter{})
	if err != nil || r.Items[0].RequestID != "earlier" {
		t.Fatalf("id order changed=%+v err=%v", r, err)
	}
}
