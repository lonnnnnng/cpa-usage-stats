package storage

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"cpa-usage-stats/internal/model"
)

const overviewRefreshDelay = 5 * time.Second
const overviewMaxStale = 10 * time.Second
const overviewIdle = time.Minute
const overviewMaxEntries = 8
const overviewMaxBytes = 16 << 20

var errOverviewClosed = errors.New("usage storage is closed")

// InvalidateOverview 丢弃重配置前的可见统计，旧在途构建不得重新发布。作者：long。
func (s *Storage) InvalidateOverview() { s.overviewCache().changed(true) }

type overviewSnapshotMarker struct{}

type overviewFlight struct {
	done     chan struct{}
	value    *model.SummaryResponse
	updated  time.Time
	epoch    uint64
	revision uint64
	dirtyAt  time.Time
	err      error
}

type overviewEntry struct {
	filter                              model.UsageFilter
	hourly                              bool
	value                               *model.SummaryResponse
	updated, accessed, dirtyAt, retryAt time.Time
	bytes                               int
	flight                              *overviewFlight
	revision                            uint64
	baseBytes                           int
}

type overviewCache struct {
	mu              sync.Mutex
	buildMu         sync.Mutex
	wg              sync.WaitGroup
	ctx             context.Context
	cancel          context.CancelFunc
	entries         map[string]*overviewEntry
	active          map[*overviewFlight]struct{}
	revision, epoch uint64
	closed          bool
	started         bool
	bytes           int
	load            func(context.Context, model.UsageFilter, bool) (*model.SummaryResponse, error)
	now             func() time.Time
}

func (s *Storage) overviewCache() *overviewCache {
	s.cacheOnce.Do(func() {
		ctx, cancel := context.WithCancel(context.Background())
		s.cacheState = &overviewCache{ctx: ctx, cancel: cancel, entries: map[string]*overviewEntry{}, active: map[*overviewFlight]struct{}{}, now: time.Now,
			load: func(ctx context.Context, f model.UsageFilter, hourly bool) (*model.SummaryResponse, error) {
				return s.summaryContext(ctx, f, hourly, true)
			}}
	})
	return s.cacheState
}

func overviewKey(filter model.UsageFilter, hourly bool) (string, model.UsageFilter) {
	// 作者：long。以实际 SQL 和规范化边界分键，分页不影响概览；复制时间和布尔指针避免调用者改写后台查询。
	if filter.StartTime != nil {
		v := filter.StartTime.UTC()
		filter.StartTime = &v
	}
	if filter.EndTime != nil {
		v := filter.EndTime.UTC()
		filter.EndTime = &v
	}
	if filter.Failed != nil {
		v := *filter.Failed
		filter.Failed = &v
	}
	filter.Page, filter.PageSize = 0, 0
	where, args := buildWhere(filter)
	raw, _ := json.Marshal([]any{where, args, hourly})
	return fmt.Sprintf("%x", sha256.Sum256(raw)), filter
}

func (c *overviewCache) changed(hard bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return
	}
	c.revision++
	if hard {
		c.epoch++
		c.entries = map[string]*overviewEntry{}
		c.bytes = 0
		return
	}
	for f := range c.active {
		if f.dirtyAt.IsZero() {
			f.dirtyAt = c.now()
		}
	}
	for _, e := range c.entries {
		if e.dirtyAt.IsZero() {
			e.dirtyAt = c.now()
		}
	}
}

func (c *overviewCache) close() {
	c.mu.Lock()
	c.closed = true
	c.cancel()
	c.entries = map[string]*overviewEntry{}
	c.bytes = 0
	c.mu.Unlock()
	c.wg.Wait()
}

func (c *overviewCache) evictLocked() bool {
	var key string
	var oldest *overviewEntry
	for k, e := range c.entries {
		if e.flight == nil && (oldest == nil || e.accessed.Before(oldest.accessed)) {
			key, oldest = k, e
		}
	}
	if oldest == nil {
		return false
	}
	c.bytes -= oldest.bytes
	delete(c.entries, key)
	return true
}

func (c *overviewCache) startLocked(key string, e *overviewEntry) *overviewFlight {
	if len(c.active) >= overviewMaxEntries {
		return nil
	}
	f := &overviewFlight{done: make(chan struct{}), epoch: c.epoch}
	c.active[f] = struct{}{}
	e.flight = f
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		// 作者：long。不同范围也限为一次数据库聚合，防止多个管理页并发冷查询把单连接队列和内存同时放大。
		c.buildMu.Lock()
		defer c.buildMu.Unlock()
		c.mu.Lock()
		// 作者：long。硬失效后的旧任务在获得执行槽位时直接退出，跨代排队任务也计入同一个上限。
		if c.closed || f.epoch != c.epoch || c.entries[key] != e {
			f.err = errOverviewClosed
			delete(c.active, f)
			close(f.done)
			c.mu.Unlock()
			return
		}
		f.revision = c.revision
		f.dirtyAt = time.Time{}
		c.mu.Unlock()
		ctx, cancel := context.WithTimeout(c.ctx, 30*time.Second)
		// 作者：long。在真正取得 SQLite 读锁时记录覆盖版本；其后首个写入才是新快照尚未包含的数据。
		ctx = context.WithValue(ctx, overviewSnapshotMarker{}, func() {
			c.mu.Lock()
			f.revision = c.revision
			f.dirtyAt = time.Time{}
			c.mu.Unlock()
		})
		value, err := c.load(ctx, e.filter, e.hourly)
		cancel()
		weight := 0
		if err == nil {
			weight = overviewBytes(value) + e.baseBytes
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		delete(c.active, f)
		f.value, f.err, f.updated = value, err, c.now()
		if c.closed {
			f.err = errOverviewClosed
		}
		if c.entries[key] == e && f.epoch == c.epoch && !c.closed {
			e.flight = nil
			if err == nil {
				c.bytes -= e.bytes
				e.value, e.updated, e.bytes = value, f.updated, weight
				c.bytes += weight
				e.revision = f.revision
				e.dirtyAt = f.dirtyAt
				e.retryAt = time.Time{}
				// 作者：long。过大结果仍完整返回给本次等待者，但不常驻；缓存按条目和估算内存双重约束。
				if weight > overviewMaxBytes {
					c.bytes -= e.bytes
					delete(c.entries, key)
				}
				for c.bytes > overviewMaxBytes {
					if !c.evictLocked() {
						break
					}
				}
			} else {
				e.retryAt = c.now().Add(overviewRefreshDelay)
			}
		}
		close(f.done)
	}()
	return f
}

func overviewBytes(v *model.SummaryResponse) int {
	size := 1024 + len(v.Trend)*128
	for _, groups := range [][]model.GroupStat{v.Models, v.Providers, v.APIKeys, v.Auths, v.Sessions} {
		for _, g := range groups {
			size += 256 + len(g.Name) + len(g.Secondary)
		}
	}
	return size
}

func (c *overviewCache) get(filter model.UsageFilter, hourly, refresh bool) (*model.SummaryResponse, time.Time, error) {
	key, filter := overviewKey(filter, hourly)
	var requiredRevision uint64
	capturedRequirement := false
	for {
		c.mu.Lock()
		if c.closed {
			c.mu.Unlock()
			return nil, time.Time{}, errOverviewClosed
		}
		if !c.started {
			c.started = true
			c.wg.Add(1)
			go c.run()
		}
		e := c.entries[key]
		if e == nil {
			if len(c.entries) >= overviewMaxEntries && !c.evictLocked() {
				// 作者：long。全部槽位都在构建时等待任一结果，再争取槽位，避免任意筛选创建无限 goroutine。
				var wait chan struct{}
				for _, entry := range c.entries {
					wait = entry.flight.done
					break
				}
				c.mu.Unlock()
				select {
				case <-wait:
					continue
				case <-c.ctx.Done():
					return nil, time.Time{}, errOverviewClosed
				}
			}
			e = &overviewEntry{filter: filter, hourly: hourly}
			e.baseBytes = 512 + len(key) + len(filter.Model) + len(filter.Provider) + len(filter.BaseURL) + len(filter.APIKey) + len(filter.Source) + len(filter.AuthID) + len(filter.AccountID) + len(filter.Session) + len(filter.Trace) + len(filter.Selection) + len(filter.Keyword)
			e.bytes = e.baseBytes
			c.bytes += e.bytes
			c.entries[key] = e
		}
		now := c.now()
		e.accessed = now
		stale := !e.dirtyAt.IsZero()
		if !capturedRequirement && (refresh || (stale && now.Sub(e.dirtyAt) >= overviewMaxStale)) {
			requiredRevision = c.revision
			capturedRequirement = true
		}
		if !refresh && e.value != nil && e.revision >= requiredRevision && (!stale || now.Sub(e.dirtyAt) < overviewMaxStale) {
			if stale && now.Sub(e.dirtyAt) >= overviewRefreshDelay && e.flight == nil && !now.Before(e.retryAt) {
				c.startLocked(key, e)
			}
			value, updated := e.value, e.updated
			c.mu.Unlock()
			return value, updated, nil
		}
		flight := e.flight
		if flight == nil {
			flight = c.startLocked(key, e)
		}
		if flight == nil {
			var wait chan struct{}
			for active := range c.active {
				wait = active.done
				break
			}
			c.mu.Unlock()
			select {
			case <-wait:
				continue
			case <-c.ctx.Done():
				return nil, time.Time{}, errOverviewClosed
			}
		}
		c.mu.Unlock()
		select {
		case <-flight.done:
		case <-c.ctx.Done():
			return nil, time.Time{}, errOverviewClosed
		}
		c.mu.Lock()
		valid := flight.epoch == c.epoch && !c.closed
		c.mu.Unlock()
		if !valid {
			capturedRequirement = false
			continue
		}
		if flight.err == nil && flight.revision < requiredRevision {
			continue
		}
		return flight.value, flight.updated, flight.err
	}
}

func (c *overviewCache) run() {
	defer c.wg.Done()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-ticker.C:
			c.mu.Lock()
			if c.closed {
				c.mu.Unlock()
				return
			}
			for key, e := range c.entries {
				now := c.now()
				if now.Sub(e.accessed) >= overviewIdle {
					if e.flight == nil {
						c.bytes -= e.bytes
						delete(c.entries, key)
					}
					continue
				}
				if !e.dirtyAt.IsZero() && now.Sub(e.dirtyAt) >= overviewRefreshDelay && e.flight == nil && !now.Before(e.retryAt) {
					c.startLocked(key, e)
				}
			}
			c.mu.Unlock()
		}
	}
}

func (s *Storage) GetDashboard(filter model.UsageFilter, hourly, refresh bool) (*model.DashboardResponse, error) {
	v, updated, err := s.overviewCache().get(filter, hourly, refresh)
	if err != nil {
		return nil, err
	}
	// 作者：long。缓存只在 Storage 内共享，响应复制可见切片和顶层，运行时计数或调用者排序不能污染其他请求。
	copy := *v
	copy.Models = append([]model.GroupStat{}, v.Models...)
	copy.Trend = append([]model.TrendPoint{}, v.Trend...)
	copy.Providers, copy.APIKeys, copy.Auths, copy.Sessions = nil, nil, nil, nil
	return &model.DashboardResponse{OverviewResponse: model.OverviewResponse{SummaryResponse: &copy}, UpdatedAt: updated}, nil
}

func (s *Storage) GetDimension(filter model.UsageFilter, hourly bool, dimension string, refresh bool) (*model.DimensionResponse, error) {
	if dimension != "model" && dimension != "provider" && dimension != "key" && dimension != "auth" && dimension != "session" {
		return nil, errors.New("invalid dimension")
	}
	v, updated, err := s.overviewCache().get(filter, hourly, refresh)
	if err != nil {
		return nil, err
	}
	groups := map[string][]model.GroupStat{"model": v.Models, "provider": v.Providers, "key": v.APIKeys, "auth": v.Auths, "session": v.Sessions}[dimension]
	return &model.DimensionResponse{Dimension: dimension, Groups: append([]model.GroupStat{}, groups...), UpdatedAt: updated}, nil
}
