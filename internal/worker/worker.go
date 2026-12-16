package worker

import (
	"log"
	"sync"
	"sync/atomic"
	"time"

	"cpa-usage-stats/internal/config"
	"cpa-usage-stats/internal/model"
	"cpa-usage-stats/internal/storage"
)

// Worker handles asynchronous usage record processing and batch insertion.
type Worker struct {
	cfg         config.Config
	store       *storage.Storage
	queue       chan model.UsageRecord
	done        chan struct{}
	wg          sync.WaitGroup
	stopOnce    sync.Once
	transferMu  sync.Mutex
	transfers   map[string]model.BodyTransfer
	dropped     atomic.Int64
	writeErrors atomic.Int64
}

// New creates and starts a new Worker.
func New(cfg config.Config, store *storage.Storage) *Worker {
	w := &Worker{
		cfg:       cfg,
		store:     store,
		queue:     make(chan model.UsageRecord, cfg.ChannelSize),
		done:      make(chan struct{}),
		transfers: make(map[string]model.BodyTransfer),
	}

	w.wg.Add(1)
	go w.run()

	if cfg.RetentionDays > 0 {
		w.wg.Add(1)
		go w.retentionLoop()
	}

	return w
}

// UpdateTransfer 合并累计值；每个请求只保留一份待写快照，避免逐 chunk 挤占用量队列。作者：long。
func (w *Worker) UpdateTransfer(requestID string, transfer model.BodyTransfer) {
	w.transferMu.Lock()
	defer w.transferMu.Unlock()
	if _, exists := w.transfers[requestID]; !exists && len(w.transfers) >= w.cfg.ChannelSize {
		w.writeErrors.Add(1)
		return
	}
	previous := w.transfers[requestID]
	if transfer.RequestBodyBytes != nil {
		previous.RequestBodyBytes = transfer.RequestBodyBytes
	}
	if transfer.ResponseBodyBytes != nil && (previous.ResponseBodyBytes == nil || *transfer.ResponseBodyBytes > *previous.ResponseBodyBytes) {
		previous.ResponseBodyBytes = transfer.ResponseBodyBytes
	}
	w.transfers[requestID] = previous
}

func (w *Worker) flushTransfers() {
	w.transferMu.Lock()
	pending := w.transfers
	w.transfers = make(map[string]model.BodyTransfer)
	w.transferMu.Unlock()
	if len(pending) == 0 {
		return
	}
	missing, err := w.store.UpdateBodyTransfers(pending)
	if err != nil {
		w.writeErrors.Add(int64(len(pending)))
		log.Printf("[cpa-usage-stats] transfer update failed: %v", err)
		missing = pending
	}
	// 作者：long。明细尚在队列时 UPDATE 会找不到目标，保留最新累计值，待下一批插入后再补齐。
	w.retryTransfers(missing)
}

func (w *Worker) retryTransfers(missing map[string]model.BodyTransfer) {
	w.transferMu.Lock()
	defer w.transferMu.Unlock()
	for requestID, transfer := range missing {
		latest, exists := w.transfers[requestID]
		if !exists && len(w.transfers) >= w.cfg.ChannelSize {
			w.writeErrors.Add(1)
			continue
		}
		// 作者：long。写库期间新到达的请求体快照优先，重试旧批次不能覆盖后续认证钩子观察到的值。
		if latest.RequestBodyBytes != nil {
			transfer.RequestBodyBytes = latest.RequestBodyBytes
		}
		if latest.ResponseBodyBytes != nil && (transfer.ResponseBodyBytes == nil || *latest.ResponseBodyBytes > *transfer.ResponseBodyBytes) {
			transfer.ResponseBodyBytes = latest.ResponseBodyBytes
		}
		w.transfers[requestID] = transfer
	}
}

// Excludes 供 usage 入口复用排除策略，避免为不会落库的调用持续保留字节补齐任务。作者：long。
func (w *Worker) Excludes(record model.UsageRecord) bool {
	for _, m := range w.cfg.ExcludeModels {
		if m != "" && (record.Model == m || record.Alias == m) {
			return true
		}
	}
	return false
}

// Enqueue puts a record into the processing queue without blocking.
func (w *Worker) Enqueue(record model.UsageRecord) bool {
	if w.Excludes(record) {
		return true
	}
	select {
	case w.queue <- record:
		return true
	default:
		w.dropped.Add(1)
		return false
	}
}

// DroppedCount returns total dropped records count due to full queue.
func (w *Worker) DroppedCount() int64 {
	return w.dropped.Load()
}

// QueueDepth returns the number of records currently waiting to be flushed.
func (w *Worker) QueueDepth() int {
	return len(w.queue)
}

// Stats reports runtime counters for the dashboard.
func (w *Worker) Stats() model.RuntimeStats {
	return model.RuntimeStats{
		DroppedRecords: w.dropped.Load(),
		QueueDepth:     len(w.queue),
		QueueCapacity:  cap(w.queue),
		WriteErrors:    w.writeErrors.Load(),
	}
}

func (w *Worker) run() {
	defer w.wg.Done()

	interval := time.Duration(w.cfg.FlushIntervalMs) * time.Millisecond
	if interval < 50*time.Millisecond {
		interval = 50 * time.Millisecond
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	batch := make([]model.UsageRecord, 0, w.cfg.BatchSize)

	flush := func() {
		defer w.flushTransfers()
		if len(batch) == 0 {
			return
		}
		for attempt := 1; attempt <= 3; attempt++ {
			if err := w.store.InsertBatch(batch); err == nil {
				batch = make([]model.UsageRecord, 0, w.cfg.BatchSize)
				return
			} else if attempt == 3 {
				w.writeErrors.Add(int64(len(batch)))
				log.Printf("[cpa-usage-stats] batch insert failed after retries: %v (count: %d)", err, len(batch))
			} else {
				time.Sleep(time.Duration(attempt) * 50 * time.Millisecond)
			}
		}
		batch = make([]model.UsageRecord, 0, w.cfg.BatchSize)
	}

	for {
		select {
		case <-w.done:
			// Drain remaining in queue
			for {
				select {
				case r := <-w.queue:
					batch = append(batch, r)
					if len(batch) >= w.cfg.BatchSize {
						flush()
					}
				default:
					flush()
					return
				}
			}
		case r := <-w.queue:
			batch = append(batch, r)
			if len(batch) >= w.cfg.BatchSize {
				flush()
			}
		case <-ticker.C:
			flush()
		}
	}
}

func (w *Worker) retentionLoop() {
	defer w.wg.Done()

	// Run every 12 hours
	ticker := time.NewTicker(12 * time.Hour)
	defer ticker.Stop()

	// Initial run
	if affected, err := w.store.CleanRetention(w.cfg.RetentionDays); err == nil && affected > 0 {
		log.Printf("[cpa-usage-stats] cleaned %d expired usage records", affected)
	}

	for {
		select {
		case <-w.done:
			return
		case <-ticker.C:
			if affected, err := w.store.CleanRetention(w.cfg.RetentionDays); err == nil && affected > 0 {
				log.Printf("[cpa-usage-stats] cleaned %d expired usage records", affected)
			}
		}
	}
}

// Stop gracefully flushes remaining queue records and shuts down worker.
func (w *Worker) Stop() {
	w.stopOnce.Do(func() { close(w.done) })
	w.wg.Wait()
}
