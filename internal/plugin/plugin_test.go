package plugin

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"cpa-usage-stats/internal/config"
	"cpa-usage-stats/internal/handler"
	"cpa-usage-stats/internal/model"
	"cpa-usage-stats/internal/storage"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	wire "github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi/v2"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

type hostRegistration struct {
	SchemaVersion uint32               `json:"schema_version"`
	Metadata      pluginapi.Metadata   `json:"metadata"`
	Capabilities  hostRegistrationCaps `json:"capabilities"`
}

type hostRegistrationCaps struct {
	UsagePlugin                              bool `json:"usage_plugin"`
	ManagementAPI                            bool `json:"management_api"`
	RequestInterceptor                       bool `json:"request_interceptor"`
	ResponseInterceptor                      bool `json:"response_interceptor"`
	ResponseStreamInterceptor                bool `json:"response_stream_interceptor"`
	RequestInterceptorOmitBodyBefore         bool `json:"request_interceptor_omit_body_before"`
	ResponseInterceptorOmitRequestBodies     bool `json:"response_interceptor_omit_request_bodies"`
	StreamChunkOmitRequestBodiesOnHeaderInit bool `json:"stream_chunk_omit_request_bodies_on_header_init"`
	SessionBindingAdvisor                    bool `json:"session_binding_advisor"`
	SessionBindingOutcomeObserver            bool `json:"session_binding_outcome_observer"`
	SessionBindingRestorer                   bool `json:"session_binding_restorer"`
}

// 作者：long。先持读锁再确认写者排队，稳定重现统计查询递归读锁被写者阻塞的交错。
func TestStatsWithPendingInstanceWriter(t *testing.T) {
	for _, operation := range []string{"reconfigure", "quiesce"} {
		t.Run(operation, func(t *testing.T) {
			p := GetInstance()
			cfg := config.DefaultConfig()
			cfg.DBPath = filepath.Join(t.TempDir(), "usage.db")
			cfg.RetentionDays = 0
			if err := p.apply(cfg); err != nil {
				t.Fatal(err)
			}
			defer p.handleShutdown()
			p.mu.RLock()
			writerDone := make(chan error, 1)
			go func() {
				if operation == "reconfigure" {
					writerDone <- p.apply(cfg)
				} else {
					p.handleQuiesce()
					writerDone <- nil
				}
			}()
			deadline := time.Now().Add(5 * time.Second)
			for p.mu.TryRLock() {
				p.mu.RUnlock()
				if time.Now().After(deadline) {
					p.mu.RUnlock()
					<-writerDone
					t.Fatal("instance writer did not reach the lock")
				}
				runtime.Gosched()
			}
			response := make(chan model.ManagementResponse, 1)
			go func() {
				response <- p.handleManagementLocked(model.ManagementRequest{Method: "GET", Path: handler.APIBasePath + "/stats"})
			}()
			select {
			case resp := <-response:
				if resp.StatusCode != 200 {
					t.Errorf("stats status = %d, body = %s", resp.StatusCode, resp.Body)
				}
				var stats model.RuntimeStats
				if err := json.Unmarshal(resp.Body, &stats); err != nil || stats.QueueCapacity != cfg.ChannelSize {
					t.Errorf("stats snapshot = %+v, error = %v", stats, err)
				}
			case <-time.After(time.Second):
				t.Error("stats blocked behind a writer while already holding the instance read lock")
				// 作者：long。失败时先撤销读锁以解开旧实现的循环等待，避免测试永久挂起。
				p.mu.RUnlock()
				<-response
				<-writerDone
				return
			}
			p.mu.RUnlock()
			if err := <-writerDone; err != nil {
				t.Fatal(err)
			}
		})
	}
}

// 作者：long。不同实例不能共用统计回调；数据库切换必须先落盘旧队列，再为新库启动独立 worker。
func TestStatsIsolationAndStorageReconfiguration(t *testing.T) {
	p, other := &Instance{}, &Instance{}
	defer p.handleShutdown()
	defer other.handleShutdown()
	cfg := config.DefaultConfig()
	cfg.DBPath = filepath.Join(t.TempDir(), "first.db")
	cfg.ChannelSize, cfg.RetentionDays = 17, 0
	if err := p.apply(cfg); err != nil {
		t.Fatal(err)
	}
	otherCfg := cfg
	otherCfg.DBPath = filepath.Join(t.TempDir(), "other.db")
	otherCfg.ChannelSize = 29
	if err := other.apply(otherCfg); err != nil {
		t.Fatal(err)
	}
	statsFor := func(instance *Instance) model.RuntimeStats {
		t.Helper()
		var response pluginapi.ManagementResponse
		if err := callV2(t, instance, "management.handle", pluginapi.ManagementRequest{Method: "GET", Path: handler.APIBasePath + "/stats"}, &response); err != nil || response.StatusCode != 200 {
			t.Fatalf("stats response = %+v, error = %v", response, err)
		}
		var stats model.RuntimeStats
		if err := json.Unmarshal(response.Body, &stats); err != nil {
			t.Fatal(err)
		}
		return stats
	}
	if statsFor(p).QueueCapacity != 17 || statsFor(other).QueueCapacity != 29 {
		t.Fatal("runtime counters leaked across plugin instances")
	}
	if err := callV2(t, p, "usage.handle", model.UsageRecord{RequestID: "before-switch", Model: "test-model", RequestedAt: time.Now()}, nil); err != nil {
		t.Fatal(err)
	}
	newCfg := cfg
	newCfg.DBPath = filepath.Join(t.TempDir(), "second.db")
	newCfg.ChannelSize = 31
	if err := p.apply(newCfg); err != nil {
		t.Fatal(err)
	}
	oldStore, err := storage.New(cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	defer oldStore.Close()
	oldRecords, err := oldStore.GetRecords(model.UsageFilter{})
	if err != nil || oldRecords.Total != 1 || oldRecords.Items[0].RequestID != "before-switch" {
		t.Fatalf("old database was not drained before replacement: %+v, error = %v", oldRecords, err)
	}
	newRecords, err := p.store.GetRecords(model.UsageFilter{})
	if err != nil || newRecords.Total != 0 || statsFor(p).QueueCapacity != 31 {
		t.Fatalf("new database/worker state = %+v, error = %v", newRecords, err)
	}
	p.handleQuiesce()
	if statsFor(p) != (model.RuntimeStats{}) || statsFor(other).QueueCapacity != 29 {
		t.Fatal("quiesced instance must report zero counters without affecting another instance")
	}
}

func callV2(t *testing.T, p *Instance, method string, req, response any) error {
	t.Helper()
	key, ok := wire.Lookup(wire.Plugin, method)
	if !ok {
		t.Fatalf("unknown test method %s", method)
	}
	input, err := wire.Encode(key, wire.Request, req)
	if err != nil {
		t.Fatalf("encode %s: %v", method, err)
	}
	defer input.Expire()
	result, err := wire.Handle(input, nil, p.HandleV2)
	if err != nil {
		return err
	}
	defer result.Expire()
	if result.Kind == wire.Failure {
		return wire.Decode(result, new(struct{}))
	}
	if response == nil {
		return nil
	}
	return wire.Decode(result, response)
}

func manage(t *testing.T, path string, query map[string][]string) model.ManagementResponse {
	t.Helper()
	var resp pluginapi.ManagementResponse
	if err := callV2(t, GetInstance(), "management.handle", pluginapi.ManagementRequest{Method: "GET", Path: path, Query: query}, &resp); err != nil {
		t.Fatalf("management call: %v", err)
	}
	return model.ManagementResponse{StatusCode: resp.StatusCode, Headers: resp.Headers, Body: resp.Body}
}

func TestPluginRegistrationAndShutdown(t *testing.T) {
	GetInstance().SetEmbeddedHTML([]byte("<!doctype html><title>dashboard</title>"))
	cfgYAML := []byte("db_path: " + filepath.Join(t.TempDir(), "usage.db") + "\nbatch_size: 1\nflush_interval_ms: 50\n")

	// 作者：long。CPA 8.2.0 以 ABI v2 和 schema 16 注册，重配置需返回完整注册信息。
	for _, method := range []string{"plugin.register", "plugin.reconfigure"} {
		var reg hostRegistration
		if err := callV2(t, GetInstance(), method, registerRequest{ConfigYAML: cfgYAML, SchemaVersion: rpcSchema}, &reg); err != nil {
			t.Fatalf("%s: %v", method, err)
		}
		m := reg.Metadata
		if m.Name == "" || m.Version == "" || m.Author == "" || m.GitHubRepository == "" || !reg.Capabilities.UsagePlugin {
			t.Fatalf("%s: host would reject registration %+v", method, reg)
		}
		if reg.SchemaVersion != rpcSchema {
			t.Errorf("%s got schema %d, want %d", method, reg.SchemaVersion, rpcSchema)
		}
		if !reg.Capabilities.ManagementAPI || !reg.Capabilities.RequestInterceptor || !reg.Capabilities.ResponseInterceptor || !reg.Capabilities.ResponseStreamInterceptor || !reg.Capabilities.RequestInterceptorOmitBodyBefore || !reg.Capabilities.ResponseInterceptorOmitRequestBodies || !reg.Capabilities.StreamChunkOmitRequestBodiesOnHeaderInit {
			t.Fatalf("body transfer capabilities missing: %+v", reg.Capabilities)
		}
		if reg.Capabilities.SessionBindingAdvisor || reg.Capabilities.SessionBindingOutcomeObserver || reg.Capabilities.SessionBindingRestorer {
			t.Fatalf("plugin must not opt into unimplemented session binding: %+v", reg.Capabilities)
		}
	}
	var routes struct {
		Routes    []pluginapi.ManagementRoute `json:"routes"`
		Resources []pluginapi.ResourceRoute   `json:"resources"`
	}
	if err := callV2(t, GetInstance(), "management.register", pluginapi.ManagementRegistrationRequest{
		BasePath:         "/v0/management",
		ResourceBasePath: "/v0/resource/plugins/cpa-usage-stats",
	}, &routes); err != nil {
		t.Fatalf("management registration: %v", err)
	}
	if len(routes.Routes) != 8 || len(routes.Resources) != 1 || routes.Resources[0].Path != "/dashboard" {
		t.Fatalf("management routes = %+v", routes)
	}

	requestedAt := time.Now()
	if err := callV2(t, GetInstance(), "usage.handle", model.UsageRecord{RequestID: "req-1", TraceID: "trace-1", SelectionID: "selection-1", Model: "gpt-5", SessionID: "sess-1", ResponseModel: "gpt-5.2", RequestedAt: requestedAt, Detail: model.UsageDetail{TotalTokens: 100, CacheReadTokens: 30}}, nil); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)

	resp := manage(t, handler.APIBasePath+"/summary", map[string][]string{"range": {"today"}})
	var summary model.SummaryResponse
	if err := json.Unmarshal(resp.Body, &summary); err != nil || resp.StatusCode != 200 {
		t.Fatalf("summary: status %d body %s", resp.StatusCode, resp.Body)
	}
	if summary.TotalRequests != 1 || summary.TotalTokens != 100 || summary.Bucket != "hour" {
		t.Errorf("summary = %+v", summary)
	}
	if summary.SuccessRequests != 1 || summary.SuccessRate != 100 {
		t.Errorf("success accounting = %+v", summary)
	}
	if len(summary.Models) != 1 || summary.Models[0].Secondary != "" {
		t.Errorf("model stats = %+v", summary.Models)
	}
	if summary.UniqueTraces != 1 || summary.UniqueSessions != 1 || len(summary.Selections) != 1 || summary.Selections[0].Name != "selection-1" {
		t.Errorf("correlation summary = %+v", summary)
	}

	resp = manage(t, handler.APIBasePath+"/records", nil)
	var records model.RecordListResponse
	if err := json.Unmarshal(resp.Body, &records); err != nil || resp.StatusCode != 200 {
		t.Fatalf("records: status %d body %s", resp.StatusCode, resp.Body)
	}
	if records.Total != 1 || records.Items[0].SessionID != "sess-1" || records.Items[0].SelectionID != "selection-1" || records.Items[0].ResponseModel != "gpt-5.2" {
		t.Errorf("records = %+v", records)
	}

	resp = manage(t, handler.APIBasePath+"/options", nil)
	var options model.OptionsResponse
	if err := json.Unmarshal(resp.Body, &options); err != nil || resp.StatusCode != 200 {
		t.Fatalf("options: status %d body %s", resp.StatusCode, resp.Body)
	}
	if len(options.Models) != 1 || options.Models[0] != "gpt-5" {
		t.Errorf("options = %+v", options)
	}

	// 作者：long。暂停后明确拒收，宿主可重试；管理查询与已落盘数据仍可用。
	if err := callV2(t, GetInstance(), "plugin.quiesce", nil, nil); err != nil {
		t.Fatal(err)
	}
	err := callV2(t, GetInstance(), "usage.handle", model.UsageRecord{RequestID: "req-2", Model: "gpt-5"}, nil)
	var rpcErr *pluginabi.Error
	if !errors.As(err, &rpcErr) || rpcErr.Code != "usage_unavailable" {
		t.Fatalf("quiesced usage must report rejection: %v", err)
	}
	time.Sleep(120 * time.Millisecond)
	resp = manage(t, handler.APIBasePath+"/records", nil)
	if err := json.Unmarshal(resp.Body, &records); err != nil {
		t.Fatalf("records after quiesce: %v", resp.Body)
	}
	if records.Total != 1 {
		t.Errorf("quiesced plugin must drop new records, got total %d", records.Total)
	}

	// The resource route is unauthenticated: it must never answer with data.
	resp = manage(t, "/v0/resource/plugins/cpa-usage-stats/dashboard", map[string][]string{"action": {"records"}})
	if !strings.HasPrefix(resp.Headers.Get("Content-Type"), "text/html") || strings.Contains(string(resp.Body), "req-1") {
		t.Errorf("resource route leaked data: %s %s", resp.Headers.Get("Content-Type"), resp.Body)
	}

	GetInstance().handleShutdown()
}
