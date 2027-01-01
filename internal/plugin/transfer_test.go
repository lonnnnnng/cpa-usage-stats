package plugin

import (
	"path/filepath"
	"testing"
	"time"

	"cpa-usage-stats/internal/config"
	"cpa-usage-stats/internal/model"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func transferCall(t *testing.T, p *Instance, method string, value any) {
	t.Helper()
	var response any
	switch method {
	case "request.intercept_after":
		response = new(pluginapi.RequestInterceptResponse)
	case "response.intercept_after":
		response = new(pluginapi.ResponseInterceptResponse)
	case "response.intercept_stream_chunk":
		response = new(pluginapi.StreamChunkInterceptResponse)
	case "usage.handle":
		response = new(struct{})
	}
	if err := callV2(t, p, method, value, response); err != nil {
		t.Fatalf("%s failed: %v", method, err)
	}
	// 作者：long。ABI v2 钩子只观察正文长度，空 Record 回复不会替换宿主的请求、响应或流块。
}

func TestBodyTransferHooksBeforeAndAfterUsage(t *testing.T) {
	for _, earlyUsage := range []bool{false, true} {
		t.Run(map[bool]string{false: "usage-last", true: "usage-first"}[earlyUsage], func(t *testing.T) {
			p := &Instance{}
			cfg := config.DefaultConfig()
			cfg.DBPath = filepath.Join(t.TempDir(), "usage.db")
			cfg.BatchSize, cfg.RetentionDays, cfg.FlushIntervalMs = 1, 0, 50
			if err := p.apply(cfg); err != nil {
				t.Fatal(err)
			}
			defer p.handleShutdown()
			transferCall(t, p, "request.intercept_after", pluginapi.RequestInterceptRequest{RequestID: "hook-stream", TraceID: "trace-stream", Model: "stream", RequestedModel: "stream", Body: []byte("中文")})
			usage := model.UsageRecord{RequestID: "usage-stream", TraceID: "trace-stream", Stream: true, Model: "stream", RequestedAt: time.Now()}
			if earlyUsage {
				transferCall(t, p, "usage.handle", usage)
				// 作者：long。先确认记录已经落盘，再送响应块，覆盖仅在入队时合并会漏记的交错。
				deadline := time.Now().Add(3 * time.Second)
				for {
					list, err := p.store.GetRecords(model.UsageFilter{Model: "stream"})
					if err != nil {
						t.Fatal(err)
					}
					if list.Total == 1 {
						break
					}
					if time.Now().After(deadline) {
						t.Fatal("usage was not persisted")
					}
					time.Sleep(time.Millisecond)
				}
			}
			transferCall(t, p, "response.intercept_stream_chunk", pluginapi.StreamChunkInterceptRequest{RequestID: "hook-stream", Model: "stream", ChunkIndex: -1, Body: []byte("ignore")})
			for _, chunk := range []pluginapi.StreamChunkInterceptRequest{
				{RequestID: "hook-stream", Model: "stream", ChunkIndex: 0, Body: []byte("abc")},
				{RequestID: "hook-stream", Model: "stream", ChunkIndex: 0, Body: []byte("duplicate")},
				{RequestID: "hook-stream", Model: "stream", ChunkIndex: 1, Body: []byte("中文")},
			} {
				transferCall(t, p, "response.intercept_stream_chunk", chunk)
				if chunk.ChunkIndex == 0 {
					if err := p.apply(cfg); err != nil {
						t.Fatal(err)
					}
				}
			}
			if !earlyUsage {
				transferCall(t, p, "usage.handle", usage)
			}
			transferCall(t, p, "request.intercept_after", pluginapi.RequestInterceptRequest{RequestID: "hook-empty", TraceID: "trace-empty", Model: "empty", Body: nil})
			transferCall(t, p, "response.intercept_after", pluginapi.ResponseInterceptRequest{RequestID: "hook-empty", Model: "empty", Kind: "execution"})
			transferCall(t, p, "usage.handle", model.UsageRecord{RequestID: "usage-empty", TraceID: "trace-empty", Model: "empty", RequestedAt: time.Now()})
			transferCall(t, p, "usage.handle", model.UsageRecord{RequestID: "legacy", RequestedAt: time.Now()})
			p.handleQuiesce()

			list, err := p.store.GetRecords(model.UsageFilter{})
			if err != nil || list.Total != 3 {
				t.Fatalf("records=%+v error=%v", list, err)
			}
			for _, r := range list.Items {
				switch r.RequestID {
				case "usage-stream":
					if r.RequestBodyBytes == nil || *r.RequestBodyBytes != 6 || r.ResponseBodyBytes == nil || *r.ResponseBodyBytes != 9 {
						t.Fatalf("stream bytes=%+v", r)
					}
				case "usage-empty":
					if r.RequestBodyBytes == nil || *r.RequestBodyBytes != 0 || r.ResponseBodyBytes == nil || *r.ResponseBodyBytes != 0 {
						t.Fatalf("zero bytes lost: %+v", r)
					}
				case "legacy":
					if r.RequestBodyBytes != nil || r.ResponseBodyBytes != nil {
						t.Fatalf("legacy bytes fabricated: %+v", r)
					}
				}
			}
			for _, overview := range []bool{false, true} {
				var sum *model.SummaryResponse
				if overview {
					sum, err = p.store.GetOverview(model.UsageFilter{}, false)
				} else {
					sum, err = p.store.GetSummary(model.UsageFilter{}, false)
				}
				if err != nil || sum.RequestBodyBytes != 6 || sum.ResponseBodyBytes != 9 || sum.RequestBodySamples != 2 || sum.ResponseBodySamples != 2 {
					t.Fatalf("summary=%+v error=%v", sum, err)
				}
			}
		})
	}
}

func TestBodyTransferCorrelatesDistinctIDsWithoutDuplicatingSizes(t *testing.T) {
	p := &Instance{}
	cfg := config.DefaultConfig()
	cfg.DBPath = filepath.Join(t.TempDir(), "usage.db")
	cfg.BatchSize, cfg.RetentionDays, cfg.FlushIntervalMs = 1, 0, 50
	if err := p.apply(cfg); err != nil {
		t.Fatal(err)
	}
	defer p.handleShutdown()
	for _, requestID := range []string{"usage-first", "usage-second"} {
		transferCall(t, p, "usage.handle", model.UsageRecord{
			RequestID: requestID, TraceID: "shared-trace", Model: "same-model", RequestedAt: time.Now(),
		})
	}
	transferCall(t, p, "request.intercept_after", pluginapi.RequestInterceptRequest{
		RequestID: "lifecycle-request", TraceID: "shared-trace", Model: "same-model", Body: []byte("request"),
	})
	transferCall(t, p, "response.intercept_after", pluginapi.ResponseInterceptRequest{
		RequestID: "lifecycle-request", Model: "same-model", Kind: "execution", Body: []byte("response"),
	})
	p.handleQuiesce()

	list, err := p.store.GetRecords(model.UsageFilter{})
	if err != nil || list.Total != 2 {
		t.Fatalf("records=%+v error=%v", list, err)
	}
	for _, record := range list.Items {
		if record.RequestID == "usage-first" {
			if record.RequestBodyBytes == nil || *record.RequestBodyBytes != int64(len("request")) || record.ResponseBodyBytes == nil || *record.ResponseBodyBytes != int64(len("response")) {
				t.Fatalf("first record did not receive correlated sizes: %+v", record)
			}
		} else if record.RequestID == "usage-second" {
			if record.RequestBodyBytes != nil || record.ResponseBodyBytes != nil {
				t.Fatalf("ambiguous second record duplicated sizes: %+v", record)
			}
		}
	}
}

func TestTransferCaptureBoundedAndPruned(t *testing.T) {
	p := &Instance{transferCaptures: make(map[string]transferCapture)}
	now := time.Now()
	p.transferCaptures["expired"] = transferCapture{updatedAt: now.Add(-transferCaptureTTL - time.Second)}
	p.transferCaptures["active"] = transferCapture{updatedAt: now}
	p.transferChecks = transferPruneCheckInterval - 1
	p.maybePruneTransferCaptures(now)
	if len(p.transferCaptures) != 1 {
		t.Fatal("expired captures were retained")
	}
	for len(p.transferCaptures) < maxTransferCaptures {
		id := string(rune(len(p.transferCaptures) + 100))
		p.transferCaptures[id] = transferCapture{updatedAt: now}
	}
	p.captureRequestBody("new", "", "", "", 10)
	if len(p.transferCaptures) != maxTransferCaptures {
		t.Fatal("capture limit exceeded")
	}
}
