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
	for _, test := range []struct {
		name   string
		remove func(*Storage) (int64, error)
	}{
		{"range", func(s *Storage) (int64, error) { return s.DeleteRange(nil, nil) }},
		{"filter", func(s *Storage) (int64, error) { return s.DeleteFilter(model.UsageFilter{Model: "model"}) }},
	} {
		t.Run(test.name, func(t *testing.T) {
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
			// 作者：long。删除发生在旧数据读完、缓存发布之前，普通查询也不能重新获得被删快照。
			n, err := test.remove(s)
			close(release)
			v := <-done
			if err != nil || n != 1 {
				t.Fatalf("delete %d %v", n, err)
			}
			if v == nil || v.TotalRequests != 0 || calls.Load() != 2 {
				t.Fatalf("deleted snapshot published: value=%+v builds=%d", v, calls.Load())
			}
			v, err = s.GetDashboard(model.UsageFilter{}, false, false)
			if err != nil || v.TotalRequests != 0 || calls.Load() != 2 {
				t.Fatalf("replacement snapshot not cached: value=%+v builds=%d err=%v", v, calls.Load(), err)
			}
		})
	}
}

func TestDeleteFilterImmediatelyInvalidatesSnapshots(t *testing.T) {
	s := cachedStore(t)
	for i, name := range []string{"target", "target", "other"} {
		if err := s.InsertBatch([]model.UsageRecord{{RequestID: fmt.Sprint(i), Model: name, RequestedAt: time.Now(), Detail: model.UsageDetail{TotalTokens: 10}}}); err != nil {
			t.Fatal(err)
		}
	}
	filters := []model.UsageFilter{{}, {Model: "target"}}
	// 作者：long。筛选清理还会改变重叠查询与维度排行，因此不能只丢弃删除条件对应的一个缓存键。
	for _, hourly := range []bool{false, true} {
		for i, filter := range filters {
			v, err := s.GetDashboard(filter, hourly, false)
			if err != nil || v.TotalRequests != int64(3-i) {
				t.Fatalf("warmup value=%+v err=%v", v, err)
			}
			if _, err := s.GetDimension(filter, hourly, "model", false); err != nil {
				t.Fatal(err)
			}
		}
	}
	if n, err := s.DeleteFilter(model.UsageFilter{Model: "target"}); err != nil || n != 2 {
		t.Fatalf("delete %d %v", n, err)
	}
	// 作者：long。不给强刷和等待窗口，清理返回后首次普通读取必须已经反映删除结果。
	for _, hourly := range []bool{false, true} {
		for i, filter := range filters {
			want := int64(1 - i)
			v, err := s.GetDashboard(filter, hourly, false)
			if err != nil || v.TotalRequests != want || v.TotalTokens != want*10 {
				t.Fatalf("stale dashboard filter=%+v hourly=%v value=%+v err=%v", filter, hourly, v, err)
			}
			d, err := s.GetDimension(filter, hourly, "model", false)
			if err != nil || len(d.Groups) != int(want) {
				t.Fatalf("stale dimension value=%+v err=%v", d, err)
			}
			if want == 1 && (d.Groups[0].Name != "other" || d.Groups[0].Requests != 1) {
				t.Fatalf("deleted model remained: %+v", d.Groups)
			}
		}
	}
}

func TestDeleteFilterWithoutMatchesKeepsSnapshot(t *testing.T) {
	s := cachedStore(t)
	addCachedUsage(t, s, "retained")
	before, err := s.GetDashboard(model.UsageFilter{}, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := s.DeleteFilter(model.UsageFilter{Model: "missing"}); err != nil || n != 0 {
		t.Fatalf("delete %d %v", n, err)
	}
	after, err := s.GetDashboard(model.UsageFilter{}, false, false)
	if err != nil || after.TotalRequests != 1 || after.UpdatedAt != before.UpdatedAt {
		t.Fatalf("empty cleanup invalidated valid snapshot: %+v %v", after, err)
	}
}

func TestDeleteFilterRollbackKeepsSnapshot(t *testing.T) {
	s := cachedStore(t)
	for _, id := range []string{"first", "second", "third"} {
		addCachedUsage(t, s, id)
	}
	before, err := s.GetDashboard(model.UsageFilter{}, false, false)
	if err != nil {
		t.Fatal(err)
	}
	// 作者：long。模拟删除中途失败；回滚后原记录和原快照都应保留，不能把失败的清理当作提交。
	if _, err := s.db.Exec(`CREATE TRIGGER fail_filtered_cleanup BEFORE DELETE ON usage_records WHEN OLD.request_id='second' BEGIN SELECT RAISE(FAIL,'synthetic partial failure'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DeleteFilter(model.UsageFilter{Model: "model"}); err == nil {
		t.Fatal("expected failed deletion")
	}
	var count int
	if err := s.db.QueryRow("SELECT COUNT(*) FROM usage_records").Scan(&count); err != nil || count != 3 {
		t.Fatalf("partial deletion persisted: count=%d err=%v", count, err)
	}
	after, err := s.GetDashboard(model.UsageFilter{}, false, false)
	if err != nil || after.TotalRequests != 3 || after.UpdatedAt != before.UpdatedAt {
		t.Fatalf("failed cleanup invalidated valid snapshot: %+v %v", after, err)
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
	emptyKey, _ := overviewKey(model.UsageFilter{}, false)
	baseURLKey, _ := overviewKey(model.UsageFilter{BaseURL: "gateway.example"}, false)
	sourceKey, _ := overviewKey(model.UsageFilter{Source: "api_key"}, false)
	if baseURLKey == emptyKey || sourceKey == emptyKey {
		t.Fatal("station-source filters were omitted from summary cache keys")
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
