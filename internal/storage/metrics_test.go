package storage

import (
	"fmt"
	"math"
	"path/filepath"
	"testing"
	"time"

	"cpa-usage-stats/internal/model"
)

func TestTimingMetricsUseValidSamplesAndWeightedTPS(t *testing.T) {
	s, err := New(filepath.Join(t.TempDir(), "usage.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	// 作者：long。覆盖 2999/3000/3001ms 边界及失败、非流式、缺值和逆序计时；汇总只纳入至少三秒窗口。
	cases := []struct {
		latency, ttft, output int64
		stream, failed        bool
	}{
		{4100, 100, 100, true, false},
		{10100, 100, 100, true, false},
		{101, 100, 10000, true, false},
		{200, 100, 10000, true, false},
		{3099, 100, 100, true, false},
		{3100, 100, 100, true, false},
		{3101, 100, 100, true, false},
		{2100, 100, 500, true, true},
		{1100, 100, 500, false, false},
		{1100, 0, 500, true, false},
		{100, 200, 500, true, false},
		{100, 100, 500, true, false},
		{0, 0, 0, true, true},
		{-1, -1, 0, true, true},
		{1100, 100, 0, true, false},
	}
	for i, c := range cases {
		r := model.UsageRecord{RequestID: fmt.Sprint(i), Model: "m", Provider: "openai", APIKey: "k", AuthID: "a", SessionID: "s", TraceID: "t", SelectionID: "x", RequestedAt: time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC), Latency: time.Duration(c.latency) * time.Millisecond, TTFT: time.Duration(c.ttft) * time.Millisecond, Stream: c.stream, Failed: c.failed, Detail: model.UsageDetail{OutputTokens: c.output}}
		if err := s.InsertBatch([]model.UsageRecord{r}); err != nil {
			t.Fatal(err)
		}
	}
	wantTPS := 400.0 * 1000 / 20001
	for _, overview := range []bool{false, true} {
		v, err := s.summary(model.UsageFilter{}, true, overview)
		if err != nil {
			t.Fatal(err)
		}
		if v.TotalRequests != 15 || v.FailedRequests != 3 || v.LatencySamples != 13 || v.TTFTSamples != 10 || v.TPSSamples != 4 {
			t.Fatalf("unexpected samples: %+v", v)
		}
		if math.Abs(v.AvgLatencyMs-(29401.0/13)) > 1e-9 || v.AvgTTFTMs != 100 || math.Abs(v.AvgOutputTps-wantTPS) > 1e-9 {
			t.Fatalf("latency/TTFT/TPS = %v/%v/%v", v.AvgLatencyMs, v.AvgTTFTMs, v.AvgOutputTps)
		}
		if v.P50LatencyMs != 1100 || v.P95LatencyMs != 10100 || v.P99LatencyMs != 10100 {
			t.Fatalf("percentiles: %+v", v)
		}
		for _, groups := range [][]model.GroupStat{v.Models, v.Providers, v.APIKeys, v.Auths, v.Sessions, v.Traces, v.Selections} {
			for _, g := range groups {
				if g.TPSSamples != 4 || math.Abs(g.AvgOutputTps-wantTPS) > 1e-9 || math.Abs(g.AvgLatencyMs-(29401.0/13)) > 1e-9 || g.AvgTtftMs != 100 {
					t.Fatalf("group differs: %+v", g)
				}
			}
		}
		if len(v.Trend) != 1 || math.Abs(v.Trend[0].AvgLatencyMs-(29401.0/13)) > 1e-9 {
			t.Fatalf("trend: %+v", v.Trend)
		}
	}
	failed := true
	v, err := s.GetSummary(model.UsageFilter{Failed: &failed}, false)
	if err != nil {
		t.Fatal(err)
	}
	if v.AvgLatencyMs != 2100 || v.LatencySamples != 1 || v.TPSSamples != 0 || v.AvgOutputTps != 0 {
		t.Fatalf("failure samples: %+v", v)
	}
	v, err = s.GetSummary(model.UsageFilter{Model: "absent"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if v.LatencySamples != 0 || v.TTFTSamples != 0 || v.TPSSamples != 0 || v.CachePromptTokens != 0 {
		t.Fatalf("empty: %+v", v)
	}
}

func TestCacheReadFallbackAndInvalidPrompts(t *testing.T) {
	s, err := New(filepath.Join(t.TempDir(), "usage.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	cases := []struct {
		provider                   string
		input, read, write, legacy int64
	}{
		{"openai", 1000, 0, 0, 300},
		{"anthropic", 100, 0, 100, 100},
		{"claude", 100, 0, 0, 300},
		{"claude", 100, 200, 100, 999},
		{"openai", 0, 100, 0, 100},
		{"openai", 100, 200, 0, 200},
		{"openai", -100, 20, 0, 20},
		{"openai", 100, -20, 0, 20},
	}
	for i, c := range cases {
		if err := s.InsertBatch([]model.UsageRecord{{RequestID: fmt.Sprint(i), Provider: c.provider, RequestedAt: time.Now(), Detail: model.UsageDetail{InputTokens: c.input, CacheReadTokens: c.read, CacheCreationTokens: c.write, CachedTokens: c.legacy}}}); err != nil {
			t.Fatal(err)
		}
	}
	v, err := s.GetSummary(model.UsageFilter{}, false)
	if err != nil {
		t.Fatal(err)
	}
	// 作者：long。有效分母 1000+200+400+400；只写缓存贡献 0/200，异常记录不贡献分子分母。
	if v.CachePromptTokens != 2000 || v.CacheHitRate != 40 {
		t.Fatalf("cache=%v prompt=%v", v.CacheHitRate, v.CachePromptTokens)
	}
	for _, g := range v.Providers {
		if g.Name == "anthropic" && g.CacheReadTokens != 0 {
			t.Fatalf("write counted as read: %+v", g)
		}
	}
}
