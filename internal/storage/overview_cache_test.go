package storage

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"cpa-usage-stats/internal/model"
)

func cachedStore(t *testing.T) *Storage {
	t.Helper()
	s, err := New(filepath.Join(t.TempDir(), "usage.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func addCachedUsage(t *testing.T, s *Storage, id string) {
	t.Helper()
	if err := s.InsertBatch([]model.UsageRecord{{RequestID: id, RequestedAt: time.Now(), Model: "model", Provider: "provider", SessionID: id, Latency: time.Second, Detail: model.UsageDetail{TotalTokens: 10}}}); err != nil {
		t.Fatal(err)
	}
}

func TestDashboardProjectionAndOwnership(t *testing.T) {
	s := cachedStore(t)
	for i := 0; i < 8; i++ {
		addCachedUsage(t, s, fmt.Sprint(i))
	}
	legacy, err := s.GetOverview(model.UsageFilter{}, false)
	if err != nil {
		t.Fatal(err)
	}
	dashboard, err := s.GetDashboard(model.UsageFilter{}, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(dashboard.Models, legacy.Models) || dashboard.TotalRequests != 8 {
		t.Fatal("dashboard changed aggregate")
	}
	for name, want := range map[string][]model.GroupStat{"model": legacy.Models, "provider": legacy.Providers, "key": legacy.APIKeys, "auth": legacy.Auths, "session": legacy.Sessions} {
		dimension, err := s.GetDimension(model.UsageFilter{}, false, name, false)
		if err != nil || !reflect.DeepEqual(dimension.Groups, want) || dimension.UpdatedAt != dashboard.UpdatedAt {
			t.Fatalf("dimension %s: %v", name, err)
		}
		if len(dimension.Groups) > 0 {
			dimension.Groups[0].Name = "mutated"
		}
	}
	dashboard.Models[0].Name = "mutated"
	dashboard.DroppedRecords = 999
	dashboard.TotalRequests = 999
	next, err := s.GetDashboard(model.UsageFilter{}, false, false)
	if err != nil || next.TotalRequests != 8 || next.DroppedRecords != 0 || next.Models[0].Name != "model" {
		t.Fatalf("shared data mutated: %v", err)
	}
}

func TestOverviewSingleflightAndRefresh(t *testing.T) {
	s := cachedStore(t)
	addCachedUsage(t, s, "first")
	c := s.overviewCache()
	original := c.load
	var calls atomic.Int32
	entered, release := make(chan struct{}), make(chan struct{})
	c.load = func(ctx context.Context, f model.UsageFilter, h bool) (*model.SummaryResponse, error) {
		if calls.Add(1) == 1 {
			close(entered)
			<-release
		}
		return original(ctx, f, h)
	}
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v, e := s.GetDashboard(model.UsageFilter{}, false, false)
			if e != nil || v.TotalRequests != 1 {
				t.Errorf("load: %v", e)
			}
		}()
	}
	<-entered
	close(release)
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatalf("builds=%d", calls.Load())
	}
	addCachedUsage(t, s, "second")
	v, _ := s.GetDashboard(model.UsageFilter{}, false, false)
	if v.TotalRequests != 1 {
		t.Fatal("new append should use fresh-enough snapshot")
	}
	v, err := s.GetDashboard(model.UsageFilter{}, false, true)
	if err != nil || v.TotalRequests != 2 || calls.Load() != 2 {
		t.Fatalf("manual refresh %v calls=%d", err, calls.Load())
	}
	addCachedUsage(t, s, "second")
	key, _ := overviewKey(model.UsageFilter{}, false)
	c.mu.Lock()
	dirty := c.entries[key].dirtyAt
	c.mu.Unlock()
	if !dirty.IsZero() {
		t.Fatal("deduplicated delivery dirtied snapshot")
	}
}

func TestOverviewStaleLimitAndFailureRetry(t *testing.T) {
	s := cachedStore(t)
	addCachedUsage(t, s, "1")
	c := s.overviewCache()
	if _, e := s.GetDashboard(model.UsageFilter{}, false, false); e != nil {
		t.Fatal(e)
	}
	addCachedUsage(t, s, "2")
	key, _ := overviewKey(model.UsageFilter{}, false)
	c.mu.Lock()
	c.entries[key].dirtyAt = time.Now().Add(-11 * time.Second)
	c.entries[key].retryAt = time.Now().Add(time.Hour)
	c.mu.Unlock()
	original := c.load
	var fail atomic.Bool
	fail.Store(true)
	c.load = func(ctx context.Context, f model.UsageFilter, h bool) (*model.SummaryResponse, error) {
		if fail.Swap(false) {
			return nil, errors.New("transient")
		}
		return original(ctx, f, h)
	}
	if _, e := s.GetDashboard(model.UsageFilter{}, false, false); e == nil {
		t.Fatal("overdue stale data must not hide refresh failure")
	}
	v, e := s.GetDashboard(model.UsageFilter{}, false, false)
	if e != nil || v.TotalRequests != 2 {
		t.Fatalf("retry failed %v", e)
	}
}

func TestOverviewBackgroundRefresh(t *testing.T) {
	s := cachedStore(t)
	addCachedUsage(t, s, "1")
	c := s.overviewCache()
	if _, e := s.GetDashboard(model.UsageFilter{}, false, false); e != nil {
		t.Fatal(e)
	}
	addCachedUsage(t, s, "2")
	key, _ := overviewKey(model.UsageFilter{}, false)
	c.mu.Lock()
	c.entries[key].dirtyAt = time.Now().Add(-6 * time.Second)
	c.mu.Unlock()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		c.mu.Lock()
		fresh := c.entries[key].value.TotalRequests == 2
		c.mu.Unlock()
		if fresh {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("background refresh did not run without another read")
}

func TestOverviewDeleteInvalidatesInFlight(t *testing.T) {
	s := cachedStore(t)
	addCachedUsage(t, s, "deleted")
	c := s.overviewCache()
	original := c.load
	read, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	c.load = func(ctx context.Context, f model.UsageFilter, h bool) (*model.SummaryResponse, error) {
		v, e := original(ctx, f, h)
		if calls.Add(1) == 1 {
			close(read)
			<-release
		}
		return v, e
	}
	done := make(chan *model.DashboardResponse, 1)
	go func() {
		v, e := s.GetDashboard(model.UsageFilter{}, false, false)
		if e != nil {
			t.Error(e)
		}
		done <- v
	}()
	<-read
	if n, e := s.DeleteRange(nil, nil); e != nil || n != 1 {
		t.Fatalf("delete %d %v", n, e)
	}
	close(release)
	v := <-done
	if v == nil || v.TotalRequests != 0 || calls.Load() != 2 {
		t.Fatal("deleted snapshot published")
	}
}

func TestOverviewCloseCancelsBuild(t *testing.T) {
	s := cachedStore(t)
	c := s.overviewCache()
	started := make(chan struct{})
	c.load = func(ctx context.Context, _ model.UsageFilter, _ bool) (*model.SummaryResponse, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	done := make(chan error, 1)
	go func() { _, e := s.GetDashboard(model.UsageFilter{}, false, false); done <- e }()
	<-started
	if e := s.Close(); e != nil {
		t.Fatal(e)
	}
	if e := <-done; !errors.Is(e, errOverviewClosed) {
		t.Fatalf("close result %v", e)
	}
}

func TestOverviewCacheKeyAndBounds(t *testing.T) {
	s := cachedStore(t)
	c := s.overviewCache()
	instant := time.Date(2026, 12, 7, 0, 0, 0, 0, time.FixedZone("Beijing", 8*3600))
	utc := instant.UTC()
	a, _ := overviewKey(model.UsageFilter{StartTime: &instant, Page: 1}, false)
	b, _ := overviewKey(model.UsageFilter{StartTime: &utc, Page: 5}, false)
	if a != b {
		t.Fatal("equivalent queries split")
	}
	c.load = func(context.Context, model.UsageFilter, bool) (*model.SummaryResponse, error) {
		return &model.SummaryResponse{}, nil
	}
	for i := 0; i < 12; i++ {
		if _, _, e := c.get(model.UsageFilter{Model: fmt.Sprint(i)}, false, false); e != nil {
			t.Fatal(e)
		}
	}
	c.mu.Lock()
	count := len(c.entries)
	for _, e := range c.entries {
		e.accessed = time.Now().Add(-2 * time.Minute)
		e.dirtyAt = time.Now().Add(-20 * time.Second)
	}
	c.mu.Unlock()
	if count > overviewMaxEntries {
		t.Fatal("entry limit exceeded")
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		c.mu.Lock()
		empty := len(c.entries) == 0
		c.mu.Unlock()
		if empty {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("idle entries retained")
}

func TestRefreshWaitsForCommittedRevisionAndRestartsDirtyWindow(t *testing.T) {
	s := cachedStore(t)
	addCachedUsage(t, s, "one")
	c := s.overviewCache()
	original := c.load
	_, err := s.GetDashboard(model.UsageFilter{}, false, false)
	if err != nil {
		t.Fatal(err)
	}
	addCachedUsage(t, s, "two")
	key, _ := overviewKey(model.UsageFilter{}, false)
	c.mu.Lock()
	c.entries[key].dirtyAt = time.Now().Add(-6 * time.Second)
	c.mu.Unlock()
	firstRead, releaseFirst := make(chan struct{}), make(chan struct{})
	secondRead, releaseSecond := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	c.load = func(ctx context.Context, f model.UsageFilter, h bool) (*model.SummaryResponse, error) {
		value, err := original(ctx, f, h)
		switch calls.Add(1) {
		case 1:
			close(firstRead)
			<-releaseFirst
		case 2:
			close(secondRead)
			<-releaseSecond
		}
		return value, err
	}
	// 作者：long。模拟读锁已经释放但排序未发布，随后入库的新记录必须被稍后发起的强刷看到。
	firstDone := make(chan struct{})
	go func() { defer close(firstDone); s.GetDashboard(model.UsageFilter{}, false, true) }()
	<-firstRead
	newCommit := time.Now()
	addCachedUsage(t, s, "three")
	secondDone := make(chan *model.DashboardResponse, 1)
	go func() {
		v, e := s.GetDashboard(model.UsageFilter{}, false, true)
		if e != nil {
			t.Error(e)
		}
		secondDone <- v
	}()
	close(releaseFirst)
	<-firstDone
	<-secondRead
	c.mu.Lock()
	dirty := c.entries[key].dirtyAt
	c.mu.Unlock()
	if dirty.Before(newCommit) {
		close(releaseSecond)
		t.Fatal("new snapshot retained old dirty timestamp")
	}
	close(releaseSecond)
	if result := <-secondDone; result == nil || result.TotalRequests != 3 {
		t.Fatal("manual refresh accepted earlier revision")
	}
}

func TestInvalidatedQueuedBuildsAreSkippedAndBounded(t *testing.T) {
	s := cachedStore(t)
	c := s.overviewCache()
	entered, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	c.load = func(context.Context, model.UsageFilter, bool) (*model.SummaryResponse, error) {
		if calls.Add(1) == 1 {
			close(entered)
			<-release
		}
		return &model.SummaryResponse{}, nil
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) { defer wg.Done(); c.get(model.UsageFilter{Model: fmt.Sprint(i)}, false, false) }(i)
	}
	<-entered
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		c.mu.Lock()
		n := len(c.active)
		c.mu.Unlock()
		if n == 8 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	c.changed(true)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) { defer wg.Done(); c.get(model.UsageFilter{Model: fmt.Sprint(i)}, false, false) }(i)
	}
	c.mu.Lock()
	count := len(c.active)
	c.mu.Unlock()
	close(release)
	wg.Wait()
	if count > 8 || calls.Load() > 9 {
		t.Fatalf("obsolete builds ran or exceeded bound: %d/%d", count, calls.Load())
	}
}

func TestOversizedSnapshotDoesNotEvictHealthyEntries(t *testing.T) {
	s := cachedStore(t)
	c := s.overviewCache()
	c.load = func(_ context.Context, f model.UsageFilter, _ bool) (*model.SummaryResponse, error) {
		v := &model.SummaryResponse{}
		if f.Model == "large" {
			v.Sessions = make([]model.GroupStat, overviewMaxBytes/256+1)
		}
		return v, nil
	}
	c.get(model.UsageFilter{Model: "small"}, false, false)
	v, _, err := c.get(model.UsageFilter{Model: "large"}, false, false)
	if err != nil || len(v.Sessions) == 0 {
		t.Fatal("large response truncated")
	}
	key, _ := overviewKey(model.UsageFilter{Model: "small"}, false)
	c.mu.Lock()
	small := c.entries[key]
	bytes := c.bytes
	c.mu.Unlock()
	if small == nil || bytes > overviewMaxBytes {
		t.Fatal("large response flushed healthy cache")
	}
}
