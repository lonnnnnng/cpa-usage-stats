package worker

import (
	"path/filepath"
	"testing"
	"time"

	"cpa-usage-stats/internal/config"
	"cpa-usage-stats/internal/model"
	"cpa-usage-stats/internal/storage"
)

func TestWorkerBatchAndFlush(t *testing.T) {
	tempDir := t.TempDir()
	dbPath := filepath.Join(tempDir, "test_worker.db")

	store, err := storage.New(dbPath)
	if err != nil {
		t.Fatalf("failed to create storage: %v", err)
	}
	defer store.Close()

	cfg := config.Config{
		BatchSize:       5,
		FlushIntervalMs: 100,
		ChannelSize:     100,
		RetentionDays:   0,
	}

	w := New(cfg, store)

	// Send 3 records (less than BatchSize)
	for i := 1; i <= 3; i++ {
		ok := w.Enqueue(model.UsageRecord{
			RequestID: "req-" + string(rune('0'+i)),
			Model:     "gpt-5",
			Detail: model.UsageDetail{
				TotalTokens: int64(i * 10),
			},
		})
		if !ok {
			t.Fatalf("failed to enqueue record %d", i)
		}
	}

	// Wait for ticker flush
	time.Sleep(250 * time.Millisecond)

	summary, err := store.GetSummary(model.UsageFilter{}, false)
	if err != nil {
		t.Fatalf("GetSummary error: %v", err)
	}
	if summary.TotalRequests != 3 {
		t.Errorf("expected 3 records flushed via ticker, got %d", summary.TotalRequests)
	}

	// Send 2 more and call Stop, should flush remaining
	w.Enqueue(model.UsageRecord{RequestID: "req-4", Model: "gpt-5"})
	w.Enqueue(model.UsageRecord{RequestID: "req-5", Model: "gpt-5"})
	w.Stop()

	summaryAfter, err := store.GetSummary(model.UsageFilter{}, false)
	if err != nil {
		t.Fatalf("GetSummary after stop error: %v", err)
	}
	if summaryAfter.TotalRequests != 5 {
		t.Errorf("expected 5 records flushed after stop, got %d", summaryAfter.TotalRequests)
	}
}

func TestTransferRetryPreservesNewerPendingSnapshot(t *testing.T) {
	w := &Worker{cfg: config.Config{ChannelSize: 2}, transfers: make(map[string]model.BodyTransfer)}
	oldRequest, newRequest := int64(100), int64(80)
	oldResponse, newResponse := int64(30), int64(60)
	w.UpdateTransfer("req", model.BodyTransfer{RequestBodyBytes: &newRequest, ResponseBodyBytes: &newResponse})
	// 作者：long。模拟旧批次写库失败后重入，较新的请求体可更小，不能靠取最大值恢复顺序。
	w.retryTransfers(map[string]model.BodyTransfer{
		"req": {RequestBodyBytes: &oldRequest, ResponseBodyBytes: &oldResponse},
	})
	got := w.transfers["req"]
	if got.RequestBodyBytes == nil || *got.RequestBodyBytes != newRequest || got.ResponseBodyBytes == nil || *got.ResponseBodyBytes != newResponse {
		t.Fatalf("retry replaced newer snapshot: %+v", got)
	}
	w.retryTransfers(map[string]model.BodyTransfer{"req": {ResponseBodyBytes: &newResponse}, "other": {RequestBodyBytes: &oldRequest}})
	if len(w.transfers) != 2 || w.transfers["other"].RequestBodyBytes == nil {
		t.Fatal("retry did not retain missing records")
	}
}
