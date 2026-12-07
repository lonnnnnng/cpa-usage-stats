package storage

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"cpa-usage-stats/internal/model"
)

func TestReplayDedupPreservesAttemptsAndHistoricalDuplicates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.db")
	s, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		_, err = s.db.Exec(`INSERT INTO usage_records(request_id,requested_at,total_tokens) VALUES ('historical','2026-11-19 00:00:00.000',10)`)
		if err != nil {
			t.Fatal(err)
		}
	}
	r := model.UsageRecord{RequestID: "attempt-1", TraceID: "same-trace", RequestedAt: time.Now(), Detail: model.UsageDetail{TotalTokens: 100}}
	for i := 0; i < 2; i++ {
		if err := s.InsertBatch([]model.UsageRecord{r, r}); err != nil {
			t.Fatal(err)
		}
	}
	r.RequestID = "attempt-2"
	if err := s.InsertBatch([]model.UsageRecord{r}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"", "", " ", " ", "historical"} {
		r.RequestID = id
		if err := s.InsertBatch([]model.UsageRecord{r}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = New(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	r.RequestID = "attempt-1"
	r.Detail.TotalTokens = 999
	if err := s.InsertBatch([]model.UsageRecord{r}); err != nil {
		t.Fatal(err)
	}
	summary, err := s.GetSummary(model.UsageFilter{}, false)
	if err != nil || summary.TotalRequests != 8 || summary.TotalTokens != 620 {
		t.Fatalf("summary=%+v err=%v", summary, err)
	}
	rows, err := s.db.Query(`EXPLAIN QUERY PLAN SELECT 1 FROM usage_records WHERE request_id = ?`, "attempt-1")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	indexed := false
	for rows.Next() {
		var a, b, c int
		var detail string
		if err := rows.Scan(&a, &b, &c, &detail); err != nil {
			t.Fatal(err)
		}
		indexed = indexed || strings.Contains(detail, "idx_usage_request_id")
	}
	if !indexed {
		t.Fatal("replay lookup does not use request-id index")
	}
}
