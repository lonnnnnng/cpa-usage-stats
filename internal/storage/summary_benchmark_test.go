package storage

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"cpa-usage-stats/internal/model"
)

// 作者：long。固定数据分布和日期，让全历史汇总的比较不受当天日期或随机样本影响。
func summaryBenchmarkStore(b *testing.B, count int) *Storage {
	b.Helper()
	s, err := New(filepath.Join(b.TempDir(), "usage.db"))
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() {
		if err := s.Close(); err != nil {
			b.Error(err)
		}
	})
	start := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
	const batchSize = 1000
	for offset := 0; offset < count; offset += batchSize {
		records := make([]model.UsageRecord, 0, min(batchSize, count-offset))
		for i := offset; i < min(offset+batchSize, count); i++ {
			requestBytes, responseBytes := int64(1024+i%8192), int64(2048+i%16384)
			r := model.UsageRecord{
				RequestID: fmt.Sprintf("request-%d", i), TraceID: fmt.Sprintf("trace-%d", i/2),
				SelectionID: fmt.Sprintf("selection-%d", i/4), SessionID: fmt.Sprintf("session-%d", i%1000),
				Provider: []string{"openai", "claude", "custom"}[i%3], Model: fmt.Sprintf("model-%d", i%24),
				APIKey: fmt.Sprintf("key-%d", i%16), AuthID: fmt.Sprintf("auth-%d", i%32), AuthType: "oauth",
				AuthIndex: fmt.Sprint(i % 4), RequestedAt: start.Add(time.Duration(i%129600) * time.Minute),
				Latency: time.Duration(1000+i%20000) * time.Millisecond, TTFT: time.Duration(100+i%900) * time.Millisecond,
				Stream: i%3 != 0, Failed: i%20 == 0,
				RequestBodyBytes: &requestBytes, ResponseBodyBytes: &responseBytes,
				Detail: model.UsageDetail{InputTokens: 1000, OutputTokens: 500, TotalTokens: 1500,
					ReasoningTokens: int64(i % 100), CacheReadTokens: 200, CacheCreationTokens: 100},
			}
			if i%17 == 0 {
				r.TraceID, r.SelectionID, r.SessionID = "", "", ""
			}
			if i%10 == 0 {
				r.RequestBodyBytes, r.ResponseBodyBytes = nil, nil
			}
			if i%31 == 0 {
				r.Latency = 0
			}
			if r.Failed {
				r.Failure = model.UsageFailure{StatusCode: 429, Body: `{"error":{"type":"rate_limit_error"}}`}
			}
			records = append(records, r)
		}
		if err := s.InsertBatch(records); err != nil {
			b.Fatal(err)
		}
	}
	// 作者：long。统一完成 WAL checkpoint，建表、写入和检查点都不进入查询计时。
	if _, err := s.db.Exec("PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		b.Fatal(err)
	}
	return s
}

// 作者：long。重算与缓存命中分开测量，避免热缓存掩盖 range=all 随历史记录增长的扫描成本。
func BenchmarkSummaryAll(b *testing.B) {
	for _, count := range []int{10000, 100000} {
		b.Run(fmt.Sprintf("Rows=%d", count), func(b *testing.B) {
			s := summaryBenchmarkStore(b, count)
			queries := []struct {
				name string
				run  func() (int64, error)
			}{
				{"Full", func() (int64, error) {
					v, err := s.GetSummary(model.UsageFilter{}, false)
					if err != nil {
						return 0, err
					}
					return v.TotalRequests, nil
				}},
				{"OverviewBuild", func() (int64, error) {
					v, err := s.GetOverview(model.UsageFilter{}, false)
					if err != nil {
						return 0, err
					}
					return v.TotalRequests, nil
				}},
				{"DashboardRefresh", func() (int64, error) {
					v, err := s.GetDashboard(model.UsageFilter{}, false, true)
					if err != nil {
						return 0, err
					}
					return v.TotalRequests, nil
				}},
				{"DashboardHit", func() (int64, error) {
					v, err := s.GetDashboard(model.UsageFilter{}, false, false)
					if err != nil {
						return 0, err
					}
					return v.TotalRequests, nil
				}},
			}
			for _, query := range queries {
				b.Run(query.name, func(b *testing.B) {
					if got, err := query.run(); err != nil || got != int64(count) {
						b.Fatalf("warmup total=%d want=%d err=%v", got, count, err)
					}
					b.ReportAllocs()
					for b.Loop() {
						if got, err := query.run(); err != nil || got != int64(count) {
							b.Fatalf("total=%d want=%d err=%v", got, count, err)
						}
					}
				})
			}
		})
	}
}
