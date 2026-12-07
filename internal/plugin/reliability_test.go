package plugin

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"

	"cpa-usage-stats/internal/config"
	"cpa-usage-stats/internal/model"
)

func TestUsageReportsFullQueueAndUnavailableWorker(t *testing.T) {
	p := &Instance{}
	defer p.handleShutdown()
	cfg := config.DefaultConfig()
	cfg.DBPath = filepath.Join(t.TempDir(), "usage.db")
	cfg.RetentionDays = 0
	cfg.BatchSize = 1
	cfg.ChannelSize = 1
	if err := p.apply(cfg); err != nil {
		t.Fatal(err)
	}
	// 作者：long。用独立写事务阻塞落盘，让队列必然饱和，不依赖定时sleep抢执行顺序。
	db, err := sql.Open("sqlite", cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	defer db.Exec("ROLLBACK")
	full := false
	for i := 0; i < 10; i++ {
		raw, err := p.HandleCall("usage.handle", []byte(fmt.Sprintf(`{"RequestID":"%d"}`, i)))
		var env model.Envelope
		if err != nil || json.Unmarshal(raw, &env) != nil {
			t.Fatal(err)
		}
		if !env.OK {
			if env.Error == nil || env.Error.Code != "usage_queue_full" {
				t.Fatalf("unexpected %s", raw)
			}
			full = true
			break
		}
	}
	if !full {
		t.Fatal("full queue acknowledged as success")
	}
	if _, err := db.Exec("ROLLBACK"); err != nil {
		t.Fatal(err)
	}
	p.handleQuiesce()
	raw, err := p.HandleCall("usage.handle", []byte(`{"RequestID":"after-stop"}`))
	var env model.Envelope
	if err != nil || json.Unmarshal(raw, &env) != nil || env.OK || env.Error.Code != "usage_unavailable" {
		t.Fatalf("unavailable=%s", raw)
	}
}

func TestRetiredCallbackIsNotRegistered(t *testing.T) {
	p := &Instance{}
	defer p.handleShutdown()
	cfg := []byte("db_path: " + filepath.Join(t.TempDir(), "usage.db") + "\nretention_days: 0\n")
	payload, _ := json.Marshal(registerRequest{ConfigYAML: cfg, SchemaVersion: rpcSchema})
	raw, err := p.HandleCall("plugin.register", payload)
	var envelope model.Envelope
	var reg registerResponse
	if err != nil || json.Unmarshal(raw, &envelope) != nil || !envelope.OK || json.Unmarshal(envelope.Result, &reg) != nil {
		t.Fatalf("register: %s %v", raw, err)
	}
	if reg.Capabilities["request_lifecycle_plugin"] || !reg.Capabilities["usage_plugin"] {
		t.Fatal("unexpected capabilities")
	}
	raw, err = p.HandleCall("request.complete", []byte(`{}`))
	if err != nil || json.Unmarshal(raw, &envelope) != nil || envelope.OK || envelope.Error == nil || envelope.Error.Code != "unknown_method" {
		t.Fatalf("retired callback accepted: %s %v", raw, err)
	}
}
